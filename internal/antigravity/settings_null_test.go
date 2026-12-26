package antigravity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"agy-byom/internal/config"
)

func nullSettingsConfig(dir string) config.Config {
	var cfg config.Config
	cfg.Server.Port = 24180
	cfg.Providers = []config.ProviderConfig{{
		ID: "p", Enabled: true, API: "openai-compatible", BaseURL: "https://x.test/v1",
		Models: []config.ModelConfig{{ID: "m", Enabled: true}},
	}}
	cfg.Antigravity.SettingsPath = filepath.Join(dir, "settings.json")
	cfg.Antigravity.HubSettingsPath = filepath.Join(dir, "hub-settings.json")
	cfg.Antigravity.IDESettingsPath = filepath.Join(dir, "ide-settings.json")
	return cfg
}

// A settings.json whose whole content is the JSON literal `null` decodes to a
// nil map; writing a key into it used to panic ("assignment to entry in nil
// map"). Every reader/writer must treat it as an empty document.
func TestCustomModelsSettingsNullDocument(t *testing.T) {
	probe := probeCustomModelsShape
	probeCustomModelsShape = func() (customModelsShape, bool) { return customModelsArray, true }
	t.Cleanup(func() { probeCustomModelsShape = probe })

	dir := t.TempDir()
	cfg := nullSettingsConfig(dir)
	path := cfg.Antigravity.SettingsPath
	if err := os.WriteFile(path, []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}

	changed, err := applyCustomModelsWithChange(cfg, path)
	if err != nil {
		t.Fatalf("apply on null document: %v", err)
	}
	if !changed {
		t.Fatal("apply should write the gateway models into a null document")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil || doc["customModelsConfig"] == nil {
		t.Fatalf("settings not rewritten as an object with customModelsConfig: %s (%v)", raw, err)
	}

	// The same file read back as null must also survive removal and status.
	if err := os.WriteFile(path, []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := removeCustomModelsWithChange(cfg, path); err != nil {
		t.Fatalf("remove on null document: %v", err)
	}
}

func TestIDESettingsNullDocument(t *testing.T) {
	dir := t.TempDir()
	cfg := nullSettingsConfig(dir)
	path := ResolveIDESettingsPath(cfg)
	if err := os.WriteFile(path, []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}

	doc, err := parseIDESettings([]byte("null"))
	if err != nil {
		t.Fatalf("parse null IDE settings: %v", err)
	}
	if doc == nil {
		t.Fatal("parseIDESettings must return an empty, writable map for null")
	}
	doc["probe"] = true // must not panic

	if _, err := applyIDESettings(cfg); err != nil {
		t.Fatalf("applyIDESettings on null document: %v", err)
	}
	if err := os.WriteFile(path, []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := removeIDESettings(cfg); err != nil {
		t.Fatalf("removeIDESettings on null document: %v", err)
	}
}
