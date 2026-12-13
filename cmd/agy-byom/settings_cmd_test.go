package main

import (
	"path/filepath"
	"reflect"
	"testing"

	"agy-byom/internal/config"
)

func seedSettingsConfig(t *testing.T) string {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if _, _, err := runCLI(t, func() error {
		return cmdAddProvider([]string{
			"--config", cfgPath, "--json",
			"--id", "pool", "--name", "Pool",
			"--api", "openai-compatible",
			"--base-url", "https://api.example.test/v1",
			"--auth", "bearer", "--api-key", "test-key",
			"--model", "vendor/m1,m2",
		})
	}); err != nil {
		t.Fatal(err)
	}
	return cfgPath
}

func TestSettingsSetsProxyFallbackAndHidden(t *testing.T) {
	cfgPath := seedSettingsConfig(t)
	if _, _, err := runCLI(t, func() error {
		return cmdSettings([]string{
			"--config", cfgPath, "--json",
			"--proxy-url", "http://user:pw@proxy.example.test:3128",
			"--fallback-on-statuses", "402, 4xx",
			"--hide", "pool/vendor/m1",
		})
	}); err != nil {
		t.Fatal(err)
	}
	cfg := loadSavedConfig(t, cfgPath)
	if cfg.Server.ProxyURL != "http://user:pw@proxy.example.test:3128" {
		t.Errorf("ProxyURL = %q", cfg.Server.ProxyURL)
	}
	if want := []string{"402", "4xx"}; !reflect.DeepEqual(cfg.Routing.FallbackOnStatuses, want) {
		t.Errorf("FallbackOnStatuses = %v, want %v", cfg.Routing.FallbackOnStatuses, want)
	}
	if m := findModel(cfg, "pool", "vendor/m1"); m == nil || !m.Hidden || !m.Enabled {
		t.Fatalf("vendor/m1 should be hidden and still enabled: %+v", m)
	}
	if m := findModel(cfg, "pool", "m2"); m == nil || m.Hidden {
		t.Fatalf("m2 must stay visible: %+v", m)
	}

	if _, _, err := runCLI(t, func() error {
		return cmdSettings([]string{"--config", cfgPath, "--json", "--clear-proxy", "--clear-fallback-on-statuses", "--unhide", "pool/vendor/m1"})
	}); err != nil {
		t.Fatal(err)
	}
	cfg = loadSavedConfig(t, cfgPath)
	if cfg.Server.ProxyURL != "" || len(cfg.Routing.FallbackOnStatuses) != 0 {
		t.Errorf("clear flags left proxy=%q statuses=%v", cfg.Server.ProxyURL, cfg.Routing.FallbackOnStatuses)
	}
	if m := findModel(cfg, "pool", "vendor/m1"); m == nil || m.Hidden {
		t.Fatalf("vendor/m1 should be visible again: %+v", m)
	}
}

func TestSettingsRejectsBadInput(t *testing.T) {
	cases := map[string][]string{
		"bad proxy scheme":      {"--proxy-url", "ftp://proxy.example.test"},
		"proxy and clear":       {"--proxy-url", "http://p.example.test:1", "--clear-proxy"},
		"status below 400":      {"--fallback-on-statuses", "301"},
		"statuses and clear":    {"--fallback-on-statuses", "402", "--clear-fallback-on-statuses"},
		"unknown model":         {"--hide", "pool/missing"},
		"ref without provider":  {"--hide", "m2"},
		"unexpected positional": {"extra"},
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			cfgPath := seedSettingsConfig(t)
			args := append([]string{"--config", cfgPath, "--json"}, extra...)
			if _, _, err := runCLI(t, func() error { return cmdSettings(args) }); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestAddProviderHiddenFlag(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if _, _, err := runCLI(t, func() error {
		return cmdAddProvider([]string{
			"--config", cfgPath, "--json",
			"--id", "pool", "--name", "Pool",
			"--api", "openai-compatible",
			"--base-url", "https://api.example.test/v1",
			"--auth", "bearer", "--api-key", "test-key",
			"--model", "m1", "--hidden",
		})
	}); err != nil {
		t.Fatal(err)
	}
	if m := findModel(loadSavedConfig(t, cfgPath), "pool", "m1"); m == nil || !m.Hidden {
		t.Fatalf("--hidden should store hidden models: %+v", m)
	}
}

func findModel(cfg config.Config, providerID, modelID string) *config.ModelConfig {
	for i := range cfg.Providers {
		if cfg.Providers[i].ID != providerID {
			continue
		}
		for j := range cfg.Providers[i].Models {
			if cfg.Providers[i].Models[j].ID == modelID {
				return &cfg.Providers[i].Models[j]
			}
		}
	}
	return nil
}
