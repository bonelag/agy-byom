package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"agy-byom/internal/auth"
)

func (s *Server) handleKiroSignInStart(w http.ResponseWriter, _ *http.Request) {
	st, err := s.kiroSignIn.Start()
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, auth.ErrKiroSignInBusy) {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": err.Error(), "status": st})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": st})
}

func (s *Server) handleKiroSignInStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": s.kiroSignIn.Status()})
}

func (s *Server) handleKiroSignInCancel(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": s.kiroSignIn.Cancel()})
}

func (s *Server) handleKiroSignOut(w http.ResponseWriter, _ *http.Request) {
	s.kiroSignIn.Cancel()
	if err := auth.SignOutKiro(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	s.kiroUsage.Lock()
	s.kiroUsage.ok = false
	s.kiroUsage.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": s.kiroSignIn.Status()})
}

// handleKiroUsage reports the signed-in Kiro account's plan and live credit
// use (supporting BYOM sign-in as well as kiro-cli and Kiro IDE credentials).
// It is cached for a minute; POST asks Kiro again.
func (s *Server) handleKiroUsage(w http.ResponseWriter, r *http.Request) {
	s.kiroUsage.Lock()
	defer s.kiroUsage.Unlock()
	if r.Method != http.MethodPost && s.kiroUsage.ok && time.Since(s.kiroUsage.at) < time.Minute {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "signedIn": true, "account": s.kiroUsage.acct})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	acct, err := auth.KiroUsage(ctx, "")
	if err != nil {
		if !auth.KiroSignedIn() && strings.Contains(err.Error(), "Kiro isn't signed in") {
			s.kiroUsage.ok = false
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "signedIn": false})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "signedIn": true, "error": err.Error()})
		return
	}
	s.kiroUsage.at, s.kiroUsage.acct, s.kiroUsage.ok = time.Now(), acct, true
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "signedIn": true, "account": acct})
}
