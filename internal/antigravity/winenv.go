package antigravity

import (
	"os"
	"strings"
	"sync"
)

const (
	winEnvMarkerKey = "AGY_BYOM_WIN_ENV"
	winLocalAPIKey  = "agy-byom-local"
	winSkipEnvVar   = "AGY_BYOM_SKIP_WIN_ENV"
)

var winEnvURLKeys = []string{
	"CLOUD_CODE_URL",
	"GOOGLE_GEMINI_BASE_URL",
	"AICODE_ENDPOINT_URL",
}

type windowsEnvStore interface {
	Get(name string) (string, bool, error)
	Set(name, value string) error
	Delete(name string) error
	Broadcast() error
}

type memWindowsEnvStore struct {
	mu         sync.Mutex
	vals       map[string]string
	broadcasts int
}

func newMemWindowsEnvStore() *memWindowsEnvStore {
	return &memWindowsEnvStore{vals: make(map[string]string)}
}

func (m *memWindowsEnvStore) Get(name string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.vals[strings.ToUpper(name)]
	return v, ok, nil
}

func (m *memWindowsEnvStore) Set(name, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.vals[strings.ToUpper(name)] = value
	return nil
}

func (m *memWindowsEnvStore) Delete(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.vals, strings.ToUpper(name))
	return nil
}

func (m *memWindowsEnvStore) Broadcast() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.broadcasts++
	return nil
}

var (
	winEnvStoreMu       sync.RWMutex
	winEnvStoreOverride windowsEnvStore
	testFallbackStore   = newMemWindowsEnvStore()
)

func isTestBinary() bool {
	if len(os.Args) == 0 {
		return false
	}
	exe := strings.ToLower(os.Args[0])
	return strings.HasSuffix(exe, ".test") || strings.HasSuffix(exe, ".test.exe")
}

func activeWindowsEnvStore() windowsEnvStore {
	winEnvStoreMu.RLock()
	ov := winEnvStoreOverride
	winEnvStoreMu.RUnlock()
	if ov != nil {
		return ov
	}
	if os.Getenv(winSkipEnvVar) == "1" || isTestBinary() {
		return testFallbackStore
	}
	return defaultWindowsEnvStore()
}

func setWindowsEnvStoreForTest(s windowsEnvStore) (restore func()) {
	winEnvStoreMu.Lock()
	prev := winEnvStoreOverride
	winEnvStoreOverride = s
	winEnvStoreMu.Unlock()
	return func() {
		winEnvStoreMu.Lock()
		winEnvStoreOverride = prev
		winEnvStoreMu.Unlock()
	}
}

// installWindowsUserEnv sets the gateway routing env vars in HKCU\Environment
// so launching Antigravity.exe directly (without a wrapper shortcut) routes
// through the local BYOM gateway. Existing user GEMINI_API_KEY values are
// preserved. Broadcasts WM_SETTINGCHANGE only when at least one value changed.
func installWindowsUserEnv(baseURL string) (bool, error) {
	store := activeWindowsEnvStore()
	if store == nil {
		return false, nil
	}
	changed := false
	setIfDiff := func(k, want string) error {
		cur, ok, err := store.Get(k)
		if err != nil {
			return err
		}
		if ok && cur == want {
			return nil
		}
		if err := store.Set(k, want); err != nil {
			return err
		}
		changed = true
		return nil
	}

	for _, k := range winEnvURLKeys {
		if err := setIfDiff(k, baseURL); err != nil {
			return changed, err
		}
	}
	if cur, ok, err := store.Get("GEMINI_API_KEY"); err == nil && (!ok || strings.TrimSpace(cur) == "") {
		if err := store.Set("GEMINI_API_KEY", winLocalAPIKey); err != nil {
			return changed, err
		}
		changed = true
	}
	if err := setIfDiff(winEnvMarkerKey, baseURL); err != nil {
		return changed, err
	}
	if changed {
		_ = store.Broadcast()
	}
	return changed, nil
}

func isOwnedGatewayURL(val, marker string) bool {
	val = strings.TrimSpace(val)
	if val == "" {
		return false
	}
	if marker != "" && val == marker {
		return true
	}
	return strings.HasPrefix(val, "http://127.0.0.1:") || strings.HasPrefix(val, "http://[::1]:")
}

// removeWindowsUserEnv removes only the gateway env vars owned by agy-byom
// from HKCU\Environment and broadcasts WM_SETTINGCHANGE when anything changes.
func removeWindowsUserEnv() (bool, error) {
	store := activeWindowsEnvStore()
	if store == nil {
		return false, nil
	}
	marker, _, _ := store.Get(winEnvMarkerKey)
	changed := false

	for _, k := range winEnvURLKeys {
		if cur, ok, err := store.Get(k); err == nil && ok && isOwnedGatewayURL(cur, marker) {
			if err := store.Delete(k); err != nil {
				return changed, err
			}
			changed = true
		}
	}
	if cur, ok, err := store.Get("GEMINI_API_KEY"); err == nil && ok && cur == winLocalAPIKey {
		if err := store.Delete("GEMINI_API_KEY"); err != nil {
			return changed, err
		}
		changed = true
	}
	if _, ok, err := store.Get(winEnvMarkerKey); err == nil && ok {
		if err := store.Delete(winEnvMarkerKey); err != nil {
			return changed, err
		}
		changed = true
	}
	if changed {
		_ = store.Broadcast()
	}
	return changed, nil
}

func isWindowsUserEnvInstalled() bool {
	store := activeWindowsEnvStore()
	if store == nil {
		return false
	}
	for _, k := range winEnvURLKeys {
		cur, ok, err := store.Get(k)
		if err != nil || !ok || strings.TrimSpace(cur) == "" {
			return false
		}
	}
	return true
}

func snapshotWindowsUserEnv() string {
	store := activeWindowsEnvStore()
	if store == nil {
		return ""
	}
	var b strings.Builder
	for _, k := range append(append([]string{}, winEnvURLKeys...), "GEMINI_API_KEY", winEnvMarkerKey) {
		v, ok, _ := store.Get(k)
		b.WriteString(k)
		b.WriteByte('=')
		if ok {
			b.WriteByte('1')
			b.WriteByte(':')
			b.WriteString(v)
		} else {
			b.WriteByte('0')
		}
		b.WriteByte('\n')
	}
	return b.String()
}
