package antigravity

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"agy-byom/internal/config"
)

// CustomModelEntry matches Antigravity CLI's exact customModelsConfig.customModels
// array entry schema (modelName + label).
type CustomModelEntry struct {
	ModelName string `json:"modelName"`
	Label     string `json:"label"`
}

var errSettingsRewrittenConcurrently = errors.New("settings.json kept being rewritten by another process; gateway models not applied")

type SyncStatus struct {
	SettingsPath    string             `json:"settingsPath"`
	SettingsExists  bool               `json:"settingsExists"`
	BackupExists    bool               `json:"backupExists"`
	SyncedKeys      []string           `json:"syncedKeys"`
	PendingKeys     []string           `json:"pendingKeys"`
	InSync          bool               `json:"inSync"`
	SettingsChanged bool               `json:"settingsChanged,omitempty"`
	DesktopHook     DesktopHookStatus  `json:"desktopHook"`
	IDE             IDESyncStatus      `json:"ide"`
	Hub             HubSyncStatus      `json:"hub"`
	Snippet         []CustomModelEntry `json:"snippet"`
	EndpointBase    string             `json:"endpointBase"`
}

// Active reports whether Antigravity integration currently has synced gateway
// state (any target settings file has synced models or the desktop hook is installed).
func (s SyncStatus) Active() bool {
	return s.InSync || len(s.SyncedKeys) > 0 || len(s.Hub.SyncedKeys) > 0 || s.IDE.InSync || s.DesktopHook.Installed
}

// HubSyncStatus reports the customModelsConfig state of the settings.json
// read by the `agy --hub` process that the Antigravity IDE 2.9+ extension
// spawns with --app_data_dir=antigravity.
type HubSyncStatus struct {
	SettingsPath   string   `json:"settingsPath"`
	SettingsExists bool     `json:"settingsExists"`
	BackupExists   bool     `json:"backupExists"`
	SyncedKeys     []string `json:"syncedKeys"`
	PendingKeys    []string `json:"pendingKeys"`
	InSync         bool     `json:"inSync"`
}

func DefaultSettingsPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
}

func ResolveSettingsPath(cfg config.Config) string {
	if strings.TrimSpace(cfg.Antigravity.SettingsPath) != "" {
		return cfg.Antigravity.SettingsPath
	}
	return DefaultSettingsPath()
}

// DefaultHubSettingsPath returns the settings.json of the Antigravity hub
// (`agy --hub --app_data_dir=antigravity`), which the Antigravity IDE 2.9+
// extension downloads to ~/.gemini/bin/agy and spawns. The hub resolves its
// data dir under ~/.gemini on every OS, so there is no per-OS variant.
func DefaultHubSettingsPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".gemini", "antigravity", "settings.json")
}

func ResolveHubSettingsPath(cfg config.Config) string {
	if strings.TrimSpace(cfg.Antigravity.HubSettingsPath) != "" {
		return cfg.Antigravity.HubSettingsPath
	}
	return DefaultHubSettingsPath()
}

func EndpointBase(cfg config.Config) string {
	host := strings.TrimSpace(cfg.Server.Host)
	if host == "" {
		host = config.DefaultListenHost
	}
	host = strings.Trim(host, "[]")
	port := cfg.Server.Port
	if port == 0 {
		port = config.DefaultListenPort
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(port))
}

// BuildCustomModelsList generates the exact customModelsConfig.customModels array
// exposing only the user's real enabled models (no redundant fast/pro aliases).
func BuildCustomModelsList(cfg config.Config) []CustomModelEntry {
	base := EndpointBase(cfg)
	prefix := strings.TrimSpace(cfg.Antigravity.ModelPrefix)
	out := make([]CustomModelEntry, 0)

	for _, p := range cfg.Providers {
		if !p.Enabled {
			continue
		}
		for _, m := range p.Models {
			// Hidden models never reach settings.json; they exist only as
			// routing targets behind a visible pool member.
			if !m.Enabled || m.Hidden {
				continue
			}
			label := m.Name
			if label == "" {
				label = m.ID
			}
			if prefix != "" {
				label = prefix + label
			}
			out = append(out, CustomModelEntry{
				ModelName: fmt.Sprintf("gemini-api://%s/models/%s", base, m.ID),
				Label:     label,
			})
		}
	}
	return out
}

func GetSyncStatus(cfg config.Config) SyncStatus {
	path := ResolveSettingsPath(cfg)
	desired := BuildCustomModelsList(cfg)
	base := EndpointBase(cfg)
	desktop := GetDesktopHookStatus()

	cli := customModelsFileStatus(path, desired)
	hub := customModelsFileStatus(ResolveHubSettingsPath(cfg), desired)

	return SyncStatus{
		SettingsPath:   path,
		SettingsExists: cli.SettingsExists,
		BackupExists:   cli.BackupExists,
		SyncedKeys:     cli.SyncedKeys,
		PendingKeys:    cli.PendingKeys,
		InSync:         cli.InSync && hub.InSync && (runtime.GOOS == "windows" || desktop.Installed),
		DesktopHook:    desktop,
		IDE:            GetIDESyncStatus(cfg),
		Hub:            hub,
		Snippet:        desired,
		EndpointBase:   base,
	}
}

// customModelsFileStatus compares the customModelsConfig entries of one
// settings.json against the desired gateway models. InSync is true only when
// there is at least one desired model and every one of them is present.
func customModelsFileStatus(path string, desired []CustomModelEntry) HubSyncStatus {
	st := HubSyncStatus{SettingsPath: path}
	if path == "" {
		return st
	}
	if _, err := os.Stat(path + ".agy-byom.bak"); err == nil {
		st.BackupExists = true
	}

	raw, err := readFileRetry(path)
	if err != nil {
		for _, entry := range desired {
			st.PendingKeys = append(st.PendingKeys, entry.Label)
		}
		sort.Strings(st.PendingKeys)
		return st
	}
	st.SettingsExists = true

	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return st
	}

	existing := extractCustomModelNames(doc)
	for _, want := range desired {
		if existing[want.ModelName] {
			st.SyncedKeys = append(st.SyncedKeys, want.Label)
		} else {
			st.PendingKeys = append(st.PendingKeys, want.Label)
		}
	}
	sort.Strings(st.SyncedKeys)
	sort.Strings(st.PendingKeys)
	st.InSync = len(desired) > 0 && len(st.PendingKeys) == 0
	return st
}

func hasEnabledBYOMModels(cfg config.Config) bool {
	for _, p := range cfg.Providers {
		if !p.Enabled {
			continue
		}
		for _, m := range p.Models {
			if m.Enabled {
				return true
			}
		}
	}
	return false
}

func needsCloudCodeHook(cfg config.Config) bool {
	return hasEnabledBYOMModels(cfg) || cfg.Antigravity.UnlockOrchestrator || len(cfg.Antigravity.ExtraOrchestrators) > 0
}

// ApplySync enables ALL surfaces (desktop env hook, CLI settings.json, hub
// settings.json used by the Antigravity IDE 2.9+ hub, IDE user settings) when
// BYOM models or CloudCode overrides are active, and cleans up gateway
// overrides when everything is disabled so native Antigravity models are never
// hijacked into an empty proxy.
//
// SyncStatus.SettingsChanged is set to true iff at least one of those
// surfaces actually changed bytes on disk.
func ApplySync(cfg config.Config) (SyncStatus, error) {
	// Serialize in-process callers (HTTP + CLI in the same gateway process)...
	syncMu.Lock()
	defer syncMu.Unlock()
	// ...and other agy-byom processes across the whole multi-surface
	// read-modify-write cycle. Antigravity itself does not take this lock, but
	// each surface re-reads the file under the lock right before writing, so
	// the read→rename window stays as small as possible.
	unlock, err := lockSyncSettings()
	if err != nil {
		return SyncStatus{}, err
	}
	defer unlock()

	hookBefore := snapshotPaths(desktopHookApplyPaths())
	winEnvBefore := snapshotWindowsUserEnv()
	if !needsCloudCodeHook(cfg) {
		if _, err := RemoveDesktopHook(); err != nil {
			return SyncStatus{}, fmt.Errorf("remove desktop env hook: %w", err)
		}
	} else {
		if _, err := InstallDesktopHook(cfg); err != nil {
			return SyncStatus{}, fmt.Errorf("install desktop env hook: %w", err)
		}
	}
	desktopChanged := pathsChanged(hookBefore, desktopHookApplyPaths()) || winEnvBefore != snapshotWindowsUserEnv()

	cliChanged, err := applyCLISettingsWithChange(cfg)
	if err != nil {
		return SyncStatus{}, err
	}

	hubChanged, err := applyHubSettingsWithChange(cfg)
	if err != nil {
		return SyncStatus{}, fmt.Errorf("apply hub settings: %w", err)
	}

	idePath := ResolveIDESettingsPath(cfg)
	var ideBefore fileSnapshot
	if idePath != "" {
		ideBefore = snapshotFile(idePath)
	}
	if !needsCloudCodeHook(cfg) {
		if err := removeIDESettings(cfg); err != nil {
			return SyncStatus{}, fmt.Errorf("clean IDE settings: %w", err)
		}
	} else if _, err := applyIDESettings(cfg); err != nil {
		return SyncStatus{}, fmt.Errorf("apply IDE settings: %w", err)
	}
	ideChanged := idePath != "" && fileSnapshotChanged(ideBefore, snapshotFile(idePath))

	st := GetSyncStatus(cfg)
	st.SettingsChanged = desktopChanged || cliChanged || hubChanged || ideChanged
	return st, nil
}

func applyCLISettings(cfg config.Config) error {
	_, err := applyCLISettingsWithChange(cfg)
	return err
}

func applyCLISettingsWithChange(cfg config.Config) (bool, error) {
	path := ResolveSettingsPath(cfg)
	if path == "" {
		return false, errors.New("could not determine Antigravity settings.json path")
	}
	return applyCustomModelsWithChange(cfg, path)
}

// applyHubSettingsWithChange syncs the gateway models into the hub
// settings.json read by the Antigravity IDE 2.9+ hub. Unlike the CLI file it
// is never created just to hold an empty list: with no enabled models only
// agy-byom's own entries are removed from an existing file.
func applyHubSettingsWithChange(cfg config.Config) (bool, error) {
	path := ResolveHubSettingsPath(cfg)
	if path == "" {
		return false, errors.New("could not determine Antigravity hub settings.json path")
	}
	if len(BuildCustomModelsList(cfg)) == 0 {
		return removeCustomModelsWithChange(cfg, path)
	}
	return applyCustomModelsWithChange(cfg, path)
}

// applyCustomModelsWithChange merges this gateway's models into the
// customModelsConfig.customModels array of the settings.json at path. Entries
// whose modelName points at this gateway are owned by agy-byom and replaced;
// every other entry and key is kept. The first existing version of the file is
// backed up to <path>.agy-byom.bak. Callers hold the sync lock.
func applyCustomModelsWithChange(cfg config.Config, path string) (bool, error) {
	basePrefix := "gemini-api://" + EndpointBase(cfg) + "/models/"
	desired := BuildCustomModelsList(cfg)

	// Antigravity (or the user) may rewrite settings.json between our read and
	// rename without taking our advisory lock. Each attempt re-reads the
	// freshest document, preserves non-agy-byom entries, re-applies our owned
	// keys, writes atomically when bytes changed, and verifies the result.
	// Bounded retries keep the read→rename window vanishingly small without
	// livelocking.
	const maxAttempts = 5
	changed := false
	for attempt := 0; ; attempt++ {
		doc := map[string]any{}
		var origRaw []byte
		fileExisted := false
		if raw, rerr := readFileRetry(path); rerr == nil {
			origRaw = raw
			fileExisted = true
			if uerr := json.Unmarshal(raw, &doc); uerr != nil {
				return changed, fmt.Errorf("parse existing %s: %w", path, uerr)
			}
			if attempt == 0 {
				bakPath := path + ".agy-byom.bak"
				if _, berr := os.Stat(bakPath); errors.Is(berr, os.ErrNotExist) {
					if werr := os.WriteFile(bakPath, raw, 0o600); werr != nil {
						return changed, fmt.Errorf("write backup %s: %w", bakPath, werr)
					}
				}
			}
		} else if !errors.Is(rerr, os.ErrNotExist) {
			return changed, rerr
		}

		cmc, _ := doc["customModelsConfig"].(map[string]any)
		if cmc == nil {
			cmc = map[string]any{}
		}
		// Keep non-agy-byom entries from the freshest file.
		kept := make([]any, 0)
		if arr, ok := cmc["customModels"].([]any); ok {
			for _, item := range arr {
				if m, ok := item.(map[string]any); ok {
					if mn, _ := m["modelName"].(string); strings.HasPrefix(mn, basePrefix) {
						continue
					}
				}
				kept = append(kept, item)
			}
		}
		for _, entry := range desired {
			kept = append(kept, map[string]any{
				"modelName": entry.ModelName,
				"label":     entry.Label,
			})
		}
		cmc["customModels"] = kept
		doc["customModelsConfig"] = cmc

		b, err := marshalIndentedJSON(doc)
		if err != nil {
			return changed, err
		}
		if fileExisted && bytes.Equal(origRaw, b) {
			return changed, nil
		}
		if err := writeBytesAtomic(path, b); err != nil {
			return changed, err
		}
		changed = true
		if len(desired) == 0 {
			return changed, nil
		}
		raw, rerr := readFileRetry(path)
		if rerr != nil {
			if errors.Is(rerr, os.ErrNotExist) && attempt < maxAttempts-1 {
				continue
			}
			return changed, rerr
		}
		var check map[string]any
		if json.Unmarshal(raw, &check) != nil {
			if attempt < maxAttempts-1 {
				continue
			}
			return changed, fmt.Errorf("parse written %s: file corrupted by concurrent writer", path)
		}
		names := extractCustomModelNames(check)
		verified := true
		for _, entry := range desired {
			if !names[entry.ModelName] {
				verified = false
				break
			}
		}
		if verified {
			return changed, nil
		}
		if attempt >= maxAttempts-1 {
			return changed, errSettingsRewrittenConcurrently
		}
	}
}

// RemoveSync cleanly removes the Desktop App env hook, agy-byom entries from
// the Antigravity CLI and hub settings.json files, and the gateway keys from
// IDE settings.json.
func RemoveSync(cfg config.Config) (SyncStatus, error) {
	syncMu.Lock()
	defer syncMu.Unlock()
	unlock, err := lockSyncSettings()
	if err != nil {
		return SyncStatus{}, err
	}
	defer unlock()

	hookPaths := desktopHookRemoveCandidatePaths()
	hookBefore := snapshotPaths(hookPaths)
	_, _ = RemoveDesktopHook()
	desktopChanged := pathsChanged(hookBefore, hookPaths)

	idePath := ResolveIDESettingsPath(cfg)
	var ideBefore fileSnapshot
	if idePath != "" {
		ideBefore = snapshotFile(idePath)
	}
	_ = removeIDESettings(cfg)
	ideChanged := idePath != "" && fileSnapshotChanged(ideBefore, snapshotFile(idePath))

	cliChanged, err := removeCustomModelsWithChange(cfg, ResolveSettingsPath(cfg))
	if err != nil {
		return SyncStatus{}, err
	}

	var hubChanged bool
	if hubPath := ResolveHubSettingsPath(cfg); hubPath != "" {
		hubChanged, err = removeCustomModelsWithChange(cfg, hubPath)
		if err != nil {
			return SyncStatus{}, fmt.Errorf("clean hub settings: %w", err)
		}
	}
	st := GetSyncStatus(cfg)
	st.SettingsChanged = desktopChanged || cliChanged || hubChanged || ideChanged
	return st, nil
}

// removeCustomModelsWithChange drops this gateway's entries from the
// customModelsConfig of the settings.json at path, deleting the block when it
// ends up empty. A missing file, or one without customModelsConfig, is left
// alone. Callers hold the sync lock.
func removeCustomModelsWithChange(cfg config.Config, path string) (bool, error) {
	raw, err := readFileRetry(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return false, err
	}
	cmc, ok := doc["customModelsConfig"].(map[string]any)
	if !ok || cmc == nil {
		return false, nil
	}

	basePrefix := "gemini-api://" + EndpointBase(cfg) + "/models/"
	kept := make([]any, 0)
	if arr, ok := cmc["customModels"].([]any); ok {
		for _, item := range arr {
			if m, ok := item.(map[string]any); ok {
				if mn, _ := m["modelName"].(string); strings.HasPrefix(mn, basePrefix) {
					continue
				}
			}
			kept = append(kept, item)
		}
	}
	if len(kept) == 0 {
		delete(cmc, "customModels")
	} else {
		cmc["customModels"] = kept
	}
	if len(cmc) == 0 {
		delete(doc, "customModelsConfig")
	} else {
		doc["customModelsConfig"] = cmc
	}

	return writeJSONAtomicIfChanged(path, doc)
}

type fileSnapshot struct {
	exists bool
	known  bool
	data   []byte
}

func snapshotFile(path string) fileSnapshot {
	if path == "" {
		return fileSnapshot{known: true}
	}
	raw, err := readFileRetry(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fileSnapshot{exists: false, known: true}
		}
		return fileSnapshot{known: false}
	}
	return fileSnapshot{exists: true, known: true, data: raw}
}

func fileSnapshotChanged(before, after fileSnapshot) bool {
	if !before.known || !after.known {
		return true
	}
	if before.exists != after.exists {
		return true
	}
	return !bytes.Equal(before.data, after.data)
}

func snapshotPaths(paths []string) map[string]fileSnapshot {
	out := make(map[string]fileSnapshot, len(paths))
	for _, p := range paths {
		out[p] = snapshotFile(p)
	}
	return out
}

func pathsChanged(before map[string]fileSnapshot, afterPaths []string) bool {
	seen := make(map[string]bool, len(before)+len(afterPaths))
	for _, p := range afterPaths {
		seen[p] = true
		prev, ok := before[p]
		if !ok {
			prev = fileSnapshot{exists: false, known: true}
		}
		if fileSnapshotChanged(prev, snapshotFile(p)) {
			return true
		}
	}
	for p, prev := range before {
		if seen[p] {
			continue
		}
		if fileSnapshotChanged(prev, snapshotFile(p)) {
			return true
		}
	}
	return false
}

func desktopHookApplyPaths() []string {
	var paths []string
	seen := map[string]bool{}
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	if envPath, err := envScriptPath(); err == nil {
		add(envPath)
	}
	if runtime.GOOS != "windows" {
		for _, rc := range detectShellRCFiles() {
			add(rc)
		}
	}
	return paths
}

func desktopHookRemoveCandidatePaths() []string {
	var paths []string
	seen := map[string]bool{}
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	for _, p := range desktopHookApplyPaths() {
		add(p)
	}
	if runtime.GOOS != "windows" {
		if home, err := os.UserHomeDir(); err == nil {
			for _, rc := range []string{
				filepath.Join(home, ".profile"),
				filepath.Join(home, ".bash_profile"),
				filepath.Join(home, ".bash_login"),
				filepath.Join(home, ".bashrc"),
				filepath.Join(home, ".zlogin"),
				filepath.Join(home, ".zshrc"),
				filepath.Join(home, ".config", "fish", "conf.d", "agy-byom.fish"),
			} {
				add(rc)
			}
		}
	}
	return paths
}

func extractCustomModelNames(doc map[string]any) map[string]bool {
	out := map[string]bool{}
	cmc, ok := doc["customModelsConfig"].(map[string]any)
	if !ok {
		return out
	}
	if arr, ok := cmc["customModels"].([]any); ok {
		for _, item := range arr {
			if m, ok := item.(map[string]any); ok {
				if mn, _ := m["modelName"].(string); mn != "" {
					out[mn] = true
				}
			}
		}
	}
	return out
}

func marshalIndentedJSON(doc any) ([]byte, error) {
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func writeJSONAtomic(path string, doc any) error {
	_, err := writeJSONAtomicIfChanged(path, doc)
	return err
}

func writeJSONAtomicIfChanged(path string, doc any) (bool, error) {
	b, err := marshalIndentedJSON(doc)
	if err != nil {
		return false, err
	}
	if existing, rerr := readFileRetry(path); rerr == nil && bytes.Equal(existing, b) {
		return false, nil
	}
	if err := writeBytesAtomic(path, b); err != nil {
		return false, err
	}
	return true, nil
}

func writeBytesAtomic(path string, b []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".settings-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if runtime.GOOS != "windows" {
		_ = tmp.Chmod(0o600)
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return replaceFile(tmpName, path)
}
