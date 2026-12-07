package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

var allowedAPITypes = map[string]bool{
	"anthropic-messages": true,
	"openai-compatible":  true,
	"openai-responses":   true,
	"kiro":               true, // Kiro subscription (CodeWhisperer) via kiro-cli/IDE sign-in or ksk_ key
}

var allowedAuthTypes = map[string]bool{
	"apiKey":        true,
	"bearer":        true,
	"none":          true,
	"chatgpt-oauth": true,
}

// ValidateConfig checks all structural and security invariants before persisting.
func ValidateConfig(cfg *Config) error {
	return validateConfig(cfg, true)
}

func validateConfig(cfg *Config, strictSubagentEfforts bool) error {
	if cfg == nil {
		return errors.New("config is nil")
	}
	if err := ValidateListenHost(cfg.Server.Host); err != nil {
		return err
	}
	if cfg.Server.Port < 1024 || cfg.Server.Port > 65535 {
		return fmt.Errorf("server.port must be between 1024 and 65535 (got %d)", cfg.Server.Port)
	}

	seenProviders := make(map[string]bool)
	seenAliases := make(map[string]bool)
	for i := range cfg.Providers {
		p := &cfg.Providers[i]
		p.ID = strings.TrimSpace(p.ID)
		if p.ID == "" {
			return fmt.Errorf("provider[%d]: id is required", i)
		}
		if strings.ContainsAny(p.ID, " /\t\n\r") {
			return fmt.Errorf("provider %q: id must not contain spaces or slashes", p.ID)
		}
		if seenProviders[p.ID] {
			return fmt.Errorf("duplicate provider id %q", p.ID)
		}
		seenProviders[p.ID] = true

		if p.API == "" {
			p.API = "anthropic-messages"
		}
		if !allowedAPITypes[p.API] {
			return fmt.Errorf("provider %q: unsupported api type %q", p.ID, p.API)
		}
		if p.AuthType == "siwc" {
			p.AuthType = "chatgpt-oauth"
		}
		if p.AuthType == "" {
			if p.API == "openai-compatible" || p.API == "openai-responses" {
				p.AuthType = "bearer"
			} else {
				p.AuthType = "apiKey"
			}
		}
		if !allowedAuthTypes[p.AuthType] {
			return fmt.Errorf("provider %q: unsupported auth type %q", p.ID, p.AuthType)
		}
		if p.API == "kiro" {
			// Kiro authenticates with the sign-in kiro-cli/IDE already holds,
			// or with an optional ksk_ API key; there is no user-entered URL.
			// "bearer" is what a provider switched over from an OpenAI-style
			// API keeps, and it would demand an apiKey Kiro never reads.
			switch p.AuthType {
			case "", "apiKey", "bearer":
				p.AuthType = "none"
			}
			if strings.TrimSpace(p.BaseURL) == "" {
				p.BaseURL = "https://kiro.dev"
			}
		}
		if p.AuthType == "chatgpt-oauth" {
			p.API = "openai-responses"
			if strings.TrimSpace(p.BaseURL) == "" {
				p.BaseURL = "https://api.openai.com/v1"
			}
		}
		if err := ValidateUpstreamURL(p.BaseURL, cfg.Server.AllowInsecureLAN); err != nil {
			return fmt.Errorf("provider %q: %w", p.ID, err)
		}
		if p.Enabled && p.AuthType != "none" && p.AuthType != "chatgpt-oauth" && p.APIKey.IsEmpty() {
			return fmt.Errorf("provider %q: apiKey is required when enabled", p.ID)
		}

		for j := range p.Models {
			m := &p.Models[j]
			m.ID = strings.TrimSpace(m.ID)
			if m.ID == "" {
				return fmt.Errorf("provider %q model[%d]: id is required", p.ID, j)
			}
			m.Alias = strings.TrimSpace(m.Alias)
			if m.Alias == "" {
				// Derived aliases must stay a single path segment: an ID like
				// "anthropic/claude-sonnet" would otherwise be read as
				// provider/model by the router and by Antigravity's picker.
				m.Alias = SanitizeModelAlias(m.ID)
			} else if strings.Contains(m.Alias, "/") {
				return fmt.Errorf("provider %q model %q: alias %q must not contain '/' (it would be read as provider/model)", p.ID, m.ID, m.Alias)
			}
			if seenAliases[m.Alias] {
				return fmt.Errorf("duplicate model alias %q", m.Alias)
			}
			seenAliases[m.Alias] = true
			if len(m.Inputs) == 0 {
				m.Inputs = []string{"text"}
			}
			if m.ContextWindow <= 0 {
				m.ContextWindow = 200000
			}
			if m.MaxTokens <= 0 {
				m.MaxTokens = 32768
			}
			if m.DefaultMaxOut <= 0 {
				m.DefaultMaxOut = min(16384, m.MaxTokens)
			}
			if m.DefaultMaxOut > m.MaxTokens {
				m.DefaultMaxOut = m.MaxTokens
			}
		}
	}

	knownSubagentModes := map[string]bool{
		"research": true, "browser": true, "self": true, "swarm": true,
		"image-generator": true, "run-workflow": true, "teamwork": true,
		"boost": true, "find-skills": true,
	}
	normalizedSubagentRoutes := make(map[string]SubagentRouteConfig, len(cfg.Routing.SubagentRoutes))
	seenSubagentModes := make(map[string]bool, len(cfg.Routing.SubagentRoutes))
	for mode, route := range cfg.Routing.SubagentRoutes {
		if strings.TrimSpace(mode) == "" {
			return errors.New("routing.subagentRoutes mode is required")
		}
		canonical := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(mode)), "_", "-")
		if canonical == "custom" {
			canonical = "self"
		}
		key := mode
		if knownSubagentModes[canonical] {
			key = canonical
		}
		if seenSubagentModes[key] {
			return fmt.Errorf("duplicate routing.subagentRoutes mode %q", key)
		}
		seenSubagentModes[key] = true
		if knownSubagentModes[canonical] {
			route.Model = strings.TrimSpace(route.Model)
			route.Effort = strings.ToLower(strings.TrimSpace(route.Effort))
			if strictSubagentEfforts && !IsSubagentEffortSupported(route.Effort) {
				return fmt.Errorf("routing.subagentRoutes[%q].effort has unsupported value %q", key, route.Effort)
			}
			if route.Model == "" && route.Effort == "" {
				continue
			}
		}
		normalizedSubagentRoutes[key] = route
	}
	cfg.Routing.SubagentRoutes = normalizedSubagentRoutes

	if cfg.Guardrails.MaxRequestsPerMinute < 0 {
		return errors.New("guardrails.maxRequestsPerMinute cannot be negative")
	}
	if cfg.Guardrails.MaxConcurrent < 1 {
		cfg.Guardrails.MaxConcurrent = 8
	}
	if cfg.Guardrails.BreakerFailureLimit < 1 {
		cfg.Guardrails.BreakerFailureLimit = 5
	}
	if cfg.Guardrails.BreakerCooldownSec < 5 {
		cfg.Guardrails.BreakerCooldownSec = 30
	}
	if cfg.Guardrails.MaxRetries < 0 || cfg.Guardrails.MaxRetries > 5 {
		return errors.New("guardrails.maxRetries must be between 0 and 5")
	}

	return nil
}

// SanitizeModelAlias turns an upstream model ID into the short, single-segment
// alias Antigravity's picker and the router accept: lowercase, with the
// characters that would be read as a path or a query replaced by "-".
func SanitizeModelAlias(id string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == ':', r == '-':
			return r
		default:
			return '-'
		}
	}, strings.TrimSpace(id))
}

// ValidateListenHost restricts binding strictly to loopback addresses for security.
func ValidateListenHost(host string) error {
	h := strings.TrimSpace(host)
	if h == "" {
		return errors.New("server.host is required")
	}
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return nil
	}
	ip := net.ParseIP(h)
	if ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("server.host %q rejected: agy-byom only binds to loopback (127.0.0.1 / ::1 / localhost)", host)
}

// ValidateUpstreamURL prevents SSRF and accidental plaintext key leakage.
// HTTPS is mandatory for remote hosts; HTTP is permitted only for loopback,
// or private LAN ranges when allowInsecureLAN is explicitly enabled.
func ValidateUpstreamURL(rawURL string, allowInsecureLAN bool) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return errors.New("baseUrl is required")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid baseUrl: %w", err)
	}
	if u.Host == "" {
		return errors.New("baseUrl missing host")
	}
	if u.User != nil {
		return errors.New("baseUrl must not embed credentials in URL")
	}
	scheme := strings.ToLower(u.Scheme)
	hostname := strings.ToLower(u.Hostname())

	switch scheme {
	case "https":
		// Block cloud metadata endpoints explicitly
		if isMetadataHost(hostname) {
			return fmt.Errorf("blocked metadata host %q", hostname)
		}
		return nil
	case "http":
		if hostname == "localhost" || hostname == "127.0.0.1" || hostname == "::1" {
			return nil
		}
		ip := net.ParseIP(hostname)
		if ip != nil && ip.IsLoopback() {
			return nil
		}
		if allowInsecureLAN && ip != nil && ip.IsPrivate() && !isMetadataHost(hostname) {
			return nil
		}
		return fmt.Errorf("insecure http:// rejected for %q (use https://, or localhost, or opt-in allowInsecureLan for private IPs)", hostname)
	default:
		return fmt.Errorf("unsupported URL scheme %q (only https or local http allowed)", scheme)
	}
}

func isMetadataHost(hostname string) bool {
	if hostname == "169.254.169.254" || hostname == "metadata.google.internal" || hostname == "metadata" {
		return true
	}
	ip := net.ParseIP(hostname)
	if ip != nil && ip.IsLinkLocalUnicast() {
		return true
	}
	return false
}
