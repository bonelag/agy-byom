package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"agy-byom/internal/protocol"
	"agy-byom/internal/router"
)

// A translator that succeeds without emitting a chunk must still yield a
// well-formed response now that the stream commit is deferred to the first
// chunk: headers, and an empty JSON array (or an empty event stream).
func TestWriteGeminiStreamResponseZeroChunkSuccessIsWellFormed(t *testing.T) {
	s := &Server{}
	target := router.ResolvedTarget{Reason: "direct"}
	target.Provider.ID = "p"
	target.Model.ID = "m"
	noChunks := func(func(*protocol.GeminiResponse) error) (protocol.UsageSnapshot, error) {
		return protocol.UsageSnapshot{}, nil
	}

	for _, tc := range []struct {
		name     string
		wantSSE  bool
		wantType string
		wantBody string
	}{
		{name: "json_array", wantSSE: false, wantType: "application/json", wantBody: "[]"},
		{name: "sse", wantSSE: true, wantType: "text/event-stream", wantBody: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			status, _, _, err := s.writeGeminiStreamResponse(rec, time.Now(), tc.wantSSE, target, noChunks)
			if err != nil || status != http.StatusOK {
				t.Fatalf("status=%d err=%v, want 200 nil", status, err)
			}
			if got := rec.Header().Get("Content-Type"); got != tc.wantType {
				t.Fatalf("Content-Type=%q, want %q", got, tc.wantType)
			}
			if got := rec.Header().Get("X-BYOM-Provider"); got != "p" {
				t.Fatalf("X-BYOM-Provider=%q, want p", got)
			}
			if got := rec.Body.String(); got != tc.wantBody {
				t.Fatalf("body=%q, want %q", got, tc.wantBody)
			}
		})
	}
}

// A translator that fails before emitting anything must leave the response
// uncommitted so the proxy loop can fall back, and must not leak the staged
// account header.
func TestWriteGeminiStreamResponseEarlyFailureStaysUncommitted(t *testing.T) {
	s := &Server{}
	target := router.ResolvedTarget{Reason: "direct"}
	rec := httptest.NewRecorder()
	rec.Header().Set("X-BYOM-Account", "acct-1")
	failing := func(func(*protocol.GeminiResponse) error) (protocol.UsageSnapshot, error) {
		return protocol.UsageSnapshot{}, errors.New("upstream stream ended without any valid events")
	}
	status, _, _, err := s.writeGeminiStreamResponse(rec, time.Now(), false, target, failing)
	if err == nil || errors.Is(err, errStreamCommitted) {
		t.Fatalf("err=%v, want an uncommitted error", err)
	}
	if status != http.StatusBadGateway {
		t.Fatalf("status=%d, want 502", status)
	}
	if rec.Body.Len() != 0 || rec.Header().Get("Content-Type") != "" {
		t.Fatalf("nothing may be written before the first chunk: body=%q headers=%v", rec.Body.String(), rec.Header())
	}
	if rec.Header().Get("X-BYOM-Account") != "" {
		t.Fatal("staged account header leaked after an uncommitted failure")
	}
}
