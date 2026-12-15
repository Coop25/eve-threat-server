package web

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/Coop25/eve-threat-server/internal/live"
	"github.com/Coop25/eve-threat-server/internal/scan"
	"github.com/Coop25/eve-threat-server/internal/threat"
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
	ExpiresAt        time.Time `json:"expires_at"`
}

// streamEventJSON is an event's data. "card" has system_id, raised, card
// (scan.Card's snake_case JSON) and scan; "card_start", "card_rows",
// "card_done" and "scan_failed" carry the live.Event fields they set;
// "card_expired" has system_id; "session_changed" carries nothing useful.
type streamEventJSON struct {
	SystemID int32           `json:"system_id"`
	Raised   bool            `json:"raised,omitempty"`
	Card     *scan.Card      `json:"card,omitempty"`
	Scan     *streamScanJSON `json:"scan,omitempty"`
	Rows     []scan.Row      `json:"rows,omitempty"`
	Result   *threat.Result  `json:"result,omitempty"`
	Scored   int             `json:"scored,omitempty"`
	Total    int             `json:"total,omitempty"`
	Reason   string          `json:"reason,omitempty"`
}

// streamProgressJSON is a "scan_progress" event's data: a new scan of the
// system is being scored; stage is "names" (done of total names looked up)
// or "history" (0/0).
type streamProgressJSON struct {
	SystemID int32  `json:"system_id"`
	Stage    string `json:"stage"`
	Done     int    `json:"done"`
	Total    int    `json:"total"`
}

type hubEpochKey struct{}

// withHubEpoch records the hub's epoch before the access check, so a user
// removed or moved between the check and Subscribe is refused (and the page
// reconnects) instead of keeping a stale stream.
func (s *Server) withHubEpoch(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), hubEpochKey{}, s.deps.Hub.Epoch())
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// handleStream is the SSE stream of the caller's current session. The
// session is checked against the database when the stream connects (the
// route's guard); removal or an access change closes the user's streams, and
// a session change closes the stream so the page reconnects to the new one.
// A subscription refused because of a change during connect ends the stream
// at once; EventSource reconnects and is checked again.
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
	if s.deps.Lists != nil {
		settings.Lists, err = s.deps.Lists(ctx, sess.UserID)
		if err != nil {
			log.Printf("stream: lists: %v", err)
			writeError(w, http.StatusInternalServerError, "failed to load lists")
			return
		}
	}
	initial, err := s.deps.Sessions.LatestScansBySystem(ctx, cur.ID, s.deps.Now().Add(-s.deps.CardTTL))
	if err != nil {
		log.Printf("stream: latest scans: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to load cards")
		return
	}
	epoch, _ := r.Context().Value(hubEpochKey{}).(uint64)
	sub := s.deps.Hub.Subscribe(cur.ID, live.Viewer{UserID: sess.UserID, Settings: settings.Settings, Epoch: epoch}, initial)
	defer sub.Close()

	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	// no-transform: Cloudflare must not compress (and so buffer) the stream.
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	// Proxies such as the Cloudflare Tunnel hold the headers until the first
	// body bytes, so send a comment now rather than waiting for the first ping.
	if _, err := fmt.Fprint(w, ": open\n\n"); err != nil {
		return
	}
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

func (s *Server) streamEvent(r *http.Request, ev live.Event, names map[string]string) any {
	if ev.Type == live.EventScanProgress {
		return streamProgressJSON{SystemID: ev.SystemID, Stage: ev.Stage, Done: ev.Done, Total: ev.Total}
	}
	out := streamEventJSON{SystemID: ev.SystemID, Raised: ev.Raised, Card: ev.Card,
		Rows: ev.Rows, Result: ev.Result, Scored: ev.Scored, Total: ev.Total, Reason: ev.Reason}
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
		ExpiresAt: sc.CreatedAt.Add(s.deps.CardTTL),
	}
	return out
}
