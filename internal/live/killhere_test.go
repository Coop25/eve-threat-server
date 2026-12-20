package live

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

const tama int32 = 30002813

func killIn(id int64, sys int32, at time.Time, by ...int64) killmail.Killmail {
	km := killmail.Killmail{ID: id, Time: at, SystemID: sys, Victim: killmail.Victim{CharacterID: 99}}
	for _, c := range by {
		km.Attackers = append(km.Attackers, killmail.Attacker{CharacterID: c, CorporationID: 700 + c})
	}
	return km
}

// openTama opens a page with a finished card of Tama that has Bob on it.
func openTama(t *testing.T, h *Hub, v Viewer) *Subscription {
	t.Helper()
	s := h.Subscribe("s1", v, nil)
	h.PublishScan(context.Background(), scanOf("s1", tama, t0, "Bob"))
	if ev := next(t, s); ev.Type != EventCardDone {
		t.Fatalf("got %s, want card_done", ev.Type)
	}
	return s
}

func TestKillByStrangerAlertsAndJoinsTheCard(t *testing.T) {
	h, _, fc := newTestHub(t)
	s := openTama(t, h, viewer("u"))
	fc.Advance(time.Minute)
	h.KillCommitted(killIn(5, tama, t0.Add(30*time.Second), 2))
	ev := next(t, s)
	if ev.Type != EventKillHere || ev.SystemID != tama || ev.Quiet || ev.Kill == nil || ev.Kill.KillmailID != 5 || ev.Kill.Killers[0].Name != "Alice" {
		t.Fatalf("event %+v", ev)
	}
	fc.blockUntil(t, 2) // expiry loop and the re-score
	fc.Advance(2 * time.Second)
	if ev := nextAny(t, s); ev.Type != EventCardRows || len(ev.Rows) != 1 || ev.Rows[0].Name != "Alice" {
		t.Fatalf("want Alice's row, got %+v", ev)
	}

	// The feed sends the kill again when its labels change: no second alert.
	h.KillCommitted(killIn(5, tama, t0.Add(30*time.Second), 99))
	none(t, s)

	// A page that opens now has the kill and the killer.
	s2 := h.Subscribe("s1", viewer("u2"), nil)
	ev = next(t, s2)
	if ev.Type != EventCard || len(ev.Card.KillsHere) != 1 || len(ev.Card.Rows) != 2 {
		t.Fatalf("snapshot %+v", ev.Card)
	}
	// So has one whose settings need a view of their own.
	set := threat.DefaultSettings()
	set.SpaceFilter = "lowsec"
	s3 := h.Subscribe("s1", Viewer{UserID: "u3", Settings: set}, nil)
	if ev = next(t, s3); ev.Type != EventCardDone {
		t.Fatalf("got %+v", ev)
	}
	if ev = nextAny(t, s3); ev.Type != EventCardRows || ev.Rows[0].Name != "Alice" {
		t.Fatalf("new view: want Alice's row, got %+v", ev)
	}
}

func TestKillBeforeTheScanAddsNobody(t *testing.T) {
	h, _, _ := newTestHub(t)
	s := openTama(t, h, viewer("u"))
	h.KillCommitted(killIn(5, tama, t0.Add(-time.Minute), 2))
	if ev := next(t, s); ev.Type != EventKillHere {
		t.Fatalf("got %+v", ev)
	}
	none(t, s)
	h.mu.Lock()
	defer h.mu.Unlock()
	if e := h.cards[cardKey{"s1", tama}]; len(e.seen) != 0 || e.pending {
		t.Fatalf("seen %v pending %v", e.seen, e.pending)
	}
}

func TestKillsNotAnnounced(t *testing.T) {
	h, _, _ := newTestHub(t)
	s := openTama(t, h, viewer("u"))
	h.KillCommitted(killIn(5, 30000142, t0, 2))                  // another system
	h.KillCommitted(killIn(6, tama, t0))                         // no capsuleer took part
	h.KillCommitted(killIn(7, tama, t0.Add(-16*time.Minute), 2)) // old news
	none(t, s)
}

func TestKillByBluesIsQuiet(t *testing.T) {
	h, _, _ := newTestHub(t)
	v := viewer("u")
	v.Settings.Lists = &threat.Lists{Corporations: map[int64]threat.Mark{702: {Standing: threat.StandingBlue, Scope: "personal"}}}
	s := openTama(t, h, v)
	h.KillCommitted(killIn(5, tama, t0.Add(-time.Second), 2))
	if ev := next(t, s); ev.Type != EventKillHere || !ev.Quiet {
		t.Fatalf("all blue: got %+v", ev)
	}
	h.KillCommitted(killIn(6, tama, t0.Add(-time.Second), 2, 3))
	if ev := next(t, s); ev.Type != EventKillHere || ev.Quiet {
		t.Fatalf("blue and stranger: got %+v", ev)
	}
}

func TestRescanKeepsRecentKillsOnly(t *testing.T) {
	h, _, fc := newTestHub(t)
	s := openTama(t, h, viewer("u"))
	for i, at := range []time.Time{t0.Add(-14 * time.Minute), t0.Add(-time.Minute)} {
		h.KillCommitted(killIn(int64(5+i), tama, at, 2))
		next(t, s)
	}
	fc.Advance(5 * time.Minute)
	h.PublishScan(context.Background(), scanOf("s1", tama, t0.Add(5*time.Minute), "Bob"))
	ev := nextAny(t, s)
	if ev.Type != EventCardStart || len(ev.Card.KillsHere) != 1 || ev.Card.KillsHere[0].KillmailID != 6 {
		t.Fatalf("got %s %+v", ev.Type, ev.Card)
	}
}

func TestConcordLossRescoresTheCapsuleer(t *testing.T) {
	h, src, fc := newTestHub(t)
	openTama(t, h, viewer("u"))
	h.KillCommitted(killmail.Killmail{ID: 9, Time: t0, SystemID: 1, Victim: killmail.Victim{CharacterID: 1}, Concord: true})
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	waitRefreshes(t, src, 1)
	if got := src.calls()[0].chars; len(got) != 1 || got[0] != 1 {
		t.Fatalf("refreshed %v", got)
	}
}

func TestKillNameLookupsAreBounded(t *testing.T) {
	h, src, _ := newTestHub(t)
	s := openTama(t, h, viewer("u"))
	hold := make(chan struct{})
	src.mu.Lock()
	src.nameHold = hold
	src.mu.Unlock()
	const kills = 3 * maxKillLookups
	for i := int64(0); i < kills; i++ {
		h.KillCommitted(killIn(10+i, tama, t0.Add(-time.Second), 2))
	}
	// Once the first lookups all run, no other may join them.
	running := func() int {
		src.mu.Lock()
		defer src.mu.Unlock()
		return src.naming
	}
	for end := time.Now().Add(5 * time.Second); running() < maxKillLookups && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	close(hold)
	for range kills {
		if ev := nextAny(t, s); ev.Type != EventKillHere {
			t.Fatalf("got %s", ev.Type)
		}
	}
	src.mu.Lock()
	defer src.mu.Unlock()
	if src.namingMost != maxKillLookups {
		t.Fatalf("%d lookups at once, want %d", src.namingMost, maxKillLookups)
	}
}

func TestKillWaitingTooLongForNamesIsAnnouncedWithout(t *testing.T) {
	h, src, _ := newTestHub(t)
	h.killTimeout = 50 * time.Millisecond
	s := openTama(t, h, viewer("u"))
	hold := make(chan struct{})
	defer close(hold)
	src.mu.Lock()
	src.nameHold = hold // the lookups running never end
	src.mu.Unlock()
	for i := range int64(maxKillLookups + 2) {
		h.KillCommitted(killIn(10+i, tama, t0.Add(-time.Second), 2))
	}
	for range 2 {
		if ev := nextAny(t, s); ev.Type != EventKillHere || ev.Kill.Killers[0].Name != "" || ev.Kill.Killers[0].CharacterID != 2 {
			t.Fatalf("got %+v", ev)
		}
	}
}

func TestKillerThatCouldNotBeAddedIsTriedAgain(t *testing.T) {
	h, src, fc := newTestHub(t)
	s := openTama(t, h, viewer("u"))
	src.mu.Lock()
	src.seenErr = errors.New("database timeout")
	src.mu.Unlock()
	h.KillCommitted(killIn(5, tama, t0.Add(time.Second), 2))
	if ev := next(t, s); ev.Type != EventKillHere {
		t.Fatalf("got %+v", ev)
	}
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	none(t, s)
	// Any later re-score brings her.
	h.RescoreAll()
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	if ev := nextAny(t, s); ev.Type != EventCardRows || len(ev.Rows) != 1 || ev.Rows[0].Name != "Alice" {
		t.Fatalf("want Alice's row, got %+v", ev)
	}
}
