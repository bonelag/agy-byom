package antigravity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHandleMCPToolStatusIncludesAntigravitySync(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/overview" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"uptimeSec": 120,
			"inFlight":  1,
			"health":    []any{map[string]any{"providerId": "demo", "state": "closed"}},
			"models":    []any{map[string]any{"ref": "demo/m1", "enabled": true}},
			"antigravity": map[string]any{
				"inSync":       true,
				"syncedKeys":   []string{"Model 1"},
				"pendingKeys":  []string{},
				"desktopHook":  map[string]any{"installed": true, "envFile": "/tmp/env.sh"},
				"hub":          map[string]any{"inSync": true, "syncedKeys": []string{"Model 1"}, "pendingKeys": []string{}},
				"ide":          map[string]any{"installed": true, "inSync": true},
				"snippet":      []any{map[string]any{"modelName": "gemini-api://...", "label": "Model 1"}},
				"settingsPath": "/tmp/settings.json",
			},
		})
	}))
	defer srv.Close()

	out, isErr := handleMCPTool(srv.Client(), srv.URL, "byom_status")
	if isErr {
		t.Fatalf("unexpected error: %s", out)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("unmarshal byom_status: %v\n%s", err, out)
	}
	agy, ok := got["antigravity"].(map[string]any)
	if !ok {
		t.Fatalf("expected antigravity sync summary in byom_status, got: %v", got)
	}
	if agy["inSync"] != true {
		t.Fatalf("expected antigravity.inSync=true, got: %v", agy)
	}
	if _, hasSnippet := agy["snippet"]; hasSnippet {
		t.Fatalf("byom_status should omit bulky snippet from antigravity summary: %v", agy)
	}
	cli, _ := agy["cli"].(map[string]any)
	hub, _ := agy["hub"].(map[string]any)
	ide, _ := agy["ide"].(map[string]any)
	if cli["inSync"] != true || hub["inSync"] != true || ide["inSync"] != true || ide["installed"] != true {
		t.Fatalf("unexpected CLI/Hub/IDE sync summary: cli=%v hub=%v ide=%v", cli, hub, ide)
	}
}

func TestHandleMCPToolStatsStaysLean(t *testing.T) {
	recent := make([]map[string]any, 60)
	for i := range recent {
		recent[i] = map[string]any{
			"id":                "req-" + string(rune('a'+i%26)),
			"timestamp":         "2026-12-05T10:00:00Z",
			"requestedModel":    "demo/model-with-a-reasonably-long-identifier",
			"providerId":        "demo-provider",
			"accountId":         "acct-123456",
			"modelId":           "model-with-a-reasonably-long-identifier",
			"modelRef":          "demo-provider/model-with-a-reasonably-long-identifier",
			"routeReason":       "direct-configured-model",
			"effort":            "high",
			"stream":            true,
			"statusCode":        200,
			"latencyMs":         420,
			"ttftMs":            120,
			"inputTokens":       12000,
			"outputTokens":      800,
			"cacheReadTokens":   9000,
			"cacheCreateTokens": 0,
			"contextWindow":     200000,
		}
	}
	hourly := make([]map[string]any, 24)
	for i := range hourly {
		hourly[i] = map[string]any{
			"key": "2026-12-05T00", "requests": 10, "errors": 0, "inputTokens": 1000, "outputTokens": 200, "cacheReadTokens": 500,
		}
	}
	daily := make([]map[string]any, 14)
	for i := range daily {
		daily[i] = map[string]any{
			"key": "2026-12-05", "requests": 50, "errors": 1, "inputTokens": 5000, "outputTokens": 1000, "cacheReadTokens": 2500,
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"summary": map[string]any{
				"totalRequests":      100,
				"totalErrors":        2,
				"avgLatencyMs":       415,
				"overallCacheHitPct": 72.5,
				"byModel": []any{map[string]any{
					"modelRef":        "demo-provider/model-with-a-reasonably-long-identifier",
					"requests":        100,
					"errors":          2,
					"avgLatencyMs":    415,
					"cacheHitRatePct": 72.5,
				}},
				"byAccount": []any{map[string]any{
					"providerId":      "demo-provider",
					"accountId":       "acct-123456",
					"requests":        100,
					"cacheHitRatePct": 72.5,
				}},
				"bySubagent": []any{map[string]any{
					"mode":         "research",
					"requests":     12,
					"errors":       0,
					"avgLatencyMs": 380,
				}},
				"hourly":         hourly,
				"daily":          daily,
				"recentRequests": recent,
			},
		})
	}))
	defer srv.Close()

	out, isErr := handleMCPTool(srv.Client(), srv.URL, "byom_stats")
	if isErr {
		t.Fatalf("unexpected error: %s", out)
	}
	if len(out) > maxMCPStatsBytes {
		t.Fatalf("byom_stats payload too large: %d bytes (limit %d)", len(out), maxMCPStatsBytes)
	}

	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("unmarshal byom_stats: %v\n%s", err, out)
	}
	for _, required := range []string{"totalRequests", "totalErrors", "avgLatencyMs", "overallCacheHitPct", "byModel", "byAccount", "bySubagent"} {
		if _, ok := got[required]; !ok {
			t.Fatalf("byom_stats dropped required key %q: %v", required, got)
		}
	}
	if reqs, ok := got["recentRequests"].([]any); ok && len(reqs) > maxMCPRecentRequests {
		t.Fatalf("expected at most %d recentRequests, got %d", maxMCPRecentRequests, len(reqs))
	}
}

func TestHandleMCPToolGatewayUnreachable(t *testing.T) {
	client := &http.Client{Timeout: 100 * time.Millisecond}
	out, isErr := handleMCPTool(client, "http://127.0.0.1:1", "byom_status")
	if !isErr || !strings.Contains(out, "agy-byom serve") {
		t.Fatalf("expected reachable error hint, got isErr=%v out=%q", isErr, out)
	}
}

func TestHandleMCPToolStatusIncludesPendingUpdate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/overview" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"uptimeSec": 120,
			"inFlight":  0,
			"health":    []any{map[string]any{"providerId": "demo", "state": "closed"}},
			"models":    []any{map[string]any{"ref": "demo/m1", "enabled": true}},
			"update": map[string]any{
				"currentVersion":  "1.4.1",
				"latestVersion":   "1.5.0",
				"updateAvailable": true,
				"releaseUrl":      "https://example.test/releases/v1.5.0",
				"checkedAt":       "2026-12-07T00:00:00Z",
			},
		})
	}))
	defer srv.Close()

	out, isErr := handleMCPTool(srv.Client(), srv.URL, "byom_status")
	if isErr {
		t.Fatalf("unexpected error: %s", out)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("unmarshal byom_status: %v\n%s", err, out)
	}
	upd, ok := got["update"].(map[string]any)
	if !ok {
		t.Fatalf("expected an update summary in byom_status, got: %v", got)
	}
	if upd["updateAvailable"] != true {
		t.Fatalf("expected update.updateAvailable=true, got: %v", upd)
	}
	if upd["currentVersion"] != "1.4.1" || upd["latestVersion"] != "1.5.0" {
		t.Fatalf("unexpected update versions: %v", upd)
	}
	if upd["releaseUrl"] != "https://example.test/releases/v1.5.0" {
		t.Fatalf("unexpected update release URL: %v", upd)
	}
	if _, has := upd["checkedAt"]; has {
		t.Fatalf("byom_status should omit the checkedAt timestamp: %v", upd)
	}
}

func TestHandleMCPToolStatusOmitsUpdateWhenUpToDate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"uptimeSec": 120,
			"inFlight":  0,
			"health":    []any{map[string]any{"providerId": "demo", "state": "closed"}},
			"models":    []any{map[string]any{"ref": "demo/m1", "enabled": true}},
			"update": map[string]any{
				"currentVersion":  "1.4.1",
				"latestVersion":   "1.4.1",
				"updateAvailable": false,
			},
		})
	}))
	defer srv.Close()

	out, isErr := handleMCPTool(srv.Client(), srv.URL, "byom_status")
	if isErr {
		t.Fatalf("unexpected error: %s", out)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("unmarshal byom_status: %v\n%s", err, out)
	}
	if _, has := got["update"]; has {
		t.Fatalf("byom_status should stay lean when no update is available: %v", got)
	}
}

func TestCompactUpdateStatusIgnoresMalformedInput(t *testing.T) {
	if got := compactUpdateStatus(nil); got != nil {
		t.Fatalf("expected nil for nil input, got %v", got)
	}
	if got := compactUpdateStatus("not-an-object"); got != nil {
		t.Fatalf("expected nil for a non-object input, got %v", got)
	}
	if got := compactUpdateStatus(map[string]any{"updateAvailable": "yes"}); got != nil {
		t.Fatalf("expected nil for a non-boolean updateAvailable, got %v", got)
	}
	got := compactUpdateStatus(map[string]any{"updateAvailable": true})
	if got == nil || got["updateAvailable"] != true {
		t.Fatalf("expected an update summary, got %v", got)
	}
	if _, has := got["currentVersion"]; has {
		t.Fatalf("empty fields must be omitted: %v", got)
	}
}
