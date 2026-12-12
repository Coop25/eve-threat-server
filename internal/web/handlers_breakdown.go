package web

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/Coop25/eve-threat-server/internal/scan"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

// BreakdownSource explains a capsuleer's kills; *scan.Service satisfies it.
type BreakdownSource interface {
	KillBreakdown(ctx context.Context, characterID int64, systemID int32, set threat.Settings) (scan.Breakdown, error)
}

// handleBreakdown is GET /api/capsuleers/{id}/breakdown?system={id}: why a
// capsuleer has their threat level under the caller's saved settings, kill
// by kill. system is optional (it sets the kind of space and the nearby
// check); an ID the static data does not know scores as an unknown system.
func (s *Server) handleBreakdown(w http.ResponseWriter, r *http.Request) {
	sess, _ := SessionFrom(r.Context())
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "capsuleer id must be a positive number")
		return
	}
	var systemID int32
	if raw := r.URL.Query().Get("system"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "system must be a system id")
			return
		}
		if n > 0 && s.deps.Systems().SystemName(int32(n)) != "" {
			systemID = int32(n)
		}
	}
	u, err := s.deps.Sessions.GetSettings(r.Context(), sess.UserID)
	if err != nil {
		log.Printf("breakdown: get settings: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to load settings")
		return
	}
	b, err := s.deps.Breakdowns.KillBreakdown(r.Context(), id, systemID, u.Settings)
	if errors.Is(err, scan.ErrUnknownCharacter) {
		writeError(w, http.StatusNotFound, "capsuleer not known to this server")
		return
	}
	if err != nil {
		log.Printf("breakdown %d: %v", id, err)
		writeError(w, http.StatusInternalServerError, "failed to build the kill breakdown")
		return
	}
	writeJSON(w, http.StatusOK, b)
}
