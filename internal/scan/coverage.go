package scan

import (
	"fmt"
	"slices"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
)

// coverageNote describes the window's history holes for the verdict's
// warning: the most recent hole in words, then how many more there are. It
// is "" when there are none.
func coverageNote(holes []store.Hole, now time.Time) string {
	if len(holes) == 0 {
		return ""
	}
	// Holes never run past now (today's day hole would end at midnight).
	sorted := make([]store.Hole, len(holes))
	for i, h := range holes {
		if h.End.After(now) {
			h.End = now
		}
		sorted[i] = h
	}
	slices.SortStableFunc(sorted, func(a, b store.Hole) int { return b.End.Compare(a.End) })
	h := sorted[0]
	start, end, now := h.Start.UTC(), h.End.UTC(), now.UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	var note string
	switch {
	case h.Kind == "live":
		note = "No live kill data since " + clock(start) + ". Kills since then may be missing."
	case start.Equal(today) && !end.After(now):
		note = fmt.Sprintf("No kill data for %s–%s UTC today. It is filled in after the day ends.", start.Format("15:04"), end.Format("15:04"))
	case h.Kind == "day" && end.Sub(start) == 24*time.Hour && start.Hour() == 0 && start.Minute() == 0:
		note = "No kill data for " + start.Format("2 Jan") + " (UTC). Kills then may be missing."
	default:
		note = "No kill data from " + start.Format("2 Jan 15:04") + " to " + end.Format("2 Jan 15:04") + " UTC. Kills then may be missing."
	}
	if more := len(sorted) - 1; more > 0 {
		note += fmt.Sprintf(" %d more %s in this window.", more, map[bool]string{true: "gap", false: "gaps"}[more == 1])
	}
	return note
}

// clock is "15:04 UTC".
func clock(t time.Time) string { return t.UTC().Format("15:04") + " UTC" }

// cautionShare is how much of the window may be missing before a room that
// would read quiet is shown as caution instead.
const cautionShare = 0.25

// coverageCaution is the caution headline the holes call for, or "" when
// they are small enough to only carry the warning: the live feed being behind
// (kills happening now may be unseen) or holes covering more than a quarter
// of the window since..now.
func coverageCaution(holes []store.Hole, since, now time.Time) string {
	var missing time.Duration
	live := false
	for _, h := range holes {
		if h.Kind == "live" {
			live = true
		}
		start, end := h.Start, h.End
		if start.Before(since) {
			start = since
		}
		if end.After(now) {
			end = now
		}
		if end.After(start) {
			missing += end.Sub(start)
		}
	}
	// Most of the window missing says more than the live feed being behind.
	if window := now.Sub(since); window > 0 && float64(missing) > cautionShare*float64(window) {
		return "Caution: kill history incomplete"
	}
	if live {
		return "Caution: live kill feed is behind"
	}
	return ""
}
