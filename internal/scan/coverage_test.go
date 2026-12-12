package scan

import (
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
)

func TestCoverageNote(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC)
	today := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		holes []store.Hole
		want  string
	}{
		{"none", nil, ""},
		{"today before the live feed started",
			[]store.Hole{{Kind: "day", Start: today, End: today.Add(4*time.Hour + 12*time.Minute)}},
			"No kill data for 00:00–04:12 UTC today. It is filled in after the day ends."},
		{"live feed behind",
			[]store.Hole{{Kind: "live", Start: now.Add(-25 * time.Minute), End: now}},
			"No live kill data since 15:05 UTC. Kills since then may be missing."},
		{"a gap over two days",
			[]store.Hole{{Kind: "gap", Start: time.Date(2026, 12, 3, 14, 15, 0, 0, time.UTC), End: time.Date(2026, 12, 4, 14, 15, 0, 0, time.UTC)}},
			"No kill data from 3 Dec 14:15 to 4 Dec 14:15 UTC. Kills then may be missing."},
		{"a whole day",
			[]store.Hole{{Kind: "day", Start: time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC), End: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)}},
			"No kill data for 9 Dec (UTC). Kills then may be missing."},
		{"the most recent hole first, then a count",
			[]store.Hole{
				{Kind: "gap", Start: time.Date(2026, 12, 3, 14, 15, 0, 0, time.UTC), End: time.Date(2026, 12, 4, 14, 15, 0, 0, time.UTC)},
				{Kind: "day", Start: today, End: today.Add(4*time.Hour + 12*time.Minute)},
				{Kind: "day", Start: time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC), End: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)},
			},
			"No kill data for 00:00–04:12 UTC today. It is filled in after the day ends. 2 more gaps in this window."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := coverageNote(tc.holes, now); got != tc.want {
				t.Fatalf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestCoverageCaution(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC)
	since := now.Add(-90 * 24 * time.Hour)
	today := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		holes []store.Hole
		want  string
	}{
		{"none", nil, ""},
		{"a few hours this morning", []store.Hole{{Kind: "day", Start: today, End: today.Add(4 * time.Hour)}}, ""},
		{"live feed behind", []store.Hole{{Kind: "live", Start: now.Add(-20 * time.Minute), End: now}}, "Caution: live kill feed is behind"},
		{"over a quarter of the window", []store.Hole{{Kind: "day", Start: since, End: since.Add(23 * 24 * time.Hour)}}, "Caution: kill history incomplete"},
		{"under a quarter", []store.Hole{{Kind: "day", Start: since, End: since.Add(22 * 24 * time.Hour)}}, ""},
		{"only the part inside the window counts", []store.Hole{{Kind: "gap", Start: since.Add(-60 * 24 * time.Hour), End: since.Add(24 * time.Hour)}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := coverageCaution(tc.holes, since, now); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
