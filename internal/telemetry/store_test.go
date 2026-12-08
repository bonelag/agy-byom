package telemetry

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

func estimateFromJSON(t *testing.T, v any) float64 {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal estimated cost: %v", err)
	}
	var obj struct {
		EstimatedCost *float64 `json:"estimatedCostUsd"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		t.Fatal(err)
	}
	if obj.EstimatedCost == nil {
		t.Fatalf("missing estimatedCostUsd in %s", data)
	}
	return *obj.EstimatedCost
}

func setEventEstimate(t *testing.T, ev *RequestEvent, cost float64) {
	t.Helper()
	field := reflect.ValueOf(ev).Elem().FieldByName("EstimatedCostUSD")
	if !field.IsValid() {
		t.Fatal("RequestEvent has no estimated cost")
	}
	field.SetFloat(cost)
}

func TestEstimatedCostAggregationAndPersistence(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	for _, item := range []struct {
		provider, model, account string
		cost                     float64
		input, output, cache     int
	}{
		{"p1", "m1", "a", 0.125, 1000, 200, 500},
		{"p1", "m1", "a", 0.375, 0, 0, 0},
		{"p1", "m2", "b", 1, 0, 0, 0},
		{"p2", "m3", "", 2, 0, 0, 0},
	} {
		ev := RequestEvent{ProviderID: item.provider, ModelID: item.model, ModelRef: item.provider + "/" + item.model, AccountID: item.account, StatusCode: 200, InputTokens: item.input, OutputTokens: item.output, CacheReadTokens: item.cache}
		setEventEstimate(t, &ev, item.cost)
		s.Record(ev)
	}
	s.Flush()
	for _, store := range []*Store{s, NewStore(dir)} {
		sum := store.Summary(10)
		if got := estimateFromJSON(t, sum); got != 3.5 {
			t.Fatalf("total estimated cost = %v", got)
		}
		if math.Abs(sum.Savings.TotalEquivUSD-0.0075) > 1e-12 {
			t.Fatalf("reference equivalent changed: %v", sum.Savings.TotalEquivUSD)
		}
		models := map[string]float64{}
		for _, v := range sum.ByModel {
			models[v.ModelRef] = estimateFromJSON(t, v)
		}
		if models["p1/m1"] != 0.5 || models["p1/m2"] != 1 || models["p2/m3"] != 2 {
			t.Fatalf("model costs = %#v", models)
		}
		providers := map[string]float64{}
		for _, v := range sum.ByProvider {
			providers[v.ProviderID] = estimateFromJSON(t, v)
		}
		if providers["p1"] != 1.5 || providers["p2"] != 2 {
			t.Fatalf("provider costs = %#v", providers)
		}
		accounts := map[string]float64{}
		for _, v := range sum.ByAccount {
			accounts[v.AccountID] = estimateFromJSON(t, v)
		}
		if accounts["a"] != 0.5 || accounts["b"] != 1 {
			t.Fatalf("account costs = %#v", accounts)
		}
		if len(sum.Hourly) != 1 || estimateFromJSON(t, sum.Hourly[0]) != 3.5 || len(sum.Daily) != 1 || estimateFromJSON(t, sum.Daily[0]) != 3.5 {
			t.Fatalf("bucket costs lost: %#v %#v", sum.Hourly, sum.Daily)
		}
		if len(sum.RecentRequests) != 4 || estimateFromJSON(t, sum.RecentRequests[0]) != 2 {
			t.Fatalf("recent event cost lost: %#v", sum.RecentRequests)
		}
	}
}

func TestEstimatedCostRejectsInvalidValues(t *testing.T) {
	for _, value := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		t.Run(fmt.Sprint(value), func(t *testing.T) {
			dir := t.TempDir()
			s := NewStore(dir)
			ev := RequestEvent{ProviderID: "p", ModelID: "m", ModelRef: "p/m", AccountID: "a", StatusCode: 200}
			setEventEstimate(t, &ev, value)
			ch, unsub := s.Subscribe()
			defer unsub()
			s.Record(ev)
			if got := estimateFromJSON(t, <-ch); got != 0 {
				t.Fatalf("subscriber cost = %v", got)
			}
			s.Flush()
			for _, current := range []*Store{s, NewStore(dir)} {
				sum := current.Summary(1)
				for _, item := range []any{sum, sum.ByModel[0], sum.ByProvider[0], sum.ByAccount[0], sum.Hourly[0], sum.Daily[0], sum.RecentRequests[0]} {
					if got := estimateFromJSON(t, item); got != 0 {
						t.Fatalf("invalid cost survived: %v", got)
					}
				}
			}
		})
	}
}

func TestEstimatedCostSanitizesLoadedAndOverflowedValues(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	state := map[string]any{
		"estimatedCostUsd": -5,
		"byModel":          map[string]any{"p/m": map[string]any{"modelRef": "p/m", "providerId": "p", "estimatedCostUsd": -4}},
		"byAccount":        map[string]any{"p::a": map[string]any{"providerId": "p", "accountId": "a", "estimatedCostUsd": -3}},
		"hourly":           map[string]any{now.Format("2006-01-02T15"): map[string]any{"estimatedCostUsd": -2}},
		"daily":            map[string]any{now.Format("2006-01-02"): map[string]any{"estimatedCostUsd": -1}},
		"recent":           []any{map[string]any{"estimatedCostUsd": -6}},
	}
	data, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(dir, "metrics.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	s := NewStore(dir)
	sum := s.Summary(1)
	for _, item := range []any{sum, sum.ByModel[0], sum.ByProvider[0], sum.ByAccount[0], sum.Hourly[0], sum.Daily[0], sum.RecentRequests[0]} {
		if got := estimateFromJSON(t, item); got != 0 {
			t.Fatalf("loaded invalid cost = %v", got)
		}
	}
	s = NewStore("")
	for range 2 {
		ev := RequestEvent{ProviderID: "p", ModelID: "m", ModelRef: "p/m", AccountID: "a", StatusCode: 200}
		setEventEstimate(t, &ev, math.MaxFloat64)
		s.Record(ev)
	}
	ev2 := RequestEvent{ProviderID: "p", ModelID: "m2", ModelRef: "p/m2", AccountID: "a", StatusCode: 200}
	setEventEstimate(t, &ev2, math.MaxFloat64)
	s.Record(ev2)
	sum = s.Summary(1)
	for _, item := range []any{sum, sum.ByModel[0], sum.ByProvider[0], sum.ByAccount[0], sum.Hourly[0], sum.Daily[0]} {
		if got := estimateFromJSON(t, item); got != math.MaxFloat64 {
			t.Fatalf("overflowed cost = %v, want math.MaxFloat64 clamped", got)
		}
	}
}

func TestTelemetryAggregationAndPersistence(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	store.Record(RequestEvent{
		ID:              "req_1",
		ModelRef:        "minimax/MiniMax-M3.1-Flash",
		ProviderID:      "minimax",
		ModelID:         "MiniMax-M3.1-Flash",
		StatusCode:      200,
		LatencyMs:       420,
		TTFTMs:          110,
		InputTokens:     200,
		OutputTokens:    100,
		CacheReadTokens: 800,
	})
	store.Record(RequestEvent{
		ID:           "req_2",
		ModelRef:     "qwen/qwen4-max",
		ProviderID:   "qwen",
		ModelID:      "qwen4-max",
		StatusCode:   200,
		LatencyMs:    980,
		TTFTMs:       240,
		InputTokens:  500,
		OutputTokens: 300,
	})

	sum := store.Summary(10)
	if sum.TotalRequests != 2 || sum.TotalOutputTokens != 400 {
		t.Fatalf("unexpected totals: %+v", sum)
	}
	if sum.OverallCacheHitPct < 50.0 || sum.OverallCacheHitPct > 55.0 {
		t.Fatalf("expected ~53.3%% cache hit, got %.2f", sum.OverallCacheHitPct)
	}

	// Flush pending debounced write, reload from disk, and verify persistence
	store.Flush()
	reloaded := NewStore(dir)
	sum2 := reloaded.Summary(10)
	if sum2.TotalRequests != 2 || len(sum2.ByModel) != 2 {
		t.Fatalf("persistence reload failed: %+v", sum2)
	}
	if sum2.ByModel[0].AvgLatencyMs == 0 || sum2.ByModel[1].AvgLatencyMs == 0 {
		t.Fatalf("persisted latency averages were lost after reload: %+v", sum2.ByModel)
	}
	if sum2.Savings.TotalEquivUSD <= 0 || sum2.LatestContext == nil || sum2.LatestContext.PromptTokens != 500 {
		t.Fatalf("expected savings and latestContext snapshot: savings=%+v ctx=%+v", sum2.Savings, sum2.LatestContext)
	}
}

func TestTelemetryConcurrentSubscribeUnsubscribe(t *testing.T) {
	store := NewStore("")
	var wg sync.WaitGroup
	for w := 0; w < 6; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				store.Record(RequestEvent{ID: "req", ProviderID: "p", ModelID: "m", StatusCode: 200})
			}
		}(w)
	}
	for s := 0; s < 6; s++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				ch, unsub := store.Subscribe()
				select {
				case <-ch:
				default:
				}
				unsub()
				unsub() // verify idempotent unsubscribe
			}
		}()
	}
	wg.Wait()
}

func TestTelemetryResetPreventsStaleFlush(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	store.Record(RequestEvent{ID: "req_1", ProviderID: "p", ModelID: "m", StatusCode: 200})
	store.Reset()
	store.Flush()

	reloaded := NewStore(dir)
	if sum := reloaded.Summary(10); sum.TotalRequests != 0 {
		t.Fatalf("expected 0 requests after Reset+Flush, got %d", sum.TotalRequests)
	}
}

func TestTelemetryByProviderAndByAccountWithLegacyBackfill(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	store.Record(RequestEvent{
		ID:              "r1",
		ProviderID:      "chatgpt-sub",
		AccountID:       "acct-a",
		ModelID:         "gpt-6-luna",
		ModelRef:        "chatgpt-sub/gpt-6-luna",
		StatusCode:      200,
		LatencyMs:       500,
		TTFTMs:          120,
		InputTokens:     1000,
		OutputTokens:    400,
		CacheReadTokens: 3000,
	})
	store.Record(RequestEvent{
		ID:           "r2",
		ProviderID:   "chatgpt-sub",
		AccountID:    "acct-b",
		ModelID:      "gpt-5.6-terra",
		ModelRef:     "chatgpt-sub/gpt-5.6-terra",
		StatusCode:   429,
		LatencyMs:    200,
		Error:        "rate limited",
		InputTokens:  100,
		OutputTokens: 0,
	})
	store.Record(RequestEvent{
		ID:           "r3",
		ProviderID:   "minimax",
		ModelID:      "MiniMax-M3.1-Flash",
		ModelRef:     "minimax/MiniMax-M3.1-Flash",
		StatusCode:   200,
		LatencyMs:    300,
		InputTokens:  250,
		OutputTokens: 150,
	})
	store.Flush()

	reloaded := NewStore(dir)
	sum := reloaded.Summary(10)
	if len(sum.ByProvider) != 2 {
		t.Fatalf("expected 2 providers, got %+v", sum.ByProvider)
	}
	if sum.ByProvider[0].ProviderID != "chatgpt-sub" || sum.ByProvider[0].Requests != 2 || sum.ByProvider[0].Errors != 1 || sum.ByProvider[0].ModelCount != 2 {
		t.Fatalf("unexpected chatgpt-sub provider stats: %+v", sum.ByProvider[0])
	}
	if len(sum.ByAccount) != 2 {
		t.Fatalf("expected 2 accounts, got %+v", sum.ByAccount)
	}
	acctMap := map[string]AccountStats{}
	for _, a := range sum.ByAccount {
		acctMap[a.AccountID] = a
	}
	if acctMap["acct-a"].Requests != 1 || acctMap["acct-a"].CacheReadTokens != 3000 || acctMap["acct-a"].CacheHitRatePct < 74.9 {
		t.Fatalf("unexpected acct-a stats: %+v", acctMap["acct-a"])
	}
	if acctMap["acct-b"].Errors != 1 {
		t.Fatalf("unexpected acct-b stats: %+v", acctMap["acct-b"])
	}

	// Simulate legacy metrics.json without byAccount field → must backfill from recent
	legacyDir := t.TempDir()
	legacy := NewStore(legacyDir)
	legacy.Record(RequestEvent{
		ID:           "leg1",
		ProviderID:   "chatgpt-sub",
		AccountID:    "acct-legacy",
		ModelID:      "gpt-6-luna",
		ModelRef:     "chatgpt-sub/gpt-6-luna",
		StatusCode:   200,
		LatencyMs:    400,
		InputTokens:  500,
		OutputTokens: 200,
	})
	legacy.mu.Lock()
	legacy.state.ByAccount = nil
	legacy.dirty = true
	legacy.mu.Unlock()
	legacy.Flush()

	upgraded := NewStore(legacyDir)
	sumLegacy := upgraded.Summary(10)
	if len(sumLegacy.ByAccount) != 1 || sumLegacy.ByAccount[0].AccountID != "acct-legacy" || sumLegacy.ByAccount[0].InputTokens != 500 {
		t.Fatalf("expected legacy recent backfill for byAccount, got %+v", sumLegacy.ByAccount)
	}
}

func TestTelemetryBySubagentPersistenceAndReset(t *testing.T) {
	type modeStats struct {
		Mode          string `json:"mode"`
		Requests      int64  `json:"requests"`
		Errors        int64  `json:"errors"`
		AvgLatencyMs  int64  `json:"avgLatencyMs"`
		LastModelRef  string `json:"lastModelRef"`
		LastEffort    string `json:"lastEffort"`
		LastRequestAt string `json:"lastRequestAt"`
	}
	type summary struct {
		BySubagent []modeStats `json:"bySubagent"`
	}
	decode := func(t *testing.T, store *Store) summary {
		t.Helper()
		data, err := json.Marshal(store.Summary(10))
		if err != nil {
			t.Fatalf("marshal telemetry summary: %v", err)
		}
		var got summary
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatalf("decode telemetry summary: %v", err)
		}
		return got
	}
	record := func(t *testing.T, store *Store, id, mode, modelRef, effort string, status int, latency int64) {
		t.Helper()
		data, err := json.Marshal(map[string]any{
			"id": id, "subagentMode": mode, "modelRef": modelRef, "providerId": "p",
			"modelId": modelRef, "effort": effort, "statusCode": status, "latencyMs": latency,
		})
		if err != nil {
			t.Fatalf("marshal request event: %v", err)
		}
		var event RequestEvent
		if err := json.Unmarshal(data, &event); err != nil {
			t.Fatalf("decode request event: %v", err)
		}
		store.Record(event)
	}
	assertBrowser := func(t *testing.T, store *Store) {
		t.Helper()
		got := decode(t, store)
		for _, mode := range got.BySubagent {
			if mode.Mode == "browser" {
				if mode.Requests != 2 || mode.Errors != 1 || mode.AvgLatencyMs != 200 ||
					mode.LastModelRef != "p/browser-v2" || mode.LastEffort != "max" || mode.LastRequestAt == "" {
					t.Fatalf("unexpected browser stats: %+v", mode)
				}
				return
			}
		}
		t.Fatalf("browser mode stats missing from %+v", got.BySubagent)
	}

	dir := t.TempDir()
	store := NewStore(dir)
	record(t, store, "b1", "browser", "p/browser-v1", "high", 200, 100)
	record(t, store, "b2", "browser", "p/browser-v2", "max", 500, 300)
	record(t, store, "r1", "research", "p/research", "low", 200, 50)
	assertBrowser(t, store)
	store.Flush()
	assertBrowser(t, NewStore(dir))

	legacyDir := t.TempDir()
	legacy := NewStore(legacyDir)
	record(t, legacy, "legacy-browser", "browser", "p/legacy", "high", 200, 80)
	legacy.Flush()
	path := filepath.Join(legacyDir, "metrics.json")
	persisted, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read persisted telemetry: %v", err)
	}
	var oldState map[string]json.RawMessage
	if err := json.Unmarshal(persisted, &oldState); err != nil {
		t.Fatalf("decode persisted telemetry: %v", err)
	}
	delete(oldState, "bySubagent")
	persisted, err = json.Marshal(oldState)
	if err != nil {
		t.Fatalf("marshal legacy telemetry: %v", err)
	}
	if err := os.WriteFile(path, persisted, 0o600); err != nil {
		t.Fatalf("write legacy telemetry: %v", err)
	}
	assertLegacy := decode(t, NewStore(legacyDir))
	if len(assertLegacy.BySubagent) != 1 || assertLegacy.BySubagent[0].Mode != "browser" || assertLegacy.BySubagent[0].Requests != 1 {
		t.Fatalf("legacy recent events were not backfilled: %+v", assertLegacy.BySubagent)
	}

	store.Reset()
	if got := decode(t, store); len(got.BySubagent) != 0 {
		t.Fatalf("Reset retained subagent stats: %+v", got.BySubagent)
	}
}

func TestSubagentLegacyBackfillKeepsNewestAndCapsWindow(t *testing.T) {
	dir := t.TempDir()
	ts := time.Now().UTC()
	recent := make([]RequestEvent, maxRecentRequests+1)
	for i := range recent {
		recent[i] = RequestEvent{Timestamp: ts, SubagentMode: "browser", ModelRef: "p/older", Effort: "low"}
	}
	recent[0].ModelRef = "p/newest"
	recent[0].Effort = "max"
	data, err := json.Marshal(persistedState{Recent: recent})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "metrics.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	got := NewStore(dir).Summary(1).BySubagent
	if len(got) != 1 || got[0].Requests != maxRecentRequests || got[0].LastModelRef != "p/newest" || got[0].LastEffort != "max" {
		t.Fatalf("legacy backfill = %+v", got)
	}
}

func TestCacheUnknownSurvivesAggregation(t *testing.T) {
	s := NewStore(t.TempDir())
	s.Record(RequestEvent{ProviderID: "kiro", ModelID: "auto", ModelRef: "kiro/auto", StatusCode: 200,
		InputTokens: 1200, OutputTokens: 10, CacheUnknown: true})
	sum := s.Summary(10)
	if len(sum.ByModel) != 1 || !sum.ByModel[0].CacheUnknown {
		t.Fatalf("model = %+v", sum.ByModel)
	}
	if len(sum.ByProvider) != 1 || !sum.ByProvider[0].CacheUnknown {
		t.Fatalf("provider = %+v", sum.ByProvider)
	}
}

func TestBackgroundGuardDoesNotPolluteBySubagent(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	t1 := time.Now().UTC().Add(-time.Minute)
	t2 := time.Now().UTC()

	s.Record(RequestEvent{
		ID:           "req_real",
		Timestamp:    t1,
		ProviderID:   "qwen",
		ModelID:      "qwen4-max",
		ModelRef:     "qwen/qwen4-max",
		RouteReason:  "subagent:research",
		SubagentMode: "research",
		Effort:       "max",
		StatusCode:   200,
		LatencyMs:    300,
	})
	s.Record(RequestEvent{
		ID:           "req_bg",
		Timestamp:    t2,
		ProviderID:   "minimax",
		ModelID:      "MiniMax-M3.1-Flash",
		ModelRef:     "minimax/MiniMax-M3.1-Flash",
		RouteReason:  "background-guard",
		SubagentMode: "research",
		Effort:       "minimal",
		StatusCode:   200,
		LatencyMs:    50,
	})

	sum := s.Summary(10)
	if len(sum.RecentRequests) != 2 || sum.RecentRequests[0].RouteReason != "background-guard" || sum.RecentRequests[0].SubagentMode != "research" {
		t.Fatalf("RecentRequests lost background-guard activity metadata: %+v", sum.RecentRequests)
	}
	if len(sum.BySubagent) != 1 {
		t.Fatalf("expected 1 BySubagent entry, got %+v", sum.BySubagent)
	}
	got := sum.BySubagent[0]
	if got.Mode != "research" || got.Requests != 1 || got.LastModelRef != "qwen/qwen4-max" || got.LastEffort != "max" {
		t.Fatalf("background-guard polluted BySubagent: %+v", got)
	}

	// Verify legacy backfill from recent events also skips background-guard.
	s.Flush()
	path := filepath.Join(dir, "metrics.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read metrics.json: %v", err)
	}
	var st map[string]json.RawMessage
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("decode metrics.json: %v", err)
	}
	delete(st, "bySubagent")
	rewritten, err := json.Marshal(st)
	if err != nil {
		t.Fatalf("marshal metrics.json: %v", err)
	}
	if err := os.WriteFile(path, rewritten, 0o600); err != nil {
		t.Fatalf("write metrics.json: %v", err)
	}
	reloaded := NewStore(dir).Summary(10)
	if len(reloaded.BySubagent) != 1 || reloaded.BySubagent[0].Requests != 1 || reloaded.BySubagent[0].LastModelRef != "qwen/qwen4-max" {
		t.Fatalf("legacy backfill polluted BySubagent with background-guard: %+v", reloaded.BySubagent)
	}
}
