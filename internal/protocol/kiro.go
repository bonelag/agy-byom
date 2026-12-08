package protocol

// Kiro's own API (the one kiro-cli talks to), ported from magpie's
// internal/gateway/kiro.go. Each request is sent whole as a conversation —
// the earlier turns as its history, the last as its current message, with the
// caller's tools — and the reply comes back as an AWS event stream, decoded
// here into Anthropic Messages events so the existing
// StreamAnthropicToGemini translator can serve it.

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

const (
	// what a turn with nothing to say says: Kiro takes no empty message
	kiroProceed = "Please proceed with the task."
	// what answers a tool call no result was sent for
	kiroNoResult = "Tool use was interrupted and did not produce a result."
	// a tool's output is cut at this, as Kiro's own agent cuts it
	kiroResultLimit = 250000
)

// ---- the request ---------------------------------------------------------

type kiroEntry struct {
	User *kiroUser `json:"userInputMessage,omitempty"`
	Asst *kiroAsst `json:"assistantResponseMessage,omitempty"`
}

type kiroUser struct {
	Content    string       `json:"content"`
	ModelID    string       `json:"modelId"`
	Origin     string       `json:"origin"`
	Images     []kiroImage  `json:"images,omitempty"`
	Context    *kiroUserCtx `json:"userInputMessageContext,omitempty"`
	CachePoint *kiroCachePt `json:"cachePoint,omitempty"`
}

type kiroCachePt struct {
	Type string `json:"type"`
}

type kiroUserCtx struct {
	Tools       []kiroTool       `json:"tools,omitempty"`
	ToolResults []kiroToolResult `json:"toolResults,omitempty"`
}

type kiroImage struct {
	Format string `json:"format"`
	Source struct {
		Bytes string `json:"bytes"`
	} `json:"source"`
}

type kiroTool struct {
	Spec struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		InputSchema struct {
			JSON json.RawMessage `json:"json"`
		} `json:"inputSchema"`
	} `json:"toolSpecification"`
}

type kiroText struct {
	Text string `json:"text"`
}

type kiroToolResult struct {
	ToolUseID string     `json:"toolUseId"`
	Status    string     `json:"status"`
	Content   []kiroText `json:"content"`
}

type kiroAsst struct {
	Content  string        `json:"content"`
	ToolUses []kiroToolUse `json:"toolUses,omitempty"`
}

type kiroToolUse struct {
	Name      string          `json:"name"`
	ToolUseID string          `json:"toolUseId"`
	Input     json.RawMessage `json:"input"`
}

type kiroConversationState struct {
	ChatTriggerType string             `json:"chatTriggerType"`
	AgentTaskType   string             `json:"agentTaskType"`
	ConversationID  string             `json:"conversationId"`
	CurrentMessage  kiroCurrentMessage `json:"currentMessage"`
	History         []kiroEntry        `json:"history,omitempty"`
}

type kiroCurrentMessage struct {
	UserInputMessage *kiroUser `json:"userInputMessage"`
}

type kiroRequestBody struct {
	ConversationState kiroConversationState `json:"conversationState"`
	AgentMode         string                `json:"agentMode"`
	ProfileArn        string                `json:"profileArn,omitempty"`
}

var kiroToolIDRe = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,64}$`)

// kiroToolID is a tool call's id as Kiro takes one: another vendor's, which
// Kiro may not, becomes one of its own, the same each time.
func kiroToolID(id string) string {
	if kiroToolIDRe.MatchString(id) {
		return id
	}
	sum := sha256.Sum256([]byte(id))
	return "t_" + base64.RawURLEncoding.EncodeToString(sum[:])[:32]
}

var (
	kiroToolNameRe  = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	kiroToolNameBad = regexp.MustCompile(`[^a-zA-Z0-9_-]`)
)

// kiroToolName is a tool's name as Kiro takes one: a longer one is cut and
// told apart by a hash, the same each time.
func kiroToolName(name string) string {
	if kiroToolNameRe.MatchString(name) {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	short := kiroToolNameBad.ReplaceAllString(name, "_")
	if len(short) > 55 {
		short = short[:55]
	}
	return short + "_" + fmt.Sprintf("%x", sum[:4])
}

// KiroToolNames is the caller's name for each name kiroToolName changed.
func KiroToolNames(req *AnthropicRequest) map[string]string {
	names := map[string]string{}
	add := func(n string) {
		if k := kiroToolName(n); k != n {
			names[k] = n
		}
	}
	if req == nil {
		return names
	}
	for _, t := range req.Tools {
		add(t.Name)
	}
	for _, m := range req.Messages {
		for _, p := range m.Content {
			if p.Type == "tool_use" {
				add(p.Name)
			}
		}
	}
	return names
}

// KiroThinkingBudget is how long a model thinking aloud may think.
func KiroThinkingBudget(effort string) int {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "minimal":
		return 4000
	case "low":
		return 10000
	case "high":
		return 30000
	case "xhigh":
		return 50000
	case "max":
		return 60000
	case "ultra":
		return 64000
	}
	return 20000
}

// BuildKiroRequest is the body of a generateAssistantResponse call.
func BuildKiroRequest(req *AnthropicRequest, model, profile string, thinking bool, effort string) ([]byte, error) {
	if req == nil {
		return nil, errors.New("empty anthropic request")
	}
	var entries []kiroEntry
	user := func() *kiroUser {
		return &kiroUser{ModelID: model, Origin: "KIRO_CLI"}
	}
	for _, m := range req.Messages {
		var texts []string
		if m.Role == "assistant" {
			a := &kiroAsst{}
			for _, p := range m.Content {
				switch p.Type {
				case "text":
					if p.Text != "" {
						texts = append(texts, p.Text)
					}
				case "tool_use":
					args := kiroToolInput(p.Input)
					a.ToolUses = append(a.ToolUses, kiroToolUse{Name: kiroToolName(p.Name), ToolUseID: kiroToolID(p.ID), Input: args})
				}
			}
			a.Content = strings.Join(texts, "\n\n")
			if a.Content == "" && len(a.ToolUses) == 0 {
				continue
			}
			if n := len(entries); n > 0 && entries[n-1].Asst != nil {
				prev := entries[n-1].Asst
				prev.Content = joinNonEmpty(prev.Content, a.Content)
				prev.ToolUses = append(prev.ToolUses, a.ToolUses...)
			} else {
				entries = append(entries, kiroEntry{Asst: a})
			}
			continue
		}
		u := user()
		var results []kiroToolResult
		for _, p := range m.Content {
			switch p.Type {
			case "text":
				if p.Text != "" {
					texts = append(texts, p.Text)
				}
			case "image":
				if p.Source != nil && p.Source.Type == "base64" && p.Source.Data != "" {
					img := kiroImage{Format: kiroImageFormat(p.Source.MediaType)}
					img.Source.Bytes = p.Source.Data
					u.Images = append(u.Images, img)
				}
			case "tool_result":
				out, lifted := kiroToolResultTextAndImages(p.Content)
				u.Images = append(u.Images, lifted...)
				if len(out) > kiroResultLimit {
					out = out[:kiroResultLimit] + "\n… (cut)"
				}
				if out == "" {
					out = "(no output)"
				}
				status := "success"
				if p.IsError {
					status = "error"
				}
				results = append(results, kiroToolResult{ToolUseID: kiroToolID(p.ToolUseID), Status: status, Content: []kiroText{{Text: out}}})
			}
		}
		u.Content = strings.Join(texts, "\n\n")
		if len(results) > 0 {
			u.Context = &kiroUserCtx{ToolResults: results}
		}
		if n := len(entries); n > 0 && entries[n-1].User != nil {
			prev := entries[n-1].User
			prev.Content = joinNonEmpty(prev.Content, u.Content)
			prev.Images = append(prev.Images, u.Images...)
			if u.Context != nil {
				if prev.Context == nil {
					prev.Context = &kiroUserCtx{}
				}
				prev.Context.ToolResults = append(prev.Context.ToolResults, results...)
			}
		} else {
			entries = append(entries, kiroEntry{User: u})
		}
	}
	// the conversation opens with something the user said: tool results with
	// no call before them go, and a reply the caller began with
	for len(entries) > 0 {
		if u := entries[0].User; u != nil {
			if u.Context != nil && u.Content == "" && len(u.Images) == 0 {
				entries = entries[1:]
				continue
			}
			if u.Context != nil {
				u.Context = nil
			}
			break
		}
		entries = entries[1:]
	}
	// and ends with it, the message being answered
	if n := len(entries); n == 0 || entries[n-1].User == nil {
		entries = append(entries, kiroEntry{User: user()})
	}
	// each call is answered in the message after it, and only calls are
	for i, e := range entries {
		u := e.User
		if u == nil {
			continue
		}
		var calls []kiroToolUse
		if i > 0 && entries[i-1].Asst != nil {
			calls = entries[i-1].Asst.ToolUses
		}
		var results []kiroToolResult
		if u.Context != nil {
			results = u.Context.ToolResults
		}
		answered := map[string]bool{}
		var kept []kiroToolResult
		for _, res := range results {
			if !answered[res.ToolUseID] && hasKiroCall(calls, res.ToolUseID) {
				answered[res.ToolUseID] = true
				kept = append(kept, res)
			}
		}
		for _, c := range calls {
			if !answered[c.ToolUseID] {
				answered[c.ToolUseID] = true
				kept = append(kept, kiroToolResult{ToolUseID: c.ToolUseID, Status: "error", Content: []kiroText{{Text: kiroNoResult}}})
			}
		}
		u.Context = nil
		if len(kept) > 0 {
			u.Context = &kiroUserCtx{ToolResults: kept}
		}
		if u.Content == "" && u.Context == nil {
			u.Content = kiroProceed
		}
	}
	// only the latest images are sent again, as Kiro's own agent does
	latest := -1
	for i := len(entries) - 1; i >= 0; i-- {
		if u := entries[i].User; u != nil && len(u.Images) > 0 {
			latest = i
			break
		}
	}
	for i := range entries {
		if u := entries[i].User; u != nil && i != latest {
			u.Images = nil
		}
	}
	// the instructions go at the head of the first message
	var system strings.Builder
	for _, b := range req.System {
		if strings.TrimSpace(b.Text) != "" {
			if system.Len() > 0 {
				system.WriteString("\n\n")
			}
			system.WriteString(b.Text)
		}
	}
	systemText := system.String()
	if thinking {
		systemText = fmt.Sprintf("<thinking_mode>enabled</thinking_mode><max_thinking_length>%d</max_thinking_length>", KiroThinkingBudget(effort)) +
			prefixNonEmpty("\n", systemText)
	}
	if systemText != "" {
		entries[0].User.Content = systemText + "\n\n" + entries[0].User.Content
	}
	// Kiro caches a prompt only up to a message marked for it
	if system.String() != "" {
		entries[0].User.CachePoint = &kiroCachePt{Type: "default"}
	}
	entries[len(entries)-1].User.CachePoint = &kiroCachePt{Type: "default"}

	// the caller's tools, and any the conversation used that it no longer
	// offers — Kiro rejects a history naming a tool it wasn't given
	current := entries[len(entries)-1].User
	var tools []kiroTool
	offered := map[string]bool{}
	for _, t := range req.Tools {
		kt := kiroTool{}
		kt.Spec.Name, kt.Spec.Description = kiroToolName(t.Name), t.Description
		if kt.Spec.Description == "" {
			kt.Spec.Description = t.Name
		}
		if len(t.InputSchema) > 0 {
			b, _ := json.Marshal(t.InputSchema)
			kt.Spec.InputSchema.JSON = b
		} else {
			kt.Spec.InputSchema.JSON = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		offered[kt.Spec.Name] = true
		tools = append(tools, kt)
	}
	for _, e := range entries {
		if e.Asst == nil {
			continue
		}
		for _, c := range e.Asst.ToolUses {
			if !offered[c.Name] {
				offered[c.Name] = true
				kt := kiroTool{}
				kt.Spec.Name, kt.Spec.Description = c.Name, "Tool"
				kt.Spec.InputSchema.JSON = json.RawMessage(`{"type":"object","properties":{}}`)
				tools = append(tools, kt)
			}
		}
	}
	if len(tools) > 0 {
		if current.Context == nil {
			current.Context = &kiroUserCtx{}
		}
		current.Context.Tools = tools
	}

	body := kiroRequestBody{
		ConversationState: kiroConversationState{
			ChatTriggerType: "MANUAL",
			AgentTaskType:   "vibe",
			ConversationID:  kiroUUID(),
			CurrentMessage:  kiroCurrentMessage{UserInputMessage: current},
			History:         entries[:len(entries)-1],
		},
		AgentMode:  "vibe",
		ProfileArn: profile,
	}
	return json.Marshal(body)
}

func kiroToolInput(v any) json.RawMessage {
	if v == nil {
		return json.RawMessage("{}")
	}
	b, err := json.Marshal(v)
	if err != nil || !strings.HasPrefix(strings.TrimSpace(string(b)), "{") {
		return json.RawMessage("{}")
	}
	return b
}

func kiroToolResultTextAndImages(v any) (string, []kiroImage) {
	blocks, ok := structuredToolResultBlocks(v)
	if !ok {
		return toolResultContentText(v, "[Attached image omitted]"), nil
	}
	var texts []string
	var images []kiroImage
	for _, block := range blocks {
		switch block.Type {
		case "text":
			if block.Text != "" {
				texts = append(texts, block.Text)
			}
		case "image":
			if block.Source != nil && block.Source.Type == "base64" && isMimePrefix(block.Source.MediaType, "image/") && block.Source.Data != "" {
				if _, err := base64.StdEncoding.Strict().DecodeString(block.Source.Data); err == nil {
					img := kiroImage{Format: kiroImageFormat(block.Source.MediaType)}
					img.Source.Bytes = block.Source.Data
					images = append(images, img)
					continue
				}
			}
			texts = append(texts, "[Attached image omitted]")
		}
	}
	return strings.Join(texts, "\n"), images
}

func kiroResultText(v any) string {
	return toolResultContentText(v, "[Attached image omitted]")
}

func hasKiroCall(calls []kiroToolUse, id string) bool {
	for _, c := range calls {
		if c.ToolUseID == id {
			return true
		}
	}
	return false
}

func joinNonEmpty(a, b string) string {
	if a == "" || b == "" {
		return a + b
	}
	return a + "\n\n" + b
}

func prefixNonEmpty(sep, s string) string {
	if s == "" {
		return ""
	}
	return sep + s
}

func kiroImageFormat(mediaType string) string {
	f := strings.TrimPrefix(strings.ToLower(mediaType), "image/")
	switch f {
	case "jpg":
		return "jpeg"
	case "", mediaType:
		return "png"
	}
	return f
}

func kiroUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func kiroRandomID() string {
	var b [18]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// ---- the reply -----------------------------------------------------------

type kiroFrame struct {
	headers map[string]string
	payload []byte
}

// readKiroFrame reads one message of an AWS event stream.
func readKiroFrame(r *bufio.Reader) (kiroFrame, error) {
	var prelude [12]byte
	if _, err := io.ReadFull(r, prelude[:]); err != nil {
		return kiroFrame{}, err
	}
	total := binary.BigEndian.Uint32(prelude[0:4])
	hlen := binary.BigEndian.Uint32(prelude[4:8])
	if total < 16 || total > 16<<20 || hlen > total-16 {
		return kiroFrame{}, errors.New("a malformed event stream")
	}
	rest := make([]byte, total-12)
	if _, err := io.ReadFull(r, rest); err != nil {
		return kiroFrame{}, err
	}
	f := kiroFrame{headers: map[string]string{}, payload: rest[hlen : len(rest)-4]}
	h := rest[:hlen]
	for len(h) > 0 {
		n := int(h[0])
		if len(h) < 2+n {
			break
		}
		name, typ := string(h[1:1+n]), h[1+n]
		h = h[2+n:]
		var size int
		switch typ {
		case 0, 1: // true, false
		case 2:
			size = 1
		case 3:
			size = 2
		case 4:
			size = 4
		case 5, 8:
			size = 8
		case 9:
			size = 16
		case 6, 7: // bytes, a string: a length, then it
			if len(h) < 2 {
				return f, nil
			}
			l := int(binary.BigEndian.Uint16(h))
			if len(h) < 2+l {
				return f, nil
			}
			if typ == 7 {
				f.headers[name] = string(h[2 : 2+l])
			}
			h = h[2+l:]
			continue
		default:
			return f, nil
		}
		if len(h) < size {
			return f, nil
		}
		h = h[size:]
	}
	return f, nil
}

type kiroEventKind int

const (
	kiroEvText kiroEventKind = iota
	kiroEvThink
	kiroEvSig
	kiroEvToolStart
	kiroEvToolArgs
	kiroEvUsage
	kiroEvStop
)

type kiroEvent struct {
	kind  kiroEventKind
	text  string
	id    string
	name  string
	usage UsageSnapshot
	stop  string
}

// kiroDecoder follows a reply: its text (whose thinking, asked for, comes
// first between <thinking> tags), its tool calls — each a run of frames
// naming it, the arguments in pieces — and what it says of itself.
type kiroDecoder struct {
	thinking bool
	think    kiroThinkParser
	names    map[string]string // the caller's name for a tool kiroToolName cut

	tool       string // the id of the call being streamed
	tools      int
	stop       string
	reported   bool // Kiro sent a tokenUsage for this reply
	usage      UsageSnapshot
	contextPct float64
	said       int
}

func (d *kiroDecoder) frame(f kiroFrame) ([]kiroEvent, string) {
	kind := f.headers[":event-type"]
	if f.headers[":message-type"] == "exception" || f.headers[":message-type"] == "error" {
		kind = f.headers[":exception-type"]
		if kind == "" {
			kind = f.headers[":error-code"]
		}
		return nil, kiroException(kind, f.payload)
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(f.payload, &m) != nil {
		return nil, ""
	}
	str := func(k string) string {
		var s string
		_ = json.Unmarshal(m[k], &s)
		return s
	}
	switch kind {
	case "assistantResponseEvent":
		text := str("content")
		d.said += len(text)
		if d.thinking {
			return d.think.feed(text), ""
		}
		if text != "" {
			return []kiroEvent{{kind: kiroEvText, text: text}}, ""
		}
	case "reasoningContentEvent":
		if t := str("text"); t != "" {
			d.said += len(t)
			return []kiroEvent{{kind: kiroEvThink, text: t}}, ""
		}
		if s := str("signature"); s != "" {
			return []kiroEvent{{kind: kiroEvSig, text: s}}, ""
		}
	case "toolUseEvent":
		id, name := str("toolUseId"), str("name")
		if n, ok := d.names[name]; ok {
			name = n
		}
		var evs []kiroEvent
		if id != "" && id != d.tool {
			evs = append(evs, d.think.end()...)
			d.tool = id
			d.tools++
			evs = append(evs, kiroEvent{kind: kiroEvToolStart, id: id, name: name})
		}
		if raw := m["input"]; len(raw) > 0 {
			var s string
			if json.Unmarshal(raw, &s) == nil {
				if s != "" {
					evs = append(evs, kiroEvent{kind: kiroEvToolArgs, text: s})
				}
			} else if string(raw) != "{}" && string(raw) != "null" {
				evs = append(evs, kiroEvent{kind: kiroEvToolArgs, text: string(raw)})
			}
			d.said += len(raw)
		}
		return evs, ""
	case "metadataEvent", "messageMetadataEvent":
		if s := str("stopReason"); s != "" {
			d.stop = s
		}
		var tu struct {
			Uncached   int     `json:"uncachedInputTokens"`
			Input      int     `json:"inputTokens"`
			Output     int     `json:"outputTokens"`
			CacheRead  int     `json:"cacheReadInputTokens"`
			CacheWrite int     `json:"cacheWriteInputTokens"`
			Pct        float64 `json:"contextUsagePercentage"`
		}
		if json.Unmarshal(m["tokenUsage"], &tu) == nil {
			d.reported = true
			in := tu.Uncached
			if in == 0 {
				in = tu.Input
			}
			d.usage.InputTokens += in
			d.usage.OutputTokens += tu.Output
			d.usage.CacheReadTokens += tu.CacheRead
			d.usage.CacheCreationToken += tu.CacheWrite
			if tu.Pct > 0 {
				d.contextPct = tu.Pct
			}
		}
	case "contextUsageEvent":
		var pct float64
		if json.Unmarshal(m["contextUsagePercentage"], &pct) == nil && pct > 0 {
			d.contextPct = pct
		}
	case "error", "throttlingError", "validationError", "serviceUnavailableError", "internalServerException":
		return nil, kiroException(kind, f.payload)
	}
	return nil, ""
}

// flush ends the reply's text.
func (d *kiroDecoder) flush() []kiroEvent { return d.think.end() }

// kiroException is what an error in the stream says.
func kiroException(kind string, payload []byte) string {
	var e struct {
		Message string `json:"message"`
		Upper   string `json:"Message"`
		Reason  string `json:"reason"`
	}
	_ = json.Unmarshal(payload, &e)
	msg := e.Message
	if msg == "" {
		msg = e.Upper
	}
	if msg == "" {
		msg = strings.TrimSpace(string(payload))
	}
	if e.Reason != "" {
		msg += " (" + e.Reason + ")"
	}
	switch {
	case strings.Contains(strings.ToLower(kind), "throttl"):
		return "rate limited: " + msg
	case kind != "":
		return kind + ": " + msg
	}
	return msg
}

// kiroThinkParser splits a reply that opens with <thinking>…</thinking> into
// its thinking and the text after, however the tags fall across pieces.
type kiroThinkParser struct {
	state int // 0: not yet known, 1: thinking, 2: text
	buf   string
	said  bool // of the thinking, which opens on a line of its own
}

const (
	kiroThinkOpen  = "<thinking>"
	kiroThinkClose = "</thinking>"
)

func (p *kiroThinkParser) feed(s string) []kiroEvent {
	p.buf += s
	var out []kiroEvent
	for {
		switch p.state {
		case 0:
			t := strings.TrimLeft(p.buf, " \t\r\n")
			if strings.HasPrefix(t, kiroThinkOpen) {
				p.buf, p.state = t[len(kiroThinkOpen):], 1
				continue
			}
			if len(t) < len(kiroThinkOpen) && strings.HasPrefix(kiroThinkOpen, t) {
				return out // may yet be the tag
			}
			p.state = 2
			continue
		case 1:
			if !p.said {
				if p.buf = strings.TrimLeft(p.buf, "\r\n"); p.buf == "" {
					return out
				}
			}
			if i := strings.Index(p.buf, kiroThinkClose); i >= 0 {
				if i > 0 {
					out = append(out, kiroEvent{kind: kiroEvThink, text: p.buf[:i]})
					p.said = true
				}
				p.buf, p.state = strings.TrimLeft(p.buf[i+len(kiroThinkClose):], "\r\n"), 2
				continue
			}
			keep := partialSuffix(p.buf, kiroThinkClose)
			if n := len(p.buf) - keep; n > 0 {
				out = append(out, kiroEvent{kind: kiroEvThink, text: p.buf[:n]})
				p.buf, p.said = p.buf[n:], true
			}
			return out
		default:
			if p.buf != "" {
				out = append(out, kiroEvent{kind: kiroEvText, text: p.buf})
				p.buf = ""
			}
			return out
		}
	}
}

func (p *kiroThinkParser) end() []kiroEvent {
	if p.buf == "" {
		return nil
	}
	kind := kiroEvText
	if p.state == 1 {
		kind = kiroEvThink
	}
	ev := kiroEvent{kind: kind, text: p.buf}
	p.buf = ""
	if p.state == 0 {
		p.state = 2
	}
	return []kiroEvent{ev}
}

// partialSuffix is how much of the end of s is the start of tag.
func partialSuffix(s, tag string) int {
	for n := min(len(tag)-1, len(s)); n > 0; n-- {
		if strings.HasSuffix(s, tag[:n]) {
			return n
		}
	}
	return 0
}

// kiroEventStream reads Kiro's reply and emits its events; it returns an
// error only for a stream that broke off or that Kiro itself failed.
func kiroEventStream(ctx context.Context, body io.Reader, thinking bool, names map[string]string, window int, emit func(kiroEvent) error) error {
	d := kiroDecoder{thinking: thinking, names: names}
	br := bufio.NewReaderSize(body, 64<<10)
	for {
		f, err := readKiroFrame(br)
		if err != nil {
			if errors.Is(err, io.EOF) || ctx.Err() != nil {
				break
			}
			return fmt.Errorf("the reply broke off: %w", err)
		}
		evs, msg := d.frame(f)
		for _, ev := range evs {
			if err := emit(ev); err != nil {
				return err
			}
		}
		if msg != "" {
			return errors.New(msg)
		}
	}
	for _, ev := range d.flush() {
		if err := emit(ev); err != nil {
			return err
		}
	}
	u := d.usage
	if u.InputTokens == 0 && d.contextPct > 0 && window > 0 {
		// Kiro says how full the context is rather than how many tokens
		u.InputTokens = int(d.contextPct / 100 * float64(window))
	}
	if u.OutputTokens == 0 {
		u.OutputTokens = (d.said + 3) / 4
	}
	// Kiro caches prompts (a repeated one is billed about half) but sends no
	// tokenUsage, so its cache is unknown, never zero.
	u.CacheUnknown = !d.reported
	stop := "end_turn"
	switch {
	case d.tools > 0:
		stop = "tool_use"
	case strings.EqualFold(d.stop, "MAX_TOKENS"):
		stop = "max_tokens"
	}
	u.StopReason = stop
	if err := emit(kiroEvent{kind: kiroEvUsage, usage: u}); err != nil {
		return err
	}
	return emit(kiroEvent{kind: kiroEvStop, stop: stop})
}

func writeAnthropicSSE(w io.Writer, event string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
		return err
	}
	return nil
}

// KiroStreamToAnthropicSSE translates Kiro's event stream into Anthropic
// Messages SSE events, which StreamAnthropicToGemini already understands.
func KiroStreamToAnthropicSSE(ctx context.Context, body io.Reader, w io.Writer, model string, thinking bool, names map[string]string, window int) error {
	id := "msg_" + kiroRandomID()
	if err := writeAnthropicSSE(w, "message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id": id, "type": "message", "role": "assistant", "model": model,
			"content": []any{}, "stop_reason": nil,
			"usage": map[string]int{"input_tokens": 0, "output_tokens": 0},
		},
	}); err != nil {
		return err
	}
	nextIndex := 0
	curIndex := -1
	blockType := ""
	closeBlock := func() error {
		if curIndex < 0 {
			return nil
		}
		err := writeAnthropicSSE(w, "content_block_stop", map[string]any{"type": "content_block_stop", "index": curIndex})
		curIndex, blockType = -1, ""
		return err
	}
	openBlock := func(kind string, block map[string]any) error {
		if curIndex >= 0 && blockType == kind {
			return nil
		}
		if err := closeBlock(); err != nil {
			return err
		}
		curIndex = nextIndex
		nextIndex++
		blockType = kind
		return writeAnthropicSSE(w, "content_block_start", map[string]any{
			"type": "content_block_start", "index": curIndex,
			"content_block": block,
		})
	}
	delta := func(d map[string]any) error {
		return writeAnthropicSSE(w, "content_block_delta", map[string]any{
			"type": "content_block_delta", "index": curIndex, "delta": d,
		})
	}
	var usage UsageSnapshot
	stop := "end_turn"
	err := kiroEventStream(ctx, body, thinking, names, window, func(ev kiroEvent) error {
		switch ev.kind {
		case kiroEvText:
			if ev.text == "" {
				return nil
			}
			if err := openBlock("text", map[string]any{"type": "text", "text": ""}); err != nil {
				return err
			}
			return delta(map[string]any{"type": "text_delta", "text": ev.text})
		case kiroEvThink:
			if ev.text == "" {
				return nil
			}
			if err := openBlock("thinking", map[string]any{"type": "thinking", "thinking": ""}); err != nil {
				return err
			}
			return delta(map[string]any{"type": "thinking_delta", "thinking": ev.text})
		case kiroEvSig:
			if ev.text == "" {
				return nil
			}
			if err := openBlock("thinking", map[string]any{"type": "thinking", "thinking": ""}); err != nil {
				return err
			}
			return delta(map[string]any{"type": "signature_delta", "signature": ev.text})
		case kiroEvToolStart:
			if err := closeBlock(); err != nil {
				return err
			}
			curIndex = nextIndex
			nextIndex++
			blockType = "tool_use"
			return writeAnthropicSSE(w, "content_block_start", map[string]any{
				"type": "content_block_start", "index": curIndex,
				"content_block": map[string]any{"type": "tool_use", "id": ev.id, "name": ev.name, "input": map[string]any{}},
			})
		case kiroEvToolArgs:
			if curIndex < 0 {
				return nil
			}
			return delta(map[string]any{"type": "input_json_delta", "partial_json": ev.text})
		case kiroEvUsage:
			usage = ev.usage
		case kiroEvStop:
			stop = ev.stop
		}
		return nil
	})
	if err != nil {
		_ = writeAnthropicSSE(w, "error", map[string]any{
			"type":  "error",
			"error": map[string]string{"type": "api_error", "message": err.Error()},
		})
		return nil
	}
	if err := closeBlock(); err != nil {
		return err
	}
	if err := writeAnthropicSSE(w, "message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": stop},
		"usage": map[string]any{
			"input_tokens":                usage.InputTokens,
			"output_tokens":               usage.OutputTokens,
			"cache_read_input_tokens":     usage.CacheReadTokens,
			"cache_creation_input_tokens": usage.CacheCreationToken,
			"cache_unknown":               usage.CacheUnknown,
		},
	}); err != nil {
		return err
	}
	return writeAnthropicSSE(w, "message_stop", map[string]any{"type": "message_stop"})
}

// KiroStreamToAnthropic reads a whole Kiro event stream into an Anthropic
// Messages response.
func KiroStreamToAnthropic(ctx context.Context, body io.Reader, model string, thinking bool, names map[string]string, window int) (*AnthropicResponse, error) {
	resp := &AnthropicResponse{ID: "msg_" + kiroRandomID(), Type: "message", Role: "assistant", Model: model}
	type toolState struct {
		id, name string
		args     strings.Builder
	}
	var tools []*toolState
	var current *toolState
	textIdx := -1
	thinkIdx := -1
	err := kiroEventStream(ctx, body, thinking, names, window, func(ev kiroEvent) error {
		switch ev.kind {
		case kiroEvText:
			if ev.text == "" {
				return nil
			}
			if textIdx < 0 {
				resp.Content = append(resp.Content, AnthropicContentBlock{Type: "text"})
				textIdx = len(resp.Content) - 1
			}
			resp.Content[textIdx].Text += ev.text
		case kiroEvThink:
			if ev.text == "" {
				return nil
			}
			if thinkIdx < 0 {
				resp.Content = append(resp.Content, AnthropicContentBlock{Type: "thinking"})
				thinkIdx = len(resp.Content) - 1
			}
			resp.Content[thinkIdx].Thinking += ev.text
		case kiroEvSig:
			if ev.text == "" {
				return nil
			}
			if thinkIdx < 0 {
				resp.Content = append(resp.Content, AnthropicContentBlock{Type: "thinking"})
				thinkIdx = len(resp.Content) - 1
			}
			resp.Content[thinkIdx].Signature += ev.text
		case kiroEvToolStart:
			current = &toolState{id: ev.id, name: ev.name}
			tools = append(tools, current)
		case kiroEvToolArgs:
			if current != nil {
				current.args.WriteString(ev.text)
			}
		case kiroEvUsage:
			resp.Usage = AnthropicUsage{
				InputTokens:              ev.usage.InputTokens,
				OutputTokens:             ev.usage.OutputTokens,
				CacheReadInputTokens:     ev.usage.CacheReadTokens,
				CacheCreationInputTokens: ev.usage.CacheCreationToken,
				CacheUnknown:             ev.usage.CacheUnknown,
			}
		case kiroEvStop:
			resp.StopReason = ev.stop
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, t := range tools {
		args := decodeToolArgs(t.args.String())
		resp.Content = append(resp.Content, AnthropicContentBlock{Type: "tool_use", ID: t.id, Name: t.name, Input: args})
	}
	if resp.StopReason == "" {
		resp.StopReason = "end_turn"
	}
	return resp, nil
}
