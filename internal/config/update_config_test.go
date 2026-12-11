package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestUpdateConfigDefaultsAndFields(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Update.Mode != "notify" {
		t.Fatalf("DefaultConfig().Update.Mode = %q, want %q", cfg.Update.Mode, "notify")
	}
	if cfg.Update.CheckIntervalHours != 6 {
		t.Fatalf("DefaultConfig().Update.CheckIntervalHours = %d, want 6", cfg.Update.CheckIntervalHours)
	}

	// UpdateConfig must expose ONLY Mode and CheckIntervalHours (no repository field).
	rt := reflect.TypeOf(UpdateConfig{})
	if rt.NumField() != 2 {
		t.Fatalf("UpdateConfig has %d fields, want exactly 2", rt.NumField())
	}
	if _, ok := rt.FieldByName("Mode"); !ok {
		t.Fatal("UpdateConfig missing Mode field")
	}
	if _, ok := rt.FieldByName("CheckIntervalHours"); !ok {
		t.Fatal("UpdateConfig missing CheckIntervalHours field")
	}
}

func TestUpdateConfigNormalizationAndValidation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		in       UpdateConfig
		wantMode string
		wantHrs  int
		wantErr  bool
	}{
		{name: "zero values normalize to defaults", in: UpdateConfig{}, wantMode: "notify", wantHrs: 6},
		{name: "notify upper with whitespace", in: UpdateConfig{Mode: "  NOTIFY ", CheckIntervalHours: 1}, wantMode: "notify", wantHrs: 1},
		{name: "off upper with whitespace", in: UpdateConfig{Mode: " Off ", CheckIntervalHours: 168}, wantMode: "off", wantHrs: 168},
		{name: "rejects auto-stage", in: UpdateConfig{Mode: "auto-stage", CheckIntervalHours: 6}, wantErr: true},
		{name: "rejects unknown mode", in: UpdateConfig{Mode: "auto", CheckIntervalHours: 6}, wantErr: true},
		{name: "rejects negative hours", in: UpdateConfig{Mode: "notify", CheckIntervalHours: -1}, wantErr: true},
		{name: "rejects hours above 168", in: UpdateConfig{Mode: "notify", CheckIntervalHours: 169}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Update = tc.in
			err := ValidateConfig(&cfg)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ValidateConfig(%+v) succeeded, want error", tc.in)
				}
				return
			}
			if err != nil {
				t.Fatalf("ValidateConfig(%+v) unexpected error: %v", tc.in, err)
			}
			if cfg.Update.Mode != tc.wantMode || cfg.Update.CheckIntervalHours != tc.wantHrs {
				t.Fatalf("normalized Update = %+v, want {Mode:%q CheckIntervalHours:%d}", cfg.Update, tc.wantMode, tc.wantHrs)
			}
		})
	}
}

func TestUpdateConfigStoreRoundTripAndMissingSectionLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	// Simulate an older config file on disk that omits the "update" key.
	legacyJSON := `{
  "schemaVersion": 1,
  "server": { "host": "127.0.0.1", "port": 24180 },
  "providers": [],
  "routing": {},
  "guardrails": {},
  "antigravity": {}
}
`
	if err := os.WriteFile(path, []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	store, err := NewStore(path)
	if err != nil {
		t.Fatalf("NewStore(legacy): %v", err)
	}
	got := store.Get()
	if got.Update.Mode != "notify" || got.Update.CheckIntervalHours != 6 {
		t.Fatalf("loaded legacy config got Update=%+v, want {notify, 6}", got.Update)
	}

	// Save custom valid settings and reload.
	got.Update = UpdateConfig{Mode: "off", CheckIntervalHours: 24}
	if err := store.Save(got); err != nil {
		t.Fatalf("Store.Save: %v", err)
	}
	reloaded, err := NewStore(path)
	if err != nil {
		t.Fatalf("NewStore(reloaded): %v", err)
	}
	if reloaded.Get().Update != (UpdateConfig{Mode: "off", CheckIntervalHours: 24}) {
		t.Fatalf("reloaded Update = %+v, want {off, 24}", reloaded.Get().Update)
	}

	// Saving invalid update config must fail without corrupting disk state.
	bad := reloaded.Get()
	bad.Update.Mode = "auto-stage"
	if err := reloaded.Save(bad); err == nil {
		t.Fatal("Store.Save accepted invalid update.mode auto-stage")
	}
	if reloaded.Get().Update.Mode != "off" {
		t.Fatalf("failed Save mutated in-memory state: %+v", reloaded.Get().Update)
	}
}
