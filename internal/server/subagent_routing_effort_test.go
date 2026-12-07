package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
	"agy-byom/internal/telemetry"
)

type subagentTestRoundTripper func(*http.Request) (*http.Response, error)

func (f subagentTestRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSubagentResponsesWireEffortTelemetryAndCacheKey(t *testing.T) {
	var observedMu sync.Mutex
	var observed []struct {
		Effort string `json:"effort"`
		Key    string `json:"prompt_cache_key"`
	}
	transport := subagentTestRoundTripper(func(r *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		var payload struct {
			Reasoning struct {
				Effort string `json:"effort"`
			} `json:"reasoning"`
			Key string `json:"prompt_cache_key"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			return nil, err
		}
		observedMu.Lock()
		observed = append(observed, struct {
			Effort string `json:"effort"`
			Key    string `json:"prompt_cache_key"`
		}{payload.Reasoning.Effort, payload.Key})
		observedMu.Unlock()
		return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"id":"resp_1","status":"completed","output":[{"type":"function_call","call_id":"call_1","name":"ping","arguments":"{}"}],"usage":{"input_tokens":1,"output_tokens":1}}`)), Request: r}, nil
	})
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{ID: "openai-resp", Name: "OpenAI Responses", Enabled: true, API: "openai-responses", BaseURL: "https://api.openai.com/v1", AuthType: "bearer", APIKey: config.NewSecret("test-key"), Models: []config.ModelConfig{{ID: "gpt-test", Alias: "gpt-test", Enabled: true, Reasoning: true, Inputs: []string{"text"}, Thinking: config.ThinkingConfig{Mode: "openai", Efforts: []string{"minimal", "low", "medium", "high", "xhigh", "max"}, DefaultLevel: "medium"}}}}}
	cfg.Routing.DefaultModel = "openai-resp/gpt-test"
	cfg.Routing.FallbackEnabled = false
	cfg.Routing.PromptCacheControl = true
	enabled := true
	cfg.Routing.SubagentRoutingEnabled = &enabled
	cfg.Routing.SubagentRoutes = map[string]config.SubagentRouteConfig{"research": {Model: "openai-resp/gpt-test", Effort: "max"}, "browser": {Model: "openai-resp/gpt-test", Effort: "medium"}}
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	tel := telemetry.NewStore(filepath.Join(dir, "data"))
	srv := New(store, tel)
	srv.httpClient = &http.Client{Transport: transport}
	// Official api.openai.com Responses clamps "max" -> "xhigh".
	for _, tc := range []struct{ mode, system, wantEffort string }{{"research", "You are a research subagent.", "xhigh"}, {"browser", "You are a browser subagent.", "medium"}} {
		t.Run(tc.mode, func(t *testing.T) {
			body := `{"systemInstruction":{"parts":[{"text":"` + tc.system + `"}]},"contents":[{"role":"user","parts":[{"text":"Inspect this request."}]}]}`
			req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gpt-test:generateContent", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("x-goog-api-key", "agy-byom-local")
			resp := httptest.NewRecorder()
			srv.Handler().ServeHTTP(resp, req)
			if resp.Code != http.StatusOK {
				t.Fatalf("proxy status=%d body=%s", resp.Code, resp.Body.String())
			}
			observedMu.Lock()
			idx := len(observed) - 1
			got := struct {
				Effort string `json:"effort"`
				Key    string `json:"prompt_cache_key"`
			}{}
			if idx >= 0 {
				got = observed[idx]
			}
			observedMu.Unlock()
			wantKey := derivePromptCacheKey("openai-resp", "gpt-test", tc.mode)
			if idx < 0 || got.Effort != tc.wantEffort || got.Key != wantKey {
				t.Fatalf("Responses wire effort/cache key = %+v, want %s/%s", got, tc.wantEffort, wantKey)
			}
			recent := tel.Summary(1).RecentRequests
			if len(recent) != 1 || recent[0].SubagentMode != tc.mode || recent[0].Effort != tc.wantEffort {
				t.Fatalf("telemetry = %+v, want mode=%s effort=%s", recent, tc.mode, tc.wantEffort)
			}
		})
	}
	observedMu.Lock()
	keysDiffer := len(observed) == 2 && observed[0].Key != observed[1].Key
	observedMu.Unlock()
	if !keysDiffer {
		t.Fatal("different subagent modes shared a Responses prompt cache key")
	}
}

func TestSubagentAnthropicWireEffortTelemetry(t *testing.T) {
	var gotMu sync.Mutex
	var got []protocol.AnthropicRequest
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req protocol.AnthropicRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotMu.Lock()
		got = append(got, req)
		gotMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(protocol.AnthropicResponse{ID: "msg_1", Type: "message", Role: "assistant", Model: req.Model, Content: []protocol.AnthropicContentBlock{{Type: "text", Text: "ok"}}, StopReason: "end_turn", Usage: protocol.AnthropicUsage{InputTokens: 1, OutputTokens: 1}})
	}))
	defer upstream.Close()
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	mkModel := func(id, mode string) config.ModelConfig {
		return config.ModelConfig{ID: id, Alias: id, Enabled: true, Reasoning: true, Inputs: []string{"text"}, MaxTokens: 16384, DefaultMaxOut: 16384, Thinking: config.ThinkingConfig{Mode: mode, Efforts: []string{"low", "medium", "high"}, DefaultLevel: "high"}}
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{ID: "anthropic", Name: "Anthropic", Enabled: true, API: "anthropic-messages", BaseURL: upstream.URL, AuthType: "apiKey", APIKey: config.NewSecret("test-key"), Models: []config.ModelConfig{mkModel("adaptive", "anthropic-adaptive"), mkModel("enabled", "enabled")}}}
	cfg.Routing.DefaultModel = "anthropic/adaptive"
	cfg.Routing.FallbackEnabled = false
	enabled := true
	cfg.Routing.SubagentRoutingEnabled = &enabled
	cfg.Routing.SubagentRoutes = map[string]config.SubagentRouteConfig{"research": {Model: "anthropic/adaptive", Effort: "max"}, "browser": {Model: "anthropic/enabled", Effort: "medium"}, "find-skills": {Model: "anthropic/adaptive", Effort: "off"}}
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	tel := telemetry.NewStore(filepath.Join(dir, "data"))
	srv := New(store, tel)
	for _, tc := range []struct {
		mode, system, wantModel, wantEffort, wantThinkingType, wantOutputEffort string
		wantBudget                                                              int
	}{
		{"research", "You are a research subagent.", "adaptive", "high", "adaptive", "high", 0},
		{"browser", "You are a browser subagent.", "enabled", "budget-8192", "enabled", "", 8192},
		{"find-skills", "You are a find-skills subagent.", "adaptive", "", "disabled", "", 0},
	} {
		body := `{"systemInstruction":{"parts":[{"text":"` + tc.system + `"}]},"contents":[{"role":"user","parts":[{"text":"Check this."}]}]}`
		req := httptest.NewRequest(http.MethodPost, "/v1beta/models/adaptive:generateContent", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-goog-api-key", "agy-byom-local")
		resp := httptest.NewRecorder()
		srv.Handler().ServeHTTP(resp, req)
		if resp.Code != http.StatusOK {
			t.Fatalf("%s proxy status=%d body=%s", tc.mode, resp.Code, resp.Body.String())
		}
		gotMu.Lock()
		idx := len(got) - 1
		var observed protocol.AnthropicRequest
		if idx >= 0 {
			observed = got[idx]
		}
		gotMu.Unlock()
		if idx < 0 || observed.Model != tc.wantModel {
			t.Fatalf("%s wire model=%q", tc.mode, observed.Model)
		}
		if observed.Thinking == nil || observed.Thinking.Type != tc.wantThinkingType || observed.Thinking.BudgetTokens != tc.wantBudget {
			t.Fatalf("%s wire thinking type/budget = %+v, want %s/%d", tc.mode, observed.Thinking, tc.wantThinkingType, tc.wantBudget)
		}
		wireEffort := ""
		if observed.OutputConfig != nil {
			wireEffort = observed.OutputConfig.Effort
		}
		if wireEffort != tc.wantOutputEffort {
			t.Fatalf("%s wire output_config.effort=%q want %q request=%+v", tc.mode, wireEffort, tc.wantOutputEffort, observed)
		}
		if anthropicWireEffort(&observed) != tc.wantEffort {
			t.Fatalf("%s translated wire effort=%q want %q request=%+v", tc.mode, anthropicWireEffort(&observed), tc.wantEffort, observed)
		}
		recent := tel.Summary(1).RecentRequests
		if len(recent) != 1 || recent[0].SubagentMode != tc.mode || recent[0].Effort != tc.wantEffort {
			t.Fatalf("%s telemetry=%+v want effort=%q", tc.mode, recent, tc.wantEffort)
		}
	}
}

func TestSubagentDisabledUsesBaseResponsesPromptCacheKey(t *testing.T) {
	var gotKey string
	transport := subagentTestRoundTripper(func(r *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		var payload struct {
			Key string `json:"prompt_cache_key"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			return nil, err
		}
		gotKey = payload.Key
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"resp_1","status":"completed","output":[{"type":"function_call","call_id":"call_1","name":"ping","arguments":"{}"}],"usage":{"input_tokens":1,"output_tokens":1}}`)),
			Request:    r,
		}, nil
	})

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	disabled := false
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{
		ID: "openai-resp", Name: "OpenAI Responses", Enabled: true, API: "openai-responses", BaseURL: "https://api.openai.com/v1",
		AuthType: "bearer", APIKey: config.NewSecret("test-key"),
		Models: []config.ModelConfig{{ID: "gpt-test", Alias: "gpt-test", Enabled: true, Reasoning: true}},
	}}
	cfg.Routing.DefaultModel = "openai-resp/gpt-test"
	cfg.Routing.FallbackEnabled = false
	cfg.Routing.PromptCacheControl = true
	cfg.Routing.SubagentRoutingEnabled = &disabled
	cfg.Routing.SubagentRoutes = map[string]config.SubagentRouteConfig{"research": {Model: "openai-resp/gpt-test", Effort: "high"}}
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	srv.httpClient = &http.Client{Transport: transport}
	body := `{"systemInstruction":{"parts":[{"text":"You are a research subagent."}]},"contents":[{"role":"user","parts":[{"text":"Inspect this request."}]}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gpt-test:generateContent", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", "agy-byom-local")
	resp := httptest.NewRecorder()
	srv.Handler().ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("proxy status=%d body=%s", resp.Code, resp.Body.String())
	}
	wantKey := derivePromptCacheKey("openai-resp", "gpt-test", "")
	if gotKey != wantKey {
		t.Fatalf("disabled subagent routing partitioned prompt cache key: got %q, want %q", gotKey, wantKey)
	}
}

func TestSubagentModelOnlyOverrideDoesNotInheritParentAtEffort(t *testing.T) {
	var gotMu sync.Mutex
	var gotModel, gotEffort string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Model     string `json:"model"`
			Reasoning struct {
				Effort string `json:"effort"`
			} `json:"reasoning"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotMu.Lock()
		gotModel = payload.Model
		gotEffort = payload.Reasoning.Effort
		gotMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`)
	}))
	defer upstream.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{
		ID: "p", Name: "Responses", Enabled: true, API: "openai-responses", BaseURL: upstream.URL,
		AuthType: "bearer", APIKey: config.NewSecret("test-key"),
		Models: []config.ModelConfig{
			{ID: "parent-model", Alias: "parent-model", Enabled: true, Reasoning: true, Thinking: config.ThinkingConfig{Mode: "openai", Efforts: []string{"low", "medium", "high"}, DefaultLevel: "medium"}},
			{ID: "subagent-model", Alias: "subagent-model", Enabled: true, Reasoning: true, Thinking: config.ThinkingConfig{Mode: "openai", Efforts: []string{"low", "medium", "high"}, DefaultLevel: "high"}},
		},
	}}
	cfg.Routing.DefaultModel = "p/parent-model"
	cfg.Routing.FallbackEnabled = false
	cfg.Routing.SubagentRoutingEnabled = &enabled
	cfg.Routing.SubagentRoutes = map[string]config.SubagentRouteConfig{
		"research": {Model: "p/subagent-model", Effort: ""},
	}
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	tel := telemetry.NewStore(filepath.Join(dir, "data"))
	srv := New(store, tel)

	body := `{"systemInstruction":{"parts":[{"text":"You are a research subagent."}]},"contents":[{"role":"user","parts":[{"text":"Investigate."}]}]}`
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/parent-model@low:generateContent", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", "agy-byom-local")
	resp := httptest.NewRecorder()
	srv.Handler().ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("proxy status=%d body=%s", resp.Code, resp.Body.String())
	}
	gotMu.Lock()
	model, effort := gotModel, gotEffort
	gotMu.Unlock()
	if model != "subagent-model" || effort != "high" {
		t.Fatalf("model-only subagent override inherited parent @effort: model=%q effort=%q, want subagent-model/high", model, effort)
	}
}
