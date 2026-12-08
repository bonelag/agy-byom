package antigravity

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"agy-byom/internal/config"
)

// Antigravity IDE (the VS Code-based editor) is a separate product from the
// Antigravity Desktop App 2.0 / CLI. It does NOT read the CLI settings.json or
// the shell env hook. Instead its extension host reads two documented VS Code
// user settings when spawning the language server:
//
//   - "jetski.cloudCodeUrl"          → passed as --cloud_code_endpoint, so the
//     IDE model catalog (fetchAvailableModels) flows through the local gateway
//     and BYOM models appear in the IDE model picker next to native models.
//   - "codeiumDev.languageServerEnv" → merged into the language server process
//     environment; GEMINI_API_KEY + GOOGLE_GEMINI_BASE_URL make the IDE's
//     gemini-api:// custom model client talk to the local gateway.
//   - "codeiumDev.disableOneLS" → true. The IDE's default "One LS" mode spawns
//     the language server from the MAIN process, which ignores
//     languageServerEnv entirely (env = process.env + shell env only), so the
//     Gemini client gets no API key and BYOM chats fail with
//     "api key is required for Google AI backend". Disabling One LS makes the
//     extension host spawn the LS itself, which DOES merge languageServerEnv.
//
// Both are plain settings.json merges: every unrelated user key (including
// secrets from other extensions) is preserved byte-for-byte in value, OAuth
// tokens live elsewhere and are never touched.
const (
	ideCloudCodeURLKey = "jetski.cloudCodeUrl"
	ideLSEnvKey        = "codeiumDev.languageServerEnv"
	ideDisableOneLSKey = "codeiumDev.disableOneLS"
	ideLocalAPIKey     = "agy-byom-local"
)

type IDESyncStatus struct {
	Installed      bool   `json:"installed"`      // IDE user-data dir detected on this machine
	SettingsPath   string `json:"settingsPath"`   // resolved settings.json path ("" when unknown)
	SettingsExists bool   `json:"settingsExists"` // settings.json file present
	BackupExists   bool   `json:"backupExists"`   // .agy-byom.bak present
	InSync         bool   `json:"inSync"`         // both keys point at this gateway
	CloudCodeURL   string `json:"cloudCodeUrl"`   // desired gateway endpoint
	Note           string `json:"note,omitempty"` // human-readable caveat (parse error, custom path, ...)
}

// DefaultIDESettingsPath returns the standard Antigravity IDE user settings.json
// location per OS, or "" when the IDE user-data directory does not exist.
func DefaultIDESettingsPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	var dir string
	switch runtime.GOOS {
	case "windows":
		appData := os.Getenv("APPDATA")
		if appData == "" {
			appData = filepath.Join(home, "AppData", "Roaming")
		}
		dir = filepath.Join(appData, "Antigravity IDE")
	case "darwin":
		dir = filepath.Join(home, "Library", "Application Support", "Antigravity IDE")
	default:
		cfgHome := os.Getenv("XDG_CONFIG_HOME")
		if cfgHome == "" {
			cfgHome = filepath.Join(home, ".config")
		}
		dir = filepath.Join(cfgHome, "Antigravity IDE")
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return ""
	}
	return filepath.Join(dir, "User", "settings.json")
}

func ResolveIDESettingsPath(cfg config.Config) string {
	if p := strings.TrimSpace(cfg.Antigravity.IDESettingsPath); p != "" {
		return p
	}
	return DefaultIDESettingsPath()
}

func ideDesiredEnv(base string) map[string]string {
	return map[string]string{
		"GEMINI_API_KEY":         ideLocalAPIKey,
		"GOOGLE_GEMINI_BASE_URL": base,
	}
}

// GetIDESyncStatus reports whether the IDE settings currently route through
// this gateway. It never writes anything.
func GetIDESyncStatus(cfg config.Config) IDESyncStatus {
	base := EndpointBase(cfg)
	path := ResolveIDESettingsPath(cfg)
	st := IDESyncStatus{
		Installed:    path != "",
		SettingsPath: path,
		CloudCodeURL: base,
	}
	if path == "" {
		return st
	}
	if _, err := os.Stat(path + ".agy-byom.bak"); err == nil {
		st.BackupExists = true
	}
	raw, err := readFileRetry(path)
	if err != nil {
		// IDE installed but no settings.json yet: apply will create it.
		return st
	}
	st.SettingsExists = true
	doc, err := parseIDESettings(raw)
	if err != nil {
		st.Note = "settings.json could not be parsed as JSON/JSONC; agy-byom will not modify it automatically"
		return st
	}
	st.InSync = ideDocInSync(doc, base)
	return st
}

func ideDocInSync(doc map[string]any, base string) bool {
	if url, _ := doc[ideCloudCodeURLKey].(string); strings.TrimRight(url, "/") != base {
		return false
	}
	if oneLS, _ := doc[ideDisableOneLSKey].(bool); !oneLS {
		return false
	}
	env, _ := doc[ideLSEnvKey].(map[string]any)
	if env == nil {
		return false
	}
	for k, want := range ideDesiredEnv(base) {
		if got, _ := env[k].(string); got != want {
			return false
		}
	}
	return true
}

// parseIDESettings accepts plain JSON and JSONC (// and /* */ comments plus
// trailing commas), which VS Code allows in settings.json. Values are never
// rewritten from a lossy representation: comments are stripped only for
// parsing, and apply/remove re-serialize the full document.
func parseIDESettings(raw []byte) (map[string]any, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err == nil {
		return doc, nil
	}
	cleaned := stripJSONC(string(raw))
	if err := json.Unmarshal([]byte(cleaned), &doc); err != nil {
		return nil, fmt.Errorf("parse IDE settings.json: %w", err)
	}
	if doc == nil {
		doc = map[string]any{}
	}
	return doc, nil
}

// stripJSONC removes comments and trailing commas while respecting string
// literals, so URLs like "http://…" inside values are never damaged.
func stripJSONC(src string) string {
	var out strings.Builder
	out.Grow(len(src))
	inString := false
	escaped := false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inString {
			out.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		switch {
		case c == '"':
			inString = true
			out.WriteByte(c)
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				i++
			}
			if i < len(src) {
				out.WriteByte('\n')
			}
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			i += 2
			for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			i++ // skip trailing '/' (loop increments once more)
		default:
			out.WriteByte(c)
		}
	}
	return removeTrailingCommas(out.String())
}

func removeTrailingCommas(src string) string {
	var out strings.Builder
	out.Grow(len(src))
	inString := false
	escaped := false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inString {
			out.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			out.WriteByte(c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(src) && (src[j] == ' ' || src[j] == '\t' || src[j] == '\n' || src[j] == '\r') {
				j++
			}
			if j < len(src) && (src[j] == '}' || src[j] == ']') {
				continue // drop trailing comma
			}
		}
		out.WriteByte(c)
	}
	return out.String()
}

// applyIDESettings merges the two gateway keys into the IDE user settings.
// Returns (applied=false, nil) when the IDE is not installed and no custom
// path is configured — that is a normal CLI-only machine, not an error.
func applyIDESettings(cfg config.Config) (bool, error) {
	path := ResolveIDESettingsPath(cfg)
	if path == "" {
		return false, nil
	}
	base := EndpointBase(cfg)

	doc := map[string]any{}
	if raw, err := readFileRetry(path); err == nil {
		parsed, perr := parseIDESettings(raw)
		if perr != nil {
			return false, fmt.Errorf("%s: %w (left untouched; fix JSON or set antigravity.ideSettingsPath)", path, perr)
		}
		doc = parsed
		bakPath := path + ".agy-byom.bak"
		if _, berr := os.Stat(bakPath); errors.Is(berr, os.ErrNotExist) {
			if werr := os.WriteFile(bakPath, raw, 0o600); werr != nil {
				return false, fmt.Errorf("write backup %s: %w", bakPath, werr)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}

	doc[ideCloudCodeURLKey] = base

	env, _ := doc[ideLSEnvKey].(map[string]any)
	if hasEnabledBYOMModels(cfg) {
		// One LS (main-process spawn) drops languageServerEnv; force extension-host
		// spawn so GEMINI_API_KEY / GOOGLE_GEMINI_BASE_URL actually reach the LS.
		doc[ideDisableOneLSKey] = true
		if env == nil {
			env = map[string]any{}
		}
		// Never clobber a real user-provided Gemini key or a non-local base URL.
		if cur, _ := env["GEMINI_API_KEY"].(string); cur == "" || cur == ideLocalAPIKey {
			env["GEMINI_API_KEY"] = ideLocalAPIKey
		}
		if cur, _ := env["GOOGLE_GEMINI_BASE_URL"].(string); cur == "" || isLocalGatewayURL(cur, base) {
			env["GOOGLE_GEMINI_BASE_URL"] = base
		}
		if cfgDir, err := config.DefaultConfigDir(); err == nil {
			bundlePath := filepath.Join(DefaultCertsDir(cfgDir), "ca-bundle.pem")
			if _, serr := os.Stat(bundlePath); serr == nil {
				if cur, _ := env["SSL_CERT_FILE"].(string); cur == "" || isAGYByomCABundle(cur) {
					env["SSL_CERT_FILE"] = bundlePath
				}
			}
		}
		doc[ideLSEnvKey] = env
	} else if env != nil {
		if k, _ := env["GEMINI_API_KEY"].(string); k == ideLocalAPIKey {
			delete(env, "GEMINI_API_KEY")
		}
		if u, _ := env["GOOGLE_GEMINI_BASE_URL"].(string); isLocalGatewayURL(u, base) {
			delete(env, "GOOGLE_GEMINI_BASE_URL")
		}
		if c, _ := env["SSL_CERT_FILE"].(string); isAGYByomCABundle(c) {
			delete(env, "SSL_CERT_FILE")
		}
		if c, _ := env["SSL_CERT_FILE"].(string); strings.HasSuffix(filepath.ToSlash(c), "/agy-byom/certs/ca-bundle.pem") {
			delete(env, "SSL_CERT_FILE")
		}
		if len(env) == 0 {
			delete(doc, ideLSEnvKey)
		} else {
			doc[ideLSEnvKey] = env
		}
	}

	if err := writeJSONAtomic(path, doc); err != nil {
		return false, err
	}
	return true, nil
}

// removeIDESettings removes only the values agy-byom owns. A cloudCodeUrl that
// points somewhere else, or user env entries with real credentials, are kept.
func removeIDESettings(cfg config.Config) error {
	path := ResolveIDESettingsPath(cfg)
	if path == "" {
		return nil
	}
	raw, err := readFileRetry(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	doc, err := parseIDESettings(raw)
	if err != nil {
		// Do not touch a file we cannot safely round-trip.
		return nil
	}

	base := EndpointBase(cfg)
	if url, _ := doc[ideCloudCodeURLKey].(string); isLocalGatewayURL(url, base) {
		delete(doc, ideCloudCodeURLKey)
		// Only revert disableOneLS when we are the reason it was set (i.e. the
		// gateway cloudCodeUrl is being removed in the same pass).
		if oneLS, _ := doc[ideDisableOneLSKey].(bool); oneLS {
			delete(doc, ideDisableOneLSKey)
		}
	}
	if env, ok := doc[ideLSEnvKey].(map[string]any); ok {
		if k, _ := env["GEMINI_API_KEY"].(string); k == ideLocalAPIKey {
			delete(env, "GEMINI_API_KEY")
		}
		if u, _ := env["GOOGLE_GEMINI_BASE_URL"].(string); isLocalGatewayURL(u, base) {
			delete(env, "GOOGLE_GEMINI_BASE_URL")
		}
		if c, _ := env["SSL_CERT_FILE"].(string); isAGYByomCABundle(c) {
			delete(env, "SSL_CERT_FILE")
		}
		if len(env) == 0 {
			delete(doc, ideLSEnvKey)
		} else {
			doc[ideLSEnvKey] = env
		}
	}
	return writeJSONAtomic(path, doc)
}

func isAGYByomCABundle(p string) bool {
	s := filepath.ToSlash(strings.TrimSpace(p))
	return strings.HasSuffix(s, "/certs/ca-bundle.pem") && strings.Contains(s, "agy-byom")
}

func isLocalGatewayURL(raw, currentBase string) bool {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if currentBase != "" && trimmed == strings.TrimRight(currentBase, "/") {
		return true
	}
	return strings.HasPrefix(trimmed, "http://127.0.0.1:") ||
		strings.HasPrefix(trimmed, "http://localhost:") ||
		strings.HasPrefix(trimmed, "http://[::1]:")
}
