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
	UserID         string      `json:"user_id"`
	Username       string      `json:"username"`
	AvatarURL      string      `json:"avatar_url"`
	CanLookup      bool        `json:"can_lookup"`
	CanManageUsers bool        `json:"can_manage_users"`
	CanReadAPI     bool        `json:"can_read_api"`
	IsSuperAdmin   bool        `json:"is_super_admin"`
	LastActiveAt   *time.Time  `json:"last_active_at,omitempty"`
	Logins         []loginJSON `json:"logins"`
}

func (s *Server) userView(u store.User, linked []store.Login) userJSON {
	v := userJSON{
		UserID: u.UserID, Username: u.Username, AvatarURL: u.AvatarURL,
		CanLookup: u.CanLookup, CanManageUsers: u.CanManageUsers, CanReadAPI: u.CanReadAPI,
		Logins: accountLogins(u, linked, ""),
	}
	if !u.LastActiveAt.IsZero() {
		t := u.LastActiveAt
		v.LastActiveAt = &t
	}
	if s.auth.anySuperAdmin(u.UserID, linked) {
		v.IsSuperAdmin, v.CanLookup, v.CanManageUsers, v.CanReadAPI = true, true, true, true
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
	logins, err := s.auth.users.AllLogins(r.Context())
	if err != nil {
		log.Printf("list logins: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to list users")
		return
	}
	out := make([]userJSON, 0, len(users))
	seen := map[string]bool{}
	for _, u := range users {
		seen[u.UserID] = true
		for _, l := range logins[u.UserID] {
			seen[l.LoginID] = true
		}
		out = append(out, s.userView(u, logins[u.UserID]))
	}
	var missing []string
	for id := range s.auth.admins {
		if !seen[id] {
			missing = append(missing, id)
		}
	}
	sort.Strings(missing)
	for _, id := range missing {
		out = append(out, s.userView(store.User{UserID: id}, nil))
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": out})
}

// decodeJSONBody requires a JSON content type (a cross-site form post cannot
// send one) and rejects unknown fields and oversized bodies.
func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	return decodeJSONBodyLimit(w, r, dst, 4096)
}

// decodeJSONBodyLimit is decodeJSONBody with a body size limit; a larger body
// is 413.
func decodeJSONBodyLimit(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	if !requireJSON(w, r) {
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if _, tooBig := errors.AsType[*http.MaxBytesError](err); tooBig {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}

// requireJSON answers 415 and returns false unless the request says its body
// is JSON.
func requireJSON(w http.ResponseWriter, r *http.Request) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "content type must be application/json")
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
	id, ok := normalizeUserID(body.UserID)
	if !ok {
		writeError(w, http.StatusBadRequest, "user_id must be a Discord user ID (17-20 digits) or an EVE character ID")
		return
	}
	if s.auth.isSuperAdmin(id) {
		writeError(w, http.StatusBadRequest, errSuperAdmin)
		return
	}
	u, err := s.auth.users.AddUser(r.Context(), id, body.CanLookup, body.CanManageUsers)
	if errors.Is(err, store.ErrLoginLinked) {
		msg := "that login is linked to another account"
		if acct, ok, _ := s.auth.users.AccountForLogin(r.Context(), id); ok {
			msg = "that login is linked to account " + acct
		}
		writeError(w, http.StatusConflict, msg)
		return
	}
	if err != nil {
		log.Printf("add user: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to add user")
		return
	}
	writeJSON(w, http.StatusCreated, s.userView(u, nil))
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		CanLookup      *bool `json:"can_lookup"`
		CanManageUsers *bool `json:"can_manage_users"`
		CanReadAPI     *bool `json:"can_read_api"`
	}
	if !decodeJSONBody(w, r, &body) {
		return
	}
	if !validUserID(id) {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	if !s.notSuperAdmin(w, r, id) {
		return
	}
	if body.CanLookup == nil && body.CanManageUsers == nil && body.CanReadAPI == nil {
		writeError(w, http.StatusBadRequest, "nothing to update")
		return
	}
	// Merged in SQL so concurrent patches of different fields cannot lose updates.
	u, err := s.auth.users.PatchUserPermissions(r.Context(), id, store.PermissionPatch{
		Lookup: body.CanLookup, ManageUsers: body.CanManageUsers, ReadAPI: body.CanReadAPI,
	})
	if err != nil {
		if errors.Is(err, store.ErrUserNotFound) {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		log.Printf("update user: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to update user")
		return
	}
	// The patch revoked the user's sessions; end their open streams too.
	if s.deps.OnUserAccessChanged != nil {
		s.deps.OnUserAccessChanged(id)
	}
	linked, err := s.auth.users.ListLogins(r.Context(), id)
	if err != nil {
		log.Printf("update user: list logins: %v", err)
	}
	writeJSON(w, http.StatusOK, s.userView(u, linked))
}

func (s *Server) handleRemoveUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validUserID(id) {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	if !s.notSuperAdmin(w, r, id) {
		return
	}
	// Collect who must be told before RemoveUser ends the user's channels.
	var moved []string
	if s.deps.Sessions != nil {
		var err error
		if moved, err = s.channelMembersOf(r.Context(), id); err != nil {
			log.Printf("remove user: list channel members: %v", err)
			writeError(w, http.StatusInternalServerError, "failed to remove user")
			return
		}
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
	if s.deps.Hub != nil && len(moved) > 0 {
		s.deps.Hub.SessionChanged(moved)
	}
	if s.deps.OnUserRemoved != nil {
		s.deps.OnUserRemoved(id)
	}
	w.WriteHeader(http.StatusNoContent)
}

// notSuperAdmin writes 403 (or 500) and returns false when the account or one
// of its linked logins is a configured super-admin.
func (s *Server) notSuperAdmin(w http.ResponseWriter, r *http.Request, id string) bool {
	super, err := s.auth.accountSuperAdmin(r.Context(), id)
	if err != nil {
		log.Printf("check super-admin %s: %v", id, err)
		writeError(w, http.StatusInternalServerError, "failed to check user")
		return false
	}
	if super {
		writeError(w, http.StatusForbidden, errSuperAdmin)
		return false
	}
	return true
}
