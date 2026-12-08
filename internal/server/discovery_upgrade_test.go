package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/telemetry"
)

func discoverUpgrade(t *testing.T, provider, base, account, key string) map[string]any {
	t.Helper()
	store, err := config.NewStore(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := New(store, telemetry.NewStore(""))
	body, err := json.Marshal(map[string]string{"providerId": provider, "baseUrl": base, "accountId": account, "api": "openai-compatible", "auth": "bearer", "apiKey": key})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/providers/models", bytes.NewReader(body))
	req.Host = "127.0.0.1:24180"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("discover status %d: %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func discoveredModels(t *testing.T, out map[string]any) []any {
	t.Helper()
	if out["ok"] != true {
		t.Fatalf("discovery failed: %v", out["error"])
	}
	models, ok := out["models"].([]any)
	if !ok {
		t.Fatalf("models not an array: %#v", out)
	}
	return models
}

func TestDiscoveryAcceptsFormatsAndExplicitMetadata(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"data", `{"data":[{"id":"chat-one"},{"id":"chat-two"}]}`},
		{"models", `{"models":[{"id":"chat-one"},{"name":"chat-two"}]}`},
		{"array", `[{"id":"chat-one"},{"id":"chat-two"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, tc.body) }))
			defer upstream.Close()
			models := discoveredModels(t, discoverUpgrade(t, "generic", upstream.URL+"/v1", "", "fake-key"))
			if len(models) != 2 {
				t.Fatalf("got %d models", len(models))
			}
		})
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":"chat-one","context_length":16000,"top_provider":{"max_completion_tokens":4096},"architecture":{"input_modalities":["text","image"]},"supported_parameters":["reasoning"],"pricing":{"prompt":"0.000001","completion":"0.000002","input_cache_read":"0.0000005","input_cache_write":"0.00000125"}},{"id":"text-embedding-3"},{"id":"aqa"},{"id":"aquarius-chat"},{"id":"matts-chat"},{"id":"chat-two"}]}`)
	}))
	defer upstream.Close()
	models := discoveredModels(t, discoverUpgrade(t, "openrouter", upstream.URL+"/api/v1", "", "fake-key"))
	if len(models) != 4 {
		t.Fatalf("expected 4 chat models (bare aqa filtered, aquarius/matts kept), got %d", len(models))
	}
	m := models[0].(map[string]any)
	if m["contextWindow"] != float64(16000) || m["maxTokens"] != float64(4096) || m["reasoning"] != true {
		t.Errorf("metadata missing: %#v", m)
	}
	inputs, ok := m["inputs"].([]any)
	if !ok || len(inputs) != 2 || inputs[1] != "image" {
		t.Errorf("advertised image support missing: %#v", m["inputs"])
	}
	price, ok := m["pricing"].(map[string]any)
	if !ok || price["inputPerM"] != float64(1) || price["outputPerM"] != float64(2) || price["cacheReadPerM"] != float64(0.5) || price["cacheCreatePerM"] != float64(1.25) {
		t.Errorf("unexpected per-million pricing: %#v", m["pricing"])
	}
	plain := models[len(models)-1].(map[string]any)
	if v, ok := plain["inputs"].([]any); ok {
		for _, input := range v {
			if input == "image" {
				t.Error("image support inferred without upstream metadata")
			}
		}
	}
}

func TestDiscoveryProviderPagination(t *testing.T) {
	for _, provider := range []string{"workers-ai", "dashscope", "fireworks", "siliconflow"} {
		t.Run(provider, func(t *testing.T) {
			var requests atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := requests.Add(1)
				switch provider {
				case "workers-ai":
					if r.URL.Path != "/client/v4/accounts/account123/ai/models/search" || r.URL.Query().Get("page") != fmt.Sprint(n) || r.URL.Query().Get("per_page") == "" {
						t.Errorf("unexpected Workers AI URL: %s", r.URL.String())
					}
					if n == 1 {
						_, _ = io.WriteString(w, `{"success":true,"result":[{"id":"chat-one"}],"result_info":{"page":1,"total_pages":2}}`)
					} else {
						_, _ = io.WriteString(w, `{"success":true,"result":[{"id":"chat-two"}],"result_info":{"page":2,"total_pages":2}}`)
					}
				case "dashscope":
					if r.URL.Query().Get("page_no") != fmt.Sprint(n) || r.URL.Query().Get("page_size") != "100" {
						t.Errorf("unexpected DashScope URL: %s", r.URL.String())
					}
					if n == 1 {
						_, _ = io.WriteString(w, `{"data":[{"id":"chat-one"}]}`)
					} else if n == 2 {
						_, _ = io.WriteString(w, `{"data":[{"id":"chat-two"}]}`)
					} else {
						_, _ = io.WriteString(w, `{"data":[{"id":"chat-two"}]}`)
					}
				case "fireworks":
					want := []string{"", "one", "two"}
					if n <= 3 && r.URL.Query().Get("pageToken") != want[n-1] {
						t.Errorf("unexpected Fireworks token: %s", r.URL.String())
					}
					if n == 1 {
						_, _ = io.WriteString(w, `{"data":[{"id":"chat-one"}],"nextPageToken":"one"}`)
					} else if n == 2 {
						_, _ = io.WriteString(w, `{"data":[{"id":"chat-two"}],"next_page_token":"two"}`)
					} else {
						_, _ = io.WriteString(w, `{"data":[{"id":"chat-two"}],"nextPageToken":"two"}`)
					}
				case "siliconflow":
					if r.URL.Query().Get("sub_type") != "chat" {
						t.Errorf("missing SiliconFlow filter: %s", r.URL.String())
					}
					_, _ = io.WriteString(w, `{"data":[{"id":"chat-one"}]}`)
				}
			}))
			defer upstream.Close()
			base, account := upstream.URL+"/v1", ""
			if provider == "workers-ai" {
				base, account = upstream.URL+"/client/v4/accounts/{accountId}/ai/v1", "account123"
			}
			models := discoveredModels(t, discoverUpgrade(t, provider, base, account, "fake-key"))
			wantModels, wantRequests := 2, int32(2)
			if provider == "dashscope" || provider == "fireworks" {
				wantRequests = 3
			}
			if provider == "siliconflow" {
				wantModels, wantRequests = 1, 1
			}
			if len(models) != wantModels || requests.Load() != wantRequests {
				t.Errorf("got %d models, %d requests; want %d, %d", len(models), requests.Load(), wantModels, wantRequests)
			}
		})
	}
}

func TestDiscoverySameOriginLinksAndTokenCycles(t *testing.T) {
	t.Run("relative next link cycle", func(t *testing.T) {
		var requests atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			if r.URL.Query().Get("page") == "2" {
				_, _ = io.WriteString(w, `{"data":[{"id":"chat-two"}],"next":"?page=2"}`)
			} else {
				_, _ = io.WriteString(w, `{"data":[{"id":"chat-one"}],"next":"?page=2"}`)
			}
		}))
		defer upstream.Close()
		models := discoveredModels(t, discoverUpgrade(t, "generic", upstream.URL+"/v1", "", "fake-key"))
		if len(models) != 2 || requests.Load() != 2 {
			t.Fatalf("got %d models in %d requests", len(models), requests.Load())
		}
	})
	t.Run("repeated token with new model", func(t *testing.T) {
		var requests atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			n := requests.Add(1)
			_, _ = fmt.Fprintf(w, `{"data":[{"id":"chat-%d"}],"nextPageToken":"same"}`, n)
		}))
		defer upstream.Close()
		models := discoveredModels(t, discoverUpgrade(t, "fireworks", upstream.URL+"/v1", "", "fake-key"))
		if len(models) != 2 || requests.Load() != 2 {
			t.Fatalf("got %d models in %d requests", len(models), requests.Load())
		}
	})
}

func TestDiscoveryCapsPagesAndResponseBytes(t *testing.T) {
	t.Run("max pages", func(t *testing.T) {
		var requests atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			n := requests.Add(1)
			_, _ = fmt.Fprintf(w, `{"data":[{"id":"chat-%d"}],"nextPageToken":"token-%d"}`, n, n)
		}))
		defer upstream.Close()
		models := discoveredModels(t, discoverUpgrade(t, "fireworks", upstream.URL+"/v1", "", "fake-key"))
		if len(models) != 10 || requests.Load() != 10 {
			t.Errorf("got %d models in %d pages, want 10", len(models), requests.Load())
		}
	})
	t.Run("response limit", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"data":[],"padding":"`+strings.Repeat("x", 2<<20)+`"}`)
		}))
		defer upstream.Close()
		out := discoverUpgrade(t, "generic", upstream.URL+"/v1", "", "fake-key")
		if out["ok"] != false || !strings.Contains(strings.ToLower(fmt.Sprint(out["error"])), "limit") {
			t.Errorf("oversized body not rejected with limit error: %#v", out)
		}
	})
}

func TestDiscoveryRejectsForeignNextURLAndFailedEnvelope(t *testing.T) {
	var foreignRequests atomic.Int32
	foreign := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { foreignRequests.Add(1) }))
	defer foreign.Close()
	for _, tc := range []struct{ name, body string }{
		{"different origin", `{"data":[{"id":"chat"}],"next":"` + foreign.URL + `/models"}`},
		{"metadata endpoint", `{"data":[{"id":"chat"}],"next":"http://169.254.169.254/latest"}`},
		{"failed Cloudflare envelope", `{"success":false,"result":[],"errors":[{"message":"access denied"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, tc.body) }))
			defer upstream.Close()
			out := discoverUpgrade(t, "generic", upstream.URL+"/v1", "", "fake-key")
			if out["ok"] != false {
				t.Errorf("unsafe or failed response accepted: %#v", out)
			}
		})
	}
	if foreignRequests.Load() != 0 {
		t.Errorf("sent %d requests to foreign origin", foreignRequests.Load())
	}
}

func TestDiscoveryAccessErrorsAreConciseAndRedacted(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, "<html><body>Access denied fake-api-secret "+strings.Repeat("x", 1024)+"</body></html>")
	}))
	defer upstream.Close()
	out := discoverUpgrade(t, "generic", upstream.URL+"/v1", "", "fake-api-secret")
	msg := fmt.Sprint(out["error"])
	if out["ok"] != false || strings.Contains(msg, "fake-api-secret") || strings.Contains(strings.ToLower(msg), "<html") || len(msg) > 260 {
		t.Errorf("unsafe access error: %q", msg)
	}
}

func TestGoogleAIDiscoveryRestoresGeminiDefaults(t *testing.T) {
	dm, ok := parseDiscoveredModel(map[string]any{"name": "gemini-2.5-pro"}, "generic", true)
	if !ok || dm.Reasoning == nil || !*dm.Reasoning || dm.ContextWindow != 1000000 || dm.MaxTokens != 65536 {
		t.Fatalf("Google AI Gemini enrichment lost: %+v ok=%t", dm, ok)
	}
	explicit, ok := parseDiscoveredModel(map[string]any{"name": "gemini-2.5-pro", "inputTokenLimit": float64(2000000), "outputTokenLimit": float64(8192)}, "generic", true)
	if !ok || explicit.ContextWindow != 2000000 || explicit.MaxTokens != 8192 || explicit.Reasoning == nil || !*explicit.Reasoning {
		t.Fatalf("Google AI explicit limits overwritten: %+v", explicit)
	}
}
