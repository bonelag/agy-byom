//go:build windows

package antigravity

import (
	"os/exec"
	"syscall"
)

const (
	createNoWindow  = 0x08000000
	detachedProcess = 0x00000008
)

func configureDetachedProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow | detachedProcess,
	}
}

func startGatewayViaService() bool {
	cmd := exec.Command("schtasks", "/Run", "/TN", windowsTaskName)
	configureDetachedProcess(cmd)
	return cmd.Run() == nil
}
