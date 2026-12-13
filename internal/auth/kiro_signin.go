package auth

// Signing in to Kiro from agy-byom, the way the Kiro IDE does: Kiro's sign-in
// page (app.kiro.dev) offers Google, GitHub, AWS Builder ID and IAM Identity
// Center, and sends the browser back to a port on this machine. Google and
// GitHub come back with a code Kiro's auth service trades for tokens; Builder
// ID and Identity Center come back with where to sign in at AWS, which is then
// done with a client registered for it, as the IDE does.
//
// The account signed in here is agy-byom's own, kept in its data directory and
// used before kiro-cli's or the IDE's sign-in.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const kiroSignInTokenFile = "kiro-auth-token.json"

// Where Kiro signs in; vars so tests can answer them.
var (
	kiroPortalURL   = "https://app.kiro.dev"
	kiroAuthService = "https://prod.us-east-1.auth.desktop.kiro.dev"
	kiroOIDC        = func(region string) string { return "https://oidc." + region + ".amazonaws.com" }
	// the ports Kiro's sign-in page sends the browser back to, the IDE's
	kiroCallbackPorts = []int{3128, 4649, 6588, 8008, 9091, 49153, 50153, 51153, 52153, 53153}
	kiroSignInTimeout = 10 * time.Minute
)

// kiroScopes are what the IDE asks AWS for.
var kiroScopes = []string{"codewhisperer:completions", "codewhisperer:analysis", "codewhisperer:conversations",
	"codewhisperer:transformations", "codewhisperer:taskassist"}

// kiroIDEUA is how the IDE names itself to Kiro's auth service.
var kiroIDEUA = func() string {
	h, _ := os.Hostname()
	sum := sha256.Sum256([]byte("agy-byom:" + h))
	return "KiroIDE-1.1.70-" + hex.EncodeToString(sum[:])
}()

// kiroSaved is agy-byom's own Kiro sign-in as it is kept: the IDE's shape,
// with an AWS sign-in's client beside it.
type kiroSaved struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	ExpiresAt    string `json:"expiresAt"`
	AuthMethod   string `json:"authMethod"` // social | IdC
	Provider     string `json:"provider"`   // Google, Github, BuilderId, Enterprise
	Region       string `json:"region,omitempty"`
	ProfileArn   string `json:"profileArn,omitempty"`
	ClientID     string `json:"clientId,omitempty"`
	ClientSecret string `json:"clientSecret,omitempty"`
}

// kiroAccountPath is where agy-byom keeps its own Kiro sign-in, set by the
// server to its config directory and otherwise the default one.
var kiroAccountPath = defaultKiroAccountPath()

func defaultKiroAccountPath() string {
	base := strings.TrimSpace(os.Getenv("AGY_BYOM_CONFIG_DIR"))
	if base == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			home, _ := os.UserHomeDir()
			dir = filepath.Join(home, ".config")
		}
		base = filepath.Join(dir, "agy-byom")
	}
	return filepath.Join(base, "kiro", kiroSignInTokenFile)
}

// SetKiroAccountPath points the Kiro sign-in at the gateway's data directory.
func SetKiroAccountPath(path string) {
	if strings.TrimSpace(path) != "" {
		kiroAccountPath = path
	}
}

// readKiroSaved reads a sign-in made in agy-byom.
func readKiroSaved() (kiroCred, bool) {
	b, err := os.ReadFile(kiroAccountPath)
	if err != nil {
		return kiroCred{}, false
	}
	var t kiroSaved
	if json.Unmarshal(b, &t) != nil || t.AccessToken == "" {
		return kiroCred{}, false
	}
	c := kiroCred{access: t.AccessToken, refresh: t.RefreshToken, region: t.Region, profile: t.ProfileArn,
		provider: t.Provider, clientID: t.ClientID, clientSecret: t.ClientSecret, idePath: kiroAccountPath,
		builderID: strings.EqualFold(t.Provider, "BuilderId")}
	c.expires, _ = time.Parse(time.RFC3339Nano, t.ExpiresAt)
	if c.region == "" {
		c.region = "us-east-1"
	}
	if strings.EqualFold(t.AuthMethod, "IdC") && c.clientID != "" {
		c.method = "idc"
	} else {
		c.method = "social"
	}
	return c, true
}

// KiroSignedIn reports whether agy-byom holds a Kiro sign-in of its own.
func KiroSignedIn() bool {
	_, err := os.Stat(kiroAccountPath)
	return err == nil
}

// SignOutKiro forgets agy-byom's own Kiro sign-in.
func SignOutKiro() error {
	clearKiroAuthCache()
	if err := os.Remove(kiroAccountPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// KiroIdentity is who a Kiro account is and its plan, as Kiro says.
type KiroIdentity struct {
	Email string
	Plan  string
}

// KiroWhoAmI asks Kiro whose the sign-in is.
func KiroWhoAmI(ctx context.Context, a KiroAuth) (KiroIdentity, error) {
	var out struct {
		SubscriptionInfo struct {
			Title string `json:"subscriptionTitle"`
		} `json:"subscriptionInfo"`
		UserInfo struct {
			Email string `json:"email"`
		} `json:"userInfo"`
	}
	q := url.Values{"origin": {"KIRO_CLI"}, "profileArn": {a.Profile}, "resourceType": {"CREDIT"}, "isEmailRequired": {"true"}}
	if err := kiroManagement(ctx, a.Region, a, "Get-Usage-Limits", q, nil, &out); err != nil {
		return KiroIdentity{}, err
	}
	return KiroIdentity{Email: out.UserInfo.Email, Plan: kiroPlanName(out.SubscriptionInfo.Title)}, nil
}

// kiroPlanName is a subscription title as Kiro writes it, said the way plans
// are: "KIRO PRO" -> "Kiro Pro".
func kiroPlanName(title string) string {
	words := strings.Fields(strings.ToLower(title))
	for i, w := range words {
		switch {
		case w == "kiro":
			words[i] = "Kiro"
		case w != "":
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(words, " ")
}

// KiroSignInStatus is where a Kiro sign-in is.
type KiroSignInStatus struct {
	State    string `json:"state"` // idle | waiting | finishing | done | failed | canceled
	URL      string `json:"url,omitempty"`
	Error    string `json:"error,omitempty"`
	Warning  string `json:"warning,omitempty"`
	User     string `json:"user,omitempty"`
	Plan     string `json:"plan,omitempty"`
	SignedIn bool   `json:"signedIn"`
}

// KiroSignIn is agy-byom's one Kiro sign-in at a time.
type KiroSignIn struct {
	mu    sync.Mutex
	st    KiroSignInStatus
	flow  kiroSignInFlow
	ln    net.Listener
	srv   *http.Server
	timer *time.Timer
	// lookupWG counts in-flight callbacks (identity lookups). Cancel() and
	// expire() drain them before returning so the caller may safely change
	// sign-in state (or test globals) afterwards. The drain never holds mu:
	// handleCallback needs mu to finish.
	lookupWG sync.WaitGroup
}

type kiroSignInFlow struct {
	port int
	// an AWS sign-in, once Kiro's page has sent the browser on to it
	region, clientID, clientSecret, provider string
	portalState, portalVerifier              string // the page's own
	awsState, awsVerifier                    string // once it sent the browser on to AWS
}

// NewKiroSignIn returns a sign-in that is not running.
func NewKiroSignIn() *KiroSignIn {
	return &KiroSignIn{st: KiroSignInStatus{State: "idle"}}
}

var ErrKiroSignInBusy = errors.New("a Kiro sign-in is already waiting for the browser")

// Start opens Kiro's sign-in page, to come back to one of the ports it sends
// browsers back to.
func (m *KiroSignIn) Start() (KiroSignInStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.st.State == "waiting" || m.st.State == "finishing" {
		return m.statusLocked(), ErrKiroSignInBusy
	}
	ln, err := kiroListen()
	if err != nil {
		return KiroSignInStatus{}, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	state, verifier := kiroRandomToken(24), kiroRandomToken(48)
	redirect := fmt.Sprintf("http://localhost:%d", port)
	q := url.Values{}
	q.Set("state", state)
	q.Set("code_challenge", kiroPKCE(verifier))
	q.Set("code_challenge_method", "S256")
	q.Set("redirect_uri", redirect)
	q.Set("redirect_from", "KiroIDE")
	m.flow = kiroSignInFlow{port: port, portalState: state, portalVerifier: verifier}
	m.st = KiroSignInStatus{State: "waiting", URL: kiroPortalURL + "/signin?" + q.Encode(), SignedIn: KiroSignedIn()}
	m.ln = ln
	m.srv = &http.Server{Handler: http.HandlerFunc(m.handleCallback), ReadHeaderTimeout: 10 * time.Second}
	srv := m.srv
	go func() { _ = srv.Serve(ln) }()
	m.timer = time.AfterFunc(kiroSignInTimeout, m.expire)
	return m.st, nil
}

func (m *KiroSignIn) statusLocked() KiroSignInStatus {
	st := m.st
	st.SignedIn = KiroSignedIn()
	return st
}

// Status is where the sign-in is now.
func (m *KiroSignIn) Status() KiroSignInStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.statusLocked()
}

// Cancel stops a sign-in that is still waiting.
func (m *KiroSignIn) Cancel() KiroSignInStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.st.State == "waiting" || m.st.State == "finishing" {
		m.st = KiroSignInStatus{State: "canceled", SignedIn: KiroSignedIn()}
		m.stopLocked()
		m.drainCallbacksLocked()
	}
	return m.statusLocked()
}

func (m *KiroSignIn) expire() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.st.State == "waiting" || m.st.State == "finishing" {
		m.st = KiroSignInStatus{State: "failed", Error: "the Kiro sign-in timed out; start it again", SignedIn: KiroSignedIn()}
		m.stopLocked()
		m.drainCallbacksLocked()
	}
}

// drainCallbacksLocked waits (without mu, bounded) for callbacks still in
// flight, so a caller that changes sign-in state after Cancel()/expire()
// cannot race a late identity lookup reading that state.
func (m *KiroSignIn) drainCallbacksLocked() {
	m.mu.Unlock()
	done := make(chan struct{})
	go func() {
		m.lookupWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(15 * time.Second): // identity lookups time out at 12s
	}
	m.mu.Lock()
}

func (m *KiroSignIn) stopLocked() {
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	if m.srv != nil {
		_ = m.srv.Close()
		m.srv = nil
	}
	if m.ln != nil {
		_ = m.ln.Close()
		m.ln = nil
	}
}

// stopLaterLocked closes the callback server after the browser has its page.
func (m *KiroSignIn) stopLaterLocked() {
	timer, srv, ln := m.timer, m.srv, m.ln
	m.timer, m.srv, m.ln = nil, nil, nil
	stop := func() {
		if timer != nil {
			timer.Stop()
		}
		if srv != nil {
			_ = srv.Close()
		}
		if ln != nil {
			_ = ln.Close()
		}
	}
	time.AfterFunc(200*time.Millisecond, stop)
}

// claim takes the sign-in from "waiting" to "finishing"; false when something
// else already has.
func (m *KiroSignIn) claim() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.st.State != "waiting" {
		return false
	}
	m.st.State = "finishing"
	return true
}

// fail ends the sign-in with an error.
func (m *KiroSignIn) fail(msg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.st.State != "waiting" && m.st.State != "finishing" {
		return
	}
	m.st = KiroSignInStatus{State: "failed", Error: msg, SignedIn: KiroSignedIn()}
	m.stopLaterLocked()
}

func kiroListen() (net.Listener, error) {
	var last error
	for _, p := range kiroCallbackPorts {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err == nil {
			return ln, nil
		}
		last = err
	}
	if last == nil {
		last = errors.New("no callback port configured")
	}
	return nil, fmt.Errorf("the ports Kiro's sign-in comes back to are all busy; close the Kiro IDE's sign-in and try again (%v)", last)
}

// handleCallback is the browser back from Kiro's page, or from AWS's.
func (m *KiroSignIn) handleCallback(w http.ResponseWriter, r *http.Request) {
	// The answer carries an authorization code: never let a proxy or the
	// browser's back/forward cache keep it.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	m.lookupWG.Add(1)
	defer m.lookupWG.Done()
	m.mu.Lock()
	port := m.flow.port
	m.mu.Unlock()
	// Only this machine's browser may deliver a callback: a page on any other
	// origin could otherwise POST here (DNS rebinding / cross-site form).
	if r.Method != http.MethodGet || !kiroCallbackHostOK(r.Host, port) {
		http.NotFound(w, r)
		return
	}
	switch r.URL.Path {
	case "/oauth/callback", "/signin/callback":
	default:
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	m.mu.Lock()
	st := m.st
	flow := m.flow
	m.mu.Unlock()
	if st.State != "waiting" {
		kiroSignInPage(w, false, "This sign-in is over", "Start it again from BYOM Studio.")
		return
	}
	fail := func(msg string) {
		kiroSignInPage(w, false, "Sign-in didn't finish", msg)
		m.fail(msg)
	}
	if e := q.Get("error"); e != "" {
		msg := q.Get("error_description")
		if msg == "" {
			msg = e
		}
		fail(msg)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var saved kiroSaved
	switch {
	case flow.awsState != "" && q.Get("state") == flow.awsState:
		// back from AWS
		if q.Get("code") == "" {
			fail("AWS sent back no code")
			return
		}
		if !m.claim() {
			kiroSignInPage(w, false, "This sign-in is already finishing", "BYOM Studio shows the account when it's done.")
			return
		}
		var tok struct {
			AccessToken  string `json:"accessToken"`
			RefreshToken string `json:"refreshToken"`
			ExpiresIn    int    `json:"expiresIn"`
		}
		err := kiroSignInPost(ctx, kiroOIDC(flow.region)+"/token", map[string]string{"clientId": flow.clientID, "clientSecret": flow.clientSecret,
			"grantType": "authorization_code", "redirectUri": kiroAWSRedirect(flow.port), "code": q.Get("code"), "codeVerifier": flow.awsVerifier}, &tok)
		if err == nil && tok.AccessToken == "" {
			err = errors.New("AWS sent back no token")
		}
		if err != nil {
			m.fail(err.Error())
			kiroSignInPage(w, false, "Sign-in didn't finish", err.Error())
			return
		}
		saved = kiroSaved{AccessToken: tok.AccessToken, RefreshToken: tok.RefreshToken, ExpiresAt: kiroExpiry(tok.ExpiresIn),
			AuthMethod: "IdC", Provider: flow.provider, Region: flow.region, ClientID: flow.clientID, ClientSecret: flow.clientSecret}
	case q.Get("state") != flow.portalState:
		kiroSignInPage(w, false, "This link isn't from BYOM Studio's sign-in", "Start it again from BYOM Studio.")
		return
	default:
		switch opt := q.Get("login_option"); opt {
		case "google", "github":
			if q.Get("code") == "" {
				fail("Kiro sent back no code")
				return
			}
			if !m.claim() {
				kiroSignInPage(w, false, "This sign-in is already finishing", "BYOM Studio shows the account when it's done.")
				return
			}
			var tok struct {
				AccessToken  string `json:"accessToken"`
				RefreshToken string `json:"refreshToken"`
				ProfileArn   string `json:"profileArn"`
				ExpiresIn    int    `json:"expiresIn"`
			}
			err := kiroSignInPost(ctx, kiroAuthService+"/oauth/token", map[string]string{"code": q.Get("code"),
				"code_verifier": flow.portalVerifier, "redirect_uri": fmt.Sprintf("http://localhost:%d", flow.port) + r.URL.Path + "?login_option=" + opt}, &tok)
			if err == nil && tok.AccessToken == "" {
				err = errors.New("Kiro sent back no token")
			}
			if err != nil {
				m.fail(err.Error())
				kiroSignInPage(w, false, "Sign-in didn't finish", err.Error())
				return
			}
			provider := map[string]string{"google": "Google", "github": "Github"}[opt]
			saved = kiroSaved{AccessToken: tok.AccessToken, RefreshToken: tok.RefreshToken, ExpiresAt: kiroExpiry(tok.ExpiresIn),
				AuthMethod: "social", Provider: provider, Region: "us-east-1", ProfileArn: tok.ProfileArn}
		case "builderid", "awsidc", "internal":
			// on to AWS, with a client registered for this sign-in
			issuer, region := q.Get("issuer_url"), q.Get("idc_region")
			if issuer == "" || region == "" {
				fail("Kiro's page didn't say where to sign in at AWS")
				return
			}
			var reg struct {
				ClientID     string `json:"clientId"`
				ClientSecret string `json:"clientSecret"`
			}
			err := kiroSignInPost(ctx, kiroOIDC(region)+"/client/register", map[string]any{"clientName": "Kiro IDE", "clientType": "public",
				"scopes": kiroScopes, "grantTypes": []string{"authorization_code", "refresh_token"},
				"redirectUris": []string{"http://127.0.0.1/oauth/callback"}, "issuerUrl": issuer}, &reg)
			if err == nil && reg.ClientID == "" {
				err = errors.New("AWS registered no client")
			}
			if err != nil {
				fail(err.Error())
				return
			}
			state, verifier := kiroRandomToken(24), kiroRandomToken(48)
			m.mu.Lock()
			m.flow.region, m.flow.clientID, m.flow.clientSecret = region, reg.ClientID, reg.ClientSecret
			m.flow.provider = map[string]string{"builderid": "BuilderId", "awsidc": "Enterprise", "internal": "Internal"}[opt]
			m.flow.awsState, m.flow.awsVerifier = state, verifier
			m.mu.Unlock()
			a := url.Values{}
			a.Set("response_type", "code")
			a.Set("client_id", reg.ClientID)
			a.Set("redirect_uri", kiroAWSRedirect(flow.port))
			a.Set("scopes", strings.Join(kiroScopes, ","))
			a.Set("state", state)
			a.Set("code_challenge", kiroPKCE(verifier))
			a.Set("code_challenge_method", "S256")
			http.Redirect(w, r, kiroOIDC(region)+"/authorize?"+a.Encode(), http.StatusFound)
			return
		case "external_idp":
			fail("BYOM Studio can't sign in with a company's own identity provider yet; run `kiro-cli login`, and the Kiro provider uses that sign-in")
			return
		default:
			fail(fmt.Sprintf("Kiro's page came back with a sign-in BYOM Studio doesn't know (%q)", opt))
			return
		}
	}
	if err := saveKiroSignIn(saved); err != nil {
		m.fail(err.Error())
		kiroSignInPage(w, false, "Sign-in didn't finish", err.Error())
		return
	}
	clearKiroAuthCache()
	user, plan, warning := kiroSignInIdentity(ctx)
	m.mu.Lock()
	if m.st.State != "finishing" {
		// Cancel() or expire() ended the flow while Kiro was being asked who
		// signed in. That verdict stands; "done" must not overwrite it.
		m.mu.Unlock()
		kiroSignInPage(w, false, "This sign-in is over", "Start it again from BYOM Studio.")
		return
	}
	m.st = KiroSignInStatus{State: "done", User: user, Plan: plan, Warning: warning, SignedIn: true}
	m.stopLaterLocked()
	m.mu.Unlock()
	who := user
	if who == "" {
		who = "your Kiro account"
	}
	kiroSignInPage(w, true, "You're signed in", who+" is added to BYOM Studio. You can close this tab.")
}

// kiroSignInIdentity names the account that just signed in, best effort: a
// sign-in can be valid while Kiro still has no profile for it.
func kiroSignInIdentity(ctx context.Context) (user, plan, warning string) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	a, err := KiroAuthFor(ctx, "", false)
	if err != nil {
		return "", "", err.Error()
	}
	id, err := KiroWhoAmI(ctx, a)
	if err != nil {
		return "", "", err.Error()
	}
	return id.Email, id.Plan, a.SaveError
}

func saveKiroSignIn(saved kiroSaved) error {
	path := kiroAccountPath
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(saved, "", "  ")
	return writeFileAtomic(path, append(b, '\n'), 0o600)
}

func kiroAWSRedirect(port int) string {
	return fmt.Sprintf("http://127.0.0.1:%d/oauth/callback", port)
}

// kiroCallbackHostOK accepts only the loopback host this sign-in listens on.
// Kiro's page sends the browser to http://localhost:<port>, AWS's to
// http://127.0.0.1:<port>, so both names are valid for the flow's own port.
func kiroCallbackHostOK(host string, port int) bool {
	if port <= 0 {
		return false
	}
	h, p, err := net.SplitHostPort(host)
	if err != nil {
		// A browser may omit the port for :80; the flow never listens there.
		h = host
		p = ""
	}
	if p != strconv.Itoa(port) {
		return false
	}
	switch strings.ToLower(strings.Trim(h, "[]")) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

func kiroExpiry(in int) string {
	if in <= 0 {
		in = 3600
	}
	return time.Now().Add(time.Duration(in) * time.Second).UTC().Format(time.RFC3339Nano)
}

func kiroPKCE(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func kiroRandomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// kiroSignInPost posts JSON to Kiro's auth service or AWS's sign-in.
func kiroSignInPost(ctx context.Context, u string, body any, dst any) error {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", kiroIDEUA)
	res, err := kiroClient().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode/100 != 2 {
		var e struct {
			Message          string `json:"message"`
			Error            string `json:"error"`
			ErrorDescription string `json:"error_description"`
		}
		_ = json.Unmarshal(out, &e)
		msg := e.ErrorDescription
		if msg == "" {
			msg = e.Message
		}
		if msg == "" {
			msg = e.Error
		}
		if msg == "" {
			msg = http.StatusText(res.StatusCode)
		}
		return fmt.Errorf("the sign-in was refused (%d): %s", res.StatusCode, msg)
	}
	return json.Unmarshal(out, dst)
}

func kiroSignInPage(w http.ResponseWriter, ok bool, title, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	state := "error"
	if ok {
		state = "ok"
	}
	_, _ = io.WriteString(w, "<!doctype html><meta charset=\"utf-8\"><title>"+html.EscapeString(title)+"</title>"+
		"<body style=\"font:15px -apple-system,BlinkMacSystemFont,Segoe UI,sans-serif;padding:40px;max-width:560px;margin:auto\">"+
		"<h2 data-state=\""+state+"\">"+html.EscapeString(title)+"</h2><p>"+html.EscapeString(msg)+"</p></body>")
}
