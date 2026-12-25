package web

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"io/fs"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
)

// Perm is a permission a route can require.
type Perm int

const (
	PermLookup Perm = iota
	PermManageUsers
)

func (p Perm) allowed(s Session) bool {
	switch p {
	case PermLookup:
		return s.CanLookup
	case PermManageUsers:
		return s.CanManageUsers
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// writeUnavailable is a 503 that asks the caller to try again in 5 seconds.
func writeUnavailable(w http.ResponseWriter, msg string) {
	w.Header().Set("Retry-After", "5")
	writeError(w, http.StatusServiceUnavailable, msg)
}

// requirePage guards HTML pages: no session redirects to login, a session
// without lookup access redirects to /access-needed.
func (s *Server) requirePage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess, ok, err := s.session(w, r)
		if err != nil {
			http.Error(w, "service unavailable", http.StatusServiceUnavailable)
			return
		}
		if !ok {
			// Remember the page (an invite link above all) so login comes back to it.
			if p := returnPath(r.URL); r.Method == http.MethodGet && safeReturnPath(p) {
				s.auth.setCookie(w, r, returnCookieName, s.auth.signedValue(p), time.Now().Add(returnTTL))
			}
			http.Redirect(w, r, "/auth/login", http.StatusFound)
			return
		}
		if !sess.CanLookup {
			http.Redirect(w, r, "/access-needed", http.StatusFound)
			return
		}
		next.ServeHTTP(w, r.WithContext(withSession(r.Context(), sess)))
	})
}

// requireAPI guards JSON endpoints: 401 without a session, 403 without perm.
func (s *Server) requireAPI(perm Perm, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess, ok, err := s.session(w, r)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "session check unavailable")
			return
		}
		if !ok {
			writeError(w, http.StatusUnauthorized, "not signed in")
			return
		}
		if !perm.allowed(sess) {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
		next.ServeHTTP(w, r.WithContext(withSession(r.Context(), sess)))
	})
}

// stillAllowed re-runs the check requireAPI made, for a long-lived request
// whose caller may lose the session or the permission mid-stream. A failed
// session lookup (not a rejected session) counts as allowed: ending a healthy
// stream on a database blip would only make the page reconnect.
func (s *Server) stillAllowed(r *http.Request, perm Perm) bool {
	sess, ok, err := s.auth.resolveSession(r)
	if err != nil {
		return true
	}
	return ok && perm.allowed(sess)
}

// requireSession guards endpoints that need only a signed-in user.
func (s *Server) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess, ok, err := s.session(w, r)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "session check unavailable")
			return
		}
		if !ok {
			writeError(w, http.StatusUnauthorized, "not signed in")
			return
		}
		next.ServeHTTP(w, r.WithContext(withSession(r.Context(), sess)))
	})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	sess, _ := SessionFrom(r.Context())
	linked, err := s.auth.users.ListLogins(r.Context(), sess.UserID)
	if err != nil {
		log.Printf("list logins for %s: %v", sess.UserID, err)
		writeError(w, http.StatusInternalServerError, "failed to load account")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":           map[string]string{"id": sess.UserID, "username": sess.Username, "avatar_url": sess.AvatarURL, "provider": userProvider(sess.UserID)},
		"logins":         accountLogins(store.User{UserID: sess.UserID, Username: sess.Username, AvatarURL: sess.AvatarURL}, linked, sess.LoginID),
		"link_providers": map[string]bool{"discord": s.auth.enabled(r), "eve": s.auth.eveEnabled(r)},
		"permissions": map[string]bool{
			"can_lookup":       sess.CanLookup,
			"can_manage_users": sess.CanManageUsers,
			"can_read_api":     sess.CanReadAPI,
			"is_super_admin":   sess.IsSuperAdmin,
		},
	})
}

// handleAccessNeeded shows the signed-in user's Discord or EVE ID with a copy
// button. Users who already have access are sent to the app.
func (s *Server) handleAccessNeeded(w http.ResponseWriter, r *http.Request) {
	sess, ok, err := s.session(w, r)
	if err != nil {
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
		return
	}
	if !ok {
		http.Redirect(w, r, "/auth/login", http.StatusFound)
		return
	}
	if sess.CanLookup {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	page, err := fs.ReadFile(s.deps.Static, "access-needed.html")
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("read access-needed.html: %v", err)
		}
		http.Error(w, "page unavailable", http.StatusInternalServerError)
		return
	}
	idKind := "Discord user ID"
	if userProvider(sess.UserID) == "eve" {
		idKind = "EVE character ID"
	}
	body := strings.ReplaceAll(string(page), "{{ID_KIND}}", idKind)
	body = strings.ReplaceAll(body, "{{USER_ID}}", html.EscapeString(sess.UserID))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(body))
}

func withSession(ctx context.Context, s Session) context.Context {
	return context.WithValue(ctx, sessionCtxKey{}, s)
}

// session resolves the request's session and, when a session cookie was sent
// but rejected (revoked, expired, forged), clears it from the browser.
func (s *Server) session(w http.ResponseWriter, r *http.Request) (Session, bool, error) {
	sess, ok, err := s.auth.resolveSession(r)
	if !ok && err == nil {
		if _, sent := r.Cookie(sessionCookieName); sent == nil {
			s.auth.clearCookie(w, r, sessionCookieName)
		}
	}
	return sess, ok, err
}
