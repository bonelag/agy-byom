//go:build !windows

package version

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// StartDetached spawns exe with args in its own session with standard streams
// detached so it survives the caller exiting.
func StartDetached(exe string, args []string) error {
	cmd := exec.Command(exe, args...)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}

// WaitForPIDExit polls up to timeout until pid is no longer alive.
func WaitForPIDExit(pid int, timeout time.Duration) error {
	if pid <= 0 || pid == os.Getpid() {
		return nil
	}
	deadline := time.Now().Add(timeout)
	for {
		proc, err := os.FindProcess(pid)
		if err != nil {
			return nil
		}
		err = proc.Signal(syscall.Signal(0))
		if errors.Is(err, syscall.ESRCH) || errors.Is(err, os.ErrProcessDone) {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("timed out waiting for process to exit")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
