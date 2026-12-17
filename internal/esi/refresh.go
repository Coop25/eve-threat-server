package esi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
)

const (
	// MaxRefreshBatch is the most characters /characters/affiliation/ takes
	// in one call; a wave never sends more.
	MaxRefreshBatch = idsChunk
	// refreshMaxBackoff caps the wait after repeated failed waves.
	refreshMaxBackoff = 2 * time.Hour
	// DefaultRefreshAfter is the age at which the refresher checks a
	// character again. Scans take cached affiliations as they are, so this
	// is how fresh a known capsuleer's corporation and alliance are.
	DefaultRefreshAfter = 6 * time.Hour
	// refreshMinAge is the youngest data a wave takes to fill itself up:
	// ESI caches affiliations for about an hour, so asking sooner only gets
	// the same answer.
	refreshMinAge = time.Hour
	// refreshErrorFloor is the ESI error budget below which a wave is
	// skipped: scans need the budget more.
	refreshErrorFloor = 50
	// OfflineRetry is how long the refresher waits before asking again
	// when Tranquility is down; downtime has no fixed length.
	OfflineRetry = 10 * time.Minute
)

// RefreshOptions shape the affiliation refresher's waves.
type RefreshOptions struct {
	// Batch is how many characters one wave checks (1 to MaxRefreshBatch).
	Batch int
	// MinWait and MaxWait bound the random wait before each wave, the
	// first one included.
	MinWait, MaxWait time.Duration
	// RefreshAfter is the age at which a character is checked again; 0
	// means DefaultRefreshAfter.
	RefreshAfter time.Duration
}

// Refresher keeps cached characters' corporations and alliances fresh in
// the background, in small waves at random intervals. A wave runs when some
// character's affiliation is older than RefreshAfter and checks the Batch
// oldest, filling up with characters not yet due (but never data under
// refreshMinAge old: ESI's cache would give the same answer). Scans never
// refresh a cached character's affiliation themselves: this is the only path
// that does.
type Refresher struct {
	c   *Client
	st  *store.Store
	opt RefreshOptions

	// Now, Sleep and Rand are replaceable in tests. Rand returns a number
	// in [0, n).
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error
	Rand  func(n int64) int64

	mu     sync.Mutex
	status RefreshStatus
}

// RefreshStatus is what the refresher has done, for the admin page.
type RefreshStatus struct {
	Batch            int
	MinWait, MaxWait time.Duration
	// StaleAfter is the age past which a capsuleer is due: a wave runs
	// when one is. MinAge is the youngest data a wave takes to fill up.
	StaleAfter, MinAge time.Duration
	// NextWave is when the next wave is due; zero before Run starts.
	NextWave time.Time
	// LastWave is when the last wave ran (zero: none since startup), how
	// many capsuleers it checked (0 when none were stale or it was skipped)
	// and its error ("" when it worked).
	LastWave    time.Time
	LastChecked int
	LastError   string
	// Failures is how many waves in a row failed.
	Failures int
	// Checked is how many capsuleers the waves checked since startup.
	Checked int
	// Offline is why the last wave was held back, "" when it was not: ESI
	// said Tranquility is down, and waves are asked again every
	// OfflineRetry. A hold is neither a wave nor a failure, so LastWave,
	// LastError and Failures keep what the last real wave did.
	Offline string
}

// Status returns the refresher's state.
func (r *Refresher) Status() RefreshStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status
}

// NewRefresher builds a Refresher; Batch is clamped to 1..MaxRefreshBatch
// and MaxWait raised to MinWait if below it.
func NewRefresher(c *Client, st *store.Store, opt RefreshOptions) *Refresher {
	opt.Batch = min(max(opt.Batch, 1), MaxRefreshBatch)
	opt.MaxWait = max(opt.MaxWait, opt.MinWait)
	if opt.RefreshAfter <= 0 {
		opt.RefreshAfter = DefaultRefreshAfter
	}
	r := &Refresher{c: c, st: st, opt: opt, Now: time.Now, Sleep: sleepCtx, Rand: rand.Int64N}
	r.status = RefreshStatus{Batch: opt.Batch, MinWait: opt.MinWait, MaxWait: opt.MaxWait, StaleAfter: opt.RefreshAfter, MinAge: refreshMinAge}
	return r
}

// Run waits, runs a wave, and repeats until ctx ends. It never starts with
// a wave, so a restart does not send a burst. A failed wave doubles the
// next wait (up to refreshMaxBackoff) until a wave succeeds. A wave held
// back because Tranquility is offline is tried again after OfflineRetry; that
// is not a failure, so downtime does not grow the backoff.
func (r *Refresher) Run(ctx context.Context) error {
	failures := 0
	offline := false
	for {
		d := r.wait(failures)
		if offline {
			d = OfflineRetry
		}
		r.mu.Lock()
		r.status.NextWave = r.Now().Add(d)
		r.mu.Unlock()
		if err := r.Sleep(ctx, d); err != nil {
			return err
		}
		n, err := r.Wave(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var down *OfflineError
		if errors.As(err, &down) {
			if !offline {
				slog.Info("affiliation refresh: Tranquility is offline, holding waves", "reason", down.Reason, "retry", OfflineRetry)
			}
			offline = true
			r.mu.Lock()
			r.status.Offline = down.Reason
			r.mu.Unlock()
			continue
		}
		if offline {
			slog.Info("affiliation refresh: Tranquility is back online")
		}
		offline = false
		r.mu.Lock()
		r.status.Offline = ""
		r.status.LastWave, r.status.LastChecked, r.status.LastError = r.Now(), n, ""
		if err != nil {
			failures++
			r.status.LastError = err.Error()
			slog.Warn("affiliation refresh: wave failed", "err", err, "failures", failures)
		} else {
			failures = 0
			r.status.Checked += n
			if n > 0 {
				slog.Info("affiliation refresh: wave done", "characters", n)
			}
		}
		r.status.Failures = failures
		r.mu.Unlock()
	}
}

// OfflineError is Wave's answer when ESI says Tranquility cannot take it.
type OfflineError struct{ Reason string }

func (e *OfflineError) Error() string { return "Tranquility is offline: " + e.Reason }

// tranquilityDown asks ESI's /status/ whether Tranquility is down: during
// downtime it answers 503 or 504, and with vip set while only CCP staff may
// log in. It returns why, or "" when it is up or the answer says nothing
// about downtime (any other error: the wave goes ahead and fails or works on
// its own).
func (r *Refresher) tranquilityDown(ctx context.Context) string {
	st, err := r.c.ServerStatus(ctx)
	var se *StatusError
	switch {
	case errors.As(err, &se) && (se.Status == http.StatusServiceUnavailable || se.Status == http.StatusGatewayTimeout):
		return fmt.Sprintf("ESI status answered HTTP %d", se.Status)
	case err == nil && st.VIP:
		return "VIP mode, CCP staff only"
	}
	return ""
}

// wait is a random wait in [MinWait, MaxWait], doubled for each failure in
// a row, at most refreshMaxBackoff (or MaxWait when that is longer).
func (r *Refresher) wait(failures int) time.Duration {
	d := r.opt.MinWait
	if span := r.opt.MaxWait - r.opt.MinWait; span > 0 {
		d += time.Duration(r.Rand(int64(span) + 1))
	}
	for i := 0; i < failures && d < refreshMaxBackoff; i++ {
		d *= 2
	}
	if failures > 0 {
		d = min(d, max(refreshMaxBackoff, r.opt.MaxWait))
	}
	return d
}

// Wave runs when some character's last check is older than RefreshAfter: it
// checks the affiliation of the Batch characters checked longest ago (those
// due first, then the next oldest to fill the call, none checked within
// refreshMinAge) in one ESI call, saves them, and looks up the names of
// corporations and alliances not yet known (a failure there is only logged).
// It returns how many characters it checked; 0 with no call when none are
// due or ESI's error budget is low. Before calling it asks whether
// Tranquility is up, and returns an *OfflineError, without calling, when not.
func (r *Refresher) Wave(ctx context.Context) (int, error) {
	// Only a reading from the current error window counts: an old low
	// reading would stop the waves for good on a server nobody scans from.
	if remain, ok := r.c.ErrorBudget(); ok && remain < refreshErrorFloor {
		slog.Info("affiliation refresh: skipping a wave, ESI error budget is low", "remain", remain)
		return 0, nil
	}
	now := r.Now()
	// Oldest first; the oldest says whether anything is due at all.
	cs, err := r.st.OldestCharacters(ctx, now.Add(-refreshMinAge), r.opt.Batch)
	if err != nil || len(cs) == 0 || !cs[0].CheckedAt.Before(now.Add(-r.opt.RefreshAfter)) {
		return 0, err
	}
	// Only now, with a call to make: asking costs a request, and during
	// downtime an error from ESI's budget.
	if why := r.tranquilityDown(ctx); why != "" {
		return 0, &OfflineError{Reason: why}
	}
	ids := make([]int64, len(cs))
	for i, c := range cs {
		ids[i] = c.ID
	}
	affs, err := r.c.Affiliations(ctx, ids)
	if err != nil {
		return 0, fmt.Errorf("affiliations for %d characters: %w", len(ids), err)
	}
	got := make([]store.AffiliationUpdate, 0, len(affs))
	var entities []int64
	kinds := map[int64]string{}
	for id, a := range affs {
		got = append(got, store.AffiliationUpdate{ID: id, CorporationID: a.CorporationID, AllianceID: a.AllianceID})
		for e, kind := range map[int64]string{a.CorporationID: "corporation", a.AllianceID: "alliance"} {
			if e != 0 && kinds[e] == "" {
				kinds[e] = kind
				entities = append(entities, e)
			}
		}
	}
	if err := r.st.SaveAffiliations(ctx, ids, got, now); err != nil {
		return 0, err
	}
	r.nameEntities(ctx, entities, kinds)
	return len(ids), nil
}

// nameEntities looks up and saves the names of the IDs not yet known; kinds
// says which are corporations and which alliances.
func (r *Refresher) nameEntities(ctx context.Context, ids []int64, kinds map[int64]string) {
	known, err := r.st.EntityNames(ctx, ids)
	if err != nil {
		slog.Warn("affiliation refresh: entity names", "err", err)
		return
	}
	var want []int64
	for _, id := range ids {
		if _, ok := known[id]; !ok {
			want = append(want, id)
		}
	}
	if len(want) == 0 {
		return
	}
	names, err := r.c.Names(ctx, want)
	if err == nil {
		err = r.st.SaveEntities(ctx, entitiesOf(names, kinds))
	}
	if err != nil {
		slog.Warn("affiliation refresh: entity names", "err", err, "ids", len(want))
	}
}
