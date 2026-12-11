package server

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
	"agy-byom/internal/telemetry"
)

func TestProxyEstimatedCost(t *testing.T) {
	for _, tc := range []struct {
		name    string
		pricing *config.ModelPricingConfig
		status  int
		want    float64
	}{
		{"configured pricing", &config.ModelPricingConfig{InputPerM: 2, OutputPerM: 4, CacheReadPerM: 0.5, CacheCreatePerM: 2.5}, 200, 0.0018},
		{"input only", &config.ModelPricingConfig{InputPerM: 2}, 200, 0.0012},
		{"output only", &config.ModelPricingConfig{OutputPerM: 4}, 200, 0.0004},
		{"cache read only", &config.ModelPricingConfig{CacheReadPerM: 0.5}, 200, 0.0002},
		{"without pricing", nil, 200, 0},
		{"failed upstream", &config.ModelPricingConfig{InputPerM: 2, OutputPerM: 4, CacheReadPerM: 0.5}, 400, 0},
		{"overflow", &config.ModelPricingConfig{InputPerM: 1e308}, 200, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.status != 200 {
					http.Error(w, "upstream error", tc.status)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"ok","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":100,"prompt_tokens_details":{"cached_tokens":400}}}`)
			}))
			defer upstream.Close()
			dir := t.TempDir()
			store, err := config.NewStore(filepath.Join(dir, "config.json"))
			if err != nil {
				t.Fatal(err)
			}
			cfg := store.Get()
			cfg.Providers = []config.ProviderConfig{{ID: "p", Name: "P", Enabled: true, API: "openai-compatible", BaseURL: upstream.URL, AuthType: "none", Models: []config.ModelConfig{{ID: "m", Alias: "m", Enabled: true, Pricing: tc.pricing}}}}
			cfg.Routing.FallbackEnabled = false
			cfg.Guardrails.MaxRetries = 0
			if err := store.Save(cfg); err != nil {
				t.Fatal(err)
			}
			metrics := telemetry.NewStore(filepath.Join(dir, "data"))
			srv := New(store, metrics)
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1beta/models/m:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)))
			if (rec.Code < 400) != (tc.status < 400) {
				t.Fatalf("proxy status=%d body=%s", rec.Code, rec.Body.String())
			}
			sum := metrics.Summary(1)
			if len(sum.RecentRequests) != 1 {
				t.Fatalf("requests=%d", len(sum.RecentRequests))
			}
			data, err := json.Marshal(sum.RecentRequests[0])
			if err != nil {
				t.Fatal(err)
			}
			var event struct {
				Cost *float64 `json:"estimatedCostUsd"`
			}
			if err := json.Unmarshal(data, &event); err != nil {
				t.Fatal(err)
			}
			if event.Cost == nil {
				t.Fatalf("missing estimate in %s", data)
			}
			if math.Abs(*event.Cost-tc.want) > 1e-12 {
				t.Fatalf("cost=%v want=%v", *event.Cost, tc.want)
			}
		})
	}
	// Verify CacheCreationToken pricing via estimatedCostUSD helper.
	got := estimatedCostUSD(&config.ModelPricingConfig{InputPerM: 3, OutputPerM: 15, CacheReadPerM: 0.3, CacheCreatePerM: 3.75}, protocol.UsageSnapshot{
		InputTokens:        100,
		OutputTokens:       50,
		CacheReadTokens:    100,
		CacheCreationToken: 120,
	})
	if math.Abs(got-0.00153) > 1e-12 {
		t.Fatalf("cacheCreate cost=%v want 0.00153", got)
	}
}

func TestEstimatedCostWithPartialPricing(t *testing.T) {
	usage := protocol.UsageSnapshot{InputTokens: 100, OutputTokens: 50, CacheReadTokens: 100, CacheCreationToken: 120}
	for _, tc := range []struct {
		name    string
		pricing config.ModelPricingConfig
		want    float64
	}{
		{"input only", config.ModelPricingConfig{InputPerM: 3}, 0.0003},
		{"output only", config.ModelPricingConfig{OutputPerM: 15}, 0.00075},
		{"cache read only", config.ModelPricingConfig{CacheReadPerM: 0.3}, 0.00003},
		{"cache create only", config.ModelPricingConfig{CacheCreatePerM: 3.75}, 0.00045},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := estimatedCostUSD(&tc.pricing, usage); math.Abs(got-tc.want) > 1e-12 {
				t.Fatalf("cost=%v want=%v", got, tc.want)
			}
		})
	}
}

func TestProxyExpandsAccountIDWithoutMutatingConfig(t *testing.T) {
	var hitPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"ok","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer upstream.Close()
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := store.Get()
	tplURL := upstream.URL + "/accounts/{accountId}/ai/v1"
	cfg.Providers = []config.ProviderConfig{{
		ID: "workers-ai", Enabled: true, API: "openai-compatible", BaseURL: tplURL, AuthType: "none", AccountID: "acct-99",
		Models: []config.ModelConfig{{ID: "llama", Alias: "llama", Enabled: true}},
	}}
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1beta/models/llama:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)))
	if rec.Code != http.StatusOK || hitPath != "/accounts/acct-99/ai/v1/chat/completions" {
		t.Fatalf("status=%d hitPath=%q body=%s", rec.Code, hitPath, rec.Body.String())
	}
	if got := store.Get().Providers[0].BaseURL; got != tplURL {
		t.Fatalf("stored BaseURL mutated to %q, want %q", got, tplURL)
	}
}
