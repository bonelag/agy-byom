package protocol

import (
	"errors"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

func TestTrimGeminiContextZeroCloneUnderBudgetAndShallowCopy(t *testing.T) {
	req := &GeminiRequest{
		SystemInstruction: &GeminiContent{Parts: []GeminiPart{{Text: "system"}}},
		Contents: []GeminiContent{
			{Role: "user", Parts: []GeminiPart{{Text: "opening"}}},
			{Role: "model", Parts: []GeminiPart{{Text: strings.Repeat("x", 16000)}}},
			{Role: "user", Parts: []GeminiPart{{Text: "latest"}}},
		},
	}
	// Under budget -> exact same pointer returned without cloning.
	got, trimmed, err := TrimGeminiContext(req, config.ModelConfig{ContextWindow: 20000, DefaultMaxOut: 1000, MaxTokens: 1000})
	if err != nil || trimmed || got != req {
		t.Fatalf("under-budget got=%p req=%p trimmed=%t err=%v", got, req, trimmed, err)
	}
	// Over budget -> shallow copy returned, original req.Contents untouched.
	got, trimmed, err = TrimGeminiContext(req, config.ModelConfig{ContextWindow: 2000, DefaultMaxOut: 500, MaxTokens: 500})
	if err != nil || !trimmed || got == req {
		t.Fatalf("over-budget got=%p req=%p trimmed=%t err=%v", got, req, trimmed, err)
	}
	if len(got.Contents) != 2 || len(req.Contents) != 3 {
		t.Fatalf("got len=%d req len=%d, want 2 and 3", len(got.Contents), len(req.Contents))
	}
	if _, _, err := TrimGeminiContext(&GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "hi"}}}}}, config.ModelConfig{ContextWindow: 2000, DefaultMaxOut: 500, MaxTokens: 500, SystemPrompt: strings.Repeat("s", 10000)}); !errors.Is(err, ErrContextBudgetExceeded) {
		t.Fatalf("model.SystemPrompt not counted in budget: err=%v", err)
	}
}

func TestTrimGeminiContextKeepsModelRoleFunctionResponsePair(t *testing.T) {
	req := &GeminiRequest{Contents: []GeminiContent{
		{Role: "user", Parts: []GeminiPart{{Text: "open"}}},
		{Role: "user", Parts: []GeminiPart{{Text: strings.Repeat("s", 12000)}}},
		{Role: "model", Parts: []GeminiPart{
			{FunctionCall: &GeminiFunctionCall{ID: "c1", Name: "toolA", Args: map[string]any{"k": "v"}}},
			{FunctionResponse: &GeminiFunctionResponse{ID: "c1", Name: "toolA", Response: map[string]any{"output": "ok"}}},
		}},
		{Role: "user", Parts: []GeminiPart{{Text: "latest"}}},
	}}
	got, trimmed, err := TrimGeminiContext(req, config.ModelConfig{ContextWindow: 3000, DefaultMaxOut: 500, MaxTokens: 500})
	if err != nil || !trimmed {
		t.Fatalf("trimmed=%t err=%v", trimmed, err)
	}
	if len(got.Contents) != 3 || len(got.Contents[1].Parts) != 2 || got.Contents[1].Parts[0].FunctionCall == nil || got.Contents[1].Parts[1].FunctionResponse == nil {
		t.Fatalf("model role FunctionCall/FunctionResponse pair not preserved: %+v", got.Contents)
	}
}

func TestTrimGeminiContextPreservesOpeningAndAtomicToolPairs(t *testing.T) {
	text := func(role, body string) GeminiContent {
		return GeminiContent{Role: role, Parts: []GeminiPart{{Text: body}}}
	}
	req := &GeminiRequest{Contents: []GeminiContent{
		text("user", "opening:"+strings.Repeat("o", 800)),
		text("model", "stale:"+strings.Repeat("s", 12000)),
		{Role: "model", Parts: []GeminiPart{{FunctionCall: &GeminiFunctionCall{ID: "call", Name: "read", Args: map[string]any{"path": "file"}}}}},
		{Role: "user", Parts: []GeminiPart{{FunctionResponse: &GeminiFunctionResponse{ID: "call", Name: "read", Response: map[string]any{"output": strings.Repeat("r", 4000)}}}}},
		text("user", "latest:"+strings.Repeat("l", 2400)),
	}}
	for _, tc := range []struct {
		window   int
		wantPair bool
	}{
		{6000, true},
		{2500, false},
	} {
		got, trimmed, err := TrimGeminiContext(req, config.ModelConfig{ContextWindow: tc.window, DefaultMaxOut: 1000, MaxTokens: 1000})
		if err != nil || !trimmed {
			t.Fatalf("window=%d trimmed=%t err=%v", tc.window, trimmed, err)
		}
		var opening, stale, latest, call, response bool
		for _, content := range got.Contents {
			for _, part := range content.Parts {
				opening = opening || strings.HasPrefix(part.Text, "opening:")
				stale = stale || strings.HasPrefix(part.Text, "stale:")
				latest = latest || strings.HasPrefix(part.Text, "latest:")
				call = call || part.FunctionCall != nil
				response = response || part.FunctionResponse != nil
			}
		}
		if !opening || stale || !latest || call != tc.wantPair || response != tc.wantPair {
			t.Fatalf("window=%d opening=%t stale=%t latest=%t call=%t response=%t", tc.window, opening, stale, latest, call, response)
		}
	}
	if len(req.Contents) != 5 || !strings.HasPrefix(req.Contents[1].Parts[0].Text, "stale:") {
		t.Fatal("trimming mutated input history")
	}
}

func TestTrimGeminiContextSmallWindowHeadroom(t *testing.T) {
	model := config.ModelConfig{ContextWindow: 8192, DefaultMaxOut: 8192, MaxTokens: 16384}
	makeText := func(n int) GeminiContent {
		return GeminiContent{Role: "user", Parts: []GeminiPart{{Text: strings.Repeat("a", n*4)}}}
	}
	for _, tc := range []struct {
		name              string
		contents          []GeminiContent
		wantTrim, wantErr bool
	}{
		{"one turn fits hard budget", []GeminiContent{makeText(6000)}, false, false},
		{"one turn exceeds hard budget", []GeminiContent{makeText(7500)}, false, true},
		{"opening dropped last", []GeminiContent{makeText(1000), makeText(5000)}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := &GeminiRequest{Contents: tc.contents}
			got, trimmed, err := TrimGeminiContext(req, model)
			if errors.Is(err, ErrContextBudgetExceeded) != tc.wantErr || trimmed != tc.wantTrim {
				t.Fatalf("trimmed=%t err=%v", trimmed, err)
			}
			if !tc.wantErr && (got == nil || len(got.Contents) != 1 || len(got.Contents[0].Parts[0].Text) != len(tc.contents[len(tc.contents)-1].Parts[0].Text)) {
				t.Fatal("newest turn not preserved")
			}
		})
	}
}

func TestTrimGeminiContextIncludesToolsAndImages(t *testing.T) {
	model := config.ModelConfig{ContextWindow: 2000, DefaultMaxOut: 500, MaxTokens: 500}
	image := GeminiPart{InlineData: &GeminiInlineData{MimeType: "image/png", Data: "not-counted-as-text"}}
	video := GeminiPart{InlineData: &GeminiInlineData{MimeType: "video/mp4", Data: "not-counted-as-text"}}
	pdf := GeminiPart{FileData: &GeminiFileData{MimeType: "application/pdf", FileURI: "https://example.com/doc.pdf"}}
	tools := []GeminiTool{{FunctionDeclarations: []GeminiFunctionDeclaration{{Name: "read", Description: strings.Repeat("x", 2000)}}}}
	for _, tc := range []struct {
		name               string
		media              []GeminiPart
		withTools, wantErr bool
	}{
		{"only image", []GeminiPart{image}, false, false},
		{"only tools", nil, true, false},
		{"image and tools", []GeminiPart{image}, true, true},
		{"video and tools", []GeminiPart{video}, true, true},
		{"pdf and tools", []GeminiPart{pdf}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := &GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: append([]GeminiPart{{Text: "latest"}}, tc.media...)}}}
			if tc.withTools {
				req.Tools = tools
			}
			_, _, err := TrimGeminiContext(req, model)
			if errors.Is(err, ErrContextBudgetExceeded) != tc.wantErr {
				t.Fatalf("err=%v", err)
			}
		})
	}
}
