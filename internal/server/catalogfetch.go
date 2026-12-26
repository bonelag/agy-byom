package server

import (
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// maxCatalogFetchClients bounds the log: Antigravity's App, IDE and agy CLI
// each identify themselves with their own User-Agent, so a handful is enough.
const maxCatalogFetchClients = 8

// CatalogFetch is the latest model-list request one client made to the
// gateway. The picker only shows BYOM models when the client asks the gateway
// for its catalog and Google answers, so this is the evidence `agy-byom
// verify` uses to tell "the App never asked" from "Google refused".
type CatalogFetch struct {
	At             time.Time `json:"at"`
	UserAgent      string    `json:"userAgent"`
	Status         int       `json:"status"`
	InjectedModels int       `json:"injectedModels"`
	Count          int       `json:"count"`
}

// catalogFetchLog keeps the latest CatalogFetch per User-Agent. The zero value
// is ready to use. It holds no prompt, token or account data.
type catalogFetchLog struct {
	mu   sync.Mutex
	byUA map[string]*CatalogFetch
}

func (l *catalogFetchLog) record(userAgent string, status, injected int, at time.Time) {
	userAgent = strings.TrimSpace(userAgent)
	if len(userAgent) > 160 {
		userAgent = userAgent[:160]
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byUA == nil {
		l.byUA = map[string]*CatalogFetch{}
	}
	entry, ok := l.byUA[userAgent]
	if !ok {
		entry = &CatalogFetch{UserAgent: userAgent}
		l.byUA[userAgent] = entry
	}
	entry.At, entry.Status, entry.InjectedModels = at, status, injected
	entry.Count++
	for len(l.byUA) > maxCatalogFetchClients {
		oldestUA := ""
		for ua, f := range l.byUA {
			if oldestUA == "" || f.At.Before(l.byUA[oldestUA].At) {
				oldestUA = ua
			}
		}
		delete(l.byUA, oldestUA)
	}
}

// list returns the log newest first.
func (l *catalogFetchLog) list() []CatalogFetch {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]CatalogFetch, 0, len(l.byUA))
	for _, f := range l.byUA {
		out = append(out, *f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}

// statusCapture remembers the status code a handler wrote.
type statusCapture struct {
	http.ResponseWriter
	status int
}

func (c *statusCapture) WriteHeader(code int) {
	if c.status == 0 {
		c.status = code
	}
	c.ResponseWriter.WriteHeader(code)
}

func (c *statusCapture) Write(b []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	return c.ResponseWriter.Write(b)
}

func (c *statusCapture) Unwrap() http.ResponseWriter { return c.ResponseWriter }

func (c *statusCapture) code() int {
	if c.status == 0 {
		return http.StatusOK
	}
	return c.status
}

func (s *Server) handleCatalogFetches(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"gatewayStartedAt": s.startedAt.Format(time.RFC3339),
		"fetches":          s.catalogFetches.list(),
	})
}
