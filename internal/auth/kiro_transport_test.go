package auth

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
)

type recordingTransport struct {
	mu   sync.Mutex
	urls []string
}

func (rt *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.mu.Lock()
	rt.urls = append(rt.urls, req.URL.String())
	rt.mu.Unlock()
	return nil, errors.New("recorded")
}

// Kiro sign-in and refresh calls must go through the gateway's outbound
// transport so server.proxyUrl applies to them, not only HTTP_PROXY.
func TestKiroRefreshUsesConfiguredTransport(t *testing.T) {
	rt := &recordingTransport{}
	SetKiroTransport(rt)
	t.Cleanup(func() { SetKiroTransport(nil) })

	_, err := refreshKiro(context.Background(), kiroCred{refresh: "r", region: "us-east-1", method: "social"})
	if err == nil {
		t.Fatal("expected the recorded transport error")
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if len(rt.urls) != 1 || rt.urls[0] != kiroRefreshURL("us-east-1") {
		t.Fatalf("refresh did not use the configured transport: %v", rt.urls)
	}
}
