package antigravity

import (
	"testing"

	"agy-byom/internal/config"
)

// Hidden models must never be written into settings.json.
func TestBuildCustomModelsListSkipsHidden(t *testing.T) {
	_, cfg := isolateSyncEnv(t)
	cfg.Providers = []config.ProviderConfig{{
		ID:       "pool",
		Name:     "Pool",
		Enabled:  true,
		API:      "anthropic-messages",
		BaseURL:  "https://upstream.example.com",
		AuthType: "apiKey",
		APIKey:   config.NewSecret("sk-redacted"),
		Models: []config.ModelConfig{
			{ID: "model-x", Alias: "model-x", Name: "Model X", Enabled: true},
			{ID: "model-x-alias", Alias: "model-x-alias", Name: "Model X Alias", Enabled: true, Hidden: true},
		},
	}}

	entries := BuildCustomModelsList(cfg)
	if len(entries) != 1 {
		t.Fatalf("expected 1 synced model, got %d: %+v", len(entries), entries)
	}
	if entries[0].Label != "Model X" {
		t.Fatalf("unexpected label %q", entries[0].Label)
	}
}
