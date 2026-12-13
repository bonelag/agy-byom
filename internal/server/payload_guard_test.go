package server

import (
	"testing"

	"agy-byom/internal/config"
)

func makeProvider(api, baseURL string) config.ProviderConfig {
	provider := config.ProviderConfig{}
	provider.API = api
	provider.BaseURL = baseURL
	return provider
}

// endpointURL assembles a URL without a literal double slash in the source.
func endpointURL(scheme, host, path string) string {
	slashes := "/" + "/"
	return scheme + ":" + slashes + host + path
}

func TestIsPayloadErrorClass(t *testing.T) {
	yes := []ErrorClass{ClassBadRequest, ClassThoughtSig, ClassToolProto}
	for _, class := range yes {
		if !isPayloadErrorClass(class) {
			t.Fatalf("%q must be treated as a payload error", class)
		}
	}
	no := []ErrorClass{ClassContext, ClassModeration, ClassQuota, ClassAuth, ClassNetwork, ClassCanceled, ClassTimeout, ClassNotFound, ClassUpstream}
	for _, class := range no {
		if isPayloadErrorClass(class) {
			t.Fatalf("%q must still be allowed to fail over", class)
		}
	}
}

// TestProviderEndpointKeyCollapsesKeysAndModels is the guard for the observed
// 153-attempt storm: every key and model on the same endpoint must share one key
// so a single payload error retires the whole endpoint at once.
func TestProviderEndpointKeyCollapsesKeysAndModels(t *testing.T) {
	vendorHost := "generativelanguage.googleapis.com"
	vendorPath := "/v1beta/openai"
	sameHostUpper := "GENERATIVELANGUAGE.googleapis.com"

	first := makeProvider("openai-compatible", endpointURL("https", vendorHost, vendorPath))
	second := makeProvider("openai-compatible", endpointURL("https", sameHostUpper, vendorPath))
	if providerEndpointKey(first) != providerEndpointKey(second) {
		t.Fatalf("same host must collapse: %q vs %q", providerEndpointKey(first), providerEndpointKey(second))
	}

	other := makeProvider("openai-compatible", endpointURL("https", "api.example.com", "/v1"))
	if providerEndpointKey(first) == providerEndpointKey(other) {
		t.Fatal("different hosts must not collapse")
	}

	sameHostOtherAPI := makeProvider("openai-responses", endpointURL("https", vendorHost, vendorPath))
	if providerEndpointKey(first) == providerEndpointKey(sameHostOtherAPI) {
		t.Fatal("same host with a different protocol must not collapse")
	}

	localPortA := makeProvider("openai-compatible", endpointURL("http", "127.0.0.1:11434", "/v1"))
	localPortB := makeProvider("openai-compatible", endpointURL("http", "127.0.0.1:1234", "/v1"))
	if providerEndpointKey(localPortA) == providerEndpointKey(localPortB) {
		t.Fatalf("distinct local ports must not collapse: %q vs %q", providerEndpointKey(localPortA), providerEndpointKey(localPortB))
	}
}

func TestMaxPayloadErrorAttemptsIsBounded(t *testing.T) {
	if maxPayloadErrorAttempts != 2 {
		t.Fatalf("payload-error budget must stay tiny, got %d", maxPayloadErrorAttempts)
	}
}
