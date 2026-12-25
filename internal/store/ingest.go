package store

import (
	"context"
	"fmt"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
)

// Gap is a period the live feed may have missed.
type Gap struct {
	ID         int64
	Start, End time.Time
	DetectedAt time.Time
	ResolvedAt *time.Time // nil while open
}

// IngestStatus is the stored state of the live ingester.
type IngestStatus struct {
	HasCheckpoint bool
	Seq           int64
	LastSuccess   *time.Time
	// CaughtUpAt is the last time the live feed reached its head; it moves
	// during quiet stretches when no kill arrives.
	CaughtUpAt *time.Time
	LastError  string
	Banned     bool
	BanReason  string
	UpdatedAt  time.Time
}

// Saving a checkpoint is a success: it clears any stored error and ban flag.
// The first checkpoint ever saved also records when the live feed started.
const saveCheckpointSQL = `
INSERT INTO ingest_state (id, seq, last_success_at, last_error, banned, ban_reason, first_checkpoint_at, updated_at)
VALUES (1, $1, $2, NULL, false, NULL, $2, now())
ON CONFLICT (id) DO UPDATE SET seq = EXCLUDED.seq, last_success_at = EXCLUDED.last_success_at,
    last_error = NULL, banned = false, ban_reason = NULL,
    first_checkpoint_at = COALESCE(ingest_state.first_checkpoint_at, EXCLUDED.first_checkpoint_at), updated_at = now()`

// GetCheckpoint returns the next sequence to fetch and the last success time.
// ok is false until a checkpoint has been saved.
func (s *Store) GetCheckpoint(ctx context.Context) (seq int64, lastSuccess time.Time, ok bool, err error) {
	var sq *int64
	var at *time.Time
	rows, err := s.pool.Query(ctx, `SELECT seq, last_success_at FROM ingest_state WHERE id = 1`)
	if err != nil {
		return 0, time.Time{}, false, fmt.Errorf("get checkpoint: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		return 0, time.Time{}, false, rows.Err()
	}
	if err := rows.Scan(&sq, &at); err != nil {
		return 0, time.Time{}, false, fmt.Errorf("scan checkpoint: %w", err)
	}
	if sq == nil {
		return 0, time.Time{}, false, nil
	}
	if at != nil {
		lastSuccess = *at
	}
	return *sq, lastSuccess, true, nil
}

// SaveCheckpoint stores the next sequence to fetch and when the feed last succeeded.
func (s *Store) SaveCheckpoint(ctx context.Context, seq int64, at time.Time) error {
	if _, err := s.pool.Exec(ctx, saveCheckpointSQL, seq, at); err != nil {
		return fmt.Errorf("save checkpoint: %w", err)
	}
	return nil
}

// CommitLive upserts one live killmail and saves the checkpoint nextSeq in a
// single transaction, so the checkpoint never moves past an unstored kill.
// changed reports whether the upsert inserted or updated the row.
func (s *Store) CommitLive(ctx context.Context, km killmail.Killmail, nextSeq int64) (changed bool, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ids, err := UpsertKillmailsTx(ctx, tx, []killmail.Killmail{km})
	if err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, saveCheckpointSQL, nextSeq, time.Now().UTC()); err != nil {
		return false, fmt.Errorf("save checkpoint: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit: %w", err)
	}
	for _, id := range ids {
		if id == km.ID {
			changed = true
		}
	}
	return changed, nil
}

// MarkCaughtUp records that the live ingester reached the head of the feed at at.
func (s *Store) MarkCaughtUp(ctx context.Context, at time.Time) error {
	if _, err := s.pool.Exec(ctx, `
INSERT INTO ingest_state (id, caught_up_at, updated_at) VALUES (1, $1, now())
ON CONFLICT (id) DO UPDATE SET caught_up_at = EXCLUDED.caught_up_at, updated_at = now()`, at); err != nil {
		return fmt.Errorf("mark caught up: %w", err)
	}
	return nil
}

// SetLiveIngestEnabled tells coverage checks whether this process runs the
// live ingester. While it is off, everything since the feed was last current
// is a coverage hole. The default is on.
func (s *Store) SetLiveIngestEnabled(on bool) { s.liveOff.Store(!on) }

// RecordGap records an open gap. A gap that is still open and starts at the
// same instant is extended instead of duplicated, so re-detecting the same
// outage after a restart is idempotent.
func (s *Store) RecordGap(ctx context.Context, from, to time.Time) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE ingest_gaps SET gap_end = GREATEST(gap_end, $2) WHERE gap_start = $1 AND resolved_at IS NULL`, from, to)
	if err != nil {
		return fmt.Errorf("extend gap: %w", err)
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO ingest_gaps (gap_start, gap_end) VALUES ($1, $2)`, from, to); err != nil {
		return fmt.Errorf("record gap: %w", err)
	}
	return nil
}

// OpenGaps returns unresolved gaps, oldest first.
func (s *Store) OpenGaps(ctx context.Context) ([]Gap, error) {
	return openGaps(ctx, s.pool)
}

// openGaps is OpenGaps on the pool or inside a transaction.
func openGaps(ctx context.Context, q querier) ([]Gap, error) {
	rows, err := q.Query(ctx,
		`SELECT id, gap_start, gap_end, detected_at, resolved_at FROM ingest_gaps WHERE resolved_at IS NULL ORDER BY gap_start, id`)
	if err != nil {
		return nil, fmt.Errorf("open gaps: %w", err)
	}
	defer rows.Close()
	var out []Gap
	for rows.Next() {
		var g Gap
		if err := rows.Scan(&g.ID, &g.Start, &g.End, &g.DetectedAt, &g.ResolvedAt); err != nil {
			return nil, fmt.Errorf("scan gap: %w", err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// QueueBackfillDays marks each UTC calendar day of days as pending, creating
// the row if needed. Idempotent; a finished day is queued again.
func (s *Store) QueueBackfillDays(ctx context.Context, days []time.Time) error {
	if len(days) == 0 {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, d := range days {
		u := d.UTC()
		day := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
		if _, err := tx.Exec(ctx, `INSERT INTO backfill_days (day, status) VALUES ($1, 'pending')
            ON CONFLICT (day) DO UPDATE SET status = 'pending'`, day); err != nil {
			return fmt.Errorf("queue backfill day %s: %w", day.Format("2006-01-02"), err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// SetIngestError records the latest ingest error. banned also stores msg as
// the ban reason; a non-banned call clears a previous ban flag.
func (s *Store) SetIngestError(ctx context.Context, msg string, banned bool) error {
	var reason *string
	if banned {
		reason = &msg
	}
	_, err := s.pool.Exec(ctx, `
INSERT INTO ingest_state (id, last_error, banned, ban_reason, updated_at) VALUES (1, $1, $2, $3, now())
ON CONFLICT (id) DO UPDATE SET last_error = EXCLUDED.last_error, banned = EXCLUDED.banned,
    ban_reason = EXCLUDED.ban_reason, updated_at = now()`, msg, banned, reason)
	if err != nil {
		return fmt.Errorf("set ingest error: %w", err)
	}
	return nil
}

// IngestStatus returns the stored ingester state (zero value before any write).
func (s *Store) IngestStatus(ctx context.Context) (IngestStatus, error) {
	var st IngestStatus
	var seq *int64
	var lastErr, reason *string
	rows, err := s.pool.Query(ctx, `SELECT seq, last_success_at, caught_up_at, last_error, banned, ban_reason, updated_at FROM ingest_state WHERE id = 1`)
	if err != nil {
		return st, fmt.Errorf("ingest status: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		return st, rows.Err()
	}
	if err := rows.Scan(&seq, &st.LastSuccess, &st.CaughtUpAt, &lastErr, &st.Banned, &reason, &st.UpdatedAt); err != nil {
		return st, fmt.Errorf("scan ingest status: %w", err)
	}
	if seq != nil {
		st.HasCheckpoint, st.Seq = true, *seq
	}
	if lastErr != nil {
		st.LastError = *lastErr
	}
	if reason != nil {
		st.BanReason = *reason
	}
	return st, nil
}

// Retry delays for backfill days. An unavailable day waits unavailableRetry,
// or recentUnavailableRetry within recentDays of today (R2Z2 publishes a day's
// file some time after it ends); a failed day waits 1m doubling per attempt,
// capped at failedRetryCap.
const (
	unavailableRetry       = 6 * time.Hour
	recentUnavailableRetry = 45 * time.Minute
	recentDays             = 2
	failedRetryCap         = 30 * time.Minute
)

// liveStaleAfter is how long the live feed may go without reaching the head
// of the feed before the time since then counts as a coverage hole.
const liveStaleAfter = 10 * time.Minute

// Hole is a stretch of time the stored killmails may not cover: an open
// ingest gap, a UTC day covered by neither the backfill nor the live feed, or
// the time since the live feed was last current.
type Hole struct {
	Kind       string // "gap", "day" or "live"
	Start, End time.Time
	Status     string // backfill status for "day" holes, empty otherwise
}

// EnsureBackfillRange inserts every UTC day from..to (inclusive) that has no
// row yet as pending. Existing rows keep their status.
func (s *Store) EnsureBackfillRange(ctx context.Context, from, to time.Time) error {
	f, t := from.UTC(), to.UTC()
	f = time.Date(f.Year(), f.Month(), f.Day(), 0, 0, 0, 0, time.UTC)
	t = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	if t.Before(f) {
		return nil
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO backfill_days (day)
        SELECT d::date FROM generate_series($1::date, $2::date, interval '1 day') d
        ON CONFLICT (day) DO NOTHING`, f, t); err != nil {
		return fmt.Errorf("ensure backfill range: %w", err)
	}
	return nil
}

// NextBackfillDay returns the next day to fetch: pending days newest first,
// then unavailable and partial days last tried over 6h ago (45m for an
// unavailable day within the last 2 days), failed days whose backoff
// (1m doubling per attempt, capped at 30m) has passed, and done or partial
// days not yet fetched with their CONCORD kills kept (concord_checked),
// again 30m after a re-run that did not finish. ok is false when no day is
// due.
func (s *Store) NextBackfillDay(ctx context.Context) (day time.Time, ok bool, err error) {
	rows, err := s.pool.Query(ctx, `
SELECT day FROM backfill_days
WHERE status = 'pending'
   OR (status IN ('unavailable', 'partial') AND (last_attempt_at IS NULL OR last_attempt_at < now() -
        CASE WHEN status = 'unavailable' AND day >= (now() AT TIME ZONE 'UTC')::date - $3::int
             THEN $4::interval ELSE $1::interval END))
   OR (status = 'failed' AND (last_attempt_at IS NULL
        OR last_attempt_at < now() - LEAST($2::interval, interval '1 minute' * power(2, LEAST(attempts, 10) - 1))))
   OR (status IN ('done', 'partial') AND NOT concord_checked
        AND (last_attempt_at IS NULL OR last_attempt_at < now() - $2::interval))
ORDER BY (status = 'pending') DESC, day DESC
LIMIT 1`, unavailableRetry, failedRetryCap, recentDays, recentUnavailableRetry)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("next backfill day: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		return time.Time{}, false, rows.Err()
	}
	if err := rows.Scan(&day); err != nil {
		return time.Time{}, false, fmt.Errorf("scan backfill day: %w", err)
	}
	return day.UTC(), true, nil
}

// keepDone is true when an attempt that did not finish meets a day already
// done or partial: the day keeps what it had.
const keepDone = `(backfill_days.status IN ('done', 'partial') AND EXCLUDED.status IN ('failed', 'unavailable'))`

// MarkBackfillDay records the outcome of an attempt on day (skipped counts killmails
// that could not be stored, for a partial day). A failed attempt
// counts toward the backoff; done resets the counter and stores count. Marking
// a day done also resolves every open gap whose UTC days are all done. A done
// or partial day sets concord_checked. A failed or unavailable re-run of a
// done or partial day keeps its status and counts, so its kills, stored
// before, never read as a coverage hole; it is tried again later.
func (s *Store) MarkBackfillDay(ctx context.Context, day time.Time, status string, count, skipped int) error {
	u := day.UTC()
	d := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
INSERT INTO backfill_days (day, status, attempts, killmail_count, skipped_count, last_attempt_at, concord_checked)
VALUES ($1, $2, CASE WHEN $2 = 'failed' THEN 1 ELSE 0 END, $3, $4, now(), $2 IN ('done', 'partial'))
ON CONFLICT (day) DO UPDATE SET last_attempt_at = now(),
    concord_checked = backfill_days.concord_checked OR EXCLUDED.concord_checked,
    status = CASE WHEN `+keepDone+` THEN backfill_days.status ELSE EXCLUDED.status END,
    killmail_count = CASE WHEN `+keepDone+` THEN backfill_days.killmail_count ELSE EXCLUDED.killmail_count END,
    skipped_count = CASE WHEN `+keepDone+` THEN backfill_days.skipped_count ELSE EXCLUDED.skipped_count END,
    attempts = CASE WHEN `+keepDone+` THEN backfill_days.attempts
                    WHEN EXCLUDED.status = 'failed' THEN backfill_days.attempts + 1
                    WHEN EXCLUDED.status = 'done' THEN 0 ELSE backfill_days.attempts END`,
		d, status, count, skipped); err != nil {
		return fmt.Errorf("mark backfill day %s: %w", d.Format("2006-01-02"), err)
	}
	if status == "done" {
		if _, err := tx.Exec(ctx, `
UPDATE ingest_gaps g SET resolved_at = now()
WHERE g.resolved_at IS NULL AND NOT EXISTS (
    SELECT 1 FROM generate_series((g.gap_start AT TIME ZONE 'UTC')::date, (g.gap_end AT TIME ZONE 'UTC')::date, interval '1 day') x
    LEFT JOIN backfill_days b ON b.day = x::date
    WHERE b.status IS DISTINCT FROM 'done')`); err != nil {
			return fmt.Errorf("resolve gaps: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// BackfillProgress returns how many queued days are done out of all of them.
func (s *Store) BackfillProgress(ctx context.Context) (done, total int, err error) {
	err = s.pool.QueryRow(ctx,
		`SELECT count(*) FILTER (WHERE status = 'done'), count(*) FROM backfill_days`).Scan(&done, &total)
	if err != nil {
		return 0, 0, fmt.Errorf("backfill progress: %w", err)
	}
	return done, total, nil
}

// CoverageHoles returns the stretches of time inside since..now the stored
// killmails may not cover. See CoverageHolesAt.
func (s *Store) CoverageHoles(ctx context.Context, since time.Time) ([]Hole, error) {
	return s.CoverageHolesAt(ctx, since, time.Now())
}

// CoverageHolesAt is CoverageHoles with an explicit current time. It returns
// every open gap, then a "live" hole when the live feed is not current (off,
// banned, or not at the head of the feed within the last 10 minutes) from the
// last time it was current (or its last success, or since) to now, then
// every UTC day from since through today that is covered by neither a done
// backfill nor the live feed. The live feed covers a day that lies wholly
// after its first checkpoint and that no open gap overlaps. Days with no
// backfill row have status "missing", so unseen data never reads as covered.
func (s *Store) CoverageHolesAt(ctx context.Context, since, now time.Time) ([]Hole, error) {
	holes, _, err := coverageHoles(ctx, s.pool, s.liveOff.Load(), since, now)
	return holes, err
}

// coverageHoles is CoverageHolesAt on the pool or inside a transaction;
// liveOff says live ingest is not running in this process. It also returns
// when the live feed was last at its head, nil before the first time.
func coverageHoles(ctx context.Context, q querier, liveOff bool, since, now time.Time) ([]Hole, *time.Time, error) {
	gaps, err := openGaps(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	var out []Hole
	for _, g := range gaps {
		out = append(out, Hole{Kind: "gap", Start: g.Start, End: g.End})
	}

	var lastSuccess, caughtUp, firstCP *time.Time
	var banned bool
	if err := q.QueryRow(ctx, `
SELECT st.last_success_at, st.caught_up_at, st.first_checkpoint_at, COALESCE(st.banned, false)
FROM (SELECT 1) one LEFT JOIN ingest_state st ON st.id = 1`).Scan(&lastSuccess, &caughtUp, &firstCP, &banned); err != nil {
		return nil, nil, fmt.Errorf("coverage live state: %w", err)
	}
	if liveOff || banned || caughtUp == nil || now.Sub(*caughtUp) > liveStaleAfter {
		start := since
		switch {
		case caughtUp != nil:
			start = *caughtUp
		case lastSuccess != nil:
			start = *lastSuccess
		}
		out = append(out, Hole{Kind: "live", Start: start.UTC(), End: now})
	}

	utcDay := func(t time.Time) time.Time {
		u := t.UTC()
		return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
	}
	from, today := utcDay(since), utcDay(now)
	if today.Before(from) {
		return out, caughtUp, nil
	}
	rows, err := q.Query(ctx, `
SELECT x::date, COALESCE(b.status, 'missing')
FROM generate_series($1::date, $2::date, interval '1 day') x
LEFT JOIN backfill_days b ON b.day = x::date
WHERE b.status IS DISTINCT FROM 'done'
ORDER BY x`, from, today)
	if err != nil {
		return nil, nil, fmt.Errorf("coverage holes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var d time.Time
		var status string
		if err := rows.Scan(&d, &status); err != nil {
			return nil, nil, fmt.Errorf("scan hole: %w", err)
		}
		d = d.UTC()
		end := d.AddDate(0, 0, 1)
		if firstCP != nil && !d.Before(*firstCP) && !overlapsGap(gaps, d, end) {
			continue // covered by the live feed
		}
		if firstCP != nil && firstCP.After(d) && firstCP.Before(end) && !overlapsGap(gaps, d, end) {
			end = firstCP.UTC() // the live feed covers the rest of the day
		}
		out = append(out, Hole{Kind: "day", Start: d, End: end, Status: status})
	}
	return out, caughtUp, rows.Err()
}

// overlapsGap reports whether any gap overlaps [start, end).
func overlapsGap(gaps []Gap, start, end time.Time) bool {
	for _, g := range gaps {
		if g.Start.Before(end) && g.End.After(start) {
			return true
		}
	}
	return false
}

// NewestKillTime returns the newest stored killmail_time; ok is false when no
// killmails are stored.
func (s *Store) NewestKillTime(ctx context.Context) (t time.Time, ok bool, err error) {
	var m *time.Time
	if err = s.pool.QueryRow(ctx, `SELECT max(killmail_time) FROM killmails`).Scan(&m); err != nil {
		return time.Time{}, false, fmt.Errorf("newest kill time: %w", err)
	}
	if m == nil {
		return time.Time{}, false, nil
	}
	return *m, true, nil
}

// BackfillRechecking counts the done or partial days still to be fetched
// again for their CONCORD kills (see migration 015).
func (s *Store) BackfillRechecking(ctx context.Context) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM backfill_days WHERE status IN ('done', 'partial') AND NOT concord_checked`).Scan(&n); err != nil {
		return 0, fmt.Errorf("backfill rechecking: %w", err)
	}
	return n, nil
}

// BackfillStatusCounts returns the number of queued backfill days per status.
func (s *Store) BackfillStatusCounts(ctx context.Context) (map[string]int, error) {
	rows, err := s.pool.Query(ctx, `SELECT status, count(*) FROM backfill_days GROUP BY status`)
	if err != nil {
		return nil, fmt.Errorf("backfill status counts: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, fmt.Errorf("scan backfill status: %w", err)
		}
		out[st] = n
	}
	return out, rows.Err()
}
