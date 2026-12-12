package ingest

import (
	"context"
	"testing"
	"time"
)

type fakeRetention struct{ cutoff time.Time }

func (f *fakeRetention) DeleteKillsBefore(_ context.Context, t time.Time) (int64, error) {
	f.cutoff = t
	return 3, nil
}

func TestRetentionDeletesOld(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	f := &fakeRetention{}
	n, err := RunRetention(context.Background(), f, 30, now)
	if err != nil || n != 3 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if want := now.AddDate(0, 0, -37); !f.cutoff.Equal(want) {
		t.Fatalf("cutoff %v want %v", f.cutoff, want)
	}
}
