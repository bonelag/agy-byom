package protocol

import (
	"testing"

	"agy-byom/internal/config"
)

func TestThinkingOffAndNoneAcrossTranslators(t *testing.T) {
	model := config.ModelConfig{ID: "test", Reasoning: true, MaxTokens: 4096, DefaultMaxOut: 4096, Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", DefaultLevel: "high"}}
	req := &GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "hi"}}}}}
	for _, effort := range []string{"off", "none"} {
		t.Run(effort, func(t *testing.T) {
			opts := TranslateOptions{Model: model, EffortOverride: effort}
			anthropic, err := GeminiToAnthropic(req, opts)
			if err != nil || anthropic.Thinking == nil || anthropic.Thinking.Type != "disabled" {
				t.Fatalf("Anthropic thinking=%+v err=%v", anthropic.Thinking, err)
			}
			openai, err := GeminiToOpenAI(req, opts)
			if err != nil || openai.ReasoningEffort != "" {
				t.Fatalf("OpenAI reasoning=%q err=%v", openai.ReasoningEffort, err)
			}
			responses, err := GeminiToResponses(req, ResponsesOptions{TranslateOptions: opts, OfficialOpenAI: true})
			if err != nil {
				t.Fatalf("Responses err=%v", err)
			}
			if effort == "off" {
				if responses.Reasoning != nil {
					t.Fatalf("Responses reasoning=%+v, want nil for off", responses.Reasoning)
				}
			} else if responses.Reasoning == nil || responses.Reasoning.Effort != "none" {
				t.Fatalf("Responses reasoning=%+v, want Effort=none", responses.Reasoning)
			}
			codexModel := model
			codexModel.ID = "gpt-5.3-codex"
			codexOpts := TranslateOptions{Model: codexModel, EffortOverride: effort}
			codexResp, err := GeminiToResponses(req, ResponsesOptions{TranslateOptions: codexOpts, CodexBackend: true})
			if err != nil {
				t.Fatalf("Codex Responses err=%v", err)
			}
			if effort == "off" {
				if codexResp.Reasoning != nil {
					t.Fatalf("Codex Responses reasoning=%+v, want nil for off", codexResp.Reasoning)
				}
			} else if codexResp.Reasoning == nil || codexResp.Reasoning.Effort != "low" {
				t.Fatalf("Codex Responses reasoning=%+v, want clamped Effort=low for none", codexResp.Reasoning)
			}
		})
	}
}

func TestKiroThinkingBudgetMaxAndUltra(t *testing.T) {
	for effort, want := range map[string]int{"max": 60000, "ultra": 64000, " Max ": 60000, " ULTRA ": 64000} {
		if got := KiroThinkingBudget(effort); got != want {
			t.Errorf("KiroThinkingBudget(%q) = %d, want %d", effort, got, want)
		}
	}
}

func TestOpenAIEffortMapping(t *testing.T) {
	full := []string{"minimal", "low", "medium", "high", "xhigh", "max", "ultra"}
	for _, tc := range []struct {
		name      string
		effort    string
		supported []string
		want      string
	}{
		{name: "minimal", effort: "minimal", want: "low"},
		{name: "low", effort: "low", want: "low"},
		{name: "medium", effort: "medium", want: "medium"},
		{name: "high", effort: "high", want: "high"},
		{name: "bogus", effort: "bogus", want: "high"},
		{name: "xhigh-undeclared", effort: "xhigh", want: "high"},
		{name: "max-undeclared", effort: "max", want: "high"},
		{name: "ultra-undeclared", effort: "ultra", want: "high"},
		{name: "max-declared", effort: "max", supported: []string{"low", "high", "max"}, want: "max"},
		{name: "ultra-declared", effort: "ultra", supported: full, want: "ultra"},
		{name: "xhigh-declared-mixed-case", effort: "XHigh", supported: full, want: "xhigh"},
		{name: "max-not-declared-in-narrow-list", effort: "max", supported: []string{"low", "medium", "high"}, want: "high"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := mapOpenAIEffort(tc.effort, tc.supported); got != tc.want {
				t.Errorf("mapOpenAIEffort(%q, %v) = %q, want %q", tc.effort, tc.supported, got, tc.want)
			}
		})
	}
}

func TestResponsesEffortPreservesMaxAndUltra(t *testing.T) {
	for _, effort := range []string{"max", "ultra", "xhigh"} {
		if got := mapResponsesEffort(effort); got != effort {
			t.Errorf("mapResponsesEffort(%q) = %q, want %q", effort, got, effort)
		}
	}
}

func TestUltraEffortClampsToHighestSupportedEffort(t *testing.T) {
	got := clampEffort("ultra", []string{"low", "medium", "high", "xhigh", "max"})
	if got != "max" {
		t.Fatalf("clampEffort(ultra) = %q, want max", got)
	}
}

func TestUltraEffortUsesLargestThinkingBudget(t *testing.T) {
	if got := effortToBudget("ultra"); got != 49152 {
		t.Fatalf("effortToBudget(ultra) = %d, want 49152", got)
	}
}

func TestEnabledThinkingBudgetClampIsMonotonic(t *testing.T) {
	request := &GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "hello"}}}}}
	efforts := []string{"minimal", "low", "medium", "high", "xhigh", "max", "ultra"}
	for _, maxTokens := range []int{20000, 33000, 40000, 65536} {
		model := config.ModelConfig{
			ID: "anthropic-test", Reasoning: true, MaxTokens: maxTokens, DefaultMaxOut: maxTokens,
			Thinking: config.ThinkingConfig{Mode: "enabled"},
		}
		previous := 0
		for _, effort := range efforts {
			out, err := GeminiToAnthropic(request, TranslateOptions{Model: model, EffortOverride: effort})
			if err != nil {
				t.Fatalf("GeminiToAnthropic(%s, MaxTokens=%d): %v", effort, maxTokens, err)
			}
			if out.Thinking == nil {
				t.Fatalf("missing thinking config for %s", effort)
			}
			budget := out.Thinking.BudgetTokens
			if budget < previous || budget >= maxTokens {
				t.Fatalf("budget not monotonic/below MaxTokens=%d at %s: previous=%d got=%d", maxTokens, effort, previous, budget)
			}
			previous = budget
		}
	}
}

func TestCodexClampUsesFallbackWhenConfiguredEffortsEmpty(t *testing.T) {
	for _, tc := range []struct {
		name      string
		efforts   []string
		requested string
		want      string
	}{
		{"nil-max", nil, "max", "xhigh"},
		{"nil-ultra", nil, "ultra", "xhigh"},
		{"nil-minimal", nil, "minimal", "low"},
		{"nil-default-medium", nil, "medium", "medium"},
		{"filtered-ultra", []string{"minimal", "ultra"}, "ultra", "xhigh"},
		{"filtered-minimal", []string{"minimal", "ultra"}, "minimal", "low"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := codexTestOptions()
			opts.Model.Thinking.Efforts = tc.efforts
			opts.EffortOverride = tc.requested
			out, err := GeminiToResponses(&GeminiRequest{}, opts)
			if err != nil {
				t.Fatalf("GeminiToResponses: %v", err)
			}
			if out.Reasoning == nil || out.Reasoning.Effort != tc.want {
				t.Fatalf("reasoning = %+v, want %s", out.Reasoning, tc.want)
			}
		})
	}
}

func TestResponsesClampsEffortWhenCapabilityClampEnabled(t *testing.T) {
	for _, tc := range []struct {
		name      string
		requested string
		efforts   []string
		want      string
	}{
		{name: "max clamps to xhigh", requested: "max", efforts: []string{"low", "high", "xhigh"}, want: "xhigh"},
		{name: "ultra clamps with unspecified capabilities", requested: "ultra", want: "xhigh"},
		{name: "supported max is retained", requested: "max", efforts: []string{"low", "high", "max"}, want: "max"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := ResponsesOptions{
				TranslateOptions: TranslateOptions{
					Model: config.ModelConfig{
						ID: "responses-fallback", Reasoning: true,
						Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", Efforts: tc.efforts},
					},
					EffortOverride: tc.requested,
				},
				ClampToSupported: true,
			}
			out, err := GeminiToResponses(&GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "hi"}}}}}, opts)
			if err != nil {
				t.Fatalf("GeminiToResponses: %v", err)
			}
			if out.Reasoning == nil || out.Reasoning.Effort != tc.want {
				t.Fatalf("reasoning = %+v, want effort %s", out.Reasoning, tc.want)
			}
		})
	}
}

func TestNonCodexResponsesPreserveEffortDespiteShortSupportedList(t *testing.T) {
	for _, tc := range []struct {
		name     string
		override string
		level    string
		want     string
	}{
		{"override-xhigh", "xhigh", "", "xhigh"},
		{"client-ultra", "", "ultra", "ultra"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := ResponsesOptions{TranslateOptions: TranslateOptions{Model: config.ModelConfig{
				ID: "responses-test", Reasoning: true,
				Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", Efforts: []string{"low"}},
			}, EffortOverride: tc.override}}
			req := &GeminiRequest{GenerationConfig: &GeminiGenConfig{ThinkingConfig: &GeminiThinkingConfig{ThinkingLevel: tc.level}}}
			out, err := GeminiToResponses(req, opts)
			if err != nil {
				t.Fatalf("GeminiToResponses: %v", err)
			}
			if out.Reasoning == nil || out.Reasoning.Effort != tc.want {
				t.Fatalf("reasoning = %+v, want %s", out.Reasoning, tc.want)
			}
		})
	}
}

func TestEnabledThinkingPreservesValidExplicitBudgets(t *testing.T) {
	for _, tc := range []struct {
		name          string
		maxTokens     int
		budget        int
		requestBudget int
	}{
		{name: "request-budget", maxTokens: 8192, requestBudget: 8000, budget: 8000},
		{name: "model-budget", maxTokens: 32000, budget: 31000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := config.ModelConfig{
				ID: "anthropic-test", Reasoning: true, MaxTokens: tc.maxTokens, DefaultMaxOut: tc.maxTokens,
				Thinking: config.ThinkingConfig{Mode: "enabled", BudgetTokens: 0},
			}
			if tc.requestBudget == 0 {
				model.Thinking.BudgetTokens = tc.budget
			}
			req := &GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "hello"}}}}}
			if tc.requestBudget > 0 {
				req.GenerationConfig = &GeminiGenConfig{ThinkingConfig: &GeminiThinkingConfig{ThinkingBudget: tc.requestBudget}}
			}
			got, err := GeminiToAnthropic(req, TranslateOptions{Model: model})
			if err != nil {
				t.Fatalf("GeminiToAnthropic: %v", err)
			}
			if got.Thinking == nil || got.Thinking.BudgetTokens != tc.budget {
				t.Fatalf("thinking = %+v, want explicit budget %d", got.Thinking, tc.budget)
			}
		})
	}
}

func TestCodexUltraClampedToMax(t *testing.T) {
	for _, tc := range []struct{ requested, want string }{
		{"ultra", "max"},
		{"max", "max"},
		{"xhigh", "xhigh"},
		{"minimal", "low"},
	} {
		opts := codexTestOptions()
		opts.Model.Thinking = config.ThinkingConfig{
			DefaultLevel: "medium",
			Efforts:      []string{"minimal", "low", "medium", "high", "xhigh", "max", "ultra"},
		}
		opts.EffortOverride = tc.requested
		out, err := GeminiToResponses(&GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "hi"}}}}}, opts)
		if err != nil {
			t.Fatalf("GeminiToResponses(%s): %v", tc.requested, err)
		}
		if out.Reasoning == nil || out.Reasoning.Effort != tc.want {
			t.Fatalf("effort %s -> %+v, want %s", tc.requested, out.Reasoning, tc.want)
		}
	}
}

func TestCodexUltraKeptWhenBackendUnset(t *testing.T) {
	opts := codexTestOptions()
	opts.OfficialOpenAI = false
	opts.CodexBackend = false
	opts.Model.Thinking = config.ThinkingConfig{
		DefaultLevel: "ultra",
		Efforts:      []string{"low", "medium", "high", "xhigh", "max", "ultra"},
	}
	out, err := GeminiToResponses(&GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "hi"}}}}}, opts)
	if err != nil {
		t.Fatalf("GeminiToResponses: %v", err)
	}
	if out.Reasoning == nil || out.Reasoning.Effort != "ultra" {
		t.Fatalf("reasoning: %+v", out.Reasoning)
	}
}

func TestOfficialOpenAIResponsesClampsMaxAndUltra(t *testing.T) {
	for _, tc := range []struct {
		name             string
		efforts          []string
		requested        string
		clampToSupported bool
		want             string
	}{
		{"direct-max-empty-efforts", nil, "max", false, "xhigh"},
		{"direct-ultra-empty-efforts", nil, "ultra", false, "xhigh"},
		{"direct-max-with-declared-ultra", []string{"minimal", "low", "medium", "high", "xhigh", "max", "ultra"}, "max", false, "xhigh"},
		{"direct-ultra-with-declared-ultra", []string{"minimal", "low", "medium", "high", "xhigh", "max", "ultra"}, "ultra", false, "xhigh"},
		{"direct-max-narrow-efforts", []string{"low", "medium", "high"}, "max", false, "high"},
		{"direct-ultra-disjoint-efforts-fallback", []string{"max", "ultra"}, "ultra", false, "xhigh"},
		{"fallback-ultra-with-official-openai", []string{"low", "medium", "high", "xhigh", "max", "ultra"}, "ultra", true, "xhigh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := ResponsesOptions{
				TranslateOptions: TranslateOptions{
					Model: config.ModelConfig{
						ID:        "gpt-5.4",
						Reasoning: true,
						Thinking:  config.ThinkingConfig{Efforts: tc.efforts},
					},
					EffortOverride: tc.requested,
				},
				OfficialOpenAI:   true,
				ClampToSupported: tc.clampToSupported,
			}
			out, err := GeminiToResponses(&GeminiRequest{Contents: []GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "hi"}}}}}, opts)
			if err != nil {
				t.Fatalf("GeminiToResponses: %v", err)
			}
			if out.Reasoning == nil || out.Reasoning.Effort != tc.want {
				t.Fatalf("reasoning = %+v, want %s", out.Reasoning, tc.want)
			}
		})
	}
}
