package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agy-byom/internal/auth"
	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
	"agy-byom/internal/router"
	"agy-byom/internal/telemetry"
)

const siwcTestBody = `{"contents":[{"role":"user","parts":[{"text":"ping"}]}]}`

// fakeSIWCIssuer serves OIDC discovery + refresh_token grants for the manager.
type fakeSIWCIssuer struct {
	srv          *httptest.Server
	mu           sync.Mutex
	refreshCount int
}

func newFakeSIWCIssuer(t *testing.T) *fakeSIWCIssuer {
	t.Helper()
	f := &fakeSIWCIssuer{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 f.srv.URL,
				"authorization_endpoint": f.srv.URL + "/authorize",
				"token_endpoint":         f.srv.URL + "/oauth/token",
				"jwks_uri":               f.srv.URL + "/jwks.json",
			})
		case "/oauth/token":
			_ = r.ParseForm()
			if r.Form.Get("grant_type") != "refresh_token" {
				http.Error(w, `{"error":"unsupported_grant_type"}`, http.StatusBadRequest)
				return
			}
			f.mu.Lock()
			f.refreshCount++
			n := f.refreshCount
			f.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  fmt.Sprintf("at_fresh_%d", n),
				"refresh_token": fmt.Sprintf("rt_rotated_%d", n),
				"token_type":    "Bearer",
				"expires_in":    3600,
				"scope":         "openid profile email offline_access " + auth.SIWCSharingScope,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSIWCIssuer) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refreshCount
}

// newSIWCTestServer builds a gateway whose single chatgpt-oauth provider routes
// to responsesTargetURL, with a seeded, locally-valid cached access token.
func newSIWCTestServer(t *testing.T, issuer *fakeSIWCIssuer, responsesTargetURL string) *Server {
	t.Helper()
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{
		ID: "chatgpt-sub", Name: "ChatGPT Subscription", Enabled: true,
		API: "openai-responses", BaseURL: responsesTargetURL,
		AuthType: "chatgpt-oauth", AccountID: "chatgpt-test1", Source: "chatgpt",
		Models: []config.ModelConfig{{
			ID: "gpt-test", Alias: "gpt-test", Name: "gpt-test", Enabled: true,
			Inputs: []string{"text"}, SupportsTools: true,
			ContextWindow: 400000, MaxTokens: 128000,
		}},
	}}
	cfg.Routing.FallbackEnabled = false
	cfg.Guardrails.MaxRetries = 0
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	accountsPath := auth.DefaultChatGPTAccountsPath(filepath.Dir(store.Path()))
	raw, _ := json.MarshalIndent(map[string]any{
		"version": 1,
		"accounts": []map[string]any{{
			"id": "chatgpt-test1", "subject": "user-123", "clientId": "client_abc",
			"status": "connected", "active": true, "sharingEnabled": true,
			"accessToken": "at_cached", "refreshToken": "rt_initial",
			"expiresAt": time.Now().Add(time.Hour).UnixMilli(),
		}},
	}, "", "  ")
	if err := os.WriteFile(accountsPath, raw, 0o600); err != nil {
		t.Fatalf("seed accounts: %v", err)
	}

	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	srv.siwc.SetIssuerForTest(issuer.srv.URL)
	srv.siwc.SetHTTPClientForTest(issuer.srv.Client())
	srv.siwc.SetResourceURLForTest(responsesTargetURL)
	// Never launch a real browser from tests. Block until the flow context is
	// cancelled so the API test can observe pending → 409 → cancel deterministically.
	srv.siwc.SetBrowserOpenerForTestHold()
	return srv
}

func siwcTestTarget(srv *Server) router.ResolvedTarget {
	p := srv.store.Get().Providers[0]
	return router.ResolvedTarget{Provider: p, Model: p.Models[0], Ref: p.ID + "/" + p.Models[0].ID, Reason: "direct"}
}

// L10: an upstream 401 on the subscription path must trigger exactly one
// refresh-token exchange and one retry with the fresh bearer token, even when
// MaxRetries is 0 (the auth retry does not consume upstream retry slots).
func TestResponsesSIWCRefreshOn401(t *testing.T) {
	issuer := newFakeSIWCIssuer(t)

	var mu sync.Mutex
	var gotAuth []string
	responses := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		mu.Lock()
		gotAuth = append(gotAuth, tok)
		mu.Unlock()
		if tok == "at_cached" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"code":"token_expired"}}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "resp_1", "model": "gpt-test", "status": "completed",
			"output": []map[string]any{{
				"type": "message", "role": "assistant",
				"content": []map[string]any{{"type": "output_text", "text": "pong"}},
			}},
			"usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2},
		})
	}))
	defer responses.Close()

	srv := newSIWCTestServer(t, issuer, responses.URL+"/v1")
	gReq := &protocol.GeminiRequest{}
	if err := json.Unmarshal([]byte(siwcTestBody), gReq); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}

	rec := httptest.NewRecorder()
	status, _, _, _, _, err := srv.executeResponsesTarget(context.Background(), rec, srv.store.Get(), gReq, siwcTestTarget(srv), false, false)
	if err != nil || status != http.StatusOK {
		t.Fatalf("expected success after 401 refresh, got status=%d err=%v body=%s", status, err, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "pong") {
		t.Fatalf("translated response missing text: %s", rec.Body.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(gotAuth) != 2 || gotAuth[0] != "at_cached" || gotAuth[1] != "at_fresh_1" {
		t.Fatalf("expected stale then refreshed bearer, got %v", gotAuth)
	}
	if n := issuer.count(); n != 1 {
		t.Fatalf("expected exactly 1 refresh, got %d", n)
	}
}

// L10: a persistent 401 must stop after one refresh + one retry — no refresh
// loop, and the SIWC-formatted error is surfaced to the caller.
func TestResponsesSIWC401RetriesOnlyOnce(t *testing.T) {
	issuer := newFakeSIWCIssuer(t)

	var mu sync.Mutex
	calls := 0
	responses := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"code":"invalid_token"}}`)
	}))
	defer responses.Close()

	srv := newSIWCTestServer(t, issuer, responses.URL+"/v1")
	gReq := &protocol.GeminiRequest{}
	_ = json.Unmarshal([]byte(siwcTestBody), gReq)

	rec := httptest.NewRecorder()
	status, _, _, _, _, err := srv.executeResponsesTarget(context.Background(), rec, srv.store.Get(), gReq, siwcTestTarget(srv), false, false)
	if status != http.StatusUnauthorized || err == nil {
		t.Fatalf("expected 401 passthrough, got status=%d err=%v", status, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 2 {
		t.Fatalf("expected exactly 2 upstream calls (initial + 1 auth retry), got %d", calls)
	}
	if n := issuer.count(); n != 1 {
		t.Fatalf("expected exactly 1 refresh, got %d", n)
	}
}

// M18 (API): POST /chatgpt/signin must return immediately (202) with a pollable
// status; a second POST while running gets 409; cancel transitions to cancelled.
func TestChatGPTSignInAPIAsync(t *testing.T) {
	issuer := newFakeSIWCIssuer(t)
	srv := newSIWCTestServer(t, issuer, "https://api.openai.com/v1")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Idle before anything starts.
	resp, err := ts.Client().Get(ts.URL + "/api/v1/chatgpt/signin/status")
	if err != nil {
		t.Fatalf("status GET: %v", err)
	}
	var stResp struct {
		OK     bool              `json:"ok"`
		Status auth.SignInStatus `json:"status"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&stResp)
	resp.Body.Close()
	if !stResp.OK || stResp.Status.Status != "idle" {
		t.Fatalf("expected idle, got %+v", stResp)
	}

	post := func(path string) (int, map[string]any) {
		r, perr := ts.Client().Post(ts.URL+path, "application/json", strings.NewReader("{}"))
		if perr != nil {
			t.Fatalf("POST %s: %v", path, perr)
		}
		defer r.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(r.Body).Decode(&out)
		return r.StatusCode, out
	}

	start := time.Now()
	code, out := post("/api/v1/chatgpt/signin")
	if code != http.StatusAccepted || out["ok"] != true {
		t.Fatalf("expected 202 async accept, got %d %v", code, out)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("signin POST blocked for %v — must return immediately", elapsed)
	}

	// Wait until the flow reaches a terminal or pending state. Discovery points
	// at the fake issuer, and the real browser opener is used; xdg-open may fail
	// (error state) or succeed without a callback (pending state). Both prove
	// the request was not held open.
	deadline := time.Now().Add(15 * time.Second)
	var last string
	for {
		r, gerr := ts.Client().Get(ts.URL + "/api/v1/chatgpt/signin/status")
		if gerr != nil {
			t.Fatalf("poll: %v", gerr)
		}
		var pr struct {
			Status auth.SignInStatus `json:"status"`
		}
		_ = json.NewDecoder(r.Body).Decode(&pr)
		r.Body.Close()
		last = pr.Status.Status
		if last == "pending" || last == "error" || last == "success" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("flow never left starting: %+v", pr.Status)
		}
		time.Sleep(20 * time.Millisecond)
	}

	if last == "pending" {
		// Concurrent attempt is rejected with 409 while the flow runs.
		if code, out := post("/api/v1/chatgpt/signin"); code != http.StatusConflict {
			t.Fatalf("expected 409 while pending, got %d %v", code, out)
		}
		if code, _ := post("/api/v1/chatgpt/cancel"); code != http.StatusOK {
			t.Fatalf("cancel failed: %d", code)
		}
		deadline = time.Now().Add(5 * time.Second)
		for {
			r, _ := ts.Client().Get(ts.URL + "/api/v1/chatgpt/signin/status")
			var pr struct {
				Status auth.SignInStatus `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&pr)
			r.Body.Close()
			if pr.Status.Status == "cancelled" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("never cancelled: %+v", pr.Status)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	// Whatever terminal state we reached, secrets must never appear in the
	// status payload (AccountSummary only).
	r, _ := ts.Client().Get(ts.URL + "/api/v1/chatgpt/signin/status")
	raw, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if strings.Contains(string(raw), "rt_initial") || strings.Contains(string(raw), "at_cached") || strings.Contains(string(raw), "refreshToken") || strings.Contains(string(raw), "accessToken") {
		t.Fatalf("signin status leaks secrets: %s", raw)
	}
}
