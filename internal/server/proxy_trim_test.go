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
	"agy-byom/internal/protocol"
	"agy-byom/internal/router"
	"agy-byom/internal/telemetry"
)

func trimProxyServer(t *testing.T, primaryURL, fallbackURL string, enableTrim bool) *Server {
	t.Helper()
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{
		{ID: "primary", Name: "primary", Enabled: true, API: "openai-compatible", BaseURL: primaryURL, AuthType: "bearer", APIKey: config.NewSecret("test"), Models: []config.ModelConfig{{ID: "primary-model", Alias: "primary-model", Enabled: true, ContextWindow: 8192, DefaultMaxOut: 8192, MaxTokens: 8192}}},
		{ID: "fallback", Name: "fallback", Enabled: true, API: "openai-compatible", BaseURL: fallbackURL, AuthType: "bearer", APIKey: config.NewSecret("test"), Models: []config.ModelConfig{{ID: "fallback-model", Alias: "fallback-model", Enabled: true, ContextWindow: 20000, DefaultMaxOut: 4096, MaxTokens: 4096}}},
	}
	cfg.Routing.DefaultModel = "primary/primary-model"
	cfg.Routing.FallbackEnabled = true
	cfg.Routing.FallbackOrder = []string{"fallback/fallback-model"}
	cfg.Guardrails.MaxRetries = 0
	cfg.Antigravity.EnableContextTrim = enableTrim
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	return New(store, telemetry.NewStore(filepath.Join(dir, "data")))
}

func TestProxyTrimsEachFallbackFromOriginalRequest(t *testing.T) {
	primaryCalls, fallbackCalls := make(chan string, 2), make(chan string, 2)
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		primaryCalls <- string(body)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer primary.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fallbackCalls <- string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"ok","choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer fallback.Close()
	srv := trimProxyServer(t, primary.URL, fallback.URL, true)
	reqBody, _ := json.Marshal(protocol.GeminiRequest{Contents: []protocol.GeminiContent{
		{Role: "user", Parts: []protocol.GeminiPart{{Text: "opening-marker:" + strings.Repeat("a", 4000)}}},
		{Role: "user", Parts: []protocol.GeminiPart{{Text: "latest-marker:" + strings.Repeat("b", 20000)}}},
	}})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1beta/models/primary-model:generateContent", strings.NewReader(string(reqBody))))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	first, second := <-primaryCalls, <-fallbackCalls
	if strings.Contains(first, "opening-marker:") || !strings.Contains(first, "latest-marker:") {
		t.Fatal("primary did not trim its oldest turn")
	}
	if !strings.Contains(second, "opening-marker:") || !strings.Contains(second, "latest-marker:") {
		t.Fatal("fallback did not receive the original history")
	}
	// Primary budget is 8192 (exceeded by 30k chars), so proxy must fall through to 20k fallback and succeed.
	oversized, _ := json.Marshal(protocol.GeminiRequest{Contents: []protocol.GeminiContent{{Role: "user", Parts: []protocol.GeminiPart{{Text: strings.Repeat("x", 30000)}}}}})
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1beta/models/primary-model:generateContent", strings.NewReader(string(oversized))))
	if rec.Code != http.StatusOK {
		t.Fatalf("oversized fallback status=%d body=%s", rec.Code, rec.Body.String())
	}
	select {
	case <-primaryCalls:
		t.Fatal("oversized request reached primary")
	default:
	}
	select {
	case <-fallbackCalls:
	default:
		t.Fatal("oversized request did not fall back to larger fallback model")
	}
}

func TestProxyTrimErrorIsNeutralAndDoesNotCallUpstream(t *testing.T) {
	called := make(chan struct{}, 1)
	srv := newBreakerProbeServer(t, func(w http.ResponseWriter, _ *http.Request, _ <-chan struct{}) {
		called <- struct{}{}
		_, _ = io.WriteString(w, `{}`)
	})
	cfg := srv.store.Get()
	cfg.Antigravity.EnableContextTrim = true
	cfg.Providers[0].Models[0].ContextWindow = 8192
	cfg.Providers[0].Models[0].DefaultMaxOut = 8192
	cfg.Providers[0].Models[0].MaxTokens = 8192
	if err := srv.store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(protocol.GeminiRequest{Contents: []protocol.GeminiContent{{Role: "user", Parts: []protocol.GeminiPart{{Text: strings.Repeat("x", 30000)}}}}})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1beta/models/"+breakerProbeTestModel+":generateContent", strings.NewReader(string(body))))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	select {
	case <-called:
		t.Fatal("upstream called for oversized request")
	default:
	}
	h := srv.guard.Snapshot([]string{"probe-prov"})[0]
	if h.State != router.BreakerHalfOpen || h.ConsecutiveFailures != cfg.Guardrails.BreakerFailureLimit {
		t.Fatalf("trim error changed breaker: %+v", h)
	}
	if !srv.guard.AllowProvider("probe-prov") {
		t.Fatal("trim error did not release half-open probe")
	}
	srv.guard.RecordNeutral("probe-prov")
}

func TestProxyDefaultSkipsContextTrim(t *testing.T) {
	calls := make(chan string, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls <- string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"ok","choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer upstream.Close()
	srv := trimProxyServer(t, upstream.URL, upstream.URL, false)
	body, _ := json.Marshal(protocol.GeminiRequest{Contents: []protocol.GeminiContent{
		{Role: "user", Parts: []protocol.GeminiPart{{Text: "opening:" + strings.Repeat("a", 4000)}}},
		{Role: "user", Parts: []protocol.GeminiPart{{Text: "latest:" + strings.Repeat("b", 30000)}}},
	}})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1beta/models/primary-model:generateContent", strings.NewReader(string(body))))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if payload := <-calls; !strings.Contains(payload, "opening:") || !strings.Contains(payload, "latest:") {
		t.Fatal("default disabled trimming removed history")
	}
}
