package protocol

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

func TestGeminiToAnthropicNestedToolResultMedia(t *testing.T) {
	const imageData = "ZmFrZS1pbWFnZQ=="
	const videoData = "ZmFrZS12aWRlbw=="
	req := &GeminiRequest{Contents: []GeminiContent{
		{Role: "user", Parts: []GeminiPart{{Text: "inspect"}}},
		{Role: "model", Parts: []GeminiPart{{FunctionCall: &GeminiFunctionCall{ID: "c1", Name: "inspect", Args: map[string]any{"path": "file"}}}}},
		{Role: "user", Parts: []GeminiPart{{FunctionResponse: &GeminiFunctionResponse{ID: "c1", Name: "inspect", Response: map[string]any{"output": "base result"}, Parts: []GeminiPart{
			{Text: "nested text"},
			{InlineData: &GeminiInlineData{MimeType: "image/png", Data: imageData}},
			{InlineData: &GeminiInlineData{MimeType: "video/mp4", Data: videoData}},
			{FunctionResponse: &GeminiFunctionResponse{Name: "inner", Parts: []GeminiPart{{Text: "deeper text"}}}},
		}}}}},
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
			out, err := GeminiToAnthropic(req, TranslateOptions{Model: config.ModelConfig{ID: "m", SupportsTools: true, Inputs: tc.inputs}})
			if err != nil {
				t.Fatal(err)
			}
			last := out.Messages[len(out.Messages)-1]
			if len(last.Content) == 0 || last.Content[0].Type != "tool_result" {
				t.Fatalf("tool result not preserved: %+v", last.Content)
			}
			blocks, ok := last.Content[0].Content.([]AnthropicContentBlock)
			if !ok {
				t.Fatalf("nested content is not structured blocks: %#v", last.Content[0].Content)
			}
			var texts []string
			foundImage := false
			for _, b := range blocks {
				if b.Type == "text" {
					texts = append(texts, b.Text)
				}
				if b.Type == "image" && b.Source != nil && b.Source.Data == imageData {
					foundImage = true
				}
			}
			joined := strings.Join(texts, "\n")
			for _, want := range []string{"base result", "nested text", "deeper text", "video/mp4"} {
				if !strings.Contains(joined, want) {
					t.Errorf("missing %q: %q", want, joined)
				}
			}
			if foundImage != tc.wantImage || strings.Contains(joined, imageData) || strings.Contains(joined, videoData) {
				t.Errorf("invalid media handling: image=%v, text=%q", foundImage, joined)
			}
		})
	}
}

func TestModelSystemPromptFollowsIDEInstruction(t *testing.T) {
	model := config.ModelConfig{ID: "m", SystemPrompt: "Model-specific instruction"}
	req := &GeminiRequest{SystemInstruction: &GeminiContent{Parts: []GeminiPart{{Text: "IDE instruction"}}}, Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "hello"}}}}}
	anthropic, err := GeminiToAnthropic(req, TranslateOptions{Model: model, PromptCache: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(anthropic.System) != 2 || anthropic.System[0].Text != "IDE instruction" || anthropic.System[1].Text != model.SystemPrompt || anthropic.System[0].CacheControl != nil || anthropic.System[1].CacheControl == nil {
		t.Errorf("anthropic system order/cache invalid: %+v", anthropic.System)
	}
	chat, err := GeminiToOpenAI(req, TranslateOptions{Model: model})
	if err != nil {
		t.Fatal(err)
	}
	if len(chat.Messages) == 0 || chat.Messages[0].Role != "system" || chat.Messages[0].Content != "IDE instruction\n\nModel-specific instruction" {
		t.Errorf("chat system order invalid: %+v", chat.Messages)
	}
	for _, tc := range []struct {
		name                string
		subscription, codex bool
	}{{"standard", false, false}, {"subscription", true, false}, {"codex", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := GeminiToResponses(req, ResponsesOptions{TranslateOptions: TranslateOptions{Model: model}, Subscription: tc.subscription, CodexBackend: tc.codex})
			if err != nil {
				t.Fatal(err)
			}
			want := "IDE instruction\n\nModel-specific instruction"
			if tc.subscription {
				msg, ok := out.Input[0].(ResponsesInputMessage)
				if !ok || msg.Role != "developer" || msg.Content != want {
					t.Errorf("developer instruction invalid: %+v", out.Input[0])
				}
			} else if out.Instructions != want {
				t.Errorf("instructions = %q", out.Instructions)
			}
		})
	}
	withoutIDE := &GeminiRequest{Contents: req.Contents}
	codex, err := GeminiToResponses(withoutIDE, ResponsesOptions{TranslateOptions: TranslateOptions{Model: model}, CodexBackend: true})
	if err != nil {
		t.Fatal(err)
	}
	if codex.Instructions != model.SystemPrompt {
		t.Errorf("codex model prompt missing: %q", codex.Instructions)
	}
}

func TestGeminiToAnthropicRequestTranslation(t *testing.T) {
	model := config.ModelConfig{
		ID:            "MiniMax-M3.1-Flash",
		SupportsTools: true,
		Reasoning:     true,
		MaxTokens:     512000,
		DefaultMaxOut: 32768,
		Thinking: config.ThinkingConfig{
			Mode:         "anthropic-adaptive",
			Efforts:      []string{"minimal", "low", "medium", "high", "xhigh", "max"},
			DefaultLevel: "high",
		},
	}

	req := &GeminiRequest{
		SystemInstruction: &GeminiContent{
			Parts: []GeminiPart{{Text: "You are a helpful engineer."}},
		},
		Tools: []GeminiTool{{
			FunctionDeclarations: []GeminiFunctionDeclaration{{
				Name:        "read_file",
				Description: "Read a file",
				Parameters: map[string]any{
					"type": "OBJECT",
					"properties": map[string]any{
						"path": map[string]any{"type": "STRING"},
					},
					"required": []any{"path"},
				},
			}},
		}},
		Contents: []GeminiContent{
			{Role: "user", Parts: []GeminiPart{{Text: "Read main.go"}}},
			{Role: "model", Parts: []GeminiPart{
				{Text: "Let me check", Thought: true, ThoughtSignature: EncodeThoughtSignature("sig_abc")},
				{FunctionCall: &GeminiFunctionCall{Name: "read_file", Args: map[string]any{"path": "main.go"}}},
			}},
			{Role: "user", Parts: []GeminiPart{
				{FunctionResponse: &GeminiFunctionResponse{Name: "read_file", Response: map[string]any{"output": "package main"}}},
			}},
		},
		GenerationConfig: &GeminiGenConfig{
			ThinkingConfig: &GeminiThinkingConfig{ThinkingLevel: "LOW"},
		},
	}

	out, err := GeminiToAnthropic(req, TranslateOptions{
		Model:       model,
		Stream:      true,
		PromptCache: true,
	})
	if err != nil {
		t.Fatalf("GeminiToAnthropic error: %v", err)
	}
	if out.Model != "MiniMax-M3.1-Flash" {
		t.Fatalf("unexpected model %q", out.Model)
	}
	if len(out.System) != 1 || out.System[0].CacheControl == nil {
		t.Fatalf("expected system block with cache_control")
	}
	if len(out.Tools) != 1 || out.Tools[0].InputSchema["type"] != "object" {
		t.Fatalf("expected normalized lowercase schema, got %+v", out.Tools)
	}
	if out.Thinking == nil || out.Thinking.Type != "adaptive" || out.OutputConfig == nil || out.OutputConfig.Effort != "low" {
		t.Fatalf("unexpected thinking config: %+v / %+v", out.Thinking, out.OutputConfig)
	}
	// Verify correlated tool_use ID and tool_result ID
	toolUseID := out.Messages[1].Content[1].ID
	toolResID := out.Messages[2].Content[0].ToolUseID
	if toolUseID == "" || toolUseID != toolResID {
		t.Fatalf("tool IDs did not correlate: %q vs %q", toolUseID, toolResID)
	}
	// Verify dual-breakpoint sliding cache on both user turns
	if out.Messages[0].Content[0].CacheControl == nil || out.Messages[2].Content[0].CacheControl == nil {
		t.Fatalf("expected dual-breakpoint cache_control on last 2 user messages")
	}

	// Verify SkipCache omits all cache_control markers (background guard)
	bgOut, err := GeminiToAnthropic(req, TranslateOptions{
		Model:          model,
		Stream:         false,
		PromptCache:    true,
		SkipCache:      true,
		EffortOverride: "minimal",
	})
	if err != nil {
		t.Fatalf("SkipCache translate: %v", err)
	}
	if bgOut.System[0].CacheControl != nil || bgOut.Messages[2].Content[0].CacheControl != nil {
		t.Fatalf("expected SkipCache to omit all cache_control breakpoints")
	}
}

func TestStreamAnthropicToGemini(t *testing.T) {
	sse := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_123","usage":{"input_tokens":100,"cache_read_input_tokens":80}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking"}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Step 1"}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"text"}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Hello world"}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_1","name":"ls"}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"/tmp\"}"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":2}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":42}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")

	var chunks []*GeminiResponse
	usage, err := StreamAnthropicToGemini(strings.NewReader(sse), "minimax/MiniMax-M3.1-Flash", func(c *GeminiResponse) error {
		chunks = append(chunks, c)
		return nil
	})
	if err != nil {
		t.Fatalf("StreamAnthropicToGemini: %v", err)
	}
	if len(chunks) != 4 {
		t.Fatalf("expected 4 gemini chunks (thought, text, tool_call, stop), got %d", len(chunks))
	}
	if !chunks[0].Candidates[0].Content.Parts[0].Thought {
		t.Fatalf("expected first chunk to be thought")
	}
	if chunks[1].Candidates[0].Content.Parts[0].Text != "Hello world" {
		t.Fatalf("unexpected text chunk")
	}
	fc := chunks[2].Candidates[0].Content.Parts[0].FunctionCall
	if fc == nil || fc.Name != "ls" || fc.Args["path"] != "/tmp" {
		t.Fatalf("unexpected tool call chunk: %+v", fc)
	}
	if usage.CacheReadTokens != 80 || usage.OutputTokens != 42 {
		t.Fatalf("unexpected usage: %+v", usage)
	}
	final := chunks[3]
	if final.UsageMetadata == nil || final.UsageMetadata.CachedContentTokenCount != 80 {
		t.Fatalf("expected cached token count in final chunk: %+v", final.UsageMetadata)
	}
}

func TestDecodeToolArgs(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want map[string]any
	}{
		{"null literal", "null", map[string]any{}},
		{"null padded", "  null\n", map[string]any{}},
		{"empty", "", map[string]any{}},
		{"malformed", "{not json", map[string]any{}},
		{"object", `{"Path":"/tmp"}`, map[string]any{"Path": "/tmp"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := decodeToolArgs(tc.raw)
			if got == nil {
				t.Fatalf("decodeToolArgs(%q) returned nil; must be a non-nil object", tc.raw)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("decodeToolArgs(%q) = %+v, want %+v", tc.raw, got, tc.want)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Fatalf("decodeToolArgs(%q)[%q] = %v, want %v", tc.raw, k, got[k], v)
				}
			}
		})
	}
}

func TestStreamAnthropicToGeminiNullToolArgs(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"type":"message_start","message":{"id":"msg_n","usage":{"input_tokens":10}}}`,
		``,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_n","name":"read_file"}}`,
		``,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"null"}}`,
		``,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":5}}`,
		``,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")
	var chunks []*GeminiResponse
	if _, err := StreamAnthropicToGemini(strings.NewReader(sse), "qwen/qwen4-max", func(c *GeminiResponse) error {
		chunks = append(chunks, c)
		return nil
	}); err != nil {
		t.Fatalf("StreamAnthropicToGemini: %v", err)
	}
	var fc *GeminiFunctionCall
	for _, c := range chunks {
		for _, p := range c.Candidates[0].Content.Parts {
			if p.FunctionCall != nil {
				fc = p.FunctionCall
			}
		}
	}
	if fc == nil {
		t.Fatal("expected a tool call chunk")
	}
	if fc.Args == nil {
		t.Fatal("tool args must be a JSON object, got nil (serializes as null)")
	}
	b, err := json.Marshal(fc)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(b), `"args":null`) {
		t.Fatalf("args serialized as null: %s", b)
	}
}

func TestThoughtSignaturesAreValidBase64(t *testing.T) {
	// Matches google.golang.org/genai.Part where ThoughtSignature is []byte
	// (protobuf bytes), which encoding/json unmarshals as standard base64.
	type strictGeminiResponse struct {
		Candidates []struct {
			Content *struct {
				Parts []struct {
					Text             string              `json:"text,omitempty"`
					Thought          bool                `json:"thought,omitempty"`
					ThoughtSignature []byte              `json:"thoughtSignature,omitempty"`
					FunctionCall     *GeminiFunctionCall `json:"functionCall,omitempty"`
				} `json:"parts"`
			} `json:"content,omitempty"`
		} `json:"candidates,omitempty"`
	}

	assertStrict := func(t *testing.T, label string, resp *GeminiResponse) strictGeminiResponse {
		t.Helper()
		b, err := json.Marshal(resp)
		if err != nil {
			t.Fatalf("%s: marshal: %v", label, err)
		}
		var out strictGeminiResponse
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("%s: strict []byte unmarshal failed (%v) for payload: %s", label, err, b)
		}
		return out
	}

	validB64Sig := base64.StdEncoding.EncodeToString([]byte("official-anthropic-sig"))

	// 1. Anthropic unary (official base64 sig, non-base64 custom sig, and tool_use placeholder)
	aResp, _ := AnthropicUnaryToGemini(&AnthropicResponse{
		ID:         "msg_u1",
		StopReason: "tool_use",
		Content: []AnthropicContentBlock{
			{Type: "thinking", Thinking: "t1", Signature: validB64Sig},
			{Type: "thinking", Thinking: "t2", Signature: "sig_custom_1"},
			{Type: "tool_use", ID: "toolu_1", Name: "update_steps", Input: map[string]any{"steps": []any{}}},
		},
	}, "2tocom-qwen4-max/qwen4-max")
	strictA := assertStrict(t, "AnthropicUnary", aResp)
	if len(strictA.Candidates[0].Content.Parts[0].ThoughtSignature) != 0 || DefaultReplayCache.lookupThinking("t1") != validB64Sig {
		t.Fatal("Anthropic unary should cache raw signature without emitting it")
	}
	if string(strictA.Candidates[0].Content.Parts[2].ThoughtSignature) != rawPlaceholderThoughtSignature {
		t.Fatalf("AnthropicUnary tool placeholder decoded to %q", strictA.Candidates[0].Content.Parts[2].ThoughtSignature)
	}
	cachedThought, err := GeminiToAnthropic(&GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "go"}}}, {Role: "model", Parts: []GeminiPart{{Text: "t1", Thought: true}}}}}, TranslateOptions{ReplayCache: DefaultReplayCache, Model: config.ModelConfig{ID: "anthropic/test"}})
	if err != nil {
		t.Fatal(err)
	}
	var restoredSig string
	for _, msg := range cachedThought.Messages {
		for _, block := range msg.Content {
			if block.Type == "thinking" {
				restoredSig = block.Signature
			}
		}
	}
	if restoredSig != validB64Sig {
		t.Fatalf("cached thinking signature roundtrip = %q, want %q", restoredSig, validB64Sig)
	}

	// 2. Anthropic stream (split signature_delta across 2 chunks + tool_use)
	anthropicSSE := strings.Join([]string{
		`data: {"type":"message_start","message":{"id":"msg_s1","usage":{"input_tokens":50}}}`,
		``,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking"}}`,
		``,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"reasoning"}}`,
		``,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig_par"}}`,
		``,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"tial_2"}}`,
		``,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_2","name":"run_command"}}`,
		``,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"cmd\":\"ls\"}"}}`,
		``,
		`data: {"type":"content_block_stop","index":1}`,
		``,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":20}}`,
		``,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")
	var aChunks []*GeminiResponse
	if _, err := StreamAnthropicToGemini(strings.NewReader(anthropicSSE), "2tocom-qwen4-max/qwen4-max", func(c *GeminiResponse) error {
		aChunks = append(aChunks, c)
		return nil
	}); err != nil {
		t.Fatalf("StreamAnthropicToGemini: %v", err)
	}
	var sawSigChunk, sawPlaceholder bool
	for _, ch := range aChunks {
		strict := assertStrict(t, "AnthropicStream", ch)
		for _, cand := range strict.Candidates {
			if cand.Content == nil {
				continue
			}
			for _, p := range cand.Content.Parts {
				if p.Thought && len(p.ThoughtSignature) > 0 {
					sawSigChunk = true
				}

				if p.FunctionCall != nil {
					if string(p.ThoughtSignature) != rawPlaceholderThoughtSignature {
						t.Fatalf("AnthropicStream tool placeholder decoded to %q, want %q", p.ThoughtSignature, rawPlaceholderThoughtSignature)
					}
					sawPlaceholder = true
				}
			}
		}
	}
	if sawSigChunk || !sawPlaceholder || DefaultReplayCache.lookupThinking("reasoning") != "sig_partial_2" {
		t.Fatalf("expected no synthetic signature, cached stream signature, and placeholder tool call (sig=%v placeholder=%v)", sawSigChunk, sawPlaceholder)
	}

	// 3. OpenAI chat completions unary + stream
	oUnary, _ := OpenAIUnaryToGemini(&OpenAIResponse{
		ID: "chatcmpl_1",
		Choices: []OpenAIChoice{{
			FinishReason: "tool_calls",
			Message: &OpenAIRespMsg{
				ToolCalls: []OpenAIToolCall{{
					ID:       "call_1",
					Type:     "function",
					Function: OpenAIFunctionCall{Name: "read_file", Arguments: `{"path":"a.go"}`},
				}},
			},
		}},
	}, "openai/gpt-5")
	strictO := assertStrict(t, "OpenAIUnary", oUnary)
	if string(strictO.Candidates[0].Content.Parts[0].ThoughtSignature) != rawPlaceholderThoughtSignature {
		t.Fatalf("OpenAIUnary placeholder decoded to %q", strictO.Candidates[0].Content.Parts[0].ThoughtSignature)
	}

	openAISSE := strings.Join([]string{
		`data: {"id":"chatcmpl_2","choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_2","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"b.go\"}"}}]}}]}`,
		`data: {"id":"chatcmpl_2","choices":[{"finish_reason":"tool_calls","delta":{}}]}`,
		`data: [DONE]`,
	}, "\n")
	if _, err := StreamOpenAIToGemini(strings.NewReader(openAISSE), "openai/gpt-5", func(c *GeminiResponse) error {
		strict := assertStrict(t, "OpenAIStream", c)
		for _, cand := range strict.Candidates {
			if cand.Content == nil {
				continue
			}
			for _, p := range cand.Content.Parts {
				if p.FunctionCall != nil && string(p.ThoughtSignature) != rawPlaceholderThoughtSignature {
					t.Fatalf("OpenAIStream placeholder decoded to %q", p.ThoughtSignature)
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("StreamOpenAIToGemini: %v", err)
	}

	// 4. OpenAI Responses unary + stream (official with encrypted reasoning & non-official placeholder)
	rObjOfficial := &ResponsesObject{
		ID:     "resp_1",
		Status: "completed",
		Output: []json.RawMessage{
			json.RawMessage(`{"type":"reasoning","id":"rs_1","encrypted_content":"enc_abc"}`),
			json.RawMessage(`{"type":"function_call","call_id":"call_r1","name":"read_file","arguments":"{\"path\":\"go.mod\"}"}`),
		},
	}
	rUnaryOff, _, err := ResponsesUnaryToGemini(rObjOfficial, "openai/gpt-5.4", true)
	if err != nil {
		t.Fatalf("ResponsesUnaryToGemini official: %v", err)
	}
	assertStrict(t, "ResponsesUnaryOfficial", rUnaryOff)

	rUnaryThirdParty, _, err := ResponsesUnaryToGemini(rObjOfficial, "custom/gpt-5.4", false)
	if err != nil {
		t.Fatalf("ResponsesUnaryToGemini non-official: %v", err)
	}
	strictR3 := assertStrict(t, "ResponsesUnaryNonOfficial", rUnaryThirdParty)
	if string(strictR3.Candidates[0].Content.Parts[0].ThoughtSignature) != rawPlaceholderThoughtSignature {
		t.Fatalf("ResponsesUnary non-official placeholder decoded to %q", strictR3.Candidates[0].Content.Parts[0].ThoughtSignature)
	}

	responsesSSE := strings.Join([]string{
		`data: {"type":"response.completed","response":{"id":"resp_2","status":"completed","output":[{"type":"function_call","call_id":"call_r2","name":"read_file","arguments":"{\"path\":\"go.mod\"}"}]}}`,
		`data: [DONE]`,
	}, "\n")
	if _, err := StreamResponsesToGemini(strings.NewReader(responsesSSE), "custom/gpt-5.4", false, func(c *GeminiResponse) error {
		strict := assertStrict(t, "ResponsesStreamNonOfficial", c)
		for _, cand := range strict.Candidates {
			if cand.Content == nil {
				continue
			}
			for _, p := range cand.Content.Parts {
				if p.FunctionCall != nil && string(p.ThoughtSignature) != rawPlaceholderThoughtSignature {
					t.Fatalf("ResponsesStream placeholder decoded to %q", p.ThoughtSignature)
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("StreamResponsesToGemini: %v", err)
	}
}

func TestThoughtSignatureRoundTrip(t *testing.T) {
	officialSig := base64.StdEncoding.EncodeToString([]byte("anthropic-official-opaque-blob"))
	encodedOfficial := EncodeThoughtSignature(officialSig)
	if _, err := base64.StdEncoding.DecodeString(encodedOfficial); err != nil {
		t.Fatalf("encoded official sig %q is not valid standard base64: %v", encodedOfficial, err)
	}
	if got := DecodeAnthropicThoughtSignature(encodedOfficial); got != officialSig {
		t.Fatalf("official base64 signature should round-trip unchanged, got %q, want %q", got, officialSig)
	}

	rawCustom := "sig_abc-123:xyz"
	encodedCustom := EncodeThoughtSignature(rawCustom)
	if _, err := base64.StdEncoding.DecodeString(encodedCustom); err != nil {
		t.Fatalf("encoded custom sig %q is not valid standard base64: %v", encodedCustom, err)
	}
	if got := DecodeAnthropicThoughtSignature(encodedCustom); got != rawCustom {
		t.Fatalf("round-trip custom sig = %q, want %q", got, rawCustom)
	}

	// Foreign Gemini native signature (valid base64 without agy-anthropic-sig-v1: prefix)
	// must be stripped so switching from Gemini -> Claude mid-thread never 400s.
	foreignGeminiSig := base64.StdEncoding.EncodeToString([]byte("google-gemini-protobuf-blob"))
	if got := DecodeAnthropicThoughtSignature(foreignGeminiSig); got != "" {
		t.Fatalf("foreign Gemini signature should strip to empty for Anthropic, got %q", got)
	}

	if got := DecodeAnthropicThoughtSignature(PlaceholderThoughtSignature); got != "" {
		t.Fatalf("base64 placeholder should strip to empty, got %q", got)
	}
	if got := DecodeAnthropicThoughtSignature(rawPlaceholderThoughtSignature); got != "" {
		t.Fatalf("raw placeholder should strip to empty, got %q", got)
	}

	responsesSig := encodeResponsesReplaySig(
		json.RawMessage(`{"type":"function_call","call_id":"c1","name":"ls","arguments":"{}"}`),
		[]json.RawMessage{json.RawMessage(`{"type":"reasoning","id":"rs_1","encrypted_content":"enc"}`)},
	)
	if got := DecodeAnthropicThoughtSignature(responsesSig); got != "" {
		t.Fatalf("OpenAI Responses replay sig should strip for Anthropic, got %q", got)
	}
}

func TestGeminiToAnthropicDegradesInlineVideoToTextNote(t *testing.T) {
	req := &GeminiRequest{
		Contents: []GeminiContent{{
			Role: "user",
			Parts: []GeminiPart{
				{Text: "What happens here?"},
				{InlineData: &GeminiInlineData{MimeType: "video/mp4", Data: "AAAA"}},
			},
		}},
	}
	out, err := GeminiToAnthropic(req, TranslateOptions{
		Model: config.ModelConfig{ID: "claude-sonnet-4-6", MaxTokens: 4096},
	})
	if err != nil {
		t.Fatalf("GeminiToAnthropic: %v", err)
	}
	if len(out.Messages) != 1 || len(out.Messages[0].Content) != 2 {
		t.Fatalf("unexpected message structure: %+v", out.Messages)
	}
	vidBlock := out.Messages[0].Content[1]
	if vidBlock.Type != "text" || !strings.Contains(vidBlock.Text, "video/mp4") {
		t.Fatalf("expected video InlineData degraded to text note, got %+v", vidBlock)
	}
}

func TestGeminiToAnthropicGatesImageInputs(t *testing.T) {
	req := &GeminiRequest{
		Contents: []GeminiContent{{
			Role: "user",
			Parts: []GeminiPart{
				{InlineData: &GeminiInlineData{MimeType: "image/png", Data: "AAAA"}},
				{FileData: &GeminiFileData{MimeType: "image/png", FileURI: "https://example.com/a.png"}},
				{FileData: &GeminiFileData{MimeType: "image/png", FileURI: "   "}},
			},
		}},
	}
	out, err := GeminiToAnthropic(req, TranslateOptions{
		Model: config.ModelConfig{ID: "text-only", Inputs: []string{"text"}, MaxTokens: 4096},
	})
	if err != nil {
		t.Fatalf("GeminiToAnthropic: %v", err)
	}
	if len(out.Messages) != 1 || len(out.Messages[0].Content) != 2 {
		t.Fatalf("expected 2 degraded text notes (ignoring empty FileURI), got %+v", out.Messages)
	}
	for _, blk := range out.Messages[0].Content {
		if blk.Type != "text" || !strings.Contains(blk.Text, "image/png") {
			t.Fatalf("expected degraded image note, got %+v", blk)
		}
	}
}

func TestStreamAnthropicToGeminiEmptyOrCorruptFails(t *testing.T) {
	cases := []struct {
		name string
		sse  string
	}{
		{name: "empty", sse: ""},
		{name: "comments and ping only", sse: ": keepalive\n\nevent: ping\ndata: {\"type\":\"ping\"}\n\n"},
		{name: "malformed only", sse: "event: content_block_delta\ndata: {not json\n\ndata: [DONE]\n\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var chunks int
			_, err := StreamAnthropicToGemini(strings.NewReader(tc.sse), "minimax/MiniMax-M3.1-Flash", func(c *GeminiResponse) error {
				chunks++
				return nil
			})
			if err == nil {
				t.Fatalf("expected error for stream without valid SSE events, got nil (chunks=%d)", chunks)
			}
			if chunks != 0 {
				t.Fatalf("expected 0 chunks emitted, got %d", chunks)
			}
		})
	}
}

// ---- outgoing tool-call normalization --------------------------------------

// writeFileToolCtx builds a request context declaring write_file (with an
// explicit string Content) and call_mcp_tool (with an untyped Arguments),
// plus the conversation artifact directory in the system text.
func writeFileToolCtx() *ToolResponseContext {
	return NewToolResponseContext(&GeminiRequest{
		SystemInstruction: &GeminiContent{Parts: []GeminiPart{{
			Text: "Artifact Directory Path: /home/dev/.gemini/antigravity/brain/conv-1\n",
		}}},
		Tools: []GeminiTool{{FunctionDeclarations: []GeminiFunctionDeclaration{
			{
				Name: "write_file",
				Parameters: objSchema(map[string]any{
					"Path":    map[string]any{"type": "string"},
					"Content": map[string]any{"type": "string"},
				}),
			},
			{
				Name: "call_mcp_tool",
				Parameters: objSchema(map[string]any{
					"Arguments": map[string]any{},
				}),
			},
		}}},
	})
}

func TestAnthropicUnaryToGeminiNormalizesToolArgs(t *testing.T) {
	resp := &AnthropicResponse{
		ID:         "msg_norm1",
		StopReason: "tool_use",
		Content: []AnthropicContentBlock{
			{Type: "tool_use", ID: "toolu_1", Name: "write_file", Input: map[string]any{
				"Path":             "/repo/main.go",
				"Content":          `{"a":1}`,
				"ArtifactMetadata": map[string]any{"Summary": "misplaced"},
			}},
			{Type: "tool_use", ID: "toolu_2", Name: "write_file", Input: map[string]any{
				"Path":             "/home/dev/.gemini/antigravity/brain/conv-1/report.md",
				"Content":          "real artifact",
				"ArtifactMetadata": map[string]any{"Summary": "genuine"},
			}},
		},
	}
	g, _ := AnthropicUnaryToGemini(resp, "test/model", writeFileToolCtx())
	parts := g.Candidates[0].Content.Parts
	if len(parts) != 2 {
		t.Fatalf("expected 2 tool parts, got %d", len(parts))
	}
	ws := parts[0].FunctionCall
	if _, has := ws.Args["ArtifactMetadata"]; has {
		t.Fatalf("workspace write kept ArtifactMetadata: %#v", ws.Args)
	}
	if ws.Args["Content"] != `{"a":1}` || ws.Args["Path"] != "/repo/main.go" || ws.ID != "toolu_1" {
		t.Fatalf("workspace write args mangled: %#v", ws.Args)
	}
	art := parts[1].FunctionCall
	if _, has := art.Args["ArtifactMetadata"]; !has {
		t.Fatalf("genuine artifact write lost ArtifactMetadata: %#v", art.Args)
	}

	// Without a context the arguments pass through untouched.
	g2, _ := AnthropicUnaryToGemini(resp, "test/model")
	if _, has := g2.Candidates[0].Content.Parts[0].FunctionCall.Args["ArtifactMetadata"]; !has {
		t.Fatal("nil context must not normalize")
	}
}

func TestStreamAnthropicToGeminiNormalizesToolArgs(t *testing.T) {
	sse := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_norm2","usage":{"input_tokens":5}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_s1","name":"call_mcp_tool","input":{}}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"ServerName\":\"srv\",\"Arguments\":\"{\\\"Uri\\\":\\\"file:///x\\\"}\"}"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":7}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")
	var calls []*GeminiFunctionCall
	_, err := StreamAnthropicToGemini(strings.NewReader(sse), "test/model", func(c *GeminiResponse) error {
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
	if !ok || m["Uri"] != "file:///x" {
		t.Fatalf("stringified Arguments not coerced on stream: %#v", calls[0].Args)
	}
}

// ---- shared output-token capping -------------------------------------------

func TestResolveMaxOutputTokens(t *testing.T) {
	base := config.ModelConfig{ID: "m", DefaultMaxOut: 8192, MaxTokens: 16384, ContextWindow: 0}
	cases := []struct {
		name   string
		model  config.ModelConfig
		req    *GeminiRequest
		approx int
		want   int
	}{
		{"default when client omits", base, &GeminiRequest{}, 0, 8192},
		{"fallback 16384 without default", config.ModelConfig{ID: "m"}, &GeminiRequest{}, 0, 16384},
		{"client override respected", base, &GeminiRequest{GenerationConfig: &GeminiGenConfig{MaxOutputTokens: 4096}}, 0, 4096},
		{"oversized parent request clamps to model cap", base, &GeminiRequest{GenerationConfig: &GeminiGenConfig{MaxOutputTokens: 65536}}, 0, 16384},
		{
			"context headroom caps output",
			config.ModelConfig{ID: "m", DefaultMaxOut: 16384, MaxTokens: 32768, ContextWindow: 20000},
			&GeminiRequest{GenerationConfig: &GeminiGenConfig{MaxOutputTokens: 16384}},
			18000,
			1100, // 20000 - 18000 - max(256, 900)
		},
		{
			"headroom never collapses below floor",
			config.ModelConfig{ID: "m", DefaultMaxOut: 16384, MaxTokens: 32768, ContextWindow: 20000},
			&GeminiRequest{},
			19990,
			1024,
		},
		{
			"floor respects a smaller cap",
			config.ModelConfig{ID: "m", DefaultMaxOut: 16384, MaxTokens: 512, ContextWindow: 20000},
			&GeminiRequest{},
			19990,
			512,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveMaxOutputTokens(tc.req, TranslateOptions{Model: tc.model, ApproxInputTokens: tc.approx})
			if got != tc.want {
				t.Fatalf("resolveMaxOutputTokens = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestTranslatorsCapOversizedParentMaxOutputTokens(t *testing.T) {
	model := config.ModelConfig{ID: "executor", SupportsTools: true, DefaultMaxOut: 8192, MaxTokens: 16384}
	req := &GeminiRequest{
		Contents:         []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "go"}}}},
		GenerationConfig: &GeminiGenConfig{MaxOutputTokens: 65536},
	}
	opts := TranslateOptions{Model: model}

	aReq, err := GeminiToAnthropic(req, opts)
	if err != nil {
		t.Fatal(err)
	}
	if aReq.MaxTokens != 16384 {
		t.Fatalf("anthropic max_tokens = %d, want 16384", aReq.MaxTokens)
	}
	oReq, err := GeminiToOpenAI(req, opts)
	if err != nil {
		t.Fatal(err)
	}
	if oReq.MaxCompletionTokens != 16384 {
		t.Fatalf("openai max_completion_tokens = %d, want 16384", oReq.MaxCompletionTokens)
	}
	rReq, err := GeminiToResponses(req, ResponsesOptions{TranslateOptions: opts})
	if err != nil {
		t.Fatal(err)
	}
	if rReq.MaxOutputTokens != 16384 {
		t.Fatalf("responses max_output_tokens = %d, want 16384", rReq.MaxOutputTokens)
	}
}

func TestAnthropicThinkingBudgetStaysBelowCappedMaxTokens(t *testing.T) {
	model := config.ModelConfig{
		ID: "small-executor", Reasoning: true, MaxTokens: 2048, DefaultMaxOut: 2048,
		Thinking: config.ThinkingConfig{Mode: "enabled", BudgetTokens: 32768},
	}
	req := &GeminiRequest{
		Contents:         []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "go"}}}},
		GenerationConfig: &GeminiGenConfig{MaxOutputTokens: 65536, ThinkingConfig: &GeminiThinkingConfig{ThinkingBudget: 60000}},
	}
	aReq, err := GeminiToAnthropic(req, TranslateOptions{Model: model})
	if err != nil {
		t.Fatal(err)
	}
	if aReq.MaxTokens != 2048 {
		t.Fatalf("max_tokens = %d, want 2048", aReq.MaxTokens)
	}
	if aReq.Thinking == nil || aReq.Thinking.Type != "enabled" {
		t.Fatalf("thinking config lost: %+v", aReq.Thinking)
	}
	if aReq.Thinking.BudgetTokens >= aReq.MaxTokens {
		t.Fatalf("budget_tokens %d must stay < max_tokens %d", aReq.Thinking.BudgetTokens, aReq.MaxTokens)
	}

	// A cap below the minimum thinking budget disables thinking cleanly.
	model.MaxTokens = 1024
	model.DefaultMaxOut = 1024
	aReq2, err := GeminiToAnthropic(req, TranslateOptions{Model: model})
	if err != nil {
		t.Fatal(err)
	}
	if aReq2.Thinking == nil || aReq2.Thinking.Type != "disabled" {
		t.Fatalf("tiny max_tokens must disable thinking: %+v", aReq2.Thinking)
	}
}

func TestAnthropicAdaptiveClampsWhenEffortsEmpty(t *testing.T) {
	model := config.ModelConfig{
		ID: "claude-sonnet-4-6", Reasoning: true, MaxTokens: 16384, DefaultMaxOut: 16384,
		Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive"},
	}
	req := &GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "go"}}}}}
	for _, tc := range []struct {
		override string
		want     string
	}{
		{"ultra", "max"},
		{"xhigh", "high"},
		{"minimal", "low"},
		{"high", "high"},
	} {
		out, err := GeminiToAnthropic(req, TranslateOptions{Model: model, EffortOverride: tc.override})
		if err != nil {
			t.Fatalf("GeminiToAnthropic(%s): %v", tc.override, err)
		}
		if out.Thinking == nil || out.Thinking.Type != "adaptive" || out.OutputConfig == nil || out.OutputConfig.Effort != tc.want {
			t.Fatalf("override %s -> thinking=%+v output=%+v, want effort %s", tc.override, out.Thinking, out.OutputConfig, tc.want)
		}
	}
}

func TestAnthropicOffEffortParityAcrossSources(t *testing.T) {
	for _, mode := range []string{"anthropic-adaptive", "enabled"} {
		for _, tc := range []struct {
			name         string
			override     string
			level        string
			defaultLevel string
		}{
			{"override", " off ", "", "high"},
			{"thinking-level", "", "OFF", "high"},
			{"default-level", "", "", "off"},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				model := config.ModelConfig{
					ID: "claude-test", Reasoning: true, MaxTokens: 256, DefaultMaxOut: 256,
					Thinking: config.ThinkingConfig{Mode: mode, DefaultLevel: tc.defaultLevel},
				}
				req := &GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "hi"}}}}}
				if tc.level != "" {
					req.GenerationConfig = &GeminiGenConfig{ThinkingConfig: &GeminiThinkingConfig{ThinkingLevel: tc.level}}
				}
				out, err := GeminiToAnthropic(req, TranslateOptions{Model: model, EffortOverride: tc.override})
				if err != nil {
					t.Fatalf("GeminiToAnthropic: %v", err)
				}
				if out.Thinking == nil || out.Thinking.Type != "disabled" {
					t.Fatalf("thinking = %+v, want disabled", out.Thinking)
				}
				if out.OutputConfig != nil {
					t.Fatalf("expected nil output_config when off, got %+v", out.OutputConfig)
				}
				if out.MaxTokens != 512 {
					t.Fatalf("MaxTokens = %d, want 512", out.MaxTokens)
				}
			})
		}
	}
}

func TestAnthropicUnsignedThinkingBoundaryAndBackfill(t *testing.T) {
	deepSeekModel := config.ModelConfig{
		ID: "deepseek-v4.1-flash", Reasoning: true, MaxTokens: 16384, DefaultMaxOut: 8192,
		Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", DefaultLevel: "high"},
	}
	claudeModel := config.ModelConfig{
		ID: "claude-sonnet-4-5", Reasoning: true, MaxTokens: 16384, DefaultMaxOut: 8192,
		Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", DefaultLevel: "high"},
	}
	toolDecl := []GeminiTool{{FunctionDeclarations: []GeminiFunctionDeclaration{{Name: "read_file", Parameters: map[string]any{"type": "object"}}}}}

	t.Run("non-Claude forwards unsigned thinking with signature omitted", func(t *testing.T) {
		req := &GeminiRequest{
			Tools: toolDecl,
			Contents: []GeminiContent{
				{Role: "user", Parts: []GeminiPart{{Text: "inspect"}}},
				{Role: "model", Parts: []GeminiPart{
					{Text: "check main.go first", Thought: true},
					{FunctionCall: &GeminiFunctionCall{ID: "call_1", Name: "read_file", Args: map[string]any{}}},
				}},
				{Role: "user", Parts: []GeminiPart{{FunctionResponse: &GeminiFunctionResponse{ID: "call_1", Name: "read_file", Response: map[string]any{"ok": true}}}}},
			},
		}
		out, err := GeminiToAnthropic(req, TranslateOptions{Model: deepSeekModel, OfficialAnthropic: false})
		if err != nil {
			t.Fatalf("GeminiToAnthropic: %v", err)
		}
		raw, _ := json.Marshal(out)
		if strings.Contains(string(raw), `"signature"`) {
			t.Fatalf("expected signature key omitted for unsigned thinking: %s", raw)
		}
		assistant := out.Messages[1]
		if len(assistant.Content) != 2 || assistant.Content[0].Type != "thinking" || assistant.Content[0].Thinking != "check main.go first" || assistant.Content[1].Type != "tool_use" {
			t.Fatalf("unexpected assistant blocks: %+v", assistant.Content)
		}
	})

	t.Run("non-Claude backfills placeholder thinking on unsigned tool_use turn when thinking active", func(t *testing.T) {
		req := &GeminiRequest{
			Tools: toolDecl,
			Contents: []GeminiContent{
				{Role: "user", Parts: []GeminiPart{{Text: "handoff"}}},
				{Role: "model", Parts: []GeminiPart{{FunctionCall: &GeminiFunctionCall{ID: "call_2", Name: "read_file", Args: map[string]any{}}}}},
				{Role: "user", Parts: []GeminiPart{{FunctionResponse: &GeminiFunctionResponse{ID: "call_2", Name: "read_file", Response: map[string]any{"ok": true}}}}},
			},
		}
		out, err := GeminiToAnthropic(req, TranslateOptions{Model: deepSeekModel, OfficialAnthropic: false})
		if err != nil {
			t.Fatalf("GeminiToAnthropic: %v", err)
		}
		assistant := out.Messages[1]
		if len(assistant.Content) < 2 || assistant.Content[0].Type != "thinking" || strings.TrimSpace(assistant.Content[0].Thinking) == "" {
			t.Fatalf("expected non-empty backfilled thinking block first, got: %+v", assistant.Content)
		}
		// When thinking is disabled via effort override, no backfill should happen.
		disabledOut, err := GeminiToAnthropic(req, TranslateOptions{Model: deepSeekModel, OfficialAnthropic: false, EffortOverride: "off"})
		if err != nil {
			t.Fatalf("GeminiToAnthropic(off): %v", err)
		}
		if len(disabledOut.Messages[1].Content) != 1 || disabledOut.Messages[1].Content[0].Type != "tool_use" {
			t.Fatalf("did not expect backfill when thinking disabled: %+v", disabledOut.Messages[1].Content)
		}
	})

	t.Run("consecutive merged assistant turns keep thinking blocks first", func(t *testing.T) {
		req := &GeminiRequest{
			Tools: toolDecl,
			Contents: []GeminiContent{
				{Role: "user", Parts: []GeminiPart{{Text: "step"}}},
				{Role: "model", Parts: []GeminiPart{{Text: "preface"}}},
				{Role: "model", Parts: []GeminiPart{
					{Text: "deep thought", Thought: true},
					{FunctionCall: &GeminiFunctionCall{ID: "call_3", Name: "read_file", Args: map[string]any{}}},
				}},
				{Role: "user", Parts: []GeminiPart{{FunctionResponse: &GeminiFunctionResponse{ID: "call_3", Name: "read_file", Response: map[string]any{"ok": true}}}}},
			},
		}
		out, err := GeminiToAnthropic(req, TranslateOptions{Model: deepSeekModel, OfficialAnthropic: false})
		if err != nil {
			t.Fatalf("GeminiToAnthropic: %v", err)
		}
		assistant := out.Messages[1]
		if len(assistant.Content) != 3 || assistant.Content[0].Type != "thinking" || assistant.Content[1].Type != "text" || assistant.Content[2].Type != "tool_use" {
			t.Fatalf("expected [thinking text tool_use], got: %+v", assistant.Content)
		}
	})

	t.Run("official Anthropic and Claude proxies drop unsigned thinking and never backfill", func(t *testing.T) {
		req := &GeminiRequest{
			Tools: toolDecl,
			Contents: []GeminiContent{
				{Role: "user", Parts: []GeminiPart{{Text: "run"}}},
				{Role: "model", Parts: []GeminiPart{
					{Text: "unsigned thought", Thought: true},
					{FunctionCall: &GeminiFunctionCall{ID: "call_4", Name: "read_file", Args: map[string]any{}}},
				}},
				{Role: "user", Parts: []GeminiPart{{FunctionResponse: &GeminiFunctionResponse{ID: "call_4", Name: "read_file", Response: map[string]any{"ok": true}}}}},
			},
		}
		for _, tc := range []struct {
			name string
			opts TranslateOptions
		}{
			{"official endpoint", TranslateOptions{Model: deepSeekModel, OfficialAnthropic: true}},
			{"claude behind proxy", TranslateOptions{Model: claudeModel, OfficialAnthropic: false}},
		} {
			out, err := GeminiToAnthropic(req, tc.opts)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			assistant := out.Messages[1]
			if len(assistant.Content) != 1 || assistant.Content[0].Type != "tool_use" {
				t.Fatalf("%s: expected only tool_use (no unsigned thinking), got %+v", tc.name, assistant.Content)
			}
		}
	})
}

func TestStreamAnthropicToGeminiBlockStartSignatureAndStopCleanup(t *testing.T) {
	cache := NewReplayCache(0, 0, 0)
	sse := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_sig","usage":{"input_tokens":5}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":"sig-start-"}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"step 1"}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"end"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"step 2"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")
	var chunks []*GeminiResponse
	_, err := StreamAnthropicToGemini(strings.NewReader(sse), "test/model", func(c *GeminiResponse) error {
		chunks = append(chunks, c)
		return nil
	}, cache)
	if err != nil {
		t.Fatal(err)
	}
	if got := cache.lookupThinking("step 1"); got != "sig-start-end" {
		t.Fatalf("cached signature = %q, want %q", got, "sig-start-end")
	}
	for _, chunk := range chunks {
		for _, cand := range chunk.Candidates {
			if cand.Content == nil {
				continue
			}
			for _, p := range cand.Content.Parts {
				if p.Thought && p.ThoughtSignature != "" {
					t.Fatalf("must not emit synthetic ThoughtSignature on Gemini wire: %+v", p)
				}
			}
		}
	}
}

func TestAnthropicUnaryToGeminiSynthesizesEmptyToolID(t *testing.T) {
	resp := &AnthropicResponse{
		ID:         "msg_empty_id",
		StopReason: "tool_use",
		Content: []AnthropicContentBlock{
			{Type: "tool_use", ID: "", Name: "lookup", Input: map[string]any{"q": "a"}},
			{Type: "tool_use", ID: "   ", Name: "lookup", Input: map[string]any{"q": "b"}},
			{Type: "tool_use", ID: "toolu_explicit", Name: "lookup", Input: map[string]any{"q": "c"}},
		},
	}
	got, _ := AnthropicUnaryToGemini(resp, "anthropic/claude-test")
	var calls []*GeminiFunctionCall
	for _, p := range got.Candidates[0].Content.Parts {
		if p.FunctionCall != nil {
			calls = append(calls, p.FunctionCall)
		}
	}
	if len(calls) != 3 {
		t.Fatalf("expected 3 function calls, got %d", len(calls))
	}
	if strings.TrimSpace(calls[0].ID) == "" || calls[0].ID != deterministicToolID(0, 0, 0, "lookup") {
		t.Fatalf("first synthesized id mismatch: got %q, want %q", calls[0].ID, deterministicToolID(0, 0, 0, "lookup"))
	}
	if strings.TrimSpace(calls[1].ID) == "" || calls[1].ID == calls[0].ID {
		t.Fatalf("second synthesized id must be non-empty and distinct from first: %q vs %q", calls[1].ID, calls[0].ID)
	}
	if calls[2].ID != "toolu_explicit" {
		t.Fatalf("explicit id must be preserved, got %q", calls[2].ID)
	}
}

func TestStreamAnthropicToGeminiSynthesizesEmptyToolID(t *testing.T) {
	sse := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_stream_empty_id","usage":{"input_tokens":5}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"","name":"lookup","input":{}}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"q\":\"a\"}"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"  ","name":"lookup","input":{}}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"q\":\"b\"}"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":1}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")

	var calls []*GeminiFunctionCall
	_, err := StreamAnthropicToGemini(strings.NewReader(sse), "anthropic/claude-test", func(c *GeminiResponse) error {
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
	})
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 function calls, got %d", len(calls))
	}
	if strings.TrimSpace(calls[0].ID) == "" || calls[0].ID != deterministicToolID(0, 0, 0, "lookup") {
		t.Fatalf("first streamed id mismatch: got %q, want %q", calls[0].ID, deterministicToolID(0, 0, 0, "lookup"))
	}
	if strings.TrimSpace(calls[1].ID) == "" || calls[1].ID == calls[0].ID {
		t.Fatalf("second streamed id must be non-empty and distinct: %q vs %q", calls[1].ID, calls[0].ID)
	}
}
