package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/telemetry"
)

func TestPresetsEndpointListsExistingAndNewProviders(t *testing.T) {
	store, err := config.NewStore(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := New(store, telemetry.NewStore(""))
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/presets", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET presets status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Presets map[string]struct {
			BaseURL           string `json:"baseUrl"`
			RequiresAccountID bool   `json:"requiresAccountId"`
		} `json:"presets"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if got := out.Presets["nvidia"].BaseURL; got != "https://integrate.api.nvidia.com/v1" {
		t.Fatalf("NVIDIA base URL = %q", got)
	}
	if !out.Presets["workers-ai"].RequiresAccountID {
		t.Fatal("Workers AI must require an account ID")
	}
	if got := out.Presets["qwen"].BaseURL; got == "" {
		t.Fatal("existing Qwen preset missing")
	}
}

func TestResolveActionProviderExpandsWorkersAccountID(t *testing.T) {
	cfg := config.DefaultConfig()
	req := providerActionReq{ProviderID: "workers-ai", API: "openai-compatible", AuthType: "bearer", BaseURL: "https://api.cloudflare.com/client/v4/accounts/{accountId}/ai/v1", AccountID: "account123"}
	prov, _, err := resolveActionProvider(cfg, req)
	if err != nil || prov.BaseURL != "https://api.cloudflare.com/client/v4/accounts/account123/ai/v1" {
		t.Fatalf("resolve Workers AI: baseURL=%q error=%v", prov.BaseURL, err)
	}
	req.AccountID = "a/../other"
	if _, _, err := resolveActionProvider(cfg, req); err == nil {
		t.Fatal("expected invalid account ID to be rejected")
	}
}

func TestProviderActionsBindCredentialsToOrigin(t *testing.T) {
	var requestsA, requestsB atomic.Int32
	var badCredentials atomic.Bool
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestsA.Add(1)
		if r.Header.Get("Authorization") != "Bearer fake-api-secret" || r.Header.Get("X-Test-Secret") != "fake-header-secret" {
			badCredentials.Store(true)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"id":"m"}],"id":"response","choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer a.Close()
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestsB.Add(1)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer b.Close()
	store, err := config.NewStore(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{ID: "p", Enabled: true, API: "openai-compatible", AuthType: "bearer", BaseURL: a.URL + "/v1", APIKey: config.NewSecret("fake-api-secret"), CustomHeaders: map[string]string{"X-Test-Secret": "fake-header-secret"}, Models: []config.ModelConfig{{ID: "m", Enabled: true}}}}
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	srv := New(store, telemetry.NewStore(""))
	post := func(t *testing.T, path, base, key, header string) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(map[string]any{"providerId": "p", "modelId": "m", "baseUrl": base, "api": "openai-compatible", "auth": "bearer", "apiKey": key, "customHeaders": map[string]string{"X-Test-Secret": header}})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
		req.Host = "127.0.0.1:24180"
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}
	for _, endpoint := range []string{"/api/v1/providers/models", "/api/v1/providers/test", "/api/v1/providers/test-tools"} {
		t.Run(endpoint, func(t *testing.T) {
			for _, tc := range []struct{ name, key, header string }{
				{"masked key", "fake••••cret", "fresh-header"}, {"empty key", "", "fresh-header"},
				{"masked header", "fresh-key", "fake••••cret"}, {"empty header", "fresh-key", ""},
			} {
				t.Run(tc.name, func(t *testing.T) {
					rec := post(t, endpoint, b.URL+"/v1", tc.key, tc.header)
					if rec.Code != http.StatusBadRequest {
						t.Errorf("changed origin status = %d, want 400", rec.Code)
					}
				})
			}
			before := requestsA.Load()
			rec := post(t, endpoint, a.URL+"/changed", "[REDACTED]", "")
			if rec.Code == http.StatusBadRequest || requestsA.Load() <= before || badCredentials.Load() {
				t.Error("same-origin request failed to preserve credentials")
			}
		})
	}
	if requestsB.Load() != 0 {
		t.Errorf("changed origin received %d requests", requestsB.Load())
	}
}

func TestDefaultLocalRuntimesIncludeAdditionalKnownPorts(t *testing.T) {
	found := map[string]bool{}
	for _, candidate := range defaultLocalRuntimes {
		found[candidate.BaseURL] = true
	}
	for _, want := range []string{
		"http://127.0.0.1:5000/v1", "http://127.0.0.1:5001/v1",
		"http://127.0.0.1:8081/v1", "http://127.0.0.1:4000/v1", "http://127.0.0.1:2242/v1",
	} {
		if !found[want] {
			t.Errorf("missing local runtime endpoint %q", want)
		}
	}
}
