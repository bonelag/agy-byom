package server

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"agy-byom/internal/version"
)

const openCodeGoSessionHeader = "x-opencode-session"

func isOpenCodeGoChat(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil ||
		!strings.EqualFold(u.Hostname(), "opencode.ai") || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	switch u.EscapedPath() {
	case "/zen/go/v1/chat/completions", "/inference/go/v1/chat/completions", "/inference/go/openai/v1/chat/completions":
		return true
	default:
		return false
	}
}

func openCodeGoSession(u *url.URL, providerID, sessionID string) string {
	if !isOpenCodeGoChat(u) {
		return ""
	}
	if sid := strings.TrimSpace(sessionID); sid != "" {
		digest := sha256.Sum256([]byte("agy-byom/opencode-go\x00" + providerID + "\x00" + sid))
		return fmt.Sprintf("agy-%x", digest[:16])
	}
	// A request without conversation context (including a Studio probe) gets
	// its own ID. Never fold unrelated requests into a provider-wide session.
	return "agy-" + rand.Text()
}

func applyOpenCodeGoHeaders(req *http.Request, session string) {
	if session != "" {
		req.Header.Set(openCodeGoSessionHeader, session)
		req.Header.Set("User-Agent", "agy-byom/"+version.Version)
	}
}
