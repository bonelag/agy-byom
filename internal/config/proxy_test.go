package config

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateProxyURL(t *testing.T) {
	valid := []string{
		"",
		"   ",
		"http://127.0.0.1:7890",
		"https://proxy.example.com:8443",
		"socks5://127.0.0.1:1080",
		"socks5h://user:secret@proxy.example.com:1080",
		"http://[::1]:7890/",
	}
	for _, raw := range valid {
		if err := ValidateProxyURL(raw); err != nil {
			t.Errorf("ValidateProxyURL(%q) unexpected error: %v", raw, err)
		}
	}

	invalid := []string{
		"ftp://127.0.0.1:21",
		"http://",
		"http://127.0.0.1:",
		"http://127.0.0.1:99999",
		"http://169.254.169.254:80",
		"http://metadata.google.internal:80",
		"http://127.0.0.1:7890/path",
		"http://127.0.0.1:7890?a=1",
		"http://127.0.0.1:7890#frag",
		"not-a-url",
	}
	for _, raw := range invalid {
		if err := ValidateProxyURL(raw); err == nil {
			t.Errorf("ValidateProxyURL(%q) expected error, got nil", raw)
		}
	}
}

func TestMaskProxyURLAndServerConfigJSON(t *testing.T) {
	if got := MaskProxyURL(""); got != "" {
		t.Fatalf("MaskProxyURL empty = %q", got)
	}
	if got := MaskProxyURL("http://127.0.0.1:7890"); got != "http://127.0.0.1:7890" {
		t.Fatalf("MaskProxyURL plain = %q", got)
	}
	if got := MaskProxyURL("socks5h://alice:s3cr3t@proxy.example.com:1080"); got != "socks5h://alice:••••@proxy.example.com:1080" {
		t.Fatalf("MaskProxyURL credentialed = %q", got)
	}

	srv := ServerConfig{
		Host:     "127.0.0.1",
		Port:     24180,
		ProxyURL: "http://alice:s3cr3t@127.0.0.1:7890",
	}
	raw, err := json.Marshal(srv)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "s3cr3t") {
		t.Fatalf("ServerConfig MarshalJSON leaked proxy password: %s", raw)
	}
	if !strings.Contains(string(raw), "http://alice:••••@127.0.0.1:7890") {
		t.Fatalf("ServerConfig MarshalJSON did not mask proxyUrl cleanly: %s", raw)
	}
}

func TestStoreProxyURLPersistenceAndMaskedUpdate(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	store, err := NewStore(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	cfg := DefaultConfig()
	cfg.Server.ProxyURL = "socks5h://alice:s3cr3t@127.0.0.1:1080"
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	reloaded, err := NewStore(cfgPath)
	if err != nil {
		t.Fatalf("NewStore reload: %v", err)
	}
	if got := reloaded.Get().Server.ProxyURL; got != "socks5h://alice:s3cr3t@127.0.0.1:1080" {
		t.Fatalf("reloaded raw proxyUrl = %q, want unmasked credentialed URL", got)
	}

	// Simulate UI sending back the masked value without editing the proxy field.
	incoming := reloaded.Get()
	incoming.Server.ProxyURL = MaskProxyURL(incoming.Server.ProxyURL)
	if _, err := reloaded.UpdateFromAPI(incoming); err != nil {
		t.Fatalf("UpdateFromAPI with masked proxyUrl: %v", err)
	}
	if got := reloaded.Get().Server.ProxyURL; got != "socks5h://alice:s3cr3t@127.0.0.1:1080" {
		t.Fatalf("after masked UpdateFromAPI, proxyUrl = %q, want preserved secret", got)
	}

	for _, format := range []string{"json", "base64"} {
		exported, err := reloaded.ExportRedactedConfig(format)
		if err != nil {
			t.Fatal(err)
		}
		raw := exported
		if format == "base64" {
			raw, err = base64.StdEncoding.DecodeString(string(exported))
			if err != nil {
				t.Fatal(err)
			}
		}
		var transfer struct {
			Server map[string]json.RawMessage `json:"server"`
		}
		if err := json.Unmarshal(raw, &transfer); err != nil {
			t.Fatal(err)
		}
		if _, ok := transfer.Server["proxyUrl"]; ok || strings.Contains(string(raw), "s3cr3t") {
			t.Fatal("redacted export included proxy URL or password")
		}
		for _, mode := range []string{"merge", "replace"} {
			if _, err := reloaded.ImportConfig(exported, mode); err != nil {
				t.Fatal(err)
			}
			if reloaded.Get().Server.ProxyURL != cfg.Server.ProxyURL {
				t.Fatal("import changed local proxy URL")
			}
		}
	}

	for _, mode := range []string{"merge", "replace"} {
		incoming := []byte(`{"server":{"proxyUrl":"http://proxy.example.test:8080"}}`)
		if _, err := reloaded.ImportConfig(incoming, mode); err != nil {
			t.Fatal(err)
		}
		if reloaded.Get().Server.ProxyURL != cfg.Server.ProxyURL {
			t.Fatal("import applied a foreign proxy URL")
		}
	}

	// Clearing proxyUrl removes it.
	clearCfg := reloaded.Get()
	clearCfg.Server.ProxyURL = ""
	if _, err := reloaded.UpdateFromAPI(clearCfg); err != nil {
		t.Fatalf("UpdateFromAPI clear proxyUrl: %v", err)
	}
	if got := reloaded.Get().Server.ProxyURL; got != "" {
		t.Fatalf("expected cleared proxyUrl, got %q", got)
	}

	// Masked placeholder with no existing proxyUrl must fail.
	badCfg := reloaded.Get()
	badCfg.Server.ProxyURL = "socks5h://alice:••••@127.0.0.1:1080"
	if _, err := reloaded.UpdateFromAPI(badCfg); err == nil {
		t.Fatal("expected error when submitting masked proxyUrl with no stored proxy")
	}
}

func TestDynamicProxyFunc(t *testing.T) {
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	current := "socks5h://127.0.0.1:1080"
	fn := DynamicProxyFunc(func() string { return current })

	req, err := http.NewRequest(http.MethodGet, "https://api.openai.com/v1/models", nil)
	if err != nil {
		t.Fatal(err)
	}
	u, err := fn(req)
	if err != nil || u == nil || u.String() != "socks5h://127.0.0.1:1080" {
		t.Fatalf("external target proxy = (%v, %v), want socks5h://127.0.0.1:1080", u, err)
	}

	for _, loopback := range []string{
		"http://127.0.0.1:11434/v1/models",
		"http://localhost:1234/v1/models",
		"http://[::1]:8080/v1/models",
	} {
		lreq, _ := http.NewRequest(http.MethodGet, loopback, nil)
		lu, lerr := fn(lreq)
		if lerr != nil || lu != nil {
			t.Fatalf("loopback %s should bypass proxy, got (%v, %v)", loopback, lu, lerr)
		}
	}

	t.Setenv("NO_PROXY", "internal.example.com,.corp.local")
	npReq, _ := http.NewRequest(http.MethodGet, "https://api.corp.local/v1/models", nil)
	if npu, nperr := fn(npReq); nperr != nil || npu != nil {
		t.Fatalf("NO_PROXY host should bypass proxy, got (%v, %v)", npu, nperr)
	}

}

func TestExplicitProxyNoProxy(t *testing.T) {
	for _, tc := range []struct {
		pattern, target string
		bypass          bool
	}{
		{"example.test", "https://example.test/", true},
		{"example.test", "https://api.example.test/", true},
		{"example.test", "https://notexample.test/", false},
		{".example.test", "https://example.test/", false},
		{"*.example.test", "https://api.example.test/", true},
		{"example.test:443", "https://example.test/", true},
		{"example.test:443", "https://example.test:8443/", false},
		{"example.test:80", "http://example.test/", true},
		{"192.0.2.0/24", "http://192.0.2.8/", true},
		{"192.0.2.0/24", "http://198.51.100.8/", false},
		{"[2001:db8::1]:8443", "https://[2001:db8::1]:8443/", true},
		{"[2001:db8::1]:8443", "https://[2001:db8::1]/", false},
		{"*", "https://external.test/", true},
	} {
		t.Run(tc.pattern+"_"+tc.target, func(t *testing.T) {
			t.Setenv("NO_PROXY", tc.pattern)
			fn := DynamicProxyFunc(func() string { return "http://proxy.example.test:8080" })
			req, err := http.NewRequest(http.MethodGet, tc.target, nil)
			if err != nil {
				t.Fatal(err)
			}
			if u, err := fn(req); err != nil || (u == nil) != tc.bypass {
				t.Fatalf("proxy = %v, err = %v; want bypass = %v", u, err, tc.bypass)
			}
		})
	}
}

func TestProxyEnvironmentFallback(t *testing.T) {
	// Go caches process proxy variables on first use. Start a fresh test process
	// so this test is independent of execution order and the caller's settings.
	const child = "AGY_BYOM_TEST_PROXY_ENV_CHILD"
	if os.Getenv(child) != "1" {
		t.Setenv(child, "1")
		t.Setenv("HTTP_PROXY", "http://http-proxy.example.test:8080")
		t.Setenv("HTTPS_PROXY", "http://https-proxy.example.test:8080")
		t.Setenv("NO_PROXY", ".internal.test")
		t.Setenv("REQUEST_METHOD", "")
		cmd := exec.Command(os.Args[0], "-test.run=^TestProxyEnvironmentFallback$")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("proxy environment subprocess: %v\n%s", err, out)
		}
		return
	}
	fn := DynamicProxyFunc(func() string { return "" })
	for target, want := range map[string]string{
		"http://upstream.test/":          "http://http-proxy.example.test:8080",
		"https://upstream.test/":         "http://https-proxy.example.test:8080",
		"https://service.internal.test/": "",
	} {
		req, _ := http.NewRequest(http.MethodGet, target, nil)
		u, err := fn(req)
		var got string
		if u != nil {
			got = u.String()
		}
		if err != nil || got != want {
			t.Errorf("proxy for %s = (%q, %v), want %q", target, got, err, want)
		}
	}
}

func TestProxyValidationDoesNotEchoCredentials(t *testing.T) {
	const malformed = "http://alice:synthetic-secret%zz@proxy.example.test:8080"
	if err := ValidateProxyURL(malformed); err == nil || strings.Contains(err.Error(), "synthetic-secret") {
		t.Fatal("expected a validation error without the supplied password")
	}
	if got := MaskProxyURL(malformed); got != "[REDACTED]" {
		t.Fatal("malformed URL was not fully redacted")
	}
	if got := MaskProxyURL("http://alice%40example.test:secret@proxy.example.test:8080"); got != "http://alice%40example.test:••••@proxy.example.test:8080" {
		t.Fatal("masked URL did not preserve escaped username")
	}
}
