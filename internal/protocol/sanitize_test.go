package protocol

import (
	"encoding/json"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

func TestSanitizeOrphanNestedToolResultDoesNotSerializeImage(t *testing.T) {
	const imageData = "ZmFrZS1pbWFnZQ=="
	structured := []AnthropicContentBlock{
		{Type: "text", Text: "safe nested text"},
		{Type: "image", Source: &AnthropicMediaSource{Type: "base64", MediaType: "image/png", Data: imageData}},
	}
	raw, err := json.Marshal(structured)
	if err != nil {
		t.Fatal(err)
	}
	var generic []any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]any{"typed": structured, "generic": generic} {
		t.Run(name, func(t *testing.T) {
			out := toolResultAsText(AnthropicContentBlock{Type: "tool_result", Content: content})
			if out.Type != "text" || !strings.Contains(out.Text, "safe nested text") || !strings.Contains(out.Text, "[Attached image omitted]") || strings.Contains(out.Text, imageData) {
				t.Fatalf("unsafe degraded tool result: %+v", out)
			}
		})
	}
}

// Reproduces the context-summarization failure: a functionResponse whose
// functionCall was summarized away must not reach the upstream as tool_result.
func TestSanitizeOrphanToolResultAndToolUse(t *testing.T) {
	model := config.ModelConfig{ID: "MiniMax-M3.1-Flash", SupportsTools: true, MaxTokens: 1000}
	req := &GeminiRequest{
		Contents: []GeminiContent{
			{Role: "user", Parts: []GeminiPart{{Text: "Summary of earlier conversation"}}},
			// Orphan: the matching functionCall was dropped by summarization.
			{Role: "user", Parts: []GeminiPart{{FunctionResponse: &GeminiFunctionResponse{
				ID: "call_15513674628401078492", Name: "run_command", Response: map[string]any{"output": "ok"},
			}}}},
			// Dangling: functionCall with no response afterwards.
			{Role: "model", Parts: []GeminiPart{{FunctionCall: &GeminiFunctionCall{
				ID: "call_dangling", Name: "read_file", Args: map[string]any{"path": "a.go"},
			}}}},
			{Role: "user", Parts: []GeminiPart{{Text: "Please continue"}}},
		},
	}
	out, err := GeminiToAnthropic(req, TranslateOptions{Model: model})
	if err != nil {
		t.Fatalf("translate: %v", err)
	}
	for _, m := range out.Messages {
		for _, b := range m.Content {
			if b.Type == "tool_result" || b.Type == "tool_use" {
				t.Fatalf("expected no unpaired tool blocks, found %s in %s message", b.Type, m.Role)
			}
		}
	}
}

func TestSanitizeKeepsValidPairs(t *testing.T) {
	model := config.ModelConfig{ID: "m", SupportsTools: true, MaxTokens: 1000}
	req := &GeminiRequest{
		Contents: []GeminiContent{
			{Role: "user", Parts: []GeminiPart{{Text: "list files"}}},
			{Role: "model", Parts: []GeminiPart{{FunctionCall: &GeminiFunctionCall{ID: "c1", Name: "ls"}}}},
			{Role: "user", Parts: []GeminiPart{
				{Text: "note"},
				{FunctionResponse: &GeminiFunctionResponse{ID: "c1", Name: "ls", Response: map[string]any{"output": "a.go"}}},
			}},
		},
	}
	out, err := GeminiToAnthropic(req, TranslateOptions{Model: model})
	if err != nil {
		t.Fatalf("translate: %v", err)
	}
	last := out.Messages[len(out.Messages)-1]
	if last.Content[0].Type != "tool_result" || last.Content[0].ToolUseID != "c1" {
		t.Fatalf("expected valid tool_result kept and moved first, got %+v", last.Content)
	}
}

// Reproduces the self-reinforcing null-args loop: an empty-arg tool_use whose
// result was a validation error, plus leaked XML/fim tool markup in assistant
// text, must be neutralized to prose so the model stops imitating the pattern.
func TestSanitizeNeutralizesDegradedToolLoop(t *testing.T) {
	model := config.ModelConfig{ID: "m", SupportsTools: true, MaxTokens: 1000}
	req := &GeminiRequest{
		Contents: []GeminiContent{
			{Role: "user", Parts: []GeminiPart{{Text: "continue"}}},
			{Role: "model", Parts: []GeminiPart{
				{Text: "Running tests now.\n<|fim_prefix|>\n<parameter=cmd>\ngo test\n"},
				{FunctionCall: &GeminiFunctionCall{ID: "d1", Name: "run_command", Args: nil}},
			}},
			{Role: "user", Parts: []GeminiPart{
				{FunctionResponse: &GeminiFunctionResponse{ID: "d1", Name: "run_command", Response: map[string]any{"error": "invalid arguments: expected a JSON object, got null"}}},
			}},
			{Role: "user", Parts: []GeminiPart{{Text: "tiếp"}}},
		},
	}
	out, err := GeminiToAnthropic(req, TranslateOptions{Model: model})
	if err != nil {
		t.Fatalf("translate: %v", err)
	}
	for _, m := range out.Messages {
		for _, b := range m.Content {
			if b.Type == "tool_use" || b.Type == "tool_result" {
				t.Fatalf("degraded tool block not neutralized: %s in %s message", b.Type, m.Role)
			}
			if b.Type == "text" && (strings.Contains(b.Text, "fim_prefix") || strings.Contains(b.Text, "<parameter=")) {
				t.Fatalf("leaked tool markup not stripped: %q", b.Text)
			}
		}
	}
}

func TestStreamEmptyToolArgsPreservesArgsObject(t *testing.T) {
	sse := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"m1","usage":{"input_tokens":5}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call_0","name":"list_plugin_accounts","input":{}}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")

	var chunks []*GeminiResponse
	_, err := StreamAnthropicToGemini(strings.NewReader(sse), "qwen/qwen4-max", func(c *GeminiResponse) error {
		chunks = append(chunks, c)
		return nil
	})
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if len(chunks) < 1 {
		t.Fatalf("expected chunks, got 0")
	}
	raw, err := json.Marshal(chunks[0])
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(raw), `"args":{}`) {
		t.Fatalf("expected serialized JSON to preserve empty args object, got %s", string(raw))
	}
}

func TestParametersJsonSchemaAndModelRoleFunctionResponse(t *testing.T) {
	model := config.ModelConfig{ID: "MiniMax-M3.1-Flash", SupportsTools: true, MaxTokens: 1000}
	req := &GeminiRequest{
		Tools: []GeminiTool{{
			FunctionDeclarations: []GeminiFunctionDeclaration{{
				Name: "read_file",
				ParametersJsonSchema: map[string]any{
					"$schema": "https://json-schema.org/draft/2020-12/schema",
					"type":    "object",
					"properties": map[string]any{
						"Path": map[string]any{"type": "string"},
					},
					"required": []any{"Path"},
				},
			}},
		}},
		Contents: []GeminiContent{
			{Role: "user", Parts: []GeminiPart{{Text: "Read go.mod"}}},
			{Role: "model", Parts: []GeminiPart{{FunctionCall: &GeminiFunctionCall{ID: "call_1", Name: "read_file", Args: map[string]any{"Path": "go.mod"}}}}},
			// Antigravity sends functionResponse under role="model"; must translate to role="user"
			{Role: "model", Parts: []GeminiPart{{FunctionResponse: &GeminiFunctionResponse{ID: "call_1", Name: "read_file", Response: map[string]any{"output": "module agy-byom"}}}}},
		},
	}

	out, err := GeminiToAnthropic(req, TranslateOptions{Model: model})
	if err != nil {
		t.Fatalf("translate: %v", err)
	}
	if len(out.Tools) != 1 {
		t.Fatalf("expected 1 tool, got %d", len(out.Tools))
	}
	props, _ := out.Tools[0].InputSchema["properties"].(map[string]any)
	if _, ok := props["Path"]; !ok {
		t.Fatalf("expected Path property from parametersJsonSchema, got %+v", out.Tools[0].InputSchema)
	}
	if _, hasSchema := out.Tools[0].InputSchema["$schema"]; hasSchema {
		t.Fatalf("expected $schema stripped from tool input_schema")
	}
	if len(out.Messages) != 3 || out.Messages[1].Role != "assistant" || out.Messages[2].Role != "user" {
		t.Fatalf("expected [user, assistant(tool_use), user(tool_result)], got roles %+v", out.Messages)
	}
	if out.Messages[2].Content[0].Type != "tool_result" || out.Messages[2].Content[0].ToolUseID != "call_1" {
		t.Fatalf("expected paired tool_result in user role, got %+v", out.Messages[2].Content)
	}
}

func TestSanitizeToolPairsDemotesDuplicateToolResult(t *testing.T) {
	messages := []AnthropicMessage{
		{
			Role: "assistant",
			Content: []AnthropicContentBlock{
				{Type: "tool_use", ID: "call_1", Name: "lookup", Input: map[string]any{"q": "a"}},
			},
		},
		{
			Role: "user",
			Content: []AnthropicContentBlock{
				{Type: "tool_result", ToolUseID: "call_1", Content: "first result"},
				{Type: "tool_result", ToolUseID: "call_1", Content: "duplicate result"},
			},
		},
	}

	out := sanitizeToolPairs(messages)
	if len(out) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(out))
	}
	userBlocks := out[1].Content
	if len(userBlocks) != 2 {
		t.Fatalf("expected 2 content blocks in user message, got %d: %+v", len(userBlocks), userBlocks)
	}
	if userBlocks[0].Type != "tool_result" || userBlocks[0].ToolUseID != "call_1" || userBlocks[0].Content != "first result" {
		t.Fatalf("first tool_result must be kept verbatim, got %+v", userBlocks[0])
	}
	if userBlocks[1].Type != "text" || !strings.HasPrefix(userBlocks[1].Text, "[Earlier tool result]\n") || !strings.Contains(userBlocks[1].Text, "duplicate result") {
		t.Fatalf("duplicate tool_result must be demoted to [Earlier tool result] text, got %+v", userBlocks[1])
	}
}
