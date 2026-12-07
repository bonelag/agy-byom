package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeOpenAI is a minimal OIDC issuer + token endpoint for SIWC tests.
type fakeOpenAI struct {
	t   *testing.T
	srv *httptest.Server

	mu              sync.Mutex
	refreshCount    int
	refreshGrants   []string      // refresh_token values received, in order
	accessToken     string        // access token issued on refresh
	refreshToken    string        // refresh token issued on refresh ("" = keep)
	earliestRefresh int64         // earliest_refresh_at included in refresh responses
	failGrant       string        // if set, refresh fails with this OAuth error code
	issuedNonce     string        // nonce captured from the scripted authorization URL
	refreshHook     func()        // run inside the refresh handler before answering (blocking tests)
	refreshDelay    time.Duration // hold the response this long (cross-manager dedupe tests)
}

func newFakeOpenAI(t *testing.T) *fakeOpenAI {
	t.Helper()
	f := &fakeOpenAI{t: t, accessToken: "at_fresh", refreshToken: "rt_rotated"}

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	nB64 := base64.RawURLEncoding.EncodeToString(priv.N.Bytes())
	eB64 := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.E)).Bytes())

	signJWT := func(claims map[string]any) string {
		hdr, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": "k1", "typ": "JWT"})
		pl, _ := json.Marshal(claims)
		body := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(pl)
		sum := sha256.Sum256([]byte(body))
		sig, serr := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
		if serr != nil {
			t.Errorf("SignPKCS1v15: %v", serr)
		}
		return body + "." + base64.RawURLEncoding.EncodeToString(sig)
	}

	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 f.srv.URL,
				"authorization_endpoint": f.srv.URL + "/authorize",
				"token_endpoint":         f.srv.URL + "/oauth/token",
				"jwks_uri":               f.srv.URL + "/jwks.json",
			})
		case "/jwks.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []map[string]any{{"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "k1", "n": nB64, "e": eB64}},
			})
		case "/oauth/token":
			_ = r.ParseForm()
			if r.Form.Get("grant_type") == "authorization_code" {
				f.mu.Lock()
				nonce := f.issuedNonce
				f.mu.Unlock()
				now := time.Now().Unix()
				idTok := signJWT(map[string]any{
					"iss": f.srv.URL, "sub": "user-123", "aud": "client_abc", "nonce": nonce,
					"email": "dev@example.com", "iat": now, "exp": now + 3600,
				})
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token": "at_initial", "refresh_token": "rt_initial", "id_token": idTok,
					"token_type": "Bearer", "expires_in": 3600,
					"scope": "openid profile email offline_access " + SIWCSharingScope,
				})
				return
			}
			if r.Form.Get("grant_type") != "refresh_token" {
				http.Error(w, `{"error":"unsupported_grant_type"}`, http.StatusBadRequest)
				return
			}
			f.mu.Lock()
			f.refreshCount++
			f.refreshGrants = append(f.refreshGrants, r.Form.Get("refresh_token"))
			hook, delay := f.refreshHook, f.refreshDelay
			f.mu.Unlock()
			if hook != nil {
				hook()
			}
			if delay > 0 {
				time.Sleep(delay)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.failGrant != "" {
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprintf(w, `{"error":%q}`, f.failGrant)
				return
			}
			now := time.Now().Unix()
			idTok := signJWT(map[string]any{
				"iss": f.srv.URL, "sub": "user-123", "aud": "client_abc",
				"email": "dev@example.com", "iat": now, "exp": now + 3600,
			})
			resp := map[string]any{
				"access_token": f.accessToken,
				"id_token":     idTok,
				"token_type":   "Bearer",
				"expires_in":   3600,
				"scope":        "openid profile email offline_access " + SIWCSharingScope,
			}
			if f.refreshToken != "" {
				resp["refresh_token"] = f.refreshToken
			}
			if f.earliestRefresh != 0 {
				resp["earliest_refresh_at"] = f.earliestRefresh
			}
			_ = json.NewEncoder(w).Encode(resp)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeOpenAI) counts() (int, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refreshCount, append([]string(nil), f.refreshGrants...)
}

func newTestManager(t *testing.T, f *fakeOpenAI) (*SIWCManager, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "chatgpt-accounts.json")
	m := NewSIWCManager(path, f.srv.Client())
	m.issuer = f.srv.URL
	return m, path
}

func seedAccount(t *testing.T, path string, acc Account) {
	t.Helper()
	raw, err := json.MarshalIndent(accountStoreFile{Version: 1, Accounts: []Account{acc}}, "", "  ")
	if err != nil {
		t.Fatalf("marshal seed: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write seed: %v", err)
	}
}

func baseAccount(now time.Time) Account {
	return Account{
		ID: "chatgpt-test1", Subject: "user-123", ClientID: "client_abc",
		Status: "connected", Active: true, SharingEnabled: true,
		AccessToken:  "at_cached",
		RefreshToken: "rt_initial",
		ExpiresAt:    now.Add(time.Hour).UnixMilli(),
		UpdatedAt:    now.UTC(),
	}
}

// L14: earliest_refresh_at must gate refresh attempts while the cached access
// token is still valid, but must not trap an already-expired token.
func TestAccessTokenRespectsEarliestRefreshAt(t *testing.T) {
	f := newFakeOpenAI(t)
	m, path := newTestManager(t, f)
	now := time.Now()

	acc := baseAccount(now)
	acc.ExpiresAt = now.Add(2 * time.Minute).UnixMilli() // inside the 5m refresh window
	acc.EarliestRefreshAt = now.Add(time.Hour).UnixMilli()
	seedAccount(t, path, acc)

	tok, _, err := m.AccessToken(context.Background(), "")
	if err != nil || tok != "at_cached" {
		t.Fatalf("expected cached token before earliest_refresh_at, got %q err=%v", tok, err)
	}
	if n, _ := f.counts(); n != 0 {
		t.Fatalf("refresh attempted before earliest_refresh_at (count=%d)", n)
	}

	// Once the access token is fully expired we must still refresh rather than
	// serve a dead token forever.
	acc.ExpiresAt = now.Add(-time.Minute).UnixMilli()
	seedAccount(t, path, acc)
	tok, _, err = m.AccessToken(context.Background(), "")
	if err != nil || tok != "at_fresh" {
		t.Fatalf("expected refresh after expiry despite earliest_refresh_at, got %q err=%v", tok, err)
	}
	if n, _ := f.counts(); n != 1 {
		t.Fatalf("expected exactly 1 refresh, got %d", n)
	}
}

// L10 (manager half): RefreshAccessToken forces a refresh even when the cached
// token looks valid locally, and dedupes concurrent refreshes of the same stale
// token so the refresh token is not rotated twice (replay detection risk).
func TestRefreshAccessTokenForcedAndDeduped(t *testing.T) {
	f := newFakeOpenAI(t)
	m, path := newTestManager(t, f)
	seedAccount(t, path, baseAccount(time.Now()))

	// Regular AccessToken keeps the cached token (1h validity).
	if tok, _, err := m.AccessToken(context.Background(), ""); err != nil || tok != "at_cached" {
		t.Fatalf("expected cached token, got %q err=%v", tok, err)
	}

	tok, _, err := m.RefreshAccessToken(context.Background(), "", "at_cached")
	if err != nil || tok != "at_fresh" {
		t.Fatalf("forced refresh failed: %q err=%v", tok, err)
	}
	if n, grants := f.counts(); n != 1 || grants[0] != "rt_initial" {
		t.Fatalf("expected 1 refresh with rt_initial, got n=%d grants=%v", n, grants)
	}

	// Concurrent forced refreshes presenting the same stale token must collapse
	// into a single network refresh; everyone gets the rotated token.
	const workers = 5
	var wg sync.WaitGroup
	results := make([]string, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], _, errs[i] = m.RefreshAccessToken(context.Background(), "", "at_cached")
		}(i)
	}
	wg.Wait()
	for i := 0; i < workers; i++ {
		if errs[i] != nil || results[i] != "at_fresh" {
			t.Fatalf("worker %d: tok=%q err=%v", i, results[i], errs[i])
		}
	}
	if n, _ := f.counts(); n != 1 {
		t.Fatalf("concurrent forced refreshes must dedupe (0 or 1 extra refresh), total got %d", n)
	}

	// The rotated refresh token must be persisted for the next cycle.
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), "rt_rotated") {
		t.Fatalf("rotated refresh token not persisted")
	}
}

// A forced refresh that fails with a grant error marks the account
// reauth_required and wipes tokens (existing behavior must hold on the new path).
func TestRefreshAccessTokenGrantErrorMarksReauth(t *testing.T) {
	f := newFakeOpenAI(t)
	f.mu.Lock()
	f.failGrant = "refresh_token_reused"
	f.mu.Unlock()
	m, path := newTestManager(t, f)
	seedAccount(t, path, baseAccount(time.Now()))

	_, sum, err := m.RefreshAccessToken(context.Background(), "", "at_cached")
	if err == nil || sum.Status != "reauth_required" {
		t.Fatalf("expected reauth_required, got status=%q err=%v", sum.Status, err)
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "rt_initial") || strings.Contains(string(raw), "at_cached") {
		t.Fatalf("tokens not wiped after grant error")
	}
}

// M14: the accounts store must be written 0600 inside a 0700 dir via atomic
// rename (tmp.Sync is exercised on every write; fsync durability itself is not
// unit-testable, this guards permissions + atomicity regressions).
func TestWriteLockedPermissionsAndAtomicReplace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions only")
	}
	f := newFakeOpenAI(t)
	m, path := newTestManager(t, f)
	nested := filepath.Join(filepath.Dir(path), "sub", "accounts.json")
	m.path = nested
	seedAccount(t, path, baseAccount(time.Now()))

	accs, err := m.readLocked()
	if err != nil {
		t.Fatalf("readLocked: %v", err)
	}
	if err := m.writeLocked(accs); err != nil {
		t.Fatalf("writeLocked: %v", err)
	}
	fi, err := os.Stat(nested)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("accounts file mode: %v err=%v", fi, err)
	}
	di, err := os.Stat(filepath.Dir(nested))
	if err != nil || di.Mode().Perm() != 0o700 {
		t.Fatalf("accounts dir mode: %v err=%v", di, err)
	}
	entries, _ := os.ReadDir(filepath.Dir(nested))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file after write: %s", e.Name())
		}
	}

	// Symlinked stores must be refused on both read and write.
	link := filepath.Join(filepath.Dir(path), "link.json")
	if err := os.Symlink(path, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	m.path = link
	if _, err := m.readLocked(); err == nil {
		t.Fatalf("readLocked accepted symlink store")
	}
	if err := m.writeLocked(accs); err == nil {
		t.Fatalf("writeLocked accepted symlink store")
	}
}

// M18: BeginSignIn returns immediately, exposes the login URL while pending,
// transitions to success, and rejects a second concurrent flow.
func TestBeginSignInAsyncLifecycle(t *testing.T) {
	f := newFakeOpenAI(t)
	m, _ := newTestManager(t, f)

	// Fail discovery so the flow terminates quickly with an error state.
	m.issuer = "http://127.0.0.1:1" // unreachable
	if st := m.SignInStatus(); st.Status != "idle" {
		t.Fatalf("expected idle before start, got %+v", st)
	}
	st, err := m.BeginSignIn("", false, func(string) error { return nil })
	if err != nil || st.Status != "starting" {
		t.Fatalf("BeginSignIn: st=%+v err=%v", st, err)
	}
	waitStatus(t, m, "error")
	if got := m.SignInStatus(); got.Error == "" || got.LoginURL != "" {
		t.Fatalf("error state must carry message and no login URL: %+v", got)
	}
}

// M18 (success path): a background flow driven by a scripted browser callback
// transitions starting → pending → success and persists the account.
func TestBeginSignInAsyncSuccess(t *testing.T) {
	f := newFakeOpenAI(t)
	m, path := newTestManager(t, f)

	st, err := m.BeginSignIn("", false, func(authURL string) error {
		u, perr := url.Parse(authURL)
		if perr != nil {
			return perr
		}
		q := u.Query()
		f.mu.Lock()
		f.issuedNonce = q.Get("nonce")
		f.mu.Unlock()
		cb := q.Get("redirect_uri") + "?code=auth_code_1&state=" + url.QueryEscape(q.Get("state")) + "&client_id=client_abc"
		go func() {
			resp, gerr := http.Get(cb)
			if gerr == nil {
				resp.Body.Close()
			}
		}()
		return nil
	})
	if err != nil || st.Status != "starting" {
		t.Fatalf("BeginSignIn: st=%+v err=%v", st, err)
	}
	done := waitStatus(t, m, "success")
	if done.Account == nil || done.Account.Email != "dev@example.com" || !done.Account.SharingEnabled {
		t.Fatalf("success state account: %+v", done.Account)
	}
	if done.LoginURL != "" {
		t.Fatalf("loginUrl must be cleared after completion: %+v", done)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), "rt_initial") {
		t.Fatalf("account not persisted: err=%v", err)
	}
	if strings.Contains(fmt.Sprintf("%+v", done), "rt_initial") || strings.Contains(fmt.Sprintf("%+v", done), "at_initial") {
		t.Fatalf("status payload leaks tokens: %+v", done)
	}
	// Slot freed after success: a new flow may start. A failing browser opener
	// no longer ends the flow (headless sign-in stays pending on the manual
	// URL), so prove the slot is free and then cancel it.
	if _, err := m.BeginSignIn("", false, func(string) error { return errors.New("no browser") }); err != nil {
		t.Fatalf("restart after success: %v", err)
	}
	waitStatus(t, m, "pending")
	if !m.CancelSignIn() {
		t.Fatal("CancelSignIn returned false for the restarted flow")
	}
	waitStatus(t, m, "cancelled")
}

func waitStatus(t *testing.T, m *SIWCManager, want string) SignInStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st := m.SignInStatus()
		if st.Status == want {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for status %q, last=%+v", want, st)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// M18 (cancel path): cancelling a pending background flow transitions to
// "cancelled" and frees the slot for a new attempt.
func TestBeginSignInCancelAndRestart(t *testing.T) {
	f := newFakeOpenAI(t)
	m, _ := newTestManager(t, f)

	blocked := make(chan struct{})
	st, err := m.BeginSignIn("", false, func(authURL string) error {
		if authURL == "" || !strings.Contains(authURL, "code_challenge=") {
			t.Errorf("auth URL missing PKCE challenge: %s", authURL)
		}
		close(blocked) // hold the flow in pending without hitting the callback
		return nil
	})
	if err != nil || st.Status != "starting" {
		t.Fatalf("BeginSignIn: st=%+v err=%v", st, err)
	}
	pending := waitStatus(t, m, "pending")
	if pending.LoginURL == "" {
		t.Fatalf("pending state must expose loginUrl: %+v", pending)
	}
	if u, perr := url.Parse(pending.LoginURL); perr != nil || u.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("loginUrl not a PKCE S256 authorization URL: %s", pending.LoginURL)
	}

	// Second attempt while pending is rejected.
	if _, err := m.BeginSignIn("", false, nil); err == nil {
		t.Fatalf("expected already-in-progress error")
	}

	if !m.CancelSignIn() {
		t.Fatalf("CancelSignIn returned false for pending flow")
	}
	waitStatus(t, m, "cancelled")

	// Slot freed: a new flow can start (and be cancelled too). A browser
	// failure keeps it pending for a manual sign-in instead of erroring out.
	if _, err := m.BeginSignIn("", false, func(string) error { return errors.New("browser unavailable") }); err != nil {
		t.Fatalf("restart after cancel: %v", err)
	}
	restarted := waitStatus(t, m, "pending")
	if restarted.LoginURL == "" {
		t.Fatalf("restarted flow must expose the manual sign-in URL: %+v", restarted)
	}
	if !m.CancelSignIn() {
		t.Fatal("CancelSignIn returned false for the restarted flow")
	}
	waitStatus(t, m, "cancelled")
}
