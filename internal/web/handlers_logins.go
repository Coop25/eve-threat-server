package web

import (
	"errors"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
)

// linkCookieName marks an OAuth round trip as linking a login to the signed-in
// account rather than signing in. Its value is the signed "<account>|<unix>".
const linkCookieName = "ets_link"

// loginJSON is one login of an account, for /api/me and the admin users list.
type loginJSON struct {
	ID        string `json:"id"`
	Provider  string `json:"provider"`
	Username  string `json:"username"`
	AvatarURL string `json:"avatar_url"`
	Primary   bool   `json:"primary"`
	Current   bool   `json:"current,omitempty"`
}

// accountLogins lists the account's own login first, then its linked ones.
func accountLogins(u store.User, linked []store.Login, current string) []loginJSON {
	out := []loginJSON{{
		ID: u.UserID, Provider: userProvider(u.UserID), Username: u.Username, AvatarURL: u.AvatarURL,
		Primary: true, Current: current == u.UserID,
	}}
	for _, l := range linked {
		out = append(out, loginJSON{
			ID: l.LoginID, Provider: userProvider(l.LoginID), Username: l.Username, AvatarURL: l.AvatarURL,
			Current: current == l.LoginID,
		})
	}
	return out
}

func hasAccess(s Session) bool { return s.CanLookup || s.CanManageUsers || s.IsSuperAdmin }

// handleLinkStart is POST /auth/link/{provider}: it starts the provider's
// sign-in, marked so the callback links the login to the current account.
// POST so a cross-site page cannot start it (CrossOriginProtection).
func (s *Server) handleLinkStart(w http.ResponseWriter, r *http.Request) {
	sess, ok, err := s.session(w, r)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "session check unavailable")
		return
	}
	if !ok {
		http.Redirect(w, r, "/auth/login", http.StatusSeeOther)
		return
	}
	if !hasAccess(sess) {
		writeError(w, http.StatusForbidden, "only accounts with access can link logins")
		return
	}
	var authorize func(*http.Request, string) string
	switch r.PathValue("provider") {
	case "discord":
		if !s.auth.enabled(r) {
			writeError(w, http.StatusServiceUnavailable, "discord login is not configured")
			return
		}
		authorize = s.auth.loginURL
	case "eve":
		if !s.auth.eveEnabled(r) {
			writeError(w, http.StatusServiceUnavailable, "eve login is not configured")
			return
		}
		authorize = s.auth.eveLoginURL
	default:
		writeError(w, http.StatusNotFound, "unknown provider")
		return
	}
	v := s.auth.signedValue(sess.UserID + "|" + strconv.FormatInt(time.Now().Unix(), 10))
	s.auth.setCookie(w, r, linkCookieName, v, time.Now().Add(stateTTL))
	s.startOAuth(w, r, authorize)
}

// linkTarget returns the account a link cookie on the request names, if it
// is valid and fresh.
func (s *Server) linkTarget(r *http.Request) (string, bool) {
	raw, ok := s.auth.readCookie(r, linkCookieName)
	if !ok {
		return "", false
	}
	v, ok := s.auth.verifySignedValue(raw)
	if !ok {
		return "", false
	}
	acct, at, ok := strings.Cut(v, "|")
	if !ok {
		return "", false
	}
	n, err := strconv.ParseInt(at, 10, 64)
	if err != nil || time.Since(time.Unix(n, 0)) > stateTTL {
		return "", false
	}
	return acct, true
}

// finishLink links a verified login to the account the link cookie names,
// which must still be the signed-in account with access, and returns to the
// profile page with the outcome.
func (s *Server) finishLink(w http.ResponseWriter, r *http.Request, provider, accountID string, p loginProfile) {
	back := func(q string) { http.Redirect(w, r, "/profile?"+q, http.StatusFound) }
	sess, ok, err := s.session(w, r)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "session check unavailable")
		return
	}
	if !ok || sess.UserID != accountID || !hasAccess(sess) {
		back("link_error=session")
		return
	}
	res, err := s.auth.users.LinkLogin(r.Context(), accountID, store.DiscordUser{ID: p.ID, Username: p.Name, AvatarURL: p.AvatarURL})
	switch {
	case errors.Is(err, store.ErrLoginRemoved):
		back("link_error=removed")
		return
	case err != nil:
		log.Printf("link %s login %s to %s: %v", provider, p.ID, accountID, err)
		back("link_error=failed")
		return
	}
	if res.Already {
		back("linked=already")
		return
	}
	if res.Absorbed != "" {
		if s.deps.OnUserRemoved != nil {
			s.deps.OnUserRemoved(res.Absorbed)
		}
		if s.deps.Hub != nil {
			s.deps.Hub.SessionChanged(res.Notify)
		}
		back("linked=" + url.QueryEscape(provider) + "&merged=1")
		return
	}
	back("linked=" + url.QueryEscape(provider))
}

// handleUnlinkMine is DELETE /api/me/logins/{id}: the signed-in user removes
// one of their account's linked logins (not the one they are signed in with).
func (s *Server) handleUnlinkMine(w http.ResponseWriter, r *http.Request) {
	sess, _ := SessionFrom(r.Context())
	if !hasAccess(sess) {
		writeError(w, http.StatusForbidden, "no access")
		return
	}
	login := r.PathValue("id")
	if login == sess.LoginID {
		writeError(w, http.StatusBadRequest, "sign in with another login to unlink this one")
		return
	}
	s.unlink(w, r, sess.UserID, login)
}

// handleAdminUnlink is DELETE /api/admin/users/{id}/logins/{login}.
func (s *Server) handleAdminUnlink(w http.ResponseWriter, r *http.Request) {
	s.unlink(w, r, r.PathValue("id"), r.PathValue("login"))
}

func (s *Server) unlink(w http.ResponseWriter, r *http.Request, accountID, login string) {
	if !validUserID(accountID) || !validUserID(login) {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	if err := s.auth.users.UnlinkLogin(r.Context(), accountID, login); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "login not linked to this account")
			return
		}
		log.Printf("unlink login %s from %s: %v", login, accountID, err)
		writeError(w, http.StatusInternalServerError, "failed to unlink login")
		return
	}
	// Streams opened through the unlinked login end; the rest reconnect.
	if s.deps.OnUserAccessChanged != nil {
		s.deps.OnUserAccessChanged(accountID)
	}
	w.WriteHeader(http.StatusNoContent)
}
