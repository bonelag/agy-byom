package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agy-byom/internal/auth"
	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
	"agy-byom/internal/router"
	"agy-byom/internal/telemetry"
)

func TestSplitModelEffortSuffix(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers = []config.ProviderConfig{
		{
			ID: "openai", Name: "OpenAI", Enabled: true,
			API: "openai-compatible", BaseURL: "https://api.openai.example.com",
			Models: []config.ModelConfig{
				{ID: "gpt-5.4", Alias: "gpt-5.4", Enabled: true, Reasoning: true},
				{ID: "weird@custom", Alias: "weird-at", Enabled: true},
				{ID: "vendor/model@ultra", Alias: "vendor-model-at-ultra", Enabled: true},
			},
		},
		{
			ID: "chatgpt-sub", Name: "ChatGPT", Enabled: true,
			API: "openai-responses", BaseURL: auth.DefaultSIWCResourceURL, AuthType: "chatgpt-oauth",
			Models: []config.ModelConfig{
				{ID: "gpt-5.4", Alias: "gpt-5.4-sub", Enabled: true, Reasoning: true},
			},
		},
	}

	cases := []struct {
		in         string
		wantModel  string
		wantEffort string
	}{
		{"gpt-5.4@high", "gpt-5.4", "high"},
		{"gpt-5.4@XHigh", "gpt-5.4", "xhigh"},
		{"gpt-5.4@Ultra", "gpt-5.4", "ultra"},
		{"chatgpt-sub/gpt-5.4@ULTRA", "chatgpt-sub/gpt-5.4", "ultra"},
		{"vendor/model@ultra", "vendor/model@ultra", ""},
		// Literal configured ID containing '@' wins over suffix stripping.
		{"weird@custom", "weird@custom", ""},
		// Unknown suffix is not an effort level: keep the full ID.
		{"gpt-5.4@turbo", "gpt-5.4@turbo", ""},
		// Provider-qualified refs work too.
		{"chatgpt-sub/gpt-5.4@medium", "chatgpt-sub/gpt-5.4", "medium"},
		{"plain-model", "plain-model", ""},
		{"trailing@", "trailing@", ""},
	}
	for _, tc := range cases {
		model, effort := splitModelEffortSuffix(cfg, tc.in)
		if model != tc.wantModel || effort != tc.wantEffort {
			t.Errorf("splitModelEffortSuffix(%q) = (%q, %q), want (%q, %q)", tc.in, model, effort, tc.wantModel, tc.wantEffort)
		}
	}
}

func TestProxyUltraEffortReachesResponsesBackend(t *testing.T) {
	var got map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode upstream request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`)
	}))
	defer upstream.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{
		ID: "responses", Name: "Responses", Enabled: true,
		API: "openai-responses", BaseURL: upstream.URL, AuthType: "bearer", APIKey: config.NewSecret("test-key"),
		Models: []config.ModelConfig{{ID: "gpt-test", Alias: "gpt-test", Enabled: true, Reasoning: true,
			Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", DefaultLevel: "medium", Efforts: []string{"low", "medium", "high", "xhigh", "max", "ultra"}}}},
	}}
	cfg.Routing.FallbackEnabled = false
	cfg.Guardrails.MaxRetries = 0
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gpt-test@Ultra:generateContent",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("proxy status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got["model"] != "gpt-test" {
		t.Fatalf("upstream model = %v, want gpt-test", got["model"])
	}
	reasoning, _ := got["reasoning"].(map[string]any)
	if reasoning["effort"] != "ultra" {
		t.Fatalf("upstream reasoning = %v, want effort ultra", reasoning)
	}
}

func TestCatalogEffortURLsAvoidConfiguredLiteralAtSuffixModels(t *testing.T) {
	for _, sameProvider := range []bool{false, true} {
		name := "cross-provider-literal"
		if sameProvider {
			name = "same-provider-literal"
		}
		t.Run(name, func(t *testing.T) {
			type call struct {
				provider string
				payload  map[string]any
			}
			var calls []call
			newUpstream := func(providerID string) *httptest.Server {
				return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var payload map[string]any
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
						t.Errorf("decode %s upstream request: %v", providerID, err)
					}
					calls = append(calls, call{provider: providerID, payload: payload})
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`)
				}))
			}
			upstream1 := newUpstream("p1")
			defer upstream1.Close()
			upstream2 := upstream1
			if !sameProvider {
				upstream2 = newUpstream("p2")
				defer upstream2.Close()
			}

			dir := t.TempDir()
			store, err := config.NewStore(filepath.Join(dir, "config.json"))
			if err != nil {
				t.Fatalf("NewStore: %v", err)
			}
			cfg := store.Get()
			foo := config.ModelConfig{ID: "foo", Alias: "foo", Name: "Foo", Enabled: true, Reasoning: true,
				Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", DefaultLevel: "high", Efforts: []string{"low", "high", "ultra"}}}
			literal := config.ModelConfig{ID: "foo@ultra", Alias: "foo-literal", Name: "Literal Foo Ultra", Enabled: true}
			p1 := config.ProviderConfig{ID: "p1", Name: "P1", Enabled: true, API: "openai-responses", BaseURL: upstream1.URL, AuthType: "bearer", APIKey: config.NewSecret("key-p1"), Models: []config.ModelConfig{foo}}
			if sameProvider {
				p1.Models = append(p1.Models, literal, config.ModelConfig{ID: "foo@@ultra", Alias: "foo-double-literal", Name: "Literal Foo Double Ultra", Enabled: true})
			}
			cfg.Providers = []config.ProviderConfig{p1}
			if !sameProvider {
				cfg.Providers = append(cfg.Providers, config.ProviderConfig{ID: "p2", Name: "P2", Enabled: true, API: "openai-responses", BaseURL: upstream2.URL, AuthType: "bearer", APIKey: config.NewSecret("key-p2"), Models: []config.ModelConfig{literal}})
			}
			cfg.Routing.FallbackEnabled = false
			cfg.Guardrails.MaxRetries = 0
			if err := store.Save(cfg); err != nil {
				t.Fatalf("Save: %v", err)
			}

			catalog := map[string]any{"models": map[string]any{}, "groupedModels": map[string]any{"native": map[string]any{"displayName": "Native"}}}
			InjectBYOMModelsIntoCatalog(catalog, cfg)
			var modelURL string
			for _, raw := range catalog["models"].(map[string]any) {
				entry, _ := raw.(map[string]any)
				if entry["displayName"] == "Foo (Ultra)" {
					modelURL, _ = entry["modelUrl"].(string)
					break
				}
			}
			modelURL = strings.TrimPrefix(modelURL, "gemini-api://")
			if modelURL == "" {
				t.Fatal("catalog did not emit Foo's Ultra variant")
			}
			srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
			post := func(model string) {
				t.Helper()
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/v1beta/models/"+model+":generateContent",
					strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
				srv.Handler().ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("proxy status=%d body=%s", rec.Code, rec.Body.String())
				}
			}
			post(modelURL)
			if len(calls) != 1 || calls[0].provider != "p1" || calls[0].payload["model"] != "foo" {
				t.Fatalf("catalog URL routed to wrong target: calls=%+v url=%q", calls, modelURL)
			}
			reasoning, _ := calls[0].payload["reasoning"].(map[string]any)
			if reasoning["effort"] != "ultra" {
				t.Fatalf("catalog URL lost Ultra effort: %v", calls[0].payload)
			}

			post("foo@ultra")
			wantProvider := "p1"
			if !sameProvider {
				wantProvider = "p2"
			}
			if len(calls) != 2 || calls[1].provider != wantProvider || calls[1].payload["model"] != "foo@ultra" {
				t.Fatalf("literal model ID did not retain precedence: calls=%+v", calls)
			}
			if _, hasReasoning := calls[1].payload["reasoning"]; hasReasoning {
				t.Fatalf("literal model request unexpectedly received effort reasoning: %v", calls[1].payload)
			}
		})
	}
}

func TestCatalogEffortURLRoundTripsLiteralAtModels(t *testing.T) {
	var gotModel string
	var gotReasoning map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotModel, _ = body["model"].(string)
		gotReasoning, _ = body["reasoning"].(map[string]any)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`)
	}))
	defer upstream.Close()

	literalIDs := []string{"foo@", "foo@ultra", "foo@@ultra", "foo@~byom@ultra", "foo@~byom-1@ultra", "foo" + strings.Repeat("@", 12) + "ultra"}
	models := []config.ModelConfig{{ID: "foo", Alias: "foo", Name: "Foo", Enabled: true, Reasoning: true,
		Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", DefaultLevel: "high", Efforts: []string{"low", "high", "ultra"}}}}
	for i, id := range literalIDs {
		models = append(models, config.ModelConfig{ID: id, Alias: "literal-" + string(rune('a'+i)), Enabled: true})
	}
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{ID: "p1", Name: "P1", Enabled: true, API: "openai-responses", BaseURL: upstream.URL, AuthType: "bearer", APIKey: config.NewSecret("key"), Models: models}}
	cfg.Routing.FallbackEnabled = false
	cfg.Guardrails.MaxRetries = 0
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	catalog := map[string]any{"models": map[string]any{}, "groupedModels": map[string]any{"native": map[string]any{"displayName": "Native"}}}
	InjectBYOMModelsIntoCatalog(catalog, cfg)
	var modelURL string
	for _, raw := range catalog["models"].(map[string]any) {
		entry, _ := raw.(map[string]any)
		if entry["displayName"] == "Foo (Ultra)" {
			modelURL, _ = entry["modelUrl"].(string)
			break
		}
	}
	modelURL = strings.TrimPrefix(modelURL, "gemini-api://")
	if modelURL == "" {
		t.Fatal("catalog did not emit Foo's Ultra variant")
	}
	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	post := func(model string) {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1beta/models/"+model+":generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("request model=%q status=%d body=%s", model, rec.Code, rec.Body.String())
		}
	}
	post(modelURL)
	if gotModel != "foo" || gotReasoning["effort"] != "ultra" {
		t.Fatalf("catalog URL %q resolved to model=%q reasoning=%v", modelURL, gotModel, gotReasoning)
	}
	for _, id := range literalIDs {
		post(id)
		if gotModel != id || gotReasoning != nil {
			t.Fatalf("literal %q lost precedence: upstream model=%q reasoning=%v", id, gotModel, gotReasoning)
		}
	}
}

type capturedResponsesEffort struct {
	model  string
	effort string
}

func newResponsesEffortCapture(t *testing.T, status int, calls *[]capturedResponsesEffort) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode Responses request: %v", err)
		}
		call := capturedResponsesEffort{}
		call.model, _ = body["model"].(string)
		if reasoning, ok := body["reasoning"].(map[string]any); ok {
			call.effort, _ = reasoning["effort"].(string)
		}
		*calls = append(*calls, call)
		if status >= 400 {
			http.Error(w, `{"error":"overloaded"}`, status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`)
	}))
}

func responsesReasoningProvider(id, model, baseURL string, efforts []string) config.ProviderConfig {
	provider := responsesProvider(id, model, baseURL)
	provider.Models[0].Reasoning = true
	provider.Models[0].Thinking = config.ThinkingConfig{Mode: "anthropic-adaptive", DefaultLevel: "high", Efforts: efforts}
	return provider
}

func TestResponsesFallbackClampsEffortAndRecordsSentTelemetry(t *testing.T) {
	for _, tc := range []struct {
		name            string
		fallbackEfforts []string
	}{
		{name: "explicit xhigh support", fallbackEfforts: []string{"low", "high", "xhigh"}},
		{name: "unspecified efforts use conservative defaults", fallbackEfforts: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var primaryCalls, fallbackCalls []capturedResponsesEffort
			primary := newResponsesEffortCapture(t, http.StatusServiceUnavailable, &primaryCalls)
			defer primary.Close()
			fallback := newResponsesEffortCapture(t, http.StatusOK, &fallbackCalls)
			defer fallback.Close()

			srv := newFallbackTestServer(t, []config.ProviderConfig{
				responsesReasoningProvider("primary", "a", primary.URL, []string{"low", "medium", "high", "xhigh", "max", "ultra"}),
				responsesReasoningProvider("fallback", "b", fallback.URL, tc.fallbackEfforts),
			}, []string{"fallback/b"})
			for _, requested := range []struct{ suffix, wantPrimary string }{{"max", "max"}, {"ultra", "ultra"}} {
				rec := postGenerate(t, srv, "a@"+requested.suffix, "generateContent")
				if rec.Code != http.StatusOK {
					t.Fatalf("request a@%s: status=%d body=%s", requested.suffix, rec.Code, rec.Body.String())
				}
				if got := primaryCalls[len(primaryCalls)-1].effort; got != requested.wantPrimary {
					t.Errorf("primary effort for @%s=%q, want %q", requested.suffix, got, requested.wantPrimary)
				}
				if got := fallbackCalls[len(fallbackCalls)-1].effort; got != "xhigh" {
					t.Errorf("fallback effort for @%s=%q, want xhigh", requested.suffix, got)
				}
				recent := srv.telemetry.Summary(5).RecentRequests
				if len(recent) == 0 || recent[0].Effort != "xhigh" || recent[0].ModelRef != "fallback/b" {
					t.Errorf("telemetry for @%s=%+v, want fallback/b at xhigh", requested.suffix, recent)
				}
			}
		})
	}
}

func TestBreakerPromotedResponsesFallbackClampsEffortAndRecordsTelemetry(t *testing.T) {
	var primaryCalls, fallbackCalls []capturedResponsesEffort
	primary := newResponsesEffortCapture(t, http.StatusOK, &primaryCalls)
	defer primary.Close()
	fallback := newResponsesEffortCapture(t, http.StatusOK, &fallbackCalls)
	defer fallback.Close()
	srv := newFallbackTestServer(t, []config.ProviderConfig{
		responsesReasoningProvider("primary", "a", primary.URL, []string{"low", "high", "xhigh", "max", "ultra"}),
		responsesReasoningProvider("fallback", "b", fallback.URL, []string{"low", "high", "xhigh"}),
	}, []string{"fallback/b"})
	tripBreaker(t, srv, "primary")

	rec := postGenerate(t, srv, "a@ultra", "generateContent")
	if rec.Code != http.StatusOK {
		t.Fatalf("request status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(primaryCalls) != 0 || len(fallbackCalls) != 1 || fallbackCalls[0].effort != "xhigh" {
		t.Fatalf("breaker-promoted calls primary=%v fallback=%v; want fallback xhigh only", primaryCalls, fallbackCalls)
	}
	recent := srv.telemetry.Summary(5).RecentRequests
	if len(recent) == 0 || recent[0].RouteReason != "breaker-failover" || recent[0].Effort != "xhigh" {
		t.Fatalf("breaker-promoted telemetry=%+v, want breaker-failover at xhigh", recent)
	}
}

func TestResponsesTelemetryOmitsEffortWhenThinkingDisabled(t *testing.T) {
	var calls []capturedResponsesEffort
	upstream := newResponsesEffortCapture(t, http.StatusOK, &calls)
	defer upstream.Close()
	provider := responsesProvider("p", "plain", upstream.URL)
	provider.Models = []config.ModelConfig{
		{ID: "plain", Alias: "plain", Name: "Plain", Enabled: true},
		{ID: "disabled", Alias: "disabled", Name: "Disabled", Enabled: true, Reasoning: true, Thinking: config.ThinkingConfig{Mode: "off", Efforts: []string{"low", "high"}}},
	}
	srv := newFallbackTestServer(t, []config.ProviderConfig{provider}, nil)
	for _, requested := range []string{"plain@high", "disabled@ultra"} {
		rec := postGenerate(t, srv, requested, "generateContent")
		if rec.Code != http.StatusOK {
			t.Fatalf("request %q: status=%d body=%s", requested, rec.Code, rec.Body.String())
		}
		recent := srv.telemetry.Summary(5).RecentRequests
		if len(recent) == 0 || recent[0].Effort != "" {
			t.Errorf("telemetry for %q=%+v, want empty effort", requested, recent)
		}
	}
}

func TestCatalogPrefixModelEffortPrecedence(t *testing.T) {
	var gotModel, gotEffort string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode upstream request: %v", err)
		}
		gotModel, _ = body["model"].(string)
		gotEffort = ""
		if reasoning, ok := body["reasoning"].(map[string]any); ok {
			gotEffort, _ = reasoning["effort"].(string)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`)
	}))
	defer upstream.Close()

	cfg := config.DefaultConfig()
	cfg.Antigravity.ModelPrefix = "custom/"
	cfg.Routing.FallbackEnabled = false
	cfg.Guardrails.MaxRetries = 0
	thinking := config.ThinkingConfig{Mode: "anthropic-adaptive", DefaultLevel: "high", Efforts: []string{"low", "high", "ultra"}}
	cfg.Providers = []config.ProviderConfig{{
		ID: "p1", Name: "Provider", Enabled: true, API: "openai-responses", BaseURL: upstream.URL,
		AuthType: "bearer", APIKey: config.NewSecret("test-key"), Models: []config.ModelConfig{
			{ID: "first-model", Alias: "first-model", Name: "First Model", Enabled: true, Reasoning: true, Thinking: thinking},
			{ID: "foo", Alias: "explicit-second", Name: "Explicit Second", Enabled: true, Reasoning: true, Thinking: thinking},
			{ID: "literal@custom", Alias: "literal-custom", Name: "Literal Custom", Enabled: true},
			{ID: "literal@ultra", Alias: "literal-ultra", Name: "Literal Ultra", Enabled: true},
		},
	}}
	ts := newCatalogProxyServer(t, cfg)
	for _, tc := range []struct {
		requested string
		model     string
		effort    string
	}{
		{"custom/foo@ultra", "foo", "ultra"},
		{"custom/first-model@ultra", "first-model", "ultra"},
		{"literal@custom", "literal@custom", ""},
		{"literal@ultra", "literal@ultra", ""},
	} {
		t.Run(tc.requested, func(t *testing.T) {
			gotModel, gotEffort = "", ""
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/v1beta/models/"+tc.requested+":generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
			ts.Config.Handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("proxy status=%d body=%s", rec.Code, rec.Body.String())
			}
			if gotModel != tc.model || gotEffort != tc.effort {
				t.Fatalf("request %q reached model=%q effort=%q; want model=%q effort=%q", tc.requested, gotModel, gotEffort, tc.model, tc.effort)
			}
		})
	}
}

// A model ID containing '@' must route to the configured provider even when
// the suffix happens to look like an effort level.
func TestProxyLiteralAtModelIDNotStripped(t *testing.T) {
	var gotModel string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotModel, _ = body["model"].(string)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c1","choices":[{"message":{"role":"assistant","content":"OK"}}]}`)
	}))
	defer upstream.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{
		ID: "p1", Name: "P1", Enabled: true,
		API: "openai-compatible", BaseURL: upstream.URL, AuthType: "bearer",
		APIKey: config.NewSecret("sk-p1"),
		Models: []config.ModelConfig{{ID: "vendor/model@high", Alias: "vendor-at-high", Enabled: true}},
	}}
	cfg.Routing.FallbackEnabled = false
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/vendor/model@high:generateContent",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("literal @ model failed to route: %d %s", rec.Code, rec.Body.String())
	}
	if gotModel != "vendor/model@high" {
		t.Fatalf("literal @ model ID was mangled, upstream saw %q", gotModel)
	}
}

// The @effort picked in the catalog must survive a fallback to another
// reasoning provider, while non-reasoning fallbacks stay untouched.
func TestProxyExplicitEffortCarriedOntoFallbacks(t *testing.T) {
	type call struct {
		provider string
		payload  map[string]any
	}
	var calls []call
	failUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls = append(calls, call{provider: "primary", payload: body})
		http.Error(w, `{"error":"overloaded"}`, http.StatusServiceUnavailable)
	}))
	defer failUpstream.Close()
	okUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls = append(calls, call{provider: "fallback", payload: body})
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c2","choices":[{"message":{"role":"assistant","content":"OK"}}]}`)
	}))
	defer okUpstream.Close()
	plainUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls = append(calls, call{provider: "plain", payload: body})
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c3","choices":[{"message":{"role":"assistant","content":"OK"}}]}`)
	}))
	defer plainUpstream.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{
		{
			ID: "primary", Name: "Primary", Enabled: true,
			API: "openai-compatible", BaseURL: failUpstream.URL, AuthType: "bearer",
			APIKey: config.NewSecret("sk-1"),
			Models: []config.ModelConfig{{ID: "m-primary", Alias: "m-primary", Enabled: true, Reasoning: true}},
		},
		{
			ID: "fallback", Name: "Fallback", Enabled: true,
			API: "openai-compatible", BaseURL: okUpstream.URL, AuthType: "bearer",
			APIKey: config.NewSecret("sk-2"),
			Models: []config.ModelConfig{{ID: "m-fallback", Alias: "m-fallback", Enabled: true, Reasoning: true}},
		},
		{
			ID: "plain", Name: "Plain", Enabled: true,
			API: "openai-compatible", BaseURL: plainUpstream.URL, AuthType: "bearer",
			APIKey: config.NewSecret("sk-3"),
			Models: []config.ModelConfig{{ID: "m-plain", Alias: "m-plain", Enabled: true}},
		},
	}
	cfg.Routing.FallbackEnabled = true
	cfg.Routing.FallbackOrder = []string{"fallback/m-fallback", "plain/m-plain"}
	cfg.Routing.DefaultModel = "primary/m-primary"
	cfg.Guardrails.MaxRetries = 0
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/m-primary@low:generateContent",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected fallback success, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(calls) != 2 || calls[0].provider != "primary" || calls[1].provider != "fallback" {
		t.Fatalf("unexpected call sequence: %+v", calls)
	}
	if calls[0].payload["reasoning_effort"] != "low" {
		t.Fatalf("primary lost explicit effort: %v", calls[0].payload)
	}
	if calls[1].payload["reasoning_effort"] != "low" {
		t.Fatalf("reasoning fallback lost explicit effort: %v", calls[1].payload)
	}

	// Now fail the reasoning fallback too: the plain (non-reasoning) fallback
	// must NOT receive a reasoning_effort field.
	calls = nil
	okUpstream.Close()
	okUpstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls = append(calls, call{provider: "fallback", payload: body})
		http.Error(w, `{"error":"overloaded"}`, http.StatusServiceUnavailable)
	}))
	defer okUpstream.Close()
	cfg = store.Get()
	cfg.Providers[1].BaseURL = okUpstream.URL
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save updated fallback: %v", err)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1beta/models/m-primary@low:generateContent",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected plain fallback success, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(calls) != 3 || calls[2].provider != "plain" {
		t.Fatalf("unexpected call sequence: %+v", calls)
	}
	if _, has := calls[2].payload["reasoning_effort"]; has {
		t.Fatalf("non-reasoning fallback must not get reasoning_effort: %v", calls[2].payload)
	}
}

// Pool exhaustion / account cooldowns must not trip the chatgpt-oauth provider
// breaker: the pool already handles cooldowns and reset-cooldown cannot clear
// a breaker.
func TestProxyPoolCooldownDoesNotTripBreaker(t *testing.T) {
	issuer := newFakeSIWCIssuer(t)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"type":"usage_limit_reached","resets_in_seconds":1800}}`)
	}))
	defer backend.Close()

	srv := newCodexPoolTestServer(t, issuer, backend.URL, auth.PoolConfig{})
	limit := srv.store.Get().Guardrails.BreakerFailureLimit
	for i := 0; i < limit+2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gpt-test:generateContent", strings.NewReader(siwcTestBody))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("request #%d: expected 429, got %d: %s", i, rec.Code, rec.Body.String())
		}
	}
	h := srv.guard.Snapshot([]string{"chatgpt-sub"})[0]
	if h.State != router.BreakerClosed || h.ConsecutiveFailures != 0 {
		t.Fatalf("pool cooldown tripped provider breaker: %+v", h)
	}
}

// Direct unit checks of the cooldown classification helper.
func TestIsAccountPoolCooldown(t *testing.T) {
	siwcTarget := router.ResolvedTarget{Provider: config.ProviderConfig{ID: "sub", AuthType: "chatgpt-oauth"}}
	plainTarget := router.ResolvedTarget{Provider: config.ProviderConfig{ID: "oai", AuthType: "bearer"}}

	pe := &auth.PoolExhaustedError{Total: 2, EarliestResetAt: time.Now().Add(time.Minute).UnixMilli()}
	if !isAccountPoolCooldown(siwcTarget, pe) {
		t.Fatal("PoolExhaustedError on chatgpt-oauth must be a pool cooldown")
	}
	af429 := &accountUpstreamFailure{Status: http.StatusTooManyRequests, Err: io.EOF}
	if !isAccountPoolCooldown(siwcTarget, af429) {
		t.Fatal("account 429 on chatgpt-oauth must be a pool cooldown")
	}
	af500 := &accountUpstreamFailure{Status: http.StatusInternalServerError, Err: io.EOF}
	if isAccountPoolCooldown(siwcTarget, af500) {
		t.Fatal("account 500 is a real failure, not a cooldown")
	}
	if isAccountPoolCooldown(plainTarget, pe) || isAccountPoolCooldown(plainTarget, af429) {
		t.Fatal("non-chatgpt providers keep normal breaker semantics")
	}
}

// A local guardrail rejection must be distinguishable from an upstream quota
// 429: it carries a Retry-After hint and an explicit "[agy-byom local
// guardrail]" prefix in the error message.
func TestProxyLocalGuardrail429IsTagged(t *testing.T) {
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Guardrails.MaxRequestsPerMinute = 1
	cfg.Guardrails.MaxConcurrent = 1
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	srv.guard.UpdateConfig(cfg.Guardrails)

	body := `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`
	// The first request consumes the single request-per-minute slot.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/m1:generateContent", strings.NewReader(body))
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code == http.StatusTooManyRequests {
		t.Fatalf("first request should not be rate limited: %d %s", rec.Code, rec.Body.String())
	}

	// The second request trips the local guardrail.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1beta/models/m1:generateContent", strings.NewReader(body))
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 from the local guardrail, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Retry-After"); got != "5" {
		t.Fatalf("expected Retry-After 5, got %q", got)
	}
	var payload struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode error payload: %v: %s", err, rec.Body.String())
	}
	if !strings.HasPrefix(payload.Error.Message, "[agy-byom local guardrail] ") {
		t.Fatalf("expected the local guardrail prefix, got %q", payload.Error.Message)
	}
}

// ---- end-to-end outgoing tool-call normalization & output capping ----------

// geminiProxyTestServer builds a gateway with one provider/model pointed at
// the given upstream, ready for /v1beta proxy requests.
func geminiProxyTestServer(t *testing.T, api, upstreamURL string, model config.ModelConfig) *Server {
	t.Helper()
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{
		ID: "p1", Name: "P1", Enabled: true,
		API: api, BaseURL: upstreamURL, AuthType: "bearer",
		APIKey: config.NewSecret("sk-p1"),
		Models: []config.ModelConfig{model},
	}}
	cfg.Routing.FallbackEnabled = false
	cfg.Guardrails.MaxRetries = 0
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	return New(store, telemetry.NewStore(filepath.Join(dir, "data")))
}

// proxyToolRequestBody declares write_file with an explicit string Content
// and an artifact directory in the system text, asking for a tool turn.
const proxyToolRequestBody = `{
	"systemInstruction":{"parts":[{"text":"Artifact Directory Path: /home/dev/.gemini/antigravity/brain/conv-e2e\n"}]},
	"contents":[{"role":"user","parts":[{"text":"write the file"}]}],
	"tools":[{"functionDeclarations":[{
		"name":"write_file",
		"parameters":{"type":"object","properties":{
			"Path":{"type":"string"},"Content":{"type":"string"}
		}}
	}]}]
}`

// A workspace file write carrying ArtifactMetadata must reach the client
// stripped, while explicit string Content stays a string, on both the unary
// and streaming Chat Completions paths.
func TestProxyNormalizesOutgoingToolArgsOpenAI(t *testing.T) {
	toolArgs := `{"Path":"/repo/main.go","Content":"{\"a\":1}","ArtifactMetadata":{"Summary":"misplaced","UserFacing":true}}`
	unaryBody, _ := json.Marshal(map[string]any{
		"id": "c_e2e",
		"choices": []any{map[string]any{
			"finish_reason": "tool_calls",
			"message": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
				"id": "call_e2e", "type": "function",
				"function": map[string]any{"name": "write_file", "arguments": toolArgs},
			}}},
		}},
	})
	sseDelta, _ := json.Marshal(map[string]any{
		"id": "c_e2e",
		"choices": []any{map[string]any{
			"delta": map[string]any{"tool_calls": []any{map[string]any{
				"index": 0, "id": "call_e2e",
				"function": map[string]any{"name": "write_file", "arguments": toolArgs},
			}}},
		}},
	})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if stream, _ := body["stream"].(bool); stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: "+string(sseDelta)+"\n\ndata: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(unaryBody)
	}))
	defer upstream.Close()

	srv := geminiProxyTestServer(t, "openai-compatible", upstream.URL, config.ModelConfig{
		ID: "m-e2e", Alias: "m-e2e", Enabled: true, SupportsTools: true,
	})

	check := func(t *testing.T, data []byte) {
		var resp struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						FunctionCall *struct {
							ID   string         `json:"id"`
							Name string         `json:"name"`
							Args map[string]any `json:"args"`
						} `json:"functionCall"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			t.Fatalf("decode chunk: %v: %s", err, data)
		}
		for _, cand := range resp.Candidates {
			for _, p := range cand.Content.Parts {
				if p.FunctionCall == nil {
					continue
				}
				if _, has := p.FunctionCall.Args["ArtifactMetadata"]; has {
					t.Fatalf("workspace write kept ArtifactMetadata: %s", data)
				}
				if p.FunctionCall.Args["Content"] != `{"a":1}` {
					t.Fatalf("explicit string Content coerced: %s", data)
				}
				if p.FunctionCall.ID != "call_e2e" || p.FunctionCall.Args["Path"] != "/repo/main.go" {
					t.Fatalf("call identity lost: %s", data)
				}
				return
			}
		}
	}

	// Unary
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/m-e2e:generateContent", strings.NewReader(proxyToolRequestBody))
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unary proxy failed: %d %s", rec.Code, rec.Body.String())
	}
	check(t, rec.Body.Bytes())

	// Streaming (SSE): find the chunk carrying the function call.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1beta/models/m-e2e:streamGenerateContent?alt=sse", strings.NewReader(proxyToolRequestBody))
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("stream proxy failed: %d %s", rec.Code, rec.Body.String())
	}
	found := false
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		payload, ok := strings.CutPrefix(strings.TrimSpace(line), "data: ")
		if !ok || !strings.Contains(payload, `"functionCall"`) {
			continue
		}
		check(t, []byte(payload))
		found = true
	}
	if !found {
		t.Fatalf("no functionCall chunk in stream: %s", rec.Body.String())
	}
}

// An oversized parent-requested maxOutputTokens must be clamped to the
// executor model's advertised output cap before hitting the upstream.
func TestProxyClampsOversizedMaxOutputTokens(t *testing.T) {
	var gotMax float64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotMax, _ = body["max_tokens"].(float64)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"msg_cap","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`)
	}))
	defer upstream.Close()

	srv := geminiProxyTestServer(t, "anthropic-messages", upstream.URL, config.ModelConfig{
		ID: "small-exec", Alias: "small-exec", Enabled: true,
		MaxTokens: 8192, DefaultMaxOut: 4096,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/small-exec:generateContent",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"maxOutputTokens":65536}}`))
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("proxy failed: %d %s", rec.Code, rec.Body.String())
	}
	if gotMax != 8192 {
		t.Fatalf("upstream max_tokens = %v, want 8192 (model cap)", gotMax)
	}
}

// With a nearly-full context window, the estimated prompt size must shrink
// the outgoing output cap so input + output stays inside the window.
func TestProxyCapsOutputToContextHeadroom(t *testing.T) {
	var gotMax float64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotMax, _ = body["max_tokens"].(float64)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"msg_head","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`)
	}))
	defer upstream.Close()

	srv := geminiProxyTestServer(t, "anthropic-messages", upstream.URL, config.ModelConfig{
		ID: "narrow", Alias: "narrow", Enabled: true,
		ContextWindow: 8192, MaxTokens: 16384, DefaultMaxOut: 8192,
	})
	// ~24000 chars ≈ 6000 estimated input tokens; margin = max(256, 300) = 300.
	// Headroom = 8192 - 6000 - 300 = 1892, below the 8192 default.
	longText := strings.Repeat("a", 24000)
	body, _ := json.Marshal(map[string]any{
		"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": longText}}}},
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/narrow:generateContent", strings.NewReader(string(body)))
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("proxy failed: %d %s", rec.Code, rec.Body.String())
	}
	if gotMax != 1892 {
		t.Fatalf("upstream max_tokens = %v, want 1892 (context headroom)", gotMax)
	}
}

func TestProxyCompactionIgnoresExplicitEffortAndSkipsCache(t *testing.T) {
	payloads := make(chan string, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		payloads <- string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"msg","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`)
	}))
	defer upstream.Close()
	srv := geminiProxyTestServer(t, "anthropic-messages", upstream.URL, config.ModelConfig{
		ID: "compact-model", Alias: "compact-model", Enabled: true, Reasoning: true,
		ContextWindow: 100000, MaxTokens: 8192, DefaultMaxOut: 8192,
		Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", DefaultLevel: "high"},
	})
	cfg := srv.store.Get()
	cfg.Routing.BackgroundGuard = false
	cfg.Routing.CompactionEffort = "low"
	cfg.Routing.PromptCacheControl = true
	if err := srv.store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	prompt := "Your main task now is to generate a continuation summary of this session. Another agent will read ONLY this summary to continue the work. " + strings.Repeat("history ", 3000) + " 1. Outstanding User Requests 2. User Knowledge 3. Work Accomplished 4. Model Knowledge 5. Files and Code 6. Current Work and Next Steps Do not call any tools. You must respond directly with the summary without calling any tools or attempting further investigation."
	body, _ := json.Marshal(protocol.GeminiRequest{SystemInstruction: &protocol.GeminiContent{Parts: []protocol.GeminiPart{{Text: "system"}}}, Contents: []protocol.GeminiContent{{Role: "user", Parts: []protocol.GeminiPart{{Text: prompt}}}}})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1beta/models/compact-model@high:generateContent", strings.NewReader(string(body))))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	payload := <-payloads
	if !strings.Contains(payload, `"effort":"low"`) || strings.Contains(payload, "cache_control") {
		t.Fatalf("compaction did not use low effort or skip prompt cache: %s", payload[:min(len(payload), 500)])
	}
}

func TestProxyDeepSeekAnthropicThinkingLoopAndCrossModelHandoff(t *testing.T) {
	var seenPayloads []map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		seenPayloads = append(seenPayloads, body)
		msgs, _ := body["messages"].([]any)
		assistant, _ := msgs[1].(map[string]any)
		blocks, _ := assistant["content"].([]any)
		if len(blocks) == 0 {
			http.Error(w, `{"error":{"message":"missing blocks"}}`, http.StatusBadRequest)
			return
		}
		first, _ := blocks[0].(map[string]any)
		if first["type"] != "thinking" || strings.TrimSpace(fmt.Sprint(first["thinking"])) == "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"type":"error","error":{"type":"invalid_request_error","message":"The content[].thinking in the thinking mode must be passed back to the API."}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"msg_ok","content":[{"type":"text","text":"done"}],"stop_reason":"end_turn"}`)
	}))
	defer upstream.Close()

	srv := geminiProxyTestServer(t, "anthropic-messages", upstream.URL, config.ModelConfig{
		ID: "deepseek-v4.1-flash", Alias: "deepseek", Enabled: true, Reasoning: true, SupportsTools: true,
		ContextWindow: 128000, MaxTokens: 8192, DefaultMaxOut: 8192,
		Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", DefaultLevel: "high"},
	})
	reqBody, _ := json.Marshal(map[string]any{
		"tools": []any{map[string]any{"functionDeclarations": []any{map[string]any{"name": "ls", "parameters": map[string]any{"type": "object"}}}}},
		"contents": []any{
			map[string]any{"role": "user", "parts": []any{map[string]any{"text": "check repo"}}},
			map[string]any{"role": "model", "parts": []any{map[string]any{"functionCall": map[string]any{"id": "call_1", "name": "ls", "args": map[string]any{}}}}},
			map[string]any{"role": "user", "parts": []any{map[string]any{"functionResponse": map[string]any{"id": "call_1", "name": "ls", "response": map[string]any{"ok": true}}}}},
		},
	})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1beta/models/deepseek:generateContent", strings.NewReader(string(reqBody))))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s payloads=%+v", rec.Code, rec.Body.String(), seenPayloads)
	}
}

func TestProxyOpenAIPreserveReasoningOptIn(t *testing.T) {
	var seenBodies []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seenBodies = append(seenBodies, string(b))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chat_1","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer upstream.Close()

	srv := geminiProxyTestServer(t, "openai-compatible", upstream.URL,
		config.ModelConfig{ID: "strict", Alias: "strict", Enabled: true, PreserveReasoning: false},
	)
	cfg := srv.store.Get()
	cfg.Providers[0].Models = append(cfg.Providers[0].Models, config.ModelConfig{
		ID: "qwen4", Alias: "qwen4", Enabled: true, PreserveReasoning: true,
	})
	if err := srv.store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{
		"contents": []any{
			map[string]any{"role": "user", "parts": []any{map[string]any{"text": "hi"}}},
			map[string]any{"role": "model", "parts": []any{
				map[string]any{"text": "inner step", "thought": true},
				map[string]any{"text": "answer 1"},
			}},
			map[string]any{"role": "user", "parts": []any{map[string]any{"text": "follow up"}}},
		},
	})
	for _, tc := range []struct {
		alias string
		want  bool
	}{{"strict", false}, {"qwen4", true}} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1beta/models/"+tc.alias+":generateContent", strings.NewReader(string(payload))))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", tc.alias, rec.Code, rec.Body.String())
		}
		got := strings.Contains(seenBodies[len(seenBodies)-1], `"reasoning_content":"inner step"`)
		if got != tc.want {
			t.Fatalf("%s reasoning_content present=%t, want %t body=%s", tc.alias, got, tc.want, seenBodies[len(seenBodies)-1])
		}
	}
}

func TestChatToolSignaturesAfterChangingUpstream(t *testing.T) {
	const signedCall = `{"choices":[{"message":{"tool_calls":[{"id":"call","function":{"name":"read","arguments":"{}"},"extra_content":{"google":{"thought_signature":"c2ln"}}}]}}]}`
	const replay = `{"contents":[{"role":"model","parts":[{"thoughtSignature":"c2ln","functionCall":{"id":"call","name":"read"}}]},{"role":"user","parts":[{"functionResponse":{"id":"call","name":"read","response":{"value":1}}}]}]}`
	original := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if strings.Contains(string(body), `"role":"tool"`) && !strings.Contains(string(body), `"thought_signature":"c2ln"`) {
			t.Error("original upstream lost the signature on replay")
		}
		io.WriteString(w, signedCall)
	}))
	defer original.Close()
	replacement := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		} else if strings.Contains(string(body), "extra_content") {
			t.Error("replacement upstream received the previous upstream's Google extension")
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer replacement.Close()

	model := config.ModelConfig{ID: "opaque-reload", Alias: "opaque-reload", Enabled: true, SupportsTools: true}
	srv := geminiProxyTestServer(t, "openai-compatible", original.URL, model)
	post := func(body string) {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1beta/models/opaque-reload:generateContent", strings.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
	}
	post(`{"contents":[{"role":"user","parts":[{"text":"read"}]}]}`)
	post(replay)
	cfg := srv.store.Get()
	cfg.Providers[0].BaseURL = replacement.URL
	if err := srv.store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	post(replay)
}
