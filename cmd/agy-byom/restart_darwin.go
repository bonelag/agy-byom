//go:build darwin

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func platformRestartHost(base, _ string) restartHost {
	return restartHost{
		Find: func() ([]appInstance, error) {
			out, err := exec.Command("ps", "-axo", "pid=,ppid=,command=").Output()
			if err != nil {
				return nil, err
			}
			return rootInstances(parseDarwinPS(string(out), os.Getuid())), nil
		},
		Quit: func(i appInstance) error {
			name := strings.TrimSuffix(filepath.Base(darwinBundle(i.Exe)), ".app")
			return exec.Command("osascript", "-e", fmt.Sprintf("tell application %q to quit", name)).Run()
		},
		Launch: func(i appInstance, _ []string) (func() bool, error) {
			// The reopened App resolves the login-shell environment itself, which
			// is where the agy-byom hook lives. `open` returns at once, so
			// whether the App stayed up is not known here.
			return nil, exec.Command("open", darwinBundle(i.Exe)).Run()
		},
	}
}
