package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLookPathAgyFallsBackToGeminiBin(t *testing.T) {
	notFound := errors.New("executable file not found in %PATH%")
	missing := func(string) (string, error) { return "", notFound }
	home := t.TempDir()
	homeDir := func() (string, error) { return home, nil }

	if _, err := lookPathAgyWith("agy", missing, homeDir, "windows"); !errors.Is(err, notFound) {
		t.Fatalf("no agy anywhere: err = %v, want the PATH error", err)
	}

	dir := filepath.Join(home, ".gemini", "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "agy.exe")
	if err := os.WriteFile(exe, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := lookPathAgyWith("agy", missing, homeDir, "windows"); err != nil || got != exe {
		t.Fatalf("windows fallback = (%q, %v), want %q", got, err, exe)
	}
	if _, err := lookPathAgyWith("agy", missing, homeDir, "linux"); err == nil {
		t.Fatal("linux must look for agy, not agy.exe")
	}

	onPath := func(string) (string, error) { return "/usr/local/bin/agy", nil }
	if got, _ := lookPathAgyWith("agy", onPath, homeDir, "windows"); got != "/usr/local/bin/agy" {
		t.Fatalf("PATH wins over the fallback, got %q", got)
	}
}
