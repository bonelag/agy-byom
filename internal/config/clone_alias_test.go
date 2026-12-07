package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCloneConfigDeepCopiesExtraOrchestrators(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Antigravity.ExtraOrchestrators = []string{"gemini-4-hydrogen"}
	cfg.Antigravity.SyncedModels = []string{"byom/one"}
	cfg.Routing.FallbackOrder = []string{"p1/m1"}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got := store.Get()
	got.Antigravity.ExtraOrchestrators[0] = "tampered"
	got.Antigravity.SyncedModels[0] = "tampered"
	got.Routing.FallbackOrder[0] = "tampered"

	again := store.Get()
	if again.Antigravity.ExtraOrchestrators[0] != "gemini-4-hydrogen" {
		t.Fatalf("ExtraOrchestrators was mutated through a Get() copy: %v", again.Antigravity.ExtraOrchestrators)
	}
	if again.Antigravity.SyncedModels[0] != "byom/one" || again.Routing.FallbackOrder[0] != "p1/m1" {
		t.Fatalf("other slices leaked through Get(): %+v", again.Antigravity)
	}
}

func TestCloneConfigKeepsNilSlicesNil(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Antigravity.ExtraOrchestrators = nil
	out := cloneConfig(cfg)
	if out.Antigravity.ExtraOrchestrators != nil {
		t.Fatalf("nil ExtraOrchestrators became %v", out.Antigravity.ExtraOrchestrators)
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(b), "extraOrchestrators") {
		t.Fatalf("omitempty lost for nil ExtraOrchestrators: %s", b)
	}
}

func TestValidateModelAliasTrimmedAndUnique(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Providers = []ProviderConfig{{
		ID: "p1", Enabled: true, API: "openai-compatible", BaseURL: "https://api.example.com/v1",
		AuthType: "none",
		Models: []ModelConfig{
			{ID: "m1", Alias: "  spaced-alias  ", Enabled: true},
		},
	}}
	if err := ValidateConfig(&cfg); err != nil {
		t.Fatalf("ValidateConfig: %v", err)
	}
	if got := cfg.Providers[0].Models[0].Alias; got != "spaced-alias" {
		t.Fatalf("alias not trimmed: %q", got)
	}

	// Whitespace must not smuggle a duplicate alias past validation.
	cfg.Providers[0].Models = append(cfg.Providers[0].Models, ModelConfig{ID: "m2", Alias: " spaced-alias", Enabled: true})
	if err := ValidateConfig(&cfg); err == nil || !strings.Contains(err.Error(), "duplicate model alias") {
		t.Fatalf("expected duplicate alias error after trim, got %v", err)
	}
}

func TestValidateModelAliasRejectsSlashAndDerivesSafeDefault(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Providers = []ProviderConfig{{
		ID: "p1", Enabled: true, API: "openai-compatible", BaseURL: "https://api.example.com/v1", AuthType: "none",
		Models: []ModelConfig{{ID: "m1", Alias: "prov/model", Enabled: true}},
	}}
	if err := ValidateConfig(&cfg); err == nil || !strings.Contains(err.Error(), "'/'") {
		t.Fatalf("expected slash-in-alias error, got %v", err)
	}

	// A derived alias must be a single segment even for slashed upstream IDs.
	cfg.Providers[0].Models = []ModelConfig{{ID: "anthropic/claude-sonnet-4.5", Enabled: true}}
	if err := ValidateConfig(&cfg); err != nil {
		t.Fatalf("ValidateConfig with slashed model ID: %v", err)
	}
	if got := cfg.Providers[0].Models[0].Alias; got != "anthropic-claude-sonnet-4.5" {
		t.Fatalf("derived alias = %q", got)
	}
	if got := SanitizeModelAlias(" Meta-Llama/Llama 3.3:70b "); got != "meta-llama-llama-3.3:70b" {
		t.Fatalf("SanitizeModelAlias = %q", got)
	}
}

func TestValidateNormalizesKiroAuth(t *testing.T) {
	for _, authType := range []string{"", "apiKey", "bearer"} {
		cfg := DefaultConfig()
		cfg.Providers = []ProviderConfig{{
			ID: "kiro", Enabled: true, API: "kiro", AuthType: authType, BaseURL: "",
			Models: []ModelConfig{{ID: "auto", Enabled: true}},
		}}
		if err := ValidateConfig(&cfg); err != nil {
			t.Fatalf("kiro with auth %q rejected: %v", authType, err)
		}
		p := cfg.Providers[0]
		if p.AuthType != "none" || p.BaseURL != "https://kiro.dev" {
			t.Fatalf("kiro auth %q normalized to %q/%q", authType, p.AuthType, p.BaseURL)
		}
	}

	// Normalization is limited to the auth types Kiro cannot use; an unknown
	// one must still be rejected rather than silently turned into "none".
	cfg := DefaultConfig()
	cfg.Providers = []ProviderConfig{{
		ID: "kiro", Enabled: true, API: "kiro", AuthType: "basic",
		Models: []ModelConfig{{ID: "auto", Enabled: true}},
	}}
	if err := ValidateConfig(&cfg); err == nil || !strings.Contains(err.Error(), "unsupported auth type") {
		t.Fatalf("expected unsupported auth type error for kiro, got %v", err)
	}
}

func TestStoreRoundTripKeepsExtraOrchestrators(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	store, err := NewStore(path)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Antigravity.ExtraOrchestrators = []string{"gemini-4-hydrogen", "gemini-4-neon"}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(raw), "gemini-4-neon") {
		t.Fatalf("ExtraOrchestrators not persisted: %s", raw)
	}
	reloaded, err := NewStore(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := reloaded.Get().Antigravity.ExtraOrchestrators; len(got) != 2 || got[1] != "gemini-4-neon" {
		t.Fatalf("ExtraOrchestrators lost on reload: %v", got)
	}
}
