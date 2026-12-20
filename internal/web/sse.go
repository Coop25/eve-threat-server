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
	"github.com/Coop25/eve-threat-server/internal/store"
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

// streamCardStartJSON is the header of a card being scored.
type streamCardStartJSON struct {
	SystemID   int32           `json:"system_id"`
	SystemName string          `json:"system_name"`
	Security   float64         `json:"security"`
	Space      threat.Space    `json:"space"`
	Compared   bool            `json:"compared"`
	Arrived    []string        `json:"arrived"`
	Left       []scan.Departed `json:"left"`
	Total      int             `json:"total"`
	Scanning   bool            `json:"scanning"`
	KillsHere  []scan.KillHere `json:"kills_here"`
}

// streamCardStart is a "card_start" event's data.
type streamCardStart struct {
	SystemID int32               `json:"system_id"`
	Card     streamCardStartJSON `json:"card"`
	Scan     *streamScanJSON     `json:"scan"`
}

// streamCardRows is a "card_rows" event's data: a batch of new or changed
// rows and the verdict and groups so far.
type streamCardRows struct {
	SystemID int32                `json:"system_id"`
	Rows     []scan.Row           `json:"rows"`
	Verdict  threat.Verdict       `json:"verdict"`
	Groups   []threat.GroupSignal `json:"groups"`
	Scored   int                  `json:"scored"`
	Total    int                  `json:"total"`
	Raised   bool                 `json:"raised"`
}

// streamCardDone is a "card_done" event's data: what the rows do not carry.
type streamCardDone struct {
	SystemID   int32                `json:"system_id"`
	Verdict    threat.Verdict       `json:"verdict"`
	Groups     []threat.GroupSignal `json:"groups"`
	Unresolved []string             `json:"unresolved"`
	Watch      scan.Watch           `json:"watch"`
	Hash       string               `json:"hash"`
	Raised     bool                 `json:"raised"`
}

// streamScanFailed is a "scan_failed" event's data.
type streamScanFailed struct {
	SystemID int32  `json:"system_id"`
	Reason   string `json:"reason"`
}

// streamSnapshot is a "card" event's data: the whole card (scan.Card's
// snake_case JSON, without result.pilots) and its scan.
type streamSnapshot struct {
	SystemID int32           `json:"system_id"`
	Raised   bool            `json:"raised"`
	Card     *scan.Card      `json:"card"`
	Scan     *streamScanJSON `json:"scan"`
}

// streamProgressJSON is a "scan_progress" event's data: a new scan of the
// system is being scored; stage is "names" (done of total names looked up).
type streamProgressJSON struct {
	SystemID int32  `json:"system_id"`
	Stage    string `json:"stage"`
	Done     int    `json:"done"`
	Total    int    `json:"total"`
}

// streamKillHere is a "kill_here" event's data.
type streamKillHere struct {
	SystemID int32          `json:"system_id"`
	Kill     *scan.KillHere `json:"kill"`
	Quiet    bool           `json:"quiet"`
}

// streamIDJSON is the data of events that only name a system ("card_expired")
// and of those that carry nothing else ("session_changed").
type streamIDJSON struct {
	SystemID int32 `json:"system_id"`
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
	switch ev.Type {
	case live.EventScanProgress:
		return streamProgressJSON{SystemID: ev.SystemID, Stage: ev.Stage, Done: ev.Done, Total: ev.Total}
	case live.EventCardStart:
		out := streamCardStart{SystemID: ev.SystemID, Scan: s.streamScan(r, ev.Scan, names)}
		if c := ev.Card; c != nil {
			out.Card = streamCardStartJSON{SystemID: c.SystemID, SystemName: c.SystemName, Security: c.Security,
				Space: c.Space, Compared: c.Compared, Arrived: c.Arrived, Left: c.Left, Total: ev.Total, Scanning: c.Scanning, KillsHere: c.KillsHere}
		}
		return out
	case live.EventCardRows:
		out := streamCardRows{SystemID: ev.SystemID, Rows: ev.Rows, Scored: ev.Scored, Total: ev.Total, Raised: ev.Raised}
		if ev.Result != nil {
			out.Verdict, out.Groups = ev.Result.Verdict, ev.Result.Groups
		}
		return out
	case live.EventCardDone:
		out := streamCardDone{SystemID: ev.SystemID, Raised: ev.Raised}
		if ev.Result != nil {
			out.Verdict, out.Groups = ev.Result.Verdict, ev.Result.Groups
		}
		if c := ev.Card; c != nil {
			out.Unresolved, out.Watch, out.Hash = c.Unresolved, c.Watch, c.Hash
		}
		return out
	case live.EventKillHere:
		return streamKillHere{SystemID: ev.SystemID, Kill: ev.Kill, Quiet: ev.Quiet}
	case live.EventScanFailed:
		return streamScanFailed{SystemID: ev.SystemID, Reason: ev.Reason}
	case live.EventCard:
		out := streamSnapshot{SystemID: ev.SystemID, Raised: ev.Raised, Scan: s.streamScan(r, ev.Scan, names)}
		if ev.Card != nil {
			c := *ev.Card // a copy: the hub's card is shared
			c.Result.Pilots = nil
			out.Card = &c
		}
		return out
	}
	return streamIDJSON{SystemID: ev.SystemID}
}

// streamScan is the scan's JSON with its submitter's name (cached in names).
func (s *Server) streamScan(r *http.Request, sc *store.Scan, names map[string]string) *streamScanJSON {
	if sc == nil {
		return nil
	}
	name, ok := names[sc.SubmittedBy]
	if !ok {
		if u, found, err := s.auth.users.GetUser(r.Context(), sc.SubmittedBy); err == nil && found {
			name = u.Username
		}
		names[sc.SubmittedBy] = name
	}
	return &streamScanJSON{
		ID: sc.ID, SubmittedBy: sc.SubmittedBy, SubmittedByName: name,
		ScannerCharacter: sc.ScannerCharacter, Source: sc.Source, CreatedAt: sc.CreatedAt,
		ExpiresAt: sc.CreatedAt.Add(s.deps.CardTTL),
	}
}
