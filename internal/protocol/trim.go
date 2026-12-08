package protocol

import (
	"encoding/json"
	"errors"
	"strings"

	"agy-byom/internal/config"
)

var ErrContextBudgetExceeded = errors.New("request exceeds model context window")

// TrimGeminiContext drops older atomic turns via a shallow request copy when
// the estimated request exceeds target's budget. Under-budget requests return req
// unchanged with zero marshaling or allocation.
func TrimGeminiContext(req *GeminiRequest, model config.ModelConfig) (*GeminiRequest, bool, error) {
	if req == nil {
		return nil, false, errors.New("empty gemini request")
	}
	if model.ContextWindow <= 0 {
		return req, false, nil
	}

	desiredOut := model.DefaultMaxOut
	if desiredOut <= 0 {
		desiredOut = 16384
	}
	if req.GenerationConfig != nil && req.GenerationConfig.MaxOutputTokens > 0 {
		desiredOut = req.GenerationConfig.MaxOutputTokens
	}
	if model.MaxTokens > 0 {
		desiredOut = min(desiredOut, model.MaxTokens)
	}
	margin := min(1024, max(0, model.ContextWindow/20))
	trimReserve := desiredOut
	if trimReserve > model.ContextWindow/2 {
		trimReserve = min(desiredOut, model.ContextWindow/4)
	}
	hardReserve := min(desiredOut, min(1024, model.ContextWindow/4))
	trimBudget := max(0, model.ContextWindow-trimReserve-margin)
	hardBudget := max(0, model.ContextWindow-hardReserve-margin)

	type group struct {
		start, end, tokens int
		drop               bool
	}
	metrics := func(contents []GeminiContent) (chars, media int) {
		for _, content := range contents {
			for _, part := range content.Parts {
				c, m := estimateGeminiPartMetrics(part, 0)
				chars += c
				media += m
			}
		}
		return chars, media
	}
	tokens := func(chars, media int) int {
		if chars > 0 {
			return max(1, chars/4) + media*1024
		}
		return media * 1024
	}
	fixedChars, fixedMedia := 0, 0
	if sys := req.EffectiveSystem(); sys != nil {
		fixedChars, fixedMedia = metrics([]GeminiContent{*sys})
	}
	if prompt := strings.TrimSpace(model.SystemPrompt); prompt != "" {
		fixedChars += len(prompt)
	}
	if len(req.Tools) > 0 {
		if tools, err := json.Marshal(req.Tools); err == nil {
			fixedChars += len(tools)
		}
	}
	total := tokens(fixedChars, fixedMedia)
	groups := make([]group, 0, len(req.Contents))
	for i := 0; i < len(req.Contents); {
		start := i
		content := req.Contents[i]
		i++
		hasCall := false
		if normalizeRole(content.Role) == "assistant" {
			for _, part := range content.Parts {
				hasCall = hasCall || part.FunctionCall != nil
			}
		}
		if hasCall {
			for i < len(req.Contents) {
				r := normalizeRole(req.Contents[i].Role)
				if r != "user" && r != "assistant" {
					break
				}
				hasResponse := false
				for _, part := range req.Contents[i].Parts {
					hasResponse = hasResponse || part.FunctionResponse != nil
				}
				if !hasResponse {
					break
				}
				i++
			}
		}
		chars, media := metrics(req.Contents[start:i])
		n := tokens(chars, media)
		groups = append(groups, group{start: start, end: i, tokens: n})
		total += n
	}
	if total <= trimBudget {
		return req, false, nil
	}
	dropped := false
	for i := 1; i+1 < len(groups) && total > trimBudget; i++ {
		groups[i].drop = true
		dropped = true
		total -= groups[i].tokens
	}
	if len(groups) > 1 && total > trimBudget {
		groups[0].drop = true
		dropped = true
		total -= groups[0].tokens
	}
	if total > hardBudget {
		return nil, false, ErrContextBudgetExceeded
	}
	if !dropped {
		return req, false, nil
	}
	contents := make([]GeminiContent, 0, len(req.Contents))
	for _, g := range groups {
		if !g.drop {
			contents = append(contents, req.Contents[g.start:g.end]...)
		}
	}
	clone := *req
	clone.Contents = contents
	return &clone, true, nil
}
