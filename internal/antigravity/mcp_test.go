package antigravity

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestMCPServerHelperProcess(t *testing.T) {
	base := os.Getenv("AGY_BYOM_TEST_MCP_GATEWAY")
	if base == "" {
		return
	}
	if err := RunMCPServer(base); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

type mcpTestResult struct {
	Text    string
	IsError bool
}

func callMCPBatch(t *testing.T, base string, calls ...map[string]any) []mcpTestResult {
	t.Helper()
	var input bytes.Buffer
	enc := json.NewEncoder(&input)
	for i, call := range calls {
		if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": i + 1, "method": "tools/call", "params": call}); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestMCPServerHelperProcess$")
	cmd.Env = append(os.Environ(), "AGY_BYOM_TEST_MCP_GATEWAY="+base)
	cmd.Stdin = &input
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("MCP subprocess: %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(output))
	results := make([]mcpTestResult, 0, len(calls))
	for range calls {
		var response struct {
			Result struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
				IsError bool `json:"isError"`
			} `json:"result"`
		}
		if err := dec.Decode(&response); err != nil {
			t.Fatalf("MCP response %s: %v", output, err)
		}
		if len(response.Result.Content) != 1 {
			t.Fatalf("MCP content = %#v", response)
		}
		results = append(results, mcpTestResult{Text: response.Result.Content[0].Text, IsError: response.Result.IsError})
	}
	return results
}

func TestMCPModelsFiltersPaginationAndSafeFields(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"models": []any{
			map[string]any{"ref": "p/alpha-1", "alias": "alpha-1", "name": "Alpha One", "providerId": "p", "enabled": true, "inputs": []string{"text", "image"}, "supportsTools": true, "reasoning": true, "apiKey": "secret-value"},
			map[string]any{"ref": "p/alpha-2", "alias": "alpha-2", "name": "Alpha Two", "providerId": "p", "enabled": true, "inputs": []string{"text", "video"}, "supportsTools": true},
			map[string]any{"ref": "q/beta", "alias": "beta", "name": "Beta", "providerId": "q", "enabled": false, "inputs": []string{"text"}},
		}})
	}))
	defer srv.Close()
	calls := []map[string]any{
		{"name": "byom_models", "arguments": map[string]any{"provider": "p", "capability": "tools", "query": "alpha", "offset": 1, "limit": 1}},
		{"name": "byom_models", "arguments": map[string]any{"capability": "image", "limit": 1000}},
		{"name": "byom_models", "arguments": map[string]any{"capability": "video"}},
		{"name": "byom_models", "arguments": map[string]any{"capability": "reasoning"}},
	}
	results := callMCPBatch(t, srv.URL, calls...)
	for i, res := range results {
		if res.IsError {
			t.Fatalf("call %d: %s", i, res.Text)
		}
		if strings.Contains(res.Text, "secret-value") || strings.Contains(res.Text, "apiKey") {
			t.Fatalf("secret field returned: %s", res.Text)
		}
		var got struct {
			Models []map[string]any `json:"models"`
			Total  int              `json:"total"`
			Offset int              `json:"offset"`
			Limit  int              `json:"limit"`
		}
		if err := json.Unmarshal([]byte(res.Text), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Models) != 1 {
			t.Fatalf("call %d: %#v", i, got)
		}
		if i == 0 && (got.Total != 2 || got.Offset != 1 || got.Limit != 1 || got.Models[0]["ref"] != "p/alpha-2") {
			t.Fatalf("filter/page = %#v", got)
		}
		if i == 1 && (got.Limit != 100 || got.Models[0]["ref"] != "p/alpha-1") {
			t.Fatalf("image = %#v", got)
		}
		if i == 2 && got.Models[0]["ref"] != "p/alpha-2" {
			t.Fatalf("video = %#v", got)
		}
		if i == 3 && got.Models[0]["ref"] != "p/alpha-1" {
			t.Fatalf("reasoning = %#v", got)
		}
	}
	badCalls := []map[string]any{
		{"name": "byom_models", "arguments": map[string]any{"limit": 0.5}},
		{"name": "byom_models", "arguments": map[string]any{"limit": 0}},
		{"name": "byom_models", "arguments": map[string]any{"limit": -1}},
		{"name": "byom_models", "arguments": map[string]any{"offset": -1}},
		{"name": "byom_models", "arguments": map[string]any{"offset": 1.5}},
	}
	for i, res := range callMCPBatch(t, srv.URL, badCalls...) {
		if !res.IsError {
			t.Fatalf("invalid pagination call %d unexpectedly succeeded: %#v", i, res)
		}
	}
}

func TestMCPToolsListReadOnlyAndRejectsDelegate(t *testing.T) {
	var input bytes.Buffer
	enc := json.NewEncoder(&input)
	_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{"name": "byom_delegate", "arguments": map[string]any{"model": "p/m", "prompt": "hi"}}})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"models": []any{}})
	}))
	defer srv.Close()

	cmd := exec.Command(os.Args[0], "-test.run=^TestMCPServerHelperProcess$")
	cmd.Env = append(os.Environ(), "AGY_BYOM_TEST_MCP_GATEWAY="+srv.URL)
	cmd.Stdin = &input
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("MCP subprocess: %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(output))
	var listResp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := dec.Decode(&listResp); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	gotNames := make([]string, 0, len(listResp.Result.Tools))
	for _, tool := range listResp.Result.Tools {
		gotNames = append(gotNames, tool.Name)
	}
	wantNames := []string{"byom_status", "byom_stats", "byom_routes", "byom_models"}
	if strings.Join(gotNames, ",") != strings.Join(wantNames, ",") {
		t.Fatalf("tools/list = %v, want %v (ADR 0001 read-only)", gotNames, wantNames)
	}
	var callResp struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := dec.Decode(&callResp); err != nil {
		t.Fatalf("decode tools/call: %v", err)
	}
	if !callResp.Result.IsError || len(callResp.Result.Content) == 0 || !strings.Contains(callResp.Result.Content[0].Text, "unknown tool") {
		t.Fatalf("expected unknown tool error for byom_delegate, got %#v", callResp)
	}
}

type mcpRoundTripFunc func(*http.Request) (*http.Response, error)

func (f mcpRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMCPStatsBoundsMalformedSummaries(t *testing.T) {
	for _, tc := range []struct {
		name    string
		summary any
		cost    float64
	}{
		{"non-map", strings.Repeat("x", 20000), 0},
		{"huge-savings", map[string]any{"estimatedCostUsd": 1.5, "savings": strings.Repeat("x", 20000)}, 1.5},
		{"huge-other", map[string]any{"estimatedCostUsd": 2.5, "savings": map[string]any{"totalEquivUsd": 3.0}, "other": strings.Repeat("x", 20000)}, 2.5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{"summary": tc.summary})
			if err != nil {
				t.Fatal(err)
			}
			client := &http.Client{Transport: mcpRoundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
			})}
			out, isErr := handleMCPTool(client, "http://127.0.0.1:24180", "byom_stats")
			if isErr || len(out) > maxMCPStatsBytes || !json.Valid([]byte(out)) {
				t.Fatalf("invalid or oversized stats: error=%v bytes=%d", isErr, len(out))
			}
			if tc.cost != 0 {
				var got map[string]any
				if err := json.Unmarshal([]byte(out), &got); err != nil || got["estimatedCostUsd"] != tc.cost {
					t.Fatalf("cost lost: %s (%v)", out, err)
				}
			}
		})
	}
}

func TestMCPStatsKeepsEstimatedCostAndStaysBounded(t *testing.T) {
	entries := make([]map[string]any, 150)
	for i := range entries {
		entries[i] = map[string]any{"modelRef": strings.Repeat("x", 180), "requests": i, "estimatedCostUsd": 0.25}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"summary": map[string]any{"estimatedCostUsd": 1.5, "savings": map[string]any{"totalEquivUsd": 3.0}, "byModel": entries, "byProvider": entries, "byAccount": entries, "bySubagent": entries}})
	}))
	defer srv.Close()
	result := callMCPBatch(t, srv.URL, map[string]any{"name": "byom_stats", "arguments": map[string]any{}})[0]
	if result.IsError || len(result.Text) > maxMCPStatsBytes {
		t.Fatalf("stats length=%d error=%v", len(result.Text), result.IsError)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(result.Text), &got); err != nil {
		t.Fatal(err)
	}
	if got["estimatedCostUsd"] != 1.5 || got["savings"].(map[string]any)["totalEquivUsd"] != 3.0 {
		t.Fatalf("costs lost: %#v", got)
	}
}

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
