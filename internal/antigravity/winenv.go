package antigravity

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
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

// windowsEnvValue keeps an absent value distinct from an explicitly empty one.
type windowsEnvValue struct {
	value  string
	exists bool
}

func readWindowsUserEnv(store windowsEnvStore) (map[string]windowsEnvValue, error) {
	values := make(map[string]windowsEnvValue)
	keys := append(append([]string{}, winEnvURLKeys...), "GEMINI_API_KEY", winEnvMarkerKey)
	for _, key := range keys {
		value, exists, err := store.Get(key)
		if err != nil {
			return nil, fmt.Errorf("read Windows user environment %s: %w", key, err)
		}
		values[key] = windowsEnvValue{value: value, exists: exists}
	}
	return values, nil
}

// installWindowsUserEnv preserves unrelated endpoints and user API keys. Only
// URLs matching a valid previous ownership marker may follow a gateway move.
func installWindowsUserEnv(baseURL string) (bool, error) {
	store := activeWindowsEnvStore()
	if store == nil {
		return false, nil
	}
	values, err := readWindowsUserEnv(store)
	if err != nil {
		return false, err
	}
	marker := values[winEnvMarkerKey].value
	changed := false
	setIfDiff := func(key, want string) error {
		current := values[key]
		if current.exists && current.value == want {
			return nil
		}
		if err := store.Set(key, want); err != nil {
			return err
		}
		changed = true
		return nil
	}
	for _, key := range winEnvURLKeys {
		current := values[key].value
		if strings.TrimSpace(current) != "" && !isOwnedGatewayURL(current, marker) {
			continue
		}
		if err := setIfDiff(key, baseURL); err != nil {
			return changed, err
		}
	}
	if strings.TrimSpace(values["GEMINI_API_KEY"].value) == "" {
		if err := setIfDiff("GEMINI_API_KEY", winLocalAPIKey); err != nil {
			return changed, err
		}
	}
	if err := setIfDiff(winEnvMarkerKey, baseURL); err != nil {
		return changed, err
	}
	if changed {
		_ = store.Broadcast()
	}
	return changed, nil
}

func isValidGatewayMarker(marker string) bool {
	u, err := url.Parse(marker)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return false
	}
	if host := u.Hostname(); host != "localhost" {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return false
		}
	}
	port, err := strconv.Atoi(u.Port())
	return err == nil && port > 0 && port <= 65535
}

func isOwnedGatewayURL(value, marker string) bool {
	return isValidGatewayMarker(marker) && value == marker
}

// removeWindowsUserEnv only removes exact matches to a valid ownership marker;
// a loopback URL by itself is not evidence that agy-byom owns a user setting.
func removeWindowsUserEnv() (bool, error) {
	store := activeWindowsEnvStore()
	if store == nil {
		return false, nil
	}
	values, err := readWindowsUserEnv(store)
	if err != nil {
		return false, err
	}
	marker := values[winEnvMarkerKey].value
	changed := false
	for _, key := range winEnvURLKeys {
		if isOwnedGatewayURL(values[key].value, marker) {
			if err := store.Delete(key); err != nil {
				return changed, err
			}
			changed = true
		}
	}
	if isValidGatewayMarker(marker) && values["GEMINI_API_KEY"].value == winLocalAPIKey {
		if err := store.Delete("GEMINI_API_KEY"); err != nil {
			return changed, err
		}
		changed = true
	}
	if values[winEnvMarkerKey].exists {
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
