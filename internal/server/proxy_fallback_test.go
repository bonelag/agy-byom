package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
	"agy-byom/internal/router"
	"agy-byom/internal/telemetry"
)

// newFallbackTestServer builds a gateway over the given providers with an
// explicit fallback order and no upstream retries.
func newFallbackTestServer(t *testing.T, providers []config.ProviderConfig, fallbackOrder []string) *Server {
	t.Helper()
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = providers
	cfg.Routing.FallbackEnabled = true
	cfg.Routing.FallbackOrder = fallbackOrder
	cfg.Guardrails.MaxRetries = 0
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	return New(store, telemetry.NewStore(filepath.Join(dir, "data")))
}

func openAICompatProvider(id, model, baseURL string) config.ProviderConfig {
	return config.ProviderConfig{
		ID:       id,
		Name:     id,
		Enabled:  true,
		API:      "openai-compatible",
		BaseURL:  baseURL,
		AuthType: "bearer",
		APIKey:   config.NewSecret("sk-" + id),
		Models: []config.ModelConfig{{
			ID:            model,
			Alias:         model,
			Name:          model,
			Enabled:       true,
			Inputs:        []string{"text"},
			SupportsTools: true,
			ContextWindow: 100000,
			MaxTokens:     4096,
		}},
	}
}

func tripBreaker(t *testing.T, srv *Server, providerID string) {
	t.Helper()
	limit := srv.store.Get().Guardrails.BreakerFailureLimit
	for range limit {
		srv.guard.RecordFailure(providerID, "503 upstream")
	}
	if h := srv.guard.Snapshot([]string{providerID})[0]; h.State != router.BreakerOpen {
		t.Fatalf("expected breaker open for %s, got %s", providerID, h.State)
	}
}

func postGenerate(t *testing.T, srv *Server, model, action string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/"+model+":"+action,
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"ping"}]}]}`))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

// H3 regression: a fallback whose breaker is open must be skipped without an
// upstream call or a recorded failure; the next healthy fallback serves the
// request and the skip is visible in the telemetry route reason.
func TestFallbackSkipsOpenBreakerProvider(t *testing.T) {
	var callsA, callsB, callsC atomic.Int64
	mockA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callsA.Add(1)
		http.Error(w, "must not be called", http.StatusInternalServerError)
	}))
	defer mockA.Close()
	mockB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callsB.Add(1)
		http.Error(w, `{"error":"boom"}`, http.StatusInternalServerError)
	}))
	defer mockB.Close()
	mockC := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callsC.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c1","choices":[{"index":0,"message":{"role":"assistant","content":"from-c"}}]}`)
	}))
	defer mockC.Close()

	srv := newFallbackTestServer(t, []config.ProviderConfig{
		openAICompatProvider("a", "m-a", mockA.URL),
		openAICompatProvider("b", "m-b", mockB.URL),
		openAICompatProvider("c", "m-c", mockC.URL),
	}, []string{"a/m-a", "c/m-c"})
	tripBreaker(t, srv, "a")
	limit := srv.store.Get().Guardrails.BreakerFailureLimit

	rec := postGenerate(t, srv, "m-b", "generateContent")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected fallback success, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "from-c") || rec.Header().Get("X-BYOM-Provider") != "c" {
		t.Fatalf("expected provider c to serve, got headers=%v body=%s", rec.Header(), rec.Body.String())
	}
	if callsA.Load() != 0 {
		t.Fatalf("open-breaker provider a must not be called, got %d calls", callsA.Load())
	}
	if callsB.Load() != 1 || callsC.Load() != 1 {
		t.Fatalf("expected one call each to b and c, got b=%d c=%d", callsB.Load(), callsC.Load())
	}
	h := srv.guard.Snapshot([]string{"a"})[0]
	if h.State != router.BreakerOpen || h.ConsecutiveFailures != limit {
		t.Fatalf("skipped target must not change breaker state: %+v", h)
	}

	// The skip is visible on the successful attempt's route reason, and no
	// telemetry event exists for the skipped provider.
	var sawSkipNote bool
	for _, ev := range srv.telemetry.Summary(10).RecentRequests {
		if ev.ProviderID == "a" {
			t.Fatalf("skipped provider must not produce a telemetry attempt: %+v", ev)
		}
		if ev.ProviderID == "c" && ev.StatusCode == http.StatusOK &&
			strings.Contains(ev.RouteReason, "breaker-skipped: a/m-a") {
			sawSkipNote = true
		}
	}
	if !sawSkipNote {
		t.Fatalf("expected breaker-skipped note on provider c route reason, got %+v", srv.telemetry.Summary(10).RecentRequests)
	}
}

// Router behaviour unchanged: the primary is still tried when its own breaker
// is open and no healthy fallback exists (single provider, and all-open case).
func TestPrimaryStillTriedWhenOwnBreakerOpen(t *testing.T) {
	var callsB atomic.Int64
	mockB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callsB.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"b1","choices":[{"index":0,"message":{"role":"assistant","content":"from-b"}}]}`)
	}))
	defer mockB.Close()

	t.Run("single provider", func(t *testing.T) {
		callsB.Store(0)
		srv := newFallbackTestServer(t, []config.ProviderConfig{
			openAICompatProvider("b", "m-b", mockB.URL),
		}, nil)
		tripBreaker(t, srv, "b")

		rec := postGenerate(t, srv, "m-b", "generateContent")
		if rec.Code != http.StatusOK || callsB.Load() != 1 {
			t.Fatalf("primary must still be tried with its breaker open: code=%d calls=%d body=%s", rec.Code, callsB.Load(), rec.Body.String())
		}
	})

	t.Run("all providers open", func(t *testing.T) {
		callsB.Store(0)
		var callsA atomic.Int64
		mockA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			callsA.Add(1)
			http.Error(w, "must not be called", http.StatusInternalServerError)
		}))
		defer mockA.Close()
		srv := newFallbackTestServer(t, []config.ProviderConfig{
			openAICompatProvider("a", "m-a", mockA.URL),
			openAICompatProvider("b", "m-b", mockB.URL),
		}, []string{"a/m-a"})
		tripBreaker(t, srv, "a")
		tripBreaker(t, srv, "b")
		limit := srv.store.Get().Guardrails.BreakerFailureLimit

		rec := postGenerate(t, srv, "m-b", "generateContent")
		if rec.Code != http.StatusOK || callsB.Load() != 1 {
			t.Fatalf("primary must still be tried when every breaker is open: code=%d calls=%d body=%s", rec.Code, callsB.Load(), rec.Body.String())
		}
		if callsA.Load() != 0 {
			t.Fatalf("open-breaker fallback a must be skipped, got %d calls", callsA.Load())
		}
		if h := srv.guard.Snapshot([]string{"a"})[0]; h.ConsecutiveFailures != limit {
			t.Fatalf("skipped fallback failure count changed: %+v", h)
		}
	})
}

func responsesProvider(id, model, baseURL string) config.ProviderConfig {
	p := openAICompatProvider(id, model, baseURL+"/v1")
	p.API = "openai-responses"
	return p
}

const responsesOKSSE = "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\"}}\n\n" +
	"data: {\"type\":\"response.output_text.delta\",\"delta\":\"fallback-ok\"}\n\n" +
	"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"fallback-ok\"}]}],\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n" +
	"data: [DONE]\n\n"

// Finding 1 regression: an empty upstream Responses SSE stream must fail
// before anything is written to the client, trip a provider failure, and fall
// back to the next provider.
func TestResponsesEmptyStreamFallsBack(t *testing.T) {
	var callsA, callsB atomic.Int64
	mockA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callsA.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		// Empty body: upstream dropped the stream before any event.
	}))
	defer mockA.Close()
	mockB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callsB.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, responsesOKSSE)
	}))
	defer mockB.Close()

	srv := newFallbackTestServer(t, []config.ProviderConfig{
		responsesProvider("ra", "m-ra", mockA.URL),
		responsesProvider("rb", "m-rb", mockB.URL),
	}, []string{"rb/m-rb"})

	rec := postGenerate(t, srv, "m-ra", "streamGenerateContent?alt=sse")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected fallback success, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "fallback-ok") || rec.Header().Get("X-BYOM-Provider") != "rb" {
		t.Fatalf("expected provider rb stream, got headers=%v body=%s", rec.Header(), rec.Body.String())
	}
	if callsA.Load() != 1 || callsB.Load() != 1 {
		t.Fatalf("expected one call each, got a=%d b=%d", callsA.Load(), callsB.Load())
	}
	if h := srv.guard.Snapshot([]string{"ra"})[0]; h.ConsecutiveFailures != 1 {
		t.Fatalf("empty stream must record one provider failure, got %+v", h)
	}
	if h := srv.guard.Snapshot([]string{"rb"})[0]; h.State != router.BreakerClosed {
		t.Fatalf("healthy fallback must stay closed, got %+v", h)
	}
}

// With no fallback left, the empty stream surfaces as a 502 error, not an
// empty successful STOP answer.
func TestResponsesEmptyStreamNoFallbackFails(t *testing.T) {
	mockA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
	}))
	defer mockA.Close()

	srv := newFallbackTestServer(t, []config.ProviderConfig{
		responsesProvider("ra", "m-ra", mockA.URL),
	}, nil)

	rec := postGenerate(t, srv, "m-ra", "streamGenerateContent?alt=sse")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 for empty stream without fallback, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "without any valid events") {
		t.Fatalf("expected no-valid-events error, got %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "STOP") {
		t.Fatalf("must not emit a STOP chunk: %s", rec.Body.String())
	}
}

// A stream that already delivered content and then fails stays committed:
// no fallback, the client keeps the partial answer (existing behaviour).
func TestResponsesPartialStreamStaysCommitted(t *testing.T) {
	var callsA, callsB atomic.Int64
	mockA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callsA.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n")
		// Ends without response.completed: partial content still finishes STOP.
	}))
	defer mockA.Close()
	mockB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callsB.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, responsesOKSSE)
	}))
	defer mockB.Close()

	srv := newFallbackTestServer(t, []config.ProviderConfig{
		responsesProvider("ra", "m-ra", mockA.URL),
		responsesProvider("rb", "m-rb", mockB.URL),
	}, []string{"rb/m-rb"})

	rec := postGenerate(t, srv, "m-ra", "streamGenerateContent?alt=sse")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "partial") {
		t.Fatalf("partial stream must succeed with its content, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "STOP") {
		t.Fatalf("partial stream must finish STOP, got %s", rec.Body.String())
	}
	if callsB.Load() != 0 || rec.Header().Get("X-BYOM-Provider") != "ra" {
		t.Fatalf("valid partial stream must not fall back: callsB=%d headers=%v", callsB.Load(), rec.Header())
	}
}

const anthropicOKSSE = "event: message_start\n" +
	"data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"usage\":{\"input_tokens\":1}}}\n\n" +
	"event: content_block_delta\n" +
	"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"anthropic-ok\"}}\n\n" +
	"event: message_delta\n" +
	"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1}}\n\n" +
	"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

const openAIOKSSE = "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"openai-ok\"}}]}\n\n" +
	"data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
	"data: [DONE]\n\n"

// Deferred-commit regression: the Anthropic streaming path has its own inline
// writer (unchanged); a successful stream must still carry the BYOM headers
// and a final STOP chunk.
func TestAnthropicStreamSuccessHeadersAndFinalChunk(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, anthropicOKSSE)
	}))
	defer mock.Close()

	p := openAICompatProvider("an", "m-an", mock.URL)
	p.API = "anthropic-messages"
	p.AuthType = "apiKey"
	srv := newFallbackTestServer(t, []config.ProviderConfig{p}, nil)

	rec := postGenerate(t, srv, "m-an", "streamGenerateContent?alt=sse")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("expected SSE 200, got %d headers=%v", rec.Code, rec.Header())
	}
	if rec.Header().Get("X-BYOM-Provider") != "an" || rec.Header().Get("X-BYOM-Route") == "" {
		t.Fatalf("missing BYOM headers: %v", rec.Header())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "anthropic-ok") || !strings.Contains(body, "STOP") {
		t.Fatalf("expected content and final STOP chunk, got %s", body)
	}
}

// Deferred-commit regression: the shared writer serves the OpenAI-compatible
// path; success must keep headers + final STOP in both SSE and JSON-array mode.
func TestOpenAIStreamSuccessHeadersAndFinalChunk(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, openAIOKSSE)
	}))
	defer mock.Close()

	srv := newFallbackTestServer(t, []config.ProviderConfig{
		openAICompatProvider("oa", "m-oa", mock.URL),
	}, nil)

	t.Run("sse", func(t *testing.T) {
		rec := postGenerate(t, srv, "m-oa", "streamGenerateContent?alt=sse")
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/event-stream" {
			t.Fatalf("expected SSE 200, got %d headers=%v", rec.Code, rec.Header())
		}
		if rec.Header().Get("X-BYOM-Provider") != "oa" || rec.Header().Get("X-BYOM-Model") != "m-oa" {
			t.Fatalf("missing BYOM headers: %v", rec.Header())
		}
		if !strings.Contains(rec.Body.String(), "openai-ok") || !strings.Contains(rec.Body.String(), "STOP") {
			t.Fatalf("expected content and final STOP chunk, got %s", rec.Body.String())
		}
	})

	t.Run("json array", func(t *testing.T) {
		rec := postGenerate(t, srv, "m-oa", "streamGenerateContent")
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("expected JSON 200, got %d headers=%v", rec.Code, rec.Header())
		}
		body := strings.TrimSpace(rec.Body.String())
		if !strings.HasPrefix(body, "[") || !strings.HasSuffix(body, "]") {
			t.Fatalf("expected complete JSON array, got %s", body)
		}
		var chunks []protocol.GeminiResponse
		if err := json.Unmarshal([]byte(body), &chunks); err != nil {
			t.Fatalf("invalid JSON array: %v (%s)", err, body)
		}
		if len(chunks) == 0 || chunks[len(chunks)-1].Candidates[0].FinishReason != "STOP" {
			t.Fatalf("expected final STOP chunk, got %+v", chunks)
		}
	})
}
