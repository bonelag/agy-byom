package main

import (
	"strings"
	"testing"
)

// agy 1.5.30 lists BYOM models only when CLOUD_CODE_URL points at the gateway;
// a regression that drops it makes `/model` show nothing (see the agy-byom agy
// command). Lock in the full gateway env.
func TestAgyChildEnvHasGatewayURLs(t *testing.T) {
	base := "http://127.0.0.1:24180"
	env := agyChildEnv(base, "/tmp/test-bundle")
	get := func(k string) (string, bool) {
		for _, e := range env {
			if name, val, ok := strings.Cut(e, "="); ok && name == k {
				return val, true
			}
		}
		return "", false
	}
	for _, k := range []string{"CLOUD_CODE_URL", "GOOGLE_GEMINI_BASE_URL", "GEMINI_API_BASE_URL", "AICODE_ENDPOINT_URL"} {
		if v, ok := get(k); !ok || v != base {
			t.Errorf("%s = %q, present=%v; want %q", k, v, ok, base)
		}
	}
	if v, ok := get("GEMINI_API_KEY"); !ok || v != "agy-byom-local" {
		t.Errorf("GEMINI_API_KEY = %q, present=%v", v, ok)
	}
	if v, ok := get("SSL_CERT_FILE"); !ok || v == "" {
		t.Errorf("SSL_CERT_FILE should be set when a bundle path is given, got %q present=%v", v, ok)
	}
}

func TestAgyChildEnvOmitsSSLWhenNoBundle(t *testing.T) {
	for _, e := range agyChildEnv("http://127.0.0.1:24180", "") {
		if strings.HasPrefix(e, "SSL_CERT_FILE=") {
			t.Fatalf("SSL_CERT_FILE must be omitted when no bundle path: %q", e)
		}
	}
}
