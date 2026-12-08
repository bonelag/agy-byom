package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/telemetry"
)

func TestConfigTransferEndpoints(t *testing.T) {
	store, err := config.NewStore(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := store.Get()
	cfg.Providers = []config.ProviderConfig{{ID: "p", Enabled: true, API: "openai-compatible", AuthType: "bearer", BaseURL: "https://api.example.test/v1", APIKey: config.NewSecret("fake-api-secret"), CustomHeaders: map[string]string{"X-Secret": "fake-header-secret"}, Models: []config.ModelConfig{{ID: "m", Enabled: true}}}}
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	srv := New(store, telemetry.NewStore(""))
	call := func(method, path string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Host = "127.0.0.1:24180"
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}
	for _, format := range []string{"json", "base64"} {
		rec := call(http.MethodGet, "/api/v1/config/export?format="+format, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("export %s: %d %s", format, rec.Code, rec.Body.String())
		}
		var response struct {
			OK   bool            `json:"ok"`
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || !response.OK {
			t.Fatalf("export response invalid: %v", err)
		}
		data := response.Data
		if format == "base64" {
			var encoded string
			if err := json.Unmarshal(data, &encoded); err != nil {
				t.Fatal(err)
			}
			data, err = base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				t.Fatal(err)
			}
		}
		if strings.Contains(string(data), "fake-api-secret") || strings.Contains(string(data), "fake-header-secret") || !strings.Contains(string(data), `"X-Secret":""`) {
			t.Fatal("HTTP export failed to blank secrets")
		}
		body, _ := json.Marshal(map[string]any{"mode": "replace", "data": json.RawMessage(response.Data)})
		imported := call(http.MethodPost, "/api/v1/config/import", body)
		if imported.Code != http.StatusOK {
			t.Fatalf("import %s: %d %s", format, imported.Code, imported.Body.String())
		}
		if store.Get().Providers[0].APIKey.Expose() != "fake-api-secret" {
			t.Fatal("import lost same-origin secret")
		}
	}
	rec := call(http.MethodPost, "/api/v1/config/import?mode=merge", []byte(`{"routing":{"compactionEffort":"low"}}`))
	if rec.Code != http.StatusOK || store.Get().Routing.CompactionEffort != "low" {
		t.Fatalf("raw config import failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(http.MethodGet, "/api/v1/config/export?format=invalid", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid export format status = %d", rec.Code)
	}
	if rec := call(http.MethodPost, "/api/v1/config/import", []byte(`{"mode":"invalid","data":{}}`)); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid mode status = %d", rec.Code)
	}
	if rec := call(http.MethodPost, "/api/v1/config/import", []byte(strings.Repeat("x", (2<<20)+1))); rec.Code != http.StatusBadRequest {
		t.Errorf("oversized import status = %d", rec.Code)
	}
	for _, tc := range []struct {
		method, path, host, origin, contentType string
		want                                    int
	}{
		{http.MethodGet, "/api/v1/config/export", "attacker.example:24180", "", "", http.StatusForbidden},
		{http.MethodGet, "/api/v1/config/export", "127.0.0.1:24180", "https://attacker.example", "", http.StatusForbidden},
		{http.MethodPost, "/api/v1/config/export", "127.0.0.1:24180", "", "application/json", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/v1/config/import", "127.0.0.1:24180", "", "", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/v1/config/import", "127.0.0.1:24180", "", "text/plain", http.StatusUnsupportedMediaType},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader("{}"))
		req.Host = tc.host
		req.Header.Set("Origin", tc.origin)
		if tc.contentType != "" {
			req.Header.Set("Content-Type", tc.contentType)
		}
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s %s host=%q origin=%q: got %d, want %d", tc.method, tc.path, tc.host, tc.origin, rec.Code, tc.want)
		}
	}
}
