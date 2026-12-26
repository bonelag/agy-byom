package main

import (
	"strings"
	"testing"
	"time"
)

var appNow = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

func ago(d time.Duration) time.Time { return appNow.Add(-d) }

func appProc(started time.Time, gatewayEnv bool) appProcess {
	return appProcess{PID: 42, Flavor: "hub", Started: started, EnvKnown: true, HasGatewayEnv: gatewayEnv}
}

func okFetch(at time.Time) appFetch {
	return appFetch{At: at, UserAgent: "antigravity/2.38.0 linux", Status: 200, InjectedModels: 49, Count: 3}
}

func TestEvaluateApp(t *testing.T) {
	cases := []struct {
		name       string
		in         appInput
		want       appStatus
		hintHas    string
		wantFailed bool
	}{
		{"healthy", appInput{Procs: []appProcess{appProc(ago(3*time.Hour), true)}, ProcsInspectable: true,
			Fetches: []appFetch{okFetch(ago(3 * time.Hour))}, FetchesAvailable: true, GatewayStarted: ago(5 * time.Hour), Expected: 9}, appOK, "", false},
		{"app started without the gateway env", appInput{Procs: []appProcess{appProc(ago(time.Hour), false)}, ProcsInspectable: true,
			FetchesAvailable: true, GatewayStarted: ago(5 * time.Hour), Expected: 9}, appNoEnv, "Quit", true},
		{"running but never asked the gateway", appInput{Procs: []appProcess{appProc(ago(time.Hour), true)}, ProcsInspectable: true,
			Fetches: []appFetch{okFetch(ago(4 * time.Hour))}, FetchesAvailable: true, GatewayStarted: ago(5 * time.Hour), Expected: 9}, appNoRequest, "hardcod", true},
		{"gateway restarted after the app", appInput{Procs: []appProcess{appProc(ago(3*time.Hour), true)}, ProcsInspectable: true,
			FetchesAvailable: true, GatewayStarted: ago(time.Hour), Expected: 9}, appUnknown, "restarted", false},
		{"google refused the catalog", appInput{Procs: []appProcess{appProc(ago(time.Hour), true)}, ProcsInspectable: true,
			Fetches:          []appFetch{{At: ago(50 * time.Minute), UserAgent: "antigravity/2.38.0", Status: 401, Count: 1}},
			FetchesAvailable: true, GatewayStarted: ago(5 * time.Hour), Expected: 9}, appUpstream, "401", true},
		{"answered but nothing injected", appInput{Procs: []appProcess{appProc(ago(time.Hour), true)}, ProcsInspectable: true,
			Fetches:          []appFetch{{At: ago(50 * time.Minute), UserAgent: "antigravity/2.38.0", Status: 200, InjectedModels: 0, Count: 1}},
			FetchesAvailable: true, GatewayStarted: ago(5 * time.Hour), Expected: 9}, appEmptyCatalog, "sync-antigravity", true},
		{"app not running", appInput{ProcsInspectable: true, FetchesAvailable: true, GatewayStarted: ago(5 * time.Hour), Expected: 9}, appNotRunning, "", false},
		{"old gateway cannot report", appInput{Procs: []appProcess{appProc(ago(time.Hour), true)}, ProcsInspectable: true,
			FetchesAvailable: false, Expected: 9}, appUnknown, "restart", false},
		{"nothing enabled", appInput{Procs: []appProcess{appProc(ago(time.Hour), true)}, ProcsInspectable: true,
			FetchesAvailable: true, Expected: 0}, appIdle, "", false},
		{"no process info, recent good fetch", appInput{ProcsInspectable: false,
			Fetches: []appFetch{okFetch(ago(2 * time.Minute))}, FetchesAvailable: true, GatewayStarted: ago(time.Hour), Expected: 9}, appOK, "", false},
		{"no process info, no fetch on record", appInput{ProcsInspectable: false,
			FetchesAvailable: true, GatewayStarted: ago(time.Hour), Expected: 9}, appNoRequest, "reopen", false},
	}
	for _, c := range cases {
		got := evaluateApp(c.in, appNow)
		if got.Status != c.want {
			t.Errorf("%s: status %v, want %v (%+v)", c.name, got.Status, c.want, got)
			continue
		}
		if c.hintHas != "" && !strings.Contains(strings.ToLower(got.Hint), strings.ToLower(c.hintHas)) {
			t.Errorf("%s: hint %q should mention %q", c.name, got.Hint, c.hintHas)
		}
		if got.Failed != c.wantFailed {
			t.Errorf("%s: Failed=%v, want %v", c.name, got.Failed, c.wantFailed)
		}
	}
}

const cliUA = "antigravity/cli/1.5.31 (aidev_client; os_type=linux; arch=amd64; auth_method=consumer)"

func TestEvaluateAppIgnoresCLIRequests(t *testing.T) {
	// agy-byom verify itself runs `agy models`, so CLI requests must never
	// count as proof that the desktop App got its catalog.
	in := appInput{Procs: []appProcess{appProc(ago(time.Hour), true)}, ProcsInspectable: true, FetchesAvailable: true,
		GatewayStarted: ago(5 * time.Hour), Expected: 9,
		Fetches: []appFetch{{At: ago(time.Minute), UserAgent: cliUA, Status: 200, InjectedModels: 49, Count: 2}}}
	got := evaluateApp(in, appNow)
	if got.Status != appNoRequest || !got.Failed {
		t.Fatalf("only CLI requests on record must not count for the App: %+v", got)
	}
}

func TestEvaluateAppCLISuccessDoesNotHideAppFailure(t *testing.T) {
	in := appInput{ProcsInspectable: false, FetchesAvailable: true, GatewayStarted: ago(time.Hour), Expected: 9,
		Fetches: []appFetch{
			{At: ago(time.Minute), UserAgent: cliUA, Status: 200, InjectedModels: 49, Count: 1},
			{At: ago(30 * time.Minute), UserAgent: "antigravity/2.38.0", Status: 401, Count: 1},
		}}
	got := evaluateApp(in, appNow)
	if got.Status != appUpstream {
		t.Fatalf("the CLI's good request must not hide the App's failure: %+v", got)
	}
}

// Reported on Windows with Antigravity IDE 2.10 (#84, #85): started from the
// Start menu, the IDE window's main process asked the gateway (via the
// jetski.cloudCodeUrl setting) while the hub that fills the picker asked Google.
func TestEvaluateAppIgnoresIDEWindowRequest(t *testing.T) {
	const ideMainUA = "antigravity/2.10.0 windows/amd64 google-api-nodejs-client/10.3.0"
	const hubUA = "antigravity/hub/2.40.1 (aidev_client; os_type=windows; arch=amd64; cl=1044443475)"
	in := appInput{ProcsInspectable: false, FetchesAvailable: true, GatewayStarted: ago(time.Hour), Expected: 9,
		Fetches: []appFetch{{At: ago(time.Minute), UserAgent: ideMainUA, Status: 200, InjectedModels: 26, Count: 1}}}
	got := evaluateApp(in, appNow)
	if got.Status != appNoRequest || !got.Failed || !strings.Contains(got.Hint, "restart-antigravity") {
		t.Fatalf("the IDE window's request must not count as the picker's: %+v", got)
	}

	in.Fetches = append(in.Fetches, appFetch{At: ago(2 * time.Minute), UserAgent: hubUA, Status: 200, InjectedModels: 26, Count: 1})
	if got := evaluateApp(in, appNow); got.Status != appOK || got.Fetch.UserAgent != hubUA {
		t.Fatalf("the hub's request is the one that counts: %+v", got)
	}
}

func TestParseLanguageServerFlags(t *testing.T) {
	cmd := "/x/language_server\x00--standalone\x00--override_ide_name\x00antigravity\x00--subclient_type\x00hub\x00--override_ide_version\x002.38.0"
	if got := languageServerFlavor(cmd); got != "antigravity hub 2.38.0" {
		t.Fatalf("flavor %q", got)
	}
}

func TestHasGatewayEnv(t *testing.T) {
	env := "A=1\x00CLOUD_CODE_URL=http://127.0.0.1:24180/\x00B=2"
	if !envHasGateway(env, "http://127.0.0.1:24180") {
		t.Fatal("trailing slash must still match")
	}
	if envHasGateway("CLOUD_CODE_URL=http://other:1", "http://127.0.0.1:24180") || envHasGateway("A=1", "http://127.0.0.1:24180") {
		t.Fatal("wrong or missing CLOUD_CODE_URL must not match")
	}
}
