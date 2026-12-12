package live

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/scan"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

var t0 = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

const (
	sysTama int32 = 30002813
	sysJita int32 = 30000142
)

// fakeClock is a manual clock. Sleep blocks until Advance moves time past
// the sleeper's deadline.
type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	waiters []waiter
}

type waiter struct {
	at time.Time
	ch chan struct{}
}

func newFakeClock() *fakeClock { return &fakeClock{now: t0} }

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	f.mu.Lock()
	if d <= 0 {
		f.mu.Unlock()
		return nil
	}
	w := waiter{at: f.now.Add(d), ch: make(chan struct{})}
	f.waiters = append(f.waiters, w)
	f.mu.Unlock()
	select {
	case <-w.ch:
		return nil
	case <-ctx.Done():
		f.mu.Lock()
		for i, x := range f.waiters {
			if x.ch == w.ch {
				f.waiters = append(f.waiters[:i], f.waiters[i+1:]...)
				break
			}
		}
		f.mu.Unlock()
		return ctx.Err()
	}
}

// Advance moves time forward and wakes every sleeper that is due.
func (f *fakeClock) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
	keep := f.waiters[:0]
	for _, w := range f.waiters {
		if !w.at.After(f.now) {
			close(w.ch)
		} else {
			keep = append(keep, w)
		}
	}
	f.waiters = keep
}

// blockUntil waits until n goroutines are sleeping on the clock.
func (f *fakeClock) blockUntil(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		got := len(f.waiters)
		f.mu.Unlock()
		if got >= n {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d sleepers", n)
}

func (f *fakeClock) clock() Clock { return Clock{Now: f.Now, Sleep: f.Sleep} }

// fakeSource scores a card from a per-system verdict level. Each name maps
// to a character ID ("pilotN" -> N); the hash covers names and level.
type fakeSource struct {
	mu     sync.Mutex
	levels map[int32]threat.VerdictLevel
	calls  int
}

func newFakeSource() *fakeSource {
	return &fakeSource{levels: map[int32]threat.VerdictLevel{}}
}

func (f *fakeSource) setLevel(sys int32, l threat.VerdictLevel) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.levels[sys] = l
}

func (f *fakeSource) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

var pilotIDs = map[string]int64{"bob": 1, "alice": 2, "carol": 3}

func (f *fakeSource) Card(_ context.Context, names []string, systemID int32, s threat.Settings) (scan.Card, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	lvl := f.levels[systemID]
	if lvl == "" {
		lvl = threat.VerdictQuiet
	}
	c := scan.Card{SystemID: systemID}
	c.Result.Verdict.Level = lvl
	for _, n := range names {
		if id, ok := pilotIDs[strings.ToLower(n)]; ok {
			c.Watch.Characters = append(c.Watch.Characters, id)
		}
	}
	c.Watch.Corporations = []int64{5000}
	c.Hash = strings.Join(names, ",") + "|" + string(lvl) + "|" + s.SpaceFilter
	return c, nil
}

func newTestHub(t *testing.T) (*Hub, *fakeSource, *fakeClock) {
	t.Helper()
	src := newFakeSource()
	fc := newFakeClock()
	h := NewHub(src, 2*time.Second, 15*time.Minute, fc.clock())
	t.Cleanup(h.Close)
	fc.blockUntil(t, 1) // the expiry loop
	return h, src, fc
}

func viewer(user string) Viewer { return Viewer{UserID: user, Settings: threat.DefaultSettings()} }

func scanOf(session string, sys int32, at time.Time, names ...string) store.Scan {
	return store.Scan{SessionID: session, SubmittedBy: "u", SystemID: sys, PilotNames: names, Source: "paste", CreatedAt: at}
}

func next(t *testing.T, s *Subscription) Event {
	t.Helper()
	select {
	case ev, ok := <-s.Events():
		if !ok {
			t.Fatal("subscription closed")
		}
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for an event")
	}
	return Event{}
}

func none(t *testing.T, s *Subscription) {
	t.Helper()
	select {
	case ev, ok := <-s.Events():
		if ok {
			t.Fatalf("unexpected event %+v", ev)
		}
		t.Fatal("subscription closed unexpectedly")
	case <-time.After(50 * time.Millisecond):
	}
}

func closed(t *testing.T, s *Subscription) {
	t.Helper()
	select {
	case ev, ok := <-s.Events():
		if ok {
			t.Fatalf("want closed, got event %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("subscription not closed")
	}
}

func killBy(charID, corpID, allianceID int64) killmail.Killmail {
	return killmail.Killmail{ID: 1, Time: t0, Attackers: []killmail.Attacker{{CharacterID: charID, CorporationID: corpID, AllianceID: allianceID}}}
}

// waitCalls waits until the source has been called n times.
func waitCalls(t *testing.T, src *fakeSource, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for src.count() < n {
		if time.Now().After(deadline) {
			t.Fatalf("source calls = %d, want %d", src.count(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestPublishScanReachesAllSubscribers(t *testing.T) {
	h, _, _ := newTestHub(t)
	a := h.Subscribe("S", viewer("ua"), nil)
	b := h.Subscribe("S", viewer("ub"), nil)
	other := h.Subscribe("T", viewer("uc"), nil)

	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	for _, s := range []*Subscription{a, b} {
		ev := next(t, s)
		if ev.Type != "card" || ev.SystemID != sysTama || ev.Card == nil || ev.Card.SystemID != sysTama {
			t.Fatalf("event = %+v", ev)
		}
		if ev.Scan == nil || ev.Scan.SessionID != "S" {
			t.Fatalf("event scan = %+v", ev.Scan)
		}
	}
	none(t, other)
	if !h.HasUserPage("S", "ua") || h.HasUserPage("S", "uc") || h.HasUserPage("T", "ua") {
		t.Fatal("HasUserPage wrong")
	}
	a.Close()
	if h.HasUserPage("S", "ua") {
		t.Fatal("closed subscription still counts as a page")
	}
}

func TestTwoSystemsTwoCards(t *testing.T) {
	h, _, _ := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	h.PublishScan(context.Background(), scanOf("S", sysJita, t0, "Alice"))
	h.PublishScan(context.Background(), scanOf("S", 0, t0, "Carol")) // unknown system
	got := map[int32]bool{}
	for range 3 {
		got[next(t, s).SystemID] = true
	}
	if !got[sysTama] || !got[sysJita] || !got[0] {
		t.Fatalf("systems = %v", got)
	}
}

func TestSubscribeScoresInitialScans(t *testing.T) {
	h, _, _ := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), []store.Scan{
		scanOf("S", sysTama, t0, "Bob"),
		scanOf("S", sysJita, t0.Add(-20*time.Minute), "Alice"), // already faded
	})
	if ev := next(t, s); ev.Type != "card" || ev.SystemID != sysTama {
		t.Fatalf("event = %+v", ev)
	}
	none(t, s)
}

func TestKillForWatchedPilotRescores(t *testing.T) {
	h, src, fc := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Alice"))
	next(t, s)

	src.setLevel(sysTama, threat.VerdictCaution)
	h.KillCommitted(killBy(2, 0, 0)) // Alice
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	ev := next(t, s)
	if ev.Type != "card" || ev.Card.Result.Verdict.Level != threat.VerdictCaution {
		t.Fatalf("event = %+v", ev)
	}

	// Corporation and alliance IDs match too; enrichment takes the same path.
	src.setLevel(sysTama, threat.VerdictDanger)
	h.KillCommitted(killBy(99, 5000, 0))
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	if ev := next(t, s); ev.Card.Result.Verdict.Level != threat.VerdictDanger {
		t.Fatalf("corp match event = %+v", ev)
	}
	src.setLevel(sysTama, threat.VerdictCaution)
	h.CharactersEnriched([]int64{1})
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	if ev := next(t, s); ev.Card.Result.Verdict.Level != threat.VerdictCaution {
		t.Fatalf("enriched event = %+v", ev)
	}
}

func TestKillForUnwatchedPilotIgnored(t *testing.T) {
	h, src, fc := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	next(t, s)
	calls := src.count()

	src.setLevel(sysTama, threat.VerdictDanger)
	h.KillCommitted(killBy(42, 6000, 7000))
	h.CharactersEnriched([]int64{42})
	fc.Advance(5 * time.Second)
	none(t, s)
	if src.count() != calls {
		t.Fatalf("re-scored an unwatched card: calls %d -> %d", calls, src.count())
	}
}

func TestDebounceOnePerWindow(t *testing.T) {
	h, src, fc := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	next(t, s)
	calls := src.count()

	for range 50 {
		src.setLevel(sysTama, threat.VerdictDanger)
		h.KillCommitted(killBy(1, 0, 0))
		fc.Advance(20 * time.Millisecond) // 50 kills over 1s
	}
	fc.blockUntil(t, 2)
	// Past the window's end (the sleeper may have registered a little late).
	fc.Advance(2 * time.Second)
	next(t, s)
	none(t, s)
	if got := src.count() - calls; got != 1 {
		t.Fatalf("re-scores = %d, want 1", got)
	}

	// A kill after the window opens a new one.
	src.setLevel(sysTama, threat.VerdictCaution)
	h.KillCommitted(killBy(1, 0, 0))
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	next(t, s)
	if got := src.count() - calls; got != 2 {
		t.Fatalf("re-scores = %d, want 2", got)
	}
}

func TestRescoreUsesEachViewersSettings(t *testing.T) {
	h, src, fc := newTestHub(t)
	hs := threat.DefaultSettings()
	hs.SpaceFilter = "highsec"
	a := h.Subscribe("S", viewer("ua"), nil)
	b := h.Subscribe("S", Viewer{UserID: "ub", Settings: hs}, nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	if next(t, a).Card.Hash == next(t, b).Card.Hash {
		t.Fatal("viewers with different settings got the same card")
	}
	src.setLevel(sysTama, threat.VerdictDanger)
	h.KillCommitted(killBy(1, 0, 0))
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	if ev := next(t, b); !strings.HasSuffix(ev.Card.Hash, "|highsec") {
		t.Fatalf("b's re-score used the wrong settings: %q", ev.Card.Hash)
	}
	if ev := next(t, a); strings.HasSuffix(ev.Card.Hash, "|highsec") {
		t.Fatalf("a's re-score used the wrong settings: %q", ev.Card.Hash)
	}
}

func TestNoEventWhenHashUnchanged(t *testing.T) {
	h, src, fc := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	next(t, s)
	calls := src.count()

	h.KillCommitted(killBy(1, 0, 0))
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	waitCalls(t, src, calls+1)
	none(t, s)
}

func TestRaisedFlagOnWorseVerdict(t *testing.T) {
	h, src, fc := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	if ev := next(t, s); ev.Raised {
		t.Fatal("first card raised")
	}
	step := func(l threat.VerdictLevel) Event {
		src.setLevel(sysTama, l)
		h.KillCommitted(killBy(1, 0, 0))
		fc.blockUntil(t, 2)
		fc.Advance(2 * time.Second)
		return next(t, s)
	}
	if ev := step(threat.VerdictDanger); !ev.Raised {
		t.Fatal("quiet -> danger not raised")
	}
	if ev := step(threat.VerdictCaution); ev.Raised {
		t.Fatal("danger -> caution raised")
	}
	if ev := step(threat.VerdictUnknown); ev.Raised {
		t.Fatal("caution -> unknown raised")
	}
	if ev := step(threat.VerdictCaution); !ev.Raised {
		t.Fatal("unknown -> caution not raised")
	}
	// Unknown is not safe: it ranks above quiet.
	if ev := step(threat.VerdictQuiet); ev.Raised {
		t.Fatal("caution -> quiet raised")
	}
	if ev := step(threat.VerdictUnknown); !ev.Raised {
		t.Fatal("quiet -> unknown not raised")
	}
	if ev := step(threat.VerdictQuiet); ev.Raised {
		t.Fatal("unknown -> quiet raised")
	}
}

func TestCardExpiresAfterTTL(t *testing.T) {
	h, src, fc := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	h.PublishScan(context.Background(), scanOf("S", sysJita, t0.Add(5*time.Minute), "Alice"))
	next(t, s)
	next(t, s)

	fc.Advance(14*time.Minute + 30*time.Second)
	fc.blockUntil(t, 1)
	none(t, s)

	fc.Advance(30 * time.Second) // 15m after the Tama scan
	ev := next(t, s)
	if ev.Type != "card_expired" || ev.SystemID != sysTama || ev.Card != nil {
		t.Fatalf("event = %+v", ev)
	}
	none(t, s)

	// The expired card left the index: a kill by its pilot does nothing.
	calls := src.count()
	h.KillCommitted(killBy(1, 0, 0))
	fc.Advance(2 * time.Second)
	none(t, s)
	if src.count() != calls {
		t.Fatal("expired card was re-scored")
	}
}

func TestSessionChangedClosesStream(t *testing.T) {
	h, _, _ := newTestHub(t)
	a := h.Subscribe("S", viewer("ua"), nil)
	a2 := h.Subscribe("P", viewer("ua"), nil)
	b := h.Subscribe("S", viewer("ub"), nil)
	h.SessionChanged([]string{"ua"})
	for _, s := range []*Subscription{a, a2} {
		if ev := next(t, s); ev.Type != "session_changed" {
			t.Fatalf("event = %+v", ev)
		}
		closed(t, s)
	}
	if h.HasUserPage("S", "ua") {
		t.Fatal("closed user still has a page")
	}
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	if ev := next(t, b); ev.Type != "card" {
		t.Fatalf("other user's event = %+v", ev)
	}
	a.Close() // closing twice is safe
}

func TestCloseUserClosesStreams(t *testing.T) {
	h, _, _ := newTestHub(t)
	a := h.Subscribe("S", viewer("ua"), nil)
	b := h.Subscribe("S", viewer("ub"), nil)
	h.CloseUser("ua")
	closed(t, a)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	next(t, b)
}

func TestSlowSubscriberIsDropped(t *testing.T) {
	h, _, _ := newTestHub(t)
	slow := h.Subscribe("S", viewer("ua"), nil)
	fast := h.Subscribe("S", viewer("ub"), nil)
	for i := range subscriptionBuffer + 5 {
		h.PublishScan(context.Background(), scanOf("S", int32(i+1), t0, "Bob"))
		// Read fast's event right away (not from a goroutine the scheduler may
		// leave behind), so only slow ever fills its buffer.
		select {
		case <-fast.Events():
		case <-time.After(2 * time.Second):
			t.Fatalf("fast subscriber got no event for scan %d", i+1)
		}
	}
	n := 0
	for range slow.Events() {
		n++
	}
	if n != subscriptionBuffer {
		t.Fatalf("slow subscriber got %d events before close, want %d", n, subscriptionBuffer)
	}
	if h.HasUserPage("S", "ua") || !h.HasUserPage("S", "ub") {
		t.Fatal("wrong subscriber dropped")
	}
	fast.Close()
}

func TestCloseEndsSubscriptions(t *testing.T) {
	src := newFakeSource()
	fc := newFakeClock()
	h := NewHub(src, 2*time.Second, 15*time.Minute, fc.clock())
	s := h.Subscribe("S", viewer("ua"), nil)
	h.Close()
	closed(t, s)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob")) // no panic
	closed(t, h.Subscribe("S", viewer("ua"), nil))
}

func TestSubscribeRefusedAfterUserChanged(t *testing.T) {
	h, _, _ := newTestHub(t)
	before := h.Epoch()
	h.CloseUser("ua") // e.g. removed while the stream handler was reading the store
	v := viewer("ua")
	v.Epoch = before
	closed(t, h.Subscribe("S", v, nil))
	if h.HasUserPage("S", "ua") {
		t.Fatal("refused subscription counts as a page")
	}
	before = h.Epoch()
	h.SessionChanged([]string{"ua"})
	v.Epoch = before
	closed(t, h.Subscribe("S", v, nil))

	// Other users and a fresh epoch are unaffected.
	other := viewer("ub")
	other.Epoch = before
	s := h.Subscribe("S", other, nil)
	v.Epoch = h.Epoch()
	s2 := h.Subscribe("S", v, nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	next(t, s)
	next(t, s2)
}

// gatedSource blocks chosen calls (by call number) after scoring them.
type gatedSource struct {
	*fakeSource
	mu    sync.Mutex
	n     int
	gates map[int]chan struct{}
}

func (g *gatedSource) Card(ctx context.Context, names []string, sys int32, s threat.Settings) (scan.Card, error) {
	c, err := g.fakeSource.Card(ctx, names, sys, s)
	g.mu.Lock()
	g.n++
	gate := g.gates[g.n]
	g.mu.Unlock()
	if gate != nil {
		<-gate
	}
	return c, err
}

func TestOlderRescoreNotDeliveredAfterNewer(t *testing.T) {
	src := &gatedSource{fakeSource: newFakeSource(), gates: map[int]chan struct{}{2: make(chan struct{})}}
	fc := newFakeClock()
	h := NewHub(src, 2*time.Second, 15*time.Minute, fc.clock())
	t.Cleanup(h.Close)
	fc.blockUntil(t, 1)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob")) // call 1
	next(t, s)

	// Re-score A scores caution, then stalls.
	src.setLevel(sysTama, threat.VerdictCaution)
	h.KillCommitted(killBy(1, 0, 0))
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	waitCalls(t, src.fakeSource, 2)

	// Re-score B starts later, scores danger and is delivered.
	src.setLevel(sysTama, threat.VerdictDanger)
	h.KillCommitted(killBy(1, 0, 0))
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	if ev := next(t, s); ev.Card.Result.Verdict.Level != threat.VerdictDanger {
		t.Fatalf("event = %+v", ev)
	}

	// A finishes last; its older result must not replace B's.
	close(src.gates[2])
	none(t, s)
}

func TestOnCardBuiltOncePerNewScan(t *testing.T) {
	h, _, fc := newTestHub(t)
	var mu sync.Mutex
	var got [][]int64
	h.SetOnCardBuilt(func(c scan.Card) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, c.Watch.Characters)
	})
	a := h.Subscribe("S", viewer("ua"), nil)
	b := h.Subscribe("S", viewer("ub"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	next(t, a)
	next(t, b)
	mu.Lock()
	if len(got) != 1 || len(got[0]) != 1 || got[0][0] != 1 {
		t.Fatalf("callbacks = %v, want one with Bob", got)
	}
	mu.Unlock()

	// A re-score is not a new scan.
	h.CharactersEnriched([]int64{1})
	fc.blockUntil(t, 2)
	fc.Advance(3 * time.Second)
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("callbacks after re-score = %d, want 1", len(got))
	}
}

func TestOnCardBuiltFiresWithoutSubscribers(t *testing.T) {
	h, src, _ := newTestHub(t)
	got := make(chan []int64, 2)
	h.SetOnCardBuilt(func(c scan.Card) { got <- c.Watch.Characters })
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Alice"))
	select {
	case ids := <-got:
		if len(ids) != 2 {
			t.Fatalf("ids = %v", ids)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("hook did not fire for a scan with no open page")
	}
	if len(got) != 0 || src.count() != 1 {
		t.Fatalf("extra hook calls or scorings: %d, %d", len(got), src.count())
	}
}
