package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
	"agy-byom/internal/router"
)

type openCodeTestTransport func(*http.Request) (*http.Response, error)

func (f openCodeTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOpenCodeGoChatAndProbeUseSeparateSessionIDs(t *testing.T) {
	const legacy = "https://opencode.ai/zen/go/v1"
	const current = "https://opencode.ai/inference/go/openai/v1"
	const privateSession = "conversation-one-private"
	provider := config.ProviderConfig{ID: "custom-id", BaseURL: legacy, API: "openai-compatible", AuthType: "bearer"}
	cfg := config.DefaultConfig()
	cfg.Guardrails.MaxRetries = 1
	var headers []http.Header
	retryNext := true
	s := &Server{httpClient: &http.Client{Transport: openCodeTestTransport(func(r *http.Request) (*http.Response, error) {
		headers = append(headers, r.Header.Clone())
		status := http.StatusOK
		if retryNext {
			status = http.StatusServiceUnavailable
			retryNext = false
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))}, nil
	})}}
	chat := func(sid, base string) {
		t.Helper()
		p := provider
		p.BaseURL = base
		r := &protocol.GeminiRequest{SessionID: sid, Contents: []protocol.GeminiContent{{Role: "user", Parts: []protocol.GeminiPart{{Text: "hello"}}}}}
		_, _, _, err := s.executeOpenAITarget(context.Background(), httptest.NewRecorder(), cfg, r, router.ResolvedTarget{Provider: p, Model: config.ModelConfig{ID: "test"}}, false, false, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	chat(privateSession, legacy)
	chat(privateSession, current)
	chat("conversation-two", legacy)
	chat("", legacy)
	chat("", legacy)
	chat(privateSession, "https://other.example/zen/go/v1")
	chat(privateSession, "https://opencode.ai/zen/v1")
	for range 2 {
		_, _, _, err := s.doProviderProbe(context.Background(), provider, legacy+"/chat/completions", map[string]any{"model": "test"}, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := len(headers); got != 10 {
		t.Fatalf("received %d upstream requests, want 10", got)
	}
	ids := make([]string, len(headers))
	for i, h := range headers {
		ids[i] = h.Get("x-opencode-session")
		if i == 6 || i == 7 {
			if ids[i] != "" || strings.HasPrefix(h.Get("User-Agent"), "agy-byom/") {
				t.Fatalf("unrelated request %d got OpenCode Go headers", i)
			}
		} else if ids[i] == "" || strings.Contains(ids[i], privateSession) || !strings.HasPrefix(h.Get("User-Agent"), "agy-byom/") {
			t.Fatalf("request %d did not receive opaque session and client identification", i)
		}
	}
	if ids[0] != ids[1] || ids[0] != ids[2] {
		t.Fatal("same conversation changed session across retries or endpoint variants")
	}
	unique := map[string]bool{ids[0]: true}
	for _, i := range []int{3, 4, 5, 8, 9} {
		if unique[ids[i]] {
			t.Fatalf("request %d reused another conversation or probe's session", i)
		}
		unique[ids[i]] = true
	}
}

func TestOpenCodeGoSessionNotForwardedOutsideGo(t *testing.T) {
	store, err := config.NewStore(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := New(store, nil)
	const start = "https://opencode.ai/zen/go/v1/chat/completions"
	for _, dest := range []string{"https://unrelated.example/relay", "https://opencode.ai/zen/v1/chat/completions"} {
		t.Run(dest, func(t *testing.T) {
			calls := 0
			s.httpClient.Transport = openCodeTestTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}
				if calls == 1 {
					resp.StatusCode = http.StatusTemporaryRedirect
					resp.Header.Set("Location", dest)
				} else if r.Header.Get("x-opencode-session") != "" {
					t.Error("OpenCode session was forwarded outside Go")
				}
				return resp, nil
			})
			req, err := http.NewRequest(http.MethodPost, start, strings.NewReader("{}"))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("x-opencode-session", "test-session")
			resp, err := s.httpClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if calls != 2 {
				t.Fatalf("got %d upstream calls; want one redirect", calls)
			}
		})
	}
}
