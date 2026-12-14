package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
)

func TestQueueBackfillDaysIdempotentAndRequeues(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	day := time.Date(2026, 3, 9, 15, 30, 0, 0, time.UTC)
	for i := 0; i < 2; i++ {
		if err := s.QueueBackfillDays(ctx, []time.Time{day}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Pool().Exec(ctx, `UPDATE backfill_days SET status='done'`); err != nil {
		t.Fatal(err)
	}
	if err := s.QueueBackfillDays(ctx, []time.Time{day}); err != nil {
		t.Fatal(err)
	}
	var n int
	var status string
	if err := s.Pool().QueryRow(ctx, `SELECT count(*), min(status) FROM backfill_days`).Scan(&n, &status); err != nil {
		t.Fatal(err)
	}
	if n != 1 || status != "pending" {
		t.Fatalf("n=%d status=%s", n, status)
	}
}

func TestBackfillConcordRerun(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	day := time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)
	next := func() (time.Time, bool) {
		t.Helper()
		d, ok, err := s.NextBackfillDay(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return d, ok
	}
	row := func() (status string, count int, checked bool) {
		t.Helper()
		if err := s.Pool().QueryRow(ctx, `SELECT status, killmail_count, concord_checked FROM backfill_days WHERE day = $1`, day).
			Scan(&status, &count, &checked); err != nil {
			t.Fatal(err)
		}
		return
	}
	// A day backfilled now is checked: it is not fetched again.
	if err := s.MarkBackfillDay(ctx, day, "done", 7, 0); err != nil {
		t.Fatal(err)
	}
	if st, n, checked := row(); st != "done" || n != 7 || !checked {
		t.Fatalf("after done: %s %d %v", st, n, checked)
	}
	if d, ok := next(); ok {
		t.Fatalf("checked day due again: %v", d)
	}
	// A day finished before migration 015 is due again, though still done.
	if _, err := s.Pool().Exec(ctx, `UPDATE backfill_days SET concord_checked = false, last_attempt_at = now() - interval '1 day'`); err != nil {
		t.Fatal(err)
	}
	if d, ok := next(); !ok || !d.Equal(day) {
		t.Fatalf("unchecked day not due: %v %v", d, ok)
	}
	recheck := func(want int) {
		t.Helper()
		if n, err := s.BackfillRechecking(ctx); err != nil || n != want {
			t.Fatalf("rechecking = %d, %v; want %d", n, err, want)
		}
	}
	recheck(1)
	holes, err := s.CoverageHolesAt(ctx, day, day.Add(36*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range holes {
		if h.Kind == "day" && h.Start.Equal(day) {
			t.Fatalf("day waiting for its re-run reads as a hole: %+v", h)
		}
	}
	// A re-run that fails keeps the day done, and waits before trying again.
	for _, status := range []string{"failed", "unavailable"} {
		if err := s.MarkBackfillDay(ctx, day, status, 0, 0); err != nil {
			t.Fatal(err)
		}
		if st, n, checked := row(); st != "done" || n != 7 || checked {
			t.Fatalf("after %s re-run: %s %d %v", status, st, n, checked)
		}
		if d, ok := next(); ok {
			t.Fatalf("day due right after a %s re-run: %v", status, d)
		}
	}
	// A re-run that finishes checks it.
	if err := s.MarkBackfillDay(ctx, day, "done", 8, 0); err != nil {
		t.Fatal(err)
	}
	if st, n, checked := row(); st != "done" || n != 8 || !checked {
		t.Fatalf("after re-run: %s %d %v", st, n, checked)
	}
	recheck(0)
	// A pending or failed day still fails normally.
	other := day.AddDate(0, 0, -1)
	if err := s.MarkBackfillDay(ctx, other, "failed", 0, 0); err != nil {
		t.Fatal(err)
	}
	var st string
	if err := s.Pool().QueryRow(ctx, `SELECT status FROM backfill_days WHERE day = $1`, other).Scan(&st); err != nil || st != "failed" {
		t.Fatalf("failed day: %q %v", st, err)
	}
}

func TestRecordGapExtendsOpenGapWithSameStart(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	from := time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)
	for _, to := range []time.Time{from.Add(30 * time.Hour), from.Add(40 * time.Hour)} {
		if err := s.RecordGap(ctx, from, to); err != nil {
			t.Fatal(err)
		}
	}
	gaps, err := s.OpenGaps(ctx)
	if err != nil || len(gaps) != 1 || !gaps[0].End.Equal(from.Add(40*time.Hour)) {
		t.Fatalf("gaps %+v %v", gaps, err)
	}
}

func TestCommitLiveReportsChangeAndSavesCheckpoint(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	km := testKM(5, time.Now().UTC().Truncate(time.Second), "live", []string{"x"})
	for i, want := range []bool{true, false} {
		got, err := s.CommitLive(ctx, km, int64(100+i))
		if err != nil || got != want {
			t.Fatalf("call %d: changed=%v err=%v", i, got, err)
		}
	}
	seq, _, ok, err := s.GetCheckpoint(ctx)
	if err != nil || !ok || seq != 101 {
		t.Fatalf("checkpoint %d %v %v", seq, ok, err)
	}
	if err := s.SetIngestError(ctx, "boom", false); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.IngestStatus(ctx); st.LastError != "boom" || st.Seq != 101 {
		t.Fatalf("status %+v", st)
	}
}

func TestCoverageHolesIncludesPendingAndGaps(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	d := func(day int) time.Time { return time.Date(2026, 3, day, 0, 0, 0, 0, time.UTC) }
	if err := s.EnsureBackfillRange(ctx, d(5), d(9)); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkBackfillDay(ctx, d(9), "done", 4, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkBackfillDay(ctx, d(8), "unavailable", 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordGap(ctx, d(6).Add(23*time.Hour), d(7).Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkCaughtUp(ctx, d(9).Add(12*time.Hour)); err != nil { // live feed current
		t.Fatal(err)
	}
	holes, err := s.CoverageHolesAt(ctx, d(7), d(9).Add(12*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, h := range holes {
		kinds = append(kinds, h.Kind+":"+h.Start.Format("01-02")+":"+h.Status)
	}
	want := []string{"gap:03-06:", "day:03-07:pending", "day:03-08:unavailable"}
	if len(kinds) != len(want) {
		t.Fatalf("holes %v want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("holes %v want %v", kinds, want)
		}
	}
	if done, total, err := s.BackfillProgress(ctx); err != nil || done != 1 || total != 5 {
		t.Fatalf("progress %d/%d %v", done, total, err)
	}
}

func TestMarkDoneResolvesGapsWhoseDaysAreAllDone(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	d := func(day int) time.Time { return time.Date(2026, 3, day, 0, 0, 0, 0, time.UTC) }
	if err := s.RecordGap(ctx, d(6).Add(23*time.Hour), d(7).Add(time.Hour)); err != nil { // days 6, 7
		t.Fatal(err)
	}
	if err := s.RecordGap(ctx, d(9).Add(time.Hour), d(9).Add(2*time.Hour)); err != nil { // day 9
		t.Fatal(err)
	}
	if err := s.QueueBackfillDays(ctx, []time.Time{d(6), d(7), d(9)}); err != nil {
		t.Fatal(err)
	}
	open := func() int {
		g, err := s.OpenGaps(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return len(g)
	}
	for _, step := range []struct {
		day  int
		open int
	}{{6, 2}, {9, 1}, {7, 0}} {
		if err := s.MarkBackfillDay(ctx, d(step.day), "done", 1, 0); err != nil {
			t.Fatal(err)
		}
		if got := open(); got != step.open {
			t.Fatalf("after day %d: %d open gaps, want %d", step.day, got, step.open)
		}
	}
}

func TestCoverageHolesReportsDaysWithoutRows(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	// The live feed started at midnight today and is current.
	if err := s.SaveCheckpoint(ctx, 1, time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkCaughtUp(ctx, now); err != nil {
		t.Fatal(err)
	}
	holes, err := s.CoverageHolesAt(ctx, now.AddDate(0, 0, -3), now)
	if err != nil {
		t.Fatal(err)
	}
	// 03-07, 03-08, 03-09 are unseen; today (03-10) is live's job.
	if len(holes) != 3 || holes[0].Kind != "day" || holes[0].Status != "missing" ||
		!holes[0].Start.Equal(time.Date(2026, 3, 7, 0, 0, 0, 0, time.UTC)) ||
		!holes[2].End.Equal(time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("holes %+v", holes)
	}
	if err := s.MarkBackfillDay(ctx, time.Date(2026, 3, 8, 0, 0, 0, 0, time.UTC), "done", 1, 0); err != nil {
		t.Fatal(err)
	}
	holes, _ = s.CoverageHolesAt(ctx, now.AddDate(0, 0, -3), now)
	if len(holes) != 2 {
		t.Fatalf("holes after done %+v", holes)
	}
	// The public form uses the current time: the live feed was last current
	// on 2026-03-10, so it is a live hole now.
	if h, err := s.CoverageHoles(ctx, time.Now().AddDate(0, 0, -3)); err != nil || len(h) != 1 || h[0].Kind != "live" {
		t.Fatalf("CoverageHoles %v %v", h, err)
	}
}

func TestNewestKillTimeAndBackfillStatusCounts(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	if _, ok, err := s.NewestKillTime(ctx); err != nil || ok {
		t.Fatalf("empty NewestKillTime ok=%v err=%v", ok, err)
	}
	t0 := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		testKM(1, t0, killmail.SourceLive, nil), testKM(2, t0.Add(time.Hour), killmail.SourceLive, nil),
	}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.NewestKillTime(ctx)
	if err != nil || !ok || !got.Equal(t0.Add(time.Hour)) {
		t.Fatalf("NewestKillTime = %v %v %v", got, ok, err)
	}
	if err := s.QueueBackfillDays(ctx, []time.Time{t0, t0.Add(-24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkBackfillDay(ctx, t0, "done", 5, 0); err != nil {
		t.Fatal(err)
	}
	counts, err := s.BackfillStatusCounts(ctx)
	if err != nil || counts["done"] != 1 || counts["pending"] != 1 {
		t.Fatalf("counts = %v %v", counts, err)
	}
}

// holeKinds renders holes as kind:start(01-02 15:04):status for comparisons.
func holeKinds(holes []Hole) []string {
	var out []string
	for _, h := range holes {
		out = append(out, h.Kind+":"+h.Start.UTC().Format("01-02 15:04")+":"+h.Status)
	}
	return out
}

func TestCoverageLiveHole(t *testing.T) {
	ctx := context.Background()
	d := func(day int) time.Time { return time.Date(2026, 3, day, 0, 0, 0, 0, time.UTC) }
	now := d(10).Add(12 * time.Hour)
	since := now.AddDate(0, 0, -3)
	// A store whose live feed started on 03-05, so every day in the window is
	// the live feed's to cover.
	setup := func(t *testing.T) *Store {
		s := NewTestStore(t)
		if err := s.SaveCheckpoint(ctx, 1, d(5)); err != nil {
			t.Fatal(err)
		}
		return s
	}
	check := func(t *testing.T, s *Store, want ...string) {
		t.Helper()
		holes, err := s.CoverageHolesAt(ctx, since, now)
		if err != nil {
			t.Fatal(err)
		}
		got := holeKinds(holes)
		if !slices.Equal(got, want) {
			t.Fatalf("holes %v want %v", got, want)
		}
		for _, h := range holes {
			if h.Kind == "live" && !h.End.Equal(now) {
				t.Fatalf("live hole ends %v, want now", h.End)
			}
		}
	}
	t.Run("caught up recently", func(t *testing.T) {
		s := setup(t)
		if err := s.MarkCaughtUp(ctx, now.Add(-2*time.Minute)); err != nil {
			t.Fatal(err)
		}
		check(t, s)
	})
	t.Run("stale caught up", func(t *testing.T) {
		s := setup(t)
		if err := s.MarkCaughtUp(ctx, now.Add(-11*time.Minute)); err != nil {
			t.Fatal(err)
		}
		check(t, s, "live:03-10 11:49:")
	})
	t.Run("never caught up", func(t *testing.T) {
		s := setup(t)
		if err := s.SaveCheckpoint(ctx, 2, now.Add(-time.Hour)); err != nil { // catching up
			t.Fatal(err)
		}
		check(t, s, "live:03-10 11:00:")
	})
	t.Run("banned", func(t *testing.T) {
		s := setup(t)
		if err := s.MarkCaughtUp(ctx, now.Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}
		if err := s.SetIngestError(ctx, "403", true); err != nil {
			t.Fatal(err)
		}
		check(t, s, "live:03-10 11:59:")
	})
	t.Run("disabled", func(t *testing.T) {
		s := setup(t)
		if err := s.MarkCaughtUp(ctx, now.Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}
		s.SetLiveIngestEnabled(false)
		check(t, s, "live:03-10 11:59:")
		s.SetLiveIngestEnabled(true)
		check(t, s)
	})
	t.Run("no live state at all", func(t *testing.T) {
		s := NewTestStore(t)
		holes, err := s.CoverageHolesAt(ctx, since, now)
		if err != nil {
			t.Fatal(err)
		}
		if len(holes) == 0 || holes[0].Kind != "live" || !holes[0].Start.Equal(since) {
			t.Fatalf("holes %v", holeKinds(holes))
		}
	})
}

func TestCoverageDaysAfterFirstCheckpointAreLive(t *testing.T) {
	ctx := context.Background()
	s := NewTestStore(t)
	d := func(day int) time.Time { return time.Date(2026, 3, day, 0, 0, 0, 0, time.UTC) }
	now := d(10).Add(12 * time.Hour)
	// The feed started mid-day on 03-07: 03-06 and 03-07 still need the archive.
	if err := s.SaveCheckpoint(ctx, 1, d(7).Add(6*time.Hour)); err != nil {
		t.Fatal(err)
	}
	// Later checkpoints do not move the first one.
	if err := s.SaveCheckpoint(ctx, 2, d(9)); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkCaughtUp(ctx, now); err != nil {
		t.Fatal(err)
	}
	holes, err := s.CoverageHolesAt(ctx, d(6).Add(12*time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := holeKinds(holes), []string{"day:03-06 00:00:missing", "day:03-07 00:00:missing"}; !slices.Equal(got, want) {
		t.Fatalf("holes %v want %v", got, want)
	}
	// An open gap inside a live day makes that day a hole again.
	if err := s.RecordGap(ctx, d(8).Add(time.Hour), d(8).Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	holes, err = s.CoverageHolesAt(ctx, d(6).Add(12*time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := holeKinds(holes), []string{"gap:03-08 01:00:", "day:03-06 00:00:missing", "day:03-07 00:00:missing", "day:03-08 00:00:missing"}; !slices.Equal(got, want) {
		t.Fatalf("holes %v want %v", got, want)
	}
	// Once backfilled, the gap's day is covered.
	if err := s.MarkBackfillDay(ctx, d(8), "done", 1, 0); err != nil {
		t.Fatal(err)
	}
	holes, _ = s.CoverageHolesAt(ctx, d(6).Add(12*time.Hour), now)
	if got := holeKinds(holes); len(got) != 2 {
		t.Fatalf("holes after done %v", got)
	}
}

func TestCoverageTodayBeforeFirstCheckpointIsHole(t *testing.T) {
	ctx := context.Background()
	s := NewTestStore(t)
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	if err := s.SaveCheckpoint(ctx, 1, now.Add(-2*time.Hour)); err != nil { // first start today
		t.Fatal(err)
	}
	if err := s.MarkCaughtUp(ctx, now); err != nil {
		t.Fatal(err)
	}
	holes, err := s.CoverageHolesAt(ctx, now.Add(-time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := holeKinds(holes), []string{"day:03-10 00:00:missing"}; !slices.Equal(got, want) {
		t.Fatalf("holes %v want %v", got, want)
	}
	// Only the hours before the live feed started are missing.
	if !holes[0].End.Equal(now.Add(-2 * time.Hour)) {
		t.Fatalf("hole ends %v, want the first checkpoint %v", holes[0].End, now.Add(-2*time.Hour))
	}
}

func TestSaveCheckpointRecordsFirstCheckpointOnce(t *testing.T) {
	ctx := context.Background()
	s := NewTestStore(t)
	at := time.Date(2026, 3, 7, 6, 0, 0, 0, time.UTC)
	if err := s.SetIngestError(ctx, "before any checkpoint", false); err != nil {
		t.Fatal(err)
	}
	for i, ts := range []time.Time{at, at.Add(time.Hour)} {
		if err := s.SaveCheckpoint(ctx, int64(i+1), ts); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.CommitLive(ctx, testKM(5, at, "live", nil), 9); err != nil {
		t.Fatal(err)
	}
	var first *time.Time
	if err := s.Pool().QueryRow(ctx, `SELECT first_checkpoint_at FROM ingest_state WHERE id = 1`).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if first == nil || !first.Equal(at) {
		t.Fatalf("first checkpoint %v", first)
	}
}

func TestRecentUnavailableDaysRetrySooner(t *testing.T) {
	ctx := context.Background()
	s := NewTestStore(t)
	today := time.Now().UTC().Truncate(24 * time.Hour)
	yesterday, old := today.AddDate(0, 0, -1), today.AddDate(0, 0, -5)
	for _, d := range []time.Time{yesterday, old} {
		if err := s.MarkBackfillDay(ctx, d, "unavailable", 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	setAge := func(age string) {
		t.Helper()
		if _, err := s.Pool().Exec(ctx, `UPDATE backfill_days SET last_attempt_at = now() - $1::interval`, age); err != nil {
			t.Fatal(err)
		}
	}
	setAge("30 minutes")
	if _, ok, err := s.NextBackfillDay(ctx); err != nil || ok {
		t.Fatalf("due after 30m: ok=%v err=%v", ok, err)
	}
	setAge("50 minutes")
	day, ok, err := s.NextBackfillDay(ctx)
	if err != nil || !ok || !day.Equal(yesterday) {
		t.Fatalf("after 50m got %v ok=%v err=%v, want yesterday", day, ok, err)
	}
	if err := s.MarkBackfillDay(ctx, yesterday, "done", 1, 0); err != nil {
		t.Fatal(err)
	}
	setAge("50 minutes") // the old day still waits 6h
	if _, ok, err := s.NextBackfillDay(ctx); err != nil || ok {
		t.Fatalf("old day due after 50m: ok=%v err=%v", ok, err)
	}
}

func TestIngestStatusCaughtUp(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	if err := s.MarkCaughtUp(ctx, at); err != nil {
		t.Fatal(err)
	}
	st, err := s.IngestStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.CaughtUpAt == nil || !st.CaughtUpAt.Equal(at) {
		t.Fatalf("CaughtUpAt = %v", st.CaughtUpAt)
	}
}
