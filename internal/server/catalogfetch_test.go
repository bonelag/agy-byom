package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agy-byom/internal/config"
	"agy-byom/internal/telemetry"
)

func newCatalogFetchServer(t *testing.T, upstreamStatus int) *httptest.Server {
	t.Helper()
	return newCatalogServer(t, func(w http.ResponseWriter, r *http.Request) {
		if upstreamStatus != http.StatusOK {
			http.Error(w, "nope", upstreamStatus)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":{"gemini-4-neon-high":{"model":"MODEL_PLACEHOLDER_M1","displayName":"Gemini 4 Neon (High)"}},"groupedModels":{"gemini-4-neon":{"displayName":"Gemini 4 Neon","supportedThinkingLevels":[{"thinkingSuffix":"high","thinkingDisplayName":"High"}]}},"agentModelSorts":[{"displayName":"Recommended","groups":[{"displayName":"Models","modelIds":["gemini-4-neon-high"]}]}]}`))
	})
}

func newCatalogServer(t *testing.T, upstream http.HandlerFunc) *httptest.Server {
	t.Helper()
	mock := httptest.NewServer(upstream)
	t.Cleanup(mock.Close)

	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{
		ID: "p", Name: "P", Enabled: true, API: "openai-compatible", BaseURL: "https://api.example.test/v1",
		APIKey: config.NewSecret("sk-x"),
		Models: []config.ModelConfig{{ID: "m1", Alias: "m1", Name: "M1", Enabled: true, Inputs: []string{"text"}, ContextWindow: 100000, MaxTokens: 8000}},
	}}
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
	srv.cloudCode.overrideURL = mock.URL
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func fetchCatalog(t *testing.T, base, ua string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, base+"/v1internal:fetchAvailableModels", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer t")
	req.Header.Set("User-Agent", ua)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

type catalogFetchesDoc struct {
	GatewayStartedAt string         `json:"gatewayStartedAt"`
	Fetches          []CatalogFetch `json:"fetches"`
}

func getCatalogFetches(t *testing.T, base string) catalogFetchesDoc {
	t.Helper()
	resp, err := http.Get(base + "/api/v1/catalog/fetches")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var doc catalogFetchesDoc
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// The picker depends on the App asking the gateway for its model list. The
// gateway must remember who asked, when, whether Google answered and how many
// BYOM models it put into the answer, so `agy-byom verify` can tell a user why
// the App shows nothing.
func TestCatalogFetchesRecordSuccessfulRequest(t *testing.T) {
	ts := newCatalogFetchServer(t, http.StatusOK)
	if got := fetchCatalog(t, ts.URL, "antigravity/2.38.0 test"); got != http.StatusOK {
		t.Fatalf("fetch status %d", got)
	}
	doc := getCatalogFetches(t, ts.URL)
	if doc.GatewayStartedAt == "" {
		t.Fatal("gatewayStartedAt missing")
	}
	if len(doc.Fetches) != 1 {
		t.Fatalf("want 1 fetch, got %+v", doc.Fetches)
	}
	f := doc.Fetches[0]
	if f.UserAgent != "antigravity/2.38.0 test" || f.Status != 200 || f.InjectedModels < 1 || f.Count != 1 || f.At.IsZero() {
		t.Fatalf("unexpected record: %+v", f)
	}
	fetchCatalog(t, ts.URL, "antigravity/2.38.0 test")
	if doc := getCatalogFetches(t, ts.URL); doc.Fetches[0].Count != 2 {
		t.Fatalf("repeat request must bump the count: %+v", doc.Fetches)
	}
}

func TestCatalogFetchesRecordUpstreamFailure(t *testing.T) {
	ts := newCatalogFetchServer(t, http.StatusUnauthorized)
	fetchCatalog(t, ts.URL, "agy/1.5.31")
	doc := getCatalogFetches(t, ts.URL)
	if len(doc.Fetches) != 1 || doc.Fetches[0].Status != http.StatusUnauthorized || doc.Fetches[0].InjectedModels != 0 {
		t.Fatalf("a failed catalog fetch must be recorded with Google's status: %+v", doc.Fetches)
	}
}

func TestCatalogFetchLogIsBounded(t *testing.T) {
	var l catalogFetchLog
	for i := 0; i < 3*maxCatalogFetchClients; i++ {
		l.record("client-"+string(rune('a'+i%26))+string(rune('a'+i/26)), 200, 1, timeNowForTest(i))
	}
	got := l.list()
	if len(got) != maxCatalogFetchClients {
		t.Fatalf("want %d clients kept, got %d", maxCatalogFetchClients, len(got))
	}
	for i := 1; i < len(got); i++ {
		if got[i].At.After(got[i-1].At) {
			t.Fatalf("list must be newest first: %+v", got)
		}
	}
}

func timeNowForTest(i int) time.Time { return time.Unix(1_800_000_000+int64(i), 0) }

// A 200 that is not a JSON object is forwarded as is and recorded with nothing
// added. "null" used to panic on a write to a nil map.
func TestCatalogNonObjectResponseIsForwarded(t *testing.T) {
	for _, body := range []string{"null", "", "[]", "<html></html>"} {
		ts := newCatalogServer(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(body))
		})
		resp, err := http.Post(ts.URL+"/v1internal:fetchAvailableModels", "application/json", strings.NewReader(`{}`))
		if err != nil {
			t.Fatalf("body %q: %v", body, err)
		}
		got, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK || string(got) != body {
			t.Fatalf("body %q: status %d, got %q, err %v", body, resp.StatusCode, got, err)
		}
		if f := getCatalogFetches(t, ts.URL).Fetches; len(f) != 1 || f[0].InjectedModels != 0 {
			t.Fatalf("body %q: unexpected record %+v", body, f)
		}
	}
}
