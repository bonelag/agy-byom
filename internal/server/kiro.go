package server

// Kiro subscription executor: build a generateAssistantResponse conversation
// from the translated Anthropic request, send it with the account's sign-in,
// and translate the AWS event stream back (the port of magpie's
// internal/gateway/kiro.go).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"agy-byom/internal/auth"
	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
	"agy-byom/internal/router"
)

var kiroAuthFor = auth.KiroAuthFor

const kiroMinOutputReserve = 1024

func kiroRuntimeURL(region string) string {
	if region == "" {
		region = "us-east-1"
	}
	return "https://runtime." + region + ".kiro.dev"
}

// kiroSend posts one body to Kiro's API with the account's sign-in.
func (s *Server) kiroSend(ctx context.Context, a auth.KiroAuth, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, kiroRuntimeURL(a.Region)+"/generateAssistantResponse", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	a.Header(req.Header)
	ua := "aws-sdk-rust/1.0.0 ua/2.1 os/other lang/rust api/codewhispererstreaming#1.28.3 m/E app/AmazonQ-For-CLI md/appVersion-1.28.3-" + strings.ReplaceAll(newRequestID(), "-", "")
	for k, v := range map[string]string{
		"Content-Type":                "application/json",
		"Accept":                      "application/vnd.amazon.eventstream",
		"x-amzn-codewhisperer-optout": "true",
		"amz-sdk-invocation-id":       newRequestID(),
		"amz-sdk-request":             "attempt=1; max=1",
		"x-amzn-kiro-agent-mode":      "vibe",
		"x-amz-user-agent":            ua,
		"User-Agent":                  ua,
	} {
		req.Header.Set(k, v)
	}
	return s.httpClient.Do(req)
}

// kiroFailure is the status and message for an error Kiro answered with:
// {"message": "...", "reason": "..."}.
func kiroFailure(status int, body []byte) (int, string) {
	var e struct {
		Message string `json:"message"`
		Reason  string `json:"reason"`
	}
	msg := strings.TrimSpace(string(body))
	if json.Unmarshal(body, &e) == nil && e.Message != "" {
		msg = e.Message
		if e.Reason != "" {
			msg += " (" + e.Reason + ")"
		}
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	switch {
	case strings.Contains(msg, "CONTENT_LENGTH_EXCEEDS_THRESHOLD") || strings.Contains(strings.ToLower(msg), "input is too long"):
		return 400, "input is too long for the model's context: " + msg
	case strings.Contains(msg, "INSUFFICIENT_MODEL_CAPACITY"):
		return 503, msg
	case strings.Contains(msg, "MONTHLY_REQUEST_COUNT") || strings.Contains(msg, "USAGE_LIMIT"):
		return 429, "usage limit reached: " + msg
	}
	return status, msg
}

func formatKiroEffort(thinking bool, effort string) string {
	if !thinking {
		return ""
	}
	return fmt.Sprintf("%s (%d tokens)", effort, protocol.KiroThinkingBudget(effort))
}

// kiroContextHeadroom returns the output tokens left after the prompt and a
// small safety margin. Unknown context limits stay unconstrained.
func kiroContextHeadroom(model config.ModelConfig, approxInputTokens int) (int, bool) {
	if model.ContextWindow <= 0 || approxInputTokens <= 0 {
		return 0, false
	}
	margin := min(2048, max(256, approxInputTokens/20))
	return model.ContextWindow - approxInputTokens - margin, true
}

func clampKiroEffortToBudgetLimit(effort string, thinking bool, limit int) (string, bool) {
	if !thinking || strings.EqualFold(effort, "off") || strings.EqualFold(effort, "none") {
		return effort, thinking
	}
	usable := limit - kiroMinOutputReserve
	if protocol.KiroThinkingBudget(effort) <= usable {
		return effort, true
	}
	for _, candidate := range []string{"max", "xhigh", "high", "medium", "low"} {
		if protocol.KiroThinkingBudget(candidate) <= usable {
			return candidate, true
		}
	}
	return effort, false // No supported Kiro tier leaves visible output headroom.
}

type preparedKiroRequest struct {
	aReq     *protocol.AnthropicRequest
	modelID  string
	thinking bool
	names    map[string]string
	effort   string
}

func (p preparedKiroRequest) buildBody(profile string) ([]byte, error) {
	return protocol.BuildKiroRequest(p.aReq, p.modelID, profile, p.thinking, p.effort)
}

func resolveKiroThinkingAndEffort(target router.ResolvedTarget, aReq *protocol.AnthropicRequest, budgetLimit int, hasBudgetLimit bool) (thinking bool, names map[string]string, effort string) {
	effort = strings.ToLower(strings.TrimSpace(target.EffortOverride))
	if !strings.EqualFold(effort, "off") && !strings.EqualFold(effort, "none") && !strings.EqualFold(effort, "minimal") &&
		len(target.Model.Thinking.Efforts) > 0 && !strings.EqualFold(target.Model.Thinking.Mode, "enabled") &&
		aReq.OutputConfig != nil && strings.TrimSpace(aReq.OutputConfig.Effort) != "" {
		effort = strings.ToLower(strings.TrimSpace(aReq.OutputConfig.Effort))
	}
	if effort == "" && aReq.OutputConfig != nil {
		effort = strings.ToLower(strings.TrimSpace(aReq.OutputConfig.Effort))
	}
	if effort == "" && aReq.Thinking != nil && aReq.Thinking.BudgetTokens > 0 {
		switch b := aReq.Thinking.BudgetTokens; {
		case b <= 10000:
			effort = "low"
		case b <= 20000:
			effort = "medium"
		case b <= 30000:
			effort = "high"
		case b <= 50000:
			effort = "xhigh"
		case b <= 60000:
			effort = "max"
		default:
			effort = "ultra"
		}
	}
	m := strings.ToLower(target.Model.ID)
	claudeOrAuto := strings.Contains(m, "claude") || m == "auto"
	thinkingDisabled := aReq.Thinking != nil && aReq.Thinking.Type == "disabled"
	thinking = claudeOrAuto && target.Model.Reasoning && !strings.EqualFold(target.Model.Thinking.Mode, "off") && !strings.EqualFold(target.Model.Thinking.Mode, "none") &&
		!thinkingDisabled && !strings.EqualFold(effort, "off") && !strings.EqualFold(effort, "none") && !strings.EqualFold(effort, "minimal") &&
		(aReq.Thinking != nil || (effort != "" && effort != "low"))
	if thinking && effort == "" {
		effort = "medium"
	}
	if hasBudgetLimit {
		effort, thinking = clampKiroEffortToBudgetLimit(effort, thinking, budgetLimit)
	}
	names = protocol.KiroToolNames(aReq)
	return thinking, names, effort
}

// kiroRequestFor builds the Kiro body for a translated Anthropic request.
func kiroRequestFor(target router.ResolvedTarget, aReq *protocol.AnthropicRequest, profile string) (body []byte, thinking bool, names map[string]string, effort string, err error) {
	return kiroRequestForWithLimit(target, aReq, profile, 0, false)
}

func kiroRequestForWithLimit(target router.ResolvedTarget, aReq *protocol.AnthropicRequest, profile string, budgetLimit int, hasBudgetLimit bool) (body []byte, thinking bool, names map[string]string, effort string, err error) {
	thinking, names, effort = resolveKiroThinkingAndEffort(target, aReq, budgetLimit, hasBudgetLimit)
	body, err = protocol.BuildKiroRequest(aReq, target.Model.ID, profile, thinking, effort)
	return body, thinking, names, effort, err
}

// prepareKiroRequest translates the Gemini request to Anthropic once and
// resolves Kiro thinking/effort/tool names so 403 token-refresh retries can
// rebuild the Kiro wire body without re-translating.
func prepareKiroRequest(target router.ResolvedTarget, gReq *protocol.GeminiRequest, isStream bool, approxInputTokens int) (preparedKiroRequest, error) {
	if !target.Model.Reasoning || strings.EqualFold(target.Model.Thinking.Mode, "off") || strings.EqualFold(target.Model.Thinking.Mode, "none") {
		target.EffortOverride = ""
	}
	aReq, err := protocol.GeminiToAnthropic(gReq, protocol.TranslateOptions{
		Model:             target.Model,
		Stream:            isStream,
		EffortOverride:    target.EffortOverride,
		PromptCache:       false,
		ApproxInputTokens: approxInputTokens,
	})
	if err != nil {
		return preparedKiroRequest{}, err
	}
	if !target.Model.Reasoning || strings.EqualFold(target.Model.Thinking.Mode, "off") || strings.EqualFold(target.Model.Thinking.Mode, "none") {
		return preparedKiroRequest{
			aReq:    aReq,
			modelID: target.Model.ID,
			names:   protocol.KiroToolNames(aReq),
		}, nil
	}

	gen := gReq.GenerationConfig
	hasExplicitBudget := target.Model.Thinking.BudgetTokens > 0 ||
		(gen != nil && gen.ThinkingConfig != nil && gen.ThinkingConfig.ThinkingBudget > 0)
	if target.EffortOverride == "" && aReq.OutputConfig == nil && aReq.Thinking != nil && aReq.Thinking.Type == "enabled" && !hasExplicitBudget {
		effort := ""
		if gen != nil && gen.ThinkingConfig != nil {
			effort = strings.ToLower(strings.TrimSpace(gen.ThinkingConfig.ThinkingLevel))
		}
		if effort == "" {
			effort = strings.ToLower(strings.TrimSpace(target.Model.Thinking.DefaultLevel))
		}
		if effort == "" {
			effort = "high"
		}
		switch effort {
		case "low", "medium", "high", "xhigh", "max", "ultra":
			target.EffortOverride = effort
		}
	}

	budgetLimit, hasBudgetLimit := kiroContextHeadroom(target.Model, approxInputTokens)
	if gen != nil && gen.MaxOutputTokens > 0 && (!hasBudgetLimit || aReq.MaxTokens < budgetLimit) {
		budgetLimit, hasBudgetLimit = aReq.MaxTokens, true
	}
	thinking, names, effort := resolveKiroThinkingAndEffort(target, aReq, budgetLimit, hasBudgetLimit)
	return preparedKiroRequest{
		aReq:     aReq,
		modelID:  target.Model.ID,
		thinking: thinking,
		names:    names,
		effort:   effort,
	}, nil
}

// kiroRequestFromGemini retains effort-level intent when GeminiToAnthropic has
// to translate it to a provider-specific token budget for Anthropic enabled mode.
// Explicit budgets still use Kiro's tier mapping, subject to request limits.
func kiroRequestFromGemini(target router.ResolvedTarget, gReq *protocol.GeminiRequest, isStream bool, profile string, approxTokens ...int) (body []byte, thinking bool, names map[string]string, effort string, err error) {
	var approxInputTokens int
	if len(approxTokens) > 0 {
		approxInputTokens = approxTokens[0]
	}
	prep, err := prepareKiroRequest(target, gReq, isStream, approxInputTokens)
	if err != nil {
		return nil, false, nil, "", err
	}
	body, err = prep.buildBody(profile)
	return body, prep.thinking, prep.names, prep.effort, err
}

func (s *Server) executeKiroTarget(
	ctx context.Context,
	w http.ResponseWriter,
	gReq *protocol.GeminiRequest,
	target router.ResolvedTarget,
	isStream bool,
	wantSSE bool,
	actualEffort *string,
	approxTokens ...int,
) (int, int64, protocol.UsageSnapshot, error) {
	var approxInputTokens int
	if len(approxTokens) > 0 {
		approxInputTokens = approxTokens[0]
	}
	apiKey := target.Provider.APIKey.Expose()
	reqStart := time.Now()

	a, err := kiroAuthFor(ctx, apiKey, false)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return upstreamContextStatus(ctxErr), 0, protocol.UsageSnapshot{}, ctxErr
		}
		return http.StatusUnauthorized, 0, protocol.UsageSnapshot{}, fmt.Errorf("Kiro: %w", err)
	}
	prep, err := prepareKiroRequest(target, gReq, isStream, approxInputTokens)
	if err != nil {
		return http.StatusBadRequest, 0, protocol.UsageSnapshot{}, err
	}
	body, err := prep.buildBody(a.Profile)
	if err != nil {
		return http.StatusBadRequest, 0, protocol.UsageSnapshot{}, err
	}
	thinking, names, effort := prep.thinking, prep.names, prep.effort
	if actualEffort != nil {
		*actualEffort = formatKiroEffort(thinking, effort)
	}
	res, err := s.kiroSend(ctx, a, body)
	if err == nil && res.StatusCode == http.StatusForbidden {
		// an expired or revoked token: refreshed, it goes once more
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		_ = res.Body.Close()
		a, err = kiroAuthFor(ctx, apiKey, true)
		if err == nil {
			body, err = prep.buildBody(a.Profile)
			if err == nil {
				res, err = s.kiroSend(ctx, a, body)
			}
		}
	}
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return upstreamContextStatus(ctxErr), 0, protocol.UsageSnapshot{}, ctxErr
		}
		return http.StatusBadGateway, 0, protocol.UsageSnapshot{}, fmt.Errorf("Kiro: %w", err)
	}
	if res.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		_ = res.Body.Close()
		status, msg := kiroFailure(res.StatusCode, b)
		return status, 0, protocol.UsageSnapshot{}, errors.New("Kiro: " + msg)
	}
	defer res.Body.Close()

	// Unary response
	if !isStream {
		ttft := time.Since(reqStart).Milliseconds()
		aResp, err := protocol.KiroStreamToAnthropic(ctx, res.Body, target.Model.ID, thinking, names, target.Model.ContextWindow)
		if err != nil || ctx.Err() != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return upstreamContextStatus(ctxErr), ttft, protocol.UsageSnapshot{}, ctxErr
			}
			return http.StatusBadGateway, ttft, protocol.UsageSnapshot{}, fmt.Errorf("Kiro: %w", err)
		}
		gResp, usage := protocol.AnthropicUnaryToGemini(aResp, target.Ref, protocol.NewToolResponseContext(gReq))
		w.Header().Set("X-BYOM-Provider", target.Provider.ID)
		w.Header().Set("X-BYOM-Model", target.Model.ID)
		w.Header().Set("X-BYOM-Route", target.Reason)
		writeJSON(w, http.StatusOK, gResp)
		return http.StatusOK, ttft, usage, nil
	}

	// Streaming response
	flusher, _ := w.(http.Flusher)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-BYOM-Provider", target.Provider.ID)
	w.Header().Set("X-BYOM-Model", target.Model.ID)
	w.Header().Set("X-BYOM-Route", target.Reason)
	if wantSSE {
		w.Header().Set("Content-Type", "text/event-stream")
	} else {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(http.StatusOK)

	var firstChunk bool
	var ttftMs int64
	var arrayStarted bool

	if !wantSSE {
		_, _ = io.WriteString(w, "[")
	}

	pr, pw := io.Pipe()
	go func() {
		serr := protocol.KiroStreamToAnthropicSSE(ctx, res.Body, pw, target.Model.ID, thinking, names, target.Model.ContextWindow)
		_ = pw.CloseWithError(serr)
	}()

	usage, streamErr := protocol.StreamAnthropicToGemini(pr, target.Ref, func(chunk *protocol.GeminiResponse) error {
		if !firstChunk {
			firstChunk = true
			ttftMs = time.Since(reqStart).Milliseconds()
		}
		b, err := json.Marshal(chunk)
		if err != nil {
			return err
		}
		if wantSSE {
			if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
				return err
			}
		} else {
			if arrayStarted {
				if _, err := io.WriteString(w, ",\n"); err != nil {
					return err
				}
			}
			arrayStarted = true
			if _, err := w.Write(b); err != nil {
				return err
			}
		}
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	}, protocol.NewToolResponseContext(gReq))
	_ = pr.Close()

	if !wantSSE && streamErr == nil {
		_, _ = io.WriteString(w, "]")
		if flusher != nil {
			flusher.Flush()
		}
	}
	if streamErr != nil {
		return http.StatusOK, ttftMs, usage, fmt.Errorf("%w: %v", errStreamCommitted, streamErr)
	}
	return http.StatusOK, ttftMs, usage, nil
}

// kiroProbe runs one unary round through Kiro for provider/tool tests.
func (s *Server) kiroProbe(ctx context.Context, prov config.ProviderConfig, modelID string, aReq *protocol.AnthropicRequest) (*protocol.GeminiResponse, int, int64, protocol.UsageSnapshot, error) {
	names := protocol.KiroToolNames(aReq)
	thinking := false
	apiKey := prov.APIKey.Expose()
	start := time.Now()
	a, err := auth.KiroAuthFor(ctx, apiKey, false)
	if err != nil {
		return nil, 0, time.Since(start).Milliseconds(), protocol.UsageSnapshot{}, err
	}
	body, err := protocol.BuildKiroRequest(aReq, modelID, a.Profile, thinking, "")
	if err != nil {
		return nil, 0, 0, protocol.UsageSnapshot{}, err
	}
	res, err := s.kiroSend(ctx, a, body)
	if err == nil && res.StatusCode == http.StatusForbidden {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		_ = res.Body.Close()
		a, err = auth.KiroAuthFor(ctx, apiKey, true)
		if err == nil {
			body, err = protocol.BuildKiroRequest(aReq, modelID, a.Profile, thinking, "")
			if err == nil {
				res, err = s.kiroSend(ctx, a, body)
			}
		}
	}
	if err != nil {
		return nil, 0, time.Since(start).Milliseconds(), protocol.UsageSnapshot{}, err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		status, msg := kiroFailure(res.StatusCode, b)
		return nil, status, time.Since(start).Milliseconds(), protocol.UsageSnapshot{}, errors.New("Kiro: " + msg)
	}
	aResp, err := protocol.KiroStreamToAnthropic(ctx, res.Body, modelID, thinking, names, 200000)
	if err != nil {
		return nil, res.StatusCode, time.Since(start).Milliseconds(), protocol.UsageSnapshot{}, err
	}
	gResp, usage := protocol.AnthropicUnaryToGemini(aResp, modelID)
	return gResp, res.StatusCode, time.Since(start).Milliseconds(), usage, nil
}
