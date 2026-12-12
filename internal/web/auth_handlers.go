package web

import (
	"log"
	"net/http"
	"strings"
	"time"
)

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !s.auth.enabled() {
		writeError(w, http.StatusServiceUnavailable, "discord login is not configured")
		return
	}
	state, err := randomToken(32)
	if err != nil {
		log.Printf("create oauth state failed: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to start login")
		return
	}
	if !s.auth.rememberState(state) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "too many pending logins; try again shortly")
		return
	}
	s.auth.setCookie(w, stateCookieName, s.auth.signedValue(state), time.Now().Add(stateTTL))
	http.Redirect(w, r, s.auth.loginURL(state), http.StatusFound)
}

func (s *Server) handleCallback(w http.ResponseWriter, r *http.Request) {
	if !s.auth.enabled() {
		writeError(w, http.StatusServiceUnavailable, "discord login is not configured")
		return
	}
	// Set before any error or redirect commits the response.
	s.auth.clearCookie(w, stateCookieName)

	if !s.auth.consumeState(r) {
		writeError(w, http.StatusBadRequest, "invalid oauth state")
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		writeError(w, http.StatusBadRequest, "missing oauth code")
		return
	}
	accessToken, err := s.auth.exchangeCode(r.Context(), code)
	if err != nil {
		log.Printf("discord token exchange failed: %v", err)
		writeError(w, http.StatusBadGateway, "discord login failed")
		return
	}
	profile, err := s.auth.fetchUser(r.Context(), accessToken)
	if err != nil {
		log.Printf("discord user lookup failed: %v", err)
		writeError(w, http.StatusBadGateway, "discord login failed")
		return
	}
	token, expires, _, known, err := s.auth.completeLogin(r.Context(), profile)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		log.Printf("login failed for discord user %s: %v", profile.ID, err)
		writeError(w, http.StatusInternalServerError, "discord login failed")
		return
	}
	s.auth.setCookie(w, sessionCookieName, token, expires)
	dest := "/"
	if !known && !s.auth.isSuperAdmin(profile.ID) {
		dest = "/access-needed"
	}
	http.Redirect(w, r, dest, http.StatusFound)
}

// handleLogout is POST-only (cross-site POSTs are refused by
// CrossOriginProtection): it revokes every session the user has.
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if sess, ok, _ := s.auth.resolveSession(r); ok {
		if err := s.auth.users.BumpSessionVersion(r.Context(), sess.UserID); err != nil {
			log.Printf("revoke sessions on logout failed for user %s: %v", sess.UserID, err)
		}
	}
	s.auth.clearCookie(w, sessionCookieName)
	http.Redirect(w, r, "/auth/login", http.StatusSeeOther)
}
