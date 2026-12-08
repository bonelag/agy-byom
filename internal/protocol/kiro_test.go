package protocol

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// kiroFrameBytes builds one AWS event-stream frame with the given event type.
func kiroFrameBytes(t *testing.T, eventType string, payload any) []byte {
	t.Helper()
	var headers []byte
	add := func(name, value string) {
		headers = append(headers, byte(len(name)))
		headers = append(headers, name...)
		headers = append(headers, 7)
		var l [2]byte
		binary.BigEndian.PutUint16(l[:], uint16(len(value)))
		headers = append(headers, l[:]...)
		headers = append(headers, value...)
	}
	add(":message-type", "event")
	add(":event-type", eventType)
	add(":content-type", "application/json")
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	total := 12 + len(headers) + len(body) + 4
	out := make([]byte, 12, total)
	binary.BigEndian.PutUint32(out[0:4], uint32(total))
	binary.BigEndian.PutUint32(out[4:8], uint32(len(headers)))
	out = append(out, headers...)
	out = append(out, body...)
	return append(out, 0, 0, 0, 0)
}

func kiroTestNames() map[string]string { return map[string]string{"mangled_ab12": "real.name"} }

func TestBuildKiroRequestLiftsNestedToolImages(t *testing.T) {
	const imageData = "ZmFrZS1pbWFnZQ=="
	blocks := []AnthropicContentBlock{
		{Type: "text", Text: "result text"},
		{Type: "image", Source: &AnthropicMediaSource{Type: "base64", MediaType: "image/png", Data: imageData}},
		{Type: "image", Source: &AnthropicMediaSource{Type: "base64", MediaType: "image/png", Data: "invalid@base64!"}},
	}
	rawBlocks, _ := json.Marshal(blocks)
	var generic []any
	if err := json.Unmarshal(rawBlocks, &generic); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]any{"typed": blocks, "generic": generic} {
		t.Run(name, func(t *testing.T) {
			req := &AnthropicRequest{Messages: []AnthropicMessage{
				{Role: "user", Content: []AnthropicContentBlock{{Type: "text", Text: "inspect"}}},
				{Role: "assistant", Content: []AnthropicContentBlock{{Type: "tool_use", ID: "call-1", Name: "inspect", Input: map[string]any{"x": 1}}}},
				{Role: "user", Content: []AnthropicContentBlock{{Type: "tool_result", ToolUseID: "call-1", Content: content}}},
			}}
			raw, err := BuildKiroRequest(req, "m", "", false, "")
			if err != nil {
				t.Fatal(err)
			}
			var body kiroRequestBody
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Fatal(err)
			}
			user := body.ConversationState.CurrentMessage.UserInputMessage
			if user == nil || len(user.Images) != 1 || user.Images[0].Source.Bytes != imageData {
				t.Fatalf("valid tool image not lifted or invalid image retained: %+v", user)
			}
			if user.Context == nil || len(user.Context.ToolResults) != 1 || len(user.Context.ToolResults[0].Content) == 0 {
				t.Fatalf("tool result missing: %+v", user.Context)
			}
			text := user.Context.ToolResults[0].Content[0].Text
			if !strings.Contains(text, "result text") || !strings.Contains(text, "[Attached image omitted]") || strings.Contains(text, imageData) || strings.Contains(text, "invalid@base64!") {
				t.Fatalf("tool result text contains encoded media or loses text/placeholder: %q", text)
			}
		})
	}
}

func TestBuildKiroRequestConversation(t *testing.T) {
	req := &AnthropicRequest{
		System: []AnthropicTextBlock{{Type: "text", Text: "You are terse."}},
		Messages: []AnthropicMessage{
			{Role: "user", Content: []AnthropicContentBlock{{Type: "text", Text: "hi"}}},
			{Role: "assistant", Content: []AnthropicContentBlock{{Type: "tool_use", ID: "call/1", Name: "read.file", Input: map[string]any{"path": "a"}}}},
			{Role: "user", Content: []AnthropicContentBlock{{Type: "tool_result", ToolUseID: "call/1", Content: "ok"}}},
			{Role: "user", Content: []AnthropicContentBlock{{Type: "text", Text: "next"}}},
		},
		Tools: []AnthropicTool{{Name: "read.file", Description: "read", InputSchema: map[string]any{"type": "object"}}},
	}
	raw, err := BuildKiroRequest(req, "claude-sonnet-4.5", "arn:aws:codewhisperer:us-east-1:1:profile/x", false, "")
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		ConversationState struct {
			History []struct {
				User *struct {
					Content string `json:"content"`
					Images  []any  `json:"images"`
					Context *struct {
						Tools []struct {
							Spec struct{ Name string } `json:"toolSpecification"`
						} `json:"tools"`
						ToolResults []struct{ ToolUseID string } `json:"toolResults"`
					} `json:"userInputMessageContext"`
					CachePoint *struct{ Type string } `json:"cachePoint"`
				} `json:"userInputMessage"`
				Asst *struct {
					ToolUses []struct{ Name, ToolUseID string } `json:"toolUses"`
				} `json:"assistantResponseMessage"`
			} `json:"history"`
			CurrentMessage struct {
				UserInputMessage struct {
					Content string `json:"content"`
					Context *struct {
						ToolResults []struct{ ToolUseID string } `json:"toolResults"`
					} `json:"userInputMessageContext"`
					CachePoint *struct{ Type string } `json:"cachePoint"`
				} `json:"userInputMessage"`
			} `json:"currentMessage"`
		} `json:"conversationState"`
		AgentMode  string `json:"agentMode"`
		ProfileArn string `json:"profileArn"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	if body.AgentMode != "vibe" || body.ProfileArn == "" {
		t.Fatalf("agentMode/profile = %q/%q", body.AgentMode, body.ProfileArn)
	}
	if len(body.ConversationState.History) != 2 {
		t.Fatalf("history len = %d, want 2 (the tool result merges into the next user turn)", len(body.ConversationState.History))
	}
	first := body.ConversationState.History[0].User
	if first == nil {
		t.Fatal("conversation must open with a user message")
	}
	if !strings.HasPrefix(first.Content, "You are terse.\n\n") || !strings.HasSuffix(first.Content, "hi") {
		t.Fatalf("first user content = %q", first.Content)
	}
	if first.CachePoint == nil || first.CachePoint.Type != "default" {
		t.Fatal("instructions must carry a cache point")
	}
	asst := body.ConversationState.History[1].Asst
	if asst == nil || len(asst.ToolUses) != 1 {
		t.Fatalf("assistant tool uses = %+v", asst)
	}
	if asst.ToolUses[0].ToolUseID == "call/1" {
		t.Fatal("tool id must be sanitized for Kiro")
	}
	if asst.ToolUses[0].Name == "read.file" || !strings.HasPrefix(asst.ToolUses[0].Name, "read_file_") {
		t.Fatalf("tool name = %q, want mangled", asst.ToolUses[0].Name)
	}
	cur := body.ConversationState.CurrentMessage.UserInputMessage
	if cur.Content != "next" || cur.CachePoint == nil {
		t.Fatalf("current message = %+v", cur)
	}
	if cur.Context == nil || len(cur.Context.ToolResults) != 1 {
		t.Fatalf("current tool results = %+v", cur.Context)
	}
}

func TestBuildKiroRequestThinking(t *testing.T) {
	req := &AnthropicRequest{
		Messages: []AnthropicMessage{{Role: "user", Content: []AnthropicContentBlock{{Type: "text", Text: "hi"}}}},
	}
	raw, err := BuildKiroRequest(req, "auto", "", true, "high")
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		ConversationState struct {
			CurrentMessage struct {
				UserInputMessage struct{ Content string } `json:"userInputMessage"`
			} `json:"currentMessage"`
		} `json:"conversationState"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	content := body.ConversationState.CurrentMessage.UserInputMessage.Content
	if !strings.HasPrefix(content, "<thinking_mode>enabled</thinking_mode><max_thinking_length>30000</max_thinking_length>\n\n") {
		t.Fatalf("thinking preamble missing: %q", content)
	}
}

func TestKiroStreamTextAndUsage(t *testing.T) {
	var in bytes.Buffer
	in.Write(kiroFrameBytes(t, "assistantResponseEvent", map[string]string{"content": "Hel"}))
	in.Write(kiroFrameBytes(t, "assistantResponseEvent", map[string]string{"content": "lo"}))
	in.Write(kiroFrameBytes(t, "metadataEvent", map[string]any{
		"stopReason": "END_TURN",
		"tokenUsage": map[string]any{"inputTokens": 7, "outputTokens": 2, "cacheReadInputTokens": 3},
	}))
	resp, err := KiroStreamToAnthropic(context.Background(), &in, "claude-sonnet-4.5", false, nil, 200000)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Content) != 1 || resp.Content[0].Text != "Hello" {
		t.Fatalf("content = %+v", resp.Content)
	}
	if resp.Usage.InputTokens != 7 || resp.Usage.OutputTokens != 2 || resp.Usage.CacheReadInputTokens != 3 {
		t.Fatalf("usage = %+v", resp.Usage)
	}
	if resp.StopReason != "end_turn" {
		t.Fatalf("stop = %q", resp.StopReason)
	}
	if resp.Usage.CacheUnknown {
		t.Fatal("a reported tokenUsage means the cache counts are known")
	}
}

func TestKiroStreamThinkingTags(t *testing.T) {
	var in bytes.Buffer
	in.Write(kiroFrameBytes(t, "assistantResponseEvent", map[string]string{"content": "<thinking>plan"}))
	in.Write(kiroFrameBytes(t, "assistantResponseEvent", map[string]string{"content": "</thinking>answer"}))
	in.Write(kiroFrameBytes(t, "metadataEvent", map[string]any{"stopReason": "END_TURN"}))
	resp, err := KiroStreamToAnthropic(context.Background(), &in, "claude-sonnet-4.5", true, nil, 200000)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Content) != 2 {
		t.Fatalf("content = %+v", resp.Content)
	}
	if resp.Content[0].Type != "thinking" || resp.Content[0].Thinking != "plan" {
		t.Fatalf("thinking = %+v", resp.Content[0])
	}
	if resp.Content[1].Type != "text" || resp.Content[1].Text != "answer" {
		t.Fatalf("text = %+v", resp.Content[1])
	}
	if !resp.Usage.CacheUnknown {
		t.Fatal("without a tokenUsage Kiro's cache is unknown, not zero")
	}
}

func TestKiroStreamToolUse(t *testing.T) {
	names := kiroTestNames()
	var in bytes.Buffer
	in.Write(kiroFrameBytes(t, "toolUseEvent", map[string]any{"toolUseId": "c1", "name": "mangled_ab12", "input": "{\"path\":"}))
	in.Write(kiroFrameBytes(t, "toolUseEvent", map[string]any{"toolUseId": "c1", "name": "mangled_ab12", "input": "\"a\"}"}))
	in.Write(kiroFrameBytes(t, "metadataEvent", map[string]any{"stopReason": "TOOL_USE"}))
	resp, err := KiroStreamToAnthropic(context.Background(), &in, "claude-sonnet-4.5", false, names, 200000)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StopReason != "tool_use" {
		t.Fatalf("stop = %q", resp.StopReason)
	}
	found := false
	for _, b := range resp.Content {
		if b.Type == "tool_use" {
			found = true
			if b.Name != "real.name" || b.ID != "c1" {
				t.Fatalf("tool = %+v", b)
			}
			if m, _ := b.Input.(map[string]any); m["path"] != "a" {
				t.Fatalf("input = %+v", b.Input)
			}
		}
	}
	if !found {
		t.Fatalf("no tool_use in %+v", resp.Content)
	}
}

func TestKiroStreamError(t *testing.T) {
	var in bytes.Buffer
	frame := kiroFrameBytes(t, "validationError", map[string]string{"message": "Input is too long. (CONTENT_LENGTH_EXCEEDS_THRESHOLD)"})
	in.Write(frame)
	_, err := KiroStreamToAnthropic(context.Background(), &in, "auto", false, nil, 200000)
	if err == nil || !strings.Contains(err.Error(), "CONTENT_LENGTH_EXCEEDS_THRESHOLD") {
		t.Fatalf("err = %v", err)
	}
}

func TestKiroSSEBlockIndicesAcrossToolCall(t *testing.T) {
	var frames bytes.Buffer
	frames.Write(kiroFrameBytes(t, "assistantResponseEvent", map[string]string{"content": "before"}))
	frames.Write(kiroFrameBytes(t, "toolUseEvent", map[string]any{"toolUseId": "c1", "name": "ping", "input": "{}"}))
	frames.Write(kiroFrameBytes(t, "assistantResponseEvent", map[string]string{"content": "after"}))
	frames.Write(kiroFrameBytes(t, "metadataEvent", map[string]any{"stopReason": "TOOL_USE"}))
	var sse bytes.Buffer
	if err := KiroStreamToAnthropicSSE(context.Background(), &frames, &sse, "auto", false, nil, 200000); err != nil {
		t.Fatal(err)
	}
	text := sse.String()
	var order []string
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev AnthropicStreamEvent
		if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev) != nil || ev.ContentBlock == nil {
			continue
		}
		if ev.Type == "content_block_start" {
			order = append(order, fmt.Sprintf("%d:%s", ev.Index, ev.ContentBlock.Type))
		}
	}
	want := []string{"0:text", "1:tool_use", "2:text"}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("block order = %v, want %v\n%s", order, want, text)
	}
	var got strings.Builder
	calls := 0
	_, err := StreamAnthropicToGemini(&sse, "kiro/auto", func(chunk *GeminiResponse) error {
		for _, c := range chunk.Candidates {
			if c.Content == nil {
				continue
			}
			for _, p := range c.Content.Parts {
				if p.FunctionCall != nil {
					calls++
				}
				got.WriteString(p.Text)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || got.String() != "beforeafter" {
		t.Fatalf("calls=%d text=%q", calls, got.String())
	}
}

func TestKiroSSEStreamsThroughAnthropicTranslator(t *testing.T) {
	var frames bytes.Buffer
	frames.Write(kiroFrameBytes(t, "assistantResponseEvent", map[string]string{"content": "he"}))
	frames.Write(kiroFrameBytes(t, "assistantResponseEvent", map[string]string{"content": "llo"}))
	frames.Write(kiroFrameBytes(t, "metadataEvent", map[string]any{"stopReason": "END_TURN", "tokenUsage": map[string]any{"inputTokens": 4, "outputTokens": 2}}))
	var sse bytes.Buffer
	if err := KiroStreamToAnthropicSSE(context.Background(), &frames, &sse, "auto", false, nil, 200000); err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	usage, err := StreamAnthropicToGemini(&sse, "kiro/auto", func(chunk *GeminiResponse) error {
		for _, c := range chunk.Candidates {
			if c.Content == nil {
				continue
			}
			for _, p := range c.Content.Parts {
				text.WriteString(p.Text)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if text.String() != "hello" {
		t.Fatalf("text = %q", text.String())
	}
	if usage.InputTokens != 4 || usage.OutputTokens != 2 {
		t.Fatalf("usage = %+v", usage)
	}
}
