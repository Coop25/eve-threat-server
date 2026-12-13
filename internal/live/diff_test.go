package live

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/scan"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

func TestDiffScans(t *testing.T) {
	ids := map[string]int64{"bob": 1, "alice": 2}
	for _, tc := range []struct {
		prev, next    []string
		arrived, left string
	}{
		{[]string{"Bob", "Alice"}, []string{"Alice", "Carol"}, "[Carol]", "[{Bob 1}]"},
		{[]string{"BOB"}, []string{"bob"}, "[]", "[]"},
		{[]string{"Bob", "bob"}, []string{"Dan", "dan", "Eve"}, "[Dan Eve]", "[{Bob 1}]"},
		{nil, []string{"Bob"}, "[Bob]", "[]"},
		{[]string{"Zed"}, nil, "[]", "[{Zed 0}]"},
	} {
		a, l := diffScans(tc.prev, tc.next, ids)
		if got := fmt.Sprint(a); got != tc.arrived {
			t.Errorf("%v→%v arrived %s want %s", tc.prev, tc.next, got, tc.arrived)
		}
		var ls []string
		for _, d := range l {
			ls = append(ls, fmt.Sprintf("{%s %d}", d.Name, d.CharacterID))
		}
		if got := fmt.Sprintf("[%s]", joinSp(ls)); got != tc.left {
			t.Errorf("%v→%v left %s want %s", tc.prev, tc.next, got, tc.left)
		}
	}
}

func joinSp(s []string) string {
	out := ""
	for i, x := range s {
		if i > 0 {
			out += " "
		}
		out += x
	}
	return out
}

func leftNames(c *scan.Card) string {
	var out []string
	for _, d := range c.Left {
		out = append(out, fmt.Sprintf("%s:%d", d.Name, d.CharacterID))
	}
	return fmt.Sprint(out)
}

func TestFirstScanNotCompared(t *testing.T) {
	h, _, _ := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	if ev := next(t, s); ev.Card.Compared || len(ev.Card.Arrived) != 0 || len(ev.Card.Left) != 0 {
		t.Fatalf("first scan: %+v", ev.Card)
	}
}

func TestDiffArrivedAndLeft(t *testing.T) {
	h, _, _ := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Alice", "Zed"))
	next(t, s)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0.Add(time.Minute), "Alice", "Carol"))
	ev := next(t, s)
	if !ev.Card.Compared || fmt.Sprint(ev.Card.Arrived) != "[Carol]" || leftNames(ev.Card) != "[Bob:1 Zed:0]" {
		t.Fatalf("diff: compared %v arrived %v left %s", ev.Card.Compared, ev.Card.Arrived, leftNames(ev.Card))
	}
}

func TestDiffIsCaseInsensitive(t *testing.T) {
	h, _, _ := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	next(t, s)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0.Add(time.Minute), "BOB"))
	if ev := next(t, s); !ev.Card.Compared || len(ev.Card.Arrived) != 0 || len(ev.Card.Left) != 0 {
		t.Fatalf("case: %+v %v %v", ev.Card.Compared, ev.Card.Arrived, ev.Card.Left)
	}
}

func TestNoDiffWhenPreviousExpired(t *testing.T) {
	h, _, fc := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	next(t, s)
	at := t0.Add(15 * time.Minute)
	fc.mu.Lock()
	fc.now = at.Add(-time.Second) // not expired by the sweeper yet
	fc.mu.Unlock()
	h.PublishScan(context.Background(), scanOf("S", sysTama, at, "Carol"))
	if ev := next(t, s); ev.Card.Compared || len(ev.Card.Arrived) != 0 {
		t.Fatalf("stale previous scan compared: %+v", ev.Card)
	}
}

func TestRescoreKeepsDiff(t *testing.T) {
	h, src, fc := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	next(t, s)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0.Add(time.Minute), "Bob", "Alice"))
	next(t, s)
	src.setLevel(sysTama, threat.VerdictDanger)
	h.KillCommitted(killBy(2, 0, 0))
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	ev := next(t, s)
	if ev.Card.Result.Verdict.Level != threat.VerdictDanger || fmt.Sprint(ev.Card.Arrived) != "[Alice]" {
		t.Fatalf("re-score lost the diff: %+v", ev.Card)
	}
}

func TestLateSubscriberGetsDiff(t *testing.T) {
	h, _, _ := newTestHub(t)
	a := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	next(t, a)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0.Add(time.Minute), "Alice"))
	next(t, a)
	b := h.Subscribe("S", viewer("ub"), nil)
	ev := next(t, b)
	if fmt.Sprint(ev.Card.Arrived) != "[Alice]" || leftNames(ev.Card) != "[Bob:1]" {
		t.Fatalf("late subscriber: %v %s", ev.Card.Arrived, leftNames(ev.Card))
	}
}

func TestPartialCardCarriesDiff(t *testing.T) {
	h, _, _ := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	next(t, s)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0.Add(time.Minute), "Alice"))
	for {
		ev := nextAny(t, s)
		if ev.Card != nil && ev.Card.Partial {
			if fmt.Sprint(ev.Card.Arrived) != "[Alice]" {
				t.Fatalf("partial: %v", ev.Card.Arrived)
			}
			return
		}
		if ev.Card != nil {
			t.Fatal("no partial card sent for this scan")
		}
	}
}

// Review fix: a scan replaced before any page got its final card does not
// swallow its arrivals; the next scan is compared with the last scan pages
// did see.
func TestUndeliveredScanCarriesItsBase(t *testing.T) {
	h, _, _ := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Zed"))
	next(t, s)
	// Scan 2 (Alice arrives) is begun but replaced before it is scored.
	h.BeginScan(scanOf("S", sysTama, t0.Add(time.Minute), "Bob", "Zed", "Alice"))
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0.Add(2*time.Minute), "Alice", "Zed", "Carol"))
	ev := next(t, s)
	if fmt.Sprint(ev.Card.Arrived) != "[Alice Carol]" || leftNames(ev.Card) != "[Bob:1]" {
		t.Fatalf("arrived %v left %s", ev.Card.Arrived, leftNames(ev.Card))
	}
}

// Review fix: the same scan put twice (a page subscribing between the store
// write and BeginScan) keeps its diff.
func TestSameScanTwiceKeepsDiff(t *testing.T) {
	h, _, _ := newTestHub(t)
	a := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	next(t, a)
	sc2 := scanOf("S", sysTama, t0.Add(time.Minute), "Alice")
	sc2.ID = 2
	b := h.Subscribe("S", viewer("ub"), []store.Scan{sc2}) // read from the store first
	next(t, b)
	h.PublishScan(context.Background(), sc2) // then the submit's BeginScan
	ev := next(t, a)
	if !ev.Card.Compared || fmt.Sprint(ev.Card.Arrived) != "[Alice]" {
		t.Fatalf("diff lost: compared %v arrived %v", ev.Card.Compared, ev.Card.Arrived)
	}
}

// A scan nobody saw scored still gives the next scan's Left list its IDs:
// they are filled in from the name cache.
func TestLeftIDsFilledForUnscoredBase(t *testing.T) {
	h, _, _ := newTestHub(t)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Zed"))
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0.Add(time.Minute), "Zed", "Alice"))
	s := h.Subscribe("S", viewer("ua"), nil)
	ev := next(t, s)
	if fmt.Sprint(ev.Card.Arrived) != "[Alice]" || leftNames(ev.Card) != "[Bob:1]" {
		t.Fatalf("arrived %v left %s, want [Alice] [Bob:1]", ev.Card.Arrived, leftNames(ev.Card))
	}
}

// After a restart the hub has no memory of a system's last scan; Seed gives
// it one (from the store), so the first new scan is still compared. Seeding
// a system the hub already has does nothing.
func TestSeedComparesFirstScanAfterRestart(t *testing.T) {
	h, _, _ := newTestHub(t)
	if h.HasCard("S", sysTama) {
		t.Fatal("fresh hub has a card")
	}
	h.Seed(scanOf("S", sysTama, t0, "Bob"))
	if !h.HasCard("S", sysTama) {
		t.Fatal("seeded system has no card")
	}
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0.Add(time.Minute), "Alice"))
	h.Seed(scanOf("S", sysTama, t0, "Carol")) // already known: ignored
	s := h.Subscribe("S", viewer("ua"), nil)
	ev := next(t, s)
	if !ev.Card.Compared || fmt.Sprint(ev.Card.Arrived) != "[Alice]" || leftNames(ev.Card) != "[Bob:1]" {
		t.Fatalf("compared %v arrived %v left %s", ev.Card.Compared, ev.Card.Arrived, leftNames(ev.Card))
	}
}
