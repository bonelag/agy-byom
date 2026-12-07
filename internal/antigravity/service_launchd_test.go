package antigravity

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// livePrintOutput mirrors the field layout of real
// `launchctl print gui/<uid>/io.agy.byom` output (captured on macOS 14,
// uid 501); only the identifiers are synthetic.
const livePrintOutput = `gui/501/io.agy.byom = {
	active count = 1
	path = /Users/test/Library/LaunchAgents/io.agy.byom.plist
	type = LaunchAgent
	state = running

	stdout path = /Users/test/Library/Logs/agy-byom.log
	stderr path = /Users/test/Library/Logs/agy-byom.log

	runs = 3
	pid = 8115
	last exit code = 0

	properties = keepalive | runatload | inferred program
}
`

func TestParseLaunchctlPrintLiveLayout(t *testing.T) {
	var st LaunchAgentStatus
	parseLaunchctlPrint(livePrintOutput, &st)
	if st.State != "running" || st.PID != 8115 || st.Runs != 3 || st.LastExitCode != 0 {
		t.Fatalf("scalar fields wrong: %+v", st)
	}
	if !st.HasLastExit {
		t.Fatalf("expected HasLastExit for a numeric last exit code: %+v", st)
	}
	if !st.KeepAlive || !st.RunAtLoad {
		t.Fatalf("properties not parsed: %+v", st)
	}
	if st.LogPath != "/Users/test/Library/Logs/agy-byom.log" {
		t.Fatalf("log path wrong: %+v", st)
	}
}

func TestParseLaunchctlPrintNonZeroExit(t *testing.T) {
	var st LaunchAgentStatus
	parseLaunchctlPrint("	state = waiting\n	runs = 42\n	last exit code = 1\n	properties = runatload | inferred program\n", &st)
	if st.State != "waiting" || st.Runs != 42 || st.LastExitCode != 1 || st.PID != 0 {
		t.Fatalf("crash-loop snapshot wrong: %+v", st)
	}
	if !st.HasLastExit {
		t.Fatalf("expected HasLastExit for exit code 1: %+v", st)
	}
	if st.KeepAlive || !st.RunAtLoad {
		t.Fatalf("properties wrong: %+v", st)
	}
}

// TestParseLaunchctlPrintNeverExited pins Bug B: launchctl prints
// "last exit code = (never exited)" for a job that never exited. That must
// NOT be reported as exit code 0 (which reads as "clean exit").
func TestParseLaunchctlPrintNeverExited(t *testing.T) {
	var st LaunchAgentStatus
	parseLaunchctlPrint("	state = running\n\truns = 1\n\tpid = 4242\n\tlast exit code = (never exited)\n", &st)
	if st.HasLastExit {
		t.Fatalf("HasLastExit must be false for '(never exited)': %+v", st)
	}
	if st.LastExitCode != 0 {
		t.Fatalf("LastExitCode must stay 0 when unset: %+v", st)
	}
	if st.State != "running" || st.PID != 4242 || st.Runs != 1 {
		t.Fatalf("other fields wrong: %+v", st)
	}
}

// TestParseLaunchctlPrintIgnoresNestedSubsections pins the guard against a
// nested subsection clobbering the job-level state/pid values.
func TestParseLaunchctlPrintIgnoresNestedSubsections(t *testing.T) {
	out := `gui/501/io.agy.byom = {
	state = running
	pid = 8115
	endpoints = {
		com.example.thing = {
			state = not running
			pid = 999
			last exit code = 3
		}
	}
	properties = keepalive
}
`
	var st LaunchAgentStatus
	parseLaunchctlPrint(out, &st)
	if st.State != "running" {
		t.Fatalf("nested state overwrote job state: %+v", st)
	}
	if st.PID != 8115 {
		t.Fatalf("nested pid overwrote job pid: %+v", st)
	}
	if st.LastExitCode != 0 || st.HasLastExit {
		t.Fatalf("nested last exit code leaked: %+v", st)
	}
	if !st.KeepAlive {
		t.Fatalf("top-level properties lost: %+v", st)
	}
}

func TestLaunchAgentStatusNotInstalled(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		if name == "launchctl" && args[0] == "print" {
			return []byte("Could not find service \"io.agy.byom\" in domain for port"), errors.New("exit status 113")
		}
		t.Fatalf("unexpected command: %s %v", name, args)
		return nil, nil
	})
	st := GetLaunchAgentStatus()
	if st.PlistExists || st.Loaded || st.PrintError == "" {
		t.Fatalf("expected absent agent with print error, got %+v", st)
	}
}

func TestLaunchAgentStatusLoadedHealthy(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	plistPath := filepath.Join(home, "Library", "LaunchAgents", "io.agy.byom.plist")
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plistPath, []byte(buildLaunchAgentPlist("/usr/local/bin/agy-byom", filepath.Join(home, "Library", "Logs", "agy-byom.log"))), 0o644); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(home, "Library", "Logs", "agy-byom.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("banner\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	printOut := strings.ReplaceAll(livePrintOutput, "/Users/test", home)
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		switch {
		case name == "plutil":
			return []byte(plistPath + ": OK\n"), nil
		case name == "launchctl" && args[0] == "print":
			return []byte(printOut), nil
		}
		t.Fatalf("unexpected command: %s %v", name, args)
		return nil, nil
	})
	st := GetLaunchAgentStatus()
	if !st.PlistExists || !st.Loaded || st.State != "running" || st.PID != 8115 {
		t.Fatalf("healthy snapshot wrong: %+v", st)
	}
	if st.LogSizeBytes != int64(len("banner\n")) {
		t.Fatalf("log size wrong: %+v", st)
	}
	// PlistValid depends on plutil existing on the test host (macOS yes,
	// Linux CI no); both outcomes are legitimate, but the error text must
	// explain a skipped lint.
	if !st.PlistValid && st.PlistError != "plutil not available; lint skipped" {
		t.Fatalf("unexpected lint outcome: %+v", st)
	}
}

func TestLaunchAgentStatusPlistLintFailure(t *testing.T) {
	if _, err := os.Stat("/usr/bin/plutil"); err != nil {
		t.Skip("plutil not present; lint-failure path only reachable where LookPath finds it")
	}
	home := t.TempDir()
	setServiceTestHome(t, home)
	plistPath := filepath.Join(home, "Library", "LaunchAgents", "io.agy.byom.plist")
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plistPath, []byte("<plist>truncated"), 0o644); err != nil {
		t.Fatal(err)
	}
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		switch {
		case name == "plutil":
			return []byte(plistPath + ": Unexpected character < at line 1\n"), errors.New("exit status 1")
		case name == "launchctl" && args[0] == "print":
			return []byte("Could not find service"), errors.New("exit status 113")
		}
		t.Fatalf("unexpected command: %s %v", name, args)
		return nil, nil
	})
	st := GetLaunchAgentStatus()
	if !st.PlistExists || st.PlistValid || !strings.Contains(st.PlistError, "Unexpected character") {
		t.Fatalf("truncated plist not surfaced: %+v", st)
	}
}

func TestUninstallLaunchAgentSuccess(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	plistPath := filepath.Join(home, "Library", "LaunchAgents", "io.agy.byom.plist")
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plistPath, []byte("plist"), 0o644); err != nil {
		t.Fatal(err)
	}
	uid := strconv.Itoa(os.Getuid())
	var calls [][]string
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{name}, args...))
		switch {
		case name == "launchctl" && args[0] == "bootout":
			return nil, nil
		case name == "launchctl" && args[0] == "unload":
			return []byte("Unload failed: 5: Input/output error"), errors.New("exit status 5")
		case name == "launchctl" && args[0] == "print":
			return []byte("Could not find service"), errors.New("exit status 113")
		}
		t.Fatalf("unexpected command: %s %v", name, args)
		return nil, nil
	})
	msg, err := uninstallLaunchAgent(plistPath)
	if err != nil {
		t.Fatalf("uninstall should succeed when job is gone despite unload error: %v", err)
	}
	if !strings.Contains(msg, plistPath) {
		t.Fatalf("msg missing plist path: %q", msg)
	}
	if _, statErr := os.Stat(plistPath); !os.IsNotExist(statErr) {
		t.Fatalf("plist should be removed, stat err = %v", statErr)
	}
	want := [][]string{
		{"launchctl", "bootout", "gui/" + uid, plistPath},
		{"launchctl", "unload", plistPath},
		{"launchctl", "print", "gui/" + uid + "/io.agy.byom"},
	}
	if len(calls) != len(want) {
		t.Fatalf("calls = %#v, want %#v", calls, want)
	}
	for i := range want {
		for j := range want[i] {
			if calls[i][j] != want[i][j] {
				t.Fatalf("call %d = %#v, want %#v", i, calls[i], want[i])
			}
		}
	}
}

func TestUninstallLaunchAgentStillLoadedKeepsPlist(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	plistPath := filepath.Join(home, "Library", "LaunchAgents", "io.agy.byom.plist")
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plistPath, []byte("plist"), 0o644); err != nil {
		t.Fatal(err)
	}
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		switch {
		case name == "launchctl" && args[0] == "bootout":
			return []byte("Boot-out failed: 150: Operation not permitted while System Integrity Protection is engaged"), errors.New("exit status 150")
		case name == "launchctl" && args[0] == "unload":
			return []byte("Unload failed: 5: Input/output error"), errors.New("exit status 5")
		case name == "launchctl" && args[0] == "print":
			return []byte(livePrintOutput), nil
		}
		t.Fatalf("unexpected command: %s %v", name, args)
		return nil, nil
	})
	msg, err := uninstallLaunchAgent(plistPath)
	if err == nil {
		t.Fatalf("expected error when job still loaded, got msg=%q", msg)
	}
	if _, statErr := os.Stat(plistPath); statErr != nil {
		t.Fatalf("plist must be kept for retry, stat err = %v", statErr)
	}
	for _, want := range []string{"still loaded", "plist at " + plistPath, "launchctl bootout gui/"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q missing %q", err, want)
		}
	}
}

// TestUninstallLaunchAgentSSHDomainErrorKeepsPlist pins Bug A: from an SSH /
// non-GUI session `launchctl print` fails with a DOMAIN error, not with the
// not-found error. Such a failure says nothing about the job's state, so the
// plist must be preserved and the user told how to unload it.
func TestUninstallLaunchAgentSSHDomainErrorKeepsPlist(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	plistPath := filepath.Join(home, "Library", "LaunchAgents", "io.agy.byom.plist")
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plistPath, []byte("plist"), 0o644); err != nil {
		t.Fatal(err)
	}
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		switch {
		case name == "launchctl" && args[0] == "bootout":
			return []byte("Boot-out failed: 125: Domain does not support specified action"), errors.New("exit status 125")
		case name == "launchctl" && args[0] == "unload":
			return []byte("Unload failed: 125: Domain does not support specified action"), errors.New("exit status 125")
		case name == "launchctl" && args[0] == "print":
			return []byte("Could not bootstrap: 125: Domain does not support specified action"), errors.New("exit status 125")
		}
		t.Fatalf("unexpected command: %s %v", name, args)
		return nil, nil
	})
	msg, err := uninstallLaunchAgent(plistPath)
	if err == nil {
		t.Fatalf("expected error for an unreachable domain, got msg=%q", msg)
	}
	if _, statErr := os.Stat(plistPath); statErr != nil {
		t.Fatalf("plist must be kept when the domain is unreachable, stat err = %v", statErr)
	}
	for _, want := range []string{"GUI session", "launchctl bootout gui/"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q missing %q", err, want)
		}
	}
}

// TestUninstallLaunchAgentSSHPrintNotFoundButDomainUnreachable covers the
// nastiest SSH case: `launchctl print` answers "Could not find service"
// (which looks like a confirmation) while the teardown itself failed with a
// domain error, proving the GUI domain was never reachable. The plist must
// survive so the user can unload the agent from a real GUI session.
func TestUninstallLaunchAgentSSHPrintNotFoundButDomainUnreachable(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	plistPath := filepath.Join(home, "Library", "LaunchAgents", "io.agy.byom.plist")
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plistPath, []byte("plist"), 0o644); err != nil {
		t.Fatal(err)
	}
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		switch {
		case name == "launchctl" && args[0] == "bootout":
			return []byte("Boot-out failed: 125: Domain does not support specified action"), errors.New("exit status 125")
		case name == "launchctl" && args[0] == "unload":
			return []byte("Unload failed: 125: Domain does not support specified action"), errors.New("exit status 125")
		case name == "launchctl" && args[0] == "print":
			return []byte("Could not find service \"io.agy.byom\" in domain for port"), errors.New("exit status 113")
		}
		t.Fatalf("unexpected command: %s %v", name, args)
		return nil, nil
	})
	_, err := uninstallLaunchAgent(plistPath)
	if err == nil {
		t.Fatalf("expected error when the GUI domain was never reachable")
	}
	if _, statErr := os.Stat(plistPath); statErr != nil {
		t.Fatalf("plist must be kept when the domain is unreachable, stat err = %v", statErr)
	}
	if !strings.Contains(err.Error(), "GUI session") {
		t.Fatalf("error %q should tell the user to use a GUI session", err)
	}
}

// TestUninstallLaunchAgentUnknownPrintErrorKeepsPlist covers any other
// launchctl failure: the job state is unknown, so the plist stays.
func TestUninstallLaunchAgentUnknownPrintErrorKeepsPlist(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	plistPath := filepath.Join(home, "Library", "LaunchAgents", "io.agy.byom.plist")
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plistPath, []byte("plist"), 0o644); err != nil {
		t.Fatal(err)
	}
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		switch {
		case name == "launchctl" && args[0] == "bootout":
			return nil, nil
		case name == "launchctl" && args[0] == "unload":
			return nil, nil
		case name == "launchctl" && args[0] == "print":
			return []byte("something unexpected happened"), errors.New("exit status 1")
		}
		t.Fatalf("unexpected command: %s %v", name, args)
		return nil, nil
	})
	_, err := uninstallLaunchAgent(plistPath)
	if err == nil {
		t.Fatalf("expected error for an unclassifiable launchctl failure")
	}
	if _, statErr := os.Stat(plistPath); statErr != nil {
		t.Fatalf("plist must be kept when the job state is unknown, stat err = %v", statErr)
	}
}

func TestUninstallLaunchAgentAlreadyAbsentIsSuccess(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	plistPath := filepath.Join(home, "Library", "LaunchAgents", "io.agy.byom.plist")
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		if name == "plutil" {
			t.Fatalf("plutil must not run when plist is absent")
		}
		return []byte("Could not find specified service"), errors.New("exit status 113")
	})
	msg, err := uninstallLaunchAgent(plistPath)
	if err != nil || !strings.Contains(msg, plistPath) {
		t.Fatalf("idempotent uninstall failed: msg=%q err=%v", msg, err)
	}
}

func TestInstallLaunchAgentAtomicWritePreservesMode(t *testing.T) {
	home := t.TempDir()
	setServiceTestHome(t, home)
	plistPath := filepath.Join(home, "Library", "LaunchAgents", "io.agy.byom.plist")
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		t.Fatal(err)
	}
	// Pre-existing plist with a user-chosen mode must survive reinstall.
	if err := os.WriteFile(plistPath, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	mockServiceRunner(t, func(name string, args ...string) ([]byte, error) {
		return nil, nil
	})
	if _, err := installLaunchAgent("/usr/local/bin/agy-byom"); err != nil {
		t.Fatalf("installLaunchAgent: %v", err)
	}
	info, err := os.Stat(plistPath)
	if err != nil {
		t.Fatal(err)
	}
	// POSIX permission bits are meaningless on Windows (the filesystem does
	// not model them), so only assert the preserved mode where it exists.
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("atomic replace lost existing mode: %v", info.Mode().Perm())
	}
	// No temp-file droppings next to the plist.
	entries, err := os.ReadDir(filepath.Dir(plistPath))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".agy-byom-rc-") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
}

// TestClassifyLaunchctl pins the exit-code / wording contract used by the
// uninstall verification.
func TestClassifyLaunchctl(t *testing.T) {
	cases := []struct {
		name string
		out  string
		err  error
		want launchctlOutcome
	}{
		{"success is loaded", "", nil, launchctlLoaded},
		{"exit 113 is gone", "Could not find service", errors.New("exit status 113"), launchctlGone},
		{"not-found wording is gone", "Could not find specified service", errors.New("exit status 1"), launchctlGone},
		{"domain error is unknown", "Could not bootstrap: 125: Domain does not support specified action", errors.New("exit status 125"), launchctlUnknown},
		{"permission error is unknown", "Operation not permitted", errors.New("exit status 1"), launchctlUnknown},
		{"other error is unknown", "something unexpected", errors.New("exit status 1"), launchctlUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyLaunchctl([]byte(tc.out), tc.err); got != tc.want {
				t.Fatalf("classifyLaunchctl(%q) = %v, want %v", tc.out, got, tc.want)
			}
		})
	}
}

// TestLaunchctlExitCode covers both the concrete exec.ExitError and the
// textual form used by test doubles.
func TestLaunchctlExitCode(t *testing.T) {
	if got := launchctlExitCode(nil); got != 0 {
		t.Fatalf("nil error exit code = %d, want 0", got)
	}
	if got := launchctlExitCode(errors.New("exit status 113")); got != 113 {
		t.Fatalf("textual exit code = %d, want 113", got)
	}
	if got := launchctlExitCode(errors.New("boom")); got != -1 {
		t.Fatalf("unknown exit code = %d, want -1", got)
	}
}
