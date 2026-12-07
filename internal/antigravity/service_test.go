package antigravity

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf16"
)

func mockServiceRunner(t *testing.T, fn func(name string, args ...string) ([]byte, error)) {
	t.Helper()
	orig := runServiceCmd
	runServiceCmd = fn
	t.Cleanup(func() {
		runServiceCmd = orig
	})
}

func setServiceTestHome(t *testing.T, home string) {
	t.Helper()
	// os.UserHomeDir uses HOME on Unix, but USERPROFILE on Windows.
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}

func TestInstallSystemdUserSuccess(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)

	var calls [][]string
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{name}, args...))
		return nil, nil
	})

	binPath := `/opt/My "Apps"/agy-byom`
	msg, err := installSystemdUser(binPath)
	if err != nil {
		t.Fatalf("installSystemdUser: %v", err)
	}
	unitPath := filepath.Join(home, ".config", "systemd", "user", "agy-byom.service")
	if !strings.Contains(msg, unitPath) {
		t.Fatalf("expected success message to mention %s, got %q", unitPath, msg)
	}
	raw, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatalf("read written unit: %v", err)
	}
	if !strings.Contains(string(raw), `ExecStart="/opt/My \"Apps\"/agy-byom" serve`) {
		t.Fatalf("unexpected unit content:\n%s", raw)
	}

	wantCalls := [][]string{
		{"systemctl", "--user", "daemon-reload"},
		{"systemctl", "--user", "enable", "agy-byom.service"},
		{"systemctl", "--user", "restart", "agy-byom.service"},
	}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("systemctl calls = %#v, want %#v", calls, wantCalls)
	}
}

func TestInstallSystemdUserFailuresSurfaceActionableErrors(t *testing.T) {
	cases := []struct {
		name      string
		failStep  string
		output    string
		wantCalls int
		wantCmd   string
	}{
		{
			name:      "daemon-reload fails without user bus",
			failStep:  "daemon-reload",
			output:    "Failed to connect to bus: No medium found\n",
			wantCalls: 1,
			wantCmd:   "systemctl --user daemon-reload",
		},
		{
			name:      "enable fails",
			failStep:  "enable",
			output:    "Failed to enable unit: permission denied\n",
			wantCalls: 2,
			wantCmd:   "systemctl --user enable agy-byom.service",
		},
		{
			name:      "restart fails",
			failStep:  "restart",
			output:    "Job for agy-byom.service failed because the control process exited with error code.\n",
			wantCalls: 3,
			wantCmd:   "systemctl --user restart agy-byom.service",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			setServiceTestHome(t, home)

			sentinel := errors.New("exit status 1")
			callCount := 0
			mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
				callCount++
				if name == "systemctl" && len(args) >= 2 && args[1] == tc.failStep {
					return []byte(tc.output), sentinel
				}
				return nil, nil
			})

			msg, err := installSystemdUser("/usr/local/bin/agy-byom")
			if err == nil {
				t.Fatalf("expected error when %s fails, got msg=%q", tc.failStep, msg)
			}
			if !errors.Is(err, sentinel) {
				t.Fatalf("expected wrapped sentinel error, got %v", err)
			}
			if callCount != tc.wantCalls {
				t.Fatalf("callCount = %d, want %d", callCount, tc.wantCalls)
			}
			unitPath := filepath.Join(home, ".config", "systemd", "user", "agy-byom.service")
			if _, statErr := os.Stat(unitPath); statErr != nil {
				t.Fatalf("unit file should still be written before failure: %v", statErr)
			}
			errText := err.Error()
			for _, want := range []string{unitPath, tc.wantCmd, strings.TrimSpace(tc.output), "agy-byom serve"} {
				if !strings.Contains(errText, want) {
					t.Fatalf("error %q missing expected detail %q", errText, want)
				}
			}
		})
	}
}

func TestInstallLaunchAgentSuccess(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)

	var calls [][]string
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{name}, args...))
		// Best-effort teardown commands commonly fail on first install.
		if name == "launchctl" && len(args) > 0 && (args[0] == "bootout" || args[0] == "unload") {
			return []byte("Could not find specified service"), errors.New("exit status 113")
		}
		return nil, nil
	})

	msg, err := installLaunchAgent("/usr/local/bin/agy-byom")
	if err != nil {
		t.Fatalf("installLaunchAgent: %v", err)
	}
	plistPath := filepath.Join(home, "Library", "LaunchAgents", "io.agy.byom.plist")
	if !strings.Contains(msg, plistPath) {
		t.Fatalf("expected message to mention %s, got %q", plistPath, msg)
	}
	if _, err := os.Stat(plistPath); err != nil {
		t.Fatalf("expected plist written at %s: %v", plistPath, err)
	}
	// bootstrap succeeded, so legacy load must not be called.
	if len(calls) != 3 || calls[2][1] != "bootstrap" {
		t.Fatalf("expected 3 calls ending in bootstrap, got %#v", calls)
	}
}

func TestInstallLaunchAgentFallbackToLoad(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)

	var calls [][]string
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{name}, args...))
		if name == "launchctl" && len(args) > 0 && args[0] == "bootstrap" {
			return []byte("Bootstrap failed: 5: Input/output error"), errors.New("exit status 5")
		}
		return nil, nil
	})

	msg, err := installLaunchAgent("/usr/local/bin/agy-byom")
	if err != nil {
		t.Fatalf("expected fallback load to succeed, got %v", err)
	}
	if !strings.Contains(msg, "io.agy.byom.plist") {
		t.Fatalf("unexpected msg: %q", msg)
	}
	if len(calls) != 4 || calls[3][1] != "load" {
		t.Fatalf("expected 4 calls ending in load fallback, got %#v", calls)
	}
}

func TestInstallLaunchAgentFailureSurfacesActionableError(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)

	bootErr := errors.New("exit status 5")
	loadErr := errors.New("exit status 1")
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		if name == "launchctl" && len(args) > 0 {
			switch args[0] {
			case "bootstrap":
				return []byte("Bootstrap failed: 5: Input/output error\n"), bootErr
			case "load":
				return []byte("Load failed: 125: Domain does not support specified action\n"), loadErr
			}
		}
		return nil, nil
	})

	msg, err := installLaunchAgent("/usr/local/bin/agy-byom")
	if err == nil {
		t.Fatalf("expected error when both bootstrap and load fail, got msg=%q", msg)
	}
	if !errors.Is(err, loadErr) {
		t.Fatalf("expected wrapped load fallback error, got %v", err)
	}
	plistPath := filepath.Join(home, "Library", "LaunchAgents", "io.agy.byom.plist")
	if _, statErr := os.Stat(plistPath); statErr != nil {
		t.Fatalf("plist should still be written before failure: %v", statErr)
	}
	errText := err.Error()
	for _, want := range []string{
		plistPath,
		"Bootstrap failed: 5: Input/output error",
		"Load failed: 125: Domain does not support specified action",
		"launchctl bootstrap",
		"agy-byom serve",
	} {
		if !strings.Contains(errText, want) {
			t.Fatalf("error %q missing expected detail %q", errText, want)
		}
	}
}

func TestInstallWindowsScheduledTaskSuccess(t *testing.T) {
	appData := t.TempDir()
	t.Setenv("APPDATA", appData)
	t.Setenv("USERNAME", "alice")
	t.Setenv("USERDOMAIN", "WORKSTATION")

	// Pre-create a legacy Startup folder VBS to verify it gets cleaned up.
	legacyVBS := windowsLegacyStartupVBSPath(appData)
	if err := os.MkdirAll(filepath.Dir(legacyVBS), 0o755); err != nil {
		t.Fatalf("mkdir legacy startup: %v", err)
	}
	if err := os.WriteFile(legacyVBS, []byte("legacy"), 0o644); err != nil {
		t.Fatalf("write legacy vbs: %v", err)
	}

	var calls [][]string
	var capturedXML string
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{name}, args...))
		if name == "schtasks" && len(args) >= 5 && args[0] == "/Create" && args[3] == "/XML" {
			raw, err := os.ReadFile(args[4])
			if err != nil {
				t.Fatalf("read task xml: %v", err)
			}
			if len(raw) < 2 || raw[0] != 0xFF || raw[1] != 0xFE {
				t.Fatalf("expected UTF-16LE BOM in task.xml, got %x", raw[:min(4, len(raw))])
			}
			u16 := make([]uint16, (len(raw)-2)/2)
			for i := range u16 {
				u16[i] = uint16(raw[2+i*2]) | uint16(raw[2+i*2+1])<<8
			}
			capturedXML = string(utf16.Decode(u16))
		}
		return nil, nil
	})

	msg, err := installWindowsStartup(`C:\Users\alice\AppData\Local\agy-byom\bin\agy-byom.exe`)
	if err != nil {
		t.Fatalf("installWindowsStartup: %v", err)
	}
	if !strings.Contains(msg, "Windows Scheduled Task") {
		t.Fatalf("unexpected msg: %q", msg)
	}
	if _, err := os.Stat(legacyVBS); !os.IsNotExist(err) {
		t.Errorf("expected legacy Startup VBS %s to be removed", legacyVBS)
	}
	serviceVBS := windowsServiceVBSPath(appData)
	vbsRaw, err := os.ReadFile(serviceVBS)
	if err != nil {
		t.Fatalf("read supervised VBS: %v", err)
	}
	if !strings.Contains(string(vbsRaw), `, 0, True)`) {
		t.Fatalf("expected supervised VBS with bWaitOnReturn=True, got:\n%s", vbsRaw)
	}
	for _, want := range []string{
		"<UserId>WORKSTATION\\alice</UserId>",
		"<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>",
		"<DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>",
		"<RestartOnFailure>",
		"<Command>wscript.exe</Command>",
	} {
		if !strings.Contains(capturedXML, want) {
			t.Errorf("task XML missing %q:\n%s", want, capturedXML)
		}
	}
	if len(calls) != 3 || calls[1][1] != "/Create" || calls[2][0] != "schtasks" || calls[2][1] != "/Run" {
		t.Fatalf("unexpected schtasks calls: %#v", calls)
	}
}
