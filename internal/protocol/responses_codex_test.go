package protocol

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

func codexTestOptions() ResponsesOptions {
	return ResponsesOptions{
		TranslateOptions: TranslateOptions{
			Model: config.ModelConfig{
				ID:            "gpt-5.3-codex",
				Reasoning:     true,
				SupportsTools: true,
				MaxTokens:     128000,
				DefaultMaxOut: 16384,
				Thinking:      config.ThinkingConfig{DefaultLevel: "medium"},
			},
			Stream:         false, // must be forced to true for the Codex backend
			PromptCache:    true,
			PromptCacheKey: "agy-byom-codex-1",
		},
		OfficialOpenAI: true,
		CodexBackend:   true,
	}
}

func TestGeminiToResponsesCodexBackend(t *testing.T) {
	temp := 0.7
	req := &GeminiRequest{
		SystemInstruction: &GeminiContent{Parts: []GeminiPart{{Text: "Be terse."}}},
		GenerationConfig:  &GeminiGenConfig{Temperature: &temp, MaxOutputTokens: 999},
		Tools: []GeminiTool{{
			FunctionDeclarations: []GeminiFunctionDeclaration{{
				Name: "grep_search",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query": map[string]any{"type": "string", "pattern": `^[\p{L}\P{C}]+$`},
						"plain": map[string]any{"type": "string", "pattern": "^[a-z]+$"},
						"nested": map[string]any{
							"type":  "array",
							"items": map[string]any{"type": "string", "pattern": `\p{Greek}+`},
						},
					},
				},
			}},
		}},
		Contents: []GeminiContent{
			{Role: "user", Parts: []GeminiPart{{Text: "hello"}}},
			{Role: "model", Parts: []GeminiPart{{Text: "hi there"}}},
		},
	}

	out, err := GeminiToResponses(req, codexTestOptions())
	if err != nil {
		t.Fatalf("GeminiToResponses: %v", err)
	}
	if !out.Stream {
		t.Fatal("codex backend must force stream=true")
	}
	if out.Store == nil || *out.Store {
		t.Fatal("codex backend must set store=false")
	}
	if out.Instructions != "Be terse." {
		t.Fatalf("system prompt must go to instructions, got %q", out.Instructions)
	}
	if out.MaxOutputTokens != 0 || out.Temperature != nil || out.TopP != nil {
		t.Fatalf("codex rejects sampling params: max=%d temp=%v topP=%v", out.MaxOutputTokens, out.Temperature, out.TopP)
	}
	if out.ParallelToolCalls != nil {
		t.Fatal("codex rejects parallel_tool_calls")
	}
	if out.Reasoning == nil || out.Reasoning.Effort != "medium" || out.Reasoning.Summary != "auto" {
		t.Fatalf("reasoning: %+v", out.Reasoning)
	}
	if len(out.Include) == 0 || out.Include[0] != "reasoning.encrypted_content" {
		t.Fatalf("include: %v", out.Include)
	}
	if out.PromptCacheKey != "agy-byom-codex-1" {
		t.Fatalf("prompt_cache_key: %q", out.PromptCacheKey)
	}

	// Typed message items with part arrays.
	if len(out.Input) != 2 {
		t.Fatalf("input items: %+v", out.Input)
	}
	first, ok := out.Input[0].(ResponsesInputMessage)
	if !ok || first.Type != "message" || first.Role != "user" {
		t.Fatalf("first item: %+v", out.Input[0])
	}
	parts, ok := first.Content.([]ResponsesInputPart)
	if !ok || len(parts) != 1 || parts[0].Type != "input_text" || parts[0].Text != "hello" {
		t.Fatalf("codex content must be typed parts: %+v", first.Content)
	}
	second := out.Input[1].(ResponsesInputMessage)
	if second.Role != "assistant" {
		t.Fatalf("assistant role: %+v", second)
	}
	aParts := second.Content.([]ResponsesInputPart)
	if aParts[0].Type != "output_text" {
		t.Fatalf("assistant parts must be output_text: %+v", aParts)
	}

	// Unicode property patterns stripped, plain patterns preserved.
	props := out.Tools[0].Parameters["properties"].(map[string]any)
	query := props["query"].(map[string]any)
	if _, has := query["pattern"]; has {
		t.Fatalf("\\p{}/\\P{} pattern must be stripped: %+v", query)
	}
	plain := props["plain"].(map[string]any)
	if plain["pattern"] != "^[a-z]+$" {
		t.Fatalf("plain pattern must survive: %+v", plain)
	}
	nested := props["nested"].(map[string]any)["items"].(map[string]any)
	if _, has := nested["pattern"]; has {
		t.Fatalf("nested unicode pattern must be stripped: %+v", nested)
	}
}

func TestGeminiToResponsesCodexInstructionPlacement(t *testing.T) {
	const (
		astra               = "gpt-6.2-astra"
		sol                 = "gpt-6.2-sol"
		first               = "  Answer in blue."
		last                = "Keep the original spacing.\n"
		joined              = first + "\n\n" + last
		user                = "Answer in red instead."
		defaultInstructions = "You are a helpful coding assistant."
	)
	multipart := &GeminiContent{Parts: []GeminiPart{{Text: first}, {Text: " \t"}, {Text: last}}}
	blank := &GeminiContent{Parts: []GeminiPart{{Text: " \t"}}}
	conversation := []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: user}}}}
	typed := func(role, text string) ResponsesInputMessage {
		return ResponsesInputMessage{Type: "message", Role: role, Content: []ResponsesInputPart{{Type: "input_text", Text: text}}}
	}
	userOnly := []any{typed("user", user)}
	prefixed := []any{typed("developer", joined), typed("user", user)}
	for _, tc := range []struct {
		name, model             string
		codex, cache, skipCache bool
		system                  *GeminiContent
		contents                []GeminiContent
		instructions            string
		input                   []any
	}{
		{"astra", astra, true, true, false, multipart, conversation, defaultInstructions, prefixed},
		{"sol", sol, true, true, false, multipart, conversation, defaultInstructions, prefixed},
		{"6.3", "gpt-6.3-astra", true, true, false, multipart, conversation, defaultInstructions, prefixed},
		{"numeric minor", "gpt-6.10-next", true, true, false, multipart, conversation, defaultInstructions, prefixed},
		{"future major", "gpt-7", true, true, false, multipart, conversation, defaultInstructions, prefixed},
		{"future snapshot", "gpt-10.1-new-2027-01-01", true, true, false, multipart, conversation, defaultInstructions, prefixed},
		{"bad version", "gpt-6.3x-astra", true, true, false, multipart, conversation, joined, userOnly},
		{"lookalike", "vendor/gpt-7", true, true, false, multipart, conversation, joined, userOnly},
		{"future cache disabled", "gpt-7", true, false, false, multipart, conversation, joined, userOnly},
		{"future compaction", "gpt-7", true, true, true, multipart, conversation, joined, userOnly},
		{"other model", "gpt-6.1-terra", true, true, false, multipart, conversation, joined, userOnly},
		{"similar model name", astra + "-preview", true, true, false, multipart, conversation, joined, userOnly},
		{"cache disabled", astra, true, false, false, multipart, conversation, joined, userOnly},
		{"cache skipped", sol, true, true, true, multipart, conversation, joined, userOnly},
		{"regular Responses", sol, false, true, false, multipart, conversation, joined, []any{ResponsesInputMessage{Role: "user", Content: user}}},
		{"unchanged default", astra, true, true, false, &GeminiContent{Parts: []GeminiPart{{Text: defaultInstructions}}}, conversation, defaultInstructions, userOnly},
		{"blank system", astra, true, true, false, blank, conversation, defaultInstructions, userOnly},
		{"system only", sol, true, true, false, multipart, nil, defaultInstructions, []any{typed("developer", joined), typed("user", "Hello")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := codexTestOptions()
			opts.Model.ID = tc.model
			opts.CodexBackend, opts.PromptCache, opts.SkipCache = tc.codex, tc.cache, tc.skipCache
			out, err := GeminiToResponses(&GeminiRequest{SystemInstruction: tc.system, Contents: tc.contents}, opts)
			if err != nil {
				t.Fatal(err)
			}
			if out.Instructions != tc.instructions {
				t.Errorf("instructions = %q, want %q", out.Instructions, tc.instructions)
			}
			if !reflect.DeepEqual(out.Input, tc.input) {
				t.Errorf("input = %#v, want %#v", out.Input, tc.input)
			}
		})
	}

	t.Run("composes model system prompt into developer prefix", func(t *testing.T) {
		opts := codexTestOptions()
		opts.Model.ID = astra
		opts.Model.SystemPrompt = "  Model-specific Codex rule.  "
		out, err := GeminiToResponses(&GeminiRequest{
			SystemInstruction: &GeminiContent{Parts: []GeminiPart{{Text: "IDE system rule."}}},
			Contents:          conversation,
		}, opts)
		if err != nil {
			t.Fatal(err)
		}
		if out.Instructions != defaultInstructions {
			t.Errorf("instructions = %q, want %q", out.Instructions, defaultInstructions)
		}
		want := []any{typed("developer", "IDE system rule.\n\nModel-specific Codex rule."), typed("user", user)}
		if !reflect.DeepEqual(out.Input, want) {
			t.Errorf("input = %#v, want %#v", out.Input, want)
		}
	})
}

func TestGeminiToResponsesCodexDefaults(t *testing.T) {
	out, err := GeminiToResponses(&GeminiRequest{}, codexTestOptions())
	if err != nil {
		t.Fatalf("GeminiToResponses: %v", err)
	}
	if out.Instructions != "You are a helpful coding assistant." {
		t.Fatalf("default instructions: %q", out.Instructions)
	}
	if len(out.Input) != 1 {
		t.Fatalf("fallback input: %+v", out.Input)
	}
	msg := out.Input[0].(ResponsesInputMessage)
	if msg.Type != "message" || msg.Role != "user" {
		t.Fatalf("fallback message: %+v", msg)
	}
	parts := msg.Content.([]ResponsesInputPart)
	if parts[0].Text != "Hello" || parts[0].Type != "input_text" {
		t.Fatalf("fallback parts: %+v", parts)
	}
}

func TestGeminiToResponsesCodexReplaySanitization(t *testing.T) {
	// Replayed reasoning + function_call with server IDs and an item_reference.
	reasoningRaw, _ := json.Marshal(map[string]any{
		"type": "reasoning", "id": "rs_abc123", "encrypted_content": "enc-1",
	})
	callRaw, _ := json.Marshal(map[string]any{
		"type": "function_call", "id": "fc_abc123", "call_id": "call_1", "name": "ping", "arguments": "{}",
	})
	sig := encodeResponsesReplaySig(callRaw, []json.RawMessage{reasoningRaw})

	req := &GeminiRequest{
		Contents: []GeminiContent{
			{Role: "user", Parts: []GeminiPart{{Text: "ping"}}},
			{Role: "model", Parts: []GeminiPart{{Text: "calling", ThoughtSignature: sig, FunctionCall: &GeminiFunctionCall{ID: "call_1", Name: "ping", Args: map[string]any{}}}}},
			{Role: "user", Parts: []GeminiPart{{FunctionResponse: &GeminiFunctionResponse{ID: "call_1", Name: "ping", Response: map[string]any{"ok": true}}}}},
		},
	}
	out, err := GeminiToResponses(req, codexTestOptions())
	if err != nil {
		t.Fatalf("GeminiToResponses: %v", err)
	}
	for _, it := range out.Input {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if m["type"] == "item_reference" {
			t.Fatal("item_reference must be dropped")
		}
		if id, _ := m["id"].(string); isCodexServerItemID(id) {
			t.Fatalf("server id not stripped: %+v", m)
		}
		if m["type"] == "function_call" && m["call_id"] != "call_1" {
			t.Fatalf("call_id must be preserved: %+v", m)
		}
	}
	// Direct helper coverage for item_reference + msg_/resp_ ids.
	items := []any{
		map[string]any{"type": "item_reference", "id": "msg_1"},
		map[string]any{"type": "message", "id": "msg_2", "role": "assistant"},
		map[string]any{"type": "reasoning", "id": "resp_3"},
		map[string]any{"type": "function_call", "id": "local-id", "call_id": "c1"},
	}
	clean := sanitizeCodexReplayItems(items)
	if len(clean) != 3 {
		t.Fatalf("expected item_reference dropped, got %+v", clean)
	}
	for _, it := range clean {
		m := it.(map[string]any)
		if id, _ := m["id"].(string); isCodexServerItemID(id) {
			t.Fatalf("id not stripped: %+v", m)
		}
	}
	if clean[2].(map[string]any)["id"] != "local-id" {
		t.Fatal("non-server id must survive")
	}
}

func TestCollectResponsesSSECompleted(t *testing.T) {
	sse := "event: response.created\n" +
		`data: {"type":"response.created","response":{"id":"resp_1","model":"gpt-5.3-codex","status":"in_progress"}}` + "\n\n" +
		`data: {"type":"response.output_text.delta","delta":"po"}` + "\n\n" +
		`data: {"type":"response.output_text.delta","delta":"ng"}` + "\n\n" +
		`data: {"type":"response.completed","response":{"id":"resp_1","model":"gpt-5.3-codex","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"pong"}]}],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}}` + "\n\n" +
		"data: [DONE]\n\n"
	obj, err := CollectResponsesSSE(strings.NewReader(sse))
	if err != nil {
		t.Fatalf("CollectResponsesSSE: %v", err)
	}
	if obj.ID != "resp_1" || obj.Status != "completed" || obj.Usage == nil || obj.Usage.OutputTokens != 2 {
		t.Fatalf("completed object: %+v", obj)
	}
	g, usage, err := ResponsesUnaryToGemini(obj, "gpt-5.3-codex", true)
	if err != nil || !strings.Contains(g.Candidates[0].Content.Parts[0].Text, "pong") || usage.OutputTokens != 2 {
		t.Fatalf("unary conversion: %+v usage=%+v err=%v", g, usage, err)
	}
}

func TestCollectResponsesSSEDeltaSynthesis(t *testing.T) {
	sse := `data: {"type":"response.created","response":{"id":"resp_2","model":"m"}}` + "\n\n" +
		`data: {"type":"response.output_text.delta","delta":"hel"}` + "\n\n" +
		`data: {"type":"response.output_text.delta","delta":"lo"}` + "\n\n" +
		"data: [DONE]\n\n"
	obj, err := CollectResponsesSSE(strings.NewReader(sse))
	if err != nil {
		t.Fatalf("CollectResponsesSSE: %v", err)
	}
	if obj.ID != "resp_2" || obj.Status != "completed" || len(obj.Output) != 1 {
		t.Fatalf("synthesized object: %+v", obj)
	}
	var item ResponsesOutputItem
	if err := json.Unmarshal(obj.Output[0], &item); err != nil {
		t.Fatalf("output item: %v", err)
	}
	if item.Type != "message" || item.Content[0].Text != "hello" {
		t.Fatalf("synthesized text: %+v", item)
	}
}

func TestCollectResponsesSSEErrors(t *testing.T) {
	failed := `data: {"type":"response.failed","response":{"error":{"code":"server_error","message":"upstream blew up"}}}` + "\n\n"
	if _, err := CollectResponsesSSE(strings.NewReader(failed)); err == nil || !strings.Contains(err.Error(), "upstream blew up") {
		t.Fatalf("failed event: %v", err)
	}
	errEv := `data: {"type":"error","error":{"code":"rate_limit","message":"slow down"}}` + "\n\n"
	if _, err := CollectResponsesSSE(strings.NewReader(errEv)); err == nil || !strings.Contains(err.Error(), "slow down") {
		t.Fatalf("error event: %v", err)
	}
	if _, err := CollectResponsesSSE(strings.NewReader("data: [DONE]\n\n")); err == nil || !strings.Contains(err.Error(), "without response.completed") {
		t.Fatalf("empty stream: %v", err)
	}
}
