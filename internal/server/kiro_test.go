package server

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"agy-byom/internal/auth"
	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
	"agy-byom/internal/router"
	"agy-byom/internal/telemetry"
)

func TestKiroEffortNoneDisablesThinking(t *testing.T) {
	target := router.ResolvedTarget{Model: config.ModelConfig{ID: "claude-test", Reasoning: true}, EffortOverride: "none"}
	aReq := &protocol.AnthropicRequest{Thinking: &protocol.AnthropicThinking{Type: "adaptive"}, OutputConfig: &protocol.AnthropicOutputConfig{Effort: "high"}}
	_, thinking, _, _, err := kiroRequestFor(target, aReq, "")
	if err != nil || thinking {
		t.Fatalf("thinking=%t err=%v", thinking, err)
	}
}

func TestKiroEffortOffDisablesThinking(t *testing.T) {
	target := router.ResolvedTarget{
		Model:          config.ModelConfig{ID: "claude-test", Reasoning: true},
		EffortOverride: " OFF ",
	}
	body, thinking, _, _, err := kiroRequestFor(target, &protocol.AnthropicRequest{}, "")
	if err != nil {
		t.Fatalf("kiroRequestFor: %v", err)
	}
	if thinking {
		t.Fatalf("effort=off must disable Kiro thinking; body=%s", body)
	}
}

func TestKiroEffortMinimalDisablesThinking(t *testing.T) {
	target := router.ResolvedTarget{
		Model:          config.ModelConfig{ID: "claude-test", Reasoning: true},
		EffortOverride: " Minimal ",
	}
	body, thinking, _, _, err := kiroRequestFor(target, &protocol.AnthropicRequest{}, "")
	if err != nil {
		t.Fatalf("kiroRequestFor: %v", err)
	}
	if thinking {
		t.Fatalf("effort=minimal without explicit thinking must disable Kiro thinking; body=%s", body)
	}
}

func TestKiroEffortTelemetryMatchesEncodedBudget(t *testing.T) {
	for _, tc := range []struct {
		thinking bool
		effort   string
		want     string
	}{
		{false, "max", ""},
		{true, "minimal", "minimal (4000 tokens)"},
		{true, "medium", "medium (20000 tokens)"},
		{true, "max", "max (60000 tokens)"},
	} {
		if got := formatKiroEffort(tc.thinking, tc.effort); got != tc.want {
			t.Errorf("formatKiroEffort(%t, %q) = %q, want %q", tc.thinking, tc.effort, got, tc.want)
		}
	}
}

func TestKiroMinimalThinkingBudgetAndGeminiEndToEnd(t *testing.T) {
	if got := protocol.KiroThinkingBudget("minimal"); got != 4000 {
		t.Fatalf("KiroThinkingBudget(minimal) = %d, want 4000", got)
	}
	built, err := protocol.BuildKiroRequest(&protocol.AnthropicRequest{}, "claude-test", "", true, "minimal")
	if err != nil {
		t.Fatalf("BuildKiroRequest: %v", err)
	}
	if !strings.Contains(kiroBodyContent(t, built), "<max_thinking_length>4000</max_thinking_length>") {
		t.Fatalf("minimal thinking budget marker missing: %s", built)
	}

	gReq := &protocol.GeminiRequest{
		Contents: []protocol.GeminiContent{{Role: "user", Parts: []protocol.GeminiPart{{Text: "hi"}}}},
	}

	// End-to-end through kiroRequestFromGemini: minimal disables thinking in both adaptive and enabled modes,
	// even when Efforts excludes minimal.
	for _, mode := range []string{"anthropic-adaptive", "enabled"} {
		target := router.ResolvedTarget{
			Model: config.ModelConfig{
				ID:        "claude-test",
				Reasoning: true,
				Thinking:  config.ThinkingConfig{Mode: mode, Efforts: []string{"low", "medium", "high"}, DefaultLevel: "high"},
			},
			EffortOverride: "minimal",
		}
		body, thinking, _, _, err := kiroRequestFromGemini(target, gReq, false, "")
		if err != nil {
			t.Fatalf("%s kiroRequestFromGemini(minimal): %v", mode, err)
		}
		if thinking || strings.Contains(kiroBodyContent(t, body), "<max_thinking_length>") {
			t.Fatalf("%s effort=minimal must disable Kiro thinking; body=%s", mode, body)
		}
	}

	// effort=low disables thinking when aReq.Thinking==nil, and enables 10000 tokens via GeminiToAnthropic.
	lowTarget := router.ResolvedTarget{
		Model: config.ModelConfig{
			ID:        "claude-test",
			Reasoning: true,
			Thinking:  config.ThinkingConfig{Mode: "anthropic-adaptive", Efforts: []string{"low", "medium", "high"}},
		},
		EffortOverride: "low",
	}
	_, thinkingNoReq, _, _, err := kiroRequestFor(lowTarget, &protocol.AnthropicRequest{}, "")
	if err != nil || thinkingNoReq {
		t.Fatalf("effort=low with nil Thinking must disable thinking: thinking=%v err=%v", thinkingNoReq, err)
	}
	lowBody, lowThinking, _, lowEffort, err := kiroRequestFromGemini(lowTarget, gReq, false, "")
	if err != nil {
		t.Fatalf("kiroRequestFromGemini(low): %v", err)
	}
	if !lowThinking || lowEffort != "low" || !strings.Contains(kiroBodyContent(t, lowBody), "<max_thinking_length>10000</max_thinking_length>") {
		t.Fatalf("effort=low from Gemini must enable 10000 budget: thinking=%v effort=%q body=%s", lowThinking, lowEffort, lowBody)
	}

	// Model.Reasoning: false disables thinking even with EffortOverride.
	nonReasoning := router.ResolvedTarget{
		Model:          config.ModelConfig{ID: "claude-test", Reasoning: false},
		EffortOverride: "ultra",
	}
	nrBody, nrThinking, _, _, err := kiroRequestFromGemini(nonReasoning, gReq, false, "")
	if err != nil {
		t.Fatalf("non-reasoning kiroRequestFromGemini: %v", err)
	}
	if nrThinking || strings.Contains(kiroBodyContent(t, nrBody), "<max_thinking_length>") {
		t.Fatalf("Model.Reasoning=false must disable Kiro thinking; body=%s", nrBody)
	}

	// Model.Thinking.Efforts clamps raw EffortOverride in adaptive mode.
	clampedTarget := router.ResolvedTarget{
		Model: config.ModelConfig{
			ID:        "claude-test",
			Reasoning: true,
			Thinking:  config.ThinkingConfig{Mode: "anthropic-adaptive", Efforts: []string{"low", "medium", "high"}},
		},
		EffortOverride: "ultra",
	}
	clampedBody, clampedThinking, _, clampedEffort, err := kiroRequestFromGemini(clampedTarget, gReq, false, "")
	if err != nil {
		t.Fatalf("clamped kiroRequestFromGemini: %v", err)
	}
	if !clampedThinking || clampedEffort != "high" || !strings.Contains(kiroBodyContent(t, clampedBody), "<max_thinking_length>30000</max_thinking_length>") {
		t.Fatalf("expected ultra clamped to high (30000), got thinking=%v effort=%q body=%s", clampedThinking, clampedEffort, clampedBody)
	}
}

type kiroMockRoundTripper func(*http.Request) (*http.Response, error)

func (f kiroMockRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func encodeKiroEventFrame(eventType string, payload any) []byte {
	body, _ := json.Marshal(payload)
	var hdr bytes.Buffer
	writeHeader := func(k, v string) {
		hdr.WriteByte(byte(len(k)))
		hdr.WriteString(k)
		hdr.WriteByte(7) // string header type
		_ = binary.Write(&hdr, binary.BigEndian, uint16(len(v)))
		hdr.WriteString(v)
	}
	writeHeader(":message-type", "event")
	writeHeader(":event-type", eventType)
	headers := hdr.Bytes()
	total := uint32(12 + len(headers) + len(body) + 4)
	var frame bytes.Buffer
	_ = binary.Write(&frame, binary.BigEndian, total)
	_ = binary.Write(&frame, binary.BigEndian, uint32(len(headers)))
	_ = binary.Write(&frame, binary.BigEndian, crc32.ChecksumIEEE(frame.Bytes()))
	frame.Write(headers)
	frame.Write(body)
	_ = binary.Write(&frame, binary.BigEndian, crc32.ChecksumIEEE(frame.Bytes()))
	return frame.Bytes()
}

func TestExecuteKiroTargetRetries403ReusingPreparedRequest(t *testing.T) {
	oldAuthFor := kiroAuthFor
	defer func() { kiroAuthFor = oldAuthFor }()

	var authCalls []bool
	kiroAuthFor = func(_ context.Context, _ string, stale bool) (auth.KiroAuth, error) {
		authCalls = append(authCalls, stale)
		if !stale {
			return auth.KiroAuth{Token: "tok-1", Profile: "profile-1", Region: "us-east-1"}, nil
		}
		return auth.KiroAuth{Token: "tok-2", Profile: "profile-2", Region: "us-east-1"}, nil
	}

	var sent []struct {
		auth    string
		profile string
		content string
	}
	stream := append(
		encodeKiroEventFrame("assistantResponseEvent", map[string]string{"content": "ok"}),
		encodeKiroEventFrame("metadataEvent", map[string]any{"stopReason": "end_turn", "tokenUsage": map[string]any{"inputTokens": 3, "outputTokens": 1}})...,
	)

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	srv.httpClient = &http.Client{
		Transport: kiroMockRoundTripper(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			var decoded struct {
				ProfileArn        string `json:"profileArn"`
				ConversationState struct {
					CurrentMessage struct {
						UserInputMessage struct {
							Content string `json:"content"`
						} `json:"userInputMessage"`
					} `json:"currentMessage"`
				} `json:"conversationState"`
			}
			_ = json.Unmarshal(raw, &decoded)
			sent = append(sent, struct {
				auth    string
				profile string
				content string
			}{
				auth:    r.Header.Get("Authorization"),
				profile: decoded.ProfileArn,
				content: decoded.ConversationState.CurrentMessage.UserInputMessage.Content,
			})
			if len(sent) == 1 {
				return &http.Response{
					StatusCode: http.StatusForbidden,
					Body:       io.NopCloser(strings.NewReader(`{"message":"expired"}`)),
					Request:    r,
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(stream)),
				Request:    r,
			}, nil
		}),
	}

	gReq := &protocol.GeminiRequest{Contents: []protocol.GeminiContent{{Role: "user", Parts: []protocol.GeminiPart{{Text: "hello"}}}}}
	target := router.ResolvedTarget{
		Ref:      "kiro/claude-test",
		Provider: config.ProviderConfig{ID: "kiro", API: "kiro"},
		Model: config.ModelConfig{
			ID:        "claude-test",
			Reasoning: true,
			Thinking:  config.ThinkingConfig{Mode: "anthropic-adaptive", Efforts: []string{"low", "medium", "high"}},
		},
		EffortOverride: "ultra",
	}
	rec := httptest.NewRecorder()
	var actualEffort string
	code, _, _, err := srv.executeKiroTarget(context.Background(), rec, gReq, target, false, false, &actualEffort)
	if err != nil || code != http.StatusOK {
		t.Fatalf("executeKiroTarget: code=%d err=%v body=%s", code, err, rec.Body.String())
	}
	if len(authCalls) != 2 || authCalls[0] || !authCalls[1] {
		t.Fatalf("authCalls = %v, want [false true]", authCalls)
	}
	if len(sent) != 2 || sent[0].profile != "profile-1" || sent[1].profile != "profile-2" || sent[1].auth != "Bearer tok-2" {
		t.Fatalf("unexpected retry requests: %+v", sent)
	}
	if !strings.Contains(sent[0].content, "<max_thinking_length>30000</max_thinking_length>") || sent[0].content != sent[1].content {
		t.Fatalf("retry body content mismatch: %q vs %q", sent[0].content, sent[1].content)
	}
	if actualEffort != "high (30000 tokens)" {
		t.Fatalf("actualEffort = %q, want high (30000 tokens)", actualEffort)
	}
}
