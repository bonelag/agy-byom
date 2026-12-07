package router

import (
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
)

// Two enabled providers exposing the same raw model ID must not hijack each
// other: the bare ID routes to the first provider deterministically, and each
// provider/model ref routes to its own provider.
func TestDuplicateModelIDAcrossProviders(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers = []config.ProviderConfig{
		{
			ID: "openai", Name: "OpenAI", Enabled: true,
			API: "openai-compatible", BaseURL: "https://api.openai.example.com",
			Models: []config.ModelConfig{{ID: "gpt-5.4", Alias: "gpt-5.4", Enabled: true}},
		},
		{
			ID: "chatgpt-sub", Name: "ChatGPT", Enabled: true,
			API: "openai-responses", BaseURL: "https://chatgpt.example.com", AuthType: "chatgpt-oauth",
			Models: []config.ModelConfig{{ID: "gpt-5.4", Alias: "gpt-5.4-sub", Enabled: true}},
		},
	}
	cfg.Routing.FallbackEnabled = false

	// Bare ID: first enabled provider wins, regardless of iteration order.
	plan, err := Resolve(cfg, "gpt-5.4", protocol.RequestSignals{}, nil)
	if err != nil {
		t.Fatalf("resolve bare ID: %v", err)
	}
	if plan.Primary.Ref != "openai/gpt-5.4" {
		t.Fatalf("bare duplicate ID must route to first provider, got %s", plan.Primary.Ref)
	}

	// Explicit refs disambiguate.
	for _, ref := range []string{"openai/gpt-5.4", "chatgpt-sub/gpt-5.4"} {
		plan, err := Resolve(cfg, ref, protocol.RequestSignals{}, nil)
		if err != nil {
			t.Fatalf("resolve %s: %v", ref, err)
		}
		if plan.Primary.Ref != ref {
			t.Fatalf("ref %s routed to %s", ref, plan.Primary.Ref)
		}
	}

	// Unique alias routes to the second provider.
	plan, err = Resolve(cfg, "gpt-5.4-sub", protocol.RequestSignals{}, nil)
	if err != nil {
		t.Fatalf("resolve alias: %v", err)
	}
	if plan.Primary.Ref != "chatgpt-sub/gpt-5.4" {
		t.Fatalf("alias routed to %s, want chatgpt-sub/gpt-5.4", plan.Primary.Ref)
	}
}

// A provider/model ref must always win over another provider's bare ID or
// alias that happens to spell the same string.
func TestFullRefWinsOverBareIDCollision(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers = []config.ProviderConfig{
		{
			ID: "first", Name: "First", Enabled: true,
			API: "openai-compatible", BaseURL: "https://first.example.com",
			Models: []config.ModelConfig{{ID: "second/m1", Enabled: true}},
		},
		{
			ID: "second", Name: "Second", Enabled: true,
			API: "openai-compatible", BaseURL: "https://second.example.com",
			Models: []config.ModelConfig{{ID: "m1", Enabled: true}},
		},
	}
	cfg.Routing.FallbackEnabled = false

	plan, err := Resolve(cfg, "second/m1", protocol.RequestSignals{}, nil)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if plan.Primary.Provider.ID != "second" || plan.Primary.Model.ID != "m1" {
		t.Fatalf("full ref lost to bare-ID collision: got %s", plan.Primary.Ref)
	}
}
