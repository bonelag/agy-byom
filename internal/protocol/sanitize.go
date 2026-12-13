package protocol

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// sanitizeToolPairs enforces Anthropic's tool pairing invariants on a translated
// history. Antigravity's context summarization can drop the assistant turn that
// held a tool_use while keeping its tool_result (or vice versa), which upstreams
// reject with HTTP 400 ("tool result's tool id not found"). Rules applied:
//   - a tool_result is kept only if the immediately preceding assistant message
//     contains a tool_use with the same ID; otherwise it becomes a text block.
//   - a tool_use is kept only if the immediately following user message contains
//     its tool_result; otherwise it becomes a text block.
//   - kept tool_result blocks are moved to the front of their user message.
func sanitizeToolPairs(messages []AnthropicMessage) []AnthropicMessage {
	messages = neutralizeDegradedToolCalls(messages)
	for i := range messages {
		if messages[i].Role != "assistant" {
			continue
		}
		nextResults := map[string]bool{}
		if i+1 < len(messages) && messages[i+1].Role == "user" {
			for _, b := range messages[i+1].Content {
				if b.Type == "tool_result" && b.ToolUseID != "" {
					nextResults[b.ToolUseID] = true
				}
			}
		}
		for j, b := range messages[i].Content {
			if b.Type == "tool_use" && (b.ID == "" || !nextResults[b.ID]) {
				messages[i].Content[j] = toolUseAsText(b)
			}
		}
	}

	for i := range messages {
		if messages[i].Role != "user" {
			for j, b := range messages[i].Content {
				if b.Type == "tool_result" {
					messages[i].Content[j] = toolResultAsText(b)
				}
			}
			continue
		}
		prevUses := map[string]bool{}
		if i > 0 && messages[i-1].Role == "assistant" {
			for _, b := range messages[i-1].Content {
				if b.Type == "tool_use" && b.ID != "" {
					prevUses[b.ID] = true
				}
			}
		}
		seenResults := map[string]bool{}
		var results, others []AnthropicContentBlock
		for _, b := range messages[i].Content {
			switch {
			case b.Type == "tool_result" && b.ToolUseID != "" && prevUses[b.ToolUseID] && !seenResults[b.ToolUseID]:
				seenResults[b.ToolUseID] = true
				results = append(results, b)
			case b.Type == "tool_result":
				others = append(others, toolResultAsText(b))
			default:
				others = append(others, b)
			}
		}
		messages[i].Content = append(results, others...)
	}
	return messages
}

func toolUseAsText(b AnthropicContentBlock) AnthropicContentBlock {
	args, _ := json.Marshal(b.Input)
	return AnthropicContentBlock{
		Type: "text",
		Text: fmt.Sprintf("[Earlier tool call %s(%s)]", b.Name, truncate(string(args), 2000)),
	}
}

func toolResultAsText(b AnthropicContentBlock) AnthropicContentBlock {
	content := toolResultContentText(b.Content, "[Attached image omitted]")
	return AnthropicContentBlock{
		Type: "text",
		Text: "[Earlier tool result]\n" + truncate(content, 8000),
	}
}

// structuredToolResultBlocks accepts both in-memory translated blocks and
// generic JSON-decoded blocks without ever stringifying their image sources.
func structuredToolResultBlocks(content any) ([]AnthropicContentBlock, bool) {
	switch value := content.(type) {
	case []AnthropicContentBlock:
		return value, true
	case []any:
		blocks := make([]AnthropicContentBlock, 0, len(value))
		for _, item := range value {
			switch block := item.(type) {
			case AnthropicContentBlock:
				blocks = append(blocks, block)
			case string:
				blocks = append(blocks, AnthropicContentBlock{Type: "text", Text: block})
			case map[string]any:
				b := AnthropicContentBlock{}
				b.Type, _ = block["type"].(string)
				b.Text, _ = block["text"].(string)
				if source, ok := block["source"].(map[string]any); ok {
					b.Source = &AnthropicMediaSource{}
					b.Source.Type, _ = source["type"].(string)
					b.Source.MediaType, _ = source["media_type"].(string)
					b.Source.Data, _ = source["data"].(string)
					b.Source.URL, _ = source["url"].(string)
				}
				blocks = append(blocks, b)
			}
		}
		return blocks, true
	default:
		return nil, false
	}
}

func toolResultContentText(content any, imageNote string) string {
	if blocks, ok := structuredToolResultBlocks(content); ok {
		var text []string
		for _, block := range blocks {
			switch block.Type {
			case "text":
				if block.Text != "" {
					text = append(text, block.Text)
				}
			case "image":
				if imageNote != "" {
					text = append(text, imageNote)
				}
			}
		}
		return strings.Join(text, "\n")
	}
	switch value := content.(type) {
	case nil:
		return ""
	case string:
		return value
	default:
		raw, _ := json.Marshal(value)
		return string(raw)
	}
}

// neutralizeDegradedToolCalls removes self-reinforcing failure patterns from a
// replayed history. A model that once emitted empty/null tool arguments (or
// leaked XML/fim tool markup as text) tends to imitate those broken calls when
// they are replayed, looping forever with "invalid arguments" errors. Convert
// empty-arg tool_use blocks whose result was a validation error into plain text
// and strip leaked tool-call markup from assistant text, so the model sees prose
// instead of a broken pattern to copy.
func neutralizeDegradedToolCalls(messages []AnthropicMessage) []AnthropicMessage {
	for i := range messages {
		if messages[i].Role != "assistant" {
			continue
		}
		var kept []AnthropicContentBlock
		for _, b := range messages[i].Content {
			if b.Type == "text" && leakedToolMarkupRe.MatchString(b.Text) {
				clean := stripLeakedToolMarkup(b.Text)
				if strings.TrimSpace(clean) == "" {
					continue
				}
				b.Text = clean
			}
			kept = append(kept, b)
		}
		messages[i].Content = kept
	}

	// Drop assistant messages whose content became empty after stripping leaked markup
	filtered := messages[:0]
	for _, m := range messages {
		if len(m.Content) == 0 {
			continue
		}
		filtered = append(filtered, m)
	}
	messages = filtered

	for i := range messages {
		if messages[i].Role != "assistant" || i+1 >= len(messages) || messages[i+1].Role != "user" {
			continue
		}
		errResults := map[string]bool{}
		for _, b := range messages[i+1].Content {
			if b.Type == "tool_result" && isValidationError(b) {
				errResults[b.ToolUseID] = true
			}
		}
		if len(errResults) == 0 {
			continue
		}
		neutralized := map[string]bool{}
		for j, b := range messages[i].Content {
			if b.Type == "tool_use" && isEmptyToolInput(b.Input) && errResults[b.ID] {
				messages[i].Content[j] = toolUseAsText(b)
				neutralized[b.ID] = true
			}
		}
		if len(neutralized) == 0 {
			continue
		}
		for j, b := range messages[i+1].Content {
			if b.Type == "tool_result" && neutralized[b.ToolUseID] {
				messages[i+1].Content[j] = toolResultAsText(b)
			}
		}
	}
	return messages
}

func isEmptyToolInput(v any) bool {
	switch m := v.(type) {
	case nil:
		return true
	case map[string]any:
		return len(m) == 0
	default:
		return false
	}
}

func isValidationError(b AnthropicContentBlock) bool {
	if b.IsError {
		return true
	}
	s := toolResultContentText(b.Content, "")
	for _, frag := range []string{"invalid arguments", "expected a JSON object", "got null", "invalid tool call", "missing required"} {
		if strings.Contains(s, frag) {
			return true
		}
	}
	return false
}

var leakedToolMarkupRe = regexp.MustCompile(`<\|fim_[a-z_]+\|>|<parameter=|</function>|<function=`)

var paramClose = "</" + "parameter>"

var leakedToolMarkupStrip = []*regexp.Regexp{
	regexp.MustCompile(`<\|fim_[a-z_]+\|>`),
	regexp.MustCompile(`<parameter=[^>]*>[\s\S]*?` + paramClose),
	regexp.MustCompile(`<parameter=[^>]*>`),
	regexp.MustCompile(paramClose),
	regexp.MustCompile(`</?function[^>]*>`),
	regexp.MustCompile(`</?tool_call[^>]*>`),
}

func stripLeakedToolMarkup(text string) string {
	for _, re := range leakedToolMarkupStrip {
		text = re.ReplaceAllString(text, "")
	}
	return strings.TrimSpace(text)
}
