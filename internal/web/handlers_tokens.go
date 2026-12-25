package web

import (
	"errors"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Coop25/eve-threat-server/internal/store"
)

const maxTokenNameLen = 64

// tokenJSON is a token's metadata; the secret is never part of it.
type tokenJSON struct {
	ID         string     `json:"id"`
	UserID     string     `json:"user_id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`

	CanScan      bool `json:"can_scan"`
	CanReadKills bool `json:"can_read_kills"`
}

func writeTokens(w http.ResponseWriter, toks []store.Token) {
	out := make([]tokenJSON, 0, len(toks))
	for _, t := range toks {
		out = append(out, tokenJSON{ID: t.ID, UserID: t.UserID, Name: t.Name, CreatedAt: t.CreatedAt, LastUsedAt: t.LastUsedAt,
			CanScan: t.Perms.Scan, CanReadKills: t.Perms.ReadKills})
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": out})
}

func (s *Server) handleListTokens(w http.ResponseWriter, r *http.Request) {
	sess, _ := SessionFrom(r.Context())
	toks, err := s.deps.Tokens.ListTokens(r.Context(), sess.UserID)
	if err != nil {
		log.Printf("list tokens: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to list tokens")
		return
	}
	writeTokens(w, toks)
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	sess, _ := SessionFrom(r.Context())
	var body struct {
		Name string `json:"name"`
		// Left out, a token sends scans and nothing else.
		CanScan      *bool `json:"can_scan"`
		CanReadKills *bool `json:"can_read_kills"`
	}
	if !decodeJSONBody(w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || utf8.RuneCountInString(name) > maxTokenNameLen {
		writeError(w, http.StatusUnprocessableEntity, "name must be 1 to 64 characters")
		return
	}
	perms := store.TokenPerms{
		Scan:      body.CanScan == nil || *body.CanScan,
		ReadKills: body.CanReadKills != nil && *body.CanReadKills,
	}
	if !perms.Scan && !perms.ReadKills {
		writeError(w, http.StatusUnprocessableEntity, "a token must be able to do something")
		return
	}
	if perms.ReadKills && !sess.CanReadAPI {
		writeError(w, http.StatusForbidden, "you do not have permission to create this kind of token")
		return
	}
	plain, tok, err := s.deps.Tokens.CreateToken(r.Context(), sess.UserID, name, perms)
	if errors.Is(err, store.ErrUserNotFound) {
		writeError(w, http.StatusForbidden, "this account no longer has access")
		return
	}
	if err != nil {
		log.Printf("create token: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to create token")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]string{"token": plain, "id": tok.ID, "name": tok.Name})
}

func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request, admin bool) {
	sess, _ := SessionFrom(r.Context())
	err := s.deps.Tokens.RevokeToken(r.Context(), r.PathValue("id"), sess.UserID, admin)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "token not found")
	case err != nil:
		log.Printf("revoke token: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to revoke token")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	s.revokeToken(w, r, false)
}

func (s *Server) handleAdminRevokeToken(w http.ResponseWriter, r *http.Request) {
	s.revokeToken(w, r, true)
}

func (s *Server) handleAdminListTokens(w http.ResponseWriter, r *http.Request) {
	toks, err := s.deps.Tokens.ListTokens(r.Context(), r.PathValue("id"))
	if err != nil {
		log.Printf("list user tokens: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to list tokens")
		return
	}
	writeTokens(w, toks)
}

// handleEndpoint shows the address to paste into eve-maj-preview and, to users
// who may create tokens that read kill activity, the address those tokens use.
func (s *Server) handleEndpoint(w http.ResponseWriter, r *http.Request) {
	sess, _ := SessionFrom(r.Context())
	base := strings.TrimRight(s.deps.PublicBaseURL, "/")
	out := map[string]string{"url": base + "/api/v1/scans"}
	if sess.CanReadAPI {
		out["activity_url"] = base + "/api/v1/systems/activity"
	}
	writeJSON(w, http.StatusOK, out)
}
