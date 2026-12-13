// Package alerts watches the ingest state the admin page shows and tells a
// Discord channel when something goes wrong or recovers: a zKillboard ban,
// a stalled live feed, or a newly recorded ingest gap.
package alerts

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"
)

// Gap is an open ingest gap.
type Gap struct {
	ID         int64
	Start, End time.Time
}

// State is what one check reads.
type State struct {
	Banned        bool
	BanReason     string
	LiveOn        bool      // this process runs the live ingester
	HasCheckpoint bool      // the live feed has succeeded at least once
	LastSuccess   time.Time // last time the feed made progress (a kill, or reaching its head)
	Gaps          []Gap     // open ingest gaps
}

// Notifier delivers one message.
type Notifier interface {
	Notify(ctx context.Context, text string) error
}

// Options tune a Watcher.
type Options struct {
	// Stall is how long the live feed may go without a success.
	Stall time.Duration
	// AdminURL, when set, ends every message.
	AdminURL string
	Now      func() time.Time
	// OnSent is told the condition ("banned", "stalled", "gap") of each
	// message delivered.
	OnSent func(condition string)
}

// Watcher sends a message when a condition starts or ends. Its memory is
// in-process: after a restart a condition that is still bad alerts again.
// Not safe for concurrent Check calls.
type Watcher struct {
	src func(context.Context) (State, error)
	n   Notifier
	o   Options

	start           time.Time // silence before this is downtime, not a stall
	banned, stalled bool
	gaps            map[int64]bool // open gaps already announced
}

// NewWatcher builds a watcher that starts out believing all is well.
func NewWatcher(src func(context.Context) (State, error), n Notifier, o Options) *Watcher {
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Watcher{src: src, n: n, o: o, start: o.Now(), gaps: map[int64]bool{}}
}

// Check reads the state once and sends a message for each change. When the
// state cannot be read nothing is sent and nothing is forgotten.
func (w *Watcher) Check(ctx context.Context) error {
	s, err := w.src(ctx)
	if err != nil {
		return fmt.Errorf("alerts: read state: %w", err)
	}

	if s.Banned != w.banned {
		w.banned = s.Banned
		if s.Banned {
			text := "zKillboard refused this server (HTTP 403): all zKillboard traffic is stopped."
			if s.BanReason != "" {
				text += " " + s.BanReason
			}
			w.send(ctx, "banned", text)
		} else {
			w.send(ctx, "banned", "zKillboard traffic is running again.")
		}
	}

	// While banned the stall state is left alone: the ban message covers it,
	// and "current again" would be false. Silence is counted from this
	// process's start at the earliest, so a restart after downtime is not a
	// stall.
	since := s.LastSuccess
	if w.start.After(since) {
		since = w.start
	}
	silent := w.o.Now().Sub(since)
	stalled := s.LiveOn && s.HasCheckpoint && silent > w.o.Stall
	if !s.Banned && stalled != w.stalled {
		w.stalled = stalled
		if stalled {
			w.send(ctx, "stalled", fmt.Sprintf("The live killmail feed has had no success for %s. Scans may miss recent kills.", minutes(silent)))
		} else {
			w.send(ctx, "stalled", "The live killmail feed is current again.")
		}
	}

	open := make(map[int64]bool, len(s.Gaps))
	var fresh []Gap
	for _, g := range s.Gaps {
		open[g.ID] = true
		if !w.gaps[g.ID] {
			fresh = append(fresh, g)
		}
	}
	if len(fresh) > 0 {
		w.send(ctx, "gap", gapsText(fresh))
	}
	if len(open) == 0 && len(w.gaps) > 0 {
		w.send(ctx, "gap", "All ingest gaps are backfilled.")
	}
	w.gaps = open
	return nil
}

// send delivers one message. A failed delivery is logged and not retried
// on the next check: the condition counts as announced.
func (w *Watcher) send(ctx context.Context, condition, text string) {
	if w.o.AdminURL != "" {
		text += "\n" + w.o.AdminURL
	}
	if err := w.n.Notify(ctx, text); err != nil {
		log.Printf("alerts: %s: %v", condition, err)
		return
	}
	if w.o.OnSent != nil {
		w.o.OnSent(condition)
	}
}

// gapsListed is how many gaps one message spells out.
const gapsListed = 5

// gapsText announces newly recorded gaps in one message (after a restart
// there can be many at once).
func gapsText(gs []Gap) string {
	span := func(g Gap) string {
		return g.Start.UTC().Format("2006-01-02 15:04") + " to " + g.End.UTC().Format("2006-01-02 15:04")
	}
	if len(gs) == 1 {
		return "Ingest gap recorded: " + span(gs[0]) + " UTC. It will be backfilled from the daily archives."
	}
	spans := make([]string, 0, gapsListed)
	for _, g := range gs[:min(len(gs), gapsListed)] {
		spans = append(spans, span(g))
	}
	text := fmt.Sprintf("%d ingest gaps recorded: %s", len(gs), strings.Join(spans, ", "))
	if more := len(gs) - gapsListed; more > 0 {
		text += fmt.Sprintf(" and %d more", more)
	}
	return text + " (UTC). They will be backfilled from the daily archives."
}

// minutes renders d as whole minutes ("16m"), or hours and minutes past an
// hour ("2h5m").
func minutes(d time.Duration) string {
	d = d.Truncate(time.Minute)
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
}
