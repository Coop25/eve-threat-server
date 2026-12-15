package web

import (
	"log"
	"net/http"
	"time"
)

type channelJSON struct {
	ID          string       `json:"id"`
	OwnerID     string       `json:"owner_id"`
	OwnerName   string       `json:"owner_name"`
	CreatedAt   time.Time    `json:"created_at"`
	MemberCount int          `json:"member_count"`
	Members     []memberJSON `json:"members"`
}

// handleAdminChannels lists the open channels with their members.
func (s *Server) handleAdminChannels(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	chans, err := s.deps.Sessions.OpenChannels(ctx)
	if err != nil {
		log.Printf("admin channels: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to list channels")
		return
	}
	name := func(id string) memberJSON {
		m := memberJSON{UserID: id}
		if u, ok, err := s.auth.users.GetUser(ctx, id); err == nil && ok {
			m.Username, m.AvatarURL = u.Username, u.AvatarURL
		}
		return m
	}
	out := make([]channelJSON, 0, len(chans))
	for _, ch := range chans {
		ids, err := s.deps.Sessions.ChannelMembers(ctx, ch.ID)
		if err != nil {
			log.Printf("admin channels: members of %s: %v", ch.ID, err)
			writeError(w, http.StatusInternalServerError, "failed to list channels")
			return
		}
		members := make([]memberJSON, 0, len(ids))
		for _, id := range ids {
			members = append(members, name(id))
		}
		out = append(out, channelJSON{
			ID: ch.ID, OwnerID: ch.OwnerUserID, OwnerName: name(ch.OwnerUserID).Username,
			CreatedAt: ch.CreatedAt, MemberCount: len(ids), Members: members,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": out})
}

// handleAdminEndChannel ends any open channel (user managers only).
func (s *Server) handleAdminEndChannel(w http.ResponseWriter, r *http.Request) {
	s.endChannel(w, r, r.PathValue("id"))
}

// handleAdminPage serves the admin page to user managers.
func (s *Server) handleAdminPage(w http.ResponseWriter, r *http.Request) {
	sess, _ := SessionFrom(r.Context())
	if !sess.CanManageUsers {
		http.Error(w, "forbidden: this page is for user admins", http.StatusForbidden)
		return
	}
	s.serveStatic(w, "admin.html", "text/html; charset=utf-8")
}

func (s *Server) handleProfilePage(w http.ResponseWriter, r *http.Request) {
	s.serveStatic(w, "profile.html", "text/html; charset=utf-8")
}

func (s *Server) handleMapPage(w http.ResponseWriter, r *http.Request) {
	s.serveStatic(w, "map.html", "text/html; charset=utf-8")
}
