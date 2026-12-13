package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/scan"
)

type fakeLabels struct {
	since time.Time
	err   error
}

func (f *fakeLabels) LabelMatchRate(_ context.Context, since time.Time) (float64, float64, int, int, error) {
	f.since = since
	if f.err != nil {
		return 0, 0, 0, 0, f.err
	}
	return 0.85, 0.95, 300, 250, nil
}

func TestRefreshLabelQualitySets(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	src := &fakeLabels{}
	var got *scan.LabelQuality
	err := refreshLabelQuality(context.Background(), src, func(q scan.LabelQuality) { got = &q }, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := now.Add(-90 * 24 * time.Hour); !src.since.Equal(want) {
		t.Fatalf("since = %v, want %v", src.since, want)
	}
	want := scan.LabelQuality{GankedMatch: 0.85, PaddingMatch: 0.95, GankedSample: 300, PaddingSample: 250}
	if got == nil || *got != want {
		t.Fatalf("set %+v, want %+v", got, want)
	}
}

func TestRefreshLabelQualityKeepsOldOnError(t *testing.T) {
	src := &fakeLabels{err: errors.New("db down")}
	called := false
	err := refreshLabelQuality(context.Background(), src, func(scan.LabelQuality) { called = true }, time.Now())
	if err == nil || called {
		t.Fatalf("err = %v, set called = %v; want an error and no set", err, called)
	}
}

type deadlineLabels struct{ deadline time.Time }

func (d *deadlineLabels) LabelMatchRate(ctx context.Context, _ time.Time) (float64, float64, int, int, error) {
	d.deadline, _ = ctx.Deadline()
	return 0, 0, 0, 0, nil
}

// The query is bounded, so a stuck one cannot stop later refreshes.
func TestRefreshLabelQualityHasDeadline(t *testing.T) {
	src := &deadlineLabels{}
	start := time.Now()
	if err := refreshLabelQuality(context.Background(), src, func(scan.LabelQuality) {}, start); err != nil {
		t.Fatal(err)
	}
	if src.deadline.IsZero() || src.deadline.Sub(start) > labelQualityTimeout+time.Second {
		t.Fatalf("deadline = %v, want within %v", src.deadline, labelQualityTimeout)
	}
}

// Cards are re-scored only when the warning starts or stops.
func TestApplyLabelQualityRescoresOnChange(t *testing.T) {
	changed, rescores := true, 0
	apply := applyLabelQuality(func(scan.LabelQuality) bool { return changed }, func() { rescores++ })
	apply(scan.LabelQuality{})
	changed = false
	apply(scan.LabelQuality{})
	if rescores != 1 {
		t.Fatalf("rescores = %d, want 1", rescores)
	}
}
