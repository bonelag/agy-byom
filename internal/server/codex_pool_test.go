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

// newCodexPoolTestServer seeds TWO codex accounts in pool mode (AccountID "")
// with priorities 1 and 2, routing to codexBackendURL.
func newCodexPoolTestServer(t *testing.T, issuer *fakeSIWCIssuer, codexBackendURL string, pool auth.PoolConfig) *Server {
	t.Helper()
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{
		ID: "chatgpt-sub", Name: "ChatGPT Subscription", Enabled: true,
		API: "openai-responses", BaseURL: auth.DefaultCodexBaseURL,
		AuthType: "chatgpt-oauth", AccountID: "", Source: "chatgpt",
		Models: []config.ModelConfig{{
			ID: "gpt-test", Alias: "gpt-test", Name: "gpt-test", Enabled: true,
			Inputs: []string{"text"}, SupportsTools: true, Reasoning: true,
			ContextWindow: 272000, MaxTokens: 128000,
		}},
	}}
	cfg.Routing.FallbackEnabled = false
	cfg.Guardrails.MaxRetries = 0
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	accountsPath := auth.DefaultChatGPTAccountsPath(filepath.Dir(store.Path()))
	seed := map[string]any{
		"version": 1,
		"accounts": []map[string]any{
			{
				"id": "chatgpt-codex-p1", "subject": "pool-user-1", "clientId": auth.CodexOAuthClientID,
				"authMode": "codex", "chatgptAccountId": "acct_pool_1", "planType": "free",
				"status": "connected", "active": true, "sharingEnabled": true, "priority": 1,
				"accessToken": "at_p1", "refreshToken": "rt_p1",
				"expiresAt": time.Now().Add(time.Hour).UnixMilli(),
			},
			{
				"id": "chatgpt-codex-p2", "subject": "pool-user-2", "clientId": auth.CodexOAuthClientID,
				"authMode": "codex", "chatgptAccountId": "acct_pool_2", "planType": "plus",
				"status": "connected", "active": false, "sharingEnabled": true, "priority": 2,
				"accessToken": "at_p2", "refreshToken": "rt_p2",
				"expiresAt": time.Now().Add(time.Hour).UnixMilli(),
			},
		},
	}
	if pool.Strategy != "" {
		seed["pool"] = pool
	}
	raw, _ := json.MarshalIndent(seed, "", "  ")
	if err := os.WriteFile(accountsPath, raw, 0o600); err != nil {
		t.Fatalf("seed accounts: %v", err)
	}

	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	srv.siwc.SetIssuerForTest(issuer.srv.URL)
	srv.siwc.SetHTTPClientForTest(issuer.srv.Client())
	srv.siwc.SetCodexBaseURLForTest(codexBackendURL)
	srv.siwc.SetCodexCallbackAddrForTest("127.0.0.1:0")
	srv.siwc.SetBrowserOpenerForTestHold()
	return srv
}

func codexPoolTarget(srv *Server) router.ResolvedTarget {
	p := srv.store.Get().Providers[0]
	return router.ResolvedTarget{Provider: p, Model: p.Models[0], Ref: p.ID + "/" + p.Models[0].ID, Reason: "direct"}
}

func poolGeminiRequest(t *testing.T) *protocol.GeminiRequest {
	t.Helper()
	gReq := &protocol.GeminiRequest{}
	if err := json.Unmarshal([]byte(siwcTestBody), gReq); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return gReq
}

// Account 1 hits 429 (usage_limit_reached): the request must fail over to
// account 2, return 200 with X-BYOM-Account=p2, and NOT trip the provider breaker.
func TestResponsesPool429Failover(t *testing.T) {
	issuer := newFakeSIWCIssuer(t)
	var mu sync.Mutex
	var tokens []string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		mu.Lock()
		tokens = append(tokens, tok)
		mu.Unlock()
		if tok == "at_p1" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"type":"usage_limit_reached","message":"You have hit your usage limit","resets_in_seconds":1800}}`)
			return
		}
		codexSSE(w, "pong-from-p2")
	}))
	defer backend.Close()

	srv := newCodexPoolTestServer(t, issuer, backend.URL, auth.PoolConfig{})
	rec := httptest.NewRecorder()
	status, _, _, accountID, _, err := srv.executeResponsesTarget(context.Background(), rec, srv.store.Get(), poolGeminiRequest(t), codexPoolTarget(srv), false, false)
	if err != nil || status != http.StatusOK {
		t.Fatalf("expected failover success, got status=%d err=%v body=%s", status, err, rec.Body.String())
	}
	if accountID != "chatgpt-codex-p2" || rec.Header().Get("X-BYOM-Account") != "chatgpt-codex-p2" {
		t.Fatalf("expected p2 account, got id=%q header=%q", accountID, rec.Header().Get("X-BYOM-Account"))
	}
	if !strings.Contains(rec.Body.String(), "pong-from-p2") {
		t.Fatalf("missing p2 text: %s", rec.Body.String())
	}
	mu.Lock()
	if len(tokens) != 2 || tokens[0] != "at_p1" || tokens[1] != "at_p2" {
		mu.Unlock()
		t.Fatalf("expected p1 then p2, got %v", tokens)
	}
	mu.Unlock()

	// p1 is cooling: the next request goes straight to p2 (no p1 call).
	rec2 := httptest.NewRecorder()
	status, _, _, accountID, _, err = srv.executeResponsesTarget(context.Background(), rec2, srv.store.Get(), poolGeminiRequest(t), codexPoolTarget(srv), false, false)
	if err != nil || status != http.StatusOK || accountID != "chatgpt-codex-p2" {
		t.Fatalf("second request: status=%d account=%s err=%v", status, accountID, err)
	}
	mu.Lock()
	if len(tokens) != 3 || tokens[2] != "at_p2" {
		mu.Unlock()
		t.Fatalf("cooling p1 must be skipped, got %v", tokens)
	}
	mu.Unlock()

	// Provider breaker must stay closed (account rotation absorbed the 429).
	snap := srv.guard.Snapshot([]string{"chatgpt-sub"})
	if len(snap) != 1 {
		t.Fatalf("unexpected health snapshot: %+v", snap)
	}
	b, _ := json.Marshal(snap[0])
	if strings.Contains(string(b), `"open"`) || strings.Contains(string(b), `"state":"open"`) {
		t.Fatalf("provider breaker tripped despite healthy account: %s", b)
	}
}

// Persistent 401 on account 1 (refresh does not help) must fail over to account 2.
func TestResponsesPool401Failover(t *testing.T) {
	issuer := newFakeSIWCIssuer(t)
	var mu sync.Mutex
	var tokens []string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		mu.Lock()
		tokens = append(tokens, tok)
		mu.Unlock()
		if tok == "at_p1" || tok == "at_fresh_1" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"code":"invalid_token"}}`)
			return
		}
		codexSSE(w, "pong-after-401")
	}))
	defer backend.Close()

	srv := newCodexPoolTestServer(t, issuer, backend.URL, auth.PoolConfig{})
	rec := httptest.NewRecorder()
	status, _, _, accountID, _, err := srv.executeResponsesTarget(context.Background(), rec, srv.store.Get(), poolGeminiRequest(t), codexPoolTarget(srv), false, false)
	if err != nil || status != http.StatusOK || accountID != "chatgpt-codex-p2" {
		t.Fatalf("expected 401 failover to p2, got status=%d account=%s err=%v", status, accountID, err)
	}
	mu.Lock()
	defer mu.Unlock()
	// p1 initial + p1 refreshed retry + p2 = 3 calls.
	if len(tokens) != 3 {
		t.Fatalf("expected 3 upstream calls, got %v", tokens)
	}
}

// Round-robin spreads consecutive requests across both accounts (sticky=1).
func TestResponsesPoolRoundRobinSpread(t *testing.T) {
	issuer := newFakeSIWCIssuer(t)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		codexSSE(w, "pong")
	}))
	defer backend.Close()

	srv := newCodexPoolTestServer(t, issuer, backend.URL, auth.PoolConfig{Strategy: auth.PoolStrategyRoundRobin, StickyLimit: 1})
	seen := map[string]int{}
	for i := 0; i < 4; i++ {
		rec := httptest.NewRecorder()
		status, _, _, accountID, _, err := srv.executeResponsesTarget(context.Background(), rec, srv.store.Get(), poolGeminiRequest(t), codexPoolTarget(srv), false, false)
		if err != nil || status != http.StatusOK {
			t.Fatalf("request #%d: status=%d err=%v", i, status, err)
		}
		seen[accountID]++
	}
	if seen["chatgpt-codex-p1"] != 2 || seen["chatgpt-codex-p2"] != 2 {
		t.Fatalf("round-robin must spread 2/2, got %v", seen)
	}
}

// Both accounts rate-limited: 429 with the earliest reset time in the message.
func TestResponsesPoolAllLimited429(t *testing.T) {
	issuer := newFakeSIWCIssuer(t)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		resets := 1800
		if tok == "at_p2" {
			resets = 60
		}
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = fmt.Fprintf(w, `{"error":{"type":"usage_limit_reached","resets_in_seconds":%d}}`, resets)
	}))
	defer backend.Close()

	srv := newCodexPoolTestServer(t, issuer, backend.URL, auth.PoolConfig{})
	rec := httptest.NewRecorder()
	status, _, _, _, _, err := srv.executeResponsesTarget(context.Background(), rec, srv.store.Get(), poolGeminiRequest(t), codexPoolTarget(srv), false, false)
	if status != http.StatusTooManyRequests || err == nil {
		t.Fatalf("expected 429 pool exhausted, got status=%d err=%v", status, err)
	}
	if !strings.Contains(err.Error(), "reset") {
		t.Fatalf("error must mention reset time: %v", err)
	}

	// A follow-up request short-circuits to 429 without any upstream call.
	rec2 := httptest.NewRecorder()
	status2, _, _, _, _, err2 := srv.executeResponsesTarget(context.Background(), rec2, srv.store.Get(), poolGeminiRequest(t), codexPoolTarget(srv), false, false)
	if status2 != http.StatusTooManyRequests || err2 == nil {
		t.Fatalf("expected cached 429, got status=%d err=%v", status2, err2)
	}
}

// Request-scoped 400: no failover, no cooldown — the next request still tries p1.
func TestResponsesPool400NoFailoverNoCooldown(t *testing.T) {
	issuer := newFakeSIWCIssuer(t)
	var mu sync.Mutex
	calls := 0
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"invalid request payload"}}`)
	}))
	defer backend.Close()

	srv := newCodexPoolTestServer(t, issuer, backend.URL, auth.PoolConfig{})
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		status, _, _, accountID, _, err := srv.executeResponsesTarget(context.Background(), rec, srv.store.Get(), poolGeminiRequest(t), codexPoolTarget(srv), false, false)
		if status != http.StatusBadRequest || err == nil {
			t.Fatalf("request #%d: expected 400, got status=%d err=%v", i, status, err)
		}
		if accountID != "chatgpt-codex-p1" {
			t.Fatalf("request #%d must stay on p1 (no rotation), got %s", i, accountID)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 2 {
		t.Fatalf("expected exactly 2 calls (one per request, no failover), got %d", calls)
	}
}

// The four pool admin endpoints work end-to-end through the HTTP mux.
func TestChatGPTPoolAdminEndpoints(t *testing.T) {
	issuer := newFakeSIWCIssuer(t)
	srv := newCodexPoolTestServer(t, issuer, "https://chatgpt.com/backend-api/codex", auth.PoolConfig{})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	post := func(path, body string) (int, map[string]any) {
		r, err := ts.Client().Post(ts.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer r.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(r.Body).Decode(&out)
		return r.StatusCode, out
	}

	// accounts includes pool defaults.
	r, err := ts.Client().Get(ts.URL + "/api/v1/chatgpt/accounts")
	if err != nil {
		t.Fatalf("GET accounts: %v", err)
	}
	var accResp struct {
		OK       bool                  `json:"ok"`
		Accounts []auth.AccountSummary `json:"accounts"`
		Pool     auth.PoolConfig       `json:"pool"`
	}
	_ = json.NewDecoder(r.Body).Decode(&accResp)
	r.Body.Close()
	if !accResp.OK || len(accResp.Accounts) != 2 || accResp.Pool.Strategy != auth.PoolStrategyFillFirst || accResp.Pool.StickyLimit != auth.DefaultStickyLimit {
		t.Fatalf("accounts response: %+v", accResp)
	}

	// pool: set round-robin sticky 5.
	code, out := post("/api/v1/chatgpt/pool", `{"strategy":"round-robin","stickyLimit":5}`)
	if code != http.StatusOK || out["ok"] != true {
		t.Fatalf("pool POST: %d %v", code, out)
	}
	pool := out["pool"].(map[string]any)
	if pool["strategy"] != "round-robin" || pool["stickyLimit"].(float64) != 5 {
		t.Fatalf("pool not updated: %v", pool)
	}

	// toggle: disable p1 → p2 promoted active.
	code, out = post("/api/v1/chatgpt/toggle", `{"accountId":"chatgpt-codex-p1","enabled":false}`)
	if code != http.StatusOK || out["ok"] != true {
		t.Fatalf("toggle POST: %d %v", code, out)
	}
	accounts := out["accounts"].([]any)
	for _, item := range accounts {
		a := item.(map[string]any)
		if a["id"] == "chatgpt-codex-p1" && a["disabled"] != true {
			t.Fatalf("p1 not disabled: %v", a)
		}
		if a["id"] == "chatgpt-codex-p2" && a["active"] != true {
			t.Fatalf("p2 not promoted: %v", a)
		}
	}

	// reorder: p2 first.
	code, out = post("/api/v1/chatgpt/reorder", `{"order":["chatgpt-codex-p2","chatgpt-codex-p1"]}`)
	if code != http.StatusOK || out["ok"] != true {
		t.Fatalf("reorder POST: %d %v", code, out)
	}
	accounts = out["accounts"].([]any)
	if accounts[0].(map[string]any)["id"] != "chatgpt-codex-p2" {
		t.Fatalf("reorder did not apply: %v", accounts)
	}

	// cooldown + reset.
	srv.siwc.MarkAccountFailed("chatgpt-codex-p2", "gpt-test", http.StatusTooManyRequests, nil, "")
	code, out = post("/api/v1/chatgpt/reset-cooldown", `{"accountId":"chatgpt-codex-p2"}`)
	if code != http.StatusOK || out["ok"] != true {
		t.Fatalf("reset-cooldown POST: %d %v", code, out)
	}
	accounts = out["accounts"].([]any)
	for _, item := range accounts {
		a := item.(map[string]any)
		if cd, ok := a["cooldownUntil"].(float64); ok && cd > float64(time.Now().UnixMilli()) {
			t.Fatalf("cooldown not cleared: %v", a)
		}
	}

	// Bad bodies are rejected.
	if code, _ := post("/api/v1/chatgpt/toggle", `{}`); code != http.StatusBadRequest {
		t.Fatalf("toggle without accountId: %d", code)
	}
	if code, _ := post("/api/v1/chatgpt/reorder", `{"order":["nope"]}`); code != http.StatusBadRequest {
		t.Fatalf("reorder unknown id: %d", code)
	}
}
