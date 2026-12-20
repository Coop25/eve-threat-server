package web

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Coop25/eve-threat-server/internal/scan"
	"github.com/Coop25/eve-threat-server/internal/store"
)

const (
	// minScanBody is the smallest paste-box body cap; it grows with the scan
	// limit to leave room for JSON escaping (see Server.scanBodyLimit).
	minScanBody = 512 << 10
	// publishTimeout bounds scoring a new scan for the session's pages. A
	// big local of names the server has never seen takes ESI a while; past
	// this the scan is dropped and its pages never get the final card.
	publishTimeout = 2 * time.Minute
	// maxSystemMatches caps /api/systems.
	maxSystemMatches = 10
	// maxNearJumps is the widest area /api/systems/near lists.
	maxNearJumps = 5
)

var errUnknownSystem = errors.New("unknown system")

// resolveSystem reads a JSON system field: absent, null or "" is 0 (unknown
// system); otherwise a name or a numeric ID (number or string) of a known
// system.
func (s *Server) resolveSystem(raw json.RawMessage) (int32, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return 0, nil
	}
	var str string
	if err := json.Unmarshal(raw, &str); err != nil {
		var n json.Number
		if json.Unmarshal(raw, &n) != nil {
			return 0, errUnknownSystem
		}
		str = n.String()
	}
	str = strings.TrimSpace(str)
	if str == "" {
		return 0, nil
	}
	idx := s.deps.Systems()
	if id, err := strconv.ParseInt(str, 10, 32); err == nil {
		if id > 0 && idx.SystemName(int32(id)) != "" {
			return int32(id), nil
		}
		return 0, errUnknownSystem
	}
	if id, ok := idx.SystemByName(str); ok {
		return id, nil
	}
	return 0, errUnknownSystem
}

// submitScan parses text, stores the scan in the user's current session,
// makes it the session's card for its system and scores and publishes it to
// the session's open pages in the background: a big local takes seconds to
// score, and the pages follow it through scan_progress events.
func (s *Server) submitScan(ctx context.Context, userID, text string, systemID int32, character, source string) (store.Session, error) {
	names, err := scan.ParseNamesWithin(text, s.deps.ScanLimits)
	if err != nil {
		return store.Session{}, err
	}
	cur, err := s.deps.Sessions.CurrentSession(ctx, userID)
	if err != nil {
		return store.Session{}, err
	}
	// After a restart the hub has no previous scan of this system: read it
	// before this one is stored, so this scan is still compared with it.
	var prev *store.Scan
	if !s.deps.Hub.HasCard(cur.ID, systemID) {
		prev = s.lastScanOf(ctx, cur.ID, systemID)
	}
	sc, err := s.deps.Sessions.AddScan(ctx, store.Scan{
		SessionID: cur.ID, SubmittedBy: userID, ScannerCharacter: character,
		SystemID: systemID, PilotNames: names, Source: source,
	})
	if err != nil {
		return store.Session{}, err
	}
	if prev != nil {
		s.deps.Hub.Seed(*prev)
	}
	// The pages must get the card after this request has answered.
	publish := s.deps.Hub.BeginScan(sc)
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), publishTimeout)
	go func() {
		defer cancel()
		publish(pctx)
	}()
	return cur, nil
}

// lastScanOf is the session's newest live scan of the system from the
// store, or nil (none, or the read failed: the scan just goes uncompared).
func (s *Server) lastScanOf(ctx context.Context, sessionID string, systemID int32) *store.Scan {
	scans, err := s.deps.Sessions.LatestScansBySystem(ctx, sessionID, s.deps.Now().Add(-s.deps.CardTTL))
	if err != nil {
		log.Printf("previous scan (session %s, system %d): %v", sessionID, systemID, err)
		return nil
	}
	for i := range scans {
		if scans[i].SystemID == systemID {
			return &scans[i]
		}
	}
	return nil
}

// writeScanError maps submitScan errors to responses.
func (s *Server) writeScanError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, scan.ErrTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, s.deps.ScanLimits.TooLargeMessage())
	case errors.Is(err, scan.ErrNoNames):
		writeError(w, http.StatusUnprocessableEntity, "no character names found")
	default:
		log.Printf("submit scan: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to submit scan")
	}
}

// handlePostScan is the paste box: {text, system} -> {session}.
func (s *Server) handlePostScan(w http.ResponseWriter, r *http.Request) {
	sess, _ := SessionFrom(r.Context())
	var body struct {
		Text   string          `json:"text"`
		System json.RawMessage `json:"system"`
	}
	if !decodeJSONBodyLimit(w, r, &body, s.scanBodyLimit()) {
		return
	}
	systemID, err := s.resolveSystem(body.System)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	// The request answers before the scan is scored, so nothing else holds
	// a user back: the same limit as a desktop token, per user. Checked
	// after validation so a mistyped request does not use up the burst.
	if ok, wait := s.tokenLimit.allow("user:"+sess.UserID, s.deps.Now()); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(wait.Seconds())))))
		writeError(w, http.StatusTooManyRequests, "too many scans; slow down")
		return
	}
	cur, err := s.submitScan(r.Context(), sess.UserID, body.Text, systemID, "", "paste")
	if err != nil {
		s.writeScanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"session": cur.ID})
}

type systemJSON struct {
	ID       int32   `json:"id"`
	Name     string  `json:"name"`
	Security float64 `json:"security"`
}

// handleSystems autocompletes system names: prefix matches, then contains.
func (s *Server) handleSystems(w http.ResponseWriter, r *http.Request) {
	matches := s.deps.Systems().SearchSystems(r.URL.Query().Get("q"), maxSystemMatches)
	out := make([]systemJSON, 0, len(matches))
	for _, m := range matches {
		out = append(out, systemJSON{ID: m.ID, Name: m.Name, Security: m.Security})
	}
	writeJSON(w, http.StatusOK, out)
}

type nearSystemJSON struct {
	systemJSON
	Jumps int `json:"jumps"`
}

// handleSystemsNear lists the known-space systems within ?jumps= (0 to
// maxNearJumps, default 1) of ?id=, nearest first and then by name, to fill
// war mode's list. At most maxWarSystems are listed; truncated says more are
// in range.
func (s *Server) handleSystemsNear(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id, err := strconv.ParseInt(q.Get("id"), 10, 32)
	if err != nil || id <= 0 || id >= wormholeSystemMin {
		writeError(w, http.StatusBadRequest, "id must be a known-space system ID")
		return
	}
	jumps := 1
	if q.Has("jumps") {
		if jumps, err = strconv.Atoi(q.Get("jumps")); err != nil || jumps < 0 || jumps > maxNearJumps {
			writeError(w, http.StatusBadRequest, "jumps must be 0 to "+strconv.Itoa(maxNearJumps))
			return
		}
	}
	idx := s.deps.Systems()
	if _, ok := idx.SystemSecurity(int32(id)); !ok {
		writeError(w, http.StatusNotFound, errUnknownSystem.Error())
		return
	}
	var out []nearSystemJSON
	for sid, d := range idx.JumpsWithin(int32(id), jumps) {
		sec, ok := idx.SystemSecurity(sid)
		if !ok || sid >= wormholeSystemMin {
			continue
		}
		out = append(out, nearSystemJSON{systemJSON{ID: sid, Name: idx.SystemName(sid), Security: sec}, d})
	}
	slices.SortFunc(out, func(a, b nearSystemJSON) int {
		return cmp.Or(cmp.Compare(a.Jumps, b.Jumps), cmp.Compare(a.Name, b.Name))
	})
	truncated := len(out) > maxWarSystems
	if truncated {
		out = out[:maxWarSystems]
	}
	writeJSON(w, http.StatusOK, map[string]any{"systems": out, "truncated": truncated})
}

// scanBodyLimit caps a paste-box request: twice the scan's byte limit for
// JSON escaping, and never under minScanBody.
func (s *Server) scanBodyLimit() int64 {
	return max(minScanBody, 2*int64(s.deps.ScanLimits.MaxBytes))
}
