package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agy-byom/internal/antigravity"
)

// TestDoctorLaunchdFieldPlatformShape pins the doctor --json contract added
// with the LaunchAgent health checks: a "launchd" key is always present,
// null on non-darwin, an object on darwin. On macOS runners the object
// reflects the (absent) agent of the runner user, so only the shape is
// asserted, never live pid/runs values.
func TestDoctorLaunchdFieldPlatformShape(t *testing.T) {
	home := cliEnv(t)
	srv := doctorGateway(t, `{"ok":true}`, http.StatusOK)
	defer srv.Close()
	cfgPath := writeVault(t, home, portOf(t, srv.URL), nil)

	stdout, _, err := runCLI(t, func() error { return cmdDoctor([]string{"--config", cfgPath, "--json"}) })
	if err != nil {
		t.Fatalf("doctor --json: %v (%s)", err, stdout)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stdout), &raw); err != nil {
		t.Fatalf("doctor output not JSON: %v (%s)", err, stdout)
	}
	launchd, ok := raw["launchd"]
	if !ok {
		t.Fatalf("doctor --json missing launchd key: %s", stdout)
	}
	if runtime.GOOS != "darwin" {
		if string(launchd) != "null" {
			t.Fatalf("launchd must be null on %s, got %s", runtime.GOOS, launchd)
		}
		return
	}
	var st struct {
		PlistPath   string `json:"plistPath"`
		PlistExists bool   `json:"plistExists"`
		Loaded      bool   `json:"loaded"`
	}
	if err := json.Unmarshal(launchd, &st); err != nil {
		t.Fatalf("launchd object malformed: %v (%s)", err, launchd)
	}
	if st.PlistPath == "" {
		t.Fatalf("launchd object missing plistPath: %s", launchd)
	}
}

// TestDoctorTrustStoreFieldIsAlwaysPresent pins that the read-only trust
// store probe never disappears from doctor --json: on non-darwin it reports
// checked=false rather than being omitted.
func TestDoctorTrustStoreFieldIsAlwaysPresent(t *testing.T) {
	home := cliEnv(t)
	srv := doctorGateway(t, `{"ok":true}`, http.StatusOK)
	defer srv.Close()
	cfgPath := writeVault(t, home, portOf(t, srv.URL), nil)

	stdout, _, err := runCLI(t, func() error { return cmdDoctor([]string{"--config", cfgPath, "--json"}) })
	if err != nil {
		t.Fatalf("doctor --json: %v (%s)", err, stdout)
	}
	var out struct {
		TrustStore antigravity.TrustStoreStatus `json:"trustStore"`
	}
	if jerr := json.Unmarshal([]byte(stdout), &out); jerr != nil {
		t.Fatalf("doctor --json: %v (%s)", jerr, stdout)
	}
	if runtime.GOOS != "darwin" && out.TrustStore.Checked {
		t.Fatalf("trust store probe must be unchecked on %s: %+v", runtime.GOOS, out.TrustStore)
	}
}

// TestDoctorSurfacesGatewayUpdateWithoutFailing checks that a pending
// update is surfaced in doctor (JSON + human) without ever changing the
// doctor exit status.
func TestDoctorSurfacesGatewayUpdateWithoutFailing(t *testing.T) {
	home := cliEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			_, _ = io.WriteString(w, "ok")
		case "/api/v1/overview":
			_, _ = io.WriteString(w, `{"update":{"currentVersion":"1.4.1","latestVersion":"9.9.9","updateAvailable":true,"releaseUrl":"https://example.test/v9.9.9"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cfgPath := writeVault(t, home, portOf(t, srv.URL), nil)

	stdout, _, err := runCLI(t, func() error { return cmdDoctor([]string{"--config", cfgPath, "--json"}) })
	if err != nil {
		t.Fatalf("a pending update must not fail doctor: %v (%s)", err, stdout)
	}
	var out struct {
		OK     bool `json:"ok"`
		Update struct {
			LatestVersion   string `json:"latestVersion"`
			UpdateAvailable bool   `json:"updateAvailable"`
		} `json:"update"`
	}
	if jerr := json.Unmarshal([]byte(stdout), &out); jerr != nil {
		t.Fatalf("doctor --json: %v (%s)", jerr, stdout)
	}
	if !out.Update.UpdateAvailable || out.Update.LatestVersion != "9.9.9" {
		t.Fatalf("doctor did not surface the update block: %s", stdout)
	}

	stdout, _, err = runCLI(t, func() error { return cmdDoctor([]string{"--config", cfgPath}) })
	if err != nil {
		t.Fatalf("human doctor must not fail on a pending update: %v", err)
	}
	if !strings.Contains(stdout, "Update available") {
		t.Fatalf("human doctor did not print the update notice: %s", stdout)
	}
}

// TestDoctorOfflineNeverBlocksOnUpdate checks that an offline gateway does not
// make doctor hang or fail differently: the update probe is skipped entirely.
func TestDoctorOfflineNeverBlocksOnUpdate(t *testing.T) {
	home := cliEnv(t)
	cfgPath := writeVault(t, home, closedGatewayPort(t), nil)
	stdout, _, err := runCLI(t, func() error { return cmdDoctor([]string{"--config", cfgPath, "--json"}) })
	if err == nil {
		t.Fatal("doctor must fail when the gateway is offline")
	}
	var out map[string]any
	if jerr := json.Unmarshal([]byte(stdout), &out); jerr != nil {
		t.Fatalf("doctor --json: %v (%s)", jerr, stdout)
	}
	if _, ok := out["update"]; ok {
		t.Fatalf("an offline gateway must not report an update block: %v", out)
	}
}

// TestLaunchAgentLinesReportsStillLoadedJobWithoutPlist guards the fix for
// the "not installed" lie: a job that is STILL LOADED must be reported as
// loaded even when its plist file has disappeared.
func TestLaunchAgentLinesReportsStillLoadedJobWithoutPlist(t *testing.T) {
	lines := launchAgentLines(&antigravity.LaunchAgentStatus{
		PlistPath:   "/Users/u/Library/LaunchAgents/io.agy.byom.plist",
		PlistExists: false,
		Loaded:      true,
		State:       "running",
		PID:         4242,
		Runs:        7,
	})
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "STILL loaded") {
		t.Fatalf("a loaded job without a plist must be reported as loaded: %s", joined)
	}
	if strings.Contains(joined, "Not installed") {
		t.Fatalf("a loaded job must not be reported as not installed: %s", joined)
	}
	if !strings.Contains(joined, "running") || !strings.Contains(joined, "pid=4242") {
		t.Fatalf("the loaded job state is missing: %s", joined)
	}
}

// TestLaunchAgentLinesOmitsLastExitWhenNeverExited guards the fix for the
// "lastExit=0" lie: launchctl prints "last exit code = (never exited)" for a
// job that never ran to completion, which must not be reported as exit 0.
func TestLaunchAgentLinesOmitsLastExitWhenNeverExited(t *testing.T) {
	lines := launchAgentLines(&antigravity.LaunchAgentStatus{
		PlistPath:   "/tmp/io.agy.byom.plist",
		PlistExists: true,
		PlistValid:  true,
		Loaded:      true,
		State:       "running",
		PID:         99,
		Runs:        3,
		HasLastExit: false,
	})
	joined := strings.Join(lines, "\n")
	if strings.Contains(joined, "lastExit=") {
		t.Fatalf("lastExit must not be printed for a job that never exited: %s", joined)
	}

	lines = launchAgentLines(&antigravity.LaunchAgentStatus{
		PlistPath:    "/tmp/io.agy.byom.plist",
		PlistExists:  true,
		PlistValid:   true,
		Loaded:       true,
		State:        "running",
		PID:          99,
		Runs:         3,
		HasLastExit:  true,
		LastExitCode: 1,
	})
	joined = strings.Join(lines, "\n")
	if !strings.Contains(joined, "lastExit=1") {
		t.Fatalf("a real exit code must be reported: %s", joined)
	}
}

// TestLaunchAgentLinesPlistLintSkippedIsANote guards the fix for the
// "plutil not available" case: a skipped lint is a note, not a lint failure.
func TestLaunchAgentLinesPlistLintSkippedIsANote(t *testing.T) {
	for _, msg := range []string{
		"plutil not available; lint skipped",
		"lint skipped: plutil not found",
	} {
		lines := launchAgentLines(&antigravity.LaunchAgentStatus{
			PlistPath:   "/tmp/io.agy.byom.plist",
			PlistExists: true,
			PlistValid:  false,
			PlistError:  msg,
			Loaded:      true,
			State:       "running",
		})
		joined := strings.Join(lines, "\n")
		if strings.Contains(joined, "Plist failed lint") {
			t.Fatalf("a skipped lint must not be reported as a lint failure (%s): %s", msg, joined)
		}
		if !strings.Contains(joined, "lint skipped") {
			t.Fatalf("a skipped lint must be reported as a note (%s): %s", msg, joined)
		}
	}

	lines := launchAgentLines(&antigravity.LaunchAgentStatus{
		PlistPath:   "/tmp/io.agy.byom.plist",
		PlistExists: true,
		PlistValid:  false,
		PlistError:  "plist file is malformed",
		Loaded:      true,
		State:       "running",
	})
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "Plist failed lint") {
		t.Fatalf("a real lint failure must be reported: %s", joined)
	}
}

// TestDoctorTrustStoreBundlePathFollowsTheVault guards the fix for the
// bundle lookup: the trust store gap must be measured against the vault the
// gateway actually serves (serve --config wins over AGY_BYOM_CONFIG_DIR).
func TestDoctorTrustStoreBundlePathFollowsTheVault(t *testing.T) {
	// AGY_BYOM_CONFIG_DIR must not win over the vault the gateway serves.
	t.Setenv("AGY_BYOM_CONFIG_DIR", filepath.Join("/env", "dir"))
	vault := filepath.Join("/custom", "config.json")
	got := doctorTrustStoreBundlePath(vault)
	want := filepath.Join(antigravity.DefaultCertsDir("/custom"), "ca-bundle.pem")
	if got != want {
		t.Fatalf("bundle path = %q, want %q", got, want)
	}
	if strings.Contains(got, "AGY_BYOM_CONFIG_DIR") || strings.Contains(got, string(filepath.Separator)+"env") {
		t.Fatalf("bundle path must not depend on the environment: %q", got)
	}
}

// TestTrustStoreLinesSilentWhenNotChecked keeps the non-macOS doctor output
// unchanged: an unprobed platform prints no trust store lines at all.
func TestTrustStoreLinesSilentWhenNotChecked(t *testing.T) {
	if lines := trustStoreLines(antigravity.TrustStoreStatus{Checked: false}); lines != nil {
		t.Fatalf("expected no trust store lines when unchecked, got %v", lines)
	}
	lines := trustStoreLines(antigravity.TrustStoreStatus{
		Checked:         true,
		Available:       true,
		BundleCerts:     120,
		KeychainCerts:   150,
		MissingSubjects: 2,
		MissingSample:   []string{"Example Root CA"},
	})
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "Trust Store") {
		t.Fatalf("trust store summary missing: %s", joined)
	}
	if !strings.Contains(joined, "Example Root CA") {
		t.Fatalf("missing CA sample missing: %s", joined)
	}
}
