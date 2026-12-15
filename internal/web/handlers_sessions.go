package web

import (
	"context"
	"errors"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/Coop25/eve-threat-server/internal/store"
)

type memberJSON struct {
	UserID    string `json:"user_id"`
	Username  string `json:"username"`
	AvatarURL string `json:"avatar_url"`
}

// handleCurrentSession returns the caller's current session. Only a
// channel's owner sees its members.
func (s *Server) handleCurrentSession(w http.ResponseWriter, r *http.Request) {
	sess, _ := SessionFrom(r.Context())
	cur, err := s.deps.Sessions.CurrentSession(r.Context(), sess.UserID)
	if err != nil {
		log.Printf("current session: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to load session")
		return
	}
	isOwner := cur.OwnerUserID == sess.UserID
	members := []memberJSON{}
	out := map[string]any{"session": cur.ID, "shared": cur.Shared, "is_owner": isOwner}
	if cur.Shared {
		ids, err := s.deps.Sessions.ChannelMembers(r.Context(), cur.ID)
		if err != nil {
			log.Printf("channel members: %v", err)
			writeError(w, http.StatusInternalServerError, "failed to load members")
			return
		}
		// Every member sees whose channel this is and how big it is; only
		// the owner sees who is in it.
		ownerName := ""
		if u, ok, err := s.auth.users.GetUser(r.Context(), cur.OwnerUserID); err == nil && ok {
			ownerName = u.Username
		}
		out["owner_name"], out["member_count"] = ownerName, len(ids)
		out["share_url"] = s.shareURL(cur.ShareToken)
		if isOwner {
			for _, id := range ids {
				m := memberJSON{UserID: id}
				if u, ok, err := s.auth.users.GetUser(r.Context(), id); err == nil && ok {
					m.Username, m.AvatarURL = u.Username, u.AvatarURL
				}
				members = append(members, m)
			}
		}
	}
	out["members"] = members
	writeJSON(w, http.StatusOK, out)
}

// shareURL is the public invite link for a channel's share token.
func (s *Server) shareURL(token string) string {
	return strings.TrimRight(s.deps.PublicBaseURL, "/") + "/s/" + token
}

// handleShare turns the caller's personal session into a new channel seeded
// with its live cards, and moves the caller's open pages into it.
func (s *Server) handleShare(w http.ResponseWriter, r *http.Request) {
	sess, _ := SessionFrom(r.Context())
	ch, err := s.deps.Sessions.ShareFromPersonal(r.Context(), sess.UserID, s.deps.Now().Add(-s.deps.CardTTL))
	switch {
	case errors.Is(err, store.ErrAlreadyOwnsChannel):
		writeError(w, http.StatusConflict, "you already own a channel; end it before sharing again")
		return
	case errors.Is(err, store.ErrNotInPersonal):
		writeError(w, http.StatusConflict, "share is only offered from your personal session; leave the channel first")
		return
	case err != nil:
		log.Printf("share: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to share")
		return
	}
	s.deps.Hub.SessionChanged([]string{sess.UserID})
	writeJSON(w, http.StatusOK, map[string]string{
		"share_url": s.shareURL(ch.ShareToken),
		"session":   ch.ID,
	})
}

// handleJoinLink joins the channel behind a share link and opens the app.
func (s *Server) handleJoinLink(w http.ResponseWriter, r *http.Request) {
	sess, _ := SessionFrom(r.Context())
	prev, prevErr := s.deps.Sessions.CurrentSession(r.Context(), sess.UserID)
	ch, err := s.deps.Sessions.JoinByToken(r.Context(), sess.UserID, r.PathValue("token"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "This channel link is invalid or the channel has ended.", http.StatusNotFound)
			return
		}
		log.Printf("join channel: %v", err)
		http.Error(w, "failed to join the channel", http.StatusInternalServerError)
		return
	}
	s.deps.Hub.SessionChanged([]string{sess.UserID})
	s.deps.Hub.MembersChanged(ch.ID)
	if prevErr == nil && prev.Shared && prev.ID != ch.ID {
		s.deps.Hub.MembersChanged(prev.ID) // joining moved them out of another channel
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

// handleLeave returns the caller to their personal session.
func (s *Server) handleLeave(w http.ResponseWriter, r *http.Request) {
	sess, _ := SessionFrom(r.Context())
	prev, prevErr := s.deps.Sessions.CurrentSession(r.Context(), sess.UserID)
	if err := s.deps.Sessions.Leave(r.Context(), sess.UserID); err != nil {
		log.Printf("leave: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to leave")
		return
	}
	s.deps.Hub.SessionChanged([]string{sess.UserID})
	if prevErr == nil && prev.Shared {
		s.deps.Hub.MembersChanged(prev.ID)
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleRemoveSystem takes a scanned system off the user's current board,
// for every page of it. Only the board's owner may (a personal board's owner
// is its user). The system's scans on the board are deleted, so it stays gone.
func (s *Server) handleRemoveSystem(w http.ResponseWriter, r *http.Request) {
	sess, _ := SessionFrom(r.Context())
	id, err := strconv.ParseInt(r.PathValue("system_id"), 10, 32)
	if err != nil || id < 0 {
		writeError(w, http.StatusBadRequest, "bad system id")
		return
	}
	cur, err := s.deps.Sessions.CurrentSession(r.Context(), sess.UserID)
	if err != nil {
		log.Printf("remove system: current session: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to remove the system")
		return
	}
	if cur.OwnerUserID != sess.UserID {
		writeError(w, http.StatusForbidden, "only the board's owner can remove a system")
		return
	}
	upTo, err := s.deps.Sessions.RemoveSystemScans(r.Context(), cur.ID, int32(id))
	if err != nil {
		log.Printf("remove system: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to remove the system")
		return
	}
	s.deps.Hub.RemoveSystem(cur.ID, int32(id), upTo)
	w.WriteHeader(http.StatusNoContent)
}

// handleEndChannel ends a channel: its owner (with lookup) or a user manager
// may. Everyone in it, the owner included, goes back to their personal session.
func (s *Server) handleEndChannel(w http.ResponseWriter, r *http.Request) {
	sess, _ := SessionFrom(r.Context())
	id := r.PathValue("id")
	allowed := sess.CanManageUsers
	if !allowed && sess.CanLookup {
		owned, err := s.deps.Sessions.ChannelsOwnedBy(r.Context(), sess.UserID)
		if err != nil {
			log.Printf("end channel: owned channels: %v", err)
			writeError(w, http.StatusInternalServerError, "failed to end channel")
			return
		}
		allowed = slices.ContainsFunc(owned, func(x store.Session) bool { return x.ID == id })
	}
	if !allowed {
		writeError(w, http.StatusForbidden, "only the channel's owner or a user admin can end it")
		return
	}
	s.endChannel(w, r, id)
}

// endChannel ends the channel and tells everyone in it (the owner included).
// Callers authorize first.
func (s *Server) endChannel(w http.ResponseWriter, r *http.Request, id string) {
	users, err := s.deps.Sessions.EndChannel(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "channel not found or already ended")
		return
	}
	if err != nil {
		log.Printf("end channel: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to end channel")
		return
	}
	s.deps.Hub.SessionChanged(users)
	w.WriteHeader(http.StatusNoContent)
}

// channelMembersOf lists everyone in the user's open channels (owner
// included), to be told when RemoveUser ends those channels.
func (s *Server) channelMembersOf(ctx context.Context, userID string) ([]string, error) {
	owned, err := s.deps.Sessions.ChannelsOwnedBy(ctx, userID)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, ch := range owned {
		ids, err := s.deps.Sessions.ChannelMembers(ctx, ch.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, ids...)
	}
	return out, nil
}
