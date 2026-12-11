//go:build windows

package version

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

const (
	winCreateNewProcessGroup = 0x00000200
	winDetachedProcess       = 0x00000008
	winSynchronize           = 0x00100000
	winWaitObject0           = 0x00000000
	winWaitTimeout           = 0x00000102
)

// StartDetached spawns exe with args detached from the caller's console and
// process group so it outlives the caller exiting on Windows.
func StartDetached(exe string, args []string) error {
	cmd := exec.Command(exe, args...)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: winCreateNewProcessGroup | winDetachedProcess,
		HideWindow:    true,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}

// WaitForPIDExit waits up to timeout for pid to terminate on Windows.
func WaitForPIDExit(pid int, timeout time.Duration) error {
	if pid <= 0 || pid == os.Getpid() {
		return nil
	}
	h, err := syscall.OpenProcess(winSynchronize, false, uint32(pid))
	if err != nil {
		// Process no longer exists or cannot be opened.
		return nil
	}
	defer syscall.CloseHandle(h)

	ms := uint32(timeout.Milliseconds())
	if timeout > 0 && ms == 0 {
		ms = 1
	}
	event, err := syscall.WaitForSingleObject(h, ms)
	if err != nil {
		return err
	}
	switch event {
	case winWaitObject0:
		return nil
	case winWaitTimeout:
		return errors.New("timed out waiting for process to exit")
	default:
		return errors.New("unexpected wait result waiting for process to exit")
	}
}
