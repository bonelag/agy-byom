package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/telemetry"
)

func TestServerOutboundProxyAndHotReload(t *testing.T) {
	home := t.TempDir()
	isolateServerTestUserEnv(t, home)

	var mu sync.Mutex
	var hits1, hits2 []string

	proxy1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits1 = append(hits1, r.URL.String())
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"proxy":1}`))
	}))
	defer proxy1.Close()

	proxy2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits2 = append(hits2, r.URL.String())
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"proxy":2}`))
	}))
	defer proxy2.Close()

	cfgPath := filepath.Join(home, ".config", "agy-byom", "config.json")
	store, err := config.NewStore(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.Server.ProxyURL = proxy1.URL
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	tel := telemetry.NewStore(filepath.Join(home, ".config", "agy-byom", "data"))
	srv := New(store, tel)

	// 1. Outbound request routes via proxy1.
	resp, err := srv.httpClient.Get("http://upstream.example.invalid/v1/one")
	if err != nil {
		t.Fatalf("request via proxy1: %v", err)
	}
	resp.Body.Close()

	// 2. Hot-reload via PUT /api/v1/config to proxy2 without restarting Server.
	updatedCfg := store.Get()
	updatedCfg.Server.ProxyURL = proxy2.URL
	body, err := json.Marshal(updatedCfg)
	if err != nil {
		t.Fatal(err)
	}
	putReq := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:24180/api/v1/config", bytes.NewReader(body))
	putReq.Host = "127.0.0.1:24180"
	putReq.Header.Set("Content-Type", "application/json")
	putRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/config status=%d body=%s", putRec.Code, putRec.Body.String())
	}

	resp2, err := srv.httpClient.Get("http://upstream.example.invalid/v1/two")
	if err != nil {
		t.Fatalf("request via proxy2: %v", err)
	}
	resp2.Body.Close()

	mu.Lock()
	defer mu.Unlock()
	if len(hits1) != 1 || !strings.Contains(hits1[0], "/v1/one") {
		t.Fatalf("expected proxy1 to receive /v1/one, got %v", hits1)
	}
	if len(hits2) != 1 || !strings.Contains(hits2[0], "/v1/two") {
		t.Fatalf("expected proxy2 to receive /v1/two, got %v", hits2)
	}
}

func TestServerGetConfigMasksProxyPasswordAndReloadEndpointRefreshes(t *testing.T) {
	home := t.TempDir()
	isolateServerTestUserEnv(t, home)

	cfgPath := filepath.Join(home, ".config", "agy-byom", "config.json")
	store, err := config.NewStore(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.Server.ProxyURL = "socks5h://alice:topsecret@127.0.0.1:1080"
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	tel := telemetry.NewStore(filepath.Join(home, ".config", "agy-byom", "data"))
	srv := New(store, tel)

	getReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:24180/api/v1/config", nil)
	getReq.Host = "127.0.0.1:24180"
	getRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/config status=%d", getRec.Code)
	}
	if strings.Contains(getRec.Body.String(), "topsecret") {
		t.Fatalf("GET /api/v1/config leaked proxy password: %s", getRec.Body.String())
	}
	if !strings.Contains(getRec.Body.String(), "socks5h://alice:••••@127.0.0.1:1080") {
		t.Fatalf("GET /api/v1/config missing masked proxyUrl: %s", getRec.Body.String())
	}

	// Simulate external writer updating config.json on disk, then calling /api/v1/reload.
	extStore, err := config.NewStore(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	extCfg := extStore.Get()
	extCfg.Server.ProxyURL = "http://127.0.0.1:7890"
	if err := extStore.Save(extCfg); err != nil {
		t.Fatal(err)
	}

	relReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:24180/api/v1/reload", bytes.NewReader([]byte(`{}`)))
	relReq.Host = "127.0.0.1:24180"
	relReq.Header.Set("Content-Type", "application/json")
	relRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(relRec, relReq)
	if relRec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/reload status=%d body=%s", relRec.Code, relRec.Body.String())
	}
	if got := srv.store.Get().Server.ProxyURL; got != "http://127.0.0.1:7890" {
		t.Fatalf("after /api/v1/reload, store proxyUrl = %q, want http://127.0.0.1:7890", got)
	}
}

func TestServerHTTPClientHonorsProxyEnvWhenUnset(t *testing.T) {
	// Go's net/http caches process proxy environment variables once via sync.Once,
	// so run the server client probe in an isolated subprocess.
	const child = "AGY_BYOM_TEST_SERVER_PROXY_ENV_CHILD"
	if os.Getenv(child) != "1" {
		var mu sync.Mutex
		var hits []string
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			hits = append(hits, r.Method+" "+r.URL.String())
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		}))
		defer proxy.Close()

		t.Setenv(child, "1")
		t.Setenv("HTTP_PROXY", proxy.URL)
		t.Setenv("http_proxy", proxy.URL)
		t.Setenv("HTTPS_PROXY", "")
		t.Setenv("https_proxy", "")
		t.Setenv("ALL_PROXY", "")
		t.Setenv("all_proxy", "")
		t.Setenv("NO_PROXY", "127.0.0.1,localhost")
		t.Setenv("no_proxy", "127.0.0.1,localhost")
		t.Setenv("REQUEST_METHOD", "")

		cmd := exec.Command(os.Args[0], "-test.run=^TestServerHTTPClientHonorsProxyEnvWhenUnset$")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("proxy env child failed: %v\n%s", err, out)
		}

		mu.Lock()
		defer mu.Unlock()
		if len(hits) != 1 || !strings.Contains(hits[0], "/v1internal:loadCodeAssist") {
			t.Fatalf("expected proxy to receive /v1internal:loadCodeAssist, got %v", hits)
		}
		return
	}

	home := t.TempDir()
	isolateServerTestUserEnv(t, home)
	cfgPath := filepath.Join(home, ".config", "agy-byom", "config.json")
	store, err := config.NewStore(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	tel := telemetry.NewStore(filepath.Join(home, ".config", "agy-byom", "data"))
	srv := New(store, tel)

	resp, err := srv.httpClient.Post("http://cloudcode.example.invalid/v1internal:loadCodeAssist", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("srv.httpClient.Post via HTTP_PROXY: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
}
