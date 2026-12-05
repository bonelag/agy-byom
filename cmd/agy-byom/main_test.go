package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"agy-byom/internal/config"
)

func TestGatewayConfigHTTPErrorTruncatesOnRuneBoundary(t *testing.T) {
	resp := &http.Response{
		StatusCode: http.StatusBadGateway,
		Body:       io.NopCloser(strings.NewReader(`{"error":"` + strings.Repeat("é", 300) + `"}`)),
	}

	err := gatewayConfigHTTPError("GET", resp)
	if !utf8.ValidString(err.Error()) {
		t.Fatalf("error detail is not valid UTF-8: %q", err)
	}
	if got := strings.Count(err.Error(), "é"); got != 256 {
		t.Fatalf("error detail rune count = %d, want 256: %q", got, err)
	}
}

func TestPrintUsageListsUnlockOrchestratorFlag(t *testing.T) {
	stdout, _ := captureSyncCommandOutput(t, func() error {
		printUsage()
		return nil
	})
	for _, want := range []string{"sync-antigravity [--remove] [--unlock-orchestrator]", "install [--sync] [--unlock-orchestrator]"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("usage does not contain %q", want)
		}
	}
}

func TestSyncAntigravityUpdatesRunningGateway(t *testing.T) {
	var gatewayConfig config.Config
	var gatewayConfigMu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			gatewayConfigMu.Lock()
			current := gatewayConfig
			gatewayConfigMu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"config": current})
			return
		}
		var updated config.Config
		if err := json.NewDecoder(r.Body).Decode(&updated); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gatewayConfigMu.Lock()
		gatewayConfig = updated
		gatewayConfigMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()

	cfgPath, initial := configForSyncCommand(t, server.URL)
	gatewayConfig = initial
	_, stderr := captureSyncCommandOutput(t, func() error {
		return cmdSyncAntigravity([]string{"--config", cfgPath, "--unlock-orchestrator"})
	})
	gatewayConfigMu.Lock()
	unlockApplied := gatewayConfig.Antigravity.UnlockOrchestrator
	gatewayConfigMu.Unlock()
	if !unlockApplied {
		t.Fatal("running gateway config did not receive unlock-orchestrator=true")
	}
	if stderr != "" {
		t.Fatalf("unexpected stderr on successful live update: %q", stderr)
	}
	store, err := config.NewStore(cfgPath)
	if err != nil {
		t.Fatalf("reload local config: %v", err)
	}
	if !store.Get().Antigravity.UnlockOrchestrator {
		t.Fatal("local vault did not persist unlock-orchestrator=true")
	}
}

func TestSyncAntigravityReportsGatewayGETFailure(t *testing.T) {
	var postCount int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			postCount++
		}
		http.Error(w, `{"error":"gateway unavailable"}`, http.StatusBadGateway)
	}))
	defer server.Close()

	cfgPath, _ := configForSyncCommand(t, server.URL)
	_, stderr := captureSyncCommandOutput(t, func() error {
		return cmdSyncAntigravity([]string{"--config", cfgPath, "--unlock-orchestrator"})
	})

	if postCount != 0 {
		t.Fatalf("POST count = %d after GET failure; want no POST", postCount)
	}
	if !strings.Contains(stderr, "502") || !strings.Contains(stderr, "saved locally") {
		t.Fatalf("expected actionable local-save warning with HTTP status, got %q", stderr)
	}
}

func TestSyncAntigravityRejectsGatewayResponseWithoutConfig(t *testing.T) {
	var postCount int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			postCount++
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"error":"unexpected response"}`)
	}))
	defer server.Close()

	cfgPath, _ := configForSyncCommand(t, server.URL)
	_, stderr := captureSyncCommandOutput(t, func() error {
		return cmdSyncAntigravity([]string{"--config", cfgPath, "--unlock-orchestrator"})
	})

	if postCount != 0 {
		t.Fatalf("POST count = %d after missing config; want no POST", postCount)
	}
	if !strings.Contains(stderr, "config") || !strings.Contains(stderr, "saved locally") {
		t.Fatalf("expected warning for missing gateway config, got %q", stderr)
	}
}

func TestSyncAntigravityReportsGatewayPOSTFailure(t *testing.T) {
	var cfg config.Config
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"config": cfg})
			return
		}
		http.Error(w, `{"error":"config rejected"}`, http.StatusServiceUnavailable)
	}))
	defer server.Close()

	cfgPath, initial := configForSyncCommand(t, server.URL)
	cfg = initial
	_, stderr := captureSyncCommandOutput(t, func() error {
		return cmdSyncAntigravity([]string{"--config", cfgPath, "--unlock-orchestrator"})
	})

	if !strings.Contains(stderr, "503") || !strings.Contains(stderr, "saved locally") {
		t.Fatalf("expected actionable local-save warning with HTTP status, got %q", stderr)
	}
}

func TestSyncAntigravityRemoveDoesNotPersistUnlockFlag(t *testing.T) {
	dir := t.TempDir()
	isolateSyncCommandEnvironment(t, dir)
	cfgPath := filepath.Join(dir, "config.json")
	store, err := config.NewStore(cfgPath)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Antigravity.SettingsPath = filepath.Join(dir, "missing-settings.json")
	cfg.Server.Host = "127.0.0.1"
	cfg.Server.Port = 65534
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	if _, stderr := captureSyncCommandOutput(t, func() error {
		return cmdSyncAntigravity([]string{"--config", cfgPath, "--remove", "--unlock-orchestrator"})
	}); !strings.Contains(strings.ToLower(stderr), "ignoring --unlock-orchestrator") {
		t.Fatalf("expected explicit warning that --unlock-orchestrator is ignored with --remove, got %q", stderr)
	}

	loaded, err := config.NewStore(cfgPath)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if loaded.Get().Antigravity.UnlockOrchestrator {
		t.Fatal("--remove must not persist --unlock-orchestrator")
	}
}

func TestInstallPluginSyncsInPlaceAndPrunesStaleFiles(t *testing.T) {
	home := t.TempDir()
	isolateSyncCommandEnvironment(t, home)

	srcDir := filepath.Join(t.TempDir(), "plugin-src")
	if err := os.MkdirAll(filepath.Join(srcDir, "sidecars", "byom_studio"), 0o755); err != nil {
		t.Fatalf("mkdir src: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "plugin.json"), []byte(`{"name":"agy-byom"}`), 0o644); err != nil {
		t.Fatalf("write plugin.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "sidecars", "byom_studio", "main.mjs"), []byte("console.log('v2');\n"), 0o644); err != nil {
		t.Fatalf("write main.mjs: %v", err)
	}

	dstDir := filepath.Join(home, ".gemini", "config", "plugins", "agy-byom")
	if err := os.MkdirAll(filepath.Join(dstDir, "sidecars", "byom_studio"), 0o755); err != nil {
		t.Fatalf("mkdir dst: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dstDir, "stale-dir"), 0o755); err != nil {
		t.Fatalf("mkdir stale-dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dstDir, "hooks.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatalf("write stale hooks.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dstDir, "stale-dir", "old.txt"), []byte("old"), 0o644); err != nil {
		t.Fatalf("write stale file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dstDir, "sidecars", "byom_studio", "main.mjs"), []byte("old"), 0o644); err != nil {
		t.Fatalf("write old main.mjs: %v", err)
	}

	_, _ = captureSyncCommandOutput(t, func() error {
		return cmdInstallPlugin([]string{"--source", srcDir})
	})

	got, err := os.ReadFile(filepath.Join(dstDir, "sidecars", "byom_studio", "main.mjs"))
	if err != nil {
		t.Fatalf("read installed main.mjs: %v", err)
	}
	if string(got) != "console.log('v2');\n" {
		t.Fatalf("main.mjs = %q, want updated content", string(got))
	}
	for _, stale := range []string{
		filepath.Join(dstDir, "hooks.json"),
		filepath.Join(dstDir, "stale-dir", "old.txt"),
		filepath.Join(dstDir, "stale-dir"),
	} {
		if _, err := os.Stat(stale); !os.IsNotExist(err) {
			t.Errorf("expected stale path %s to be pruned", stale)
		}
	}
}

func configForSyncCommand(t *testing.T, endpoint string) (string, config.Config) {
	t.Helper()
	dir := t.TempDir()
	isolateSyncCommandEnvironment(t, dir)
	host, portText, err := net.SplitHostPort(strings.TrimPrefix(endpoint, "http://"))
	if err != nil {
		t.Fatalf("SplitHostPort(%q): %v", endpoint, err)
	}
	var port int
	if _, err := fmt.Sscanf(portText, "%d", &port); err != nil {
		t.Fatalf("parse port %q: %v", portText, err)
	}
	cfg := config.DefaultConfig()
	cfg.Server.Host = host
	cfg.Server.Port = port
	cfg.Antigravity.SettingsPath = filepath.Join(dir, "antigravity-settings.json")
	cfg.Antigravity.IDESettingsPath = filepath.Join(dir, "ide-settings.json")
	cfgPath := filepath.Join(dir, "config.json")
	store, err := config.NewStore(cfgPath)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	return cfgPath, cfg
}

func isolateSyncCommandEnvironment(t *testing.T, home string) {
	t.Helper()
	configDir := filepath.Join(home, ".config", "agy-byom")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("AGY_BYOM_CONFIG_DIR", configDir)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("ZDOTDIR", "")
}

func captureSyncCommandOutput(t *testing.T, run func() error) (string, string) {
	t.Helper()
	oldOut, oldErr := os.Stdout, os.Stderr
	outFile, err := os.CreateTemp(t.TempDir(), "stdout-*")
	if err != nil {
		t.Fatalf("create stdout capture: %v", err)
	}
	errFile, err := os.CreateTemp(t.TempDir(), "stderr-*")
	if err != nil {
		t.Fatalf("create stderr capture: %v", err)
	}
	os.Stdout, os.Stderr = outFile, errFile
	defer func() {
		os.Stdout, os.Stderr = oldOut, oldErr
		_ = outFile.Close()
		_ = errFile.Close()
	}()

	runErr := run()
	readCaptured := func(name string, f *os.File) string {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			t.Fatalf("seek captured %s: %v", name, err)
		}
		data, err := io.ReadAll(f)
		if err != nil {
			t.Fatalf("read captured %s: %v", name, err)
		}
		return string(data)
	}
	stdout := readCaptured("stdout", outFile)
	stderr := readCaptured("stderr", errFile)
	if runErr != nil {
		t.Fatalf("command returned error: %v\nstdout: %s\nstderr: %s", runErr, stdout, stderr)
	}
	return stdout, stderr
}
