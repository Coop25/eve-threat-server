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
	sorted := slices.Clone(holes)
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
