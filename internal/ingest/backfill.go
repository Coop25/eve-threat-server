package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/threat"
	"github.com/Coop25/eve-threat-server/internal/zkill"
)

const (
	backfillPassEvery = time.Hour // new days appear daily; re-check hourly
	upsertBatch       = 1000
)

// DaySource is the part of zkill.Client the backfill uses.
type DaySource interface {
	DayTotals(ctx context.Context) (map[string]int, error)
	RawDay(ctx context.Context, day time.Time, fn func(id int64, esi json.RawMessage) error) error
}

// BackfillStore is the part of the store the backfill uses.
type BackfillStore interface {
	EnsureBackfillRange(ctx context.Context, from, to time.Time) error
	NextBackfillDay(ctx context.Context) (time.Time, bool, error)
	MarkBackfillDay(ctx context.Context, day time.Time, status string, count, skipped int) error
	UpsertKillmails(ctx context.Context, kms []killmail.Killmail) ([]int64, error)
	SaveConcordKills(ctx context.Context, kills []killmail.ConcordKill) error
	MarkMidnightGanks(ctx context.Context, day time.Time, window time.Duration) (int64, error)
	SetIngestError(ctx context.Context, msg string, banned bool) error
}

// Backfill loads the last N days from the R2Z2 daily archives. It never
// triggers scoring: archive rows are history, not news.
type Backfill struct {
	c     DaySource
	st    BackfillStore
	s     killmail.Static
	clock Clock
	days  int
}

// NewBackfill builds a backfill covering today-days .. yesterday (UTC).
func NewBackfill(c DaySource, st BackfillStore, s killmail.Static, clock Clock, days int) *Backfill {
	return &Backfill{c: c, st: st, s: s, clock: clock, days: days}
}

// Run backfills until ctx is cancelled (returning ctx.Err()) or the source
// reports a ban (returning an error wrapping zkill.ErrBanned). Each pass
// queues the range, drains the due days, then sleeps an hour.
func (b *Backfill) Run(ctx context.Context) error {
	for {
		if err := b.pass(ctx); err != nil {
			if ctx.Err() != nil || errors.Is(err, zkill.ErrBanned) {
				return err
			}
			slog.Error("backfill: pass failed", "err", err)
		}
		if err := b.clock.Sleep(ctx, backfillPassEvery); err != nil {
			return err
		}
	}
}

func (b *Backfill) pass(ctx context.Context) error {
	today := b.clock.Now().UTC()
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	if err := b.st.EnsureBackfillRange(ctx, today.AddDate(0, 0, -b.days), today.AddDate(0, 0, -1)); err != nil {
		return err
	}
	var totals map[string]int // fetched at most once per pass
	for {
		day, ok, err := b.st.NextBackfillDay(ctx)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		if totals == nil {
			if totals, err = b.dayTotals(ctx); err != nil {
				return err
			}
		}
		if err := b.doDay(ctx, day, totals); err != nil {
			return err
		}
	}
}

func (b *Backfill) dayTotals(ctx context.Context) (map[string]int, error) {
	var totals map[string]int
	err := b.waitRetryAfter(ctx, func() (err error) {
		totals, err = b.c.DayTotals(ctx)
		return err
	})
	if err != nil {
		return nil, b.sourceErr(ctx, "day totals", err)
	}
	if totals == nil {
		totals = map[string]int{}
	}
	return totals, nil
}

// waitRetryAfter runs fn, sleeping out any 429 and trying again.
func (b *Backfill) waitRetryAfter(ctx context.Context, fn func() error) error {
	for {
		err := fn()
		var ra *zkill.RetryAfterError
		if !errors.As(err, &ra) {
			return err
		}
		slog.Warn("backfill: rate limited", "wait", ra.Wait)
		if serr := b.clock.Sleep(ctx, ra.Wait); serr != nil {
			return serr
		}
	}
}

// sourceErr records a ban and passes every error through unchanged.
func (b *Backfill) sourceErr(ctx context.Context, what string, err error) error {
	if errors.Is(err, zkill.ErrBanned) {
		if serr := b.st.SetIngestError(ctx, err.Error(), true); serr != nil {
			slog.Error("backfill: could not record ban", "err", serr)
		}
		slog.Error("backfill: banned, stopping", "err", err)
		return fmt.Errorf("backfill stopped: %w", err)
	}
	return fmt.Errorf("%s: %w", what, err)
}

// doDay fetches one day and records its outcome. It returns an error only
// when the backfill must stop the pass (ban, cancellation, store failure);
// a day that merely failed is marked failed and the pass moves on.
func (b *Backfill) doDay(ctx context.Context, day time.Time, totals map[string]int) error {
	if _, ok := totals[day.Format("20060102")]; !ok {
		return b.st.MarkBackfillDay(ctx, day, "unavailable", 0, 0)
	}
	kms, concord, skipped, err := b.fetchDay(ctx, day)
	switch {
	case err == nil:
	case errors.Is(err, zkill.ErrNotFound):
		return b.st.MarkBackfillDay(ctx, day, "unavailable", 0, 0)
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, zkill.ErrBanned):
		return b.sourceErr(ctx, "raw day", err)
	default:
		slog.Warn("backfill: day failed", "day", day.Format("2006-01-02"), "err", err)
		return b.st.MarkBackfillDay(ctx, day, "failed", 0, 0)
	}
	for i := 0; i < len(kms); i += upsertBatch {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := b.st.UpsertKillmails(ctx, kms[i:min(i+upsertBatch, len(kms))]); err != nil {
			slog.Warn("backfill: store failed", "day", day.Format("2006-01-02"), "err", err)
			return b.st.MarkBackfillDay(ctx, day, "failed", 0, 0)
		}
	}
	// A gank just before midnight has its CONCORD kill in the next day's
	// file: keep this day's CONCORD kills and close the gap at both ends.
	if err := b.st.SaveConcordKills(ctx, concord); err != nil {
		slog.Warn("backfill: store failed", "day", day.Format("2006-01-02"), "err", err)
		return b.st.MarkBackfillDay(ctx, day, "failed", 0, 0)
	}
	if _, err := b.st.MarkMidnightGanks(ctx, day, threat.ConcordWindow); err != nil {
		slog.Warn("backfill: store failed", "day", day.Format("2006-01-02"), "err", err)
		return b.st.MarkBackfillDay(ctx, day, "failed", 0, 0)
	}
	if skipped > 0 {
		slog.Warn("backfill: day is partial", "day", day.Format("2006-01-02"), "stored", len(kms), "skipped", skipped)
		return b.st.MarkBackfillDay(ctx, day, "partial", len(kms), skipped)
	}
	return b.st.MarkBackfillDay(ctx, day, "done", len(kms), 0)
}

// fetchDay streams a day into normalized killmails (one day in memory), then
// adds "ganked" using the CONCORD kills seen in the same day, which it also
// returns. A killmail that
// does not parse is skipped, logged and counted; the day is then recorded as
// partial rather than done.
func (b *Backfill) fetchDay(ctx context.Context, day time.Time) (kms []killmail.Killmail, concord []killmail.ConcordKill, skipped int, err error) {
	err = b.waitRetryAfter(ctx, func() error {
		kms, concord, skipped = nil, nil, 0 // a retry restarts the file
		return b.c.RawDay(ctx, day, func(id int64, esi json.RawMessage) error {
			km, err := killmail.FromArchive(esi, b.s)
			if err != nil {
				slog.Warn("backfill: skipping killmail", "id", id, "err", err)
				skipped++
				return nil
			}
			kms = append(kms, km)
			if victim, at, ok := killmail.ConcordVictim(esi); ok {
				concord = append(concord, killmail.ConcordKill{KillmailID: id, CharacterID: victim, Time: at})
			}
			return nil
		})
	})
	if err != nil {
		return nil, nil, 0, err
	}
	byVictim := map[int64][]time.Time{}
	for _, c := range concord {
		byVictim[c.CharacterID] = append(byVictim[c.CharacterID], c.Time)
	}
	killmail.MarkArchiveGanks(kms, byVictim)
	return kms, concord, skipped, nil
}
