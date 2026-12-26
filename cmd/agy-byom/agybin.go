package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// lookPathAgy finds the agy CLI: on PATH first, then where Antigravity
// installs it (~/.gemini/bin/agy, agy.exe on Windows). The Antigravity IDE
// downloads agy there and starts it as its hub without adding the directory to
// PATH, so on Windows it is usually only found there.
func lookPathAgy(name string) (string, error) {
	return lookPathAgyWith(name, exec.LookPath, os.UserHomeDir, runtime.GOOS)
}

func lookPathAgyWith(name string, lookPath func(string) (string, error), homeDir func() (string, error), goos string) (string, error) {
	bin, err := lookPath(name)
	if err == nil || name != "agy" {
		return bin, err
	}
	home, herr := homeDir()
	if herr != nil || home == "" {
		return "", err
	}
	file := "agy"
	if goos == "windows" {
		file = "agy.exe"
	}
	candidate := filepath.Join(home, ".gemini", "bin", file)
	if fi, serr := os.Stat(candidate); serr == nil && fi.Mode().IsRegular() {
		return candidate, nil
	}
	return "", err
}
