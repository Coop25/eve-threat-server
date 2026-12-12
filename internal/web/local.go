package web

import (
	"context"
	"net/http"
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
