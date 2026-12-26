package auth

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseCodexSemver(t *testing.T) {
	cases := []struct {
		in     string
		want   string
		wantOK bool
	}{
		{"0.177.3", "0.177.3", true},
		{"v0.177.4", "0.177.4", true},
		{"rust-v0.177.4", "0.177.4", true},
		{" 0.180.0 ", "0.180.0", true},
		{"0.178.0-alpha.1", "", false},
		{"0.177", "", false},
		{"invalid", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		_, _, _, got, ok := parseCodexSemver(tc.in)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("parseCodexSemver(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestNewerSemver(t *testing.T) {
	if got := newerSemver("0.167.1", "0.177.3"); got != "0.177.3" {
		t.Fatalf("got %q, want 0.177.3", got)
	}
	if got := newerSemver("0.177.4", "0.177.3"); got != "0.177.4" {
		t.Fatalf("got %q, want 0.177.4", got)
	}
	if got := newerSemver("0.99.9", "0.100.0"); got != "0.100.0" {
		t.Fatalf("got %q, want 0.100.0", got)
	}
	if got := newerSemver("0.177.3", "rust-v0.177.4"); got != "0.177.4" {
		t.Fatalf("got %q, want 0.177.4", got)
	}
}

func TestDetectLocalCodexVersion(t *testing.T) {
	tmp := t.TempDir()
	codexDir := filepath.Join(tmp, ".codex")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexDir, "version.json"), []byte(`{"latest_version":"0.178.2"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexDir, "models_cache.json"), []byte(`{"client_version":"0.179.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got := detectLocalCodexVersion(func() (string, error) { return tmp, nil })
	if got != "0.179.0" {
		t.Fatalf("detectLocalCodexVersion = %q, want 0.179.0", got)
	}
}

func TestCodexVersionCacheResolve(t *testing.T) {
	tmp := t.TempDir()
	codexDir := filepath.Join(tmp, ".codex")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexDir, "version.json"), []byte(`{"latest_version":"0.178.1"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	cache := &codexVersionCache{
		now:     time.Now,
		homeDir: func() (string, error) { return tmp, nil },
		fetchRemote: func(ctx context.Context) string {
			defer close(done)
			return "0.180.0"
		},
	}

	if got := cache.resolve(); got != "0.178.1" {
		t.Fatalf("first resolve = %q, want 0.178.1", got)
	}
	<-done
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if cache.resolve() == "0.180.0" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("resolve after remote fetch = %q, want 0.180.0", cache.resolve())
}

func TestCodexVersionCacheRespectsNoUpdateCheck(t *testing.T) {
	t.Setenv("AGY_BYOM_NO_UPDATE_CHECK", "1")
	var called atomic.Bool
	cache := &codexVersionCache{
		now:     time.Now,
		homeDir: func() (string, error) { return t.TempDir(), nil },
		fetchRemote: func(ctx context.Context) string {
			called.Store(true)
			return "0.199.0"
		},
	}
	if got := cache.resolve(); got != CodexCLIVersion {
		t.Fatalf("resolve = %q, want %q", got, CodexCLIVersion)
	}
	time.Sleep(30 * time.Millisecond)
	if called.Load() {
		t.Fatal("fetchRemote must not run when AGY_BYOM_NO_UPDATE_CHECK=1")
	}
}

func TestResolveCodexCLIVersionEnvOverride(t *testing.T) {
	t.Setenv("AGY_BYOM_CODEX_VERSION", "0.199.9")
	if got := ResolveCodexCLIVersion(); got != "0.199.9" {
		t.Fatalf("ResolveCodexCLIVersion with env = %q, want 0.199.9", got)
	}
}

func TestResolveCodexCLIVersionUsesFloorUntilEnabled(t *testing.T) {
	if codexLookupOn() {
		t.Fatal("lookup must start disabled")
	}
	if got := ResolveCodexCLIVersion(); got != CodexCLIVersion {
		t.Fatalf("ResolveCodexCLIVersion = %q, want floor %q", got, CodexCLIVersion)
	}
	t.Setenv("AGY_BYOM_CODEX_VERSION", "v0.190.2")
	if got := ResolveCodexCLIVersion(); got != "0.190.2" {
		t.Fatalf("override = %q, want 0.190.2", got)
	}
	t.Setenv("AGY_BYOM_CODEX_VERSION", "0.190.2-beta.1")
	if got := ResolveCodexCLIVersion(); got != CodexCLIVersion {
		t.Fatalf("prerelease override = %q, want floor %q", got, CodexCLIVersion)
	}
}
