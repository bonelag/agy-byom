package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"agy-byom/internal/antigravity"
	"agy-byom/internal/auth"
	"agy-byom/internal/config"
	byomplugin "agy-byom/internal/plugin"
	"agy-byom/internal/server"
	"agy-byom/internal/telemetry"
	"agy-byom/internal/version"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(0)
	}

	cmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch cmd {
	case "serve":
		err = cmdServe(args)
	case "add-provider":
		err = cmdAddProvider(args)
	case "detect-local":
		err = cmdDetectLocal(args)
	case "test-tools":
		err = cmdTestTools(args)
	case "chatgpt":
		err = cmdChatGPT(args)
	case "sync-antigravity":
		err = cmdSyncAntigravity(args)
	case "status":
		err = cmdStatus(args)
	case "doctor":
		err = cmdDoctor(args)
	case "install":
		err = cmdInstall(args)
	case "uninstall":
		err = cmdUninstall(args)
	case "install-plugin":
		err = cmdInstallPlugin(args)
	case "agy":
		err = cmdLaunchAgy(args)
	case "mcp":
		err = cmdMCP(args)
	case "hook":
		err = cmdHook(args)
	case "version", "-v", "--version":
		fmt.Printf("agy-byom v%s\n", version.Version)
	case "help", "-h", "--help":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "Unknown command: %s\n\n", cmd)
		printUsage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Printf(`agy-byom v%s — Local BYOM / BYOK Gateway & Studio for Google Antigravity

Usage:
  agy-byom serve [--port 24180] [--config path]      Start loopback gateway (UI: BYOM Studio plugin)
  agy-byom add-provider [flags]                      Add or update a provider & model (great for scripts/agents)
  agy-byom detect-local [--add] [--sync] [--json]    Detect local Ollama / LM Studio / vLLM / llama.cpp runtimes
  agy-byom test-tools --provider <id> [--model id]   Verify tool-calling compatibility for a provider model
  agy-byom chatgpt <login|import-codex|status|models|pool|enable|disable|reset-cooldown|use|logout>  Manage ChatGPT accounts, pool & models
  agy-byom agy [--model <alias>] [agy args...]       Launch an isolated agy CLI session routed via agy-byom
  agy-byom sync-antigravity [--remove] [--unlock-orchestrator]  Sync models; optionally enable BYOM Orchestrator mode
  agy-byom status                                               Show live gateway status & metrics (JSON)
  agy-byom doctor [--json]                                      Verify vault security, Antigravity sync & live upstreams
  agy-byom install [--sync] [--unlock-orchestrator]             Install background service and optionally enable Orchestrator mode
  agy-byom install-plugin [--source ./plugin]        Install BYOM Studio plugin (Sidecar UI, MCP, Rules, Skill)
  agy-byom uninstall [--keep-settings] [--purge]     Remove service (--purge also deletes vault, metrics & plugin)
  agy-byom mcp                                       Run stdio MCP telemetry server for Antigravity
`, version.Version)
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	cfgPath := fs.String("config", "", "Path to config.json vault")
	portFlag := fs.Int("port", 0, "Override listen port on 127.0.0.1")
	_ = fs.Parse(args)

	store, err := config.NewStore(*cfgPath)
	if err != nil {
		return err
	}

	cfg := store.Get()
	if *portFlag > 0 {
		cfg.Server.Port = *portFlag
		if err := store.Save(cfg); err != nil {
			return fmt.Errorf("apply --port %d: %w", *portFlag, err)
		}
	}

	dataDir, err := config.DefaultDataDir()
	if err != nil {
		return err
	}
	tel := telemetry.NewStore(dataDir)
	srv := server.New(store, tel)

	addr := srv.ListenAddr()
	tlsCfg, _, tlsErr := server.LoadDualTLSConfig(filepath.Dir(store.Path()))
	if tlsErr != nil {
		fmt.Fprintf(os.Stderr, "! Warning: local TLS setup skipped (%v); HTTP-only mode\n", tlsErr)
	}

	httpServer := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: 15 * time.Second,
		ReadTimeout:       time.Duration(max(30, cfg.Server.ReadTimeoutSec)) * time.Second,
		// WriteTimeout=0 so long SSE streams (/api/v1/events & :streamGenerateContent) are never cut off.
		WriteTimeout: 0,
		IdleTimeout:  120 * time.Second,
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	dualLn := server.WrapDualListener(ln, tlsCfg)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutCtx)
		tel.Flush()
	}()

	fmt.Printf("agy-byom v%s listening on http://%s\n", version.Version, addr)
	fmt.Printf("  BYOM Studio   : Open the BYOM Studio panel in Antigravity\n")
	fmt.Printf("  Gemini Proxy  : http://%s/v1beta/models\n", addr)
	fmt.Printf("  Config Vault  : %s\n", store.Path())

	if err := httpServer.Serve(dualLn); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func cmdSyncAntigravity(args []string) error {
	fs := flag.NewFlagSet("sync-antigravity", flag.ExitOnError)
	cfgPath := fs.String("config", "", "Path to config.json vault")
	remove := fs.Bool("remove", false, "Remove agy-byom entries from settings.json")
	unlock := fs.Bool("unlock-orchestrator", false, "Unlock Orchestrator/Executor mode for tiers whose catalog lacks it (persists to config; =false to disable)")
	_ = fs.Parse(args)

	store, err := config.NewStore(*cfgPath)
	if err != nil {
		return err
	}
	cfg := store.Get()
	if *remove {
		if flagWasSet(fs, "unlock-orchestrator") {
			fmt.Fprintln(os.Stderr, "! Ignoring --unlock-orchestrator because --remove was specified; the setting is unchanged.")
		}
		st, err := antigravity.RemoveSync(cfg)
		if err != nil {
			return err
		}
		fmt.Printf("Removed agy-byom models from %s and %s (Google OAuth untouched).\n", st.SettingsPath, st.Hub.SettingsPath)
		return nil
	}
	if flagWasSet(fs, "unlock-orchestrator") {
		if err := saveUnlockOrchestratorSetting(store, *unlock); err != nil {
			return err
		}
	}
	st, err := antigravity.ApplySync(store.Get())
	if err != nil {
		return err
	}
	fmt.Printf("Synced %d models into %s (backup saved, Google OAuth untouched):\n", len(st.SyncedKeys), st.SettingsPath)
	for _, k := range st.SyncedKeys {
		fmt.Printf("  - %s\n", k)
	}
	if st.Hub.SettingsExists {
		fmt.Printf("Antigravity IDE hub: %d models in %s\n", len(st.Hub.SyncedKeys), st.Hub.SettingsPath)
	}
	return nil
}

func flagWasSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}

func persistUnlockOrchestratorSetting(store *config.Store, enabled bool) error {
	cfg := store.Get()
	cfg.Antigravity.UnlockOrchestrator = enabled
	if err := store.Save(cfg); err != nil {
		return fmt.Errorf("persist unlock-orchestrator setting: %w", err)
	}
	return nil
}

func saveUnlockOrchestratorSetting(store *config.Store, enabled bool) error {
	if err := persistUnlockOrchestratorSetting(store, enabled); err != nil {
		return err
	}
	cfg := store.Get()
	if err := pushUnlockToRunningGateway(cfg, enabled); err != nil {
		fmt.Fprintf(os.Stderr, "! Unlock setting saved locally, but the running gateway could not be updated: %v. It will take effect after the gateway restarts.\n", err)
		return nil
	}
	state := map[bool]string{true: "enabled", false: "disabled"}[enabled]
	fmt.Printf("✓ Orchestrator unlock %s (saved and applied to the running gateway; restart Antigravity to apply).\n", state)
	return nil
}

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	cfgPath := fs.String("config", "", "Path to config.json vault")
	_ = fs.Parse(args)

	store, err := config.NewStore(*cfgPath)
	if err != nil {
		return err
	}
	base := antigravity.EndpointBase(store.Get())
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(base + "/api/v1/overview")
	if err != nil {
		return fmt.Errorf("gateway offline at %s (start with `agy-byom serve`): %w", base, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	var ov map[string]any
	if err := json.Unmarshal(body, &ov); err != nil {
		return err
	}
	pretty, _ := json.MarshalIndent(map[string]any{
		"endpoint":    ov["endpoint"],
		"ui":          "BYOM Studio plugin",
		"uptimeSec":   ov["uptimeSec"],
		"inFlight":    ov["inFlight"],
		"health":      ov["health"],
		"antigravity": ov["antigravity"],
	}, "", "  ")
	fmt.Println(string(pretty))
	return nil
}

func cmdDoctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	cfgPath := fs.String("config", "", "Path to config.json vault")
	jsonOut := fs.Bool("json", false, "Emit machine-readable JSON diagnostics")
	_ = fs.Parse(args)

	store, err := config.NewStore(*cfgPath)
	if err != nil {
		return err
	}
	cfg := store.Get()
	base := antigravity.EndpointBase(cfg)
	valErr := config.ValidateConfig(&cfg)
	st := antigravity.GetSyncStatus(cfg)

	siwc := auth.NewSIWCManager(auth.DefaultChatGPTAccountsPath(filepath.Dir(store.Path())), nil)
	chatgptAccounts, _ := siwc.List()

	client := &http.Client{Timeout: 3 * time.Second}
	gatewayOnline := false
	if resp, err := client.Get(base + "/healthz"); err == nil {
		resp.Body.Close()
		gatewayOnline = true
	}

	var probes []map[string]any
	if gatewayOnline {
		for _, p := range cfg.Providers {
			if !p.Enabled || len(p.Models) == 0 {
				continue
			}
			payload := fmt.Sprintf(`{"providerId":%q,"modelId":%q}`, p.ID, p.Models[0].ID)
			tClient := &http.Client{Timeout: 25 * time.Second}
			tResp, terr := tClient.Post(base+"/api/v1/providers/test", "application/json", strings.NewReader(payload))
			if terr != nil {
				probes = append(probes, map[string]any{"providerId": p.ID, "modelId": p.Models[0].ID, "ok": false, "error": terr.Error()})
				continue
			}
			var res map[string]any
			_ = json.NewDecoder(tResp.Body).Decode(&res)
			tResp.Body.Close()
			probes = append(probes, res)
		}
	}

	if *jsonOut {
		out := map[string]any{
			"version":         version.Version,
			"configPath":      store.Path(),
			"configExists":    store.Exists(),
			"providers":       len(cfg.Providers),
			"validationOk":    valErr == nil,
			"antigravity":     st,
			"chatgptAccounts": chatgptAccounts,
			"gatewayOnline":   gatewayOnline,
			"endpoint":        base,
			"probes":          probes,
		}
		if valErr != nil {
			out["validationError"] = valErr.Error()
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))
		return nil
	}

	fmt.Println("agy-byom Doctor Diagnostics")
	fmt.Println("===========================")
	fmt.Printf("[Config Vault]     %s (exists=%v, providers=%d)\n", store.Path(), store.Exists(), len(cfg.Providers))
	if valErr != nil {
		fmt.Printf("  ✗ Validation error: %v\n", valErr)
	} else {
		fmt.Println("  ✓ Security & SSRF validation passed")
	}
	fmt.Printf("[ChatGPT OAuth]    %d account(s) saved\n", len(chatgptAccounts))
	fmt.Printf("[Antigravity App]  %s (inSync=%v, synced=%d, pending=%d)\n", st.SettingsPath, st.InSync, len(st.SyncedKeys), len(st.PendingKeys))
	fmt.Printf("[Antigravity Hub]  %s (inSync=%v, synced=%d, pending=%d)\n", st.Hub.SettingsPath, st.Hub.InSync, len(st.Hub.SyncedKeys), len(st.Hub.PendingKeys))
	if st.IDE.Installed {
		fmt.Printf("[Antigravity IDE]  %s (inSync=%v)\n", st.IDE.SettingsPath, st.IDE.InSync)
		if st.IDE.Note != "" {
			fmt.Printf("  ! %s\n", st.IDE.Note)
		}
	} else {
		fmt.Println("[Antigravity IDE]  - Not detected (App 2.0 / CLI integration only)")
	}

	if gatewayOnline {
		fmt.Printf("[Gateway]          ✓ Running at %s (UI: BYOM Studio plugin)\n", base)
		for _, res := range probes {
			if ok, _ := res["ok"].(bool); ok {
				fmt.Printf("  ✓ Probe %v/%v OK (%vms)\n", res["providerId"], res["modelId"], res["latencyMs"])
			} else {
				fmt.Printf("  ✗ Probe %v/%v FAILED: %v\n", res["providerId"], res["modelId"], res["error"])
			}
		}
	} else {
		fmt.Printf("[Gateway]          - Offline at %s (start with `agy-byom serve` or `agy-byom install`)\n", base)
	}
	return nil
}

func cmdInstall(args []string) error {
	fs := flag.NewFlagSet("install", flag.ExitOnError)
	syncAgy := fs.Bool("sync", true, "Also install Antigravity desktop hook & sync customModelsConfig")
	unlock := fs.Bool("unlock-orchestrator", false, "Unlock Orchestrator/Executor mode for tiers whose catalog lacks it (persists to config)")
	_ = fs.Parse(args)

	store, storeErr := config.NewStore("")
	unlockRequested := flagWasSet(fs, "unlock-orchestrator")
	if unlockRequested && storeErr != nil {
		return fmt.Errorf("load config vault for --unlock-orchestrator: %w", storeErr)
	}
	if storeErr == nil && !store.Exists() {
		if serr := store.Save(store.Get()); serr != nil {
			if unlockRequested {
				return fmt.Errorf("initialize config vault for --unlock-orchestrator: %w", serr)
			}
		} else {
			fmt.Printf("✓ Initialized 0600 config vault: %s\n", store.Path())
		}
	}
	if unlockRequested {
		if err := persistUnlockOrchestratorSetting(store, *unlock); err != nil {
			return err
		}
		state := map[bool]string{true: "enabled", false: "disabled"}[*unlock]
		fmt.Printf("✓ Orchestrator unlock %s saved locally before service installation.\n", state)
	}

	msg, err := antigravity.InstallService("")
	if err != nil {
		return err
	}
	fmt.Println("✓", msg)

	if *syncAgy && store != nil {
		if st, serr := antigravity.ApplySync(store.Get()); serr == nil {
			fmt.Printf("✓ Antigravity integration active (%d models synced, %s)\n", len(st.SyncedKeys), st.SettingsPath)
		} else {
			fmt.Fprintf(os.Stderr, "! Antigravity sync note: %v\n", serr)
		}
	}
	return nil
}

func cmdUninstall(args []string) error {
	fs := flag.NewFlagSet("uninstall", flag.ExitOnError)
	keep := fs.Bool("keep-settings", false, "Keep customModelsConfig in Antigravity settings.json")
	purge := fs.Bool("purge", false, "Delete vault config, telemetry data, and installed Antigravity plugin")
	_ = fs.Parse(args)

	msg, err := antigravity.UninstallService()
	if err != nil {
		return err
	}
	fmt.Println("✓", msg)

	if !*keep {
		if store, err := config.NewStore(""); err == nil {
			if st, rerr := antigravity.RemoveSync(store.Get()); rerr == nil {
				fmt.Printf("✓ Cleaned agy-byom entries from %s\n", st.SettingsPath)
			}
		}
	}

	if *purge {
		if cfgDir, err := config.DefaultConfigDir(); err == nil && cfgDir != "" {
			clean := filepath.Clean(cfgDir)
			if filepath.Base(clean) == "agy-byom" {
				_ = os.RemoveAll(clean)
				fmt.Printf("✓ Purged config & telemetry vault: %s\n", clean)
			} else {
				fmt.Fprintf(os.Stderr, "! Skipped unsafe --purge on non-agy-byom dir %q; remove files manually\n", clean)
			}
		}
		if home, err := os.UserHomeDir(); err == nil {
			plugDir := filepath.Join(home, ".gemini", "config", "plugins", "agy-byom")
			_ = os.RemoveAll(plugDir)
			fmt.Printf("✓ Removed Antigravity plugin: %s\n", plugDir)
		}
	}
	return nil
}

// cmdLaunchAgy launches an isolated `agy` CLI session routed through our local
// gateway without modifying global OAuth settings.
func cmdLaunchAgy(args []string) error {
	store, err := config.NewStore("")
	if err != nil {
		return err
	}
	base := antigravity.EndpointBase(store.Get())

	// Quick liveness check
	client := &http.Client{Timeout: 2 * time.Second}
	if resp, err := client.Get(base + "/healthz"); err != nil {
		return fmt.Errorf("agy-byom gateway is not running at %s — start it with `agy-byom serve` or `agy-byom install`", base)
	} else {
		resp.Body.Close()
	}

	agyBin, err := exec.LookPath("agy")
	if err != nil {
		return fmt.Errorf("`agy` CLI not found in PATH: %w", err)
	}

	hasModelFlag := false
	for _, a := range args {
		if a == "--model" || strings.HasPrefix(a, "--model=") {
			hasModelFlag = true
			break
		}
	}
	finalArgs := append([]string{}, args...)
	if !hasModelFlag {
		defModel := store.Get().Routing.DefaultModel
		if idx := strings.IndexByte(defModel, '/'); idx >= 0 {
			defModel = defModel[idx+1:]
		}
		if defModel != "" {
			finalArgs = append([]string{"--model", defModel}, finalArgs...)
		}
	}

	cmd := exec.Command(agyBin, finalArgs...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = append(os.Environ(),
		"GEMINI_API_KEY=agy-byom-local",
		"GOOGLE_GEMINI_BASE_URL="+base,
		"GEMINI_API_BASE_URL="+base,
		"AGY_BYOM_ACTIVE=1",
	)
	return cmd.Run()
}

func cmdInstallPlugin(args []string) error {
	fset := flag.NewFlagSet("install-plugin", flag.ExitOnError)
	srcDir := fset.String("source", "", "Path to agy-byom plugin directory (default: ./plugin if present, else the copy embedded in this binary)")
	_ = fset.Parse(args)

	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dstDir := filepath.Join(home, ".gemini", "config", "plugins", "agy-byom")

	// Source resolution: explicit --source > ./plugin (repo checkout) > embedded copy.
	src := *srcDir
	useEmbedded := false
	if src == "" {
		if _, err := os.Stat(filepath.Join("plugin", "plugin.json")); err == nil {
			src = "plugin"
		} else {
			useEmbedded = true
		}
	} else if _, err := os.Stat(filepath.Join(src, "plugin.json")); err != nil {
		return fmt.Errorf("plugin.json not found in %s", src)
	}

	if useEmbedded {
		if err := extractEmbeddedPlugin(dstDir); err != nil {
			return err
		}
	} else {
		absSrc, err := filepath.Abs(src)
		if err != nil {
			return err
		}
		absDst, err := filepath.Abs(dstDir)
		if err != nil {
			return err
		}
		if absSrc == absDst {
			fmt.Printf("✓ Antigravity plugin already in place at:\n  %s\n", absDst)
			return nil
		}
		if err := copyDir(src, dstDir); err != nil {
			return err
		}
	}
	// Migration: plugin <= 1.0.0 shipped a SessionStart hooks.json whose
	// injectSteps payload crashes the Antigravity IDE language server (2.5.x
	// proto scrubber panic). Remove any stale copy so old installs are safe.
	staleHooks := filepath.Join(dstDir, "hooks.json")
	if _, err := os.Stat(staleHooks); err == nil {
		if err := os.Remove(staleHooks); err == nil {
			fmt.Println("✓ Removed legacy SessionStart hook (crashes Antigravity IDE LS 2.5.x); status now lives in the Studio UI + MCP tools")
		}
	}
	patchInstalledPluginBinaryPaths(dstDir)
	fmt.Printf("✓ Installed Antigravity plugin (Sidecar UI, MCP, Rules, Skill) to:\n  %s\n", dstDir)
	return nil
}

func resolveInstalledBinaryPath(home string) string {
	candidates := []string{
		filepath.Join(home, ".local", "bin", "agy-byom"),
		filepath.Join(home, ".local", "bin", "agy-byom.exe"),
	}
	if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
		candidates = append([]string{filepath.Join(localApp, "agy-byom", "bin", "agy-byom.exe")}, candidates...)
	}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, exe)
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	return ""
}

func patchInstalledPluginBinaryPaths(dstDir string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	binPath := resolveInstalledBinaryPath(home)
	if binPath == "" {
		return
	}

	mcpPath := filepath.Join(dstDir, "mcp_config.json")
	if raw, err := os.ReadFile(mcpPath); err == nil {
		var doc map[string]any
		if json.Unmarshal(raw, &doc) == nil {
			if servers, ok := doc["mcpServers"].(map[string]any); ok {
				if srv, ok := servers["agy-byom-telemetry"].(map[string]any); ok {
					srv["command"] = binPath
					if out, err := json.MarshalIndent(doc, "", "  "); err == nil {
						_ = os.WriteFile(mcpPath, append(out, '\n'), 0o644)
					}
				}
			}
		}
	}

	// hooks.json is intentionally no longer shipped (IDE LS 2.5.x panics on
	// SessionStart injectSteps payloads). Nothing to patch here.
}

func copyDir(src, dst string) error {
	keep := make(map[string]bool)
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel != "." {
			keep[rel] = true
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		return err
	}
	pruneStalePluginFiles(dst, keep)
	return nil
}

// extractEmbeddedPlugin writes the plugin copy embedded in this binary
// (internal/plugin/dist) to dstDir in-place, so release-binary users get the
// full BYOM Studio plugin even when Antigravity holds open directory handles
// on Windows.
func extractEmbeddedPlugin(dstDir string) error {
	keep := make(map[string]bool)
	err := fs.WalkDir(byomplugin.Assets, "dist", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel("dist", filepath.FromSlash(path))
		if err != nil {
			return err
		}
		if rel != "." {
			keep[rel] = true
		}
		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := byomplugin.Assets.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		return err
	}
	pruneStalePluginFiles(dstDir, keep)
	return nil
}

func pruneStalePluginFiles(dstDir string, keep map[string]bool) {
	var staleDirs []string
	_ = filepath.WalkDir(dstDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(dstDir, path)
		if err != nil || rel == "." {
			return nil
		}
		if keep[rel] {
			return nil
		}
		if d.IsDir() {
			staleDirs = append(staleDirs, path)
			return nil
		}
		_ = os.Remove(path)
		return nil
	})
	for i := len(staleDirs) - 1; i >= 0; i-- {
		_ = os.Remove(staleDirs[i])
	}
}

func cmdMCP(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	cfgPath := fs.String("config", "", "Path to config.json vault")
	_ = fs.Parse(args)

	store, err := config.NewStore(*cfgPath)
	if err != nil {
		return err
	}
	return antigravity.RunMCPServer(antigravity.EndpointBase(store.Get()))
}

func cmdHook(args []string) error {
	if len(args) == 0 {
		fmt.Println("{}")
		return nil
	}
	switch args[0] {
	case "session-start":
		store, err := config.NewStore("")
		if err != nil {
			fmt.Println("{}")
			return nil
		}
		antigravity.RunSessionStartHook(antigravity.EndpointBase(store.Get()))
	case "pre-tool-use":
		antigravity.RunPreToolUseHook()
	default:
		fmt.Println("{}")
	}
	return nil
}

// pushUnlockToRunningGateway applies the unlock flag to a running gateway so it
// takes effect without a service restart (CLI and gateway are separate processes
// sharing the vault). It round-trips the gateway's own config (masked secrets are
// preserved by UpdateFromAPI) with only the flag flipped. Errors are returned so
// callers can distinguish a live update from a setting saved only to the local vault.
func pushUnlockToRunningGateway(cfg config.Config, unlock bool) error {
	base := antigravity.EndpointBase(cfg)
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(base + "/api/v1/config")
	if err != nil {
		return fmt.Errorf("read running gateway config: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return gatewayConfigHTTPError("GET", resp)
	}

	var wrap struct {
		Config *config.Config `json:"config"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&wrap); err != nil {
		return fmt.Errorf("decode running gateway config: %w", err)
	}
	if wrap.Config == nil || wrap.Config.SchemaVersion == 0 || wrap.Config.Server.Host == "" || wrap.Config.Server.Port == 0 {
		return fmt.Errorf("GET /api/v1/config returned an incomplete config object")
	}
	wrap.Config.Antigravity.UnlockOrchestrator = unlock
	body, err := json.Marshal(wrap.Config)
	if err != nil {
		return fmt.Errorf("encode updated gateway config: %w", err)
	}
	req, err := http.NewRequest(http.MethodPost, base+"/api/v1/config", strings.NewReader(string(body)))
	if err != nil {
		return fmt.Errorf("create gateway config update: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	r2, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("update running gateway config: %w", err)
	}
	defer r2.Body.Close()
	if r2.StatusCode < http.StatusOK || r2.StatusCode >= http.StatusMultipleChoices {
		return gatewayConfigHTTPError("POST", r2)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(r2.Body, 1<<20))
	return nil
}

func gatewayConfigHTTPError(method string, resp *http.Response) error {
	var payload struct {
		Error string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&payload)
	detail := strings.Join(strings.Fields(payload.Error), " ")
	if runes := []rune(detail); len(runes) > 256 {
		detail = string(runes[:256])
	}
	if detail == "" {
		return fmt.Errorf("%s /api/v1/config returned HTTP %d", method, resp.StatusCode)
	}
	return fmt.Errorf("%s /api/v1/config returned HTTP %d: %s", method, resp.StatusCode, detail)
}
