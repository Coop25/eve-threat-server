package web

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/Coop25/eve-threat-server/internal/live"
	"github.com/Coop25/eve-threat-server/internal/scan"
)

// pingInterval keeps idle streams (and proxies) alive.
const pingInterval = 25 * time.Second

type streamScanJSON struct {
	ID               int64     `json:"id"`
	SubmittedBy      string    `json:"submitted_by"`
	SubmittedByName  string    `json:"submitted_by_name"`
	ScannerCharacter string    `json:"scanner_character"`
	Source           string    `json:"source"`
	CreatedAt        time.Time `json:"created_at"`
}

// streamEventJSON is an event's data. "card" has card and scan (the card's
// fields keep their Go names); "card_expired" has system_id;
// "session_changed" is empty.
type streamEventJSON struct {
	SystemID int32           `json:"system_id"`
	Raised   bool            `json:"raised,omitempty"`
	Card     *scan.Card      `json:"card,omitempty"`
	Scan     *streamScanJSON `json:"scan,omitempty"`
}

// handleStream is the SSE stream of the caller's current session. The
// session is checked against the database when the stream connects (the
// route's guard); a removed user's streams are closed by the hub, and a
// session change closes the stream so the page reconnects to the new one.
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	sess, _ := SessionFrom(r.Context())
	ctx := r.Context()
	cur, err := s.deps.Sessions.CurrentSession(ctx, sess.UserID)
	if err != nil {
		log.Printf("stream: current session: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to load session")
		return
	}
	settings, err := s.deps.Sessions.GetSettings(ctx, sess.UserID)
	if err != nil {
		log.Printf("stream: settings: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to load settings")
		return
	}
	initial, err := s.deps.Sessions.LatestScansBySystem(ctx, cur.ID, s.deps.Now().Add(-s.deps.CardTTL))
	if err != nil {
		log.Printf("stream: latest scans: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to load cards")
		return
	}
	sub := s.deps.Hub.Subscribe(cur.ID, live.Viewer{UserID: sess.UserID, Settings: settings.Settings}, initial)
	defer sub.Close()

	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if err := rc.Flush(); err != nil {
		return
	}

	names := map[string]string{} // submitter user ID -> display name
	ping := time.NewTicker(pingInterval)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
		case ev, ok := <-sub.Events():
			if !ok {
				return // closed: session changed, user removed, too slow or shutdown
			}
			data, err := json.Marshal(s.streamEvent(r, ev, names))
			if err != nil {
				log.Printf("stream: encode %s: %v", ev.Type, err)
				continue
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, data); err != nil {
				return
			}
		}
		if err := rc.Flush(); err != nil {
			return
		}
	}
}

func (s *Server) streamEvent(r *http.Request, ev live.Event, names map[string]string) streamEventJSON {
	out := streamEventJSON{SystemID: ev.SystemID, Raised: ev.Raised, Card: ev.Card}
	if ev.Scan == nil {
		return out
	}
	sc := ev.Scan
	name, ok := names[sc.SubmittedBy]
	if !ok {
		if u, found, err := s.auth.users.GetUser(r.Context(), sc.SubmittedBy); err == nil && found {
			name = u.Username
		}
		names[sc.SubmittedBy] = name
	}
	out.Scan = &streamScanJSON{
		ID: sc.ID, SubmittedBy: sc.SubmittedBy, SubmittedByName: name,
		ScannerCharacter: sc.ScannerCharacter, Source: sc.Source, CreatedAt: sc.CreatedAt,
	}
	return out
}
