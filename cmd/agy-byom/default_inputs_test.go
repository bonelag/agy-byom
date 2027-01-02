package main

import (
	"path/filepath"
	"reflect"
	"testing"

	"agy-byom/internal/config"
)

// New models take text and image unless a curated preset says otherwise, and a
// re-run keeps what the vault already says (#141).
func TestAddProviderDefaultInputs(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	add := func(args ...string) []config.ModelConfig {
		t.Helper()
		args = append([]string{"--config", cfgPath, "--json", "--api-key", "test-key"}, args...)
		if _, _, err := runCLI(t, func() error { return cmdAddProvider(args) }); err != nil {
			t.Fatal(err)
		}
		cfg := loadSavedConfig(t, cfgPath)
		return cfg.Providers[len(cfg.Providers)-1].Models
	}
	text, both := []string{"text"}, []string{"text", "image"}
	check := func(label string, m config.ModelConfig, want []string) {
		t.Helper()
		if !reflect.DeepEqual(m.Inputs, want) {
			t.Errorf("%s: inputs = %v, want %v", label, m.Inputs, want)
		}
	}

	custom := []string{"--id", "demo", "--api", "openai-compatible", "--base-url", "https://api.example.test/v1", "--auth", "bearer", "--model", "m1,m2"}
	check("unknown model", add(custom...)[0], both)

	cfg := loadSavedConfig(t, cfgPath)
	store, err := config.NewStore(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Providers[0].Models[0].Inputs = text
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	again := add(custom...)
	check("unticked model after re-add", again[0], text)
	check("untouched model after re-add", again[1], both)

	check("text-only preset default", add("--preset", "deepseek")[0], text)
	check("text-only preset default named with --model", add("--preset", "deepseek", "--id", "ds2", "--model", "deepseek-chat")[0], text)
	check("model the preset does not describe", add("--preset", "deepseek", "--id", "ds3", "--model", "other")[0], both)
}
