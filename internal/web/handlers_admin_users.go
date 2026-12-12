package web

import (
	"encoding/json"
	"errors"
	"log"
	"mime"
	"net/http"
	"sort"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
)

type userJSON struct {
	UserID         string     `json:"user_id"`
	Username       string     `json:"username"`
	AvatarURL      string     `json:"avatar_url"`
	CanLookup      bool       `json:"can_lookup"`
	CanManageUsers bool       `json:"can_manage_users"`
	IsSuperAdmin   bool       `json:"is_super_admin"`
	LastActiveAt   *time.Time `json:"last_active_at,omitempty"`
}

func (s *Server) userView(u store.User) userJSON {
	v := userJSON{
		UserID: u.UserID, Username: u.Username, AvatarURL: u.AvatarURL,
		CanLookup: u.CanLookup, CanManageUsers: u.CanManageUsers,
	}
	if !u.LastActiveAt.IsZero() {
		t := u.LastActiveAt
		v.LastActiveAt = &t
	}
	if s.auth.isSuperAdmin(u.UserID) {
		v.IsSuperAdmin, v.CanLookup, v.CanManageUsers = true, true, true
	}
	return v
}

const errSuperAdmin = "super-admins are managed in the server configuration and cannot be changed here"

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.auth.users.ListUsers(r.Context())
	if err != nil {
		log.Printf("list users: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to list users")
		return
	}
	out := make([]userJSON, 0, len(users))
	seen := map[string]bool{}
	for _, u := range users {
		seen[u.UserID] = true
		out = append(out, s.userView(u))
	}
	var missing []string
	for id := range s.auth.admins {
		if !seen[id] {
			missing = append(missing, id)
		}
	}
	sort.Strings(missing)
	for _, id := range missing {
		out = append(out, s.userView(store.User{UserID: id}))
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": out})
}

// decodeJSONBody requires a JSON content type (a cross-site form post cannot
// send one) and rejects unknown fields and oversized bodies.
func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "content type must be application/json")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}

func (s *Server) handleAddUser(w http.ResponseWriter, r *http.Request) {
	var body struct {
		UserID         string `json:"user_id"`
		CanLookup      bool   `json:"can_lookup"`
		CanManageUsers bool   `json:"can_manage_users"`
	}
	if !decodeJSONBody(w, r, &body) {
		return
	}
	if !validSnowflake(body.UserID) {
		writeError(w, http.StatusBadRequest, "user_id must be a Discord user ID (17-20 digits)")
		return
	}
	if s.auth.isSuperAdmin(body.UserID) {
		writeError(w, http.StatusBadRequest, errSuperAdmin)
		return
	}
	u, err := s.auth.users.AddUser(r.Context(), body.UserID, body.CanLookup, body.CanManageUsers)
	if err != nil {
		log.Printf("add user: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to add user")
		return
	}
	writeJSON(w, http.StatusCreated, s.userView(u))
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		CanLookup      *bool `json:"can_lookup"`
		CanManageUsers *bool `json:"can_manage_users"`
	}
	if !decodeJSONBody(w, r, &body) {
		return
	}
	if !validSnowflake(id) {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	if s.auth.isSuperAdmin(id) {
		writeError(w, http.StatusForbidden, errSuperAdmin)
		return
	}
	if body.CanLookup == nil && body.CanManageUsers == nil {
		writeError(w, http.StatusBadRequest, "nothing to update")
		return
	}
	cur, found, err := s.auth.users.GetUser(r.Context(), id)
	if err != nil {
		log.Printf("get user: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to update user")
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	lookup, manage := cur.CanLookup, cur.CanManageUsers
	if body.CanLookup != nil {
		lookup = *body.CanLookup
	}
	if body.CanManageUsers != nil {
		manage = *body.CanManageUsers
	}
	if err := s.auth.users.UpdateUserPermissions(r.Context(), id, lookup, manage); err != nil {
		if errors.Is(err, store.ErrUserNotFound) {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		log.Printf("update user: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to update user")
		return
	}
	u, _, err := s.auth.users.GetUser(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update user")
		return
	}
	writeJSON(w, http.StatusOK, s.userView(u))
}

func (s *Server) handleRemoveUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validSnowflake(id) {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	if s.auth.isSuperAdmin(id) {
		writeError(w, http.StatusForbidden, errSuperAdmin)
		return
	}
	if err := s.auth.users.RemoveUser(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrUserNotFound) {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		log.Printf("remove user: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to remove user")
		return
	}
	// Non-DB cleanup (closing live streams) only after the commit.
	if s.deps.OnUserRemoved != nil {
		s.deps.OnUserRemoved(id)
	}
	w.WriteHeader(http.StatusNoContent)
}
