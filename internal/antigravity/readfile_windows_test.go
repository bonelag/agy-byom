//go:build windows

package antigravity

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"agy-byom/internal/config"
)

// An editor can briefly open settings without sharing while replacing it.
func TestApplyCustomModelsRetriesTransientReadLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"userKey":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	pathPtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := syscall.CreateFile(pathPtr, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("lock test file: %v", err)
	}
	locked := true
	defer func() {
		if locked {
			_ = syscall.CloseHandle(lock)
		}
	}()

	cfg := config.DefaultConfig()
	addModel(&cfg, "solo")
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		close(started)
		_, err := applyCustomModelsWithChange(cfg, path)
		done <- err
	}()
	<-started
	select {
	case err := <-done:
		t.Fatalf("sync returned while the file was temporarily locked: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if err := syscall.CloseHandle(lock); err != nil {
		t.Fatal(err)
	}
	locked = false
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("sync after lock release: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("sync did not finish after lock release")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "solo-model") || !strings.Contains(string(raw), "userKey") {
		t.Fatalf("sync did not preserve user data and model: %s", raw)
	}
}
