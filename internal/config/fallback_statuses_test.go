package config

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
)

func TestNormalizeFallbackOnStatuses(t *testing.T) {
	got, err := normalizeFallbackOnStatuses([]string{" 402 ", "402", "4XX", "any", ""})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"402", "4xx", "any"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestNormalizeFallbackOnStatusesRejectsGarbage(t *testing.T) {
	for _, bad := range []string{"abc", "42", "600", "402x", "1xx", "2xx", "3xx", "200", "302"} {
		if _, err := normalizeFallbackOnStatuses([]string{bad}); err == nil {
			t.Fatalf("expected %q to be rejected", bad)
		}
	}
}

func TestImportConfigMergePreservesAndMergesFallbackOnStatuses(t *testing.T) {
	store, err := NewStore(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Routing.FallbackOnStatuses = []string{"402", "4xx"}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	incoming := Config{
		Routing: RoutingConfig{
			FallbackOnStatuses: []string{"4xx", "503", "403"},
		},
	}
	payload, err := json.Marshal(incoming)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	merged, err := store.ImportConfig(payload, "merge")
	if err != nil {
		t.Fatalf("ImportConfig merge: %v", err)
	}
	want := []string{"402", "4xx", "503", "403"}
	if !reflect.DeepEqual(merged.Routing.FallbackOnStatuses, want) {
		t.Fatalf("merged FallbackOnStatuses = %v, want %v", merged.Routing.FallbackOnStatuses, want)
	}

	// Merging a config with no FallbackOnStatuses must preserve the existing list.
	emptyPayload, err := json.Marshal(Config{})
	if err != nil {
		t.Fatalf("Marshal empty: %v", err)
	}
	preserved, err := store.ImportConfig(emptyPayload, "merge")
	if err != nil {
		t.Fatalf("ImportConfig empty merge: %v", err)
	}
	if !reflect.DeepEqual(preserved.Routing.FallbackOnStatuses, want) {
		t.Fatalf("preserved FallbackOnStatuses = %v, want %v", preserved.Routing.FallbackOnStatuses, want)
	}
}
