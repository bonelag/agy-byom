package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/router"
	"agy-byom/internal/telemetry"
)

func catalogEntryByName(t *testing.T, doc map[string]any, key, name string) map[string]any {
	t.Helper()
	models, _ := doc["models"].(map[string]any)
	entry, _ := models[key].(map[string]any)
	if entry == nil {
		t.Fatalf("catalog entry %q missing; models=%v", key, models)
	}
	if entry["displayName"] != name {
		t.Fatalf("catalog entry %q name=%v, want %q", key, entry["displayName"], name)
	}
	return entry
}

func TestCatalogNonReasoningURLRoundTripsModelPrefixCollision(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Antigravity.ModelPrefix = "other/"
	cfg.Providers = []config.ProviderConfig{
		{ID: "first", Enabled: true, Models: []config.ModelConfig{{ID: "other/foo", Alias: "first-foo", Name: "First Foo", Enabled: true}}},
		{ID: "other", Enabled: true, Models: []config.ModelConfig{{ID: "foo", Alias: "other-foo", Name: "Other Foo", Enabled: true}}},
	}
	doc := map[string]any{"models": map[string]any{}}
	InjectBYOMModelsIntoCatalog(doc, cfg)

	entry := catalogEntryByName(t, doc, "byom/first-foo", "First Foo")
	modelURL := strings.TrimPrefix(entry["modelUrl"].(string), "gemini-api://")
	target, ok := router.ResolveExplicitModel(cfg, modelURL)
	if !ok || target.Ref != "first/other/foo" {
		t.Fatalf("catalog URL %q resolved to %+v, %t; want first/other/foo", modelURL, target, ok)
	}
}

func TestCatalogWireIDsRoundTripDuplicateAndQualifiedModelIDs(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers = []config.ProviderConfig{
		{ID: "q", Enabled: true, Models: []config.ModelConfig{
			{ID: "p/foo", Alias: "q-path", Name: "Q Path", Enabled: true},
			{ID: "foo", Alias: "q-foo", Name: "Q Foo", Enabled: true},
		}},
		{ID: "p", Enabled: true, Models: []config.ModelConfig{{ID: "foo", Alias: "p-foo", Name: "P Foo", Enabled: true}}},
	}
	doc := map[string]any{"models": map[string]any{}}
	InjectBYOMModelsIntoCatalog(doc, cfg)

	for _, tc := range []struct{ key, name, ref string }{
		{"byom/q-path", "Q Path", "q/p/foo"},
		{"byom/q-foo", "Q Foo", "q/foo"},
		{"byom/p-foo", "P Foo", "p/foo"},
	} {
		entry := catalogEntryByName(t, doc, tc.key, tc.name)
		modelURL := strings.TrimPrefix(entry["modelUrl"].(string), "gemini-api://")
		target, ok := router.ResolveExplicitModel(cfg, modelURL)
		if !ok || target.Ref != tc.ref {
			t.Errorf("catalog URL %q for %s resolved to %+v, %t; want %s", modelURL, tc.name, target, ok, tc.ref)
		}
		if strings.HasSuffix(modelURL, "-") {
			t.Errorf("catalog URL %q contains an invented trailing hyphen", modelURL)
		}
	}
}

func TestCatalogRoundTripsCaseDistinctAndSameProviderDuplicates(t *testing.T) {
	t.Run("case-distinct-provider-alias", func(t *testing.T) {
		cfg := config.DefaultConfig()
		cfg.Providers = []config.ProviderConfig{
			{ID: "p", Enabled: true, Models: []config.ModelConfig{{ID: "foo", Alias: "lower", Name: "Lower", Enabled: true}}},
			{ID: "P", Enabled: true, Models: []config.ModelConfig{{ID: "foo", Alias: "upper", Name: "Upper", Enabled: true}}},
		}
		doc := map[string]any{"models": map[string]any{}}
		InjectBYOMModelsIntoCatalog(doc, cfg)
		entry := catalogEntryByName(t, doc, "byom/upper", "Upper")
		ref := strings.TrimPrefix(entry["modelUrl"].(string), "gemini-api://")
		target, ok := router.ResolveExplicitModel(cfg, ref)
		if !ok || target.Provider.ID != "P" || target.Model.Alias != "upper" {
			t.Fatalf("catalog URL %q resolved to %+v, %t; want provider P alias upper", ref, target, ok)
		}
	})

	t.Run("case-colliding-alias-is-omitted", func(t *testing.T) {
		cfg := config.DefaultConfig()
		cfg.Providers = []config.ProviderConfig{
			{ID: "p", Enabled: true, Models: []config.ModelConfig{{ID: "foo", Alias: "shared", Name: "Lower", Enabled: true}}},
			{ID: "P", Enabled: true, Models: []config.ModelConfig{{ID: "foo", Alias: "shared", Name: "Upper", Enabled: true}}},
		}
		doc := map[string]any{"models": map[string]any{}}
		InjectBYOMModelsIntoCatalog(doc, cfg)
		models := doc["models"].(map[string]any)
		if _, ok := models["byom/P/foo"]; ok {
			t.Fatalf("unresolvable case-colliding provider entry was emitted: %v", models["byom/P/foo"])
		}
	})

	t.Run("same-provider-duplicate-uses-alias", func(t *testing.T) {
		cfg := config.DefaultConfig()
		cfg.Providers = []config.ProviderConfig{{ID: "p", Enabled: true, Models: []config.ModelConfig{
			{ID: "foo", Alias: "first", Name: "First", Enabled: true},
			{ID: "foo", Alias: "second", Name: "Second", Enabled: true, SupportsTools: true},
		}}}
		doc := map[string]any{"models": map[string]any{}}
		InjectBYOMModelsIntoCatalog(doc, cfg)
		entry := catalogEntryByName(t, doc, "byom/second", "Second")
		ref := strings.TrimPrefix(entry["modelUrl"].(string), "gemini-api://")
		target, ok := router.ResolveExplicitModel(cfg, ref)
		if !ok || target.Model.Alias != "second" || !target.Model.SupportsTools {
			t.Fatalf("catalog URL %q resolved to %+v, %t; want second model config", ref, target, ok)
		}
	})
}

func TestInjectBYOMReplacesOnlyPlannedKeys(t *testing.T) {
	for _, grouped := range []bool{false, true} {
		t.Run(fmt.Sprintf("grouped-%t", grouped), func(t *testing.T) {
			cfg := config.DefaultConfig()
			cfg.Antigravity.UnlockOrchestrator = false
			cfg.Providers = []config.ProviderConfig{{ID: "p", Enabled: true, Models: []config.ModelConfig{{
				ID: "foo", Alias: "foo", Name: "Foo", Enabled: true, Reasoning: true,
				Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", DefaultLevel: "high", Efforts: []string{"low", "high"}},
			}}}}
			models := map[string]any{
				"byom/foo":                map[string]any{"model": "MODEL_PLACEHOLDER_M334", "modelUrl": "gemini-api://foo@high", "displayName": "Stale flat entry"},
				"byom/foo-low":            map[string]any{"model": "MODEL_PLACEHOLDER_M335", "modelUrl": "gemini-api://foo@low", "displayName": "Stale low"},
				"byom/foo-high":           map[string]any{"model": "MODEL_PLACEHOLDER_M336", "modelUrl": "gemini-api://foo@high", "displayName": "Stale high"},
				"native":                  map[string]any{"model": "MODEL_PLACEHOLDER_M337", "displayName": "Native"},
				"gemini-pro-orchestrator": map[string]any{"model": "MODEL_PLACEHOLDER_M338", "displayName": "Native Orchestrator"},
			}
			doc := map[string]any{
				"models": models,
				"agentModelSorts": []any{map[string]any{"displayName": "Recommended", "groups": []any{map[string]any{
					"displayName": "Models", "modelIds": []any{"byom/foo", "byom/foo-low", "byom/foo-high", "native-model"},
				}}}},
			}
			if grouped {
				doc["groupedModels"] = map[string]any{
					"byom/foo":      map[string]any{"displayName": "Stale Group"},
					"byom/foo-low":  map[string]any{"displayName": "Stale Low Group"},
					"byom/foo-high": map[string]any{"displayName": "Stale High Group"},
					"native-group":  map[string]any{"displayName": "Native Group"},
				}
			}

			InjectBYOMModelsIntoCatalog(doc, cfg)
			if models["native"].(map[string]any)["displayName"] != "Native" || models["gemini-pro-orchestrator"].(map[string]any)["displayName"] != "Native Orchestrator" {
				t.Fatalf("native catalog entries changed: %v", models)
			}
			var expected []string
			if grouped {
				if _, exists := models["byom/foo"]; exists {
					t.Fatal("stale flat base entry remained in grouped catalog")
				}
				group := doc["groupedModels"].(map[string]any)["byom/foo"].(map[string]any)
				if group["displayName"] != "Foo" {
					t.Fatalf("grouped entry was not replaced: %v", group)
				}
				for _, suffix := range []string{"low", "high"} {
					entry := models["byom/foo-"+suffix].(map[string]any)
					if entry["displayName"] != "Foo ("+strings.ToUpper(suffix[:1])+suffix[1:]+")" {
						t.Fatalf("variant %s not replaced: %v", suffix, entry)
					}
				}
				expected = []string{"byom/foo-high", "byom/foo-low"}
				for key := range doc["groupedModels"].(map[string]any) {
					if key == "byom/foo-low" || key == "byom/foo-high" {
						t.Fatalf("stale variant key remained in groupedModels: %q", key)
					}
				}
			} else {
				entry := catalogEntryByName(t, doc, "byom/foo", "Foo")
				if entry["model"] != "MODEL_PLACEHOLDER_M334" {
					t.Fatalf("planned slot wasn't reclaimed: %v", entry)
				}
				if _, exists := models["byom/foo-low"]; exists {
					t.Fatal("stale low variant remained in flat catalog")
				}
				if _, exists := models["byom/foo-high"]; exists {
					t.Fatal("stale high variant remained in flat catalog")
				}
				expected = []string{"byom/foo"}
			}
			sorts := doc["agentModelSorts"].([]any)
			groups := sorts[0].(map[string]any)["groups"].([]any)
			ids := groups[0].(map[string]any)["modelIds"].([]any)
			var got []string
			for _, id := range ids {
				if key, ok := id.(string); ok && strings.HasPrefix(key, "byom/") {
					got = append(got, key)
				}
			}
			if strings.Join(got, ",") != strings.Join(expected, ",") {
				t.Fatalf("agentModelSorts BYOM IDs=%v, want %v", got, expected)
			}
			if len(ids) == 0 || ids[0] != "native-model" {
				t.Fatalf("native sort entry was not preserved in place: %v", ids)
			}
		})
	}
}

func TestSlotExhaustionRemovesPlannedStaleKeysAndPreservesNativeEntries(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Antigravity.UnlockOrchestrator = false
	cfg.Providers = []config.ProviderConfig{{ID: "p", Enabled: true, Models: []config.ModelConfig{{
		ID: "foo", Alias: "foo", Name: "Foo", Enabled: true, Reasoning: true,
		Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", DefaultLevel: "high", Efforts: []string{"low", "high"}},
	}}}}
	models := map[string]any{}
	for slot := 334; slot <= 399; slot++ {
		models[fmt.Sprintf("native-slot-%d", slot)] = map[string]any{"model": fmt.Sprintf("MODEL_PLACEHOLDER_M%d", slot), "displayName": "Native"}
	}
	for slot := 738; slot <= 1650; slot++ {
		models[fmt.Sprintf("native-slot-%d", slot)] = map[string]any{"model": fmt.Sprintf("MODEL_PLACEHOLDER_M%d", slot), "displayName": "Native"}
	}
	models["byom/foo"] = map[string]any{"model": "MODEL_PLACEHOLDER_M334", "modelUrl": "gemini-api://foo@high", "displayName": "Stale base"}
	models["byom/foo-low"] = map[string]any{"model": "MODEL_PLACEHOLDER_M335", "modelUrl": "gemini-api://foo@low", "displayName": "Stale low"}
	models["byom/foo-high"] = map[string]any{"model": "MODEL_PLACEHOLDER_M336", "modelUrl": "gemini-api://foo@high", "displayName": "Stale high"}
	models["gemini-pro-orchestrator"] = map[string]any{"model": "MODEL_PLACEHOLDER_M738", "displayName": "Native Orchestrator"}
	groups := map[string]any{
		"byom/foo":      map[string]any{"displayName": "Stale group"},
		"byom/foo-low":  map[string]any{"displayName": "Stale low group"},
		"byom/foo-high": map[string]any{"displayName": "Stale high group"},
		"native-group":  map[string]any{"displayName": "Native Group"},
	}
	doc := map[string]any{
		"models":        models,
		"groupedModels": groups,
		"agentModelSorts": []any{map[string]any{"displayName": "Recommended", "groups": []any{map[string]any{
			"displayName": "Models", "modelIds": []any{"byom/foo", "byom/foo-low", "byom/foo-high", "native-model"},
		}}}},
	}

	InjectBYOMModelsIntoCatalog(doc, cfg)
	for _, key := range []string{"byom/foo", "byom/foo-low", "byom/foo-high"} {
		if _, exists := models[key]; exists {
			t.Errorf("stale planned model key %q survived slot exhaustion", key)
		}
		if _, exists := groups[key]; exists {
			t.Errorf("stale planned group key %q survived slot exhaustion", key)
		}
	}
	if models["native-slot-334"].(map[string]any)["displayName"] != "Native" || models["gemini-pro-orchestrator"].(map[string]any)["displayName"] != "Native Orchestrator" {
		t.Fatal("native catalog entries changed during slot exhaustion")
	}
	if groups["native-group"].(map[string]any)["displayName"] != "Native Group" {
		t.Fatal("native grouped entry changed during cleanup")
	}
	ids := doc["agentModelSorts"].([]any)[0].(map[string]any)["groups"].([]any)[0].(map[string]any)["modelIds"].([]any)
	if len(ids) != 1 || ids[0] != "native-model" {
		t.Fatalf("planned sort keys survived or native sort changed: %v", ids)
	}
}

func TestCatalogCapacityRespectsOccupiedSlots(t *testing.T) {
	for _, tc := range []struct {
		name     string
		unlock   bool
		capacity int
	}{
		{name: "ordinary catalog", capacity: 979},
		{name: "unlocked orchestrator catalog", unlock: true, capacity: 979},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.DefaultConfig()
			cfg.Antigravity.UnlockOrchestrator = tc.unlock
			provider := config.ProviderConfig{ID: "p", Enabled: true}
			for i := range 985 {
				id := fmt.Sprintf("model-%03d", i)
				provider.Models = append(provider.Models, config.ModelConfig{ID: id, Enabled: true})
			}
			cfg.Providers = []config.ProviderConfig{provider}
			modelSlot := func(n int) string { return fmt.Sprintf("MODEL_PLACEHOLDER_M%d", n) }
			rows := map[string]any{"native": map[string]any{"model": modelSlot(350)}}
			InjectBYOMModelsIntoCatalog(map[string]any{"models": rows}, cfg)
			if len(rows) != tc.capacity || rows["native"].(map[string]any)["model"] != modelSlot(350) {
				t.Fatalf("got %d rows including native; want %d with native slot intact", len(rows), tc.capacity)
			}
			allowed := map[string]bool{}
			for slot := 334; slot <= 399; slot++ {
				allowed[modelSlot(slot)] = true
			}
			for slot := 738; slot <= 1650; slot++ {
				allowed[modelSlot(slot)] = true
			}
			for key, raw := range rows {
				slot := raw.(map[string]any)["model"].(string)
				if !allowed[slot] {
					t.Fatalf("unexpected or duplicate slot %q on %s", slot, key)
				}
				delete(allowed, slot)
			}
		})
	}
}

func TestOwnedM1650CleanupAndOutOfRangePreservation(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Antigravity.UnlockOrchestrator = false
	cfg.Providers = []config.ProviderConfig{{ID: "p", Enabled: true, Models: []config.ModelConfig{{ID: "foo", Alias: "foo", Enabled: false}}}}
	rows := map[string]any{
		"byom/foo":     map[string]any{"model": "MODEL_PLACEHOLDER_M1650", "modelUrl": "gemini-api://foo", "displayName": "Stale BYOM"},
		"byom/foreign": map[string]any{"model": "MODEL_PLACEHOLDER_M1651", "modelUrl": "models/gemini-4-neon-high", "displayName": "Foreign"},
	}
	InjectBYOMModelsIntoCatalog(map[string]any{"models": rows}, cfg)
	if _, exists := rows["byom/foo"]; exists {
		t.Fatal("disabled owned row at M1650 survived reinjection")
	}
	got, ok := rows["byom/foreign"].(map[string]any)
	if !ok || got["model"] != "MODEL_PLACEHOLDER_M1651" || got["modelUrl"] != "models/gemini-4-neon-high" || got["displayName"] != "Foreign" {
		t.Fatal("unowned out-of-range M1651 row changed or disappeared")
	}
}

func TestInjectBYOMPreservesUnownedCollidingEntry(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Antigravity.UnlockOrchestrator = false
	cfg.Providers = []config.ProviderConfig{{ID: "p", Enabled: true, Models: []config.ModelConfig{{
		ID: "foo", Alias: "foo", Name: "Foo", Enabled: true,
	}}}}

	foreignFlat := map[string]any{
		"model": "MODEL_PLACEHOLDER_M334", "modelUrl": "models/gemini-4-neon-high", "displayName": "Native collision",
	}
	foreignExtension := map[string]any{
		"model": "MODEL_PLACEHOLDER_M738", "modelUrl": "gemini-api://http://127.0.0.1:9999/models/ext", "displayName": "Other extension",
	}
	foreignGroup := map[string]any{"displayName": "Native group collision"}
	doc := map[string]any{
		"models":        map[string]any{"byom/foo": foreignFlat, "byom/unowned-ext": foreignExtension},
		"groupedModels": map[string]any{"byom/foo": foreignGroup},
	}

	InjectBYOMModelsIntoCatalog(doc, cfg)
	models := doc["models"].(map[string]any)
	groups := doc["groupedModels"].(map[string]any)
	if !reflect.DeepEqual(models["byom/foo"], foreignFlat) {
		t.Fatalf("native colliding model changed: %#v", models["byom/foo"])
	}
	if !reflect.DeepEqual(models["byom/unowned-ext"], foreignExtension) {
		t.Fatalf("foreign extension entry changed: %#v", models["byom/unowned-ext"])
	}
	if !reflect.DeepEqual(groups["byom/foo"], foreignGroup) {
		t.Fatalf("native colliding group changed: %#v", groups["byom/foo"])
	}
	entry, ok := models["byom/p/foo"].(map[string]any)
	if !ok {
		t.Fatalf("BYOM collision was not disambiguated: models=%v", models)
	}
	if entry["model"] == foreignFlat["model"] {
		t.Fatalf("BYOM entry reused foreign slot %v", entry["model"])
	}
}

func TestInjectBYOMReinjectionRemovesObsoleteEffortsAndDisabledModels(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Antigravity.UnlockOrchestrator = false
	cfg.Providers = []config.ProviderConfig{{ID: "p", Enabled: true, Models: []config.ModelConfig{{
		ID: "foo", Alias: "foo", Name: "Foo", Enabled: true, Reasoning: true,
		Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", DefaultLevel: "high", Efforts: []string{"low", "high", "ultra"}},
	}}}}
	doc := map[string]any{
		"models":        map[string]any{},
		"groupedModels": map[string]any{"native": map[string]any{"displayName": "Native"}},
		"agentModelSorts": []any{map[string]any{"displayName": "Recommended", "groups": []any{map[string]any{
			"displayName": "Models", "modelIds": []any{},
		}}}},
	}
	InjectBYOMModelsIntoCatalog(doc, cfg)
	models := doc["models"].(map[string]any)
	if _, ok := models["byom/foo-ultra"]; !ok {
		t.Fatal("initial ultra variant missing")
	}

	cfg.Providers[0].Models[0].Thinking.Efforts = []string{"low", "high"}
	InjectBYOMModelsIntoCatalog(doc, cfg)
	if _, ok := models["byom/foo-ultra"]; ok {
		t.Fatal("obsolete ultra variant survived re-injection")
	}
	assertSortMissing := func(want string) {
		t.Helper()
		sorts := doc["agentModelSorts"].([]any)
		groups := sorts[0].(map[string]any)["groups"].([]any)
		ids := groups[0].(map[string]any)["modelIds"].([]any)
		for _, id := range ids {
			if id == want {
				t.Fatalf("obsolete sort key %q survived: %v", want, ids)
			}
		}
	}
	assertSortMissing("byom/foo-ultra")

	cfg.Providers[0].Models[0].Reasoning = false
	InjectBYOMModelsIntoCatalog(doc, cfg)
	if _, ok := models["byom/foo"]; !ok {
		t.Fatal("flat model disappeared when reasoning was disabled")
	}
	for _, key := range []string{"byom/foo-low", "byom/foo-high"} {
		if _, ok := models[key]; ok {
			t.Fatalf("effort variant %q survived when reasoning was disabled", key)
		}
		assertSortMissing(key)
	}
	if _, ok := doc["groupedModels"].(map[string]any)["byom/foo"]; ok {
		t.Fatal("reasoning group survived when reasoning was disabled")
	}

	cfg.Providers[0].Models[0].Enabled = false
	InjectBYOMModelsIntoCatalog(doc, cfg)
	if _, ok := models["byom/foo"]; ok {
		t.Fatal("disabled model survived re-injection")
	}
	assertSortMissing("byom/foo")
}

func TestUnsafeGroupedEffortsDoNotConsumeCatalogSlots(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers = []config.ProviderConfig{
		{ID: "p", Enabled: true, Models: []config.ModelConfig{{ID: "foo", Alias: "shared", Name: "Lower", Enabled: true}}},
		{ID: "P", Enabled: true, Models: []config.ModelConfig{{
			ID: "foo", Alias: "shared", Name: "Unsafe Upper", Enabled: true, Reasoning: true,
			Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", Efforts: []string{"low", "high"}},
		}}},
		{ID: "safe", Enabled: true, Models: []config.ModelConfig{{ID: "valid", Alias: "valid", Name: "Valid Later", Enabled: true}}},
	}

	models := map[string]any{}
	for slot := 334; slot <= 399; slot++ {
		models[fmt.Sprintf("native-%d", slot)] = map[string]any{"model": fmt.Sprintf("MODEL_PLACEHOLDER_M%d", slot)}
	}
	for slot := 738; slot <= 1648; slot++ {
		models[fmt.Sprintf("native-%d", slot)] = map[string]any{"model": fmt.Sprintf("MODEL_PLACEHOLDER_M%d", slot)}
	}
	doc := map[string]any{"models": models, "groupedModels": map[string]any{"native": map[string]any{"displayName": "Native"}}}
	InjectBYOMModelsIntoCatalog(doc, cfg)

	got, ok := models["byom/valid"].(map[string]any)
	if !ok {
		t.Fatalf("later safe model lost the available slot (catalog has %d entries)", len(models))
	}
	if got["model"] != "MODEL_PLACEHOLDER_M1650" {
		t.Fatalf("later safe model slot=%v, want MODEL_PLACEHOLDER_M1650", got["model"])
	}
	if _, ok := models["byom/P/foo-low"]; ok {
		t.Fatal("unsafe low variant was emitted")
	}
}

func decodeRoleListsForTest(t *testing.T, flags []any) ([]string, []string) {
	t.Helper()
	for _, raw := range flags {
		flag, _ := raw.(map[string]any)
		if flag["name"] != "orchestrator-model-roles" {
			continue
		}
		value, _ := flag["stringValue"].(string)
		var roles struct {
			Orchestrators []string `json:"orchestrators"`
			Executors     []string `json:"executors"`
		}
		if err := json.Unmarshal([]byte(value), &roles); err != nil {
			t.Fatalf("decode orchestrator roles: %v", err)
		}
		return roles.Orchestrators, roles.Executors
	}
	t.Fatal("orchestrator-model-roles flag missing")
	return nil, nil
}

func TestRoleFlagsUseRemainingCatalogKeys(t *testing.T) {
	var collision atomic.Bool
	collision.Store(true)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1internal:fetchAvailableModels":
			models := map[string]any{"gemini-4-neon-high": map[string]any{"model": "MODEL_PLACEHOLDER_M1", "displayName": "Native"}}
			groups := map[string]any{}
			if collision.Load() {
				models["byom/foo"] = map[string]any{"model": "MODEL_PLACEHOLDER_M2", "modelUrl": "models/gemini-4-neon-high", "displayName": "Native collision"}
				groups["byom/foo"] = map[string]any{"displayName": "Native group collision"}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": models, "groupedModels": groups,
				"agentModelSorts": []any{map[string]any{"groups": []any{map[string]any{"modelIds": []any{"gemini-4-neon-high"}}}}},
			})
		case "/v1internal:listExperiments":
			_ = json.NewEncoder(w).Encode(map[string]any{"flags": []any{map[string]any{
				"name": "orchestrator-model-roles", "stringValue": `{"orchestrators":["native-orch"],"executors":["native-exec"]}`,
			}}})
		case "/v1alpha:fetchConfig":
			_ = json.NewEncoder(w).Encode(map[string]any{"experimentConfig": map[string]any{"experimentFlags": []any{map[string]any{
				"name": "orchestrator-model-roles", "stringValue": `{"orchestrators":["native-orch"],"executors":["native-exec"]}`,
			}}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{ID: "p", Name: "P", Enabled: true, API: "openai-compatible", BaseURL: "https://api.example.com", APIKey: config.NewSecret("test"), Models: []config.ModelConfig{{
		ID: "foo", Alias: "foo", Name: "Foo", Enabled: true, Roles: []string{"orchestrator", "executor"},
	}}}}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	srv.cloudCode.overrideURL = upstream.URL
	srv.cloudCode.aiCodeOverride = upstream.URL
	app := httptest.NewServer(srv.Handler())
	defer app.Close()

	requestJSON := func(method, path string) map[string]any {
		t.Helper()
		body := strings.NewReader("")
		if method == http.MethodPost {
			body = strings.NewReader(`{}`)
		}
		req, err := http.NewRequest(method, app.URL+path, body)
		if err != nil {
			t.Fatalf("NewRequest %s: %v", path, err)
		}
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("request %s: %v", path, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status = %d", path, resp.StatusCode)
		}
		var doc map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		return doc
	}
	checkRoles := func(path, method, wantOrch, wantExec string) {
		t.Helper()
		doc := requestJSON(method, path)
		var flags []any
		if path == "/v1alpha:fetchConfig" {
			expConfig, _ := doc["experimentConfig"].(map[string]any)
			flags, _ = expConfig["experimentFlags"].([]any)
		} else {
			flags, _ = doc["flags"].([]any)
		}
		orch, exec := decodeRoleListsForTest(t, flags)
		if strings.Join(orch, ",") != wantOrch || strings.Join(exec, ",") != wantExec {
			t.Fatalf("%s roles = (%v, %v), want (%s, %s)", path, orch, exec, wantOrch, wantExec)
		}
	}

	catalog := requestJSON(http.MethodPost, "/v1internal:fetchAvailableModels")
	models := catalog["models"].(map[string]any)
	groups := catalog["groupedModels"].(map[string]any)
	if got := models["byom/foo"].(map[string]any)["displayName"]; got != "Native collision" {
		t.Fatalf("native flat collision changed: %v", got)
	}
	if got := groups["byom/foo"].(map[string]any)["displayName"]; got != "Native group collision" {
		t.Fatalf("native group collision changed: %v", got)
	}
	if _, ok := models["byom/p/foo"]; !ok {
		t.Fatalf("disambiguated BYOM catalog key missing: %v", models)
	}
	ids := catalog["agentModelSorts"].([]any)[0].(map[string]any)["groups"].([]any)[0].(map[string]any)["modelIds"].([]any)
	if !containsString(ids, "byom/p/foo") {
		t.Fatalf("disambiguated BYOM key absent from recommended list: %v", ids)
	}
	checkRoles("/v1internal:listExperiments", http.MethodPost, "native-orch,byom/p/foo", "native-exec,byom/p/foo")
	checkRoles("/v1alpha:fetchConfig", http.MethodGet, "native-orch,byom/p/foo", "native-exec,byom/p/foo")

	collision.Store(false)
	catalog = requestJSON(http.MethodPost, "/v1internal:fetchAvailableModels")
	models = catalog["models"].(map[string]any)
	if got := models["byom/foo"].(map[string]any)["modelUrl"]; got != "gemini-api://foo" {
		t.Fatalf("BYOM key was not reclaimed after upstream collision disappeared: %v", got)
	}
	checkRoles("/v1internal:listExperiments", http.MethodPost, "native-orch,byom/foo", "native-exec,byom/foo")
	checkRoles("/v1alpha:fetchConfig", http.MethodGet, "native-orch,byom/foo", "native-exec,byom/foo")

	cfg = store.Get()
	cfg.Providers[0].Models[0].Alias = "renamed"
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save updated alias: %v", err)
	}
	checkRoles("/v1internal:listExperiments", http.MethodPost, "native-orch,byom/renamed", "native-exec,byom/renamed")
	checkRoles("/v1alpha:fetchConfig", http.MethodGet, "native-orch,byom/renamed", "native-exec,byom/renamed")
}

func TestStandaloneRoleFlagsPlanConfigAliasAndVariantCollisions(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers = []config.ProviderConfig{{ID: "p", Enabled: true, Models: []config.ModelConfig{
		{ID: "reasoning", Alias: "shared", Enabled: true, Roles: []string{"orchestrator"}, Reasoning: true,
			Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", Efforts: []string{"low", "high"}}},
		{ID: "plain", Alias: "shared-low", Enabled: true, Roles: []string{"executor"}},
	}}}
	base := []any{map[string]any{"name": "orchestrator-model-roles", "stringValue": `{"orchestrators":["native-orch"],"executors":["native-exec"]}`}}

	experiments := map[string]any{"flags": append([]any(nil), base...)}
	InjectOrchestratorRolesIntoExperiments(experiments, cfg)
	orch, exec := decodeRoleListsForTest(t, experiments["flags"].([]any))
	if strings.Join(orch, ",") != "native-orch,byom/shared" || strings.Join(exec, ",") != "native-exec,byom/p/plain" {
		t.Fatalf("standalone experiment roles = (%v, %v), want config-planned keys", orch, exec)
	}

	aicode := map[string]any{"experimentConfig": map[string]any{"experimentFlags": append([]any(nil), base...)}}
	InjectOrchestratorRolesIntoAICodeConfig(aicode, cfg)
	flags := aicode["experimentConfig"].(map[string]any)["experimentFlags"].([]any)
	orch, exec = decodeRoleListsForTest(t, flags)
	if strings.Join(orch, ",") != "native-orch,byom/shared" || strings.Join(exec, ",") != "native-exec,byom/p/plain" {
		t.Fatalf("standalone AICode roles = (%v, %v), want config-planned keys", orch, exec)
	}
}

func containsString(values []any, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestRoleFlagsFilterUnsafeAndSlotExhaustedModels(t *testing.T) {
	t.Run("unsafe case-colliding model excluded from role flags", func(t *testing.T) {
		for _, unlock := range []bool{false, true} {
			cfg := config.DefaultConfig()
			cfg.Antigravity.UnlockOrchestrator = unlock
			cfg.Providers = []config.ProviderConfig{
				{ID: "p", Enabled: true, Models: []config.ModelConfig{{ID: "foo", Alias: "shared", Name: "Lower", Enabled: true, Roles: []string{"orchestrator", "executor"}}}},
				{ID: "P", Enabled: true, Models: []config.ModelConfig{{ID: "foo", Alias: "shared", Name: "Upper", Enabled: true, Roles: []string{"orchestrator", "executor"}}}},
			}
			flags := []any{map[string]any{
				"name":        "orchestrator-model-roles",
				"stringValue": `{"orchestrators":["native-orch"],"executors":["native-exec"]}`,
			}}
			experiments := map[string]any{"flags": flags}
			InjectOrchestratorRolesIntoExperiments(experiments, cfg)
			orch, exec := decodeRoleListsForTest(t, experiments["flags"].([]any))
			for _, list := range [][]string{orch, exec} {
				for _, k := range list {
					if k == "byom/P/foo" {
						t.Fatalf("unlock=%t: unsafe unemitted key byom/P/foo advertised in roles: orch=%v exec=%v", unlock, orch, exec)
					}
				}
			}
			wantOrch := "native-orch,byom/shared"
			wantExec := "native-exec,byom/shared"
			if unlock {
				wantOrch = "byom/shared,native-orch"
				wantExec = "byom/shared,native-exec"
			}
			if strings.Join(orch, ",") != wantOrch || strings.Join(exec, ",") != wantExec {
				t.Fatalf("unlock=%t: roles=(%v, %v), want (%s, %s)", unlock, orch, exec, wantOrch, wantExec)
			}
		}
	})

	t.Run("slot-exhausted models excluded over HTTP", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v1internal:fetchAvailableModels":
				models := map[string]any{}
				for slot := 334; slot <= 399; slot++ {
					models[fmt.Sprintf("native-%d", slot)] = map[string]any{"model": fmt.Sprintf("MODEL_PLACEHOLDER_M%d", slot), "displayName": "Native"}
				}
				for slot := 738; slot <= 1649; slot++ {
					models[fmt.Sprintf("native-%d", slot)] = map[string]any{"model": fmt.Sprintf("MODEL_PLACEHOLDER_M%d", slot), "displayName": "Native"}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"models": models})
			case "/v1internal:listExperiments":
				_ = json.NewEncoder(w).Encode(map[string]any{"flags": []any{map[string]any{
					"name": "orchestrator-model-roles", "stringValue": `{"orchestrators":["native-orch"],"executors":["native-exec"]}`,
				}}})
			case "/v1alpha:fetchConfig":
				_ = json.NewEncoder(w).Encode(map[string]any{"experimentConfig": map[string]any{"experimentFlags": []any{map[string]any{
					"name": "orchestrator-model-roles", "stringValue": `{"orchestrators":["native-orch"],"executors":["native-exec"]}`,
				}}}})
			default:
				http.NotFound(w, r)
			}
		}))
		defer upstream.Close()

		dir := t.TempDir()
		store, err := config.NewStore(filepath.Join(dir, "config.json"))
		if err != nil {
			t.Fatalf("NewStore: %v", err)
		}
		cfg := store.Get()
		cfg.Antigravity.UnlockOrchestrator = true
		cfg.Providers = []config.ProviderConfig{{
			ID: "p", Name: "P", Enabled: true, API: "openai-compatible", BaseURL: "https://api.example.com", APIKey: config.NewSecret("test"),
			Models: []config.ModelConfig{
				{ID: "fits", Alias: "fits", Name: "Fits", Enabled: true, Roles: []string{"orchestrator", "executor"}},
				{ID: "overflow", Alias: "overflow", Name: "Overflow", Enabled: true, Roles: []string{"orchestrator", "executor"}},
			},
		}}
		if err := store.Save(cfg); err != nil {
			t.Fatalf("Save: %v", err)
		}
		srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
		srv.cloudCode.overrideURL = upstream.URL
		srv.cloudCode.aiCodeOverride = upstream.URL
		app := httptest.NewServer(srv.Handler())
		defer app.Close()

		resp, err := http.Post(app.URL+"/v1internal:fetchAvailableModels", "application/json", strings.NewReader(`{}`))
		if err != nil {
			t.Fatalf("fetchAvailableModels: %v", err)
		}
		var catalog map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&catalog); err != nil {
			t.Fatalf("decode catalog: %v", err)
		}
		resp.Body.Close()
		models := catalog["models"].(map[string]any)
		if _, ok := models["byom/fits"]; !ok {
			t.Fatal("first model should fit into M1650")
		}
		if _, ok := models["byom/overflow"]; ok {
			t.Fatal("overflow model should be omitted on slot exhaustion")
		}

		// Verify both experiments endpoints advertise only byom/fits, never byom/overflow.
		expResp, err := http.Post(app.URL+"/v1internal:listExperiments", "application/json", strings.NewReader(`{}`))
		if err != nil {
			t.Fatalf("listExperiments: %v", err)
		}
		var expDoc map[string]any
		_ = json.NewDecoder(expResp.Body).Decode(&expDoc)
		expResp.Body.Close()
		orch, exec := decodeRoleListsForTest(t, expDoc["flags"].([]any))
		if strings.Join(orch, ",") != "byom/fits,native-orch" || strings.Join(exec, ",") != "byom/fits,native-exec" {
			t.Fatalf("listExperiments advertised slot-exhausted model: orch=%v exec=%v", orch, exec)
		}

		aiResp, err := http.Get(app.URL + "/v1alpha:fetchConfig")
		if err != nil {
			t.Fatalf("fetchConfig: %v", err)
		}
		var aiDoc map[string]any
		_ = json.NewDecoder(aiResp.Body).Decode(&aiDoc)
		aiResp.Body.Close()
		expFlags := aiDoc["experimentConfig"].(map[string]any)["experimentFlags"].([]any)
		orch, exec = decodeRoleListsForTest(t, expFlags)
		if strings.Join(orch, ",") != "byom/fits,native-orch" || strings.Join(exec, ",") != "byom/fits,native-exec" {
			t.Fatalf("fetchConfig advertised slot-exhausted model: orch=%v exec=%v", orch, exec)
		}
	})
}

func TestCatalogNormalIDsNeverPercentEscaped(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers = []config.ProviderConfig{{
		ID: "openrouter", Name: "OpenRouter", Enabled: true,
		Models: []config.ModelConfig{
			{ID: "anthropic/claude-sonnet-4:free", Alias: "sonnet-free", Name: "Sonnet Free", Enabled: true},
			{
				ID: "accounts/fireworks/models/deepseek-v3.1_beta", Alias: "fw-ds", Name: "FW DS", Enabled: true, Reasoning: true,
				Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", DefaultLevel: "ultra", Efforts: []string{"ultra"}},
			},
		},
	}}
	doc := map[string]any{"models": map[string]any{}}
	InjectBYOMModelsIntoCatalog(doc, cfg)

	for _, tc := range []struct {
		key     string
		wantURL string
		wantRef string
	}{
		{"byom/sonnet-free", "gemini-api://anthropic/claude-sonnet-4:free", "openrouter/anthropic/claude-sonnet-4:free"},
		{"byom/fw-ds", "gemini-api://accounts/fireworks/models/deepseek-v3.1_beta@ultra", "openrouter/accounts/fireworks/models/deepseek-v3.1_beta"},
	} {
		entry := doc["models"].(map[string]any)[tc.key].(map[string]any)
		if entry["modelUrl"] != tc.wantURL {
			t.Fatalf("%s modelUrl = %v, want unescaped %v", tc.key, entry["modelUrl"], tc.wantURL)
		}
		if strings.Contains(tc.wantURL, "%") {
			t.Fatalf("expected no percent escaping in %q", tc.wantURL)
		}
		rawRef := strings.TrimPrefix(entry["modelUrl"].(string), "gemini-api://")
		modelRef, _ := splitModelEffortSuffix(cfg, rawRef)
		target, ok := router.ResolveExplicitModel(cfg, modelRef)
		if !ok || target.Ref != tc.wantRef {
			t.Fatalf("round-trip failed for %q -> %q: target=%+v ok=%t", tc.wantURL, modelRef, target, ok)
		}
	}
}
