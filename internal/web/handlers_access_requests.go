package web

import (
	"log"
	"net/http"
	"time"
)

type accessRequestJSON struct {
	UserID      string    `json:"user_id"`
	Username    string    `json:"username"`
	AvatarURL   string    `json:"avatar_url"`
	Provider    string    `json:"provider"`
	Attempts    int       `json:"attempts"`
	FirstSeenAt time.Time `json:"first_seen_at"`
	LastSeenAt  time.Time `json:"last_seen_at"`
}

// handleListAccessRequests lists sign-ins by people who have no access yet,
// most recent first.
func (s *Server) handleListAccessRequests(w http.ResponseWriter, r *http.Request) {
	reqs, err := s.auth.users.ListAccessRequests(r.Context())
	if err != nil {
		log.Printf("list access requests: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to list access requests")
		return
	}
	out := make([]accessRequestJSON, 0, len(reqs))
	for _, q := range reqs {
		out = append(out, accessRequestJSON{
			UserID: q.UserID, Username: q.Username, AvatarURL: q.AvatarURL,
			Provider: userProvider(q.UserID), Attempts: q.Attempts,
			FirstSeenAt: q.FirstSeenAt, LastSeenAt: q.LastSeenAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"requests": out})
}

// handleDismissAccessRequest removes a request without adding the user. A
// later sign-in lists them again.
func (s *Server) handleDismissAccessRequest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validUserID(id) {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	if err := s.auth.users.DismissAccessRequest(r.Context(), id); err != nil {
		log.Printf("dismiss access request: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to dismiss access request")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
