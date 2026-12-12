package store

import (
	"context"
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
