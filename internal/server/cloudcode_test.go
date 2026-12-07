package server

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/telemetry"
)

func TestCloudCodeFetchAvailableModelsInjection(t *testing.T) {
	// Mock Google Cloud Code upstream returning native Gemini models
	mockCC := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1internal:fetchAvailableModels" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-oauth-token" {
			http.Error(w, "missing oauth", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"models": {
				"gemini-4-neon-high": {"model": "MODEL_PLACEHOLDER_M1", "displayName": "Gemini 4 Neon (High)"}
			},
			"groupedModels": {
				"gemini-4-neon": {"displayName": "Gemini 4 Neon", "supportedThinkingLevels": [{"thinkingSuffix": "high", "thinkingDisplayName": "High"}]}
			},
			"agentModelSorts": [
				{"displayName": "Recommended", "groups": [{"displayName": "Models", "modelIds": ["gemini-4-neon-high"]}]}
			]
		}`))
	}))
	defer mockCC.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{
		{
			ID:      "minimax",
			Name:    "Minimax",
			Enabled: true,
			API:     "anthropic-messages",
			BaseURL: "https://api.minimax.example.com",
			APIKey:  config.NewSecret("sk-mm"),
			Models: []config.ModelConfig{{
				ID:            "MiniMax-M3.1-Flash",
				Alias:         "minimax-m3.1-flash",
				Name:          "MiniMax M3.1 Flash",
				Enabled:       true,
				Reasoning:     true,
				Inputs:        []string{"text"},
				ContextWindow: 1000000,
				MaxTokens:     512000,
				Thinking:      config.ThinkingConfig{Mode: "anthropic-adaptive", Efforts: []string{"low", "medium", "high"}, DefaultLevel: "high"},
			}},
		},
		{
			ID:      "qwen",
			Name:    "Qwen",
			Enabled: true,
			API:     "anthropic-messages",
			BaseURL: "https://api.qwen.example.com",
			APIKey:  config.NewSecret("sk-qw"),
			Models: []config.ModelConfig{{
				ID:            "qwen4-max",
				Alias:         "qwen4-max",
				Name:          "Qwen 4 Max",
				Enabled:       true,
				Reasoning:     true,
				Inputs:        []string{"text", "image", "video"},
				ContextWindow: 1000000,
				MaxTokens:     393216,
				Thinking:      config.ThinkingConfig{Mode: "anthropic-adaptive", Efforts: []string{"low", "high", "xhigh"}, DefaultLevel: "high"},
			}},
		},
	}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	srv.cloudCode.overrideURL = mockCC.URL
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1internal:fetchAvailableModels", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer test-oauth-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var doc map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatalf("decode: %v", err)
	}

	models := doc["models"].(map[string]any)
	// Native Gemini model must remain intact
	if _, ok := models["gemini-4-neon-high"]; !ok {
		t.Fatalf("native Gemini model was lost")
	}
	// Real models injected cleanly with @effort suffix (no byom/fast or byom/pro!)
	mm, ok := models["byom/minimax-m3.1-flash-high"].(map[string]any)
	if !ok || mm["modelUrl"] != "gemini-api://MiniMax-M3.1-Flash@high" {
		t.Fatalf("expected MiniMax-M3.1-Flash@high injected cleanly, got: %+v", models)
	}
	qw, ok := models["byom/qwen4-max-high"].(map[string]any)
	if !ok || qw["modelUrl"] != "gemini-api://qwen4-max@high" {
		t.Fatalf("expected qwen4-max@high injected cleanly, got: %+v", models)
	}
	if _, hasFast := models["byom/fast"]; hasFast {
		t.Fatalf("unexpected byom/fast alias present")
	}

	grouped := doc["groupedModels"].(map[string]any)
	mmGroup, ok := grouped["byom/minimax-m3.1-flash"].(map[string]any)
	if !ok || mmGroup["defaultThinkingSuffix"] != "high" {
		t.Fatalf("expected groupedModels entry for MiniMax with defaultThinkingSuffix=high, got %+v", mmGroup)
	}
	qwGroup, ok := grouped["byom/qwen4-max"].(map[string]any)
	if !ok || qwGroup["defaultThinkingSuffix"] != "high" {
		t.Fatalf("expected groupedModels entry for Qwen with defaultThinkingSuffix=high, got %+v", qwGroup)
	}
}

func TestCloudCodeListExperimentsInjectsBYOMExecutors(t *testing.T) {
	mockCC := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1internal:listExperiments" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"experimentIds": [123],
			"flags": [
				{"name": "some-other-flag", "boolValue": true},
				{"name": "orchestrator-model-roles", "stringValue": "{\"orchestrators\":[\"gemini-4-neon\"],\"executors\":[\"gemini-4-hydrogen\",\"claude-sonnet-5-5\"]}"}
			]
		}`))
	}))
	defer mockCC.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{
		ID:      "qwen",
		Name:    "Qwen",
		Enabled: true,
		API:     "anthropic-messages",
		BaseURL: "https://api.qwen.example.com",
		APIKey:  config.NewSecret("sk-qw"),
		Models: []config.ModelConfig{{
			ID: "qwen4-max", Alias: "qwen4-max", Name: "Qwen 4 Max", Enabled: true,
		}},
	}}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	srv.cloudCode.overrideURL = mockCC.URL
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Post(ts.URL+"/v1internal:listExperiments", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()

	var doc struct {
		Flags []struct {
			Name        string `json:"name"`
			StringValue string `json:"stringValue"`
		} `json:"flags"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	var rolesRaw string
	for _, f := range doc.Flags {
		if f.Name == "orchestrator-model-roles" {
			rolesRaw = f.StringValue
		}
	}
	if rolesRaw == "" {
		t.Fatalf("missing orchestrator-model-roles flag in %+v", doc.Flags)
	}
	var roles struct {
		Orchestrators []string `json:"orchestrators"`
		Executors     []string `json:"executors"`
	}
	if err := json.Unmarshal([]byte(rolesRaw), &roles); err != nil {
		t.Fatalf("unmarshal roles: %v", err)
	}
	wantOrch := []string{"gemini-4-neon", "byom/qwen4-max"}
	if strings.Join(roles.Orchestrators, ",") != strings.Join(wantOrch, ",") {
		t.Fatalf("expected orchestrators %v, got %v", wantOrch, roles.Orchestrators)
	}
	wantExec := []string{"gemini-4-hydrogen", "claude-sonnet-5-5", "byom/qwen4-max"}
	if strings.Join(roles.Executors, ",") != strings.Join(wantExec, ",") {
		t.Fatalf("expected executors %v, got %v", wantExec, roles.Executors)
	}
}

func TestAICodeFetchConfigInjectsBYOMExecutors(t *testing.T) {
	mockAI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1alpha:fetchConfig" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"experimentConfig": {
				"enabledExperimentIds": [42],
				"experimentFlags": [
					{"name": "orchestrator-model-roles", "stringValue": "{\"orchestrators\":[\"gemini-4-neon\"],\"executors\":[\"gemini-4-hydrogen\"]}"}
				]
			}
		}`))
	}))
	defer mockAI.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{
		ID:      "minimax",
		Name:    "Minimax",
		Enabled: true,
		API:     "anthropic-messages",
		BaseURL: "https://api.minimax.example.com",
		APIKey:  config.NewSecret("sk-mm"),
		Models: []config.ModelConfig{{
			ID: "MiniMax-M3.1-Flash", Alias: "minimax-m3.1-flash", Name: "MiniMax M3.1 Flash", Enabled: true,
		}},
	}}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	srv.cloudCode.aiCodeOverride = mockAI.URL
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/v1alpha:fetchConfig")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var doc struct {
		ExperimentConfig struct {
			ExperimentFlags []struct {
				Name        string `json:"name"`
				StringValue string `json:"stringValue"`
			} `json:"experimentFlags"`
		} `json:"experimentConfig"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(doc.ExperimentConfig.ExperimentFlags) != 1 {
		t.Fatalf("expected 1 flag, got %+v", doc.ExperimentConfig.ExperimentFlags)
	}
	var roles struct {
		Orchestrators []string `json:"orchestrators"`
		Executors     []string `json:"executors"`
	}
	if err := json.Unmarshal([]byte(doc.ExperimentConfig.ExperimentFlags[0].StringValue), &roles); err != nil {
		t.Fatalf("unmarshal roles: %v", err)
	}
	wantOrch := "gemini-4-neon,byom/minimax-m3.1-flash"
	if strings.Join(roles.Orchestrators, ",") != wantOrch {
		t.Fatalf("expected orchestrators %s, got %v", wantOrch, roles.Orchestrators)
	}
	want := "gemini-4-hydrogen,byom/minimax-m3.1-flash"
	if strings.Join(roles.Executors, ",") != want {
		t.Fatalf("expected executors %s, got %v", want, roles.Executors)
	}
}

func TestSanitizeCloudCodeRequestBody(t *testing.T) {
	synthetic := "YWd5LW9wZW5haS1yZWFzb25pbmctdjE6ZXhhbXBsZQ==" // agy-openai-reasoning-v1:example
	anthropic := "YWd5LWFudGhyb3BpYy1zaWctdjE6c2ln"             // agy-anthropic-sig-v1:sig
	tests := []struct {
		name string
		body string
		want map[string]any
	}{
		{
			name: "cloud code function call signature replaced",
			body: `{"request":{"contents":[{"role":"model","parts":[{"functionCall":{"name":"run","args":{}},"thoughtSignature":"` + synthetic + `"}]}]}}`,
			want: map[string]any{"request": map[string]any{"contents": []any{map[string]any{"role": "model", "parts": []any{map[string]any{"functionCall": map[string]any{"name": "run", "args": map[string]any{}}, "thoughtSignature": "c2tpcF90aG91Z2h0X3NpZ25hdHVyZV92YWxpZGF0b3I="}}}}}},
		},
		{
			name: "thought signature removed and thought preserved",
			body: `{"messages":[{"content":[{"type":"thinking","thinking":"ponder","thought_signature":"` + anthropic + `"},{"type":"text","text":"hello","thought_signature":"` + synthetic + `"}]}]}`,
			want: map[string]any{"messages": []any{map[string]any{"content": []any{map[string]any{"type": "thinking", "thinking": "ponder"}, map[string]any{"type": "text", "text": "hello"}}}}},
		},
		{
			name: "snake case function call",
			body: `{"request":{"contents":[{"parts":[{"function_call":{"name":"run"},"thought_signature":"` + synthetic + `"}]}]}}`,
			want: map[string]any{"request": map[string]any{"contents": []any{map[string]any{"parts": []any{map[string]any{"function_call": map[string]any{"name": "run"}, "thought_signature": "c2tpcF90aG91Z2h0X3NpZ25hdHVyZV92YWxpZGF0b3I="}}}}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, stripped, modified := sanitizeCloudCodeRequestBody([]byte(tt.body), "")
			if stripped || !modified {
				t.Fatalf("want modified without stripping encoding; got stripped=%v modified=%v", stripped, modified)
			}
			var got map[string]any
			if err := json.Unmarshal(out, &got); err != nil {
				t.Fatalf("unmarshal output: %v", err)
			}
			wantBytes, _ := json.Marshal(tt.want)
			gotBytes, _ := json.Marshal(got)
			if string(gotBytes) != string(wantBytes) {
				t.Fatalf("sanitized JSON mismatch\n got: %s\nwant: %s", gotBytes, wantBytes)
			}
		})
	}
}

func TestSanitizeCloudCodeRequestBodyPreservesNativeSignatureAndFastPath(t *testing.T) {
	raw := []byte(` { "parts" : [{"thoughtSignature":"native-google-signature"}] } `)
	out, stripped, modified := sanitizeCloudCodeRequestBody(raw, "")
	if stripped || modified || string(out) != string(raw) {
		t.Fatalf("native or unchanged body should be forwarded byte-for-byte: stripped=%v modified=%v out=%q", stripped, modified, out)
	}
	plain := []byte(`{"prompt":"no signature"}`)
	out, stripped, modified = sanitizeCloudCodeRequestBody(plain, "")
	if stripped || modified || string(out) != string(plain) {
		t.Fatalf("signature-free fast path changed body: stripped=%v modified=%v out=%q", stripped, modified, out)
	}
}

func TestCloudCodeGzipGenerationRequestSanitizedAndEncodingRemoved(t *testing.T) {
	const synthetic = "YWd5LW9wZW5haS1yZWFzb25pbmctdjE6ZXhhbXBsZQ=="
	var upstreamBody []byte
	var gotEncoding string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamBody, _ = io.ReadAll(r.Body)
		gotEncoding = r.Header.Get("Content-Encoding")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer upstream.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	srv.cloudCode.overrideURL = upstream.URL
	plain := []byte(`{"request":{"contents":[{"parts":[{"functionCall":{"name":"run"},"thoughtSignature":"` + synthetic + `"}]}]}}`)
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	if _, err := gz.Write(plain); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/v1internal:generateContent", bytes.NewReader(compressed.Bytes()))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected upstream 200, got %d", resp.StatusCode)
	}
	if gotEncoding != "" {
		t.Fatalf("upstream Content-Encoding should be removed, got %q", gotEncoding)
	}
	if bytes.Contains(upstreamBody, []byte(synthetic)) || !bytes.Contains(upstreamBody, []byte("c2tpcF90aG91Z2h0X3NpZ25hdHVyZV92YWxpZGF0b3I=")) {
		t.Fatalf("upstream body wasn't sanitized: %s", upstreamBody)
	}
}

func TestUnlockOrchestratorPlaceholderInjection(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers = []config.ProviderConfig{{
		ID:      "qwen",
		Name:    "Qwen",
		Enabled: true,
		API:     "openai-compatible",
		BaseURL: "https://api.qwen.example.com",
		APIKey:  config.NewSecret("sk-qw"),
		Models: []config.ModelConfig{{
			ID:            "qwen4-max",
			Alias:         "qwen4-max",
			Name:          "Qwen 4 Max",
			Enabled:       true,
			Reasoning:     true,
			Inputs:        []string{"text"},
			ContextWindow: 1000000,
			MaxTokens:     393216,
			Roles:         []string{"orchestrator", "executor"},
			Thinking:      config.ThinkingConfig{Mode: "enabled", Efforts: []string{"low", "medium", "high"}, DefaultLevel: "medium"},
		}},
	}}

	newDoc := func() map[string]any {
		return map[string]any{
			"models": map[string]any{
				"gemini-4-hydrogen-high": map[string]any{"model": "MODEL_PLACEHOLDER_M1", "displayName": "Gemini 4 Hydrogen"},
			},
			"groupedModels": map[string]any{},
		}
	}
	rolesFlag := func() []any {
		return []any{map[string]any{"name": "orchestrator-model-roles", "stringValue": `{"orchestrators":["gemini-4-neon"],"executors":["gemini-4-hydrogen"]}`}}
	}
	decodeRoles := func(t *testing.T, flags []any) (orch, exec string) {
		t.Helper()
		var roles struct {
			Orchestrators []string `json:"orchestrators"`
			Executors     []string `json:"executors"`
		}
		raw, _ := flags[0].(map[string]any)["stringValue"].(string)
		if err := json.Unmarshal([]byte(raw), &roles); err != nil {
			t.Fatalf("unmarshal roles: %v", err)
		}
		return strings.Join(roles.Orchestrators, ","), strings.Join(roles.Executors, ",")
	}

	// Off (default): no placeholder; BYOM appended after native role keys.
	cfg.Antigravity.UnlockOrchestrator = false
	doc := newDoc()
	InjectBYOMModelsIntoCatalog(doc, cfg)
	if _, ok := doc["models"].(map[string]any)["gemini-pro-orchestrator"]; ok {
		t.Fatalf("placeholder injected while unlock disabled")
	}
	orch, exec := decodeRoles(t, injectOrchestratorRolesFlagList(rolesFlag(), cfg))
	if orch != "gemini-4-neon,byom/qwen4-max" || exec != "gemini-4-hydrogen,byom/qwen4-max" {
		t.Fatalf("expected native-first roles when disabled, got orch=%s exec=%s", orch, exec)
	}

	// On: enabled placeholder backed by the BYOM model; its advertised capabilities
	// must match the backing model, not hard-coded native-model defaults.
	cfg.Antigravity.UnlockOrchestrator = true
	cfg.Routing.MultimodalAutoRoute = false
	doc = newDoc()
	InjectBYOMModelsIntoCatalog(doc, cfg)
	ph, ok := doc["models"].(map[string]any)["gemini-pro-orchestrator"].(map[string]any)
	if !ok {
		t.Fatalf("placeholder missing while unlock enabled")
	}
	if ph["modelUrl"] != "gemini-api://qwen4-max@medium" {
		t.Fatalf("placeholder modelUrl = %v", ph["modelUrl"])
	}
	if ph["thinkingLevel"] != 2 {
		t.Fatalf("placeholder thinkingLevel = %v, want medium (2)", ph["thinkingLevel"])
	}
	if ph["supportsThinking"] != true || ph["supportsThoughtCirculation"] != true {
		t.Fatalf("reasoning model capabilities not reflected in placeholder: %+v", ph)
	}
	if ph["supportsImages"] != false || ph["supportsVideo"] != false {
		t.Fatalf("text-only model should not advertise media support without auto-route: %+v", ph)
	}
	mimeTypes, ok := ph["supportedMimeTypes"].(map[string]bool)
	if !ok || len(mimeTypes) != 1 || !mimeTypes["text/plain"] {
		t.Fatalf("text-only model MIME types = %#v", ph["supportedMimeTypes"])
	}
	if _, disabled := ph["disabled"]; disabled {
		t.Fatalf("placeholder must be enabled")
	}
	orch, exec = decodeRoles(t, injectOrchestratorRolesFlagList(rolesFlag(), cfg))
	if orch != "byom/qwen4-max,gemini-4-neon" || exec != "byom/qwen4-max,gemini-4-hydrogen" {
		t.Fatalf("expected BYOM-first roles when enabled, got orch=%s exec=%s", orch, exec)
	}
}

func TestExtraOrchestratorsInjectsNativeModel(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Antigravity.ExtraOrchestrators = []string{"gemini-4-hydrogen", " "}
	flags := []any{map[string]any{
		"name":        "orchestrator-model-roles",
		"stringValue": `{"orchestrators":["gemini-4-neon"],"executors":["gemini-4-hydrogen"]}`,
	}}

	out := injectOrchestratorRolesFlagList(flags, cfg)
	var roles struct {
		Orchestrators []string `json:"orchestrators"`
		Executors     []string `json:"executors"`
	}
	raw, _ := out[0].(map[string]any)["stringValue"].(string)
	if err := json.Unmarshal([]byte(raw), &roles); err != nil {
		t.Fatalf("unmarshal roles: %v", err)
	}
	if got := strings.Join(roles.Orchestrators, ","); got != "gemini-4-neon,gemini-4-hydrogen" {
		t.Fatalf("expected extra orchestrator appended even without BYOM providers, got %s", got)
	}
}

func TestCloudCodeAlwaysPrefersDailyUpstream(t *testing.T) {
	dailyCalls := 0
	mockDaily := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dailyCalls++
		if r.URL.Path == "/v1internal:someEndpoint" {
			http.Error(w, "not on daily", http.StatusNotFound)
			return
		}
		if r.URL.Path == "/v1internal:fetchAvailableModels" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":{"gemini-4-hydrogen-high":{"model":"MODEL_PLACEHOLDER_M1","displayName":"Gemini 4 Hydrogen (High)"}}}`))
			return
		}
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer mockDaily.Close()

	prodCalls := 0
	mockProd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prodCalls++
		if r.URL.Path == "/v1internal:someEndpoint" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		if r.URL.Path == "/v1internal:fetchAvailableModels" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":{"gemini-3.8-flash":{"model":"MODEL_PLACEHOLDER_M1","displayName":"Gemini 3.8 Flash"}}}`))
			return
		}
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer mockProd.Close()

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	srv.cloudCode.dailyURL = mockDaily.URL
	srv.cloudCode.prodURL = mockProd.URL
	srv.cloudCode.preferredURL = mockDaily.URL
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Trigger a 404 fallback from daily -> prod on another endpoint.
	resp1, err := http.Post(ts.URL+"/v1internal:someEndpoint", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("someEndpoint: %v", err)
	}
	resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from prod fallback, got %d", resp1.StatusCode)
	}

	// 2. Subsequent fetchAvailableModels MUST still prefer daily (modern catalog), not stick to prod.
	resp2, err := http.Post(ts.URL+"/v1internal:fetchAvailableModels", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("fetchAvailableModels: %v", err)
	}
	defer resp2.Body.Close()
	var doc map[string]any
	if err := json.NewDecoder(resp2.Body).Decode(&doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	models := doc["models"].(map[string]any)
	if _, ok := models["gemini-4-hydrogen-high"]; !ok {
		t.Fatalf("expected modern daily catalog (gemini-4-hydrogen-high), got prod/legacy: %+v (dailyCalls=%d prodCalls=%d)", models, dailyCalls, prodCalls)
	}
}

func TestGRPCUpstreamsRouteAICodeServicesToAICode(t *testing.T) {
	client := newCloudCodeClient()
	client.dailyURL = "https://daily-cloudcode.example"
	client.prodURL = "https://cloudcode.example"
	client.aiCodeOverride = "https://aicode.example"

	for _, path := range []string{
		"/google.gca.aicode.v1alpha.JetskiRemoteAgentProxyService/StreamVoice",
		"/google.gca.aicode.v1alpha.PredictionService/BidiGenerateContent",
	} {
		got := client.grpcUpstreams(path)
		if len(got) != 1 || got[0] != "https://aicode.example" {
			t.Errorf("grpcUpstreams(%q) = %v, want AICode upstream", path, got)
		}
	}

	got := client.grpcUpstreams("/google.internal.cloud.code.v1internal.VoiceService/StreamVoice")
	if len(got) != 2 || got[0] != "https://daily-cloudcode.example" || got[1] != "https://cloudcode.example" {
		t.Errorf("Cloud Code grpcUpstreams = %v, want daily then prod", got)
	}
}

func TestInjectBYOMModelsRespectsDefaultEffort(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers = []config.ProviderConfig{{
		ID:      "gemini-api",
		Name:    "Google AI Studio",
		Enabled: true,
		API:     "openai-compatible",
		BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai",
		APIKey:  config.NewSecret("sk-gem"),
		Models: []config.ModelConfig{{
			ID:        "gemini-3.8-flash",
			Alias:     "gemini-3.8-flash",
			Name:      "Gemini 3.8 Flash",
			Enabled:   true,
			Reasoning: true,
			Thinking: config.ThinkingConfig{
				Mode:         "anthropic-adaptive",
				Efforts:      []string{"low", "medium", "high"},
				DefaultLevel: "medium",
			},
		}},
	}}

	doc := map[string]any{
		"models": map[string]any{
			"gemini-4-neon-high": map[string]any{"model": "MODEL_PLACEHOLDER_M1", "displayName": "Gemini 4 Neon (High)"},
		},
		"groupedModels": map[string]any{
			"gemini-4-neon": map[string]any{"displayName": "Gemini 4 Neon"},
		},
		"agentModelSorts": []any{},
	}
	InjectBYOMModelsIntoCatalog(doc, cfg)

	grouped := doc["groupedModels"].(map[string]any)
	entry := grouped["byom/gemini-3.8-flash"].(map[string]any)
	if entry["defaultThinkingSuffix"] != "medium" {
		t.Fatalf("expected defaultThinkingSuffix=medium, got %v", entry["defaultThinkingSuffix"])
	}
	sorts := doc["agentModelSorts"].([]any)
	groups := sorts[0].(map[string]any)["groups"].([]any)
	ids := groups[0].(map[string]any)["modelIds"].([]any)
	if len(ids) == 0 || ids[0] != "byom/gemini-3.8-flash-medium" {
		t.Fatalf("expected medium variant first in agentModelSorts, got %+v", ids)
	}
}

func TestBuildCatalogModelEntryEmitsCheckpointerForLargeContext(t *testing.T) {
	cfg := config.DefaultConfig()
	m := config.ModelConfig{
		ID:            "agr/gpt-6.2-sol",
		Alias:         "agr-gpt-6.2-sol",
		Name:          "GPT 6.2 Sol",
		Enabled:       true,
		Reasoning:     true,
		ContextWindow: 1000000,
		MaxTokens:     32000,
	}
	entry := buildCatalogModelEntry("MODEL_PLACEHOLDER_M334", "gemini-api://agr/gpt-6.2-sol@high", m, cfg, "GPT 6.2 Sol (High)", 3)
	if got := entry["maxTokens"]; got != 1040000 {
		t.Fatalf("maxTokens = %v, want 1040000", got)
	}
	me, ok := entry["modelExperiments"].(map[string]any)
	if !ok {
		t.Fatalf("expected modelExperiments on catalog entry, got %T", entry["modelExperiments"])
	}
	exps, ok := me["experiments"].(map[string]any)
	if !ok {
		t.Fatalf("expected experiments map, got %T", me["experiments"])
	}
	ckptVal, ok := exps["CASCADE_USE_EXPERIMENT_CHECKPOINTER"].(map[string]any)
	if !ok {
		t.Fatalf("missing CASCADE_USE_EXPERIMENT_CHECKPOINTER experiment")
	}
	rawStr, _ := ckptVal["stringValue"].(string)
	var ckpt map[string]any
	if err := json.Unmarshal([]byte(rawStr), &ckpt); err != nil {
		t.Fatalf("unmarshal checkpointer JSON: %v (raw=%q)", err, rawStr)
	}
	if ckpt["max_token_limit"] != "1000000" {
		t.Fatalf("max_token_limit = %v, want 1000000", ckpt["max_token_limit"])
	}
	if ckpt["max_output_tokens"] != "32000" {
		t.Fatalf("max_output_tokens = %v, want 32000", ckpt["max_output_tokens"])
	}
	if ckpt["checkpoint_model"] != "MODEL_PLACEHOLDER_M334" {
		t.Fatalf("checkpoint_model = %v, want MODEL_PLACEHOLDER_M334", ckpt["checkpoint_model"])
	}
}

func TestUnlockOrchestratorUnifiedCatalogFeatures(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Antigravity.UnlockOrchestrator = true
	cfg.Providers = []config.ProviderConfig{
		{
			ID: "p1", Name: "P1", Enabled: true,
			Models: []config.ModelConfig{{
				ID: "shared-model", Alias: "shared-one", Name: "Shared One", Enabled: true, Reasoning: true,
				Roles:    []string{"executor"},
				Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", DefaultLevel: "ultra", Efforts: []string{"low", "max", "ultra"}},
			}},
		},
		{
			ID: "p2", Name: "P2", Enabled: true,
			Models: []config.ModelConfig{{
				ID: "shared-model", Alias: "shared-two", Name: "Shared Two", Enabled: true, Reasoning: true,
				Roles:    []string{"orchestrator"},
				Thinking: config.ThinkingConfig{Mode: "anthropic-adaptive", DefaultLevel: "", Efforts: []string{"ultra"}},
			}},
		},
	}

	doc := map[string]any{
		"models": map[string]any{
			"gemini-4-neon-high": map[string]any{"model": "MODEL_PLACEHOLDER_M1", "displayName": "Gemini 4 Neon (High)"},
		},
		"groupedModels": map[string]any{
			"gemini-4-neon": map[string]any{"displayName": "Gemini 4 Neon"},
		},
		"agentModelSorts": []any{map[string]any{
			"displayName": "Recommended",
			"groups":      []any{map[string]any{"displayName": "Models", "modelIds": []any{"gemini-4-neon-high"}}},
		}},
	}

	InjectBYOMModelsIntoCatalog(doc, cfg)
	models := doc["models"].(map[string]any)
	grouped := doc["groupedModels"].(map[string]any)

	// Extended efforts (max, ultra) must be present for UnlockOrchestrator: true.
	if _, ok := models["byom/shared-one-max"]; !ok {
		t.Fatalf("expected max effort variant with UnlockOrchestrator=true, got %+v", models)
	}
	if _, ok := models["byom/shared-one-ultra"]; !ok {
		t.Fatalf("expected ultra effort variant with UnlockOrchestrator=true, got %+v", models)
	}
	grp, ok := grouped["byom/shared-one"].(map[string]any)
	if !ok || grp["defaultThinkingSuffix"] != "ultra" {
		t.Fatalf("expected grouped entry with defaultThinkingSuffix=ultra, got %+v", grouped["byom/shared-one"])
	}

	// Duplicate ID in p2 uses provider-qualified wire URL; single-effort ultra gets @ultra.
	p2Entry, ok := models["byom/shared-two"].(map[string]any)
	if !ok || p2Entry["modelUrl"] != "gemini-api://p2/shared-model@ultra" {
		t.Fatalf("expected provider-qualified @ultra URL for duplicate ID, got %+v", models["byom/shared-two"])
	}

	// Placeholder backs the first orchestrator-role model (p2/shared-model) with its @ultra URL.
	ph, ok := models["gemini-pro-orchestrator"].(map[string]any)
	if !ok || ph["modelUrl"] != "gemini-api://p2/shared-model@ultra" || ph["thinkingLevel"] != 4 {
		t.Fatalf("unexpected gemini-pro-orchestrator placeholder: %+v", models["gemini-pro-orchestrator"])
	}

	// Clean reinjection when UnlockOrchestrator is disabled removes BYOM-owned placeholder.
	cfg.Antigravity.UnlockOrchestrator = false
	InjectBYOMModelsIntoCatalog(doc, cfg)
	if _, exists := models["gemini-pro-orchestrator"]; exists {
		t.Fatalf("BYOM-owned gemini-pro-orchestrator survived UnlockOrchestrator=false reinjection")
	}
	sorts := doc["agentModelSorts"].([]any)[0].(map[string]any)["groups"].([]any)[0].(map[string]any)["modelIds"].([]any)
	for _, id := range sorts {
		if id == "gemini-pro-orchestrator" {
			t.Fatalf("gemini-pro-orchestrator survived in agentModelSorts: %v", sorts)
		}
	}
}
