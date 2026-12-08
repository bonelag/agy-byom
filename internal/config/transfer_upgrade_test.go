package config

import (
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

type transferStore interface {
	ExportRedactedConfig(string) ([]byte, error)
	ImportConfig([]byte, string) (Config, error)
}

func transferFixture(t *testing.T) (*Store, transferStore) {
	t.Helper()
	store, err := NewStore(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := store.Get()
	cfg.Server.Port = 25432
	cfg.Guardrails.MaxConcurrent = 7
	cfg.Routing.BackgroundGuard = true
	cfg.Routing.TierMap["flash"] = "p/old"
	cfg.Routing.FallbackOrder = []string{"p/old"}
	cfg.Antigravity.ExtraOrchestrators = []string{"existing"}
	cfg.Providers = []ProviderConfig{
		{ID: "p", Enabled: true, API: "openai-compatible", AuthType: "bearer", BaseURL: "https://api.example.test/v1", APIKey: NewSecret("fake-api-secret"), CustomHeaders: map[string]string{"X-Secret": "fake-header-secret"}, Models: []ModelConfig{{ID: "old", Alias: "old", Enabled: true}, {ID: "kept", Alias: "kept", Enabled: true}}},
		{ID: "other", Enabled: true, API: "openai-compatible", AuthType: "none", BaseURL: "https://other.example.test/v1", Models: []ModelConfig{{ID: "other-model", Alias: "collision", Enabled: true}}},
	}
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	transfer, ok := any(store).(transferStore)
	if !ok {
		t.Fatal("store lacks redacted config transfer support")
	}
	return store, transfer
}

func TestConfigTransferRedactsJSONAndBase64(t *testing.T) {
	store, transfer := transferFixture(t)
	cfg := store.Get()
	cfg.Antigravity.UnlockOrchestrator = true
	cfg.Server.AllowInsecureLAN = true
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"json", "base64"} {
		t.Run(format, func(t *testing.T) {
			out, err := transfer.ExportRedactedConfig(format)
			if err != nil {
				t.Fatal(err)
			}
			if format == "base64" {
				out, err = base64.StdEncoding.DecodeString(strings.TrimSpace(string(out)))
				if err != nil {
					t.Fatal(err)
				}
			}
			if strings.Contains(string(out), "fake-api-secret") || strings.Contains(string(out), "fake-header-secret") {
				t.Fatal("export leaked credential")
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(out, &fields); err != nil {
				t.Fatal(err)
			}
			for section, names := range map[string][]string{
				"server":      {"allowInsecureLan"},
				"antigravity": {"unlockOrchestrator", "extraOrchestrators"},
			} {
				var object map[string]json.RawMessage
				if err := json.Unmarshal(fields[section], &object); err != nil {
					t.Fatal(err)
				}
				for _, name := range names {
					if _, present := object[name]; present {
						t.Fatalf("export must omit restricted field %s.%s", section, name)
					}
				}
			}
			var data struct {
				Providers []struct {
					APIKey        string            `json:"apiKey"`
					CustomHeaders map[string]string `json:"customHeaders"`
				} `json:"providers"`
			}
			if err := json.Unmarshal(out, &data); err != nil {
				t.Fatal(err)
			}
			if len(data.Providers) != 2 || data.Providers[0].APIKey != "" {
				t.Fatal("API key not blank")
			}
			if value, ok := data.Providers[0].CustomHeaders["X-Secret"]; !ok || value != "" {
				t.Fatal("header key not retained with blank value")
			}
		})
	}
	if _, err := transfer.ExportRedactedConfig("invalid"); err == nil {
		t.Fatal("unknown export format accepted")
	}

	storeURL, transferURL := transferFixture(t)
	cfgURL := storeURL.Get()
	cfgURL.Providers = append(cfgURL.Providers, ProviderConfig{
		ID:        "workers-ai",
		Enabled:   true,
		API:       "openai-compatible",
		AuthType:  "bearer",
		BaseURL:   "https://api.cloudflare.com/client/v4/accounts/{accountId}/ai/v1?api_key=leak#frag",
		AccountID: "acct123",
		APIKey:    NewSecret("secret"),
	})
	if err := storeURL.Save(cfgURL); err != nil {
		t.Fatal(err)
	}
	exported, err := transferURL.ExportRedactedConfig("json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(exported), "api_key=leak") || strings.Contains(string(exported), "#frag") {
		t.Fatalf("export retained query/fragment in baseUrl: %s", exported)
	}
	if !strings.Contains(string(exported), "https://api.cloudflare.com/client/v4/accounts/{accountId}/ai/v1") {
		t.Fatalf("export altered or percent-encoded {accountId} in baseUrl: %s", exported)
	}
	if got := sanitizeExportedBaseURL("https://user:secret@example.com/v1?x=1#f"); got != "https://example.com/v1" {
		t.Fatalf("sanitizeExportedBaseURL = %q, want user/query/fragment stripped", got)
	}
}

func TestConfigTransferMergeAndReplace(t *testing.T) {
	store, transfer := transferFixture(t)
	incoming := `{"server":{"host":"127.0.0.1","port":34567},"guardrails":{"maxConcurrent":3},"providers":[{"id":"p","enabled":true,"api":"openai-compatible","auth":"bearer","baseUrl":"https://api.example.test/changed","apiKey":"","customHeaders":{"X-Secret":""},"models":[{"id":"old","alias":"updated","enabled":true},{"id":"new","alias":"collision","enabled":true}]}],"routing":{"tierMap":{"pro":"p/new"},"fallbackOrder":["p/new"],"backgroundGuard":false},"antigravity":{"extraOrchestrators":["added"]}}`
	updated, err := transfer.ImportConfig([]byte(incoming), "")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Server.Port != 25432 || updated.Guardrails.MaxConcurrent != 7 || !updated.Routing.BackgroundGuard {
		t.Fatal("merge overwrote retained settings")
	}
	if len(updated.Providers) != 2 || len(updated.Providers[0].Models) != 3 {
		t.Fatal("merge lost unrelated providers or models")
	}
	p := updated.Providers[0]
	if p.APIKey.Expose() != "fake-api-secret" || p.CustomHeaders["X-Secret"] != "fake-header-secret" {
		t.Fatal("same-origin credentials not retained")
	}
	aliases := map[string]bool{}
	for _, p := range updated.Providers {
		for _, m := range p.Models {
			if aliases[m.Alias] {
				t.Fatalf("duplicate alias %q", m.Alias)
			}
			aliases[m.Alias] = true
		}
	}
	if updated.Routing.TierMap["flash"] != "p/old" || updated.Routing.TierMap["pro"] != "p/new" || len(updated.Routing.FallbackOrder) != 2 {
		t.Fatal("routing not merged")
	}
	if len(updated.Antigravity.ExtraOrchestrators) != 1 || updated.Antigravity.ExtraOrchestrators[0] != "existing" {
		t.Fatal("import changed restricted orchestrator allowlist")
	}
	if _, err := transfer.ImportConfig([]byte(incoming), "invalid"); err == nil {
		t.Fatal("unknown mode accepted")
	}
	replacement := `{"providers":[{"id":"p","enabled":true,"api":"openai-compatible","auth":"bearer","baseUrl":"https://api.example.test/new","apiKey":"","customHeaders":{"X-Secret":""},"models":[{"id":"single","enabled":true}]}]}`
	updated, err = transfer.ImportConfig([]byte(replacement), "replace")
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Providers) != 1 || len(updated.Providers[0].Models) != 1 || updated.Providers[0].APIKey.Expose() != "fake-api-secret" {
		t.Fatal("replace did not replace or preserve same-origin secret")
	}
	reloaded, err := NewStore(store.Path())
	if err != nil || len(reloaded.Get().Providers) != 1 {
		t.Fatalf("replacement not persisted: %v", err)
	}
}

func TestConfigTransferPreservesRestrictedLocalSettings(t *testing.T) {
	for _, mode := range []string{"merge", "replace"} {
		for _, localValue := range []bool{false, true} {
			name := mode + "/local-false"
			if localValue {
				name = mode + "/local-true"
			}
			t.Run(name, func(t *testing.T) {
				store, transfer := transferFixture(t)
				cfg := store.Get()
				cfg.Server.AllowInsecureLAN = localValue
				cfg.Antigravity.UnlockOrchestrator = localValue
				cfg.Antigravity.SettingsPath = "local-cli-settings.json"
				cfg.Antigravity.IDESettingsPath = "local-ide-settings.json"
				cfg.Antigravity.HubSettingsPath = "local-hub-settings.json"
				if err := store.Save(cfg); err != nil {
					t.Fatal(err)
				}
				incoming, err := json.Marshal(map[string]any{
					"server":  map[string]any{"allowInsecureLan": !localValue},
					"routing": map[string]any{"compactionEffort": "low", "fallbackEnabled": true},
					"antigravity": map[string]any{
						"unlockOrchestrator": !localValue, "extraOrchestrators": []string{"incoming"},
						"settingsPath": "incoming-cli.json", "ideSettingsPath": "incoming-ide.json", "hubSettingsPath": "incoming-hub.json",
						"enableContextTrim": true,
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				updated, err := transfer.ImportConfig(incoming, mode)
				if err != nil {
					t.Fatal(err)
				}
				if updated.Server.AllowInsecureLAN != localValue || updated.Antigravity.UnlockOrchestrator != localValue {
					t.Fatal("import changed a restricted local boolean")
				}
				if len(updated.Antigravity.ExtraOrchestrators) != 1 || updated.Antigravity.ExtraOrchestrators[0] != "existing" {
					t.Fatal("import changed restricted orchestrator allowlist")
				}
				if updated.Antigravity.SettingsPath != "local-cli-settings.json" || updated.Antigravity.IDESettingsPath != "local-ide-settings.json" || updated.Antigravity.HubSettingsPath != "local-hub-settings.json" {
					t.Fatal("import changed local settings paths")
				}
				if updated.Routing.CompactionEffort != "low" || !updated.Routing.FallbackEnabled || !updated.Antigravity.EnableContextTrim {
					t.Fatal("import failed to transfer safe flags")
				}
			})
		}
	}
}

func TestConfigTransferRejectsOriginChangesAndLargeInput(t *testing.T) {
	store, transfer := transferFixture(t)
	for _, key := range []string{"", "[REDACTED]"} {
		incoming := `{"providers":[{"id":"p","enabled":true,"api":"openai-compatible","auth":"bearer","baseUrl":"https://changed.example.test/v1","apiKey":"` + key + `","customHeaders":{"X-Secret":""}}]}`
		if _, err := transfer.ImportConfig([]byte(incoming), "replace"); err == nil {
			t.Fatal("changed origin accepted placeholder credentials")
		}
	}
	if store.Get().Providers[0].BaseURL != "https://api.example.test/v1" {
		t.Fatal("failed import modified store")
	}
	if _, err := transfer.ImportConfig([]byte(strings.Repeat("x", (2<<20)+1)), "merge"); err == nil {
		t.Fatal("oversized input accepted")
	}
	oversized := base64.StdEncoding.EncodeToString([]byte(`{"padding":"` + strings.Repeat("x", 2<<20) + `"}`))
	if _, err := transfer.ImportConfig([]byte(oversized), "merge"); err == nil {
		t.Fatal("oversized base64 accepted")
	}
}

func TestConfigTransferPreservesPreserveReasoning(t *testing.T) {
	store, transfer := transferFixture(t)
	cfg := store.Get()
	cfg.Providers[0].Models[0].PreserveReasoning = true
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	exported, err := transfer.ExportRedactedConfig("json")
	if err != nil {
		t.Fatal(err)
	}
	imported, err := transfer.ImportConfig(exported, "replace")
	if err != nil {
		t.Fatal(err)
	}
	if !imported.Providers[0].Models[0].PreserveReasoning || imported.Providers[0].Models[1].PreserveReasoning {
		t.Fatalf("unexpected preserveReasoning after transfer: %+v", imported.Providers[0].Models)
	}
}
