package config

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// ValidateProxyURL validates an optional outbound proxy URL configured in server.proxyUrl.
// Supported schemes are http, https, socks5, and socks5h.
func ValidateProxyURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("invalid server.proxyUrl: malformed URL")
	}
	if u.Opaque != "" || strings.HasSuffix(u.Host, ":") {
		return errors.New("invalid server.proxyUrl: malformed host")
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	switch scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return errors.New("server.proxyUrl must use http, https, socks5, or socks5h")
	}
	hostname := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if u.Host == "" || hostname == "" {
		return errors.New("server.proxyUrl missing host")
	}
	if port := u.Port(); port != "" {
		n, perr := strconv.Atoi(port)
		if perr != nil || n < 1 || n > 65535 {
			return fmt.Errorf("server.proxyUrl has invalid port %q", port)
		}
	}
	if isMetadataHost(hostname) {
		return errors.New("server.proxyUrl cannot target a metadata host")
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("server.proxyUrl must not contain path, query, or fragment")
	}
	return nil
}

// MaskProxyURL redacts any password embedded in a proxy URL while keeping the
// scheme, username, host, and port readable for API responses and UI fields.
func MaskProxyURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "[REDACTED]"
	}
	if u.User == nil {
		return trimmed
	}
	pass, hasPass := u.User.Password()
	if !hasPass || pass == "" {
		return trimmed
	}
	return fmt.Sprintf("%s://%s:••••@%s", strings.ToLower(u.Scheme), url.User(u.User.Username()).String(), u.Host)
}

// DynamicProxyFunc returns a Transport.Proxy function that resolves the latest
// server.proxyUrl dynamically per request, always bypasses loopback targets,
// honors NO_PROXY, and falls back to http.ProxyFromEnvironment when unset.
func DynamicProxyFunc(getProxyURL func() string) func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) {
		if req == nil || req.URL == nil {
			return nil, nil
		}
		if isLoopbackTargetHost(req.URL.Hostname()) {
			return nil, nil
		}
		raw := ""
		if getProxyURL != nil {
			raw = strings.TrimSpace(getProxyURL())
		}
		if raw == "" {
			return http.ProxyFromEnvironment(req)
		}
		if matchesNoProxyEnv(req.URL) {
			return nil, nil
		}
		u, err := url.Parse(raw)
		if err != nil {
			return nil, errors.New("invalid server.proxyUrl: malformed URL")
		}
		return u, nil
	}
}

// NewOutboundTransport constructs an outbound HTTP transport configured with
// DynamicProxyFunc and the gateway's standard connection pooling and header timeouts.
func NewOutboundTransport(getProxyURL func() string, headerTimeout time.Duration) *http.Transport {
	return &http.Transport{
		Proxy:                 DynamicProxyFunc(getProxyURL),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: headerTimeout,
	}
}

func isLoopbackTargetHost(hostname string) bool {
	h := strings.ToLower(strings.TrimSpace(hostname))
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func matchesNoProxyEnv(target *url.URL) bool {
	noProxy := os.Getenv("NO_PROXY")
	if noProxy == "" {
		noProxy = os.Getenv("no_proxy")
	}
	host, port := strings.ToLower(target.Hostname()), target.Port()
	if host == "" {
		return false
	}
	if port == "" {
		switch target.Scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}
	hostIP, _ := netip.ParseAddr(host)
	for _, entry := range strings.Split(noProxy, ",") {
		pattern := strings.ToLower(strings.TrimSpace(entry))
		if pattern == "" {
			continue
		}
		if pattern == "*" {
			return true
		}
		if prefix, err := netip.ParsePrefix(pattern); err == nil {
			if prefix.Contains(hostIP) {
				return true
			}
			continue
		}
		if patternHost, patternPort, err := net.SplitHostPort(pattern); err == nil {
			if patternPort != "" && patternPort != port {
				continue
			}
			pattern = patternHost
		}
		if strings.HasPrefix(pattern, "*.") {
			pattern = pattern[1:] // *.example.com is equivalent to .example.com.
		}
		if ip, err := netip.ParseAddr(pattern); err == nil {
			if hostIP.IsValid() && ip.Unmap() == hostIP.Unmap() {
				return true
			}
			continue
		}
		if hostIP.IsValid() || pattern == "" || pattern == "." {
			continue
		}
		if strings.HasPrefix(pattern, ".") {
			if strings.HasSuffix(host, pattern) {
				return true
			}
		} else if host == pattern || strings.HasSuffix(host, "."+pattern) {
			return true
		}
	}
	return false
}
