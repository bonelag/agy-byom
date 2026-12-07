package server

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
	"agy-byom/internal/router"
)

func kiroBodyContent(t *testing.T, body []byte) string {
	t.Helper()
	var decoded struct {
		ConversationState struct {
			CurrentMessage struct {
				UserInputMessage struct {
					Content string `json:"content"`
				} `json:"userInputMessage"`
			} `json:"currentMessage"`
		} `json:"conversationState"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("decode Kiro request: %v", err)
	}
	return decoded.ConversationState.CurrentMessage.UserInputMessage.Content
}

func TestKiroRequestForMapsThinkingBudgetEffort(t *testing.T) {
	for _, tc := range []struct{ budget int }{
		{budget: 50000},
		{budget: 60000},
		{budget: 64000},
	} {
		t.Run(strconv.Itoa(tc.budget), func(t *testing.T) {
			target := router.ResolvedTarget{Model: config.ModelConfig{ID: "claude-test", Reasoning: true}}
			req := &protocol.AnthropicRequest{Thinking: &protocol.AnthropicThinking{Type: "enabled", BudgetTokens: tc.budget}}
			body, thinking, _, _, err := kiroRequestFor(target, req, "")
			if err != nil {
				t.Fatalf("kiroRequestFor: %v", err)
			}
			if !thinking {
				t.Fatal("expected Kiro thinking to be enabled")
			}
			var decoded struct {
				ConversationState struct {
					CurrentMessage struct {
						UserInputMessage struct {
							Content string `json:"content"`
						} `json:"userInputMessage"`
					} `json:"currentMessage"`
				} `json:"conversationState"`
			}
			if err := json.Unmarshal(body, &decoded); err != nil {
				t.Fatalf("decode Kiro request: %v", err)
			}
			marker := "<max_thinking_length>" + strconv.Itoa(tc.budget) + "</max_thinking_length>"
			if !strings.Contains(decoded.ConversationState.CurrentMessage.UserInputMessage.Content, marker) {
				t.Fatalf("Kiro thinking budget marker missing: got %q, want %q", decoded.ConversationState.CurrentMessage.UserInputMessage.Content, marker)
			}
		})
	}
}

func TestKiroEnabledModePreservesEffortAcrossAnthropicBudgetTranslation(t *testing.T) {
	for _, tc := range []struct {
		name         string
		defaultLevel string
		requestLevel string
		wantBudget   int
	}{
		{"request-minimal", "high", "minimal", 10000},
		{"request-max", "high", "max", 60000},
		{"request-ultra", "high", "ultra", 64000},
		{"default-ultra", "ultra", "", 64000},
		{"omitted-default-high", "", "", 30000},
		{"explicit-default-high", "high", "", 30000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := config.ModelConfig{ID: "claude-test", Reasoning: true, MaxTokens: 40000, DefaultMaxOut: 40000,
				Thinking: config.ThinkingConfig{Mode: "enabled", DefaultLevel: tc.defaultLevel}}
			target := router.ResolvedTarget{Model: model}
			var req *protocol.GeminiRequest
			if tc.requestLevel != "" {
				req = &protocol.GeminiRequest{GenerationConfig: &protocol.GeminiGenConfig{ThinkingConfig: &protocol.GeminiThinkingConfig{ThinkingLevel: tc.requestLevel}}}
			} else {
				req = &protocol.GeminiRequest{}
			}
			body, thinking, _, _, err := kiroRequestFromGemini(target, req, false, "")
			if err != nil {
				t.Fatalf("kiroRequestFromGemini: %v", err)
			}
			if !thinking {
				t.Fatal("expected Kiro thinking to be enabled")
			}
			if !strings.Contains(kiroBodyContent(t, body), "<max_thinking_length>"+strconv.Itoa(tc.wantBudget)+"</max_thinking_length>") {
				t.Fatalf("Kiro body did not preserve %s effort: %s", tc.name, body)
			}
		})
	}
}

func TestKiroExplicitBudgetAndDisabledThinkingRemainUnchanged(t *testing.T) {
	model := config.ModelConfig{ID: "claude-test", Reasoning: true, MaxTokens: 100000, DefaultMaxOut: 100000,
		Thinking: config.ThinkingConfig{Mode: "enabled", DefaultLevel: "high"}}
	target := router.ResolvedTarget{Model: model}
	req := &protocol.GeminiRequest{GenerationConfig: &protocol.GeminiGenConfig{ThinkingConfig: &protocol.GeminiThinkingConfig{ThinkingBudget: 45000}}}
	body, thinking, _, _, err := kiroRequestFromGemini(target, req, false, "")
	if err != nil {
		t.Fatalf("kiroRequestFromGemini with explicit budget: %v", err)
	}
	content := kiroBodyContent(t, body)
	if !thinking || !strings.Contains(content, "<max_thinking_length>50000</max_thinking_length>") {
		t.Fatalf("explicit budget translation changed: thinking=%v body=%s", thinking, body)
	}

	model.Thinking.Mode = "off"
	target.Model = model
	target.EffortOverride = "ultra"
	body, thinking, _, _, err = kiroRequestFromGemini(target, req, false, "")
	if err != nil {
		t.Fatalf("kiroRequestFromGemini with disabled thinking: %v", err)
	}
	content = kiroBodyContent(t, body)
	if thinking || strings.Contains(content, "<max_thinking_length>") {
		t.Fatalf("disabled thinking unexpectedly emitted budget: thinking=%v body=%s", thinking, body)
	}
}

func TestKiroTinyOutputDoesNotReenableThinkingWithEffortOverride(t *testing.T) {
	model := config.ModelConfig{ID: "claude-test", Reasoning: true, MaxTokens: 128, DefaultMaxOut: 128,
		Thinking: config.ThinkingConfig{Mode: "enabled", DefaultLevel: "high"}}
	target := router.ResolvedTarget{Model: model, EffortOverride: "ultra"}
	req := &protocol.GeminiRequest{GenerationConfig: &protocol.GeminiGenConfig{MaxOutputTokens: 128}}
	body, thinking, _, _, err := kiroRequestFromGemini(target, req, false, "")
	if err != nil {
		t.Fatalf("kiroRequestFromGemini: %v", err)
	}
	if thinking || strings.Contains(kiroBodyContent(t, body), "<max_thinking_length>") {
		t.Fatalf("tiny-output request re-enabled thinking: thinking=%v body=%s", thinking, body)
	}
}

func TestKiroPreservesExplicitBudgetThreshold(t *testing.T) {
	for _, tc := range []struct {
		name            string
		maxTokens       int
		maxOutputTokens int
		thinkingBudget  int
		wantBudget      int
	}{
		{"unconstrained numeric budget", 32000, 0, 31000, 50000},
		{"explicit client cap fits mapped tier with reserve", 60000, 51024, 31000, 50000},
		{"explicit client cap reserves visible output headroom", 60000, 50000, 31000, 30000},
		{"explicit client cap clamps rounded tier", 32000, 32000, 31000, 30000},
		{"explicit client cap below minimum tier", 32000, 9999, 5000, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := config.ModelConfig{ID: "claude-test", Reasoning: true, MaxTokens: tc.maxTokens, DefaultMaxOut: 32000,
				Thinking: config.ThinkingConfig{Mode: "enabled"}}
			target := router.ResolvedTarget{Model: model}
			req := &protocol.GeminiRequest{GenerationConfig: &protocol.GeminiGenConfig{MaxOutputTokens: tc.maxOutputTokens,
				ThinkingConfig: &protocol.GeminiThinkingConfig{ThinkingBudget: tc.thinkingBudget}}}
			body, thinking, _, _, err := kiroRequestFromGemini(target, req, false, "")
			if err != nil {
				t.Fatalf("kiroRequestFromGemini: %v", err)
			}
			content := kiroBodyContent(t, body)
			if tc.wantBudget == 0 {
				if thinking || strings.Contains(content, "<max_thinking_length>") {
					t.Fatalf("expected no thinking, got thinking=%v content=%q", thinking, content)
				}
				return
			}
			marker := "<max_thinking_length>" + strconv.Itoa(tc.wantBudget) + "</max_thinking_length>"
			if !thinking || !strings.Contains(content, marker) {
				t.Fatalf("expected thinking with %q, got thinking=%v content=%q", marker, thinking, content)
			}
		})
	}
}

func TestKiroEffortRespectsContextAndClientOutputHeadroom(t *testing.T) {
	for _, tc := range []struct {
		name              string
		mode              string
		effort            string
		approxInputTokens int
		maxOutputTokens   int
		wantThinking      bool
		wantBudgetMarker  string
	}{
		{name: "near context edge disables thinking", mode: "enabled", effort: "ultra", approxInputTokens: 56800},
		{name: "context headroom below minimum tier", mode: "enabled", effort: "ultra", approxInputTokens: 48000},
		{name: "context headroom without output reserve disables thinking", mode: "enabled", effort: "ultra", approxInputTokens: 47952},
		{name: "context headroom fits minimum tier with reserve", mode: "enabled", effort: "ultra", approxInputTokens: 46928, wantThinking: true, wantBudgetMarker: "<max_thinking_length>10000</max_thinking_length>"},
		{name: "context headroom below minimum disables adaptive thinking", mode: "anthropic-adaptive", approxInputTokens: 57952},
		{name: "large prompt clamps ultra to highest fitting effort", mode: "enabled", effort: "ultra", approxInputTokens: 20000, wantThinking: true, wantBudgetMarker: "<max_thinking_length>30000</max_thinking_length>"},
		{name: "client cap tighter than context disables thinking", mode: "enabled", effort: "ultra", approxInputTokens: 10000, maxOutputTokens: 2048},
		{name: "client cap below minimum tier", mode: "enabled", effort: "ultra", maxOutputTokens: 9999},
		{name: "client cap without output reserve disables thinking", mode: "enabled", effort: "ultra", maxOutputTokens: 10000},
		{name: "client cap fits minimum tier with reserve", mode: "enabled", effort: "ultra", maxOutputTokens: 11024, wantThinking: true, wantBudgetMarker: "<max_thinking_length>10000</max_thinking_length>"},
		{name: "client cap at medium tier clamps for output reserve", mode: "enabled", effort: "ultra", maxOutputTokens: 20000, wantThinking: true, wantBudgetMarker: "<max_thinking_length>10000</max_thinking_length>"},
		{name: "client cap above medium tier with reserve", mode: "enabled", effort: "ultra", maxOutputTokens: 21024, wantThinking: true, wantBudgetMarker: "<max_thinking_length>20000</max_thinking_length>"},
		{name: "client cap equal to default output", mode: "enabled", effort: "ultra", maxOutputTokens: 16384, wantThinking: true, wantBudgetMarker: "<max_thinking_length>10000</max_thinking_length>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := config.ModelConfig{ID: "claude-test", Reasoning: true, ContextWindow: 60000, MaxTokens: 60000, DefaultMaxOut: 16384,
				Thinking: config.ThinkingConfig{Mode: tc.mode, DefaultLevel: "high"}}
			target := router.ResolvedTarget{Model: model, EffortOverride: tc.effort}
			gen := &protocol.GeminiGenConfig{ThinkingConfig: &protocol.GeminiThinkingConfig{ThinkingLevel: tc.effort}}
			if tc.maxOutputTokens > 0 {
				gen.MaxOutputTokens = tc.maxOutputTokens
			}
			req := &protocol.GeminiRequest{GenerationConfig: gen}
			body, thinking, _, _, err := kiroRequestFromGemini(target, req, false, "", tc.approxInputTokens)
			if err != nil {
				t.Fatalf("kiroRequestFromGemini: %v", err)
			}
			content := kiroBodyContent(t, body)
			if thinking != tc.wantThinking {
				t.Fatalf("thinking = %v, want %v; body=%s", thinking, tc.wantThinking, body)
			}
			if tc.wantBudgetMarker != "" && !strings.Contains(content, tc.wantBudgetMarker) {
				t.Fatalf("Kiro budget marker missing: got %q, want %q", content, tc.wantBudgetMarker)
			}
			if !tc.wantThinking && strings.Contains(content, "<max_thinking_length>") {
				t.Fatalf("disabled thinking unexpectedly emitted a budget marker: %s", body)
			}
		})
	}
}

func TestKiroCapsUnspecifiedAdaptiveEffort(t *testing.T) {
	target := router.ResolvedTarget{Model: config.ModelConfig{ID: "claude-test", Reasoning: true}}
	req := &protocol.AnthropicRequest{Thinking: &protocol.AnthropicThinking{Type: "adaptive"}}
	for _, tc := range []struct {
		limit        int
		wantThinking bool
	}{{15000, true}, {9999, false}} {
		t.Run(strconv.Itoa(tc.limit), func(t *testing.T) {
			body, thinking, _, _, err := kiroRequestForWithLimit(target, req, "", tc.limit, true)
			if err != nil {
				t.Fatal(err)
			}
			content := kiroBodyContent(t, body)
			if thinking != tc.wantThinking || (thinking && !strings.Contains(content, "<max_thinking_length>10000</max_thinking_length>")) || (!thinking && strings.Contains(content, "<max_thinking_length>")) {
				t.Fatalf("thinking = %v, body = %q; want thinking = %v and at most the 10000-token tier", thinking, content, tc.wantThinking)
			}
		})
	}
}
