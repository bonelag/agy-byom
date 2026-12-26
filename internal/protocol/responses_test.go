package protocol

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"agy-byom/internal/config"
)

func TestGeminiToResponsesAndSubscriptionMode(t *testing.T) {
	req := &GeminiRequest{
		SystemInstruction: &GeminiContent{
			Parts: []GeminiPart{{Text: "Be concise."}},
		},
		Tools: []GeminiTool{{
			FunctionDeclarations: []GeminiFunctionDeclaration{{
				Name:        "read_file",
				Description: "Reads a file",
				Parameters: map[string]any{
					"type": "OBJECT",
					"properties": map[string]any{
						"paths": map[string]any{
							"type":     "ARRAY",
							"minItems": "1",
							"items":    map[string]any{"type": "STRING"},
						},
					},
				},
			}},
		}},
		Contents: []GeminiContent{{
			Role:  "user",
			Parts: []GeminiPart{{Text: "Read go.mod"}},
		}},
	}

	opts := ResponsesOptions{
		TranslateOptions: TranslateOptions{
			Model: config.ModelConfig{
				ID:            "gpt-5.4",
				Reasoning:     true,
				SupportsTools: true,
				MaxTokens:     32768,
				DefaultMaxOut: 16384,
				Thinking:      config.ThinkingConfig{DefaultLevel: "high"},
			},
			Stream:         true,
			PromptCache:    true,
			PromptCacheKey: "agy-byom-cache-1",
		},
		OfficialOpenAI: true,
		Subscription:   true,
	}

	out, err := GeminiToResponses(req, opts)
	if err != nil {
		t.Fatalf("GeminiToResponses: %v", err)
	}
	if out.Instructions != "" {
		t.Fatalf("expected empty instructions in subscription mode, got %q", out.Instructions)
	}
	if out.MaxOutputTokens != 0 {
		t.Fatalf("expected omitted max_output_tokens in subscription mode, got %d", out.MaxOutputTokens)
	}
	if out.PromptCacheKey != "agy-byom-cache-1" {
		t.Fatalf("expected prompt_cache_key preserved, got %q", out.PromptCacheKey)
	}
	if out.Reasoning == nil || out.Reasoning.Effort != "high" {
		t.Fatalf("expected reasoning effort high, got %+v", out.Reasoning)
	}
	firstMsg, ok := out.Input[0].(ResponsesInputMessage)
	if !ok || firstMsg.Role != "developer" || firstMsg.Content != "Be concise." {
		t.Fatalf("expected leading developer message, got %+v", out.Input[0])
	}
	if len(out.Tools) != 1 {
		t.Fatalf("expected 1 tool, got %d", len(out.Tools))
	}
	props := out.Tools[0].Parameters["properties"].(map[string]any)
	paths := props["paths"].(map[string]any)
	if minItems, ok := paths["minItems"].(int64); !ok || minItems != 1 {
		t.Fatalf("expected minItems normalized to int64(1), got %T(%v)", paths["minItems"], paths["minItems"])
	}
}

func TestResponsesInputTokenAccounting(t *testing.T) {
	for _, tc := range []struct {
		name, details           string
		ordinary, reads, writes int
	}{
		{"mixed lifetimes", `{"cached_tokens":4000,"cache_write_tokens":7000,"cache_write_tokens_details":{"ttl_30m_tokens":3000,"ttl_12h_tokens":4000}}`, 1000, 4000, 7000},
		{"reads only", `{"cached_tokens":4000}`, 8000, 4000, 0},
		{"writes only", `{"cache_write_tokens":7000}`, 5000, 0, 7000},
		{"no details", `null`, 12000, 0, 0},
		{"excess reads", `{"cached_tokens":13000,"cache_write_tokens":10}`, 0, 12000, 0},
		{"excess writes", `{"cached_tokens":4000,"cache_write_tokens":9000}`, 0, 4000, 8000},
		{"negative counts", `{"cached_tokens":-1,"cache_write_tokens":-2}`, 12000, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var resp ResponsesObject
			raw := `{"usage":{"input_tokens":12000,"output_tokens":25,"input_tokens_details":` + tc.details + `}}`
			if err := json.Unmarshal([]byte(raw), &resp); err != nil {
				t.Fatal(err)
			}
			out, usage, err := ResponsesUnaryToGemini(&resp, "openai/gpt-5.4", true)
			if err != nil {
				t.Fatal(err)
			}
			if usage.InputTokens != tc.ordinary || usage.CacheReadTokens != tc.reads || usage.CacheCreationToken != tc.writes {
				t.Errorf("ordinary/read/write = %d/%d/%d, want %d/%d/%d", usage.InputTokens, usage.CacheReadTokens, usage.CacheCreationToken, tc.ordinary, tc.reads, tc.writes)
			}
			m := out.UsageMetadata
			if m == nil || m.PromptTokenCount != 12000 || m.TotalTokenCount != 12025 || m.CachedContentTokenCount != tc.reads {
				t.Errorf("unexpected Gemini usage: %+v", m)
			}
		})
	}
}

func TestStreamResponsesToGeminiWithReasoningReplay(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"type":"response.created","response":{"id":"resp_1"}}`,
		`data: {"type":"response.reasoning_summary_text.delta","delta":"Checking file"}`,
		`data: {"type":"response.output_text.delta","delta":"Let me read it."}`,
		`data: {"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[{"type":"reasoning","id":"rs_1","encrypted_content":"enc_abc"},{"type":"function_call","call_id":"call_9","name":"read_file","arguments":"{\"path\":\"go.mod\"}"}],"usage":{"input_tokens":1000,"output_tokens":120,"input_tokens_details":{"cached_tokens":800},"output_tokens_details":{"reasoning_tokens":50}}}}`,
		`data: [DONE]`,
		``,
	}, "\n")

	var chunks []*GeminiResponse
	usage, err := StreamResponsesToGemini(strings.NewReader(sse), "openai/gpt-5.4", true, func(c *GeminiResponse) error {
		chunks = append(chunks, c)
		return nil
	})
	if err != nil {
		t.Fatalf("StreamResponsesToGemini: %v", err)
	}
	if usage.InputTokens != 200 || usage.CacheReadTokens != 800 || usage.OutputTokens != 120 || usage.ThoughtTokens != 50 {
		t.Fatalf("unexpected usage: %+v", usage)
	}
	var foundSig string
	var foundTool string
	for _, ch := range chunks {
		for _, cand := range ch.Candidates {
			if cand.Content == nil {
				continue
			}
			for _, p := range cand.Content.Parts {
				if p.FunctionCall != nil {
					foundTool = p.FunctionCall.Name
					foundSig = p.ThoughtSignature
				}
			}
		}
	}
	if foundTool != "read_file" {
		t.Fatalf("expected tool read_file, got %q", foundTool)
	}
	if foundSig != PlaceholderThoughtSignature {
		t.Fatalf("expected placeholder thought signature, got %q", foundSig)
	}
	replayReq := &GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "continue"}}}, {Role: "model", Parts: []GeminiPart{{FunctionCall: &GeminiFunctionCall{ID: "call_9", Name: "read_file", Args: map[string]any{"path": "go.mod"}}}}}, {Role: "user", Parts: []GeminiPart{{FunctionResponse: &GeminiFunctionResponse{ID: "call_9", Name: "read_file", Response: map[string]any{"output": "ok"}}}}}}}
	replayed, err := GeminiToResponses(replayReq, ResponsesOptions{TranslateOptions: TranslateOptions{Model: config.ModelConfig{ID: "gpt-5.4", SupportsTools: true}}})
	if err != nil {
		t.Fatal(err)
	}
	rawReplay, _ := json.Marshal(replayed.Input)
	if !strings.Contains(string(rawReplay), "enc_abc") || !strings.Contains(string(rawReplay), "call_9") {
		t.Fatalf("cached replay did not restore encrypted reasoning/call id: %s", rawReplay)
	}
}

func TestResponsesDedupesReplayedMessageAndSanitizesOrphans(t *testing.T) {
	replaySig := encodeResponsesReplaySig(
		json.RawMessage(`{"type":"function_call","call_id":"call_ok","name":"read_file","arguments":"{\"path\":\"a.go\"}"}`),
		[]json.RawMessage{
			json.RawMessage(`{"type":"reasoning","id":"rs_1","encrypted_content":"enc_1"}`),
			json.RawMessage(`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Checking file..."}]}`),
		},
	)
	req := &GeminiRequest{
		Contents: []GeminiContent{
			{Role: "user", Parts: []GeminiPart{{Text: "Inspect a.go"}}},
			{Role: "model", Parts: []GeminiPart{
				{Text: "Checking file..."},
				{ThoughtSignature: replaySig, FunctionCall: &GeminiFunctionCall{ID: "call_ok", Name: "read_file", Args: map[string]any{"path": "a.go"}}},
				// Orphan tool call (no matching FunctionResponse)
				{FunctionCall: &GeminiFunctionCall{ID: "call_orphan", Name: "run_cmd", Args: map[string]any{}}},
			}},
			{Role: "user", Parts: []GeminiPart{
				{FunctionResponse: &GeminiFunctionResponse{ID: "call_ok", Name: "read_file", Response: map[string]any{"output": "package a"}}},
				{FunctionResponse: &GeminiFunctionResponse{ID: "call_ghost", Name: "ghost", Response: map[string]any{"output": "nope"}}},
			}},
		},
	}
	out, err := GeminiToResponses(req, ResponsesOptions{
		TranslateOptions: TranslateOptions{Model: config.ModelConfig{ID: "gpt-5.4", SupportsTools: true}},
		OfficialOpenAI:   true,
	})
	if err != nil {
		t.Fatalf("GeminiToResponses: %v", err)
	}
	raw, _ := json.Marshal(out.Input)
	s := string(raw)
	if strings.Count(s, "Checking file...") != 1 {
		t.Fatalf("expected assistant message once (not duplicated), got input: %s", s)
	}
	if strings.Contains(s, "call_orphan") || strings.Contains(s, "call_ghost") {
		t.Fatalf("expected orphan tool calls/outputs stripped, got input: %s", s)
	}
	if !strings.Contains(s, "call_ok") {
		t.Fatalf("expected valid call_ok preserved, got input: %s", s)
	}

	// Verify incomplete max_output_tokens preserves generated text
	incResp, _, err := ResponsesUnaryToGemini(&ResponsesObject{
		ID:                "resp_inc",
		Status:            "incomplete",
		IncompleteDetails: &ResponsesIncompleteInfo{Reason: "max_output_tokens"},
		Output: []json.RawMessage{
			json.RawMessage(`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Partial answer"}]}`),
		},
	}, "openai/gpt-5.4", true)
	if err != nil {
		t.Fatalf("incomplete max_output_tokens should not error: %v", err)
	}
	if incResp.Candidates[0].FinishReason != "MAX_TOKENS" {
		t.Fatalf("expected MAX_TOKENS, got %q", incResp.Candidates[0].FinishReason)
	}
	if len(incResp.Candidates[0].Content.Parts) != 1 || incResp.Candidates[0].Content.Parts[0].Text != "Partial answer" {
		t.Fatalf("expected partial text preserved, got %+v", incResp.Candidates[0].Content.Parts)
	}
}

func TestResponsesReplayCacheEligibility(t *testing.T) {
	cases := []struct {
		name     string
		official bool
		prefix   []json.RawMessage
		want     bool
	}{
		{name: "nonofficial", official: false, prefix: []json.RawMessage{json.RawMessage(`{"type":"reasoning","encrypted_content":"secret"}`)}},
		{name: "empty prefix", official: true},
		{name: "empty encrypted content", official: true, prefix: []json.RawMessage{json.RawMessage(`{"type":"reasoning","encrypted_content":""}`)}},
		{name: "valid official encrypted reasoning", official: true, prefix: []json.RawMessage{json.RawMessage(`{"type":"reasoning","encrypted_content":"secret"}`)}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cache := NewReplayCache(16, 1<<20, time.Hour)
			output := append([]json.RawMessage(nil), tc.prefix...)
			output = append(output, json.RawMessage(`{"type":"function_call","call_id":"call_cache_test","name":"tool","arguments":"{}"}`))
			resp := &ResponsesObject{Status: "completed", Output: output}
			if _, _, err := extractResponsesCompletedParts(resp, tc.official, false, cache); err != nil {
				t.Fatal(err)
			}
			_, ok := cache.lookupResponses("call_cache_test", "tool", map[string]any{})
			if ok != tc.want {
				t.Fatalf("cache hit=%v, want %v", ok, tc.want)
			}
		})
	}
}

// Regression: an empty/keepalive-only/[DONE]-only/garbage-only Responses SSE
// stream must fail instead of emitting a successful empty STOP chunk.
func TestStreamResponsesToGeminiNoValidEventsFails(t *testing.T) {
	cases := []struct {
		name string
		sse  string
	}{
		{name: "empty body", sse: ""},
		{name: "keepalive and comments only", sse: ": keepalive\n\n: ping\n\n"},
		{name: "done only", sse: "data: [DONE]\n\n"},
		{name: "garbage only", sse: "data: {\"type\":\"response.created\"\ndata: not json at all\ndata: [DONE]\n"},
		{name: "unknown event types only", sse: "data: {}\ndata: {\"type\":\"response.in_progress\"}\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var chunks int
			_, err := StreamResponsesToGemini(strings.NewReader(tc.sse), "openai/gpt-5.4", false, func(c *GeminiResponse) error {
				chunks++
				return nil
			})
			if err == nil {
				t.Fatalf("expected error for stream without any valid event, got nil (chunks=%d)", chunks)
			}
			if chunks != 0 {
				t.Fatalf("expected no chunks emitted, got %d", chunks)
			}
		})
	}
}

func TestStreamResponsesToGeminiGarbageErrorIncludesTruncatedPayload(t *testing.T) {
	garbage := strings.Repeat("x", 500)
	_, err := StreamResponsesToGemini(strings.NewReader("data: "+garbage+"\n"), "openai/gpt-5.4", false, func(c *GeminiResponse) error {
		t.Fatal("no chunk may be emitted")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "last malformed payload") {
		t.Fatalf("expected malformed-payload error, got %v", err)
	}
	if strings.Contains(err.Error(), strings.Repeat("x", 201)) {
		t.Fatalf("malformed payload must be truncated to 200 chars: %v", err)
	}
}

// Deltas without response.completed keep the existing behaviour: partial
// content is emitted and the stream finishes with STOP.
func TestStreamResponsesToGeminiDeltasWithoutCompletedStillStops(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"type":"response.created","response":{"id":"resp_1"}}`,
		`data: {"type":"response.output_text.delta","delta":"Hel"}`,
		`data: {"type":"response.output_text.delta","delta":"lo"}`,
		`data: [DONE]`,
	}, "\n")
	var chunks []*GeminiResponse
	_, err := StreamResponsesToGemini(strings.NewReader(sse), "openai/gpt-5.4", false, func(c *GeminiResponse) error {
		chunks = append(chunks, c)
		return nil
	})
	if err != nil {
		t.Fatalf("partial stream must still succeed: %v", err)
	}
	if len(chunks) != 3 {
		t.Fatalf("expected 2 deltas + final stop, got %d chunks", len(chunks))
	}
	last := chunks[len(chunks)-1]
	if last.Candidates[0].FinishReason != "STOP" {
		t.Fatalf("expected STOP finish, got %q", last.Candidates[0].FinishReason)
	}
	if chunks[0].Candidates[0].Content.Parts[0].Text != "Hel" {
		t.Fatalf("unexpected first delta: %+v", chunks[0])
	}
}

// A malformed line among valid events is skipped; the stream still succeeds.
func TestStreamResponsesToGeminiSkipsMalformedLineButKeepsValidEvents(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"type":"response.created","response":{"id":"resp_1"}}`,
		`data: {"type":"response.output_text.delta","delta":`,
		`data: {"type":"response.output_text.delta","delta":"ok"}`,
		`data: {"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":1,"output_tokens":1}}}`,
		`data: [DONE]`,
	}, "\n")
	var text string
	_, err := StreamResponsesToGemini(strings.NewReader(sse), "openai/gpt-5.4", false, func(c *GeminiResponse) error {
		for _, cand := range c.Candidates {
			if cand.Content != nil {
				for _, p := range cand.Content.Parts {
					text += p.Text
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("valid events must survive a malformed line: %v", err)
	}
	if text != "ok" {
		t.Fatalf("expected delta text %q, got %q", "ok", text)
	}
}

// ---- outgoing tool-call normalization --------------------------------------

// Tool arguments must be normalized BEFORE the replay cache stores them, so
// replayed history keys match the normalized arguments delivered to the client.
func TestResponsesReplayCacheStoresNormalizedArgs(t *testing.T) {
	ctx := NewToolResponseContext(&GeminiRequest{
		Tools: []GeminiTool{{FunctionDeclarations: []GeminiFunctionDeclaration{{
			Name:       "call_mcp_tool",
			Parameters: objSchema(map[string]any{"Arguments": map[string]any{}}),
		}}}},
	})
	cache := NewReplayCache(16, 1<<20, time.Hour)
	resp := &ResponsesObject{
		ID:     "resp_norm",
		Status: "completed",
		Output: []json.RawMessage{
			json.RawMessage(`{"type":"reasoning","encrypted_content":"enc"}`),
			json.RawMessage(`{"type":"function_call","call_id":"call_norm1","name":"call_mcp_tool","arguments":"{\"Arguments\":\"{\\\"n\\\":2}\"}"}`),
		},
	}
	parts, _, err := extractResponsesCompletedParts(resp, true, false, cache, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) != 1 || parts[0].FunctionCall == nil {
		t.Fatalf("expected one function call part: %#v", parts)
	}
	args := parts[0].FunctionCall.Args
	m, ok := args["Arguments"].(map[string]any)
	if !ok || m["n"] != float64(2) {
		t.Fatalf("Arguments not normalized before delivery: %#v", args)
	}
	// The cache must hit with the delivered (normalized) args …
	if _, ok := cache.lookupResponses("call_norm1", "call_mcp_tool", args); !ok {
		t.Fatal("replay cache miss with normalized args")
	}
	// … and by call ID regardless of arg shape.
	if _, ok := cache.lookupResponses("call_norm1", "call_mcp_tool", map[string]any{"Arguments": `{"n":2}`}); !ok {
		t.Fatal("replay cache miss by call ID")
	}
}

func TestResponsesUnaryAndStreamNormalizeArtifactMetadata(t *testing.T) {
	callItem := json.RawMessage(`{"type":"function_call","call_id":"call_ws","name":"write_file","arguments":"{\"Path\":\"/repo/a.go\",\"Content\":\"x\",\"ArtifactMetadata\":{\"Summary\":\"s\"}}"}`)
	resp := &ResponsesObject{ID: "resp_ws", Status: "completed", Output: []json.RawMessage{callItem}}

	g, _, err := ResponsesUnaryToGemini(resp, "test/model", false, writeFileToolCtx())
	if err != nil {
		t.Fatal(err)
	}
	fc := g.Candidates[0].Content.Parts[0].FunctionCall
	if _, has := fc.Args["ArtifactMetadata"]; has {
		t.Fatalf("unary workspace write kept ArtifactMetadata: %#v", fc.Args)
	}
	if fc.ID != "call_ws" || fc.Args["Content"] != "x" {
		t.Fatalf("unary args mangled: %#v", fc.Args)
	}

	sse := "data: " + `{"type":"response.completed","response":{"id":"resp_ws","status":"completed","output":[` + string(callItem) + `]}}` + "\n\ndata: [DONE]\n"
	var calls []*GeminiFunctionCall
	_, err = StreamResponsesToGemini(strings.NewReader(sse), "test/model", false, func(c *GeminiResponse) error {
		for _, cand := range c.Candidates {
			if cand.Content == nil {
				continue
			}
			for _, p := range cand.Content.Parts {
				if p.FunctionCall != nil {
					calls = append(calls, p.FunctionCall)
				}
			}
		}
		return nil
	}, writeFileToolCtx())
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 streamed tool call, got %d", len(calls))
	}
	if _, has := calls[0].Args["ArtifactMetadata"]; has {
		t.Fatalf("streamed workspace write kept ArtifactMetadata: %#v", calls[0].Args)
	}
}

func TestResponsesOfficialOpenAIDirectVsCustomProxyEfforts(t *testing.T) {
	req := &GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "hi"}}}}}
	model := config.ModelConfig{
		ID:        "gpt-5.4",
		Reasoning: true,
		Thinking:  config.ThinkingConfig{Efforts: []string{"minimal", "low", "medium", "high", "xhigh", "max", "ultra"}},
	}

	for _, effort := range []string{"max", "ultra"} {
		officialOut, err := GeminiToResponses(req, ResponsesOptions{
			TranslateOptions: TranslateOptions{Model: model, EffortOverride: effort},
			OfficialOpenAI:   true,
		})
		if err != nil {
			t.Fatalf("official %s: %v", effort, err)
		}
		if officialOut.Reasoning == nil || officialOut.Reasoning.Effort != "xhigh" {
			t.Fatalf("official %s got %+v, want xhigh", effort, officialOut.Reasoning)
		}

		customOut, err := GeminiToResponses(req, ResponsesOptions{
			TranslateOptions: TranslateOptions{Model: model, EffortOverride: effort},
			OfficialOpenAI:   false,
		})
		if err != nil {
			t.Fatalf("custom %s: %v", effort, err)
		}
		if customOut.Reasoning == nil || customOut.Reasoning.Effort != effort {
			t.Fatalf("custom %s got %+v, want %s", effort, customOut.Reasoning, effort)
		}
	}
}

func TestExtractResponsesCompletedPartsSynthesizesEmptyCallIDAndCachesReplay(t *testing.T) {
	cache := NewReplayCache(16, 1<<20, time.Hour)
	resp := &ResponsesObject{
		ID:     "resp_empty_call_id",
		Status: "completed",
		Output: []json.RawMessage{
			json.RawMessage(`{"type":"reasoning","id":"rs_1","encrypted_content":"enc_empty_call"}`),
			json.RawMessage(`{"type":"function_call","call_id":"","name":"lookup","arguments":"{\"q\":\"a\"}"}`),
			json.RawMessage(`{"type":"function_call","call_id":"   ","name":"lookup","arguments":"{\"q\":\"b\"}"}`),
		},
	}

	parts, _, err := extractResponsesCompletedParts(resp, true, false, cache)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) != 2 || parts[0].FunctionCall == nil || parts[1].FunctionCall == nil {
		t.Fatalf("expected 2 function call parts, got %#v", parts)
	}
	cid0 := parts[0].FunctionCall.ID
	cid1 := parts[1].FunctionCall.ID
	if strings.TrimSpace(cid0) == "" || cid0 != deterministicToolID(0, 0, 0, "lookup") {
		t.Fatalf("first synthesized call_id mismatch: got %q, want %q", cid0, deterministicToolID(0, 0, 0, "lookup"))
	}
	if strings.TrimSpace(cid1) == "" || cid1 == cid0 {
		t.Fatalf("second synthesized call_id must be non-empty and distinct: %q vs %q", cid1, cid0)
	}

	sig, ok := cache.lookupResponses(cid0, "lookup", parts[0].FunctionCall.Args)
	if !ok {
		t.Fatalf("replay cache miss for synthesized call_id %q", cid0)
	}
	var callMap map[string]any
	if err := json.Unmarshal(sig.Call, &callMap); err != nil {
		t.Fatalf("unmarshal cached call: %v", err)
	}
	if callMap["call_id"] != cid0 {
		t.Fatalf("cached call_id mismatch: got %v, want %q", callMap["call_id"], cid0)
	}
}

func TestSanitizeResponsesInputDemotesDuplicateToolOutput(t *testing.T) {
	items := []any{
		ResponsesFunctionCallItem{Type: "function_call", CallID: "call_1", Name: "lookup", Arguments: "{}"},
		ResponsesFunctionOutputItem{Type: "function_call_output", CallID: "call_1", Output: "first"},
		ResponsesFunctionOutputItem{Type: "function_call_output", CallID: "call_1", Output: "duplicate"},
		map[string]any{"type": "function_call_output", "call_id": "call_1", "output": "third"},
	}

	out := sanitizeResponsesInput(items)
	if len(out) != 4 {
		t.Fatalf("expected 4 items (1 call + 1 kept output + 2 demoted user messages), got %d: %#v", len(out), out)
	}
	if _, ok := out[0].(ResponsesFunctionCallItem); !ok {
		t.Fatalf("expected first item to remain function_call, got %#v", out[0])
	}
	if firstOut, ok := out[1].(ResponsesFunctionOutputItem); !ok || firstOut.Output != "first" {
		t.Fatalf("expected first output kept, got %#v", out[1])
	}
	for idx, want := range map[int]string{2: "duplicate", 3: "third"} {
		msg, ok := out[idx].(ResponsesInputMessage)
		if !ok || msg.Role != "user" {
			t.Fatalf("duplicate output %d must be demoted to user message, got %#v", idx, out[idx])
		}
		txt, _ := msg.Content.(string)
		if !strings.HasPrefix(txt, "[Earlier tool result]\n") || !strings.Contains(txt, want) {
			t.Fatalf("demoted message %d content mismatch: %q", idx, txt)
		}
	}
}

func TestGeminiToResponsesCodexDemotesDuplicateToolOutputAsTypedMessage(t *testing.T) {
	req := &GeminiRequest{
		Contents: []GeminiContent{
			{Role: "user", Parts: []GeminiPart{{Text: "go"}}},
			{Role: "model", Parts: []GeminiPart{{FunctionCall: &GeminiFunctionCall{ID: "call_dup", Name: "lookup", Args: map[string]any{}}}}},
			{Role: "user", Parts: []GeminiPart{
				{FunctionResponse: &GeminiFunctionResponse{ID: "call_dup", Name: "lookup", Response: map[string]any{"output": "first"}}},
				{FunctionResponse: &GeminiFunctionResponse{ID: "call_dup", Name: "lookup", Response: map[string]any{"output": "duplicate"}}},
			}},
		},
	}

	out, err := GeminiToResponses(req, codexTestOptions())
	if err != nil {
		t.Fatalf("GeminiToResponses: %v", err)
	}
	var outputItems int
	var demotedFound bool
	for _, it := range out.Input {
		if fo, ok := it.(ResponsesFunctionOutputItem); ok && fo.CallID == "call_dup" {
			outputItems++
		}
		if msg, ok := it.(ResponsesInputMessage); ok && msg.Role == "user" && msg.Type == "message" {
			if parts, ok := msg.Content.([]ResponsesInputPart); ok {
				for _, p := range parts {
					if p.Type == "input_text" && strings.Contains(p.Text, "[Earlier tool result]") && strings.Contains(p.Text, "duplicate") {
						demotedFound = true
					}
				}
			}
		}
	}
	if outputItems != 1 {
		t.Fatalf("expected exactly 1 function_call_output for call_dup, got %d", outputItems)
	}
	if !demotedFound {
		t.Fatalf("expected Codex-typed demoted [Earlier tool result] user message, got %#v", out.Input)
	}
}
