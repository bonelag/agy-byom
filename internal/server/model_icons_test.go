package server

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"agy-byom/internal/config"
)

func TestResolveModelIconSlug(t *testing.T) {
	cases := []struct {
		name     string
		provider config.ProviderConfig
		model    config.ModelConfig
		want     string
	}{
		{
			name:     "chatgpt subscription model",
			provider: config.ProviderConfig{ID: "chatgpt-sub", Name: "ChatGPT Subscription", AuthType: "chatgpt-oauth"},
			model:    config.ModelConfig{ID: "gpt-6.3-astra", Name: "GPT-6.3-Astra"},
			want:     "openai",
		},
		{
			name:     "deepseek model behind custom openai-compatible proxy",
			provider: config.ProviderConfig{ID: "openai", Name: "Custom Proxy", API: "openai-compatible", BaseURL: "https://proxy.example.com/v1"},
			model:    config.ModelConfig{ID: "deepseek-v4.1-flash", Name: "Deepseek V4.1 Flash"},
			want:     "deepseek",
		},
		{
			name:     "glm model behind custom proxy",
			provider: config.ProviderConfig{ID: "openai", Name: "Custom Proxy", API: "openai-compatible"},
			model:    config.ModelConfig{ID: "glm-5.3", Name: "GLM 5.3"},
			want:     "zai",
		},
		{
			name:     "qwen model behind custom proxy",
			provider: config.ProviderConfig{ID: "openai", Name: "Custom Proxy", API: "openai-compatible"},
			model:    config.ModelConfig{ID: "qwen3.8-flash-next", Name: "Qwen 3.8 Flash-Next"},
			want:     "qwen",
		},
		{
			name:     "claude via openrouter",
			provider: config.ProviderConfig{ID: "openrouter", Name: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1"},
			model:    config.ModelConfig{ID: "anthropic/claude-sonnet-4.5"},
			want:     "anthropic",
		},
		{
			name:     "openai o3 reasoning model",
			provider: config.ProviderConfig{ID: "openai", Name: "OpenAI"},
			model:    config.ModelConfig{ID: "o3-mini"},
			want:     "openai",
		},
		{
			name:     "kimi model",
			provider: config.ProviderConfig{ID: "kimi", Name: "Moonshot / Kimi"},
			model:    config.ModelConfig{ID: "kimi-k2.5"},
			want:     "kimi",
		},
		{
			name:     "llama model",
			provider: config.ProviderConfig{ID: "groq", Name: "Groq"},
			model:    config.ModelConfig{ID: "llama-3.3-70b-versatile"},
			want:     "meta",
		},
		{
			name:     "ollama local model fallback",
			provider: config.ProviderConfig{ID: "ollama", Name: "Ollama (Local)", BaseURL: "http://127.0.0.1:11434/v1"},
			model:    config.ModelConfig{ID: "custom-fine-tune"},
			want:     "ollama",
		},
		{
			name:     "kiro provider fallback",
			provider: config.ProviderConfig{ID: "kiro", Name: "Kiro", API: "kiro"},
			model:    config.ModelConfig{ID: "auto"},
			want:     "kiro",
		},
		{
			name:     "unknown model and provider falls back to byom",
			provider: config.ProviderConfig{ID: "custom", Name: "My Gateway", BaseURL: "https://llm.example.com/v1"},
			model:    config.ModelConfig{ID: "my-private-model"},
			want:     "byom",
		},
		{
			name:     "does not false-match substring inside word",
			provider: config.ProviderConfig{ID: "custom", Name: "Custom"},
			model:    config.ModelConfig{ID: "aclaude-like-no-wait-pro1"},
			want:     "byom",
		},
		{
			name:     "cohere org prefix on openrouter",
			provider: config.ProviderConfig{ID: "openrouter", Name: "OpenRouter"},
			model:    config.ModelConfig{ID: "cohere/command-a"},
			want:     "cohere",
		},
		{
			name:     "perplexity org prefix on openrouter",
			provider: config.ProviderConfig{ID: "openrouter", Name: "OpenRouter"},
			model:    config.ModelConfig{ID: "perplexity/r1-1776"},
			want:     "perplexity",
		},
		{
			name:     "cohere provider fallback",
			provider: config.ProviderConfig{ID: "cohere", Name: "Cohere"},
			model:    config.ModelConfig{ID: "custom-embed"},
			want:     "cohere",
		},
		{
			name:     "utf8 letter before keyword does not false-match",
			provider: config.ProviderConfig{ID: "custom", Name: "Custom"},
			model:    config.ModelConfig{ID: "custom", Name: "äclaude"},
			want:     "byom",
		},
		{
			name:     "ipv6 loopback matches local icon",
			provider: config.ProviderConfig{ID: "local", Name: "Local Server", BaseURL: "http://[::1]:8080/v1"},
			model:    config.ModelConfig{ID: "custom-model"},
			want:     "local",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveModelIconSlug(tc.provider, tc.model)
			if got != tc.want {
				t.Fatalf("resolveModelIconSlug(%+v, %+v) = %q, want %q", tc.provider, tc.model, got, tc.want)
			}
		})
	}
}

func TestModelIconDetailsAndCatalogInjection(t *testing.T) {
	for slug := range modelIconSVGs {
		uri := modelIconDataURI(slug)
		const prefix = "data:image/svg+xml;base64,"
		if !strings.HasPrefix(uri, prefix) {
			t.Fatalf("slug %q invalid data URI prefix: %q", slug, uri)
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(uri, prefix))
		if err != nil {
			t.Fatalf("slug %q invalid base64: %v", slug, err)
		}
		svg := string(raw)
		if !strings.Contains(svg, "<svg") || strings.Contains(svg, "currentColor") {
			t.Fatalf("slug %q produced invalid or currentColor SVG", slug)
		}
		lower := strings.ToLower(svg)
		if strings.Contains(lower, `fill="#ffffff"`) || strings.Contains(lower, `fill="#fff"`) || strings.Contains(lower, `fill="white"`) {
			t.Fatalf("slug %q uses pure white fill which is invisible in Light Mode", slug)
		}
	}

	cfg := config.DefaultConfig()
	cfg.Providers = []config.ProviderConfig{
		{
			ID:       "openai",
			Name:     "Proxy",
			Enabled:  true,
			API:      "openai-compatible",
			AuthType: "bearer",
			BaseURL:  "https://api.example.com/v1",
			APIKey:   config.NewSecret("k"),
			Models: []config.ModelConfig{
				{ID: "deepseek-v4.1-flash", Name: "Deepseek V4.1 Flash", Enabled: true, Reasoning: true},
			},
		},
	}
	doc := map[string]any{
		"models": map[string]any{
			"gemini-4-neon-high": map[string]any{"model": "MODEL_PLACEHOLDER_M1", "displayName": "Gemini 4 Neon (High)"},
		},
		"groupedModels": map[string]any{
			"gemini-4-neon": map[string]any{"displayName": "Gemini 4 Neon"},
		},
	}

	InjectBYOMModelsIntoCatalog(doc, cfg)
	models := doc["models"].(map[string]any)
	entry, ok := models["byom/deepseek-v4.1-flash-high"].(map[string]any)
	if !ok {
		b, _ := json.Marshal(models)
		t.Fatalf("expected byom/deepseek-v4.1-flash-high in models, got %s", b)
	}
	iconDetails, ok := entry["iconDetails"].(map[string]any)
	if !ok {
		t.Fatalf("expected iconDetails map on catalog entry, got %#v", entry["iconDetails"])
	}
	uri, _ := iconDetails["uri"].(string)
	if uri != modelIconDataURI("deepseek") {
		t.Fatalf("unexpected icon uri: got %q, want deepseek data URI", uri)
	}
}
