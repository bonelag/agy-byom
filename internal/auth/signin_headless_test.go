package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// A headless box (SSH, systemd --user, no DISPLAY) has no browser to open. The
// callback server must stay up and the URL must be surfaced so the user can
// finish the sign-in from another machine's browser.
func TestSignInSurvivesBrowserOpenFailure(t *testing.T) {
	f := newFakeOpenAI(t)
	m, path := newTestManager(t, f)

	urlCh := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		_, err := m.StartSignIn(context.Background(), "", false, func(string) error {
			return errHeadlessNoBrowser
		}, func(u string) { urlCh <- u })
		done <- err
	}()

	// The URL is published before the opener runs; receiving it proves the
	// flow is already waiting on the callback server.
	var manualURL string
	select {
	case manualURL = <-urlCh:
	case <-time.After(5 * time.Second):
		t.Fatal("sign-in never published the manual URL")
	}
	u, err := url.Parse(manualURL)
	if err != nil {
		t.Fatalf("manual URL: %v", err)
	}
	q := u.Query()
	f.mu.Lock()
	f.issuedNonce = q.Get("nonce")
	f.mu.Unlock()

	select {
	case err := <-done:
		t.Fatalf("sign-in aborted on browser failure instead of waiting: %v", err)
	default:
	}

	cb := q.Get("redirect_uri") + "?code=auth_code_1&state=" + url.QueryEscape(q.Get("state")) + "&client_id=client_abc"
	resp, err := http.Get(cb)
	if err != nil {
		t.Fatalf("manual callback: %v", err)
	}
	resp.Body.Close()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("sign-in after manual callback: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("sign-in never completed after the manual callback")
	}
	accounts := readStoreAccounts(t, path)
	if len(accounts) != 1 || accounts[0].Email != "dev@example.com" {
		t.Fatalf("account not persisted: %+v", accounts)
	}
}

var errHeadlessNoBrowser = &headlessBrowserError{}

type headlessBrowserError struct{}

func (*headlessBrowserError) Error() string {
	return "exec: \"xdg-open\": executable file not found in $PATH"
}

// BeginSignIn keeps the manual URL available while pending even when the
// browser could not be opened, so BYOM Studio can render the sign-in link.
func TestBeginSignInKeepsManualURLWhenBrowserFails(t *testing.T) {
	f := newFakeOpenAI(t)
	m, _ := newTestManager(t, f)

	if _, err := m.BeginSignIn("", false, func(string) error { return errHeadlessNoBrowser }); err != nil {
		t.Fatalf("BeginSignIn: %v", err)
	}
	st := waitStatus(t, m, "pending")
	if st.LoginURL == "" || !strings.Contains(st.LoginURL, "code_challenge=") {
		t.Fatalf("pending state must expose the manual sign-in URL: %+v", st)
	}
	if st.Error != "" {
		t.Fatalf("browser failure must not be reported as a sign-in error: %+v", st)
	}
	if !m.CancelSignIn() {
		t.Fatal("CancelSignIn returned false")
	}
	waitStatus(t, m, "cancelled")
}

// The Kiro callback carries an authorization code: only GET from this machine's
// loopback host is accepted, and the answer is never cached.
func TestKiroCallbackRejectsNonGetAndForeignHost(t *testing.T) {
	env := setupKiroSignIn(t)
	u, _ := env.start(t)
	q := u.Query()
	cb := q.Get("redirect_uri") + "/oauth/callback?login_option=google&code=gcode&state=" + url.QueryEscape(q.Get("state"))

	req, err := http.NewRequest(http.MethodPost, cb, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := env.browser.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("POST callback status = %d, want 404", res.StatusCode)
	}
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("callback missing Cache-Control: no-store (%q)", res.Header.Get("Cache-Control"))
	}
	if st := env.mgr.Status(); st.State != "waiting" {
		t.Fatalf("POST callback ended the flow: %+v", st)
	}

	req, err = http.NewRequest(http.MethodGet, cb, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "evil.example.com"
	res, err = env.browser.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign Host callback status = %d, want 404", res.StatusCode)
	}
	if st := env.mgr.Status(); st.State != "waiting" {
		t.Fatalf("foreign Host callback ended the flow: %+v", st)
	}

	// The loopback names Kiro and AWS actually redirect to both work.
	for _, host := range []string{"localhost", "127.0.0.1"} {
		parsed, _ := url.Parse(cb)
		req, err = http.NewRequest(http.MethodGet, cb, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host + ":" + parsed.Port()
		res, err = env.browser.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body := make([]byte, 4096)
		n, _ := res.Body.Read(body)
		res.Body.Close()
		if res.StatusCode != http.StatusOK || !strings.Contains(string(body[:n]), "signed in") {
			t.Fatalf("Host %s callback = %d %s", host, res.StatusCode, body[:n])
		}
		if st := env.mgr.Status(); st.State != "done" {
			t.Fatalf("Host %s did not complete the sign-in: %+v", host, st)
		}
		// Restart for the next host: the flow is single-use.
		env.mgr.Cancel()
		u, _ = env.start(t)
		q = u.Query()
		cb = q.Get("redirect_uri") + "/oauth/callback?login_option=google&code=gcode&state=" + url.QueryEscape(q.Get("state"))
	}
}

func TestKiroCallbackServerHasReadHeaderTimeout(t *testing.T) {
	env := setupKiroSignIn(t)
	env.start(t)
	env.mgr.mu.Lock()
	srv := env.mgr.srv
	env.mgr.mu.Unlock()
	if srv == nil || srv.ReadHeaderTimeout <= 0 {
		t.Fatalf("callback server has no ReadHeaderTimeout: %+v", srv)
	}
	env.mgr.Cancel()
}

// Cancel()/expire() while the identity lookup is in flight must not be
// overwritten by a late "done".
func TestKiroSignInCancelDuringIdentityLookupWins(t *testing.T) {
	env := setupKiroSignIn(t)
	// Hold the Get-Usage-Limits answer so the flow sits in "finishing".
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/Get-Usage-Limits") {
			<-release
			_ = json.NewEncoder(w).Encode(map[string]any{
				"subscriptionInfo": map[string]string{"subscriptionTitle": "Kiro Pro"},
				"userInfo":         map[string]string{"email": "late@example.com"},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer slow.Close()
	defer close(release)
	oldMgmt := kiroManagementURL
	kiroManagementURL = func(string) string { return slow.URL + "/" }
	defer func() { kiroManagementURL = oldMgmt }()

	u, _ := env.start(t)
	q := u.Query()
	*env.challenge = q.Get("code_challenge")
	cb := q.Get("redirect_uri") + "/oauth/callback?login_option=google&code=gcode&state=" + url.QueryEscape(q.Get("state"))
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		res, err := env.browser.Get(cb)
		if err == nil {
			res.Body.Close()
		}
	}()

	deadline := time.Now().Add(5 * time.Second)
	for env.mgr.Status().State != "finishing" {
		if time.Now().After(deadline) {
			t.Fatalf("flow never reached finishing: %+v", env.mgr.Status())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if st := env.mgr.Cancel(); st.State != "canceled" {
		t.Fatalf("Cancel during finishing = %+v", st)
	}
	<-finished
	if st := env.mgr.Status(); st.State != "canceled" {
		t.Fatalf("late identity lookup overwrote canceled with %+v", st)
	}
}

// Same guard for the timeout path.
func TestKiroSignInExpireDuringIdentityLookupWins(t *testing.T) {
	env := setupKiroSignIn(t)
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/Get-Usage-Limits") {
			<-release
			_ = json.NewEncoder(w).Encode(map[string]any{"userInfo": map[string]string{"email": "late@example.com"}})
			return
		}
		http.NotFound(w, r)
	}))
	defer slow.Close()
	defer close(release)
	oldMgmt := kiroManagementURL
	kiroManagementURL = func(string) string { return slow.URL + "/" }
	defer func() { kiroManagementURL = oldMgmt }()

	u, _ := env.start(t)
	q := u.Query()
	*env.challenge = q.Get("code_challenge")
	cb := q.Get("redirect_uri") + "/oauth/callback?login_option=google&code=gcode&state=" + url.QueryEscape(q.Get("state"))
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		res, err := env.browser.Get(cb)
		if err == nil {
			res.Body.Close()
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for env.mgr.Status().State != "finishing" {
		if time.Now().After(deadline) {
			t.Fatalf("flow never reached finishing: %+v", env.mgr.Status())
		}
		time.Sleep(5 * time.Millisecond)
	}
	env.mgr.expire()
	if st := env.mgr.Status(); st.State != "failed" {
		t.Fatalf("expire during finishing = %+v", st)
	}
	<-finished
	if st := env.mgr.Status(); st.State != "failed" || !strings.Contains(st.Error, "timed out") {
		t.Fatalf("late identity lookup overwrote the timeout: %+v", st)
	}
}

func TestKiroCallbackHostOK(t *testing.T) {
	cases := []struct {
		host string
		port int
		want bool
	}{
		{"localhost:3128", 3128, true},
		{"127.0.0.1:3128", 3128, true},
		{"[::1]:3128", 3128, true},
		{"LOCALHOST:3128", 3128, true},
		{"localhost:4649", 3128, false},
		{"evil.example.com:3128", 3128, false},
		{"127.0.0.1.evil.com:3128", 3128, false},
		{"localhost", 3128, false},
		{"localhost:3128", 0, false},
	}
	for _, c := range cases {
		if got := kiroCallbackHostOK(c.host, c.port); got != c.want {
			t.Errorf("kiroCallbackHostOK(%q, %d) = %v, want %v", c.host, c.port, got, c.want)
		}
	}
}
