package web

import (
	"io/fs"
	"log"
	"net/http"
	"strings"
	"time"
)

// handleLogin is the sign-in entry: a chooser page when both providers are
// configured, otherwise straight to the one that is.
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	discord, eve := s.auth.enabled(r), s.auth.eveEnabled(r)
	switch {
	case discord && eve:
		page, err := fs.ReadFile(s.deps.Static, "login.html")
		if err != nil {
			log.Printf("read login.html: %v", err)
			http.Error(w, "page unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(page)
	case discord:
		s.handleDiscordLogin(w, r)
	case eve:
		s.handleEVELogin(w, r)
	default:
		writeError(w, http.StatusServiceUnavailable, "login is not configured")
	}
}

// startOAuth sets the state cookie and redirects to the provider's authorize
// URL built from the state.
func (s *Server) startOAuth(w http.ResponseWriter, r *http.Request, authorizeURL func(r *http.Request, state string) string) {
	state, cookie, err := s.auth.newState()
	if err != nil {
		log.Printf("create oauth state failed: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to start login")
		return
	}
	s.auth.setCookie(w, r, stateCookieName, cookie, time.Now().Add(stateTTL))
	http.Redirect(w, r, authorizeURL(r, state), http.StatusFound)
}

func (s *Server) handleDiscordLogin(w http.ResponseWriter, r *http.Request) {
	if !s.auth.enabled(r) {
		writeError(w, http.StatusServiceUnavailable, "discord login is not configured")
		return
	}
	s.startOAuth(w, r, s.auth.loginURL)
}

func (s *Server) handleEVELogin(w http.ResponseWriter, r *http.Request) {
	if !s.auth.eveEnabled(r) {
		writeError(w, http.StatusServiceUnavailable, "eve login is not configured")
		return
	}
	s.startOAuth(w, r, s.auth.eveLoginURL)
}

// oauthCallbackPrelude is the start of every OAuth callback: it clears the
// state and return cookies, checks the state, and returns the code. On
// failure it has already written the 400 response.
func (s *Server) oauthCallbackPrelude(w http.ResponseWriter, r *http.Request) (code string, ok bool) {
	// Set before any error or redirect commits the response.
	s.auth.clearCookie(w, r, stateCookieName)
	s.auth.clearCookie(w, r, returnCookieName)
	s.auth.clearCookie(w, r, linkCookieName)

	if !s.auth.checkState(r) {
		writeError(w, http.StatusBadRequest, "invalid oauth state")
		return "", false
	}
	code = strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		writeError(w, http.StatusBadRequest, "missing oauth code")
		return "", false
	}
	return code, true
}

func (s *Server) handleCallback(w http.ResponseWriter, r *http.Request) {
	if !s.auth.enabled(r) {
		writeError(w, http.StatusServiceUnavailable, "discord login is not configured")
		return
	}
	code, ok := s.oauthCallbackPrelude(w, r)
	if !ok {
		return
	}
	accessToken, err := s.auth.exchangeCode(r.Context(), code, s.auth.redirectURL(r))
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
	s.finishLogin(w, r, "discord", profile.profile())
}

func (s *Server) handleEVECallback(w http.ResponseWriter, r *http.Request) {
	if !s.auth.eveEnabled(r) {
		writeError(w, http.StatusServiceUnavailable, "eve login is not configured")
		return
	}
	code, ok := s.oauthCallbackPrelude(w, r)
	if !ok {
		return
	}
	accessToken, err := s.auth.eveExchangeCode(r.Context(), code)
	if err != nil {
		log.Printf("eve login failed: %v", err)
		writeError(w, http.StatusBadGateway, "eve login failed")
		return
	}
	profile, err := parseEVEToken(accessToken, s.auth.cfg.EVEClientID, time.Now())
	if err != nil {
		log.Printf("eve login failed: %v", err)
		writeError(w, http.StatusBadGateway, "eve login failed")
		return
	}
	s.finishLogin(w, r, "eve", profile)
}

// finishLogin records a verified profile, sets the session cookie and
// redirects: to the wanted page, or to /access-needed for a user an admin has
// not added (super-admins excepted).
func (s *Server) finishLogin(w http.ResponseWriter, r *http.Request, provider string, profile loginProfile) {
	if acct, ok := s.linkTarget(r); ok {
		s.finishLink(w, r, provider, acct, profile)
		return
	}
	token, expires, _, known, err := s.auth.completeLogin(r.Context(), profile)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		log.Printf("login failed for %s user %s: %v", provider, profile.ID, err)
		writeError(w, http.StatusInternalServerError, provider+" login failed")
		return
	}
	s.auth.setCookie(w, r, sessionCookieName, token, expires)
	dest := "/"
	if v, ok := s.auth.readCookie(r, returnCookieName); ok {
		if p, ok := s.auth.verifySignedValue(v); ok && safeReturnPath(p) {
			dest = p
		}
	}
	if !known && !s.auth.isSuperAdmin(profile.ID) {
		dest = "/access-needed"
	}
	http.Redirect(w, r, dest, http.StatusFound)
}

// handleLogout is POST-only (cross-site POSTs are refused by
// CrossOriginProtection): it revokes every session the user has.
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if sess, ok, _ := s.session(w, r); ok {
		if err := s.auth.users.BumpSessionVersion(r.Context(), sess.UserID); err != nil {
			log.Printf("revoke sessions on logout failed for user %s: %v", sess.UserID, err)
		}
	}
	s.auth.clearCookie(w, r, sessionCookieName)
	http.Redirect(w, r, "/auth/login", http.StatusSeeOther)
}
