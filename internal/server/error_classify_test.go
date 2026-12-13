package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
)

// errorBody renders the OpenAI-style envelope without embedding raw JSON braces in
// string literals, so the source stays readable and the pre-flight parser happy.
func errorBody(msg string) string {
	payload := map[string]any{"message": msg}
	envelope := map[string]any{"error": payload}
	raw, err := json.Marshal(envelope)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func upstreamFailure(status int, msg string) error {
	return fmt.Errorf("upstream HTTP %d: %s", status, errorBody(msg))
}

type parseCase struct {
	name string
	raw  string
	want string
}

func TestParseUpstreamErrorMessageShapes(t *testing.T) {
	googleItem := map[string]any{"code": 400, "message": "Request contains an invalid argument."}
	googleWrapper := map[string]any{"error": googleItem}
	googleArray, err := json.Marshal([]any{googleWrapper})
	if err != nil {
		t.Fatalf("marshal google envelope: %v", err)
	}

	cases := []parseCase{
		{name: "openai object", raw: "upstream HTTP 400: " + errorBody("prompt is too long"), want: "prompt is too long"},
		{name: "google one-element array", raw: "upstream HTTP 400: " + string(googleArray), want: "Request contains an invalid argument."},
		{name: "sse data line", raw: "data: " + errorBody("rate limit reached"), want: "rate limit reached"},
		{name: "plain text collapses whitespace", raw: "upstream HTTP 503: service   temporarily\nunavailable", want: "service temporarily unavailable"},
		{name: "empty", raw: "   ", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseUpstreamErrorMessage(tc.raw); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// TestParseUpstreamErrorMessageKeepsTruncatedBodyRealistic covers the historical
// bug: the body was cut at a fixed byte offset, so an envelope arrived
// truncated and the user saw a broken half-token instead of a sentence.
func TestParseUpstreamErrorMessageKeepsTruncatedBodyRealistic(t *testing.T) {
	full := "upstream HTTP 400: " + errorBody("connection reset by peer")
	truncated := full[:len(full)-3]
	got := parseUpstreamErrorMessage(truncated)
	if got == "" {
		t.Fatal("truncated body must still yield a message")
	}
	if len(got) > maxSummaryLen+3 {
		t.Fatalf("summary must stay clipped, len=%d", len(got))
	}
}

func TestParseUpstreamErrorMessageClipsLongBody(t *testing.T) {
	long := strings.Repeat("palavra ", 200)
	got := parseUpstreamErrorMessage("upstream HTTP 500: " + long)
	if len(got) > maxSummaryLen+3 {
		t.Fatalf("summary must be clipped, len=%d", len(got))
	}
	if !strings.HasSuffix(got, "...") {
		t.Fatalf("clipped summary must end with ellipsis, got %q", got)
	}
}

type classifyCase struct {
	name           string
	status         int
	err            error
	wantClass      ErrorClass
	wantCtxOver    bool
	wantModeration bool
}

func TestClassifyUpstreamErrorBuckets(t *testing.T) {
	cases := []classifyCase{
		{name: "nil error is upstream", err: nil, wantClass: ClassUpstream},
		{name: "client canceled", err: fmt.Errorf("wrapped: %w", context.Canceled), wantClass: ClassCanceled},
		{name: "deadline exceeded", err: context.DeadlineExceeded, wantClass: ClassTimeout},
		{name: "context budget sentinel", status: http.StatusBadRequest, err: protocol.ErrContextBudgetExceeded, wantClass: ClassContext, wantCtxOver: true},
		{name: "context overflow by message", status: http.StatusBadRequest, err: upstreamFailure(http.StatusBadRequest, "This model maximum context length is 32768 tokens"), wantClass: ClassContext, wantCtxOver: true},
		{name: "moderation by message", status: http.StatusBadRequest, err: upstreamFailure(http.StatusBadRequest, "data_inspection_failed"), wantClass: ClassModeration, wantModeration: true},
		{name: "thought signature", status: http.StatusBadRequest, err: upstreamFailure(http.StatusBadRequest, "missing thought_signature in functionCall part"), wantClass: ClassThoughtSig},
		{name: "tool protocol", status: http.StatusBadRequest, err: errors.New("tool call id not found in map"), wantClass: ClassToolProto},
		{name: "quota 429", status: http.StatusTooManyRequests, err: errors.New("upstream HTTP 429"), wantClass: ClassQuota},
		{name: "quota by message on 400", status: http.StatusBadRequest, err: upstreamFailure(http.StatusBadRequest, "You exceeded your current quota"), wantClass: ClassQuota},
		{name: "auth 403", status: http.StatusForbidden, err: errors.New("upstream HTTP 403"), wantClass: ClassAuth},
		{name: "not found", status: http.StatusNotFound, err: errors.New("upstream HTTP 404"), wantClass: ClassNotFound},
		{name: "transport network error", status: 0, err: errors.New("upstream network error: dial tcp 192.168.2.165:18080: connectex: No connection could be made because the target machine actively refused it."), wantClass: ClassNetwork},
		{name: "bad request without known signal", status: http.StatusBadRequest, err: upstreamFailure(http.StatusBadRequest, "unrecognised field"), wantClass: ClassBadRequest},
		{name: "server error stays upstream", status: http.StatusInternalServerError, err: errors.New("upstream HTTP 500"), wantClass: ClassUpstream},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			class, summary, ctxOver, moderation := classifyUpstreamError(tc.status, tc.err)
			if class != tc.wantClass {
				t.Fatalf("class = %q, want %q (summary=%q)", class, tc.wantClass, summary)
			}
			if ctxOver != tc.wantCtxOver {
				t.Fatalf("isContextOverflow = %v, want %v", ctxOver, tc.wantCtxOver)
			}
			if moderation != tc.wantModeration {
				t.Fatalf("isModeration = %v, want %v", moderation, tc.wantModeration)
			}
		})
	}
}

// TestUpstreamContextStatusTellsCancelFromTimeout is the regression guard for the
// fallback cascade: a client that hangs up used to be reported and persisted as a
// 504 gateway timeout, indistinguishable from a real upstream failure.
func TestUpstreamContextStatusTellsCancelFromTimeout(t *testing.T) {
	if got := upstreamContextStatus(context.Canceled); got != statusClientClosedRequest {
		t.Fatalf("canceled must map to 499, got %d", got)
	}
	if got := upstreamContextStatus(context.DeadlineExceeded); got != http.StatusGatewayTimeout {
		t.Fatalf("deadline must map to 504, got %d", got)
	}
}

func TestFormatUserFacingErrorReportsChain(t *testing.T) {
	got := formatUserFacingError("subagent", "prov/model-a", ClassContext, 400, "prompt is too long", 3, 2, 1)
	for _, want := range []string{"[CONTEXT 400 | subagent | prov/model-a]", "prompt is too long", "3 attempts", "2 skipped (breaker open)", "1 skipped (context too small)"} {
		if !strings.Contains(got, want) {
			t.Fatalf("message %q missing %q", got, want)
		}
	}
}

func TestFormatUserFacingErrorOmitsEmptyTail(t *testing.T) {
	got := formatUserFacingError("direct", "", ClassNetwork, 0, "", 1, 0, 0)
	if got != "[NETWORK | direct]" {
		t.Fatalf("unexpected format: %q", got)
	}
	if strings.Contains(got, "fallback:") {
		t.Fatalf("single attempt must not mention fallback: %q", got)
	}
}

// TestTelemetrySummaryNeverStoresUpstreamEcho guards the redaction contract: a
// prompt echoed back in a rejection body must never land in metrics.json or errors.jsonl
// for any failure class.
func TestTelemetrySummaryNeverStoresUpstreamEcho(t *testing.T) {
	echo := "invalid request echoing SECRET_PROMPT_CANARY_XYZ"
	for _, tc := range []struct {
		status int
		class  ErrorClass
	}{
		{http.StatusBadRequest, ClassBadRequest},
		{http.StatusUnauthorized, ClassAuth},
		{http.StatusBadRequest, ClassContext},
		{http.StatusBadRequest, ClassModeration},
		{http.StatusBadRequest, ClassThoughtSig},
		{http.StatusBadRequest, ClassToolProto},
		{http.StatusTooManyRequests, ClassQuota},
		{0, ClassNetwork},
	} {
		got := telemetrySummary(tc.status, tc.class)
		if strings.Contains(got, "CANARY") || strings.Contains(got, "SECRET_PROMPT") {
			t.Fatalf("%s summary leaked upstream body: %q", tc.class, got)
		}
		if got == "" {
			t.Fatalf("%s returned empty summary", tc.class)
		}
	}
	class, _, _, _ := classifyUpstreamError(http.StatusBadRequest, upstreamFailure(http.StatusBadRequest, echo))
	if got := telemetrySummary(http.StatusBadRequest, class); strings.Contains(got, "CANARY") || strings.Contains(got, "SECRET_PROMPT") {
		t.Fatalf("classified summary leaked upstream body: %q", got)
	}
	if got := telemetrySummary(http.StatusBadRequest, ClassContext); !strings.Contains(got, "HTTP 400") {
		t.Fatalf("expected HTTP status hint for 400 context error, got %q", got)
	}
	if got := telemetrySummary(0, ClassNetwork); got != "upstream network error" {
		t.Fatalf("transport error must map cleanly, got %q", got)
	}
}

func anyStatusRouting() config.RoutingConfig {
	routing := config.RoutingConfig{}
	routing.FallbackOnStatuses = []string{"any"}
	return routing
}

func fiveXXRouting() config.RoutingConfig {
	routing := config.RoutingConfig{}
	routing.FallbackOnStatuses = []string{"5xx"}
	return routing
}

func TestShouldFallbackOnStatusStopsOnCancellation(t *testing.T) {
	routing := anyStatusRouting()
	if shouldFallbackOnStatus(routing, statusClientClosedRequest, context.Canceled) {
		t.Fatal("client cancellation must never walk the fallback list")
	}
	if !shouldFallbackOnStatus(routing, 0, errors.New("boom")) {
		t.Fatal("transport error must still fail over")
	}
}

func TestShouldFallbackOnStatusContextOverflowVsModeration(t *testing.T) {
	routing := fiveXXRouting()
	ctxErr := upstreamFailure(http.StatusBadRequest, "exceed_context_size_error")
	if !shouldFallbackOnStatus(routing, http.StatusBadRequest, ctxErr) {
		t.Fatal("context overflow must fail over even when 400 is not fallback-worthy")
	}
	modErr := upstreamFailure(http.StatusBadRequest, "data_inspection_failed")
	if shouldFallbackOnStatus(routing, http.StatusBadRequest, modErr) {
		t.Fatal("moderation refusal must not force failover when 400 is not opted in")
	}
	if !shouldFallbackOnStatus(anyStatusRouting(), http.StatusBadRequest, modErr) {
		t.Fatal("moderation refusal should still fail over when 400/any is opted in")
	}
	thoughtErr := upstreamFailure(http.StatusBadRequest, "missing thought_signature")
	if shouldFallbackOnStatus(routing, http.StatusBadRequest, thoughtErr) {
		t.Fatal("a thought-signature rejection is not fallback-worthy by itself")
	}
}

func TestIsGoogleOpenAICompatBase(t *testing.T) {
	urls := []string{
		"https://generativelanguage.googleapis.com/v1beta/openai",
		"https://GENERATIVELANGUAGE.googleapis.com/v1beta/openai",
		"https://api.openai.com/v1",
		"http://192.168.2.165:18080/v1",
		"://broken",
	}
	wants := []bool{true, true, false, false, false}
	for i, url := range urls {
		if got := isGoogleOpenAICompatBase(url); got != wants[i] {
			t.Fatalf("%q: got %v, want %v", url, got, wants[i])
		}
	}
}
