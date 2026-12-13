package web

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
)

// StandingsStore is the slice of the store the blue and watch list routes
// need.
type StandingsStore interface {
	ListStandings(ctx context.Context, ownerUserID string) ([]store.StandingEntry, error)
	PutStanding(ctx context.Context, e store.StandingEntry) (store.StandingEntry, error)
	RemoveStanding(ctx context.Context, ownerUserID, kind string, id int64) (bool, error)
}

// EntityLookup finds a capsuleer, corporation or alliance ID by exact name
// (kind "character", "corporation" or "alliance"), with its canonical
// spelling; *esi.Client.LookupID satisfies it.
type EntityLookup func(ctx context.Context, kind, name string) (id int64, canonical string, found bool, err error)

type standingEntryJSON struct {
	Kind      string    `json:"kind"`
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Standing  string    `json:"standing"`
	Level     string    `json:"level,omitempty"`
	Note      string    `json:"note,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type standingPostJSON struct {
	Scope    string `json:"scope"`
	Kind     string `json:"kind"`
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Standing string `json:"standing"`
	Level    string `json:"level"`
	Note     string `json:"note"`
}

// kindWords are the kinds as the page says them.
var kindWords = map[string]string{"character": "capsuleer", "corporation": "corporation", "alliance": "alliance"}

func standingView(e store.StandingEntry) standingEntryJSON {
	return standingEntryJSON{Kind: e.Kind, ID: e.EntityID, Name: e.Name, Standing: e.Standing, Level: e.Level, Note: e.Note, CreatedAt: e.CreatedAt}
}

func standingViews(es []store.StandingEntry) []standingEntryJSON {
	out := make([]standingEntryJSON, 0, len(es))
	for _, e := range es {
		out = append(out, standingView(e))
	}
	return out
}

// standingOwner maps a scope to the list's owner, checking the caller may
// edit it. It writes the error and returns false when not.
func standingOwner(w http.ResponseWriter, sess Session, scope string) (string, bool) {
	switch scope {
	case "personal":
		return sess.UserID, true
	case "server":
		if !sess.CanManageUsers {
			writeError(w, http.StatusForbidden, "only user managers can edit the server list")
			return "", false
		}
		return "", true
	}
	writeError(w, http.StatusBadRequest, `scope must be "personal" or "server"`)
	return "", false
}

func (s *Server) handleListStandings(w http.ResponseWriter, r *http.Request) {
	sess, _ := SessionFrom(r.Context())
	server, err := s.deps.Standings.ListStandings(r.Context(), "")
	if err == nil {
		var personal []store.StandingEntry
		personal, err = s.deps.Standings.ListStandings(r.Context(), sess.UserID)
		if err == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"server": standingViews(server), "personal": standingViews(personal), "can_edit_server": sess.CanManageUsers,
			})
			return
		}
	}
	log.Printf("list standings: %v", err)
	writeError(w, http.StatusInternalServerError, "failed to load the lists")
}

// handlePutStanding adds or updates an entry. With an id (from a card) the
// name this server stored for it is used (with Names set); otherwise the
// name is looked up at ESI.
func (s *Server) handlePutStanding(w http.ResponseWriter, r *http.Request) {
	sess, _ := SessionFrom(r.Context())
	var body standingPostJSON
	if !decodeJSONBody(w, r, &body) {
		return
	}
	owner, ok := standingOwner(w, sess, body.Scope)
	if !ok {
		return
	}
	word, ok := kindWords[body.Kind]
	if !ok {
		writeError(w, http.StatusBadRequest, "kind must be character, corporation or alliance")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	id := body.ID
	if id > 0 && s.deps.Names != nil {
		known, ok, err := s.deps.Names.KnownName(r.Context(), body.Kind, id)
		if err != nil {
			log.Printf("standing name: %v", err)
			writeError(w, http.StatusInternalServerError, "failed to check the name")
			return
		}
		if !ok {
			writeError(w, http.StatusNotFound, fmt.Sprintf("no known %s with id %d", word, id))
			return
		}
		name = known
	}
	if id <= 0 {
		if s.deps.Lookup == nil {
			writeError(w, http.StatusServiceUnavailable, "name lookup is not available")
			return
		}
		found, canonical, ok, err := s.deps.Lookup(r.Context(), body.Kind, name)
		if err != nil {
			log.Printf("standing lookup: %v", err)
			writeError(w, http.StatusBadGateway, "name lookup failed")
			return
		}
		if !ok {
			writeError(w, http.StatusNotFound, fmt.Sprintf("no %s named %q", word, name))
			return
		}
		id, name = found, canonical
	}
	e, err := s.deps.Standings.PutStanding(r.Context(), store.StandingEntry{
		OwnerUserID: owner, Kind: body.Kind, EntityID: id, Name: name,
		Standing: body.Standing, Level: body.Level, Note: body.Note, AddedBy: sess.UserID,
	})
	switch {
	case errors.Is(err, store.ErrInvalidStanding):
		writeError(w, http.StatusBadRequest, err.Error())
		return
	case errors.Is(err, store.ErrStandingLimit):
		writeError(w, http.StatusConflict, err.Error())
		return
	case err != nil:
		log.Printf("put standing: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to save the entry")
		return
	}
	s.listsChanged(owner)
	writeJSON(w, http.StatusOK, standingView(e))
}

func (s *Server) handleRemoveStanding(w http.ResponseWriter, r *http.Request) {
	sess, _ := SessionFrom(r.Context())
	owner, ok := standingOwner(w, sess, r.PathValue("scope"))
	if !ok {
		return
	}
	kind := r.PathValue("kind")
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if _, known := kindWords[kind]; !known || err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "kind and a positive id are required")
		return
	}
	removed, err := s.deps.Standings.RemoveStanding(r.Context(), owner, kind, id)
	if err != nil {
		log.Printf("remove standing: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to remove the entry")
		return
	}
	if !removed {
		writeError(w, http.StatusNotFound, "no such entry")
		return
	}
	s.listsChanged(owner)
	w.WriteHeader(http.StatusNoContent)
}

// listsChanged reconnects the pages a list edit affects: the owner's for a
// personal list ("" owner), every page for the server list.
func (s *Server) listsChanged(owner string) {
	if owner == "" {
		s.deps.Hub.ListsChangedAll()
		return
	}
	s.deps.Hub.ListsChanged([]string{owner})
}
