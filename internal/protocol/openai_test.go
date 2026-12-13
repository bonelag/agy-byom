package protocol

import (
	"encoding/json"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

func TestMultimediaToolResponseOrdering(t *testing.T) {
	const imageData = "FAKE_IMAGE_BASE64_123456"
	const videoData = "FAKE_VIDEO_BASE64_123456"
	req := &GeminiRequest{Contents: []GeminiContent{
		{Role: "user", Parts: []GeminiPart{{Text: "Inspect files"}}},
		{Role: "model", Parts: []GeminiPart{
			{FunctionCall: &GeminiFunctionCall{ID: "call-one", Name: "one", Args: map[string]any{}}},
			{FunctionCall: &GeminiFunctionCall{ID: "call-two", Name: "two", Args: map[string]any{}}},
		}},
		{Role: "user", Parts: []GeminiPart{
			{Text: "sibling before"},
			{FunctionResponse: &GeminiFunctionResponse{ID: "call-one", Name: "one", Response: map[string]any{"result": "first"}, Parts: []GeminiPart{
				{Text: "nested text"}, {InlineData: &GeminiInlineData{MimeType: "image/png", Data: imageData}},
				{InlineData: &GeminiInlineData{MimeType: "video/mp4", Data: videoData}},
			}}},
			{FunctionResponse: &GeminiFunctionResponse{ID: "call-two", Name: "two", Response: map[string]any{"result": "second"}}},
			{Text: "sibling after"},
		}},
	}}
	for _, tc := range []struct {
		name      string
		inputs    []string
		wantImage bool
	}{
		{"text-only", []string{"text"}, false},
		{"image-capable", []string{"text", "image"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := TranslateOptions{Model: config.ModelConfig{ID: "test", SupportsTools: true, Inputs: tc.inputs}}
			chat, err := GeminiToOpenAI(req, opts)
			if err != nil {
				t.Fatal(err)
			}
			roles := make([]string, 0, len(chat.Messages))
			for _, msg := range chat.Messages {
				roles = append(roles, msg.Role)
			}
			if got := strings.Join(roles, ","); got != "user,assistant,tool,tool,user" {
				t.Errorf("chat message order = %s", got)
			}
			responses, err := GeminiToResponses(req, ResponsesOptions{TranslateOptions: opts})
			if err != nil {
				t.Fatal(err)
			}
			var types []string
			for _, item := range responses.Input {
				switch value := item.(type) {
				case ResponsesInputMessage:
					types = append(types, value.Role)
				case ResponsesFunctionCallItem:
					types = append(types, value.Type)
				case ResponsesFunctionOutputItem:
					types = append(types, value.Type)
				default:
					types = append(types, "unexpected")
				}
			}
			if got := strings.Join(types, ","); got != "user,function_call,function_call,function_call_output,function_call_output,user" {
				t.Errorf("responses input order = %s", got)
			}
			for name, value := range map[string]any{"chat": chat.Messages, "responses": responses.Input} {
				raw, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				wire := string(raw)
				for _, text := range []string{"sibling before", "sibling after", "nested text", "first", "second"} {
					if !strings.Contains(wire, text) {
						t.Errorf("%s lost %q: %s", name, text, wire)
					}
				}
				if strings.Contains(wire, videoData) || strings.Contains(wire, imageData) != tc.wantImage {
					t.Errorf("%s did not respect media capabilities: %s", name, wire)
				}
			}
		})
	}
}

func TestGeminiToOpenAIRequestAndStream(t *testing.T) {
	model := config.ModelConfig{
		ID:            "gpt-5-mini",
		SupportsTools: true,
		Reasoning:     true,
		MaxTokens:     65536,
		DefaultMaxOut: 16384,
		Thinking:      config.ThinkingConfig{Mode: "anthropic-adaptive", DefaultLevel: "high"},
	}

	req := &GeminiRequest{
		SystemInstruction: &GeminiContent{Parts: []GeminiPart{{Text: "Be concise."}}},
		Tools: []GeminiTool{{
			FunctionDeclarations: []GeminiFunctionDeclaration{{
				Name:       "read_file",
				Parameters: map[string]any{"type": "OBJECT", "properties": map[string]any{"path": map[string]any{"type": "STRING"}}},
			}},
		}},
		Contents: []GeminiContent{
			{Role: "user", Parts: []GeminiPart{{Text: "Check main.go"}}},
		},
	}

	oReq, err := GeminiToOpenAI(req, TranslateOptions{Model: model, Stream: true})
	if err != nil {
		t.Fatalf("GeminiToOpenAI: %v", err)
	}
	if oReq.Model != "gpt-5-mini" || len(oReq.Messages) != 2 || len(oReq.Tools) != 1 || oReq.ReasoningEffort != "high" {
		t.Fatalf("unexpected openai request: %+v", oReq)
	}

	sse := strings.Join([]string{
		`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"reasoning_content":"Thinking..."}}]}`,
		`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"content":"Done"}}]}`,
		`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":"}}]}}]}`,
		`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"main.go\"}"}}]}}]}`,
		`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":100,"completion_tokens":25,"prompt_tokens_details":{"cached_tokens":60}}}`,
		`data: [DONE]`,
	}, "\n")

	var chunks []*GeminiResponse
	usage, err := StreamOpenAIToGemini(strings.NewReader(sse), "oai/gpt-5-mini", func(c *GeminiResponse) error {
		chunks = append(chunks, c)
		return nil
	})
	if err != nil {
		t.Fatalf("StreamOpenAIToGemini: %v", err)
	}
	if len(chunks) != 4 {
		t.Fatalf("expected 4 chunks (thought, text, tool_call, stop), got %d", len(chunks))
	}
	fc := chunks[2].Candidates[0].Content.Parts[0].FunctionCall
	if fc == nil || fc.Name != "read_file" || fc.Args["path"] != "main.go" {
		t.Fatalf("unexpected assembled tool call: %+v", fc)
	}
	if usage.CacheReadTokens != 60 || usage.InputTokens != 40 || usage.OutputTokens != 25 {
		t.Fatalf("unexpected usage split: %+v", usage)
	}
}

func TestOpenAISanitizeToolPairsAndNonContiguousIndices(t *testing.T) {
	model := config.ModelConfig{ID: "gpt-5-mini", SupportsTools: true, MaxTokens: 32768}
	req := &GeminiRequest{
		Contents: []GeminiContent{
			{Role: "user", Parts: []GeminiPart{
				{FunctionResponse: &GeminiFunctionResponse{ID: "orphan_call", Name: "read_file", Response: map[string]any{"output": "ok"}}},
				{InlineData: &GeminiInlineData{MimeType: "video/mp4", Data: "AAAA"}},
			}},
		},
	}
	oReq, err := GeminiToOpenAI(req, TranslateOptions{Model: model})
	if err != nil {
		t.Fatalf("GeminiToOpenAI: %v", err)
	}
	for _, m := range oReq.Messages {
		if m.Role == "tool" {
			t.Fatalf("expected orphan tool response to be neutralized to user prose, got %+v", m)
		}
	}
	if len(oReq.Messages) == 0 {
		t.Fatalf("expected video notice + orphan prose messages, got 0")
	}

	// Non-contiguous tool index (e.g. index 5) must still emit tool call
	sse := strings.Join([]string{
		`data: {"id":"c2","choices":[{"index":0,"delta":{"tool_calls":[{"index":5,"id":"call_5","type":"function","function":{"name":"ping","arguments":"{}"}}]}}]}`,
		`data: {"id":"c2","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`,
	}, "\n")
	var gotTool *GeminiFunctionCall
	_, err = StreamOpenAIToGemini(strings.NewReader(sse), "oai/gpt-5-mini", func(c *GeminiResponse) error {
		for _, cand := range c.Candidates {
			if cand.Content != nil {
				for _, p := range cand.Content.Parts {
					if p.FunctionCall != nil {
						gotTool = p.FunctionCall
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("stream error: %v", err)
	}
	if gotTool == nil || gotTool.Name != "ping" || gotTool.ID != "call_5" {
		t.Fatalf("expected non-contiguous index 5 tool call to be emitted, got %+v", gotTool)
	}
}
func TestOpenAIStreamUpstreamErrorEvent(t *testing.T) {
	cases := []struct {
		name    string
		sse     string
		wantMsg string
	}{
		{
			name: "error event mid-stream",
			sse: strings.Join([]string{
				`data: {"id":"c1","choices":[{"index":0,"delta":{"content":"partial answer"}}]}`,
				`data: {"error":{"message":"Rate limit reached","type":"rate_limit_error","code":"rate_limit_exceeded"}}`,
				`data: [DONE]`,
			}, "\n"),
			wantMsg: "Rate limit reached",
		},
		{
			name: "error event at stream start",
			sse: strings.Join([]string{
				`data: {"error":{"message":"content filtered","type":"content_filter","code":400}}`,
				`data: [DONE]`,
			}, "\n"),
			wantMsg: "content filtered",
		},
		{
			name:    "error event without DONE sentinel",
			sse:     `data: {"error":{"message":"upstream crashed"}}`,
			wantMsg: "upstream crashed",
		},
		{
			name:    "error event with empty message still fails",
			sse:     `data: {"error":{"type":"server_error"}}`,
			wantMsg: "server_error",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stopChunks int
			_, err := StreamOpenAIToGemini(strings.NewReader(tc.sse), "oai/gpt-5-mini", func(c *GeminiResponse) error {
				for _, cand := range c.Candidates {
					if cand.FinishReason != "" {
						stopChunks++
					}
				}
				return nil
			})
			if err == nil {
				t.Fatalf("expected error for upstream error event, got nil")
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("expected error to carry upstream message %q, got %v", tc.wantMsg, err)
			}
			if stopChunks != 0 {
				t.Fatalf("expected no STOP chunk after upstream error, got %d", stopChunks)
			}
		})
	}
}

func TestOpenAIStreamGarbageOnlyFails(t *testing.T) {
	cases := []struct {
		name string
		sse  string
	}{
		{
			name: "only malformed JSON lines",
			sse: strings.Join([]string{
				`data: {"choices":[{"delta":`,
				`data: not json at all`,
				`data: [DONE]`,
			}, "\n"),
		},
		{
			name: "empty stream",
			sse:  "",
		},
		{
			name: "only comments and keepalives",
			sse:  ": keepalive\n\n: ping\n\ndata: [DONE]\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var chunks int
			_, err := StreamOpenAIToGemini(strings.NewReader(tc.sse), "oai/gpt-5-mini", func(c *GeminiResponse) error {
				chunks++
				return nil
			})
			if err == nil {
				t.Fatalf("expected error for stream without any valid chunk, got nil (chunks=%d)", chunks)
			}
			if chunks != 0 {
				t.Fatalf("expected no chunks emitted for garbage-only stream, got %d", chunks)
			}
		})
	}
}

func TestOpenAIStreamSkipsMalformedLineButKeepsValidChunks(t *testing.T) {
	sse := strings.Join([]string{
		`: provider keepalive comment`,
		``,
		`data: {"id":"c9","choices":[{"index":0,"delta":{"content":"Hello"}}]}`,
		`data: {"broken json`,
		`data: {"id":"c9","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		`data: [DONE]`,
	}, "\n")
	var text string
	var finish string
	_, err := StreamOpenAIToGemini(strings.NewReader(sse), "oai/gpt-5-mini", func(c *GeminiResponse) error {
		for _, cand := range c.Candidates {
			if cand.FinishReason != "" {
				finish = cand.FinishReason
			}
			if cand.Content != nil {
				for _, p := range cand.Content.Parts {
					text += p.Text
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("expected malformed line to be skipped when valid chunks exist, got %v", err)
	}
	if text != "Hello" || finish != "STOP" {
		t.Fatalf("unexpected stream result: text=%q finish=%q", text, finish)
	}
}

func TestValidateOpenAIUnaryError(t *testing.T) {
	if err := ValidateOpenAIUnary(&OpenAIResponse{
		Error: &OpenAIError{Message: "model overloaded", Type: "server_error", Code: 503},
	}); err == nil || !strings.Contains(err.Error(), "model overloaded") {
		t.Fatalf("expected unary error body to be reported, got %v", err)
	}
	if err := ValidateOpenAIUnary(&OpenAIResponse{ID: "c1", Choices: []OpenAIChoice{{FinishReason: "stop"}}}); err != nil {
		t.Fatalf("expected normal unary response to pass validation, got %v", err)
	}
	if err := ValidateOpenAIUnary(nil); err != nil {
		t.Fatalf("expected nil response to pass validation, got %v", err)
	}
}

// ---- outgoing tool-call normalization --------------------------------------

func TestOpenAIUnaryToGeminiNormalizesToolArgs(t *testing.T) {
	resp := &OpenAIResponse{
		ID: "chatcmpl_norm",
		Choices: []OpenAIChoice{{
			FinishReason: "tool_calls",
			Message: &OpenAIRespMsg{
				Role: "assistant",
				ToolCalls: []OpenAIToolCall{{
					ID:   "call_ws",
					Type: "function",
					Function: OpenAIFunctionCall{
						Name:      "write_file",
						Arguments: `{"Path":"/repo/x.md","Content":"{\"a\":1}","ArtifactMetadata":{"Summary":"s"}}`,
					},
				}},
			},
		}},
	}
	g, _ := OpenAIUnaryToGemini(resp, "test/model", writeFileToolCtx())
	fc := g.Candidates[0].Content.Parts[0].FunctionCall
	if _, has := fc.Args["ArtifactMetadata"]; has {
		t.Fatalf("workspace write kept ArtifactMetadata: %#v", fc.Args)
	}
	if fc.Args["Content"] != `{"a":1}` {
		t.Fatalf("explicit string Content coerced: %#v", fc.Args["Content"])
	}
}

func TestStreamOpenAIToGeminiNormalizesToolArgs(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"id":"c_norm","choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_mcp","function":{"name":"call_mcp_tool","arguments":"{\"Arguments\":\"{\\\"n\\\":2}\"}"}}]}}]}`,
		`data: {"id":"c_norm","choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`,
	}, "\n")
	var calls []*GeminiFunctionCall
	_, err := StreamOpenAIToGemini(strings.NewReader(sse), "test/model", func(c *GeminiResponse) error {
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
		t.Fatalf("expected 1 tool call, got %d", len(calls))
	}
	m, ok := calls[0].Args["Arguments"].(map[string]any)
	if !ok || m["n"] != float64(2) {
		t.Fatalf("stringified Arguments not coerced on stream: %#v", calls[0].Args)
	}
}

func TestOpenAIRequestUsesOnlyAssistantThoughtWithPairedTools(t *testing.T) {
	model := config.ModelConfig{ID: "model", PreserveReasoning: true, SupportsTools: true}
	req := &GeminiRequest{Contents: []GeminiContent{
		{Role: "model", Parts: []GeminiPart{
			{Text: "think ", Thought: true}, {Text: "first", Thought: true},
			{FunctionCall: &GeminiFunctionCall{ID: "call-1", Name: "read_file", Args: map[string]any{"path": "x"}}},
		}},
		{Role: "user", Parts: []GeminiPart{{FunctionResponse: &GeminiFunctionResponse{ID: "call-1", Name: "read_file", Response: map[string]any{"ok": true}}}}},
		{Role: "model", Parts: []GeminiPart{
			{Text: "orphan reasoning", Thought: true},
			{FunctionCall: &GeminiFunctionCall{ID: "orphan", Name: "read_file", Args: map[string]any{}}},
		}},
	}}
	out, err := GeminiToOpenAI(req, TranslateOptions{Model: model})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(out.Messages)
	if err != nil {
		t.Fatal(err)
	}
	var messages []map[string]any
	if err := json.Unmarshal(raw, &messages); err != nil {
		t.Fatal(err)
	}
	if got := messages[0]["reasoning_content"]; got != "think first" {
		t.Errorf("paired assistant reasoning = %#v, want %q", got, "think first")
	}
	if _, ok := messages[len(messages)-1]["reasoning_content"]; ok {
		t.Errorf("orphan tool call retained reasoning: %s", raw)
	}
}

func TestOpenAIDSMLPassesThroughAsPlainText(t *testing.T) {
	markup := `<DSML|tool_calls><DSML|invoke name="lookup"><DSML|parameter name="literal" string="true">42</DSML|parameter></DSML|invoke></DSML|tool_calls>`
	text := "Before " + markup + " after"
	t.Run("unary", func(t *testing.T) {
		resp := &OpenAIResponse{Choices: []OpenAIChoice{{FinishReason: "length", Message: &OpenAIRespMsg{Content: text}}}}
		got, _ := OpenAIUnaryToGemini(resp, "p/m")
		if got.Candidates[0].FinishReason != "MAX_TOKENS" {
			t.Fatalf("finishReason = %q, want MAX_TOKENS", got.Candidates[0].FinishReason)
		}
		parts := got.Candidates[0].Content.Parts
		if len(parts) != 1 || parts[0].Text != text || parts[0].FunctionCall != nil {
			t.Fatalf("expected literal text passthrough, got %#v", parts)
		}
	})
	t.Run("stream", func(t *testing.T) {
		segments := []string{"Before <D", "SM", "L|", markup[len("<DSML|"):], " after"}
		var sse strings.Builder
		for _, segment := range segments {
			event, err := json.Marshal(OpenAIResponse{Choices: []OpenAIChoice{{Delta: &OpenAIRespMsg{Content: segment}}}})
			if err != nil {
				t.Fatal(err)
			}
			sse.WriteString("data: " + string(event) + "\n")
		}
		sse.WriteString("data: [DONE]\n")
		var got strings.Builder
		var calls int
		_, err := StreamOpenAIToGemini(strings.NewReader(sse.String()), "p/m", func(c *GeminiResponse) error {
			for _, cand := range c.Candidates {
				if cand.Content == nil {
					continue
				}
				for _, p := range cand.Content.Parts {
					got.WriteString(p.Text)
					if p.FunctionCall != nil {
						calls++
					}
				}
			}
			return nil
		})
		if err != nil || calls != 0 || got.String() != text {
			t.Fatalf("got=%q calls=%d err=%v, want %q", got.String(), calls, err, text)
		}
	})
}

func TestOpenAIPreserveReasoningOptInAndPlainTurns(t *testing.T) {
	ctx := NewToolResponseContext(&GeminiRequest{SessionID: "preserve-sess"})
	cache := NewReplayCache(32, 1<<20, 0)
	OpenAIUnaryToGemini(&OpenAIResponse{Choices: []OpenAIChoice{{Message: &OpenAIRespMsg{
		ReasoningContent: "cached tool thought",
		ToolCalls:        []OpenAIToolCall{{ID: "c1", Function: OpenAIFunctionCall{Name: "read_file", Arguments: `{}`}}},
	}}}}, "local/qwen4", cache, ctx)

	req := &GeminiRequest{
		SessionID: "preserve-sess",
		Contents: []GeminiContent{
			{Role: "user", Parts: []GeminiPart{{Text: "hi"}}},
			{Role: "model", Parts: []GeminiPart{
				{Text: "plain assistant thought", Thought: true},
				{Text: "plain reply"},
			}},
			{Role: "user", Parts: []GeminiPart{{Text: "next"}}},
			{Role: "model", Parts: []GeminiPart{
				{Text: "tool thought", Thought: true},
				{FunctionCall: &GeminiFunctionCall{ID: "c2", Name: "read_file", Args: map[string]any{}}},
			}},
			{Role: "user", Parts: []GeminiPart{{FunctionResponse: &GeminiFunctionResponse{ID: "c2", Name: "read_file", Response: map[string]any{"ok": true}}}}},
			{Role: "model", Parts: []GeminiPart{{FunctionCall: &GeminiFunctionCall{ID: "c1", Name: "read_file", Args: map[string]any{}}}}},
			{Role: "user", Parts: []GeminiPart{{FunctionResponse: &GeminiFunctionResponse{ID: "c1", Name: "read_file", Response: map[string]any{"ok": true}}}}},
		},
	}

	// Default (PreserveReasoning: false): never emit reasoning_content even if Reasoning is true.
	offOut, err := GeminiToOpenAI(req, TranslateOptions{
		Model:       config.ModelConfig{ID: "gpt-4.1", Reasoning: true, SupportsTools: true},
		TargetRef:   "local/qwen4",
		ReplayCache: cache,
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, m := range offOut.Messages {
		if m.ReasoningContent != "" {
			t.Fatalf("msg[%d] leaked reasoning_content when PreserveReasoning=false: %+v", i, m)
		}
	}

	// Opt-in (PreserveReasoning: true): both plain assistant turns and tool turns get reasoning_content.
	onOut, err := GeminiToOpenAI(req, TranslateOptions{
		Model:       config.ModelConfig{ID: "qwen4", PreserveReasoning: true, SupportsTools: true},
		TargetRef:   "local/qwen4",
		ReplayCache: cache,
	})
	if err != nil {
		t.Fatal(err)
	}
	if onOut.Messages[1].ReasoningContent != "plain assistant thought" {
		t.Fatalf("plain assistant turn reasoning = %q, want %q", onOut.Messages[1].ReasoningContent, "plain assistant thought")
	}
	if onOut.Messages[3].ReasoningContent != "tool thought" {
		t.Fatalf("direct tool turn reasoning = %q, want %q", onOut.Messages[3].ReasoningContent, "tool thought")
	}
	if onOut.Messages[5].ReasoningContent != "cached tool thought" {
		t.Fatalf("cached tool turn reasoning = %q, want %q", onOut.Messages[5].ReasoningContent, "cached tool thought")
	}

	// Sanitizer preserves ReasoningContent on plain assistant turns, clears only when orphaned tool_calls are stripped.
	sanitized := sanitizeOpenAIMessages([]OpenAIMessage{
		{Role: "assistant", Content: "plain", ReasoningContent: "keep me"},
		{Role: "assistant", ReasoningContent: "strip orphaned", ToolCalls: []OpenAIToolCall{{ID: "missing", Function: OpenAIFunctionCall{Name: "fn", Arguments: "{}"}}}},
	})
	if sanitized[0].ReasoningContent != "keep me" {
		t.Fatalf("sanitizer cleared plain assistant reasoning_content: %+v", sanitized[0])
	}
	if sanitized[1].ReasoningContent != "" {
		t.Fatalf("sanitizer failed to clear orphaned tool_call reasoning_content: %+v", sanitized[1])
	}
}

func TestOpenAIReasoningExplicitCacheAndHashedScope(t *testing.T) {
	const sessionID = "sensitive-session-id"
	const target = "provider/model"
	source := &GeminiRequest{SessionID: "  " + sessionID + "  ", SystemInstruction: &GeminiContent{Parts: []GeminiPart{{Text: "Artifact Directory Path: /private/artifact"}}}}
	ctx := NewToolResponseContext(source)
	if !strings.HasPrefix(ctx.SessionScope, "sid:") || strings.Contains(ctx.SessionScope, sessionID) || strings.Contains(ctx.SessionScope, "/private/artifact") {
		t.Fatalf("session scope was not hashed with session priority: %q", ctx.SessionScope)
	}
	artifactCtx := NewToolResponseContext(&GeminiRequest{SystemInstruction: source.SystemInstruction})
	if !strings.HasPrefix(artifactCtx.SessionScope, "art:") || strings.Contains(artifactCtx.SessionScope, "/private/artifact") {
		t.Fatalf("artifact scope was not hashed: %q", artifactCtx.SessionScope)
	}
	if scope := NewToolResponseContext(&GeminiRequest{}).SessionScope; scope != "" {
		t.Fatalf("unexpected scope without identity: %q", scope)
	}
	first := NewReplayCache(32, 1<<20, 0)
	second := NewReplayCache(32, 1<<20, 0)
	resp := &OpenAIResponse{Choices: []OpenAIChoice{{Message: &OpenAIRespMsg{Reasoning: "cached locally", ToolCalls: []OpenAIToolCall{{ID: "explicit-id", Function: OpenAIFunctionCall{Name: "read_file", Arguments: `{"path":"a"}`}}}}}}}
	OpenAIUnaryToGemini(resp, target, first, ctx)
	request := &GeminiRequest{SessionID: sessionID, Contents: []GeminiContent{
		{Role: "model", Parts: []GeminiPart{{FunctionCall: &GeminiFunctionCall{ID: "explicit-id", Name: "read_file", Args: map[string]any{"path": "a"}}}}},
		{Role: "user", Parts: []GeminiPart{{FunctionResponse: &GeminiFunctionResponse{ID: "explicit-id", Name: "read_file", Response: map[string]any{"ok": true}}}}},
	}}
	for _, tc := range []struct {
		cache *ReplayCache
		want  string
	}{{first, "cached locally"}, {second, ""}} {
		out, err := GeminiToOpenAI(request, TranslateOptions{Model: config.ModelConfig{ID: "model", PreserveReasoning: true, SupportsTools: true}, TargetRef: target, ReplayCache: tc.cache})
		if err != nil {
			t.Fatal(err)
		}
		if got := out.Messages[0].ReasoningContent; got != tc.want {
			t.Errorf("reasoning with explicit cache = %q, want %q", got, tc.want)
		}
	}
}

func TestOpenAIReasoningReplayIsSessionAndTargetScoped(t *testing.T) {
	request := func(session, dir string, call *GeminiFunctionCall, thought string) *GeminiRequest {
		req := &GeminiRequest{SessionID: session}
		if dir != "" {
			req.SystemInstruction = &GeminiContent{Parts: []GeminiPart{{Text: "Artifact Directory Path: " + dir}}}
		}
		if call != nil {
			parts := []GeminiPart{}
			if thought != "" {
				parts = append(parts, GeminiPart{Text: thought, Thought: true})
			}
			parts = append(parts, GeminiPart{FunctionCall: call})
			req.Contents = []GeminiContent{
				{Role: "model", Parts: parts},
				{Role: "user", Parts: []GeminiPart{{FunctionResponse: &GeminiFunctionResponse{ID: call.ID, Name: call.Name, Response: map[string]any{"ok": true}}}}},
			}
		}
		return req
	}
	for _, mode := range []string{"unary", "stream"} {
		t.Run(mode, func(t *testing.T) {
			const sourceThought = "private reasoning"
			target := "scope-provider/" + mode
			call := &GeminiFunctionCall{ID: "real-call-id", Name: "call_mcp_tool", Args: map[string]any{"Arguments": map[string]any{"n": float64(2)}}}
			seed := func(session, dir, label string) {
				t.Helper()
				ctx := NewToolResponseContext(request(session, dir, nil, ""))
				if mode == "unary" {
					resp := &OpenAIResponse{Choices: []OpenAIChoice{{Message: &OpenAIRespMsg{
						ReasoningContent: sourceThought,
						ToolCalls:        []OpenAIToolCall{{ID: call.ID, Function: OpenAIFunctionCall{Name: call.Name, Arguments: `{"Arguments":"{\"n\":2}"}`}}},
					}}}}
					got, _ := OpenAIUnaryToGemini(resp, label, ctx)
					args := got.Candidates[0].Content.Parts[1].FunctionCall.Args
					if _, ok := args["Arguments"].(map[string]any); !ok {
						t.Fatalf("unary response args not normalized: %#v", args)
					}
				} else {
					sse := strings.Join([]string{
						`data: {"choices":[{"delta":{"reasoning_content":"private "}}]}`,
						`data: {"choices":[{"delta":{"reasoning_content":"reasoning","tool_calls":[{"index":0,"id":"real-call-id","function":{"name":"call_mcp_tool","arguments":"{\"Arguments\":\"{\\\"n\\\":2}\"}"}}]}}]}`,
						`data: [DONE]`,
					}, "\n")
					var received *GeminiFunctionCall
					_, err := StreamOpenAIToGemini(strings.NewReader(sse), label, func(c *GeminiResponse) error {
						for _, cand := range c.Candidates {
							if cand.Content != nil {
								for _, p := range cand.Content.Parts {
									if p.FunctionCall != nil {
										received = p.FunctionCall
									}
								}
							}
						}
						return nil
					}, ctx)
					if err != nil || received == nil {
						t.Fatalf("stream response: call=%#v err=%v", received, err)
					}
					if _, ok := received.Args["Arguments"].(map[string]any); !ok {
						t.Fatalf("stream response args not normalized: %#v", received.Args)
					}
				}
			}
			seed(" session-a-"+mode+" ", "/art/a", target)
			seed("", "/art/a-"+mode, target)
			seed("", "", target+"-unscoped")
			seed("session-no-target-"+mode, "", "")
			for _, tc := range []struct {
				name, session, dir, target, id, thought, want string
			}{
				{"same session and id", "session-a-" + mode, "/different", target, call.ID, "", sourceThought},
				{"same session without id", "session-a-" + mode, "/art/a", target, "", "", sourceThought},
				{"request thought wins", "session-a-" + mode, "", target, call.ID, "local thought", "local thought"},
				{"different session", "session-b-" + mode, "/art/a", target, call.ID, "", ""},
				{"different target", "session-a-" + mode, "/art/a", target + "-other", call.ID, "", ""},
				{"missing target", "session-a-" + mode, "/art/a", "", call.ID, "", ""},
				{"same artifact without id", "", "/art/a-" + mode, target, "", "", sourceThought},
				{"different artifact", "", "/art/b-" + mode, target, call.ID, "", ""},
				{"no session identity", "", "", target + "-unscoped", call.ID, "", ""},
				{"no source target", "session-no-target-" + mode, "", "", call.ID, "", ""},
			} {
				t.Run(tc.name, func(t *testing.T) {
					clientCall := &GeminiFunctionCall{ID: tc.id, Name: call.Name, Args: call.Args}
					req := request(tc.session, tc.dir, clientCall, tc.thought)
					out, err := GeminiToOpenAI(req, TranslateOptions{Model: config.ModelConfig{ID: "model", PreserveReasoning: true, SupportsTools: true}, TargetRef: tc.target})
					if err != nil {
						t.Fatal(err)
					}
					for _, msg := range out.Messages {
						if len(msg.ToolCalls) > 0 {
							if msg.ReasoningContent != tc.want {
								t.Fatalf("reasoning = %q, want %q", msg.ReasoningContent, tc.want)
							}
							return
						}
					}
					t.Fatal("paired tool call missing")
				})
			}
		})
	}
}

func TestOpenAIArtifactScopeUsesOnlySystemOrFirstUserTurn(t *testing.T) {
	const marker = "Artifact Directory Path: /private/example"
	for _, tc := range []struct {
		name       string
		req        GeminiRequest
		wantScope  bool
		wantArtDir bool
	}{
		{"system", GeminiRequest{SystemInstruction: &GeminiContent{Parts: []GeminiPart{{Text: marker}}}}, true, true},
		{"first user", GeminiRequest{Contents: []GeminiContent{{Role: "model"}, {Role: "user", Parts: []GeminiPart{{Text: marker}}}}}, true, true},
		{"quoted later user", GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "hello"}}}, {Role: "model"}, {Role: "user", Parts: []GeminiPart{{Text: "quoted example: " + marker}}}}}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := NewToolResponseContext(&tc.req)
			if (ctx.SessionScope != "") != tc.wantScope || (ctx.ArtifactDir != "") != tc.wantArtDir {
				t.Fatalf("scope=%q artifact=%q, want scope=%t artifact=%t", ctx.SessionScope, ctx.ArtifactDir, tc.wantScope, tc.wantArtDir)
			}
		})
	}
}

func TestOpenAIReasoningCacheSizeLimit(t *testing.T) {
	for _, mode := range []string{"unary", "stream"} {
		for _, size := range []int{1 << 20, (1 << 20) + 1} {
			t.Run(mode+"/"+map[bool]string{true: "boundary", false: "oversize"}[size == 1<<20], func(t *testing.T) {
				thought := strings.Repeat("r", size)
				cache := NewReplayCache(32, 8<<20, 0)
				ctx := NewToolResponseContext(&GeminiRequest{SessionID: "size-limit"})
				call := OpenAIToolCall{ID: "size-call", Function: OpenAIFunctionCall{Name: "read_file", Arguments: "{}"}}
				var emitted strings.Builder
				if mode == "unary" {
					resp := &OpenAIResponse{Choices: []OpenAIChoice{{Message: &OpenAIRespMsg{ReasoningContent: thought, ToolCalls: []OpenAIToolCall{call}}}}}
					got, _ := OpenAIUnaryToGemini(resp, "p/m", cache, ctx)
					for _, part := range got.Candidates[0].Content.Parts {
						if part.Thought {
							emitted.WriteString(part.Text)
						}
					}
				} else {
					var sse strings.Builder
					for start := 0; start < len(thought); start += 256 << 10 {
						end := min(start+(256<<10), len(thought))
						event, err := json.Marshal(OpenAIResponse{Choices: []OpenAIChoice{{Delta: &OpenAIRespMsg{ReasoningContent: thought[start:end]}}}})
						if err != nil {
							t.Fatal(err)
						}
						sse.WriteString("data: " + string(event) + "\n")
					}
					event, err := json.Marshal(OpenAIResponse{Choices: []OpenAIChoice{{Delta: &OpenAIRespMsg{ToolCalls: []OpenAIToolCall{call}}}}})
					if err != nil {
						t.Fatal(err)
					}
					sse.WriteString("data: " + string(event) + "\ndata: [DONE]\n")
					_, err = StreamOpenAIToGemini(strings.NewReader(sse.String()), "p/m", func(c *GeminiResponse) error {
						for _, candidate := range c.Candidates {
							if candidate.Content != nil {
								for _, part := range candidate.Content.Parts {
									if part.Thought {
										emitted.WriteString(part.Text)
									}
								}
							}
						}
						return nil
					}, cache, ctx)
					if err != nil {
						t.Fatal(err)
					}
				}
				if emitted.String() != thought {
					t.Fatalf("emitted %d thought bytes, want %d", emitted.Len(), len(thought))
				}
				cached := cache.lookupOpenAIReasoning(ctx.SessionScope, "p/m", call.ID, call.Function.Name, map[string]any{})
				if size == 1<<20 && cached != thought || size > 1<<20 && cached != "" {
					t.Fatalf("cached %d bytes for thought size %d", len(cached), size)
				}
			})
		}
	}
}

func TestGoogleChatToolSignatures(t *testing.T) {
	const sig = "c2lnbmF0dXJl"
	const unsigned = `{"index":0,"id":"a","function":{"name":"read","arguments":"{}"}}`
	const signed = `{"index":1,"id":"b","function":{"name":"read","arguments":"{}"},"extra_content":{"google":{"thought_signature":"c2lnbmF0dXJl"}}}`

	const target = "provider-a/deployment"
	const endpoint = "https://provider.example/v1/chat/completions"
	ctx := &ToolResponseContext{ChatEndpoint: endpoint}
	check := func(t *testing.T, parts []GeminiPart, cache *ReplayCache) {
		t.Helper()
		if len(parts) != 2 || parts[0].ThoughtSignature != PlaceholderThoughtSignature || parts[1].ThoughtSignature != sig {
			t.Fatalf("unexpected tool call parts: %+v", parts)
		}
		req := &GeminiRequest{Contents: []GeminiContent{
			{Role: "model", Parts: parts},
			{Role: "user", Parts: []GeminiPart{
				{FunctionResponse: &GeminiFunctionResponse{ID: "a", Name: "read"}},
				{FunctionResponse: &GeminiFunctionResponse{ID: "b", Name: "read"}},
			}},
		}}
		for _, ref := range []string{target, "provider-b/deployment", "provider-a/other", ""} {
			out, err := GeminiToOpenAI(req, TranslateOptions{Model: config.ModelConfig{ID: "deployment"}, TargetRef: ref, ChatEndpoint: endpoint, ReplayCache: cache})
			if err != nil {
				t.Fatal(err)
			}
			calls := out.Messages[0].ToolCalls
			if len(calls) != 2 || calls[0].ID != "a" || calls[0].ExtraContent != nil || calls[1].ID != "b" {
				t.Fatalf("unexpected replayed calls: %+v", calls)
			}
			got := calls[1].ExtraContent.signature()
			if (ref == target && got != sig) || (ref != target && got != "") {
				t.Errorf("target %q: unexpected signature %q", ref, got)
			}
		}
	}
	t.Run("unary", func(t *testing.T) {
		var resp OpenAIResponse
		body := `{"choices":[{"message":{"tool_calls":[` + unsigned + "," + signed + `]}}]}`
		if err := json.Unmarshal([]byte(body), &resp); err != nil {
			t.Fatal(err)
		}
		cache := NewReplayCache(16, 4096, 0)
		got, _ := OpenAIUnaryToGemini(&resp, target, cache, ctx)
		check(t, got.Candidates[0].Content.Parts, cache)
	})
	t.Run("stream", func(t *testing.T) {
		sse := strings.Join([]string{
			`data: {"choices":[{"delta":{"tool_calls":[` + unsigned + `,{"index":1,"id":"b","function":{"name":"read","arguments":"{"}}]}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"extra_content":{"google":{"thought_signature":"c2lnbmF0dXJl"}}}]}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"}"}}]}}]}`,
			"data: [DONE]",
		}, "\n\n")
		cache := NewReplayCache(16, 4096, 0)
		var parts []GeminiPart
		_, err := StreamOpenAIToGemini(strings.NewReader(sse), target, func(r *GeminiResponse) error {
			parts = append(parts, r.Candidates[0].Content.Parts...)
			return nil
		}, cache, ctx)
		if err != nil {
			t.Fatal(err)
		}
		check(t, parts, cache)
	})
}

func TestGeminiToOpenAIReplaysGoogleToolSignature(t *testing.T) {
	const sig = "c2lnbmF0dXJl"
	for _, tc := range []struct {
		name      string
		model     config.ModelConfig
		signature string
		wantExtra bool
	}{
		{"model ID", config.ModelConfig{ID: "google/gemini-3"}, sig, true},
		{"opaque ID with alias", config.ModelConfig{ID: "deployment", Alias: "my-gemini"}, sig, true},
		{"opaque ID with display name", config.ModelConfig{ID: "deployment", Name: "Gemini Pro"}, sig, true},
		{"compact model ID", config.ModelConfig{ID: "google/gemini3pro"}, sig, true},
		{"compact alias", config.ModelConfig{ID: "deployment", Alias: "ark_gemini4"}, sig, true},
		{"versioned display name", config.ModelConfig{ID: "deployment", Name: "Gemini2.5"}, sig, true},
		{"unrelated versioned name", config.ModelConfig{ID: "nongemini4"}, sig, false},
		{"inside alphanumeric ID", config.ModelConfig{ID: "gpt2gemini"}, sig, false},
		{"unrelated model", config.ModelConfig{ID: "nongemini"}, sig, false},
		{"unsigned", config.ModelConfig{ID: "gemini"}, "", false},
		{"placeholder", config.ModelConfig{ID: "gemini"}, PlaceholderThoughtSignature, false},
		{"legacy", config.ModelConfig{ID: "gemini"}, EncodeThoughtSignature("other-provider"), false},
		{"malformed", config.ModelConfig{ID: "gemini"}, "!", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := &GeminiRequest{Contents: []GeminiContent{
				{Role: "model", Parts: []GeminiPart{{ThoughtSignature: tc.signature, FunctionCall: &GeminiFunctionCall{ID: "b", Name: "read"}}}},
				{Role: "user", Parts: []GeminiPart{{FunctionResponse: &GeminiFunctionResponse{ID: "b", Name: "read"}}}},
			}}
			out, err := GeminiToOpenAI(req, TranslateOptions{Model: tc.model})
			if err != nil {
				t.Fatal(err)
			}
			wire, err := json.Marshal(out.Messages[0].ToolCalls[0])
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantExtra {
				if !strings.Contains(string(wire), `"extra_content":{"google":{"thought_signature":"`+sig+`"}}`) {
					t.Fatalf("missing Google signature in %s", wire)
				}
			} else if strings.Contains(string(wire), `"extra_content"`) {
				t.Fatalf("unexpected extra_content in %s", wire)
			}
		})
	}
}

func TestChatToolCallIgnoresOtherExtraContentFormats(t *testing.T) {
	for _, extra := range []string{`"opaque"`, `{"google":"other"}`, `{"google":{"thought_signature":17}}`} {
		wire := `{"id":"a","function":{"name":"read"},"extra_content":` + extra + `}`
		var call OpenAIToolCall
		if err := json.Unmarshal([]byte(wire), &call); err != nil {
			t.Fatalf("extra_content=%s: %v", extra, err)
		}
		if call.Function.Name != "read" || call.ExtraContent.signature() != "" {
			t.Fatalf("extra_content=%s changed the unsigned tool call: %+v", extra, call)
		}
	}
}
