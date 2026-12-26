package antigravity

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

func enableVSCode(c *config.Config) { c.Antigravity.VSCodeExtension = true }

const (
	vscodeMacCache      = "/Users/u/Library/Application Support/Code/CachedData/abc"
	vscodeLinuxCache    = "/home/u/.config/Code/CachedData/abc"
	vscodeInsidersCache = "/Users/u/Library/Application Support/Code - Insiders/CachedData/abc"
	cursorMacCache      = "/Users/u/Library/Application Support/Cursor/CachedData/abc"
)

func vscodeResolveVars(cache, nls string) map[string]string {
	v := map[string]string{
		"VSCODE_RESOLVING_ENVIRONMENT": "1",
		"VSCODE_CODE_CACHE_PATH":       cache,
	}
	if nls != "" {
		v["VSCODE_NLS_CONFIG"] = nls
	}
	return v
}

func TestVSCodeHookOffByDefault(t *testing.T) {
	gw := installHookWithFakeGateway(t, "/bin/sh")
	raw, err := os.ReadFile(gw.envPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), vscodeHookTag) || strings.Contains(string(raw), "Code/CachedData") {
		t.Fatalf("default hook must not mention VS Code:\n%s", raw)
	}
	got := runPOSIXHook(t, gw.envPath, vscodeResolveVars(vscodeMacCache, ""))
	if got["CLOUD_CODE_URL"] != "" || got["AGY_BYOM_HOOK_ACTIVE"] != "" {
		t.Fatalf("VS Code injected while the opt-in is off: %v", got)
	}
	if GetDesktopHookStatus().VSCodeExtension {
		t.Fatal("status reports VS Code extension while off")
	}
}

func TestVSCodeHookInjectsWhenEnabled(t *testing.T) {
	gw := installHookWithFakeGatewayCfg(t, "/bin/sh", enableVSCode)
	if !GetDesktopHookStatus().VSCodeExtension {
		t.Fatal("status does not report VS Code extension while on")
	}
	cases := map[string]map[string]string{
		"macOS Code":                  vscodeResolveVars(vscodeMacCache, ""),
		"Linux Code":                  vscodeResolveVars(vscodeLinuxCache, ""),
		"Code Insiders":               vscodeResolveVars(vscodeInsidersCache, ""),
		"NLS app bundle":              vscodeResolveVars("/tmp/custom/CachedData/abc", `{"defaultMessagesFile":"/Applications/Visual Studio Code.app/Contents/Resources/app/out/nls.messages.json"}`),
		"NLS insiders":                vscodeResolveVars("/tmp/custom/CachedData/abc", `{"defaultMessagesFile":"/Applications/Visual Studio Code - Insiders.app/Contents/Resources/app/out/nls.messages.json"}`),
		"Antigravity IDE still works": vscodeResolveVars(ideMacCache, ""),
	}
	for name, vars := range cases {
		t.Run(name, func(t *testing.T) {
			got := runPOSIXHook(t, gw.envPath, vars)
			for _, k := range []string{"CLOUD_CODE_URL", "GOOGLE_GEMINI_BASE_URL", "AICODE_ENDPOINT_URL"} {
				if got[k] != gw.baseURL {
					t.Errorf("%s = %q, want %q", k, got[k], gw.baseURL)
				}
			}
			if got["GEMINI_API_KEY"] != "agy-byom-local" || got["AGY_BYOM_HOOK_ACTIVE"] != "1" {
				t.Errorf("vars = %v", got)
			}
		})
	}
}

func TestVSCodeHookLeavesOtherForksAlone(t *testing.T) {
	gw := installHookWithFakeGatewayCfg(t, "/bin/sh", enableVSCode)
	for name, vars := range map[string]map[string]string{
		"cursor":                   vscodeResolveVars(cursorMacCache, ""),
		"cursor with Code in path": vscodeResolveVars("/Users/u/Code/projects/Cursor/CachedData/abc", ""),
		"plain login shell":        {},
		"vscode terminal without resolve flag": {
			"VSCODE_CODE_CACHE_PATH": vscodeMacCache,
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := runPOSIXHook(t, gw.envPath, vars)
			for _, k := range strings.Fields(hookProbeVars) {
				if got[k] != "" {
					t.Errorf("%s leaked: %q", k, got[k])
				}
			}
		})
	}
}

func TestVSCodeHookScrubsIntegratedTerminal(t *testing.T) {
	gw := installHookWithFakeGatewayCfg(t, "/bin/sh", enableVSCode)
	got := runPOSIXHook(t, gw.envPath, map[string]string{
		"VSCODE_CODE_CACHE_PATH": vscodeMacCache,
		"CLOUD_CODE_URL":         gw.baseURL,
		"GOOGLE_GEMINI_BASE_URL": gw.baseURL,
		"AICODE_ENDPOINT_URL":    gw.baseURL,
		"GEMINI_API_KEY":         "agy-byom-local",
		"AGY_BYOM_HOOK_ACTIVE":   "1",
	})
	for _, k := range strings.Fields(hookProbeVars) {
		if got[k] != "" {
			t.Errorf("%s not scrubbed: %q", k, got[k])
		}
	}
}

// .zshrc and .zlogin both source env.sh during one VS Code env resolution; the
// second pass must keep the variables set by the first.
func TestVSCodeHookSurvivesBeingSourcedTwice(t *testing.T) {
	gw := installHookWithFakeGatewayCfg(t, "/bin/sh", enableVSCode)
	script := `. "$1"; . "$1"
for v in ` + hookProbeVars + `; do
  eval "val=\${$v:-}"
  printf '%s=%s\n' "$v" "$val"
done`
	cmd := exec.Command("/bin/sh", "-c", script, "sh", gw.envPath)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"VSCODE_RESOLVING_ENVIRONMENT=1",
		"VSCODE_CODE_CACHE_PATH=" + vscodeMacCache,
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sourcing twice: %v\n%s", err, out)
	}
	s := string(out)
	if !strings.Contains(s, "CLOUD_CODE_URL="+gw.baseURL) || !strings.Contains(s, "AGY_BYOM_HOOK_ACTIVE=1") {
		t.Fatalf("variables lost on second source:\n%s", s)
	}
}

func TestVSCodeHookDisablingRestoresDefaultScript(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX env hook only")
	}
	_, cfg := isolateSyncEnv(t)
	cfg.Server.Port = 24186
	st, err := InstallDesktopHook(cfg)
	if err != nil {
		t.Fatal(err)
	}
	base, _ := os.ReadFile(st.EnvFile)

	cfg.Antigravity.VSCodeExtension = true
	if _, err := InstallDesktopHook(cfg); err != nil {
		t.Fatal(err)
	}
	on, _ := os.ReadFile(st.EnvFile)
	if string(on) == string(base) || !strings.Contains(string(on), vscodeHookTag) {
		t.Fatal("enabling the option did not change the generated script")
	}

	cfg.Antigravity.VSCodeExtension = false
	if _, err := InstallDesktopHook(cfg); err != nil {
		t.Fatal(err)
	}
	off, _ := os.ReadFile(st.EnvFile)
	if string(off) != string(base) {
		t.Fatal("disabling the option did not restore the default script byte-for-byte")
	}
}

func TestVSCodeFishHookSyntaxAndMatching(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX env hook only")
	}
	fish, err := exec.LookPath("fish")
	if err != nil {
		t.Skip("fish not installed")
	}
	installHookWithFakeGatewayCfg(t, fish, enableVSCode)
	home := os.Getenv("HOME")
	hook := filepath.Join(home, ".config", "fish", "conf.d", "agy-byom.fish")
	if out, err := exec.Command(fish, "--no-execute", hook).CombinedOutput(); err != nil {
		t.Fatalf("fish -n: %v\n%s", err, out)
	}
	run := func(vars map[string]string) string {
		cmd := exec.Command(fish, "--no-config", "-c", `source $argv[1]; echo "CLOUD_CODE_URL=$CLOUD_CODE_URL"`, hook)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
		for k, v := range vars {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("fish: %v\n%s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if out := run(vscodeResolveVars(vscodeMacCache, "")); out == "CLOUD_CODE_URL=" {
		t.Error("fish hook did not inject for VS Code")
	}
	if out := run(vscodeResolveVars(cursorMacCache, "")); out != "CLOUD_CODE_URL=" {
		t.Errorf("fish hook injected for Cursor: %s", out)
	}
}
