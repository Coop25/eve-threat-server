package web

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"
)

type localCtxKey struct{}

// MarkLocal wraps the handler of the optional LAN listener (ETS_LOCAL_ADDR).
// Requests through it get cookies without Secure, an OAuth redirect_uri
// built from their own Host, and rate limiting by the connection's address
// (no forwarding header is believed). Only use it for a listener reached by
// direct connection: never behind Cloudflare Tunnel or another proxy.
func MarkLocal(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), localCtxKey{}, true)))
	})
}

func isLocal(r *http.Request) bool {
	v, _ := r.Context().Value(localCtxKey{}).(bool)
	return v
}

// SessionCookie signs a session for userID with the session secret, exactly
// as a completed Discord login would. sessionVersion must be the user's
// current version (store.User.SessionVersion) or the session is rejected.
// It exists for tools and end-to-end tests that hold the secret.
func SessionCookie(secret, userID string, sessionVersion int64, expires time.Time) (*http.Cookie, error) {
	if len(secret) == 0 || strings.TrimSpace(userID) == "" {
		return nil, errors.New("secret and user id are required")
	}
	a := &authService{secret: []byte(secret)}
	tok, err := a.issueToken(sessionClaims{
		Subject: userID, SessionVersion: sessionVersion,
		IssuedAt: time.Now().Unix(), ExpiresAt: expires.Unix(),
	})
	if err != nil {
		return nil, err
	}
	return &http.Cookie{
		Name: sessionCookieName, Value: base64.RawURLEncoding.EncodeToString([]byte(tok)),
		Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Expires: expires,
	}, nil
}
