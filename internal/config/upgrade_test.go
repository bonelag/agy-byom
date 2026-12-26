package config

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompactionAndPricingValidation(t *testing.T) {
	cases := []struct {
		name    string
		model   string
		routing string
	}{
		{name: "invalid model effort", model: `{"id":"m","compactionEffort":"invalid"}`},
		{name: "negative price", model: `{"id":"m","pricing":{"inputPerM":-1}}`},
		{name: "negative cache create price", model: `{"id":"m","pricing":{"cacheCreatePerM":-0.5}}`},
		{name: "invalid routing effort", model: `{"id":"m"}`, routing: `,"routing":{"compactionEffort":"invalid"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			raw := `{"providers":[{"id":"local","api":"openai-compatible","auth":"none","baseUrl":"http://127.0.0.1:1234/v1","models":[` + tc.model + `]}]` + tc.routing + `}`
			if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
				t.Fatal(err)
			}
			if err := ValidateConfig(&cfg); err == nil {
				t.Fatal("expected invalid configuration to be rejected")
			}
		})
	}
}

func TestDefaultPresetModalities(t *testing.T) {
	presets := ProviderPresets()
	for _, tc := range []struct {
		name  string
		image bool
	}{
		{"anthropic", true}, {"openai", true}, {"openai-responses", true}, {"openrouter", true}, {"aimlapi", true}, {"undersky", true}, {"gemini", true}, {"kimi", true}, {"chatgpt", true}, {"kiro", true},
		{"deepseek", false}, {"groq", false}, {"together", false}, {"fireworks", false}, {"qwen", false}, {"zai", false}, {"ollama", false}, {"lmstudio", false}, {"vllm", false}, {"llamacpp", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			models := presets[tc.name].DefaultModels
			if len(models) != 1 || !models[0].SupportsMedia("text") || models[0].SupportsMedia("image") != tc.image {
				t.Fatalf("unexpected default modalities: %+v", models)
			}
		})
	}
}

func TestWorkersAIPresetExpandsAccountID(t *testing.T) {
	for _, tc := range []struct {
		name    string
		enabled bool
		account string
		wantErr bool
	}{
		{name: "valid account", enabled: true, account: "account123"},
		{name: "disabled draft allows empty account", enabled: false},
		{name: "enabled missing account", enabled: true, wantErr: true},
		{name: "path injection", enabled: false, account: "a/../../other", wantErr: true},
		{name: "query injection", enabled: true, account: "a?token=x", wantErr: true},
		{name: "escaped separator", enabled: true, account: "a%2fb", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			wantBase := "https://api.cloudflare.com/client/v4/accounts/{accountId}/ai/v1"
			cfg.Providers = []ProviderConfig{{ID: "workers-ai", Enabled: tc.enabled, API: "openai-compatible", AuthType: "none", BaseURL: wantBase, AccountID: tc.account}}
			err := ValidateConfig(&cfg)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateConfig error = %v, wantErr %v", err, tc.wantErr)
			}
			if !tc.wantErr && cfg.Providers[0].BaseURL != wantBase {
				t.Fatalf("template mutated: %q, want %q", cfg.Providers[0].BaseURL, wantBase)
			}
		})
	}
}

func TestCanonicalURLOrigin(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		same bool
	}{
		{"HTTPS://EXAMPLE.COM/path", "https://example.com:443/other", true},
		{"http://[::1]/v1", "http://[::1]:80/other", true},
		{"http://example.com", "http://example.com:81", false},
		{"https://example.com", "http://example.com", false},
		{"https://user@example.com", "https://example.com", false},
		{"https://example.com:", "https://example.com", false},
		{"https://example.com:99999", "https://example.com:99999", false},
		{"not-a-url", "not-a-url", false},
	} {
		if got := SameBaseURLOrigin(tc.a, tc.b); got != tc.same {
			t.Errorf("SameBaseURLOrigin(%q, %q) = %v", tc.a, tc.b, got)
		}
	}
}

func TestResolveProviderCredentialEdgeCases(t *testing.T) {
	saved := ProviderConfig{ID: "p", BaseURL: "https://api.example.com/v1", AuthType: "bearer", APIKey: NewSecret("fake-api-secret"), CustomHeaders: map[string]string{"X-Secret": "fake-header-secret"}}
	t.Run("new provider rejects masked key", func(t *testing.T) {
		p := ProviderConfig{ID: "new", BaseURL: "https://api.example.com", APIKey: NewSecret("[REDACTED]")}
		if err := ResolveProviderCredentials(&p, nil, true); err == nil {
			t.Fatal("accepted masked key")
		}
	})
	t.Run("new provider rejects masked header", func(t *testing.T) {
		p := ProviderConfig{ID: "new", BaseURL: "https://api.example.com", CustomHeaders: map[string]string{"X-Secret": "[REDACTED]"}}
		if err := ResolveProviderCredentials(&p, nil, true); err == nil {
			t.Fatal("accepted masked header")
		}
	})
	t.Run("case-insensitive same-origin header", func(t *testing.T) {
		p := ProviderConfig{ID: "p", BaseURL: "https://API.EXAMPLE.COM:443/other", CustomHeaders: map[string]string{"x-secret": ""}}
		if err := ResolveProviderCredentials(&p, &saved, true); err != nil {
			t.Fatal(err)
		}
		if p.APIKey.Expose() != "fake-api-secret" || p.CustomHeaders["x-secret"] != "fake-header-secret" {
			t.Fatal("same-origin credentials lost")
		}
	})
	t.Run("case-insensitive changed-origin header", func(t *testing.T) {
		p := ProviderConfig{ID: "p", BaseURL: "https://other.example.com", APIKey: NewSecret("new-key"), CustomHeaders: map[string]string{"x-secret": ""}}
		if err := ResolveProviderCredentials(&p, &saved, true); err == nil {
			t.Fatal("accepted empty previous header on changed origin")
		}
	})
	t.Run("auth none does not inherit", func(t *testing.T) {
		p := ProviderConfig{ID: "p", BaseURL: "https://other.example.com", AuthType: "none"}
		if err := ResolveProviderCredentials(&p, &saved, true); err != nil {
			t.Fatal(err)
		}
		if !p.APIKey.IsEmpty() || len(p.CustomHeaders) != 0 {
			t.Fatal("inherited credentials across origins")
		}
	})
}

func TestUpdateFromAPIBindsCredentialsToOrigin(t *testing.T) {
	a := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer a.Close()
	b := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer b.Close()

	newStore := func(t *testing.T) *Store {
		t.Helper()
		store, err := NewStore(filepath.Join(t.TempDir(), "config.json"))
		if err != nil {
			t.Fatal(err)
		}
		cfg := store.Get()
		cfg.Providers = []ProviderConfig{{ID: "p", Enabled: true, API: "openai-compatible", AuthType: "bearer", BaseURL: a.URL + "/v1", APIKey: NewSecret("fake-api-secret"), CustomHeaders: map[string]string{"X-Test-Secret": "fake-header-secret"}}}
		if err := store.Save(cfg); err != nil {
			t.Fatal(err)
		}
		return store
	}
	for _, tc := range []struct{ name, key, header string }{
		{"masked key", "fake••••cret", "fresh-header"},
		{"empty key", "", "fresh-header"},
		{"masked header", "fresh-key", "fake••••cret"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newStore(t)
			incoming := store.Get()
			p := &incoming.Providers[0]
			p.BaseURL, p.APIKey, p.CustomHeaders["X-Test-Secret"] = b.URL+"/v1", NewSecret(tc.key), tc.header
			if _, err := store.UpdateFromAPI(incoming); err == nil {
				t.Fatal("expected origin change with placeholder to fail")
			}
			if got := store.Get().Providers[0]; got.BaseURL != a.URL+"/v1" || got.APIKey.Expose() != "fake-api-secret" {
				t.Fatal("failed update modified saved provider")
			}
		})
	}
	t.Run("clear header on origin change without requireKeyOnChange", func(t *testing.T) {
		store := newStore(t)
		incoming := store.Get()
		p := &incoming.Providers[0]
		p.BaseURL, p.APIKey, p.CustomHeaders["X-Test-Secret"] = b.URL+"/v1", NewSecret("fresh-key"), ""
		updated, err := store.UpdateFromAPI(incoming)
		if err != nil {
			t.Fatalf("clearing old header on origin change failed: %v", err)
		}
		if updated.Providers[0].CustomHeaders["X-Test-Secret"] != "" {
			t.Fatalf("header was not cleared: %q", updated.Providers[0].CustomHeaders["X-Test-Secret"])
		}
	})
	t.Run("same origin path", func(t *testing.T) {
		store := newStore(t)
		incoming := store.Get()
		p := &incoming.Providers[0]
		p.BaseURL, p.APIKey, p.CustomHeaders["X-Test-Secret"] = a.URL+"/different", NewSecret("[REDACTED]"), ""
		updated, err := store.UpdateFromAPI(incoming)
		if err != nil {
			t.Fatal(err)
		}
		if updated.Providers[0].APIKey.Expose() != "fake-api-secret" || updated.Providers[0].CustomHeaders["X-Test-Secret"] != "fake-header-secret" {
			t.Fatal("same-origin credentials not preserved")
		}
	})
	t.Run("disabled provider does not retain key", func(t *testing.T) {
		store := newStore(t)
		incoming := store.Get()
		p := &incoming.Providers[0]
		p.Enabled, p.BaseURL, p.APIKey, p.CustomHeaders = false, b.URL+"/v1", NewSecret(""), nil
		updated, err := store.UpdateFromAPI(incoming)
		if err != nil {
			t.Fatal(err)
		}
		if !updated.Providers[0].APIKey.IsEmpty() {
			t.Fatal("disabled changed-origin provider inherited saved key")
		}
	})
	t.Run("new masked header", func(t *testing.T) {
		store := newStore(t)
		incoming := store.Get()
		incoming.Providers[0].CustomHeaders["X-New"] = "[REDACTED]"
		if _, err := store.UpdateFromAPI(incoming); err == nil {
			t.Fatal("new masked header accepted")
		}
	})
}

func TestModelOptionsPersistAndSnapshotsDoNotSharePricing(t *testing.T) {
	cfg := DefaultConfig()
	raw := `{"providers":[{"id":"local","enabled":true,"api":"openai-compatible","auth":"none","baseUrl":"http://127.0.0.1:1234/v1","models":[{"id":"m","enabled":true,"compactionEffort":"low","systemPrompt":"extra","pricing":{"inputPerM":3,"outputPerM":7,"cacheReadPerM":0.3}}]}],"routing":{"compactionEffort":"none"},"antigravity":{"enableContextTrim":true}}`
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	store, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	copy := store.Get()
	if err := json.Unmarshal([]byte(`{"pricing":{"inputPerM":999}}`), &copy.Providers[0].Models[0]); err != nil {
		t.Fatal(err)
	}
	loaded, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]Config{"snapshot": store.Get(), "reloaded": loaded.Get()} {
		wire, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{`"compactionEffort":"low"`, `"systemPrompt":"extra"`, `"inputPerM":3`, `"enableContextTrim":true`} {
			if !strings.Contains(string(wire), want) {
				t.Errorf("%s did not preserve %s: %s", name, want, wire)
			}
		}
	}
}
