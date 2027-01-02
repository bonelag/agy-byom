//go:build !windows

package antigravity

import (
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

func writeWindowsRunKeyPlatform(string) error {
	return fmt.Errorf("windows Run registry key is not supported on this OS")
}

func readWindowsRunKeyPlatform() (string, error) {
	return "", nil
}

func deleteWindowsRunKeyPlatform() error {
	return nil
}

func stopWindowsServeProcessesPlatform(int) error {
	return nil
}

func startHiddenServiceCmdPlatform(name string, args ...string) error {
	return exec.Command(name, args...).Start()
}

// SignalShutdownEvent is a no-op on non-Windows platforms.
func SignalShutdownEvent(int) bool {
	return false
}

// ListenShutdownEvent is a no-op on non-Windows platforms.
func ListenShutdownEvent(func()) (stop func(), err error) {
	return func() {}, nil
}

// WatchParentExit polls pid liveness on non-Windows platforms and invokes
// onExit once if the process disappears.
func WatchParentExit(pid int, onExit func()) (stop func(), err error) {
	if pid <= 0 {
		return func() {}, nil
	}
	quit := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			if err := syscall.Kill(pid, 0); err != nil && err != syscall.EPERM {
				if onExit != nil {
					onExit()
				}
				return
			}
			select {
			case <-quit:
				return
			case <-t.C:
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(quit)
			<-done
		})
	}, nil
}
