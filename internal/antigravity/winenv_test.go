package antigravity

import (
	"errors"
	"reflect"
	"testing"
)

func TestWindowsUserEnvInstallPreservesCustomAPIKeyAndCleansUp(t *testing.T) {
	store := newMemWindowsEnvStore()
	t.Cleanup(setWindowsEnvStoreForTest(store))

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
			t.Errorf("%s = %q (ok=%v), want gateway endpoint", k, got, ok)
		}
	}
	if key, ok, _ := store.Get("GEMINI_API_KEY"); !ok || key != winLocalAPIKey {
		t.Errorf("expected local GEMINI_API_KEY")
	}
	if !isWindowsUserEnvInstalled() {
		t.Error("expected isWindowsUserEnvInstalled=true")
	}

	changed, err = installWindowsUserEnv("http://127.0.0.1:24180")
	if err != nil || changed || store.broadcasts != 1 {
		t.Fatalf("expected no-op second install; changed=%v broadcasts=%d err=%v", changed, store.broadcasts, err)
	}
	changed, err = removeWindowsUserEnv()
	if err != nil || !changed || store.broadcasts != 2 {
		t.Fatalf("expected changed removal; changed=%v broadcasts=%d err=%v", changed, store.broadcasts, err)
	}
	if len(store.vals) != 0 || isWindowsUserEnvInstalled() {
		t.Fatal("owned settings remain after removal")
	}
}

func TestWindowsUserEnvPreservesCustomEndpoints(t *testing.T) {
	for _, custom := range []string{"https://custom.example.com", "http://127.0.0.1:9999", "http://[::1]:9999", "http://127.0.0.1:24180"} {
		t.Run(custom, func(t *testing.T) {
			store := newMemWindowsEnvStore()
			t.Cleanup(setWindowsEnvStoreForTest(store))
			for _, key := range winEnvURLKeys {
				_ = store.Set(key, custom)
			}
			_ = store.Set("GEMINI_API_KEY", "user-test-key")
			if _, err := installWindowsUserEnv("http://127.0.0.1:24189"); err != nil {
				t.Fatal(err)
			}
			if _, err := removeWindowsUserEnv(); err != nil {
				t.Fatal(err)
			}
			for _, key := range winEnvURLKeys {
				if got, ok, _ := store.Get(key); !ok || got != custom {
					t.Errorf("custom %s modified: %q, exists=%v", key, got, ok)
				}
			}
			if got, ok, _ := store.Get("GEMINI_API_KEY"); !ok || got != "user-test-key" {
				t.Error("custom API key modified")
			}
		})
	}
}

func TestWindowsUserEnvRemovalRequiresValidOwnership(t *testing.T) {
	for _, marker := range []string{"", "https://custom.example.com", "http://127.0.0.1:9999/path", "http://127.0.0.1", "http://127.0.0.1:0", "http://127.0.0.1:65536", "http://127.0.0.1:9999?", "http://127.0.0.1:9999#fragment"} {
		t.Run(marker, func(t *testing.T) {
			store := newMemWindowsEnvStore()
			t.Cleanup(setWindowsEnvStoreForTest(store))
			if marker != "" {
				_ = store.Set(winEnvMarkerKey, marker)
			}
			for _, key := range winEnvURLKeys {
				value := marker
				if value == "" {
					value = "http://127.0.0.1:9999"
				}
				_ = store.Set(key, value)
			}
			_ = store.Set("GEMINI_API_KEY", winLocalAPIKey)
			if _, err := removeWindowsUserEnv(); err != nil {
				t.Fatal(err)
			}
			for _, key := range append(append([]string{}, winEnvURLKeys...), "GEMINI_API_KEY") {
				if _, ok, _ := store.Get(key); !ok {
					t.Errorf("unowned %s deleted", key)
				}
			}
		})
	}
}

func TestWindowsUserEnvOwnedEndpointMove(t *testing.T) {
	for _, base := range []string{"http://127.0.0.1:24180", "http://[::1]:24180", "http://localhost:24180"} {
		t.Run(base, func(t *testing.T) {
			store := newMemWindowsEnvStore()
			t.Cleanup(setWindowsEnvStoreForTest(store))
			if _, err := installWindowsUserEnv(base); err != nil {
				t.Fatal(err)
			}
			_ = store.Set("CLOUD_CODE_URL", "http://127.0.0.1:9999")
			const next = "http://127.0.0.1:24189"
			if _, err := installWindowsUserEnv(next); err != nil {
				t.Fatal(err)
			}
			for _, key := range winEnvURLKeys[1:] {
				if got, _, _ := store.Get(key); got != next {
					t.Errorf("owned %s did not follow port move: %q", key, got)
				}
			}
			if _, err := removeWindowsUserEnv(); err != nil {
				t.Fatal(err)
			}
			if got, ok, _ := store.Get("CLOUD_CODE_URL"); !ok || got != "http://127.0.0.1:9999" {
				t.Fatal("unrelated loopback endpoint modified")
			}
			if len(store.vals) != 1 {
				t.Fatal("owned settings remain after port-move cleanup")
			}
		})
	}
}

type failingReadWindowsEnvStore struct {
	*memWindowsEnvStore
	key string
	err error
}

func (s failingReadWindowsEnvStore) Get(key string) (string, bool, error) {
	if key == s.key {
		return "", false, s.err
	}
	return s.memWindowsEnvStore.Get(key)
}

func TestWindowsUserEnvReadErrorsDoNotMutate(t *testing.T) {
	for _, key := range append(append([]string{}, winEnvURLKeys...), "GEMINI_API_KEY", winEnvMarkerKey) {
		for _, remove := range []bool{false, true} {
			name := key + "/install"
			if remove {
				name = key + "/remove"
			}
			t.Run(name, func(t *testing.T) {
				store := newMemWindowsEnvStore()
				const old = "http://127.0.0.1:24180"
				for _, urlKey := range winEnvURLKeys {
					_ = store.Set(urlKey, old)
				}
				_ = store.Set(winEnvMarkerKey, old)
				_ = store.Set("GEMINI_API_KEY", winLocalAPIKey)
				before := make(map[string]string)
				for key, value := range store.vals {
					before[key] = value
				}
				wantErr := errors.New("registry read failed")
				t.Cleanup(setWindowsEnvStoreForTest(failingReadWindowsEnvStore{store, key, wantErr}))
				var changed bool
				var err error
				if remove {
					changed, err = removeWindowsUserEnv()
				} else {
					changed, err = installWindowsUserEnv("http://127.0.0.1:24189")
				}
				if !errors.Is(err, wantErr) || changed || store.broadcasts != 0 || !reflect.DeepEqual(before, store.vals) {
					t.Fatalf("read failure mutated store: changed=%v err=%v broadcasts=%d", changed, err, store.broadcasts)
				}
			})
		}
	}
}
