package antigravity

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf16"
)

// launchAgentLabel is the LaunchAgent label used by agy-byom.
const launchAgentLabel = "io.agy.byom"

// InstallService installs agy-byom as a user-level background daemon for the
// current OS (Linux systemd --user, macOS LaunchAgent, Windows Startup script).
func InstallService(binaryPath string) (string, error) {
	if binaryPath == "" {
		exe, err := os.Executable()
		if err != nil {
			return "", err
		}
		binaryPath = exe
	}
	absBin, err := filepath.Abs(binaryPath)
	if err != nil {
		return "", err
	}

	switch runtime.GOOS {
	case "linux":
		return installSystemdUser(absBin)
	case "darwin":
		return installLaunchAgent(absBin)
	case "windows":
		return installWindowsStartup(absBin)
	default:
		return "", fmt.Errorf("unsupported OS %q for automatic service installation", runtime.GOOS)
	}
}

func UninstallService() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch runtime.GOOS {
	case "linux":
		_ = exec.Command("systemctl", "--user", "disable", "--now", "agy-byom.service").Run()
		unitPath := filepath.Join(home, ".config", "systemd", "user", "agy-byom.service")
		_ = os.Remove(unitPath)
		_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
		return "Removed systemd --user unit: " + unitPath, nil
	case "darwin":
		return uninstallLaunchAgent(filepath.Join(home, "Library", "LaunchAgents", launchAgentLabel+".plist"))
	case "windows":
		return uninstallWindowsService()
	default:
		return "", fmt.Errorf("unsupported OS %q", runtime.GOOS)
	}
}

var runServiceCmd = func(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

var startServiceCmd = func(name string, args ...string) error {
	return exec.Command(name, args...).Start()
}

// ServiceInstalled reports whether an agy-byom user-level background service
// is configured for the current OS.
func ServiceInstalled() bool {
	return serviceInstalledForOS(runtime.GOOS)
}

func serviceInstalledForOS(goos string) bool {
	switch goos {
	case "linux":
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		_, err = os.Stat(filepath.Join(home, ".config", "systemd", "user", "agy-byom.service"))
		return err == nil
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		_, err = os.Stat(filepath.Join(home, "Library", "LaunchAgents", launchAgentLabel+".plist"))
		return err == nil
	case "windows":
		appData := strings.TrimSpace(os.Getenv("APPDATA"))
		if appData == "" {
			return false
		}
		if _, err := os.Stat(windowsServiceVBSPath(appData)); err == nil {
			return true
		}
		_, err := os.Stat(filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", "Startup", "agy-byom.vbs"))
		return err == nil
	default:
		return false
	}
}

// RestartService restarts an installed agy-byom user-level background service
// for the current OS. When no service is installed, it returns (false, nil).
func RestartService() (bool, error) {
	return restartServiceForOS(runtime.GOOS)
}

func restartServiceForOS(goos string) (bool, error) {
	switch goos {
	case "linux":
		return restartSystemdUser()
	case "darwin":
		return restartLaunchAgent()
	case "windows":
		return restartWindowsStartup()
	default:
		return false, nil
	}
}

func restartSystemdUser() (bool, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return false, err
	}
	unitPath := filepath.Join(home, ".config", "systemd", "user", "agy-byom.service")
	if _, err := os.Stat(unitPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if out, err := runServiceCmd("systemctl", "--user", "restart", "agy-byom.service"); err != nil {
		if detail := formatServiceCmdOutput(out); detail != "" {
			return false, fmt.Errorf("systemctl --user restart agy-byom.service failed (%w: %s)", err, detail)
		}
		return false, fmt.Errorf("systemctl --user restart agy-byom.service failed: %w", err)
	}
	return true, nil
}

func restartLaunchAgent() (bool, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return false, err
	}
	plistPath := filepath.Join(home, "Library", "LaunchAgents", launchAgentLabel+".plist")
	if _, err := os.Stat(plistPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	uid := strconv.Itoa(os.Getuid())
	label := launchAgentLabelFromPlist(plistPath)
	target := "gui/" + uid + "/" + label
	kickOut, kickErr := runServiceCmd("launchctl", "kickstart", "-k", target)
	if kickErr == nil {
		return true, nil
	}

	_, _ = runServiceCmd("launchctl", "bootout", "gui/"+uid, plistPath)
	bootOut, bootErr := runServiceCmd("launchctl", "bootstrap", "gui/"+uid, plistPath)
	if bootErr == nil {
		return true, nil
	}

	_, _ = runServiceCmd("launchctl", "unload", plistPath)
	loadOut, loadErr := runServiceCmd("launchctl", "load", plistPath)
	if loadErr == nil {
		return true, nil
	}

	return false, fmt.Errorf(
		"restart LaunchAgent %s failed (kickstart: %v: %s; bootstrap: %v: %s; load: %w: %s)",
		label,
		kickErr, formatServiceCmdOutput(kickOut),
		bootErr, formatServiceCmdOutput(bootOut),
		loadErr, formatServiceCmdOutput(loadOut),
	)
}

func restartWindowsStartup() (bool, error) {
	appData := strings.TrimSpace(os.Getenv("APPDATA"))
	if appData == "" {
		return false, nil
	}
	// Scheduled Task installs remove the legacy Startup VBS; restart the owner
	// rather than silently treating the supervised gateway as uninstalled.
	if _, err := os.Stat(windowsServiceVBSPath(appData)); err == nil {
		if out, err := runServiceCmd("schtasks", "/End", "/TN", windowsTaskName); err != nil {
			return false, fmt.Errorf("stop Windows Scheduled Task %s: %w: %s", windowsTaskName, err, formatServiceCmdOutput(out))
		}
		if out, err := runServiceCmd("schtasks", "/Run", "/TN", windowsTaskName); err != nil {
			return false, fmt.Errorf("start Windows Scheduled Task %s: %w: %s", windowsTaskName, err, formatServiceCmdOutput(out))
		}
		return true, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	vbsPath := filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", "Startup", "agy-byom.vbs")
	if _, err := os.Stat(vbsPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	// Best-effort stop any existing agy-byom.exe background serve process (excluding self)
	// before relaunching via the Startup launcher so the new instance can bind port 24180.
	_, _ = runServiceCmd("taskkill", "/F", "/FI", fmt.Sprintf("PID ne %d", os.Getpid()), "/IM", "agy-byom.exe")
	if err := startServiceCmd("wscript.exe", vbsPath); err != nil {
		return false, fmt.Errorf("relaunch Windows Startup launcher %s: %w", vbsPath, err)
	}
	return true, nil
}

func formatServiceCmdOutput(out []byte) string {
	return strings.Join(strings.Fields(strings.TrimSpace(string(out))), " ")
}

func wrapServiceCmdErr(unitKind, path, cmdDesc string, out []byte, err error, hint string) error {
	if detail := formatServiceCmdOutput(out); detail != "" {
		return fmt.Errorf("wrote %s at %s, but %q failed (%w: %s); %s", unitKind, path, cmdDesc, err, detail, hint)
	}
	return fmt.Errorf("wrote %s at %s, but %q failed (%w); %s", unitKind, path, cmdDesc, err, hint)
}

func installSystemdUser(absBin string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		return "", err
	}
	unitPath := filepath.Join(unitDir, "agy-byom.service")
	content := fmt.Sprintf(`[Unit]
Description=Antigravity BYOM Local Gateway (agy-byom)
After=network-online.target

[Service]
Type=simple
ExecStart=%s serve
Restart=on-failure
RestartSec=3
NoNewPrivileges=true
PrivateTmp=true

[Install]
WantedBy=default.target
`, quoteSystemdArg(absBin))
	if err := os.WriteFile(unitPath, []byte(content), 0o644); err != nil {
		return "", err
	}
	if out, err := runServiceCmd("systemctl", "--user", "daemon-reload"); err != nil {
		return "", wrapServiceCmdErr(
			"systemd user unit",
			unitPath,
			"systemctl --user daemon-reload",
			out,
			err,
			`ensure a systemd --user session is active or start the gateway manually with "agy-byom serve"`,
		)
	}
	if out, err := runServiceCmd("systemctl", "--user", "enable", "agy-byom.service"); err != nil {
		return "", wrapServiceCmdErr(
			"systemd user unit",
			unitPath,
			"systemctl --user enable agy-byom.service",
			out,
			err,
			`check "systemctl --user status agy-byom.service" or start the gateway manually with "agy-byom serve"`,
		)
	}
	if out, err := runServiceCmd("systemctl", "--user", "restart", "agy-byom.service"); err != nil {
		return "", wrapServiceCmdErr(
			"systemd user unit",
			unitPath,
			"systemctl --user restart agy-byom.service",
			out,
			err,
			`check "systemctl --user status agy-byom.service" and "journalctl --user -u agy-byom.service", or start the gateway manually with "agy-byom serve"`,
		)
	}
	return fmt.Sprintf("Installed and enabled systemd user service at %s", unitPath), nil
}

func installLaunchAgent(absBin string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	logDir := filepath.Join(home, "Library", "Logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return "", err
	}
	logPath := filepath.Join(logDir, "agy-byom.log")
	plistPath := filepath.Join(dir, "io.agy.byom.plist")
	content := buildLaunchAgentPlist(absBin, logPath)
	// Atomic replace so a crash mid-write can never leave a truncated plist
	// that launchd silently refuses to load at next login.
	if err := writeFileAtomicPreserveMode(plistPath, []byte(content), 0o644); err != nil {
		return "", err
	}
	uid := strconv.Itoa(os.Getuid())
	// Best-effort teardown of any previously loaded agent before bootstrapping.
	_, _ = runServiceCmd("launchctl", "bootout", "gui/"+uid, plistPath)
	_, _ = runServiceCmd("launchctl", "unload", plistPath)
	if bootOut, bootErr := runServiceCmd("launchctl", "bootstrap", "gui/"+uid, plistPath); bootErr != nil {
		if loadOut, loadErr := runServiceCmd("launchctl", "load", plistPath); loadErr != nil {
			bootDesc := bootErr.Error()
			if d := formatServiceCmdOutput(bootOut); d != "" {
				bootDesc = fmt.Sprintf("%v: %s", bootErr, d)
			}
			if d := formatServiceCmdOutput(loadOut); d != "" {
				return "", fmt.Errorf(
					"wrote LaunchAgent plist at %s (logs: %s), but launchctl failed (bootstrap: %s; load fallback: %w: %s); run \"launchctl bootstrap gui/%s %s\" from a logged-in macOS GUI session or start the gateway manually with \"agy-byom serve\"",
					plistPath, logPath, bootDesc, loadErr, d, uid, plistPath,
				)
			}
			return "", fmt.Errorf(
				"wrote LaunchAgent plist at %s (logs: %s), but launchctl failed (bootstrap: %s; load fallback: %w); run \"launchctl bootstrap gui/%s %s\" from a logged-in macOS GUI session or start the gateway manually with \"agy-byom serve\"",
				plistPath, logPath, bootDesc, loadErr, uid, plistPath,
			)
		}
	}
	return fmt.Sprintf("Installed and loaded LaunchAgent at %s (logs: %s)", plistPath, logPath), nil
}

func buildLaunchAgentPlist(absBin, logPath string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>io.agy.byom</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>serve</string>
  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, xmlEscape(absBin), xmlEscape(logPath), xmlEscape(logPath))
}

const windowsTaskName = "agy-byom"

func windowsServiceVBSPath(appData string) string {
	return filepath.Join(appData, "agy-byom", "run-service.vbs")
}

func windowsLegacyStartupVBSPath(appData string) string {
	return filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", "Startup", "agy-byom.vbs")
}

func currentWindowsUserID() string {
	user := strings.TrimSpace(os.Getenv("USERNAME"))
	if user == "" {
		return ""
	}
	if domain := strings.TrimSpace(os.Getenv("USERDOMAIN")); domain != "" {
		return domain + `\` + user
	}
	return user
}

func installWindowsStartup(absBin string) (string, error) {
	appData := os.Getenv("APPDATA")
	if strings.TrimSpace(appData) == "" {
		return "", fmt.Errorf("APPDATA environment variable not set")
	}

	// Prefer a per-user Windows Scheduled Task so agy-byom.exe serve runs under
	// Task Scheduler (svchost.exe), completely detached from Antigravity and
	// terminal job objects, starts at logon, never hits the 72h limit, and
	// auto-restarts on failure.
	serviceVBS := windowsServiceVBSPath(appData)
	if err := os.MkdirAll(filepath.Dir(serviceVBS), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(serviceVBS, []byte(buildWindowsSupervisedVBS(absBin)), 0o644); err != nil {
		return "", err
	}

	xmlPath := filepath.Join(filepath.Dir(serviceVBS), "task.xml")
	taskXML := buildWindowsTaskXML(serviceVBS, currentWindowsUserID())
	if err := os.WriteFile(xmlPath, encodeUTF16LEWithBOM(taskXML), 0o600); err == nil {
		defer os.Remove(xmlPath)
		_, _ = runServiceCmd("schtasks", "/End", "/TN", windowsTaskName)
		if _, err := runServiceCmd("schtasks", "/Create", "/TN", windowsTaskName, "/XML", xmlPath, "/F"); err == nil {
			// Remove legacy Startup folder VBS so Windows does not launch a second copy at logon.
			_ = os.Remove(windowsLegacyStartupVBSPath(appData))
			if out, runErr := runServiceCmd("schtasks", "/Run", "/TN", windowsTaskName); runErr != nil {
				return "", wrapServiceCmdErr("Windows Scheduled Task", windowsTaskName, "schtasks /Run /TN "+windowsTaskName, out, runErr, "run \"agy-byom serve\" manually to verify")
			}
			return fmt.Sprintf("Installed and started Windows Scheduled Task %q (persistent background service via %s)", windowsTaskName, serviceVBS), nil
		}
	}

	// Fallback when Task Scheduler is unavailable (e.g. restricted policy): Startup folder VBS.
	vbsPath := windowsLegacyStartupVBSPath(appData)
	if err := os.MkdirAll(filepath.Dir(vbsPath), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(vbsPath, []byte(buildWindowsStartupVBS(absBin)), 0o644); err != nil {
		return "", err
	}
	if err := exec.Command("wscript.exe", vbsPath).Start(); err != nil {
		_ = exec.Command(absBin, "serve").Start()
	}
	return fmt.Sprintf("Installed and started Windows Startup launcher at %s", vbsPath), nil
}

func uninstallWindowsService() (string, error) {
	_, _ = runServiceCmd("schtasks", "/End", "/TN", windowsTaskName)
	_, _ = runServiceCmd("schtasks", "/Delete", "/TN", windowsTaskName, "/F")
	appData := os.Getenv("APPDATA")
	if strings.TrimSpace(appData) != "" {
		_ = os.Remove(windowsServiceVBSPath(appData))
		_ = os.Remove(windowsLegacyStartupVBSPath(appData))
	}
	return fmt.Sprintf("Removed Windows Scheduled Task %q and Startup launcher", windowsTaskName), nil
}

func buildWindowsStartupVBS(absBin string) string {
	escaped := strings.ReplaceAll(absBin, `"`, `""`)
	return fmt.Sprintf("Set WshShell = CreateObject(\"WScript.Shell\")\r\nWshShell.Run \"\"\"%s\"\" serve\", 0, False\r\n", escaped)
}

// buildWindowsSupervisedVBS runs `agy-byom.exe serve` hidden (window style 0)
// and waits for it to exit (bWaitOnReturn = True) so Windows Task Scheduler
// tracks the live process, enforces MultipleInstancesPolicy=IgnoreNew, and
// triggers RestartOnFailure if it exits unexpectedly.
func buildWindowsSupervisedVBS(absBin string) string {
	escaped := strings.ReplaceAll(absBin, `"`, `""`)
	return fmt.Sprintf("Set WshShell = CreateObject(\"WScript.Shell\")\r\nWScript.Quit WshShell.Run(\"\"\"%s\"\" serve\", 0, True)\r\n", escaped)
}

func encodeUTF16LEWithBOM(s string) []byte {
	u16 := utf16.Encode([]rune(s))
	out := make([]byte, 2+len(u16)*2)
	out[0], out[1] = 0xFF, 0xFE
	for i, v := range u16 {
		out[2+i*2] = byte(v)
		out[2+i*2+1] = byte(v >> 8)
	}
	return out
}

func buildWindowsTaskXML(vbsPath, userID string) string {
	userBlock := ""
	principalUser := ""
	if strings.TrimSpace(userID) != "" {
		escUser := xmlEscape(userID)
		userBlock = "\r\n      <UserId>" + escUser + "</UserId>"
		principalUser = "\r\n      <UserId>" + escUser + "</UserId>"
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>Antigravity BYOM Local Gateway (agy-byom)</Description>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>%s
    </LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">%s
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>true</StartWhenAvailable>
    <RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>
    <IdleSettings>
      <StopOnIdleEnd>false</StopOnIdleEnd>
      <RestartOnIdle>false</RestartOnIdle>
    </IdleSettings>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>true</Hidden>
    <RunOnlyIfIdle>false</RunOnlyIfIdle>
    <WakeToRun>false</WakeToRun>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Priority>7</Priority>
    <RestartOnFailure>
      <Interval>PT1M</Interval>
      <Count>999</Count>
    </RestartOnFailure>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>wscript.exe</Command>
      <Arguments>//B //Nologo "%s"</Arguments>
    </Exec>
  </Actions>
</Task>
`, userBlock, principalUser, xmlEscape(vbsPath))
}

func quoteSystemdArg(s string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + replacer.Replace(s) + `"`
}

func xmlEscape(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

// uninstallLaunchAgent boots the agent out of the GUI domain, removes the
// plist, and surfaces failures instead of reporting a removal that did not
// happen.
//
// The plist is only deleted once the unload is CONFIRMED: `launchctl print`
// must report the job as gone (exit code 113 / "Could not find service").
// Any other failure (no GUI domain because the command runs over SSH, a
// permission problem, launchd not reachable) leaves the plist in place and
// returns an actionable error, because deleting the plist in that situation
// would silently orphan a gateway that keeps running in the user's GUI
// session.
func uninstallLaunchAgent(plistPath string) (string, error) {
	uid := strconv.Itoa(os.Getuid())
	label := launchAgentLabelFromPlist(plistPath)
	bootOut, bootErr := runServiceCmd("launchctl", "bootout", "gui/"+uid, plistPath)
	loadOut, loadErr := runServiceCmd("launchctl", "unload", plistPath)
	printOut, printErr := runServiceCmd("launchctl", "print", "gui/"+uid+"/"+label)

	switch classifyLaunchctl(printOut, printErr) {
	case launchctlLoaded:
		return "", fmt.Errorf(
			"LaunchAgent %s is still loaded (bootout: %v: %s; unload: %v: %s); kept plist at %s; retry from a logged-in macOS GUI session or run \"launchctl bootout gui/%s/%s\" manually",
			label, bootErr, formatServiceCmdOutput(bootOut), loadErr, formatServiceCmdOutput(loadOut), plistPath, uid, label,
		)
	case launchctlUnknown:
		return "", fmt.Errorf(
			"could not verify that LaunchAgent %s is unloaded (launchctl print: %v: %s); kept plist at %s; run \"launchctl bootout gui/%s/%s\" from a logged-in macOS GUI session (an SSH or non-GUI session has no GUI domain), then retry",
			label, printErr, formatServiceCmdOutput(printOut), plistPath, uid, label,
		)
	}

	// `launchctl print` confirms the job is gone. If the teardown itself hit a
	// domain/permission problem the confirmation is not trustworthy (the GUI
	// domain may be unreachable while the job keeps running in the user's
	// session), so the plist is kept and the user is told how to unload it.
	if launchctlDomainUnreachable(bootOut) {
		return "", fmt.Errorf(
			"could not unload LaunchAgent %s (bootout: %v: %s; unload: %v: %s); kept plist at %s; run \"launchctl bootout gui/%s/%s\" from a logged-in macOS GUI session, then retry",
			label, bootErr, formatServiceCmdOutput(bootOut), loadErr, formatServiceCmdOutput(loadOut), plistPath, uid, label,
		)
	}

	if err := os.Remove(plistPath); err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("LaunchAgent stopped, but removing %s failed: %w", plistPath, err)
	}
	return "Removed LaunchAgent: " + plistPath, nil
}

// launchAgentLabelFromPlist derives the launchd label from the plist file
// name ("io.agy.byom.plist" -> "io.agy.byom") so the teardown never talks
// about a different job than the plist it is removing.
func launchAgentLabelFromPlist(plistPath string) string {
	base := filepath.Base(plistPath)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

// launchctlOutcome classifies the result of a launchctl invocation.
type launchctlOutcome int

const (
	// launchctlLoaded: the command succeeded and the job exists.
	launchctlLoaded launchctlOutcome = iota
	// launchctlGone: the job is confirmed absent (exit code 113 /
	// "Could not find service").
	launchctlGone
	// launchctlUnknown: the command failed for another reason (no GUI domain
	// over SSH, permission denied, launchd unreachable). The state of the
	// job is UNKNOWN and must not be reported as "gone".
	launchctlUnknown
)

// launchctlDomainErrors are markers of failures that leave the job state
// UNKNOWN: a missing GUI domain (SSH / non-GUI session), a permission
// problem, or launchd being unreachable. None of them prove that the job is
// gone, so they must never be treated as a successful unload.
var launchctlDomainErrors = []string{
	"operation not permitted",
	"not permitted",
	"permission denied",
	"bad request",
	"domain does not exist",
	"could not find domain",
	"could not bootstrap",
	"unable to bootstrap",
	"domain does not support",
	"failed to connect",
	"no such domain",
	"connection refused",
	"could not be contacted",
	"unable to contact",
}

// launchctlDomainUnreachable reports whether the launchctl output carries a
// domain/permission failure marker, i.e. the command could not talk to the
// user's GUI domain at all (typical over SSH) or was refused (permission /
// SIP). In that situation even a "job is gone" answer from `launchctl print`
// is not trustworthy, so the caller must not delete the plist.
func launchctlDomainUnreachable(out []byte) bool {
	text := strings.ToLower(formatServiceCmdOutput(out))
	for _, marker := range launchctlDomainErrors {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// classifyLaunchctl classifies a launchctl result as loaded, gone or unknown.
// Only exit code 113 and the "Could not find service" wording are treated as
// proof that the job does not exist; every other failure is "unknown" so
// callers never mistake an unreachable domain for an unloaded job.
func classifyLaunchctl(out []byte, err error) launchctlOutcome {
	if err == nil {
		return launchctlLoaded
	}
	text := strings.ToLower(formatServiceCmdOutput(out))
	for _, marker := range launchctlDomainErrors {
		if strings.Contains(text, marker) {
			return launchctlUnknown
		}
	}
	if launchctlExitCode(err) == 113 {
		return launchctlGone
	}
	if strings.Contains(text, "could not find service") ||
		strings.Contains(text, "could not find specified service") ||
		strings.Contains(text, "service not found") {
		return launchctlGone
	}
	return launchctlUnknown
}

// launchctlExitCode extracts the process exit code from an exec error.
// It returns -1 when the code cannot be determined.
func launchctlExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	// Fall back to the textual form ("exit status 113") used by test doubles
	// and by wrapped errors that lost the concrete type.
	msg := err.Error()
	idx := strings.LastIndex(msg, "exit status ")
	if idx < 0 {
		return -1
	}
	rest := strings.TrimSpace(msg[idx+len("exit status "):])
	if i := strings.IndexByte(rest, ' '); i >= 0 {
		rest = rest[:i]
	}
	code, convErr := strconv.Atoi(rest)
	if convErr != nil {
		return -1
	}
	return code
}

// LaunchAgentStatus is a read-only snapshot of the io.agy.byom LaunchAgent
// for `doctor`. It never loads, unloads, or otherwise mutates launchd state.
type LaunchAgentStatus struct {
	PlistPath    string `json:"plistPath"`
	PlistExists  bool   `json:"plistExists"`
	PlistValid   bool   `json:"plistValid"`
	PlistError   string `json:"plistError,omitempty"`
	Loaded       bool   `json:"loaded"`
	State        string `json:"state,omitempty"`
	PID          int    `json:"pid,omitempty"`
	Runs         int    `json:"runs,omitempty"`
	LastExitCode int    `json:"lastExitCode"`
	// HasLastExit is false when the job has never exited (launchctl prints
	// "last exit code = (never exited)"). LastExitCode is then meaningless
	// and must not be reported as 0.
	HasLastExit  bool   `json:"hasLastExit"`
	KeepAlive    bool   `json:"keepAlive"`
	RunAtLoad    bool   `json:"runAtLoad"`
	LogPath      string `json:"logPath,omitempty"`
	LogSizeBytes int64  `json:"logSizeBytes,omitempty"`
	PrintError   string `json:"printError,omitempty"`
	Note         string `json:"note,omitempty"`
}

// GetLaunchAgentStatus inspects the on-disk plist and `launchctl print`
// output. plutil is used for linting when available; otherwise the check is
// skipped (PlistValid stays false with an explanatory PlistError) so the
// function also behaves sanely on non-macOS hosts and minimal systems.
func GetLaunchAgentStatus() LaunchAgentStatus {
	home, err := os.UserHomeDir()
	if err != nil {
		return LaunchAgentStatus{Note: err.Error()}
	}
	return launchAgentStatus(filepath.Join(home, "Library", "LaunchAgents", launchAgentLabel+".plist"))
}

func launchAgentStatus(plistPath string) LaunchAgentStatus {
	st := LaunchAgentStatus{PlistPath: plistPath}
	if _, err := os.Stat(plistPath); err == nil {
		st.PlistExists = true
		if _, lookErr := exec.LookPath("plutil"); lookErr != nil {
			st.PlistError = "plutil not available; lint skipped"
		} else if out, lintErr := runServiceCmd("plutil", "-lint", plistPath); lintErr != nil {
			st.PlistError = formatServiceCmdOutput(out)
		} else {
			st.PlistValid = true
		}
	}
	uid := strconv.Itoa(os.Getuid())
	out, err := runServiceCmd("launchctl", "print", "gui/"+uid+"/"+launchAgentLabelFromPlist(plistPath))
	if err != nil {
		st.PrintError = formatServiceCmdOutput(out)
		return st
	}
	st.Loaded = true
	parseLaunchctlPrint(string(out), &st)
	if st.LogPath != "" {
		if info, statErr := os.Stat(st.LogPath); statErr == nil {
			st.LogSizeBytes = info.Size()
		}
	}
	return st
}

// parseLaunchctlPrint extracts the fields doctor reports from
// `launchctl print gui/<uid>/io.agy.byom` output.
//
// Only the job's TOP-LEVEL keys are honoured: launchctl nests subsections
// (for example "endpoints = { ... }") whose keys would otherwise overwrite
// the real job-level state/pid. Nested lines are therefore skipped.
func parseLaunchctlPrint(out string, st *LaunchAgentStatus) {
	lines := strings.Split(out, "\n")
	// The first non-empty line of a real print dump is the job header
	// ("gui/<uid>/<label> = {"); the job's own keys are its direct children
	// (depth 1). A bare fragment without a header has its keys at depth 0.
	targetDepth := 0
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasSuffix(line, "{") {
			targetDepth = 1
		}
		break
	}

	depth := 0
	headerConsumed := false
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		delta := strings.Count(line, "{") - strings.Count(line, "}")
		key, val, ok := strings.Cut(line, "=")
		if targetDepth == 1 && !headerConsumed {
			headerConsumed = true
			depth += delta
			continue
		}
		if ok && depth == targetDepth {
			applyLaunchctlKey(strings.TrimSpace(key), strings.TrimSpace(val), st)
		}
		depth += delta
	}
}

// applyLaunchctlKey applies one parsed key/value pair to the status.
func applyLaunchctlKey(key, val string, st *LaunchAgentStatus) {
	switch key {
	case "state":
		st.State = val
	case "pid":
		if n, err := strconv.Atoi(val); err == nil {
			st.PID = n
		}
	case "runs":
		if n, err := strconv.Atoi(val); err == nil {
			st.Runs = n
		}
	case "last exit code":
		// launchctl prints "last exit code = (never exited)" for a job that
		// has never exited; that must not be reported as exit code 0.
		if n, err := strconv.Atoi(val); err == nil {
			st.LastExitCode = n
			st.HasLastExit = true
		} else {
			st.LastExitCode = 0
			st.HasLastExit = false
		}
	case "stdout path":
		st.LogPath = val
	case "properties":
		for _, p := range strings.Split(val, "|") {
			switch strings.TrimSpace(p) {
			case "keepalive":
				st.KeepAlive = true
			case "runatload":
				st.RunAtLoad = true
			}
		}
	}
}
