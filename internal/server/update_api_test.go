package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"agy-byom/internal/antigravity"
	"agy-byom/internal/config"
	"agy-byom/internal/telemetry"
	"agy-byom/internal/version"
)

func newUpdateTestServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return New(store, telemetry.NewStore(filepath.Join(dir, "data")))
}

// pointUpdateCheckerAt redirects the server's update checker to a local test
// endpoint so no test ever talks to GitHub.
func pointUpdateCheckerAt(t *testing.T, srv *Server, apiURL string, client *http.Client, ttl time.Duration) {
	t.Helper()
	srv.updateChecker = version.NewUpdateCheckerWithConfig(version.Version, apiURL, client, ttl)
}

func TestOverviewIncludesCachedUpdateInfo(t *testing.T) {
	srv := newUpdateTestServer(t)
	release := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v9.9.9","html_url":"https://example.test/releases/v9.9.9"}`))
	}))
	defer release.Close()
	pointUpdateCheckerAt(t, srv, release.URL, release.Client(), time.Hour)

	// Warm the cache so the overview has something meaningful to report.
	srv.updateChecker.Refresh(t.Context())

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil)
	req.Host = "127.0.0.1:24180"
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Version string             `json:"version"`
		Update  version.UpdateInfo `json:"update"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if out.Update.CurrentVersion != version.Version {
		t.Fatalf("unexpected update.currentVersion: %q", out.Update.CurrentVersion)
	}
	if !out.Update.UpdateAvailable {
		t.Fatalf("expected updateAvailable=true: %+v", out.Update)
	}
	if out.Update.LatestVersion != "9.9.9" {
		t.Fatalf("unexpected update.latestVersion: %q", out.Update.LatestVersion)
	}
}

func TestOverviewUpdateInfoNeverBlocksOnNetwork(t *testing.T) {
	srv := newUpdateTestServer(t)
	release := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Simulate a slow/hanging GitHub: the overview must not wait for it.
		time.Sleep(3 * time.Second)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v9.9.9"}`))
	}))
	defer release.Close()
	pointUpdateCheckerAt(t, srv, release.URL, release.Client(), time.Hour)

	start := time.Now()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil)
	req.Host = "127.0.0.1:24180"
	srv.Handler().ServeHTTP(rec, req)
	elapsed := time.Since(start)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if elapsed > 2*time.Second {
		t.Fatalf("overview blocked on the update endpoint for %s", elapsed)
	}
}

func TestUpdateCheckEndpointReturnsInfo(t *testing.T) {
	srv := newUpdateTestServer(t)
	release := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v9.9.9","html_url":"https://example.test/releases/v9.9.9"}`))
	}))
	defer release.Close()
	pointUpdateCheckerAt(t, srv, release.URL, release.Client(), time.Hour)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/update/check", nil)
	req.Host = "127.0.0.1:24180"
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var out version.UpdateInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode update check response: %v", err)
	}
	if !out.UpdateAvailable {
		t.Fatalf("expected updateAvailable=true: %+v", out)
	}
	if out.LatestVersion != "9.9.9" {
		t.Fatalf("unexpected latestVersion %q", out.LatestVersion)
	}
	if out.CurrentVersion != version.Version {
		t.Fatalf("unexpected currentVersion %q", out.CurrentVersion)
	}
}

func TestUpdateCheckEndpointFailsOpenOnUpstreamError(t *testing.T) {
	srv := newUpdateTestServer(t)
	release := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer release.Close()
	pointUpdateCheckerAt(t, srv, release.URL, release.Client(), time.Hour)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/update/check", nil)
	req.Host = "127.0.0.1:24180"
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 even when the upstream fails, got %d: %s", rec.Code, rec.Body.String())
	}
	var out version.UpdateInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode update check response: %v", err)
	}
	if out.UpdateAvailable {
		t.Fatalf("expected no update on upstream failure: %+v", out)
	}
	if out.Error == "" {
		t.Fatal("expected the failure to be reported in the error field")
	}
}

func TestUpdateCheckEndpointGuards(t *testing.T) {
	srv := newUpdateTestServer(t)
	release := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name":"v9.9.9"}`))
	}))
	defer release.Close()
	pointUpdateCheckerAt(t, srv, release.URL, release.Client(), time.Hour)

	// GET is not allowed.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/update/check", nil)
	req.Host = "127.0.0.1:24180"
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET, got %d: %s", rec.Code, rec.Body.String())
	}

	// Non-loopback Host is blocked like the other admin endpoints.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/update/check", nil)
	req.Host = "evil.example.com:24180"
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for a non-loopback Host, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestUpdateCheckDisabledSkipsNetwork(t *testing.T) {
	t.Setenv(version.UpdateCheckEnvVar, "1")
	srv := newUpdateTestServer(t)
	release := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("update check must not hit the network when disabled")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer release.Close()
	pointUpdateCheckerAt(t, srv, release.URL, release.Client(), time.Hour)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/update/check", nil)
	req.Host = "127.0.0.1:24180"
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var out version.UpdateInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode update check response: %v", err)
	}
	if out.UpdateAvailable {
		t.Fatalf("expected no update when disabled: %+v", out)
	}
	if out.Error == "" {
		t.Fatal("expected the disabled state to be described")
	}
}

func TestUpdateCheckAutoStartDisabledUnderTest(t *testing.T) {
	// The gateway must never perform real GitHub calls from unit tests.
	if updateCheckAutoStartEnabled() {
		t.Fatal("background update checks must stay disabled while running tests")
	}
}

func TestStartUpdateCheckerIsNoopWhenDisabled(t *testing.T) {
	t.Setenv(version.UpdateCheckEnvVar, "yes")
	srv := newUpdateTestServer(t)
	release := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("StartUpdateChecker must not hit the network when disabled")
	}))
	defer release.Close()
	pointUpdateCheckerAt(t, srv, release.URL, release.Client(), 50*time.Millisecond)

	srv.StartUpdateChecker(t.Context())
	time.Sleep(150 * time.Millisecond)
}

func TestStartUpdateCheckerRefreshesInBackground(t *testing.T) {
	srv := newUpdateTestServer(t)
	release := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v9.9.9"}`))
	}))
	defer release.Close()
	pointUpdateCheckerAt(t, srv, release.URL, release.Client(), 50*time.Millisecond)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv.StartUpdateChecker(ctx)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if srv.updateChecker.Cached().UpdateAvailable {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("background update check never populated the cache")
}

func TestUpdateStatusZeroNetworkIOAndFields(t *testing.T) {
	srv := newUpdateTestServer(t)
	release := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("GET /api/v1/update/status must never hit the network")
	}))
	defer release.Close()
	pointUpdateCheckerAt(t, srv, release.URL, release.Client(), time.Hour)

	srv.SetShutdownFunc(func() {})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/update/status", nil)
	req.Host = "127.0.0.1:24180"
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var out struct {
		OK             bool                 `json:"ok"`
		CurrentVersion string               `json:"currentVersion"`
		Build          version.BuildInfo    `json:"build"`
		Update         version.UpdateInfo   `json:"update"`
		Config         config.UpdateConfig  `json:"config"`
		OfficialRepo   string               `json:"officialRepo"`
		InProgress     bool                 `json:"inProgress"`
		LastError      string               `json:"lastError"`
		LastResult     *version.ApplyResult `json:"lastResult"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode update status: %v", err)
	}
	if !out.OK {
		t.Fatalf("expected ok=true, got %+v", out)
	}
	if out.CurrentVersion != version.Version {
		t.Fatalf("currentVersion = %q, want %q", out.CurrentVersion, version.Version)
	}
	if out.OfficialRepo != version.DefaultUpdateRepo {
		t.Fatalf("officialRepo = %q, want %q", out.OfficialRepo, version.DefaultUpdateRepo)
	}
	if out.Config.Mode != config.DefaultUpdateMode || out.Config.CheckIntervalHours != config.DefaultUpdateCheckIntervalHours {
		t.Fatalf("unexpected update config: %+v", out.Config)
	}
	if out.InProgress {
		t.Fatal("expected inProgress=false initially")
	}
	if out.Build.Version == "" || out.Build.Origin == "" {
		t.Fatalf("expected populated build info, got %+v", out.Build)
	}
}

func TestUpdateApplyRejectsRepoOverridesAndUnknownFields(t *testing.T) {
	srv := newUpdateTestServer(t)
	srv.stageUpdateFn = func(context.Context, version.ApplyOptions) (version.ApplyResult, error) {
		t.Fatal("stageUpdateFn must not be called on rejected payload")
		return version.ApplyResult{}, nil
	}

	cases := []struct {
		name    string
		body    string
		wantMsg string
	}{
		{
			name:    "lowercase repository",
			body:    `{"repository":"evil/fork"}`,
			wantMsg: "repository override is not permitted over HTTP",
		},
		{
			name:    "mixed-case Repo",
			body:    `{"Repo":"evil/fork"}`,
			wantMsg: "repository override is not permitted over HTTP",
		},
		{
			name:    "uppercase REPOSITORY",
			body:    `{"REPOSITORY":"evil/fork","force":true}`,
			wantMsg: "repository override is not permitted over HTTP",
		},
		{
			name:    "unknown field",
			body:    `{"extra":true}`,
			wantMsg: "invalid request body",
		},
		{
			name:    "wrong type for force",
			body:    `{"force":"yes"}`,
			wantMsg: "invalid request body",
		},
		{
			name:    "non-object JSON",
			body:    `["force"]`,
			wantMsg: "JSON object",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/update/apply", strings.NewReader(tc.body))
			req.Host = "127.0.0.1:24180"
			req.Header.Set("Content-Type", "application/json")
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.wantMsg) {
				t.Fatalf("expected error containing %q, got %s", tc.wantMsg, rec.Body.String())
			}
		})
	}
}

func TestUpdateApplyConcurrentConflict(t *testing.T) {
	srv := newUpdateTestServer(t)
	entered := make(chan struct{})
	release := make(chan struct{})

	srv.stageUpdateFn = func(ctx context.Context, opts version.ApplyOptions) (version.ApplyResult, error) {
		close(entered)
		<-release
		return version.ApplyResult{
			CurrentVersion: version.Version,
			LatestVersion:  version.Version,
			TargetVersion:  version.Version,
			Repo:           opts.Repo,
			UpToDate:       true,
		}, nil
	}

	var wg sync.WaitGroup
	wg.Add(1)
	firstRec := httptest.NewRecorder()
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/update/apply", strings.NewReader(`{}`))
		req.Host = "127.0.0.1:24180"
		req.Header.Set("Content-Type", "application/json")
		srv.Handler().ServeHTTP(firstRec, req)
	}()

	<-entered

	// While first apply is in flight, a second apply must get 409 Conflict.
	secondRec := httptest.NewRecorder()
	secondReq := httptest.NewRequest(http.MethodPost, "/api/v1/update/apply", strings.NewReader(`{}`))
	secondReq.Host = "127.0.0.1:24180"
	secondReq.Header.Set("Content-Type", "application/json")
	srv.Handler().ServeHTTP(secondRec, secondReq)
	if secondRec.Code != http.StatusConflict {
		close(release)
		wg.Wait()
		t.Fatalf("expected 409 Conflict for concurrent apply, got %d: %s", secondRec.Code, secondRec.Body.String())
	}

	// Status should report inProgress=true while in flight.
	statusRec := httptest.NewRecorder()
	statusReq := httptest.NewRequest(http.MethodGet, "/api/v1/update/status", nil)
	statusReq.Host = "127.0.0.1:24180"
	srv.Handler().ServeHTTP(statusRec, statusReq)
	if !strings.Contains(statusRec.Body.String(), `"inProgress":true`) {
		t.Fatalf("expected inProgress=true while apply is running: %s", statusRec.Body.String())
	}

	close(release)
	wg.Wait()

	if firstRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from first apply, got %d: %s", firstRec.Code, firstRec.Body.String())
	}
	if srv.updateInFlight.Load() {
		t.Fatal("expected updateInFlight to reset after apply completes")
	}
}

func TestUpdateApplyUpToDateShortCircuits(t *testing.T) {
	srv := newUpdateTestServer(t)
	helperCalled := false
	srv.stageUpdateFn = func(_ context.Context, opts version.ApplyOptions) (version.ApplyResult, error) {
		if opts.Repo != version.DefaultUpdateRepo {
			t.Fatalf("opts.Repo = %q, want %q", opts.Repo, version.DefaultUpdateRepo)
		}
		if opts.Force {
			t.Fatal("expected Force=false")
		}
		return version.ApplyResult{
			CurrentVersion: version.Version,
			LatestVersion:  version.Version,
			TargetVersion:  version.Version,
			Repo:           opts.Repo,
			UpToDate:       true,
		}, nil
	}
	srv.launchFinishUpdateFn = func(string, []string) error {
		helperCalled = true
		return nil
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/update/apply", strings.NewReader(`{}`))
	req.Host = "127.0.0.1:24180"
	req.Header.Set("Content-Type", "application/json")
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if helperCalled {
		t.Fatal("launchFinishUpdateFn must not be called when already up to date")
	}
	var out struct {
		OK       bool                `json:"ok"`
		UpToDate bool                `json:"upToDate"`
		Result   version.ApplyResult `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !out.OK || !out.UpToDate || !out.Result.UpToDate {
		t.Fatalf("unexpected upToDate response: %+v", out)
	}
}

func TestUpdateApplyForceReinstallAndDetachedHelperArgs(t *testing.T) {
	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "cli-settings.json")
	t.Setenv("HOME", dir)

	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Antigravity.SettingsPath = settingsPath
	cfg.Providers = []config.ProviderConfig{{
		ID:       "p1",
		Name:     "P1",
		Enabled:  true,
		API:      "openai-compatible",
		BaseURL:  "https://api.example.com",
		AuthType: "apiKey",
		APIKey:   config.NewSecret("sk-test"),
		Models:   []config.ModelConfig{{ID: "m1", Alias: "m1", Name: "M1", Enabled: true}},
	}}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("store.Save: %v", err)
	}
	// Mark CLI settings.json as containing the synced model so GetSyncStatus(cfg).Active() is true.
	desired := antigravity.BuildCustomModelsList(cfg)
	if len(desired) == 0 {
		t.Fatal("expected desired synced model")
	}
	settingsJSON, err := json.Marshal(map[string]any{
		"customModelsConfig": map[string]any{
			"customModels": desired,
		},
	})
	if err != nil {
		t.Fatalf("marshal settings.json: %v", err)
	}
	if err := os.WriteFile(settingsPath, settingsJSON, 0o600); err != nil {
		t.Fatalf("write settings.json: %v", err)
	}

	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	srv.serviceInstalledFn = func() bool { return true }

	stagedPath := filepath.Join(dir, ".agy-byom-stage-123")
	targetPath := filepath.Join(dir, "agy-byom")
	var gotOpts version.ApplyOptions
	var gotExe string
	var gotArgs []string

	srv.stageUpdateFn = func(_ context.Context, opts version.ApplyOptions) (version.ApplyResult, error) {
		gotOpts = opts
		return version.ApplyResult{
			CurrentVersion: version.Version,
			LatestVersion:  version.Version,
			TargetVersion:  version.Version,
			ReleaseURL:     "https://github.com/minhdevtry/agy-byom/releases/tag/v" + version.Version,
			Repo:           opts.Repo,
			StagedPath:     stagedPath,
			BinaryPath:     targetPath,
			UpToDate:       true, // Force=true must still proceed to launch helper
		}, nil
	}
	srv.launchFinishUpdateFn = func(exe string, args []string) error {
		gotExe = exe
		gotArgs = append([]string(nil), args...)
		return nil
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/update/apply", strings.NewReader(`{"force":true}`))
	req.Host = "127.0.0.1:24180"
	req.Header.Set("Content-Type", "application/json")
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if !gotOpts.Force || gotOpts.Repo != version.DefaultUpdateRepo {
		t.Fatalf("unexpected StageRelease opts: %+v", gotOpts)
	}
	if gotExe == "" {
		t.Fatal("expected helper executable to be passed")
	}
	if len(gotArgs) == 0 || gotArgs[0] != "_finish-update" {
		t.Fatalf("expected _finish-update subcommand, got args: %v", gotArgs)
	}
	for _, wantPair := range [][2]string{
		{"--staged", stagedPath},
		{"--target", targetPath},
		{"--config", store.Path()},
	} {
		idx := slices.Index(gotArgs, wantPair[0])
		if idx < 0 || idx+1 >= len(gotArgs) || gotArgs[idx+1] != wantPair[1] {
			t.Fatalf("missing %s %s in helper args: %v", wantPair[0], wantPair[1], gotArgs)
		}
	}
	if !slices.Contains(gotArgs, "--pid") || !slices.Contains(gotArgs, "--sync") || !slices.Contains(gotArgs, "--restart") {
		t.Fatalf("expected --pid, --sync, and --restart in helper args: %v", gotArgs)
	}

	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out["ok"] != true || out["applying"] != true || out["restartScheduled"] != true {
		t.Fatalf("unexpected apply response: %+v", out)
	}

	// Without an installed background service, omit --restart and report restartScheduled=false.
	srv.serviceInstalledFn = func() bool { return false }
	gotArgs = nil
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/update/apply", strings.NewReader(`{"force":true}`))
	req2.Host = "127.0.0.1:24180"
	req2.Header.Set("Content-Type", "application/json")
	srv.Handler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 without service, got %d: %s", rec2.Code, rec2.Body.String())
	}
	if slices.Contains(gotArgs, "--restart") {
		t.Fatalf("unexpected --restart when no service is installed: %v", gotArgs)
	}
	var out2 map[string]any
	if err := json.Unmarshal(rec2.Body.Bytes(), &out2); err != nil {
		t.Fatalf("decode response2: %v", err)
	}
	if out2["restartScheduled"] != false {
		t.Fatalf("restartScheduled = %v, want false when no service is installed", out2["restartScheduled"])
	}
}

func TestStoreSaveReconfiguresUpdateChecker(t *testing.T) {
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))

	if !srv.UpdateChecker().Enabled() || srv.UpdateChecker().TTL() != 6*time.Hour {
		t.Fatalf("unexpected initial checker state: enabled=%v ttl=%s", srv.UpdateChecker().Enabled(), srv.UpdateChecker().TTL())
	}

	cfg := store.Get()
	cfg.Update = config.UpdateConfig{Mode: "off", CheckIntervalHours: 12}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("store.Save (off): %v", err)
	}
	if srv.UpdateChecker().Enabled() || srv.UpdateChecker().TTL() != 12*time.Hour {
		t.Fatalf("expected checker disabled with 12h TTL after Save, got enabled=%v ttl=%s", srv.UpdateChecker().Enabled(), srv.UpdateChecker().TTL())
	}

	cfg.Update = config.UpdateConfig{Mode: "notify", CheckIntervalHours: 24}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("store.Save (notify): %v", err)
	}
	if !srv.UpdateChecker().Enabled() || srv.UpdateChecker().TTL() != 24*time.Hour {
		t.Fatalf("expected checker enabled with 24h TTL after Save, got enabled=%v ttl=%s", srv.UpdateChecker().Enabled(), srv.UpdateChecker().TTL())
	}
}

func TestStudioPreludeMapsUpdateRoutes(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise the Studio prelude")
	}
	srv := newUpdateTestServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/studio", nil)
	req.Host = "127.0.0.1:24180"
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /studio status = %d: %s", rec.Code, rec.Body.String())
	}
	html := rec.Body.String()
	const marker = "<script>"
	idx := strings.Index(html, marker)
	endIdx := strings.Index(html[idx:], "</script>")
	if idx < 0 || endIdx < 0 {
		t.Fatal("missing injected studioPrelude script")
	}
	prelude := html[idx+len(marker) : idx+endIdx]

	js := `
const vm = require('vm'), assert = require('assert');
const calls = [];
const window = { fetch: (url, opts) => { calls.push([url, opts]); return Promise.resolve(); } };
vm.runInNewContext(process.argv[1], { window });
window.sidecar.fetch('/api/update/status', { method: 'GET' });
window.sidecar.fetch('/api/update/check', { method: 'POST', body: '{}' });
window.sidecar.fetch('/api/update/apply', { method: 'POST', body: '{"force":false}' });
assert.deepStrictEqual(calls.map(c => c[0]), ['/api/v1/update/status', '/api/v1/update/check', '/api/v1/update/apply']);
`
	cmd := exec.Command(node, "-e", js, prelude)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Studio prelude update route mapping failed: %v\n%s", err, out)
	}
}

func TestStudioUpdateCardControlsAndApplyFlow(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to exercise the Studio update card")
	}
	script := `
const fs = require('fs'), vm = require('vm'), assert = require('assert');
const html = fs.readFileSync(process.argv[1], 'utf8');
const mjs = fs.readFileSync(process.argv[2], 'utf8');

// Verify sidecar proxy update routes and timeouts.
assert.ok(mjs.includes("app.api('/api/update/status'"), 'missing /api/update/status sidecar route');
assert.ok(mjs.includes("20000), 'POST'") && mjs.includes("/api/v1/update/check"), 'missing 20000ms /api/update/check sidecar route');
assert.ok(mjs.includes("120000), 'POST'") && mjs.includes("/api/v1/update/apply"), 'missing 120000ms /api/update/apply sidecar route');

// Verify update card markup and absence of any repository input field.
const cardStart = html.indexOf('id="update-card"');
assert.ok(cardStart >= 0, 'missing #update-card');
const cardEnd = html.indexOf('</section>', cardStart);
const cardHTML = html.slice(cardStart, cardEnd);
for (const id of ['update-version-badge', 'update-card-release', 'btn-check-update', 'btn-apply-update', 'update-status-line', 'update-mode', 'update-interval-hours', 'update-details', 'update-force', 'update-build-meta']) {
  assert.ok(cardHTML.includes('id="' + id + '"'), 'missing #' + id + ' in update card');
}
assert.ok(!/repo/i.test(cardHTML.replace('officialRepo', '').replace('Repo:', '')), 'update card must not expose a repository input field');

const source = html.match(/<script>([\s\S]*?)<\/script>/)[1].replace(/\binit\(\);\s*$/, '');
const makeClassList = () => ({ classes: new Set(['hidden']), toggle(c, force) { if (force === undefined) { if (this.classes.has(c)) this.classes.delete(c); else this.classes.add(c); } else if (force) this.classes.add(c); else this.classes.delete(c); } });
const elements = {};
const ids = ['rt-default','rt-flash','rt-flash-lite','rt-pro','rt-bg-model','rt-mm-model','rt-bg-guard','rt-bg-effort','rt-compaction-effort','rt-mm-route','rt-fallback-enabled','rt-fallback-order','rt-prompt-cache','rt-subagent-enabled','gd-rpm','gd-concurrent','gd-breaker-limit','gd-breaker-cooldown','gd-retries','srv-port','srv-allow-lan','agy-settings-path','agy-prefix','agy-ide-settings-path','agy-unlock-orch','agy-enable-trim','update-mode','update-interval-hours','update-force','update-version-badge','update-status-line','update-card-release','update-apply-status','btn-apply-update','btn-check-update','update-build-meta'];
for (const id of ids) elements['#' + id] = { id, value: '', checked: false, disabled: false, textContent: '', href: '', type: id === 'update-force' ? 'checkbox' : 'text', classList: makeClassList(), closest: () => null };
const doc = { activeElement: null, querySelector: (s) => elements[s] || null, querySelectorAll: () => [], addEventListener() {}, removeEventListener() {} };

const apiCalls = [];
let confirmNext = false;
const ctx = {
  console,
  setInterval: () => {},
  setTimeout: () => {},
  document: doc,
  window: {},
  location: { search: '' },
  URLSearchParams,
  fetch: async (url, opts) => {
    apiCalls.push({ url, method: opts.method, body: opts.body ? JSON.parse(opts.body) : null });
    if (url === '/api/update/apply') return { ok: true, status: 200, json: async () => ({ ok: true, applying: true, targetVersion: '9.9.9' }) };
    if (url === '/api/update/status') return { ok: true, status: 200, json: async () => ({ ok: true, currentVersion: '1.5.1', officialRepo: 'minhdevtry/agy-byom', build: { origin: 'release', vcsRevision: 'abcdef1234' }, inProgress: false }) };
    return { ok: true, status: 200, json: async () => ({}) };
  },
};
vm.runInNewContext(source + '\nfillSelect = (el, value) => { el.value = value; }; renderSubagentRoutingForm = () => {}; toast = () => {}; globalThis.test = { state, renderRoutingForm, collectRoutingAndSync, renderUpdateStatusLine, applyUpdate };', ctx);
ctx.confirmAction = async () => confirmNext;
const { state, renderRoutingForm, collectRoutingAndSync, renderUpdateStatusLine, applyUpdate } = ctx.test;

state.config = { providers: [], routing: {}, guardrails: {}, server: {}, antigravity: {}, update: { mode: 'off', checkIntervalHours: 24 } };
state.updateStatus = { ok: true, currentVersion: '1.5.1', officialRepo: 'minhdevtry/agy-byom', build: { origin: 'release', vcsRevision: 'abcdef1234' }, inProgress: false };
renderRoutingForm();
assert.strictEqual(elements['#update-mode'].value, 'off');
assert.strictEqual(String(elements['#update-interval-hours'].value), '24');

elements['#update-mode'].value = 'notify';
elements['#update-interval-hours'].value = '12';
collectRoutingAndSync();
assert.strictEqual(state.config.update.mode, 'notify');
assert.strictEqual(state.config.update.checkIntervalHours, 12);

renderUpdateStatusLine({ currentVersion: '1.5.1', latestVersion: '9.9.9', updateAvailable: true, releaseUrl: 'https://example.test/v9.9.9' });
assert.strictEqual(elements['#update-version-badge'].textContent, 'v1.5.1');
assert.ok(elements['#update-build-meta'].textContent.includes('release') && elements['#update-build-meta'].textContent.includes('abcdef1') && elements['#update-build-meta'].textContent.includes('minhdevtry/agy-byom'));

(async () => {
  // Cancelled confirmAction must NOT call /api/update/apply.
  confirmNext = false;
  await applyUpdate();
  assert.strictEqual(apiCalls.length, 0);

  // Confirmed apply with force checked must POST { force: true } and keep button disabled while restart is scheduled.
  confirmNext = true;
  elements['#update-force'].checked = true;
  await applyUpdate();
  assert.strictEqual(apiCalls[0].url, '/api/update/apply');
  assert.deepStrictEqual(apiCalls[0].body, { force: true });
  assert.strictEqual(elements['#btn-apply-update'].disabled, true);
  assert.strictEqual(state.updateApplying, true);
})().catch((e) => { console.error(e); process.exitCode = 1; });
`
	cmd := exec.Command(node, "-e", script, "../../plugin/sidecars/byom_studio/ui.html", "../../plugin/sidecars/byom_studio/main.mjs")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Studio update card test failed: %v\n%s", err, out)
	}
}
