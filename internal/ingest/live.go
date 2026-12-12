// Package ingest follows the R2Z2 live feed and backfills from daily archives.
package ingest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/zkill"
)

const (
	minWait        = 6 * time.Second  // R2Z2: wait at least 6s after a 404
	maxWait        = 60 * time.Second // backoff cap
	pointerRetry   = 30 * time.Second // wait for the pointer's 5 minute limit
	gapAfter       = 24 * time.Hour   // feed files are kept at least this long
	gapAfter404s   = 5
	refreshEvery   = 5 // forward items between refreshes
	fullBackoffAt  = 3 // the third consecutive 404 starts doubling
	maxLogErrBytes = 300
)

// Source is the part of zkill.Client the live ingester uses.
type Source interface {
	SequencePointer(ctx context.Context) (int64, error)
	Sequence(ctx context.Context, seq int64) (zkill.Envelope, error)
}

// LiveStore is the part of the store the live ingester uses.
type LiveStore interface {
	GetCheckpoint(ctx context.Context) (seq int64, lastSuccess time.Time, ok bool, err error)
	SaveCheckpoint(ctx context.Context, seq int64, at time.Time) error
	CommitLive(ctx context.Context, km killmail.Killmail, nextSeq int64) (changed bool, err error)
	UpsertKillmails(ctx context.Context, kms []killmail.Killmail) ([]int64, error)
	RecordGap(ctx context.Context, from, to time.Time) error
	QueueBackfillDays(ctx context.Context, days []time.Time) error
	SetIngestError(ctx context.Context, msg string, banned bool) error
}

// Clock makes time and waiting injectable.
type Clock struct {
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error
}

// Live follows the R2Z2 feed in order from a checkpoint.
type Live struct {
	src    Source
	st     LiveStore
	onKill func(killmail.Killmail)
	clock  Clock

	next        int64     // next forward sequence to fetch
	lastSuccess time.Time // last committed item (zero if none yet)
	n404        int       // consecutive 404s on the forward sequence
	failures    int       // consecutive bad items or transient errors
	gapHandled  bool      // a gap was recorded since the last success

	sinceRefresh int
	refreshQ     []int64
	refreshSet   map[int64]struct{}
}

// NewLive builds a live ingester. onKill (optional) is called for every
// killmail that a commit or refresh actually inserted or changed.
func NewLive(src Source, st LiveStore, onKill func(killmail.Killmail), clock Clock) *Live {
	return &Live{src: src, st: st, onKill: onKill, clock: clock, refreshSet: map[int64]struct{}{}}
}

// Run ingests until ctx is cancelled (returning ctx.Err()) or the source
// reports a ban (returning an error wrapping zkill.ErrBanned).
func (l *Live) Run(ctx context.Context) error {
	if err := l.start(ctx); err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if l.sinceRefresh >= refreshEvery && len(l.refreshQ) > 0 {
			l.sinceRefresh = 0
			if err := l.refreshOne(ctx); err != nil {
				return err
			}
			continue
		}
		if err := l.forward(ctx); err != nil {
			return err
		}
	}
}

func (l *Live) start(ctx context.Context) error {
	var seq int64
	var ok bool
	if err := l.retry(ctx, "read checkpoint", func() (err error) {
		seq, l.lastSuccess, ok, err = l.st.GetCheckpoint(ctx)
		return err
	}); err != nil {
		return err
	}
	if ok {
		l.next = seq
		return nil
	}
	p, err := l.fetchPointer(ctx)
	if err != nil {
		return err
	}
	l.next = p
	// Persist the starting point so a restart before the first kill resumes here.
	now := l.clock.Now()
	if err := l.retry(ctx, "save checkpoint", func() error { return l.st.SaveCheckpoint(ctx, p, now) }); err != nil {
		return err
	}
	l.lastSuccess = now
	return nil
}

func (l *Live) forward(ctx context.Context) error {
	seq := l.next
	env, err := l.src.Sequence(ctx, seq)
	if errors.Is(err, zkill.ErrNotFound) {
		return l.handle404(ctx)
	}
	if err != nil {
		return l.handleErr(ctx, err, seq)
	}
	l.n404 = 0
	km, err := normalize(env)
	if err != nil {
		return l.backoff(ctx, fmt.Sprintf("sequence %d: %v", seq, err))
	}
	changed, err := l.st.CommitLive(ctx, km, seq+1)
	if err != nil {
		return l.backoff(ctx, fmt.Sprintf("commit sequence %d: %v", seq, err))
	}
	l.next = seq + 1
	l.failures = 0
	l.lastSuccess = l.clock.Now()
	l.gapHandled = false
	l.sinceRefresh++
	if env.SequenceUpdated != nil {
		l.enqueueRefresh(*env.SequenceUpdated, seq)
	}
	if changed {
		l.notify(km)
	}
	return nil
}

// normalize turns an envelope into a killmail. The client returns a zero
// Envelope for bodies like {}, which must not count as a real item.
func normalize(env zkill.Envelope) (killmail.Killmail, error) {
	if env.KillmailID == 0 {
		return killmail.Killmail{}, errors.New("envelope has no killmail_id")
	}
	km, err := killmail.FromLive(env.ESI, env.ZKB)
	if err != nil {
		return km, err
	}
	return km, nil
}

func (l *Live) notify(km killmail.Killmail) {
	if l.onKill != nil {
		l.onKill(km)
	}
}

func (l *Live) enqueueRefresh(updated, current int64) {
	if updated >= current { // not an earlier file
		return
	}
	if _, dup := l.refreshSet[updated]; dup {
		return
	}
	l.refreshSet[updated] = struct{}{}
	l.refreshQ = append(l.refreshQ, updated)
}

// refreshOne re-fetches the oldest queued earlier sequence. It never touches
// the checkpoint. A 404 or any other failure drops the entry; a 429 keeps it.
func (l *Live) refreshOne(ctx context.Context) error {
	seq := l.refreshQ[0]
	drop := func() {
		l.refreshQ = l.refreshQ[1:]
		delete(l.refreshSet, seq)
	}
	env, err := l.src.Sequence(ctx, seq)
	var ra *zkill.RetryAfterError
	switch {
	case err == nil:
	case errors.Is(err, zkill.ErrNotFound):
		slog.Info("live: refresh sequence gone, dropping", "seq", seq)
		drop()
		return nil
	case errors.Is(err, zkill.ErrBanned):
		return l.ban(ctx, err)
	case errors.As(err, &ra):
		return l.clock.Sleep(ctx, ra.Wait)
	case ctx.Err() != nil:
		return ctx.Err()
	default:
		slog.Warn("live: refresh failed, dropping", "seq", seq, "err", err)
		drop()
		return nil
	}
	drop()
	km, err := normalize(env)
	if err != nil {
		slog.Warn("live: refresh item unusable, dropping", "seq", seq, "err", err)
		return nil
	}
	ids, err := l.st.UpsertKillmails(ctx, []killmail.Killmail{km})
	if err != nil {
		slog.Warn("live: refresh upsert failed", "seq", seq, "err", err)
		return nil
	}
	for _, id := range ids {
		if id == km.ID {
			l.notify(km)
		}
	}
	return nil
}

func (l *Live) handle404(ctx context.Context) error {
	l.n404++
	if err := l.clock.Sleep(ctx, wait404(l.n404)); err != nil {
		return err
	}
	if l.n404 >= gapAfter404s && !l.gapHandled && !l.lastSuccess.IsZero() &&
		l.clock.Now().Sub(l.lastSuccess) > gapAfter {
		return l.recoverGap(ctx)
	}
	return nil
}

// wait404 is 6s for the first two 404s, then doubles (12s, 24s, 48s) up to 60s.
func wait404(n int) time.Duration {
	d := minWait
	for i := fullBackoffAt; i <= n && d < maxWait; i++ {
		d *= 2
	}
	return min(d, maxWait)
}

// recoverGap records the outage, queues every UTC day it touches for backfill
// and jumps to a fresh pointer. The stored last-success time is kept as is.
func (l *Live) recoverGap(ctx context.Context) error {
	from, to := l.lastSuccess, l.clock.Now()
	slog.Warn("live: feed outage longer than retention, recording gap", "from", from, "to", to)
	if err := l.retry(ctx, "record gap", func() error {
		if err := l.st.RecordGap(ctx, from, to); err != nil {
			return err
		}
		return l.st.QueueBackfillDays(ctx, utcDays(from, to))
	}); err != nil {
		return err
	}
	p, err := l.fetchPointer(ctx)
	if err != nil {
		return err
	}
	if err := l.retry(ctx, "save checkpoint", func() error { return l.st.SaveCheckpoint(ctx, p, from) }); err != nil {
		return err
	}
	l.next, l.n404, l.gapHandled = p, 0, true
	return nil
}

func utcDays(from, to time.Time) []time.Time {
	from, to = from.UTC(), to.UTC()
	var days []time.Time
	for d := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.UTC); !d.After(to); d = d.AddDate(0, 0, 1) {
		days = append(days, d)
	}
	return days
}

// fetchPointer reads the sequence pointer, waiting out the client's
// one-read-per-5-minutes limit rather than hammering it.
func (l *Live) fetchPointer(ctx context.Context) (int64, error) {
	for {
		p, err := l.src.SequencePointer(ctx)
		if err == nil {
			l.failures = 0
			return p, nil
		}
		if errors.Is(err, zkill.ErrPointerTooSoon) {
			if err := l.clock.Sleep(ctx, pointerRetry); err != nil {
				return 0, err
			}
			continue
		}
		if err := l.handleErr(ctx, err, 0); err != nil {
			return 0, err
		}
	}
}

// handleErr deals with a non-404 request failure. It returns nil when the
// caller should simply try again (after the sleep done here).
func (l *Live) handleErr(ctx context.Context, err error, seq int64) error {
	var ra *zkill.RetryAfterError
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, zkill.ErrBanned):
		return l.ban(ctx, err)
	case errors.As(err, &ra):
		slog.Warn("live: rate limited", "wait", ra.Wait)
		return l.clock.Sleep(ctx, ra.Wait)
	}
	return l.backoff(ctx, fmt.Sprintf("request (sequence %d): %v", seq, err))
}

func (l *Live) ban(ctx context.Context, err error) error {
	msg := err.Error()
	if serr := l.st.SetIngestError(ctx, msg, true); serr != nil {
		slog.Error("live: could not record ban", "err", serr)
	}
	slog.Error("live: banned, stopping", "err", err)
	return fmt.Errorf("live ingest stopped: %w", err)
}

// backoff logs and stores a failure and waits 6s, doubling per consecutive
// failure up to 60s, before the same request is retried. It never advances.
func (l *Live) backoff(ctx context.Context, msg string) error {
	l.failures++
	slog.Warn("live: retrying after failure", "failures", l.failures, "err", msg)
	if len(msg) > maxLogErrBytes {
		msg = msg[:maxLogErrBytes]
	}
	if err := l.st.SetIngestError(ctx, msg, false); err != nil {
		slog.Error("live: could not record error", "err", err)
	}
	d := minWait
	for i := 1; i < l.failures && d < maxWait; i++ {
		d *= 2
	}
	return l.clock.Sleep(ctx, min(d, maxWait))
}

// retry runs fn until it succeeds, backing off between attempts.
func (l *Live) retry(ctx context.Context, what string, fn func() error) error {
	for {
		err := fn()
		if err == nil {
			l.failures = 0
			return nil
		}
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if berr := l.backoff(ctx, what+": "+err.Error()); berr != nil {
			return berr
		}
	}
}
