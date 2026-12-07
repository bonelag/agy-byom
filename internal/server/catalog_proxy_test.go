package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/telemetry"
)

func newCatalogProxyUpstream(t *testing.T, name string, called *[]string, modelIDs *[]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode %s upstream request: %v", name, err)
		}
		*called = append(*called, name)
		if model, _ := body["model"].(string); model != "" {
			*modelIDs = append(*modelIDs, model)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c1","choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
	}))
}

func newCatalogProxyServer(t *testing.T, cfg config.Config) *httptest.Server {
	t.Helper()
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	server := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	ts := httptest.NewServer(server.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func TestCatalogPrefixCollisionRoutesToExactProviderOverHTTP(t *testing.T) {
	var called, modelIDs []string
	first := newCatalogProxyUpstream(t, "first", &called, &modelIDs)
	defer first.Close()
	other := newCatalogProxyUpstream(t, "other", &called, &modelIDs)
	defer other.Close()

	cfg := config.DefaultConfig()
	cfg.Antigravity.ModelPrefix = "other/"
	cfg.Routing.FallbackEnabled = false
	cfg.Guardrails.MaxRetries = 0
	cfg.Providers = []config.ProviderConfig{
		{ID: "first", Name: "First", Enabled: true, API: "openai-compatible", BaseURL: first.URL, AuthType: "bearer", APIKey: config.NewSecret("first-key"), Models: []config.ModelConfig{{ID: "other/foo", Alias: "first-foo", Name: "First Foo", Enabled: true}}},
		{ID: "other", Name: "Other", Enabled: true, API: "openai-compatible", BaseURL: other.URL, AuthType: "bearer", APIKey: config.NewSecret("other-key"), Models: []config.ModelConfig{{ID: "foo", Alias: "other-foo", Name: "Other Foo", Enabled: true}}},
	}
	catalog := map[string]any{"models": map[string]any{}}
	InjectBYOMModelsIntoCatalog(catalog, cfg)
	entry := catalog["models"].(map[string]any)["byom/first-foo"].(map[string]any)
	model := strings.TrimPrefix(entry["modelUrl"].(string), "gemini-api://")

	ts := newCatalogProxyServer(t, cfg)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/"+model+":generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
	ts.Config.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("proxy status=%d body=%s modelURL=%q", rec.Code, rec.Body.String(), model)
	}
	if len(called) != 1 || called[0] != "first" || len(modelIDs) != 1 || modelIDs[0] != "other/foo" {
		t.Fatalf("catalog URL %q reached providers=%v models=%v; want first/other/foo", model, called, modelIDs)
	}
}

func TestCatalogURLSpecialModelIDsRoundTripOverHTTP(t *testing.T) {
	cases := []struct {
		name           string
		modelID        string
		alias          string
		precedingID    string
		precedingAlias string
	}{
		{name: "hash with safe alias", modelID: "foo#bar", alias: "safe-hash"},
		{name: "hash without alias", modelID: "foo#bar"},
		{name: "query with colliding alias", modelID: "foo?bar", alias: "shared-ref", precedingID: "shared-ref", precedingAlias: "collision-other"},
		{name: "hash with unsafe alias", modelID: "foo#bar", alias: "bad#alias"},
		{name: "literal percent escape with colliding alias", modelID: "foo%23bar", alias: "pct-ref", precedingID: "pct-ref", precedingAlias: "pct-other"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotModel, gotEffort string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode Responses request: %v", err)
				}
				gotModel, _ = body["model"].(string)
				if reasoning, ok := body["reasoning"].(map[string]any); ok {
					gotEffort, _ = reasoning["effort"].(string)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`)
			}))
			defer upstream.Close()

			models := make([]config.ModelConfig, 0, 2)
			if tc.precedingID != "" {
				models = append(models, config.ModelConfig{ID: tc.precedingID, Alias: tc.precedingAlias, Name: "Alias target", Enabled: true})
			}
			models = append(models, config.ModelConfig{
				ID: tc.modelID, Alias: tc.alias, Name: "Special model", Enabled: true, Reasoning: true,
				Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", DefaultLevel: "ultra", Efforts: []string{"ultra"}},
			})
			cfg := config.DefaultConfig()
			cfg.Routing.FallbackEnabled = false
			cfg.Guardrails.MaxRetries = 0
			cfg.Providers = []config.ProviderConfig{{
				ID: "p", Name: "Provider", Enabled: true, API: "openai-responses", BaseURL: upstream.URL,
				AuthType: "bearer", APIKey: config.NewSecret("test-key"), Models: models,
			}}
			dir := t.TempDir()
			store, err := config.NewStore(filepath.Join(dir, "config.json"))
			if err != nil {
				t.Fatalf("NewStore: %v", err)
			}
			if err := store.Save(cfg); err != nil {
				t.Fatalf("Save: %v", err)
			}
			persisted := store.Get()
			srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
			ts := httptest.NewServer(srv.Handler())
			defer ts.Close()

			catalog := map[string]any{"models": map[string]any{}}
			InjectBYOMModelsIntoCatalog(catalog, persisted)
			var modelURL string
			for _, raw := range catalog["models"].(map[string]any) {
				entry, ok := raw.(map[string]any)
				if ok && entry["displayName"] == "Special model" {
					modelURL, _ = entry["modelUrl"].(string)
					break
				}
			}
			if modelURL == "" {
				t.Fatal("special model missing from catalog")
			}
			modelRef := strings.TrimPrefix(modelURL, "gemini-api://")
			resp, err := http.Post(ts.URL+"/v1beta/models/"+modelRef+":generateContent", "application/json", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
			if err != nil {
				t.Fatalf("proxy request for model URL %q: %v", modelURL, err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("proxy status=%d body=%s modelURL=%q", resp.StatusCode, body, modelURL)
			}
			if gotModel != tc.modelID || gotEffort != "ultra" {
				t.Fatalf("catalog URL %q reached model=%q effort=%q; want %q at ultra", modelURL, gotModel, gotEffort, tc.modelID)
			}
		})
	}
}

func TestModelsProviderRefWithUltraEffortRoutesOverHTTP(t *testing.T) {
	var called []string
	var gotModel, gotEffort string
	firstModelIDs := []string{}
	first := newCatalogProxyUpstream(t, "first", &called, &firstModelIDs)
	defer first.Close()
	models := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode Responses request: %v", err)
		}
		called = append(called, "models")
		gotModel, _ = body["model"].(string)
		if reasoning, ok := body["reasoning"].(map[string]any); ok {
			gotEffort, _ = reasoning["effort"].(string)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`)
	}))
	defer models.Close()

	cfg := config.DefaultConfig()
	cfg.Antigravity.ModelPrefix = "models/"
	cfg.Routing.FallbackEnabled = false
	cfg.Guardrails.MaxRetries = 0
	cfg.Providers = []config.ProviderConfig{
		{ID: "first", Name: "First", Enabled: true, API: "openai-compatible", BaseURL: first.URL, AuthType: "bearer", APIKey: config.NewSecret("first-key"), Models: []config.ModelConfig{{ID: "foo", Alias: "first-foo", Name: "First Foo", Enabled: true}}},
		{ID: "models", Name: "Models", Enabled: true, API: "openai-responses", BaseURL: models.URL, AuthType: "bearer", APIKey: config.NewSecret("models-key"), Models: []config.ModelConfig{{
			ID: "foo", Alias: "models-foo", Name: "Models Foo", Enabled: true, Reasoning: true,
			Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", Efforts: []string{"low", "high", "ultra"}},
		}}},
	}
	ts := newCatalogProxyServer(t, cfg)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/models/foo@ultra:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
	ts.Config.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("proxy status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(called) != 1 || called[0] != "models" || gotModel != "foo" || gotEffort != "ultra" {
		t.Fatalf("models/foo@ultra reached providers=%v model=%q effort=%q; want models/foo at ultra", called, gotModel, gotEffort)
	}
}

func TestGoogleModelsAliasHTTPRoutesWithModelsProviderPresent(t *testing.T) {
	var called, modelIDs []string
	models := newCatalogProxyUpstream(t, "models", &called, &modelIDs)
	defer models.Close()
	google := newCatalogProxyUpstream(t, "google", &called, &modelIDs)
	defer google.Close()

	cfg := config.DefaultConfig()
	cfg.Antigravity.ModelPrefix = "models/"
	cfg.Routing.FallbackEnabled = false
	cfg.Guardrails.MaxRetries = 0
	cfg.Providers = []config.ProviderConfig{
		{ID: "models", Name: "Models", Enabled: true, API: "openai-compatible", BaseURL: models.URL, AuthType: "bearer", APIKey: config.NewSecret("models-key"), Models: []config.ModelConfig{{ID: "foo", Alias: "models-foo", Name: "Foo", Enabled: true}}},
		{ID: "google", Name: "Google AI Studio", Enabled: true, API: "openai-compatible", BaseURL: google.URL, AuthType: "bearer", APIKey: config.NewSecret("google-key"), Models: []config.ModelConfig{{ID: "models/gemini-flash", Alias: "gemini-flash", Name: "Gemini Flash", Enabled: true}}},
	}
	ts := newCatalogProxyServer(t, cfg)
	for _, model := range []string{"models/gemini-flash", "gemini-flash"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1beta/models/"+model+":generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
		ts.Config.Handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("Google model %q proxy status=%d body=%s", model, rec.Code, rec.Body.String())
		}
	}
	if len(called) != 2 || called[0] != "google" || called[1] != "google" || len(modelIDs) != 2 || modelIDs[0] != "models/gemini-flash" || modelIDs[1] != "models/gemini-flash" {
		t.Fatalf("Google IDs routed to providers=%v models=%v; want Google twice", called, modelIDs)
	}
}
