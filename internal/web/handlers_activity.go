package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/Coop25/eve-threat-server/internal/activity"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	activityMaxSystems  = 200     // per request, counting repeats
	activityWindowHours = 7 * 24  // the only window there is
	activityMaxBody     = 8 << 10 // bytes

	// activityTimeLimit covers reading the body, waiting for a turn and the
	// query together.
	activityTimeLimit = store.ActivityTimeout
	// queryCanceled is the SQLSTATE of a statement Postgres stopped, as it
	// does at its own time limit.
	queryCanceled = "57014"
	// activityReads is how many reads may query the database at once.
	activityReads = 2

	activityRate  = 1.0 // reads per second per token; docs/activity-api.md promises both
	activityBurst = 5.0

	// activityLiveWithin is how lately the live feed must have been at its
	// head to count as live. It is stamped about every 3 minutes, or every 5
	// when no kill has come for 15 minutes.
	activityLiveWithin = 5 * time.Minute
	// activityStampAhead is how far after now that moment may be. One made
	// during the read is a little later; one far ahead is from before the
	// clock was set back.
	activityStampAhead = time.Minute
)

// ActivityStore is the slice of the store the kill activity endpoint needs.
type ActivityStore interface {
	SystemActivity(ctx context.Context, systems []int32, since, now time.Time) (store.ActivitySnapshot, error)
}

// activityGate lets activityReads reads query at once, and one per owner, so
// one group cannot take every slot.
type activityGate struct {
	slots  chan struct{}
	mu     sync.Mutex
	owners map[string]*ownerTurn
}

// ownerTurn is held by an owner's one read in the gate.
type ownerTurn struct {
	held  chan struct{}
	users int // holding or waiting; the gate forgets the owner at 0
}

func newActivityGate() *activityGate {
	return &activityGate{slots: make(chan struct{}, activityReads), owners: map[string]*ownerTurn{}}
}

// acquire waits for the owner's turn, then for a slot. The caller must call
// release once; it is nil when ctx ended first.
func (g *activityGate) acquire(ctx context.Context, owner string) (release func(), err error) {
	g.mu.Lock()
	turn := g.owners[owner]
	if turn == nil {
		turn = &ownerTurn{held: make(chan struct{}, 1)}
		g.owners[owner] = turn
	}
	turn.users++
	g.mu.Unlock()
	leave := func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if turn.users--; turn.users == 0 {
			delete(g.owners, owner)
		}
	}

	// The owner's turn comes first: a read waiting for it holds no slot.
	select {
	case turn.held <- struct{}{}:
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
	select {
	case g.slots <- struct{}{}:
	case <-ctx.Done():
		<-turn.held
		leave()
		return nil, ctx.Err()
	}
	return func() {
		<-g.slots
		<-turn.held
		leave()
	}, nil
}

// handleSystemActivity is POST /api/v1/systems/activity for other tools:
// bearer-token authenticated, no cookies. The systems asked about must never
// reach the log, so nothing here logs an error's text.
func (s *Server) handleSystemActivity(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	defer func() {
		// net/http would log the panic and its stack, arguments included.
		if p := recover(); p != nil {
			log.Printf("system activity: panic (%T)", p)
			writeError(w, http.StatusInternalServerError, "failed to load kill activity")
		}
	}()
	deadline := time.Now().Add(s.activityTimeout)
	ctx, cancel := context.WithDeadline(r.Context(), deadline)
	defer cancel()
	r = r.WithContext(ctx)
	// The context does not stop a body read. Only test recorders lack this.
	_ = http.NewResponseController(w).SetReadDeadline(deadline)

	auth, ok := s.bearerAuth(w, r, useReadKills)
	if !ok {
		return
	}
	if ok, wait := s.activityLimit.allow(auth.TokenID, s.deps.Now()); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(wait.Seconds())))))
		writeError(w, http.StatusTooManyRequests, "too many requests; slow down")
		return
	}
	systems, ok := readActivityRequest(w, r, deadline)
	if !ok {
		return
	}

	snap, now, err := s.readActivity(ctx, auth.UserID, systems)
	switch {
	case err == nil:
	case errors.Is(err, store.ErrStaticNotReady):
		writeUnavailable(w, "static data has not loaded yet; try again")
		return
	case activityEnded(w, r, deadline):
		return
	default:
		pgErr, ok := errors.AsType[*pgconn.PgError](err)
		if ok && pgErr.Code == queryCanceled {
			writeUnavailable(w, "took too long; try again")
			return
		}
		if ok {
			log.Printf("system activity: database error %s", pgErr.Code)
		} else {
			log.Print("system activity: read failed")
		}
		writeError(w, http.StatusInternalServerError, "failed to load kill activity")
		return
	}
	writeJSON(w, http.StatusOK, activity.Response{
		GeneratedAt: now.UTC().Truncate(time.Second),
		WindowHours: activityWindowHours,
		Coverage:    activityCoverage(snap, now),
		Systems:     activity.Summarize(snap, systems, now),
	})
}

// readActivityRequest returns the systems asked about, each once and in the
// order asked. When the request is not valid, or its body did not arrive by
// the deadline, it answers and returns false.
func readActivityRequest(w http.ResponseWriter, r *http.Request, deadline time.Time) ([]int32, bool) {
	if !requireJSON(w, r) {
		return nil, false
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, activityMaxBody))
	if err != nil {
		if _, tooBig := errors.AsType[*http.MaxBytesError](err); tooBig {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		} else if !activityEnded(w, r, deadline) {
			writeError(w, http.StatusBadRequest, "invalid request body")
		}
		return nil, false
	}
	var body struct {
		Systems     []int64 `json:"systems"` // wider than an ID, to tell too big from malformed
		WindowHours *int    `json:"window_hours"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	err = dec.Decode(&body)
	if err == nil {
		// Nothing may follow the object.
		if _, end := dec.Token(); end != io.EOF {
			err = errors.New("more than one value")
		}
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return nil, false
	}

	if n := len(body.Systems); n < 1 || n > activityMaxSystems {
		writeError(w, http.StatusUnprocessableEntity, "systems must list 1 to "+strconv.Itoa(activityMaxSystems)+" system IDs")
		return nil, false
	}
	if body.WindowHours != nil && *body.WindowHours != activityWindowHours {
		writeError(w, http.StatusUnprocessableEntity, "window_hours must be "+strconv.Itoa(activityWindowHours))
		return nil, false
	}
	systems := make([]int32, 0, len(body.Systems))
	seen := map[int32]bool{}
	for _, id := range body.Systems {
		if id < 1 || id > math.MaxInt32 {
			writeError(w, http.StatusUnprocessableEntity, "system IDs must be between 1 and "+strconv.Itoa(math.MaxInt32))
			return nil, false
		}
		if id := int32(id); !seen[id] {
			seen[id] = true
			systems = append(systems, id)
		}
	}
	return systems, true
}

// readActivity reads the window that ends now once the gate lets the owner
// in, and returns that now. It holds the gate for the read only, so a caller
// slow to take the answer keeps nobody waiting.
func (s *Server) readActivity(ctx context.Context, owner string, systems []int32) (store.ActivitySnapshot, time.Time, error) {
	release, err := s.activityGate.acquire(ctx, owner)
	if err != nil {
		return store.ActivitySnapshot{}, time.Time{}, err
	}
	defer release()
	now := s.deps.Now()
	snap, err := s.deps.Activity.SystemActivity(ctx, systems, activitySince(now), now)
	return snap, now, err
}

// activitySince is when the window ending at now starts.
func activitySince(now time.Time) time.Time { return now.Add(-activityWindowHours * time.Hour) }

// activityEnded reports whether a read failed because its time was up, which
// it answers, or because the caller hung up, which needs no answer. It goes
// by the clock: reaching the connection's read deadline also cancels the
// request's context, just as hanging up does.
func activityEnded(w http.ResponseWriter, r *http.Request, deadline time.Time) bool {
	if !time.Now().Before(deadline) {
		writeUnavailable(w, "took too long; try again")
		return true
	}
	return r.Context().Err() != nil
}

// activityCoverage says whether kills may be missing from a snapshot read at
// now. When the live feed is not live, the answer is never complete.
func activityCoverage(snap store.ActivitySnapshot, now time.Time) activity.Coverage {
	var c activity.Coverage
	if snap.CaughtUpAt != nil {
		at := snap.CaughtUpAt.UTC().Truncate(time.Second)
		c.CaughtUpAt = &at
		age := now.Sub(*snap.CaughtUpAt)
		c.Live = -activityStampAhead <= age && age <= activityLiveWithin
	}
	holes := false
	for _, h := range snap.Holes {
		if !h.End.After(activitySince(now)) {
			continue // the store lists every open gap, however old
		}
		holes = true
		if h.Kind == "live" {
			c.Live = false
		}
	}
	c.Complete = c.Live && !holes
	return c
}
