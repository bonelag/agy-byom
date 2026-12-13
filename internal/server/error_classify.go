package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"agy-byom/internal/protocol"
)

// ErrorClass is a stable, coarse bucket for an upstream failure. The goal is
// telling quota exhaustion apart from auth problems, context overflow,
// moderation blocks, protocol bugs and plain network faults -- not mirroring
// each provider's own error taxonomy.
type ErrorClass string

const (
	ClassQuota      ErrorClass = "QUOTA"
	ClassAuth       ErrorClass = "AUTH"
	ClassThoughtSig ErrorClass = "THOUGHT_SIG"
	ClassContext    ErrorClass = "CONTEXT"
	ClassModeration ErrorClass = "MODERATION"
	ClassToolProto  ErrorClass = "TOOL_PROTO"
	ClassNotFound   ErrorClass = "NOT_FOUND"
	ClassCanceled   ErrorClass = "CANCELED"
	ClassTimeout    ErrorClass = "TIMEOUT"
	ClassNetwork    ErrorClass = "NETWORK"
	ClassBadRequest ErrorClass = "BAD_REQUEST"
	ClassUpstream   ErrorClass = "UPSTREAM"
)

// statusClientClosedRequest (499) mirrors nginx' non-standard code for "the
// client went away before we answered". It is never forwarded upstream; it only
// keeps a cancellation distinguishable from a real gateway timeout.
const statusClientClosedRequest = 499

// upstreamContextStatus maps a context error to the status the caller should
// see, so a canceled request stops looking like a 504 gateway failure.
func upstreamContextStatus(err error) int {
	if errors.Is(err, context.Canceled) {
		return statusClientClosedRequest
	}
	return http.StatusGatewayTimeout
}

var contextOverflowSignals = []string{
	"exceed_context_size_error",
	"context_length_exceeded",
	"maximum context length",
	"exceeds the available context size",
	"prompt is too long",
	"too many tokens",
	"input is too long",
}

var moderationSignals = []string{
	"data_inspection_failed",
	"content_filter",
	"content_policy_violation",
	"inappropriate content",
	"flagged by the safety",
	"responsible ai",
}

var thoughtSignatureSignals = []string{
	"thought_signature",
	"thought signature",
}

var toolProtocolSignals = []string{
	"tool call id",
	"tool_use_id",
	"tool_call_id",
	"not found in map",
}

var quotaSignals = []string{
	"resource_exhausted",
	"resource has been exhausted",
	"quota",
	"rate limit",
	"rate_limit",
	"too many requests",
	"insufficient balance",
	"insufficient_quota",
	"credits",
}

var networkSignals = []string{
	"upstream network error",
	"no such host",
	"connection refused",
	"connection reset",
	"actively refused",
	"forcibly closed",
	"broken pipe",
	"eof",
	"tls handshake",
	"i/o timeout",
	"socket hang up",
}

func containsAny(haystack string, needles []string) bool {
	for _, n := range needles {
		if strings.Contains(haystack, n) {
			return true
		}
	}
	return false
}

// parseUpstreamErrorMessage extracts the human-readable message from an upstream
// error body. Providers wrap the same sentence in a dozen shapes: a bare
// {"error":{"message":...}}, a one-element JSON array of that object (Google),
// an SSE “data: {...}“ line, or plain text. Truncating the raw body by bytes
// (the old behaviour) cut JSON mid-token and produced messages like `"statu`.
func parseUpstreamErrorMessage(raw string) string {
	body := strings.TrimSpace(raw)
	if body == "" {
		return ""
	}
	// Strip the transport prefix added by the execute*Target helpers.
	if idx := strings.LastIndex(body, "upstream HTTP "); idx >= 0 {
		if sep := strings.Index(body[idx:], ": "); sep >= 0 {
			body = strings.TrimSpace(body[idx+sep+2:])
		}
	}
	if strings.HasPrefix(body, "data:") {
		body = strings.TrimSpace(strings.TrimPrefix(body, "data:"))
	}
	if msg := messageFromJSON(body); msg != "" {
		return clipMessage(msg)
	}
	return clipMessage(collapseWhitespace(body))
}

func messageFromJSON(body string) string {
	var single struct {
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &single); err == nil && len(single.Error) > 0 {
		if msg := messageFromErrorField(single.Error); msg != "" {
			return msg
		}
	}
	var list []struct {
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &list); err == nil {
		for _, item := range list {
			if msg := messageFromErrorField(item.Error); msg != "" {
				return msg
			}
		}
	}
	return ""
}

func messageFromErrorField(field json.RawMessage) string {
	var obj struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(field, &obj); err == nil && strings.TrimSpace(obj.Message) != "" {
		return obj.Message
	}
	var text string
	if err := json.Unmarshal(field, &text); err == nil {
		return text
	}
	return ""
}

func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

const maxSummaryLen = 220

func clipMessage(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxSummaryLen {
		return s
	}
	cut := maxSummaryLen
	if idx := strings.LastIndexAny(s[:cut], " "); idx > 60 {
		cut = idx
	}
	return strings.TrimRight(s[:cut], " ,.;:") + "..."
}

// telemetrySummary is the only entry point persisted telemetry may use for an
// upstream message. It maps each failure class to a fixed, sanitized label so
// raw upstream text (which may echo prompts or credentials) never reaches
// metrics.json or errors.jsonl.
func telemetrySummary(statusCode int, class ErrorClass) string {
	var label string
	switch class {
	case ClassCanceled:
		return "client canceled the request"
	case ClassTimeout:
		label = "upstream timeout"
	case ClassNetwork:
		return "upstream network error"
	case ClassContext:
		label = "context window exceeded"
	case ClassModeration:
		label = "moderation refusal"
	case ClassThoughtSig:
		label = "missing thought signature"
	case ClassToolProto:
		label = "tool protocol mismatch"
	case ClassQuota:
		label = "quota or rate limit exceeded"
	default:
		if statusCode >= 400 {
			return fmt.Sprintf("upstream HTTP %d", statusCode)
		}
		return "upstream request failed"
	}
	if statusCode >= 400 {
		return fmt.Sprintf("%s (HTTP %d)", label, statusCode)
	}
	return label
}

// classifyUpstreamError buckets a failed attempt. isContextOverflow and
// isModeration are returned separately because they must trigger a failover
// without tripping the provider circuit breaker: the prompt is too big or was
// refused, and retrying the same provider later changes nothing.
func classifyUpstreamError(statusCode int, callErr error) (class ErrorClass, summary string, isContextOverflow bool, isModeration bool) {
	if callErr == nil {
		return ClassUpstream, "", false, false
	}
	summary = parseUpstreamErrorMessage(callErr.Error())
	if summary == "" {
		summary = clipMessage(collapseWhitespace(callErr.Error()))
	}
	hay := strings.ToLower(callErr.Error())

	switch {
	case errors.Is(callErr, context.Canceled):
		return ClassCanceled, "client canceled the request", false, false
	case errors.Is(callErr, context.DeadlineExceeded):
		return ClassTimeout, "deadline exceeded before the upstream answered", false, false
	case errors.Is(callErr, protocol.ErrContextBudgetExceeded):
		return ClassContext, summary, true, false
	case containsAny(hay, contextOverflowSignals):
		return ClassContext, summary, true, false
	case containsAny(hay, moderationSignals):
		return ClassModeration, summary, false, true
	case containsAny(hay, thoughtSignatureSignals):
		return ClassThoughtSig, summary, false, false
	case containsAny(hay, toolProtocolSignals):
		return ClassToolProto, summary, false, false
	case statusCode == 429 || containsAny(hay, quotaSignals):
		return ClassQuota, summary, false, false
	case statusCode == 401 || statusCode == 403 || strings.Contains(hay, "permission_denied") || strings.Contains(hay, "unauthenticated"):
		return ClassAuth, summary, false, false
	case statusCode == 404 || strings.Contains(hay, "not_found"):
		return ClassNotFound, summary, false, false
	case statusCode == 408 || statusCode == 504:
		return ClassTimeout, summary, false, false
	case statusCode == 0 || statusCode == 502 || statusCode == 503 || containsAny(hay, networkSignals):
		return ClassNetwork, summary, false, false
	case statusCode == 400:
		return ClassBadRequest, summary, false, false
	}
	return ClassUpstream, summary, false, false
}

// formatUserFacingError renders one line that answers: what failed, where, and
// whether the fallback chain was involved. The upstream body itself is kept
// out of the header -- only the parsed sentence survives.
func formatUserFacingError(role, rootRef string, class ErrorClass, status int, summary string, attempts, skippedBreaker, skippedContext int) string {
	parts := []string{string(class)}
	if status > 0 {
		parts = append(parts, fmt.Sprintf("%d", status))
	}
	header := "[" + strings.Join(parts, " ") + " | " + role
	if rootRef != "" {
		header += " | " + rootRef
	}
	header += "]"
	if strings.TrimSpace(summary) != "" {
		header += " " + summary
	}
	var tail []string
	if attempts > 1 {
		tail = append(tail, fmt.Sprintf("%d attempts", attempts))
	}
	if skippedBreaker > 0 {
		tail = append(tail, fmt.Sprintf("%d skipped (breaker open)", skippedBreaker))
	}
	if skippedContext > 0 {
		tail = append(tail, fmt.Sprintf("%d skipped (context too small)", skippedContext))
	}
	if len(tail) > 0 {
		header += " (fallback: " + strings.Join(tail, ", ") + ")"
	}
	return header
}
