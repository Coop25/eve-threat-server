package store

import (
	"context"
	"github.com/Coop25/eve-threat-server/internal/killmail"
	"testing"
	"time"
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
	// The public form uses the current time.
	if h, err := s.CoverageHoles(ctx, time.Now().AddDate(0, 0, -3)); err != nil || len(h) != 3 {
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
