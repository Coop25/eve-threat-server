// Package web holds the HTTP routes.
package web

import (
	"context"
	"io/fs"
	"net/http"
	"time"
)

// Pinger reports database health.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Deps are the server's collaborators.
type Deps struct {
	DB Pinger
	// Users enables login, sessions and the admin user API when set.
	Users UserStore
	Auth  AuthConfig
	// Static serves page templates such as access-needed.html.
	Static fs.FS
	// OnUserRemoved runs after RemoveUser commits, for non-database cleanup
	// such as closing the user's live streams.
	OnUserRemoved func(userID string)
}

// Server is the HTTP handler.
type Server struct {
	deps    Deps
	mux     *http.ServeMux
	auth    *authService
	limiter *rateLimiter
	handler http.Handler
}

// NewServer builds the router.
func NewServer(deps Deps) *Server {
	s := &Server{deps: deps, mux: http.NewServeMux()}
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
	if deps.Users != nil {
		s.auth = newAuthService(deps.Auth, deps.Users)
		s.limiter = newRateLimiter()
		s.routeAuth()
	}
	// Refuses cross-site state-changing requests (Origin / Sec-Fetch-Site).
	s.handler = http.NewCrossOriginProtection().Handler(s.mux)
	return s
}

func (s *Server) routeAuth() {
	s.mux.Handle("GET /auth/login", s.rateLimitByIP(s.handleLogin))
	s.mux.Handle("GET /auth/callback", s.rateLimitByIP(s.handleCallback))
	s.mux.HandleFunc("POST /auth/logout", s.handleLogout)
	s.mux.HandleFunc("GET /access-needed", s.handleAccessNeeded)
	s.mux.Handle("GET /api/me", s.requireSession(http.HandlerFunc(s.handleMe)))

	admin := func(h http.HandlerFunc) http.Handler {
		return s.requireAPI(PermManageUsers, h)
	}
	s.mux.Handle("GET /api/admin/users", admin(s.handleListUsers))
	s.mux.Handle("POST /api/admin/users", admin(s.handleAddUser))
	s.mux.Handle("PATCH /api/admin/users/{id}", admin(s.handleUpdateUser))
	s.mux.Handle("DELETE /api/admin/users/{id}", admin(s.handleRemoveUser))
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	w.Header().Set("Content-Type", "application/json")
	if err := s.deps.DB.Ping(ctx); err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"ok":false}` + "\n"))
		return
	}
	_, _ = w.Write([]byte(`{"ok":true}` + "\n"))
}
