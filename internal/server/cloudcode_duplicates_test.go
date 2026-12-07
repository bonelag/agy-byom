package server

import (
	"bytes"
	"fmt"
	"log"
	"strings"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
	"agy-byom/internal/router"
)

// Two enabled providers with the same model ID must produce two distinct
// picker entries with distinct wire URLs, and each URL must route back to its
// own provider.
func TestInjectBYOMDuplicateModelIDDisambiguated(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers = []config.ProviderConfig{
		{
			ID: "openai", Name: "OpenAI", Enabled: true,
			API: "openai-compatible", BaseURL: "https://api.openai.example.com",
			Models: []config.ModelConfig{{ID: "gpt-5.4", Alias: "gpt-5.4", Name: "GPT 5.4", Enabled: true}},
		},
		{
			ID: "chatgpt-sub", Name: "ChatGPT", Enabled: true,
			API: "openai-responses", BaseURL: "https://chatgpt.example.com", AuthType: "chatgpt-oauth",
			Models: []config.ModelConfig{{ID: "gpt-5.4", Alias: "gpt-5.4", Name: "GPT 5.4 (sub)", Enabled: true}},
		},
	}

	var logBuf bytes.Buffer
	oldOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(oldOut)

	doc := map[string]any{"models": map[string]any{}}
	InjectBYOMModelsIntoCatalog(doc, cfg)

	models := doc["models"].(map[string]any)
	first, ok := models["byom/gpt-5.4"].(map[string]any)
	if !ok {
		t.Fatalf("first provider entry missing: %+v", models)
	}
	second, ok := models["byom/chatgpt-sub/gpt-5.4"].(map[string]any)
	if !ok {
		t.Fatalf("duplicate entry not disambiguated: %+v", models)
	}
	if first["modelUrl"] != "gemini-api://gpt-5.4" {
		t.Fatalf("first entry wire URL changed: %v", first["modelUrl"])
	}
	if second["modelUrl"] != "gemini-api://chatgpt-sub/gpt-5.4" {
		t.Fatalf("duplicate wire URL not provider-qualified: %v", second["modelUrl"])
	}
	if first["model"] == second["model"] {
		t.Fatalf("both entries share a placeholder slot: %v", first["model"])
	}
	if !strings.Contains(logBuf.String(), "duplicate") {
		t.Fatalf("expected duplicate-ID warning in log, got %q", logBuf.String())
	}

	// Wire URLs must route to their own providers.
	plan, err := router.Resolve(cfg, "gpt-5.4", protocol.RequestSignals{}, nil)
	if err != nil || plan.Primary.Provider.ID != "openai" {
		t.Fatalf("bare ID routing: plan=%+v err=%v", plan, err)
	}
	plan, err = router.Resolve(cfg, "chatgpt-sub/gpt-5.4", protocol.RequestSignals{}, nil)
	if err != nil || plan.Primary.Provider.ID != "chatgpt-sub" {
		t.Fatalf("qualified ID routing: plan=%+v err=%v", plan, err)
	}
}

// Exhausting all 979 available placeholder slots must log a warning instead
// of silently dropping models.
func TestInjectBYOMSlotCapWarns(t *testing.T) {
	cfg := config.DefaultConfig()
	p := config.ProviderConfig{
		ID: "many", Name: "Many", Enabled: true,
		API: "openai-compatible", BaseURL: "https://many.example.com",
	}
	for i := 0; i < 985; i++ {
		p.Models = append(p.Models, config.ModelConfig{
			ID: fmt.Sprintf("model-%03d", i), Alias: fmt.Sprintf("model-%03d", i), Enabled: true,
		})
	}
	cfg.Providers = []config.ProviderConfig{p}

	var logBuf bytes.Buffer
	oldOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(oldOut)

	doc := map[string]any{"models": map[string]any{}}
	InjectBYOMModelsIntoCatalog(doc, cfg)

	models := doc["models"].(map[string]any)
	if len(models) != 979 {
		t.Fatalf("expected exactly 979 injected entries, got %d", len(models))
	}
	if !strings.Contains(logBuf.String(), "placeholder slots exhausted") || !strings.Contains(logBuf.String(), "979 slots") || !strings.Contains(logBuf.String(), "M738..M1650") {
		t.Fatalf("expected slot-cap warning with ranges and capacity, got %q", logBuf.String())
	}
	// The dropped models are the last ones; the first 979 keep their entries.
	if _, ok := models["byom/model-000"]; !ok {
		t.Fatalf("first model lost its entry")
	}
	if _, ok := models["byom/model-984"]; ok {
		t.Fatalf("model beyond the cap unexpectedly present")
	}
}

func TestInjectBYOMGroupedVariantKeysAvoidAliasCollisions(t *testing.T) {
	for _, groupedFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("grouped-first-%t", groupedFirst), func(t *testing.T) {
			cfg := config.DefaultConfig()
			grouped := config.ModelConfig{ID: "foo", Alias: "foo", Name: "Grouped Foo", Enabled: true, Reasoning: true,
				Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", DefaultLevel: "max", Efforts: []string{"low", "max", "ultra"}}}
			plain := config.ModelConfig{ID: "foo-max", Alias: "foo-max", Name: "Plain Foo Max", Enabled: true}
			models := []config.ModelConfig{grouped, plain}
			if !groupedFirst {
				models = []config.ModelConfig{plain, grouped}
			}
			cfg.Providers = []config.ProviderConfig{{ID: "test", Name: "Test", Enabled: true, API: "openai-compatible", BaseURL: "https://example.invalid", Models: models}}
			doc := map[string]any{"models": map[string]any{}, "groupedModels": map[string]any{"native": map[string]any{"displayName": "Native"}}, "agentModelSorts": []any{}}
			InjectBYOMModelsIntoCatalog(doc, cfg)
			catalog := doc["models"].(map[string]any)
			groups := doc["groupedModels"].(map[string]any)
			if len(catalog) != 4 || len(groups) != 2 {
				t.Fatalf("catalog/group count = %d/%d, want 4/2: models=%v groups=%v", len(catalog), len(groups), catalog, groups)
			}
			var groupKey string
			var group map[string]any
			for key, raw := range groups {
				candidate, _ := raw.(map[string]any)
				if _, ok := candidate["supportedThinkingLevels"]; ok {
					groupKey, group = key, candidate
				}
			}
			if groupKey == "" {
				t.Fatalf("injected thinking group missing: %v", groups)
			}
			if group["defaultThinkingSuffix"] != "max" {
				t.Fatalf("group default = %v, want max", group["defaultThinkingSuffix"])
			}
			for _, suffix := range []string{"low", "max", "ultra"} {
				entry, ok := catalog[groupKey+"-"+suffix].(map[string]any)
				if !ok || entry["modelUrl"] != "gemini-api://foo@"+suffix {
					t.Fatalf("missing/misdirected grouped %s variant under %s: %v", suffix, groupKey, entry)
				}
			}
			plainFound := false
			for key, raw := range catalog {
				entry := raw.(map[string]any)
				if entry["displayName"] == "Plain Foo Max" {
					plainFound = true
					if entry["modelUrl"] != "gemini-api://foo-max" || key == groupKey+"-max" {
						t.Fatalf("plain alias collided or wire ID changed: key=%s entry=%v", key, entry)
					}
				}
			}
			if !plainFound {
				t.Fatal("plain foo-max model missing")
			}
			if len(doc["agentModelSorts"].([]any)) == 0 {
				t.Fatal("catalog variants missing from agentModelSorts")
			}
		})
	}
}
