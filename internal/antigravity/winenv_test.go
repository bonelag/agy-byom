package antigravity

import (
	"testing"
)

func TestWindowsUserEnvInstallPreservesCustomAPIKeyAndCleansUp(t *testing.T) {
	store := newMemWindowsEnvStore()
	t.Cleanup(setWindowsEnvStoreForTest(store))

	// First install sets URLs + local GEMINI_API_KEY + marker and broadcasts once.
	changed, err := installWindowsUserEnv("http://127.0.0.1:24180")
	if err != nil {
		t.Fatalf("installWindowsUserEnv: %v", err)
	}
	if !changed || store.broadcasts != 1 {
		t.Fatalf("expected changed=true, broadcasts=1; got changed=%v broadcasts=%d", changed, store.broadcasts)
	}
	for _, k := range winEnvURLKeys {
		got, ok, _ := store.Get(k)
		if !ok || got != "http://127.0.0.1:24180" {
			t.Errorf("%s = %q (ok=%v), want http://127.0.0.1:24180", k, got, ok)
		}
	}
	if key, ok, _ := store.Get("GEMINI_API_KEY"); !ok || key != winLocalAPIKey {
		t.Errorf("GEMINI_API_KEY = %q (ok=%v), want %q", key, ok, winLocalAPIKey)
	}
	if !isWindowsUserEnvInstalled() {
		t.Error("expected isWindowsUserEnvInstalled=true")
	}

	// Second identical install is a no-op with no extra broadcast.
	changed, err = installWindowsUserEnv("http://127.0.0.1:24180")
	if err != nil {
		t.Fatalf("second installWindowsUserEnv: %v", err)
	}
	if changed || store.broadcasts != 1 {
		t.Fatalf("expected no-op second install; got changed=%v broadcasts=%d", changed, store.broadcasts)
	}

	// Removal deletes owned keys + agy-byom-local API key and broadcasts.
	changed, err = removeWindowsUserEnv()
	if err != nil {
		t.Fatalf("removeWindowsUserEnv: %v", err)
	}
	if !changed || store.broadcasts != 2 {
		t.Fatalf("expected changed=true, broadcasts=2; got changed=%v broadcasts=%d", changed, store.broadcasts)
	}
	if isWindowsUserEnvInstalled() {
		t.Error("expected isWindowsUserEnvInstalled=false after remove")
	}
	if _, ok, _ := store.Get("GEMINI_API_KEY"); ok {
		t.Error("expected agy-byom-local GEMINI_API_KEY to be removed")
	}

	// Pre-existing user GEMINI_API_KEY and non-gateway URL must be preserved.
	_ = store.Set("GEMINI_API_KEY", "AIza-user-real-key")
	changed, err = installWindowsUserEnv("http://127.0.0.1:24189")
	if err != nil || !changed {
		t.Fatalf("install with custom key: changed=%v err=%v", changed, err)
	}
	if key, _, _ := store.Get("GEMINI_API_KEY"); key != "AIza-user-real-key" {
		t.Fatalf("user GEMINI_API_KEY overwritten: %q", key)
	}
	_ = store.Set("CLOUD_CODE_URL", "https://custom.example.com")
	if _, err := removeWindowsUserEnv(); err != nil {
		t.Fatalf("remove with custom key: %v", err)
	}
	if key, ok, _ := store.Get("GEMINI_API_KEY"); !ok || key != "AIza-user-real-key" {
		t.Fatalf("user GEMINI_API_KEY was deleted: %q (ok=%v)", key, ok)
	}
	if url, ok, _ := store.Get("CLOUD_CODE_URL"); !ok || url != "https://custom.example.com" {
		t.Fatalf("non-gateway CLOUD_CODE_URL was deleted: %q (ok=%v)", url, ok)
	}
}
