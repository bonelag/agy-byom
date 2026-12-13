package protocol

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
)

// ToolResponseContext carries the request-side facts needed to normalize
// outgoing tool calls: the declared parameter schemas (so stringified object
// arguments can be coerced back into objects) and the conversation's artifact
// directory (so misplaced ArtifactMetadata can be stripped from workspace
// file writes). Build it once per request with NewToolResponseContext and
// pass it to every response translation funnel; a nil context disables
// normalization entirely.
type ToolResponseContext struct {
	// decls indexes function declarations by tool name; each value is the
	// effective parameter schema (legacy Parameters or ParametersJsonSchema).
	decls map[string]map[string]any
	// ArtifactDir is the conversation artifact directory detected from the
	// request's system/user text, normalized to '/' separators. Empty when
	// the request never mentions one.
	ArtifactDir string
	// SessionScope is a hashed session ID or artifact directory, never the raw value.
	SessionScope string
	// ChatEndpoint is the resolved upstream URL. Empty disables signature discovery (e.g. Studio probes).
	ChatEndpoint string
}

const artifactDirMarker = "Artifact Directory Path:"

// NewToolResponseContext indexes the request's tool declarations and detects
// the artifact directory from system or user text. It is nil-safe: a nil
// request yields an empty context.
func NewToolResponseContext(req *GeminiRequest) *ToolResponseContext {
	ctx := &ToolResponseContext{}
	if req == nil {
		return ctx
	}
	for _, t := range req.Tools {
		for _, fn := range t.FunctionDeclarations {
			name := strings.TrimSpace(fn.Name)
			if name == "" {
				continue
			}
			if ctx.decls == nil {
				ctx.decls = map[string]map[string]any{}
			}
			ctx.decls[name] = fn.EffectiveParameters()
		}
	}
	if sys := req.EffectiveSystem(); sys != nil {
		ctx.ArtifactDir = detectArtifactDir(sys.Parts)
	}
	scopeArtifactDir := ctx.ArtifactDir
	if ctx.ArtifactDir == "" {
		firstUser := true
		for _, c := range req.Contents {
			if normalizeRole(c.Role) != "user" {
				continue
			}
			dir := detectArtifactDir(c.Parts)
			if firstUser {
				scopeArtifactDir = dir
				firstUser = false
			}
			if dir != "" {
				ctx.ArtifactDir = dir
				break
			}
		}
	}
	if sid := strings.TrimSpace(req.SessionID); sid != "" {
		h := sha256.Sum256([]byte(sid))
		ctx.SessionScope = fmt.Sprintf("sid:%x", h)
	} else if scopeArtifactDir != "" {
		h := sha256.Sum256([]byte(scopeArtifactDir))
		ctx.SessionScope = fmt.Sprintf("art:%x", h)
	}
	return ctx
}

// detectArtifactDir extracts the directory following the first
// "Artifact Directory Path:" marker in the parts' text.
func detectArtifactDir(parts []GeminiPart) string {
	for _, p := range parts {
		idx := strings.Index(p.Text, artifactDirMarker)
		if idx < 0 {
			continue
		}
		rest := p.Text[idx+len(artifactDirMarker):]
		if nl := strings.IndexAny(rest, "\r\n"); nl >= 0 {
			rest = rest[:nl]
		}
		dir := strings.Trim(strings.TrimSpace(rest), "`\"'")
		dir = strings.TrimRight(normalizePathSeparators(dir), "/")
		if dir != "" {
			return dir
		}
	}
	return ""
}

// normalizePathSeparators rewrites Windows-style separators to '/' so path
// comparisons work regardless of which platform produced the path.
func normalizePathSeparators(p string) string {
	return strings.ReplaceAll(p, "\\", "/")
}

// firstToolResponseContext picks the first non-nil optional context, keeping
// translator signatures variadic-compatible with existing callers.
func firstToolResponseContext(ctxs []*ToolResponseContext) *ToolResponseContext {
	for _, c := range ctxs {
		if c != nil {
			return c
		}
	}
	return nil
}

// NormalizeOutgoingToolCall repairs the argument map of a tool call a model
// emitted before it is delivered to the client (and before any replay cache
// stores it, so replayed history matches delivered arguments):
//
//   - Arguments that are JSON-object strings but declared as objects in the
//     tool schema are unmarshaled back into maps, recursing into nested
//     object properties. Explicit string parameters, arrays, primitives and
//     malformed JSON are never touched.
//   - ArtifactMetadata attached to a file write outside the conversation's
//     artifact directory is removed; genuine artifact writes keep it.
//
// The input map is never mutated; a new map is returned.
func NormalizeOutgoingToolCall(name string, args map[string]any, ctx *ToolResponseContext) map[string]any {
	if args == nil {
		args = map[string]any{}
	}
	if ctx == nil {
		return args
	}
	var schema map[string]any
	if ctx.decls != nil {
		schema = ctx.decls[name]
	}
	out := coerceObjectArgs(args, schema, name == "call_mcp_tool")
	out = stripMisplacedArtifactMetadata(name, out, ctx.ArtifactDir)
	return out
}

// coerceObjectArgs walks the argument map alongside its schema and converts
// JSON-object strings into maps wherever an object is declared. mcpBridge
// enables the call_mcp_tool special case whose "Arguments" parameter may
// omit a type entirely.
func coerceObjectArgs(args map[string]any, schema map[string]any, mcpBridge bool) map[string]any {
	props, _ := schema["properties"].(map[string]any)
	out := make(map[string]any, len(args))
	for k, v := range args {
		sub, _ := props[k].(map[string]any)
		if mcpBridge && k == "Arguments" {
			// Untyped on purpose: any well-formed JSON object string parses.
			if s, ok := v.(string); ok {
				if m, ok := parseJSONObjectString(s); ok {
					out[k] = coerceObjectArgs(m, sub, false)
					continue
				}
			}
		}
		out[k] = coerceArgValue(v, sub)
	}
	return out
}

// coerceArgValue coerces a single argument value against its property schema.
func coerceArgValue(v any, schema map[string]any) any {
	switch typed := v.(type) {
	case string:
		if schemaAllowsObjectCoercion(schema) {
			if m, ok := parseJSONObjectString(typed); ok {
				return coerceObjectArgs(m, schema, false)
			}
		}
		return v
	case map[string]any:
		return coerceObjectArgs(typed, schema, false)
	case []any:
		items, _ := schema["items"].(map[string]any)
		if items == nil {
			return v
		}
		arr := make([]any, len(typed))
		for i, e := range typed {
			arr[i] = coerceArgValue(e, items)
		}
		return arr
	default:
		return v
	}
}

// schemaAllowsObjectCoercion reports whether a property schema declares an
// object without also accepting strings: a plain "object" type
// (case-insensitive), a union type array containing object but not string,
// or an anyOf/oneOf with an object branch and no string branch. Schemas
// that also accept strings are left alone — the string may be exactly what
// the model intended.
func schemaAllowsObjectCoercion(schema map[string]any) bool {
	hasObject, hasString := schemaDeclaresTypes(schema)
	return hasObject && !hasString
}

// schemaDeclaresTypes reports whether a schema (recursing into anyOf/oneOf
// branches) declares object and/or string types anywhere.
func schemaDeclaresTypes(schema map[string]any) (hasObject, hasString bool) {
	if len(schema) == 0 {
		return false, false
	}
	check := func(t string) {
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "object":
			hasObject = true
		case "string":
			hasString = true
		}
	}
	switch typed := schema["type"].(type) {
	case string:
		check(typed)
	case []any:
		for _, t := range typed {
			if s, ok := t.(string); ok {
				check(s)
			}
		}
	}
	for _, key := range []string{"anyOf", "oneOf"} {
		branches, _ := schema[key].([]any)
		for _, b := range branches {
			if bm, ok := b.(map[string]any); ok {
				o, s := schemaDeclaresTypes(bm)
				hasObject = hasObject || o
				hasString = hasString || s
			}
		}
	}
	return hasObject, hasString
}

// parseJSONObjectString unmarshals a trimmed "{...}" string into a map.
// Anything that is not a well-formed JSON object is rejected untouched.
func parseJSONObjectString(s string) (map[string]any, bool) {
	s = strings.TrimSpace(s)
	if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' {
		return nil, false
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil || m == nil {
		return nil, false
	}
	return m, true
}

// fileWriteTools are the tools whose target path decides whether
// ArtifactMetadata belongs on the call.
var fileWriteTools = map[string]bool{
	"write_file":                 true,
	"edit_file":                  true,
	"write_to_file":              true,
	"replace_file_content":       true,
	"multi_replace_file_content": true,
}

// artifactMetadataKeys are the accepted spellings of the metadata argument.
var artifactMetadataKeys = []string{"ArtifactMetadata", "artifactMetadata"}

// stripMisplacedArtifactMetadata removes ArtifactMetadata from file-writing
// calls whose target is not a genuine artifact path. Fail-closed: a missing
// or empty target path keeps the arguments exactly as they are.
func stripMisplacedArtifactMetadata(name string, args map[string]any, artifactDir string) map[string]any {
	if !fileWriteTools[name] {
		return args
	}
	hasMeta := false
	for _, k := range artifactMetadataKeys {
		if _, ok := args[k]; ok {
			hasMeta = true
			break
		}
	}
	if !hasMeta {
		return args
	}
	path := ""
	for _, k := range []string{"Path", "TargetFile", "path"} {
		if s, ok := args[k].(string); ok && strings.TrimSpace(s) != "" {
			path = strings.TrimSpace(s)
			break
		}
	}
	if path == "" {
		return args
	}
	if isArtifactPath(path, artifactDir) {
		return args
	}
	out := make(map[string]any, len(args))
	for k, v := range args {
		if k == "ArtifactMetadata" || k == "artifactMetadata" {
			continue
		}
		out[k] = v
	}
	return out
}

// isArtifactPath reports whether a normalized target path points at a
// genuine artifact file: inside the detected artifact directory or the
// default per-conversation artifact layout, and not inside the
// .system_generated or scratch subtrees (which hold non-artifact files).
func isArtifactPath(path, artifactDir string) bool {
	p := strings.ToLower(normalizePathSeparators(path))
	if strings.Contains(p, "/.system_generated/") || strings.Contains(p, "/scratch/") {
		return false
	}
	if artifactDir != "" {
		d := strings.ToLower(strings.TrimRight(normalizePathSeparators(artifactDir), "/"))
		if p == d || strings.HasPrefix(p, d+"/") {
			return true
		}
	}
	if i := strings.Index(p, "/.gemini/antigravity/brain/"); i >= 0 {
		rest := p[i+len("/.gemini/antigravity/brain/"):]
		// Require a conversation-id segment plus at least one file segment.
		if slash := strings.Index(rest, "/"); slash > 0 && slash < len(rest)-1 {
			return true
		}
	}
	return false
}
