package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agy-byom/internal/config"
	byomplugin "agy-byom/internal/plugin"
)

// --- doctor ---

func doctorGateway(t *testing.T, probeBody string, probeStatus int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			_, _ = io.WriteString(w, "ok")
		case "/api/v1/providers/test":
			w.WriteHeader(probeStatus)
			_, _ = io.WriteString(w, probeBody)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestDoctorWarnsAboutDanglingRoutingRefs(t *testing.T) {
	home := cliEnv(t)
	srv := doctorGateway(t, `{"ok":true,"providerId":"ollama","modelId":"llama3.3","latencyMs":5}`, http.StatusOK)
	defer srv.Close()
	cfgPath := writeVault(t, home, portOf(t, srv.URL), func(cfg *config.Config) {
		cfg.Providers = []config.ProviderConfig{localProvider("ollama", "llama3.3")}
		cfg.Routing.DefaultModel = "ollama/llama3.3"
		cfg.Routing.BackgroundModel = "ollama/llama3.3"
		cfg.Routing.TierMap["pro"] = "ollama/llama3.3"
		cfg.Routing.FallbackOrder = []string{"ollama/llama3.3", "muagi/group/qwen4-max-group", "gone/model"}
	})

	stdout, _, err := runCLI(t, func() error { return cmdDoctor([]string{"--config", cfgPath, "--json"}) })
	if err != nil {
		t.Fatalf("doctor should succeed when only warnings remain: %v", err)
	}
	var out struct {
		OK       bool     `json:"ok"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("doctor --json: %v (%s)", err, stdout)
	}
	if !out.OK || len(out.Warnings) != 2 {
		t.Fatalf("expected 2 dangling-ref warnings and ok=true, got %+v", out)
	}
	if !strings.Contains(out.Warnings[0], "fallbackOrder[1]") || !strings.Contains(out.Warnings[0], "muagi/group/qwen4-max-group") {
		t.Fatalf("warning does not name the dangling ref: %v", out.Warnings)
	}

	stdout, _, err = runCLI(t, func() error { return cmdDoctor([]string{"--config", cfgPath}) })
	if err != nil {
		t.Fatalf("human doctor: %v", err)
	}
	if !strings.Contains(stdout, "muagi/group/qwen4-max-group") {
		t.Fatalf("human doctor did not print the warning: %s", stdout)
	}
}

func TestDanglingRoutingRefsResolvesAliasesAndIDs(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers = []config.ProviderConfig{
		{ID: "openrouter", Enabled: true, Models: []config.ModelConfig{
			{ID: "anthropic/claude-sonnet-4.5", Alias: "claude", Enabled: true},
		}},
		{ID: "ollama", Enabled: false, Models: []config.ModelConfig{{ID: "llama3.3", Enabled: true}}},
	}
	cfg.Routing.DefaultModel = "claude"
	cfg.Routing.BackgroundModel = "anthropic/claude-sonnet-4.5"
	cfg.Routing.MultimodalModel = "openrouter/anthropic/claude-sonnet-4.5"
	cfg.Routing.TierMap["pro"] = "models/llama3.3"
	cfg.Routing.FallbackOrder = []string{"openrouter/claude", "openrouter/nope", "ghost/x"}
	got := danglingRoutingRefs(cfg)
	if len(got) != 2 {
		t.Fatalf("expected only the two truly dangling refs, got %v", got)
	}
	if !strings.Contains(got[0], "openrouter/nope") || !strings.Contains(got[1], "ghost/x") {
		t.Fatalf("unexpected warnings: %v", got)
	}
}

func TestDoctorFailsWhenGatewayOffline(t *testing.T) {
	home := cliEnv(t)
	cfgPath := writeVault(t, home, closedGatewayPort(t), nil)
	stdout, stderr, err := runCLI(t, func() error { return cmdDoctor([]string{"--config", cfgPath, "--json"}) })
	if err == nil {
		t.Fatal("doctor must exit non-zero when the gateway is offline")
	}
	if stderr != "" {
		t.Fatalf("--json must keep stderr clean, got %q", stderr)
	}
	var out map[string]any
	if jerr := json.Unmarshal([]byte(stdout), &out); jerr != nil {
		t.Fatalf("doctor --json: %v", jerr)
	}
	if out["ok"] != false || out["gatewayOnline"] != false {
		t.Fatalf("unexpected offline diagnostics: %v", out)
	}
}

func TestDoctorFailsOnProbeFailure(t *testing.T) {
	home := cliEnv(t)
	srv := doctorGateway(t, `{"ok":false,"error":"upstream refused"}`, http.StatusOK)
	defer srv.Close()
	cfgPath := writeVault(t, home, portOf(t, srv.URL), func(cfg *config.Config) {
		cfg.Providers = []config.ProviderConfig{localProvider("ollama", "llama3.3")}
	})
	stdout, _, err := runCLI(t, func() error { return cmdDoctor([]string{"--config", cfgPath, "--json"}) })
	if err == nil {
		t.Fatal("doctor must exit non-zero when a probe fails")
	}
	var out struct {
		OK     bool             `json:"ok"`
		Probes []map[string]any `json:"probes"`
	}
	if jerr := json.Unmarshal([]byte(stdout), &out); jerr != nil {
		t.Fatalf("doctor --json: %v", jerr)
	}
	if out.OK || len(out.Probes) != 1 || out.Probes[0]["ok"] != false {
		t.Fatalf("unexpected probe diagnostics: %+v", out)
	}
}

func TestDoctorProbeHandlesNonJSONResponse(t *testing.T) {
	home := cliEnv(t)
	srv := doctorGateway(t, "<html>gateway error</html>", http.StatusBadGateway)
	defer srv.Close()
	cfgPath := writeVault(t, home, portOf(t, srv.URL), func(cfg *config.Config) {
		cfg.Providers = []config.ProviderConfig{localProvider("ollama", "llama3.3")}
	})
	stdout, _, err := runCLI(t, func() error { return cmdDoctor([]string{"--config", cfgPath, "--json"}) })
	if err == nil {
		t.Fatal("a failed probe must make doctor exit non-zero")
	}
	var out struct {
		Probes []map[string]any `json:"probes"`
	}
	if jerr := json.Unmarshal([]byte(stdout), &out); jerr != nil {
		t.Fatalf("doctor --json: %v", jerr)
	}
	if len(out.Probes) != 1 || out.Probes[0] == nil {
		t.Fatalf("non-JSON probe produced a nil entry: %+v", out.Probes)
	}
	p := out.Probes[0]
	if p["ok"] != false || p["providerId"] != "ollama" || p["modelId"] != "llama3.3" {
		t.Fatalf("probe entry lost its identity: %+v", p)
	}
	if !strings.Contains(fmt.Sprint(p["error"]), "502") {
		t.Fatalf("probe error should mention the status: %+v", p)
	}
}

func TestDoctorReportsInstalledPluginVersion(t *testing.T) {
	home := cliEnv(t)
	srv := doctorGateway(t, `{"ok":true}`, http.StatusOK)
	defer srv.Close()
	cfgPath := writeVault(t, home, portOf(t, srv.URL), nil)

	// Not installed yet.
	stdout, _, err := runCLI(t, func() error { return cmdDoctor([]string{"--config", cfgPath, "--json"}) })
	if err != nil {
		t.Fatalf("doctor: %v", err)
	}
	var out struct {
		Plugin pluginStatus `json:"plugin"`
	}
	if jerr := json.Unmarshal([]byte(stdout), &out); jerr != nil {
		t.Fatalf("doctor --json: %v", jerr)
	}
	if out.Plugin.Installed || out.Plugin.EmbeddedVersion != embeddedPluginVersion() || out.Plugin.EmbeddedVersion == "" {
		t.Fatalf("unexpected plugin status: %+v", out.Plugin)
	}

	// A stale install is reported as out of date but is only a warning.
	plugDir := installedPluginDir(home)
	if err := os.MkdirAll(plugDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plugDir, "plugin.json"), []byte(`{"name":"agy-byom","version":"1.3.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, _, err = runCLI(t, func() error { return cmdDoctor([]string{"--config", cfgPath, "--json"}) })
	if err != nil {
		t.Fatalf("a stale plugin must not fail doctor: %v", err)
	}
	if jerr := json.Unmarshal([]byte(stdout), &out); jerr != nil {
		t.Fatalf("doctor --json: %v", jerr)
	}
	if !out.Plugin.Installed || out.Plugin.InstalledVersion != "1.3.0" || out.Plugin.UpToDate {
		t.Fatalf("stale plugin not reported: %+v", out.Plugin)
	}
	if !strings.Contains(out.Plugin.Summary(), "install-plugin") {
		t.Fatalf("summary should tell the user how to refresh: %q", out.Plugin.Summary())
	}
}

// --- plugin install / refresh ---

func TestInstallPluginFallsBackToEmbeddedOutsideRepo(t *testing.T) {
	home := cliEnv(t)
	elsewhere := filepath.Join(home, "not-a-repo")
	if err := os.MkdirAll(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(elsewhere); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(oldWd) }()

	if _, err := os.Stat(filepath.Join("plugin", "plugin.json")); err == nil {
		t.Fatal("test CWD unexpectedly contains a plugin directory")
	}
	stdout, _, err := runCLI(t, func() error { return cmdInstallPlugin(nil) })
	if err != nil {
		t.Fatalf("install-plugin outside a repo: %v", err)
	}
	dst := installedPluginDir(home)
	if !strings.Contains(stdout, dst) {
		t.Fatalf("install did not report its destination: %s", stdout)
	}
	embedded, err := byomplugin.Assets.ReadFile("dist/plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "plugin.json"))
	if err != nil {
		t.Fatalf("embedded plugin.json not written: %v", err)
	}
	if string(got) != string(embedded) {
		t.Fatalf("installed plugin.json differs from the embedded copy")
	}
	for _, rel := range []string{"sidecars/byom_studio/ui.html", "sidecars/byom_studio/main.mjs", "rules/AGENTS.md", "skills/agy-byom/SKILL.md", "mcp_config.json"} {
		if _, err := os.Stat(filepath.Join(dst, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("embedded asset %s missing: %v", rel, err)
		}
	}
	// A stale hooks.json from an old install must be removed.
	if err := os.WriteFile(filepath.Join(dst, "hooks.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCLI(t, func() error { return cmdInstallPlugin(nil) }); err != nil {
		t.Fatalf("reinstall: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "hooks.json")); !os.IsNotExist(err) {
		t.Fatalf("legacy hooks.json survived reinstall: %v", err)
	}
}

// A reinstall must update the files without deleting the Studio directory,
// which may be the working directory of the running sidecar on Windows.
func TestInstallPluginReinstallKeepsOpenStudioDirectory(t *testing.T) {
	for _, source := range []string{"embedded", "explicit"} {
		t.Run(source, func(t *testing.T) {
			home := cliEnv(t)
			dst := filepath.Join(home, "installed-plugin")
			src := ""
			if source == "explicit" {
				src = filepath.Join(home, "source-plugin")
				if err := extractEmbeddedPlugin(src); err != nil {
					t.Fatal(err)
				}
			}
			exe := filepath.Join(home, "bin", "agy-byom.exe")
			if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(exe, []byte("test executable"), 0o755); err != nil {
				t.Fatal(err)
			}
			withExecutable(t, exe, func() {
				if err := installPluginFrom(src, dst); err != nil {
					t.Fatalf("initial installation: %v", err)
				}
				for _, stale := range []string{"hooks.json", "stale/old.txt"} {
					path := filepath.Join(dst, filepath.FromSlash(stale))
					if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(filepath.Join(dst, "plugin.json"), []byte("old plugin"), 0o644); err != nil {
					t.Fatal(err)
				}
				studio := filepath.Join(dst, "sidecars", "byom_studio")
				oldWd, err := os.Getwd()
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Chdir(studio); err != nil {
					t.Fatal(err)
				}
				defer func() { _ = os.Chdir(oldWd) }()
				if err := installPluginFrom(src, dst); err != nil {
					t.Fatalf("reinstall while Studio directory is in use: %v", err)
				}
				cwdInfo, err := os.Stat(".")
				if err != nil {
					t.Fatal(err)
				}
				studioInfo, err := os.Stat(studio)
				if err != nil || !os.SameFile(cwdInfo, studioInfo) {
					t.Fatalf("the running Studio directory was replaced: %v", err)
				}
				for _, rel := range []string{"plugin.json", "rules/AGENTS.md", "sidecars/byom_studio/main.mjs", "sidecars/byom_studio/sidecar.json", "sidecars/byom_studio/ui.html", "skills/agy-byom/SKILL.md"} {
					want, err := byomplugin.Assets.ReadFile("dist/" + rel)
					if err != nil {
						t.Fatal(err)
					}
					got, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(rel)))
					if err != nil || string(got) != string(want) {
						t.Errorf("installed %s differs from source: %v", rel, err)
					}
				}
				raw, err := os.ReadFile(filepath.Join(dst, "mcp_config.json"))
				if err != nil {
					t.Fatal(err)
				}
				var doc struct {
					Servers map[string]struct {
						Command string `json:"command"`
					} `json:"mcpServers"`
				}
				if err := json.Unmarshal(raw, &doc); err != nil || doc.Servers["agy-byom-telemetry"].Command != exe {
					t.Errorf("MCP command not patched: %v, %+v", err, doc)
				}
				for _, stale := range []string{"hooks.json", "stale/old.txt", "stale"} {
					if _, err := os.Stat(filepath.Join(dst, filepath.FromSlash(stale))); !os.IsNotExist(err) {
						t.Errorf("stale entry %s remains: %v", stale, err)
					}
				}
			})
		})
	}
}

func TestInstallPluginWriteFailurePreservesExistingFiles(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows read-only files reproduce the installer access failure")
	}
	home := cliEnv(t)
	dst := filepath.Join(home, "installed-plugin")
	if err := extractEmbeddedPlugin(dst); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dst, "a-working-file.txt")
	if err := os.WriteFile(marker, []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(dst, "sidecars", "byom_studio", "ui.html")
	if err := os.Chmod(blocked, 0o444); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(blocked, 0o644) }()
	if err := installPluginFrom("", dst); err == nil {
		t.Fatal("reinstall must report the read-only target")
	}
	got, err := os.ReadFile(marker)
	if err != nil || string(got) != "keep me" {
		t.Fatalf("reinstall deleted a working file after a write failure: %q, %v", got, err)
	}
}

func TestInstallPluginFromRejectsSymlinkTargetBeforeReadingInside(t *testing.T) {
	home := cliEnv(t)
	realTarget := filepath.Join(home, "real-target")
	if err := os.MkdirAll(realTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	hooksFile := filepath.Join(realTarget, "hooks.json")
	if err := os.WriteFile(hooksFile, []byte(`{"keep":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	symlinkDst := filepath.Join(home, "symlink-plugin")
	if err := os.Symlink(realTarget, symlinkDst); err != nil {
		t.Skipf("symlink creation unsupported: %v", err)
	}
	err := installPluginFrom("", symlinkDst)
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("installPluginFrom through symlink = %v, want symlink error", err)
	}
	if _, statErr := os.Stat(hooksFile); statErr != nil {
		t.Fatalf("hooks.json inside symlink target was modified: %v", statErr)
	}
}

func TestRefreshInstalledPluginUpdatesStaleCopy(t *testing.T) {
	home := cliEnv(t)
	plugDir := installedPluginDir(home)
	if err := os.MkdirAll(plugDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plugDir, "plugin.json"), []byte(`{"name":"agy-byom","version":"1.3.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, _ := runCLI(t, func() error { refreshInstalledPlugin(); return nil })
	if stderr != "" {
		t.Fatalf("refresh warned: %s", stderr)
	}
	if !strings.Contains(stdout, "v1.3.0 → v"+embeddedPluginVersion()) {
		t.Fatalf("refresh did not report the version change: %s", stdout)
	}
	if got := installedPluginStatus(); !got.UpToDate || got.InstalledVersion != embeddedPluginVersion() {
		t.Fatalf("plugin still stale after refresh: %+v", got)
	}
}

func TestRefreshInstalledPluginLeavesAbsentPluginAlone(t *testing.T) {
	home := cliEnv(t)
	stdout, stderr, _ := runCLI(t, func() error { refreshInstalledPlugin(); return nil })
	if stdout != "" || stderr != "" {
		t.Fatalf("refresh must be silent when no plugin is installed: out=%q err=%q", stdout, stderr)
	}
	if _, err := os.Stat(installedPluginDir(home)); !os.IsNotExist(err) {
		t.Fatalf("refresh created a plugin the user never installed: %v", err)
	}
}

func TestResolveInstalledBinaryPathPrefersRunningExecutable(t *testing.T) {
	home := cliEnv(t)
	// A stable executable (not a go-build/test artifact) wins over ~/.local/bin.
	exe := filepath.Join(home, "bin", "agy-byom")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(home, ".local", "bin", "agy-byom")
	if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(local, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	withExecutable(t, exe, func() {
		if got := resolveInstalledBinaryPath(home); got != exe {
			t.Fatalf("running executable ignored: got %q, want %q", got, exe)
		}
	})

	// A throwaway go run / go test build must not be written into the plugin.
	temp := filepath.Join(t.TempDir(), "go-build", "b001", "exe", "agy-byom")
	if err := os.MkdirAll(filepath.Dir(temp), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(temp, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	withExecutable(t, temp, func() {
		if got := resolveInstalledBinaryPath(home); got != local {
			t.Fatalf("ephemeral build was preferred: got %q, want %q", got, local)
		}
	})
}

func TestIsEphemeralBinary(t *testing.T) {
	cases := map[string]bool{
		filepath.Join(os.TempDir(), "go-build", "b001", "exe", "agy-byom"): true,
		filepath.Join(os.TempDir(), "agy-byom.test"):                       true,
		filepath.Join(os.TempDir(), "agy-byom"):                            false,
		"/home/user/.local/bin/agy-byom":                                   false,
		"/home/user/Documents/agy-byom/agy-byom":                           false,
	}
	for path, want := range cases {
		if got := isEphemeralBinary(path); got != want {
			t.Errorf("isEphemeralBinary(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestPatchInstalledPluginBinaryPaths(t *testing.T) {
	home := cliEnv(t)
	exe := filepath.Join(home, "bin", "agy-byom")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	dst := installedPluginDir(home)
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "mcp_config.json"),
		[]byte(`{"mcpServers":{"agy-byom-telemetry":{"command":"/old/agy-byom","args":["mcp"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	withExecutable(t, exe, func() { patchInstalledPluginBinaryPaths(dst) })
	raw, err := os.ReadFile(filepath.Join(dst, "mcp_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Servers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	srv := doc.Servers["agy-byom-telemetry"]
	if srv.Command != exe || strings.Join(srv.Args, " ") != "mcp" {
		t.Fatalf("mcp config not patched to the running binary: %+v", srv)
	}
}

// withExecutable makes os.Executable() report path for the duration of fn.
func withExecutable(t *testing.T, path string, fn func()) {
	t.Helper()
	orig := osExecutable
	osExecutable = func() (string, error) { return path, nil }
	defer func() { osExecutable = orig }()
	fn()
}

// --- agy launcher ---

func TestLaunchAgyHelpNeedsNoGateway(t *testing.T) {
	cliEnv(t)
	for _, args := range [][]string{{"--help"}, {"-h"}, {"help"}} {
		stdout, _, err := runCLI(t, func() error { return cmdLaunchAgy(args) })
		if err != nil {
			t.Fatalf("agy %v must not require a running gateway: %v", args, err)
		}
		if !strings.Contains(stdout, "Usage: agy-byom agy") {
			t.Fatalf("agy %v did not print help: %s", args, stdout)
		}
	}
}

func TestAgyDefaultModelArg(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers = []config.ProviderConfig{
		localProvider("ollama", "llama3.3"),
		localProvider("openrouter", "anthropic/claude-sonnet-4.5"),
	}
	cases := map[string]string{
		"":                                       "",
		"llama3.3":                               "llama3.3",
		"ollama/llama3.3":                        "llama3.3",
		"OpenRouter/claude":                      "claude",
		"anthropic/claude-sonnet-4.5":            "anthropic/claude-sonnet-4.5",
		"openrouter/anthropic/claude-sonnet-4.5": "anthropic/claude-sonnet-4.5",
		"meta-llama/Llama-3.3-70B":               "meta-llama/Llama-3.3-70B",
		"  ollama/llama3.3  ":                    "llama3.3",
	}
	for ref, want := range cases {
		cfg.Routing.DefaultModel = ref
		if got := agyDefaultModelArg(cfg); got != want {
			t.Errorf("agyDefaultModelArg(%q) = %q, want %q", ref, got, want)
		}
	}
}

func TestHasAgyModelFlag(t *testing.T) {
	cases := map[string]bool{
		"--model x":    true,
		"--model=x":    true,
		"-model x":     true,
		"--version":    false,
		"-- --model x": true,
		"":             false,
	}
	for args, want := range cases {
		var list []string
		if args != "" {
			list = strings.Split(args, " ")
		}
		if got := hasAgyModelFlag(list); got != want {
			t.Errorf("hasAgyModelFlag(%q) = %v, want %v", args, got, want)
		}
	}
}
