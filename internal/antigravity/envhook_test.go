package antigravity

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type fakeGateway struct {
	envPath string
	baseURL string
	srv     *httptest.Server
}

// installHookWithFakeGateway installs the env hook pointing at a local
// /healthz stub and returns the generated script path plus the gateway URL.
func installHookWithFakeGateway(t *testing.T, shell string) fakeGateway {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX env hook only")
	}
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not available")
	}
	_, cfg := isolateSyncEnv(t)
	t.Setenv("SHELL", shell)
	t.Setenv("ZDOTDIR", "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			_, _ = w.Write([]byte("ok"))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	cfg.Server.Port = srv.Listener.Addr().(*net.TCPAddr).Port

	if _, err := InstallDesktopHook(cfg); err != nil {
		t.Fatalf("InstallDesktopHook: %v", err)
	}
	envPath, err := envScriptPath()
	if err != nil {
		t.Fatal(err)
	}
	return fakeGateway{envPath: envPath, baseURL: srv.URL, srv: srv}
}

const hookProbeVars = "CLOUD_CODE_URL GOOGLE_GEMINI_BASE_URL AICODE_ENDPOINT_URL GEMINI_API_KEY AGY_BYOM_HOOK_ACTIVE"

// runPOSIXHook sources env.sh in /bin/sh with exactly the given variables
// (plus PATH) and returns the probe variables it ends up with.
func runPOSIXHook(t *testing.T, scriptPath string, vars map[string]string) map[string]string {
	t.Helper()
	script := `. "$1"
for v in ` + hookProbeVars + `; do
  eval "val=\${$v:-}"
  printf '%s=%s\n' "$v" "$val"
done
printf '_agy_byom_resolving=%s\n' "${_agy_byom_resolving:-}"`
	cmd := exec.Command("/bin/sh", "-c", script, "sh", scriptPath)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	for k, v := range vars {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sourcing hook: %v\n%s", err, out)
	}
	got := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			got[k] = v
		}
	}
	if got["_agy_byom_resolving"] != "" {
		t.Fatalf("hook leaked its helper variable: %q", got["_agy_byom_resolving"])
	}
	return got
}

const (
	ideLinuxCache = "/home/u/.config/Antigravity IDE/CachedData/0218207"
	ideMacCache   = "/Users/u/Library/Application Support/Antigravity IDE/CachedData/0218207"
)

func TestEnvHookInjectsForAntigravityLaunchers(t *testing.T) {
	gw := installHookWithFakeGateway(t, "/bin/sh")

	cases := []struct {
		name string
		vars map[string]string
	}{
		{"desktop app", map[string]string{"ANTIGRAVITY_RESOLVING_ENVIRONMENT": "1"}},
		{"IDE linux user-data", map[string]string{
			"VSCODE_RESOLVING_ENVIRONMENT": "1",
			"VSCODE_CODE_CACHE_PATH":       ideLinuxCache,
		}},
		{"IDE macOS user-data", map[string]string{
			"VSCODE_RESOLVING_ENVIRONMENT": "1",
			"VSCODE_CODE_CACHE_PATH":       ideMacCache,
		}},
		{"IDE custom user-data-dir, matched by NLS install path", map[string]string{
			"VSCODE_RESOLVING_ENVIRONMENT": "1",
			"VSCODE_CODE_CACHE_PATH":       "/tmp/custom-profile/CachedData/0218207",
			"VSCODE_NLS_CONFIG":            `{"defaultMessagesFile":"/opt/Antigravity IDE/resources/app/out/nls.messages.json"}`,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := runPOSIXHook(t, gw.envPath, tc.vars)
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

func TestEnvHookIgnoresOtherVSCodeForks(t *testing.T) {
	gw := installHookWithFakeGateway(t, "/bin/sh")

	for name, vars := range map[string]map[string]string{
		"vscode": {
			"VSCODE_RESOLVING_ENVIRONMENT": "1",
			"VSCODE_CODE_CACHE_PATH":       "/home/u/.config/Code/CachedData/abc",
			"VSCODE_NLS_CONFIG":            `{"defaultMessagesFile":"/usr/share/code/resources/app/out/nls.messages.json"}`,
		},
		"cursor": {
			"VSCODE_RESOLVING_ENVIRONMENT": "1",
			"VSCODE_CODE_CACHE_PATH":       "/home/u/.config/Cursor/CachedData/abc",
		},
		"plain login shell": {},
		"IDE terminal without resolve flag": {
			"VSCODE_CODE_CACHE_PATH": ideLinuxCache,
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

func TestEnvHookScrubsChildShellsOfAntigravityIDE(t *testing.T) {
	gw := installHookWithFakeGateway(t, "/bin/sh")

	// An integrated terminal inherits the resolved variables plus the IDE's
	// VSCODE_* variables, but never the resolve flag itself.
	got := runPOSIXHook(t, gw.envPath, map[string]string{
		"VSCODE_CODE_CACHE_PATH":               ideLinuxCache,
		"CLOUD_CODE_URL":                       gw.baseURL,
		"GOOGLE_GEMINI_BASE_URL":               gw.baseURL,
		"AICODE_ENDPOINT_URL":                  gw.baseURL,
		"GEMINI_API_KEY":                       "agy-byom-local",
		"AGY_BYOM_HOOK_ACTIVE":                 "1",
		"AGY_BYOM_ORIG_GOOGLE_GEMINI_BASE_URL": "https://user.example",
	})
	want := map[string]string{
		"CLOUD_CODE_URL":         "",
		"GOOGLE_GEMINI_BASE_URL": "https://user.example",
		"AICODE_ENDPOINT_URL":    "",
		"GEMINI_API_KEY":         "",
		"AGY_BYOM_HOOK_ACTIVE":   "",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestEnvHookSkipsIDEWhenGatewayDown(t *testing.T) {
	gw := installHookWithFakeGateway(t, "/bin/sh")
	gw.srv.Close()
	got := runPOSIXHook(t, gw.envPath, map[string]string{
		"VSCODE_RESOLVING_ENVIRONMENT": "1",
		"VSCODE_CODE_CACHE_PATH":       ideLinuxCache,
	})
	if got["CLOUD_CODE_URL"] != "" || got["AGY_BYOM_HOOK_ACTIVE"] != "" {
		t.Fatalf("hook injected with gateway down: %v", got)
	}
}

func TestFishHookMatchesAntigravityIDE(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX env hook only")
	}
	fish, err := exec.LookPath("fish")
	if err != nil {
		t.Skip("fish not installed")
	}
	installHookWithFakeGateway(t, fish)
	home := os.Getenv("HOME")
	hook := filepath.Join(home, ".config", "fish", "conf.d", "agy-byom.fish")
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
	if out := run(map[string]string{
		"VSCODE_RESOLVING_ENVIRONMENT": "1",
		"VSCODE_CODE_CACHE_PATH":       ideMacCache,
	}); out == "CLOUD_CODE_URL=" {
		t.Errorf("fish hook did not inject for Antigravity IDE")
	}
	if out := run(map[string]string{
		"VSCODE_RESOLVING_ENVIRONMENT": "1",
		"VSCODE_CODE_CACHE_PATH":       "/home/u/.config/Code/CachedData/x",
	}); out != "CLOUD_CODE_URL=" {
		t.Errorf("fish hook injected for VS Code: %s", out)
	}
}

func TestWindowsLauncherAutoStartsGatewayAndFailsSafe(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows launcher test only")
	}
	_, cfg := isolateSyncEnv(t)
	cfg.Server.Port = 24189
	st, err := InstallDesktopHook(cfg)
	if err != nil {
		t.Fatalf("InstallDesktopHook: %v", err)
	}
	raw, err := os.ReadFile(st.EnvFile)
	if err != nil {
		t.Fatalf("read launcher: %v", err)
	}
	text := string(raw)
	if !strings.Contains(text, "\r\n") {
		t.Error("launcher should use CRLF line endings for cmd.exe labels")
	}
	for _, want := range []string{
		`set "BYOM_BASE=http://127.0.0.1:24189"`,
		`curl.exe -fsS --max-time 1 "%BYOM_BASE%/healthz"`,
		`start "" wscript.exe "%BYOM_VBS%"`,
		`if defined BYOM_UP (`,
		`set "CLOUD_CODE_URL=%BYOM_BASE%"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("launcher missing %q", want)
		}
	}
}
