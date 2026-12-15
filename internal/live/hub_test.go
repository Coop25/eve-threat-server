package live

import (
	"context"
	"fmt"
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
// QuickCard scores a partial card the same way (quickLevels overrides the
// level) and is counted apart in quickCalls; CardWithProgress reports steps
// (default: all names at once) and then "history" before scoring.
type fakeSource struct {
	mu          sync.Mutex
	levels      map[int32]threat.VerdictLevel
	quickLevels map[int32]threat.VerdictLevel
	steps       [][2]int // names progress reports (done, total)
	calls       int
	quickCalls  int
}

func newFakeSource() *fakeSource {
	return &fakeSource{levels: map[int32]threat.VerdictLevel{}, quickLevels: map[int32]threat.VerdictLevel{}}
}

func (f *fakeSource) QuickCard(ctx context.Context, names []string, systemID int32, s threat.Settings) (scan.Card, error) {
	c, err := f.Card(ctx, names, systemID, s)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls--
	f.quickCalls++
	if l := f.quickLevels[systemID]; l != "" {
		c.Result.Verdict.Level = l
	}
	c.Partial, c.Pending = true, names
	c.Hash = "partial|" + c.Hash
	return c, err
}

func (f *fakeSource) CardWithProgress(ctx context.Context, names []string, systemID int32, s threat.Settings, onProgress func(stage string, done, total int), onPartial func(scan.Card)) (scan.Card, error) {
	f.mu.Lock()
	steps := f.steps
	f.mu.Unlock()
	if steps == nil {
		steps = [][2]int{{len(names), len(names)}}
	}
	if onProgress != nil {
		for _, st := range steps {
			onProgress(scan.StageNames, st[0], st[1])
		}
		onProgress(scan.StageHistory, 0, 0)
	}
	return f.Card(ctx, names, systemID, s)
}

func (f *fakeSource) quickCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.quickCalls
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
			c.Rows = append(c.Rows, scan.Row{PilotScore: threat.PilotScore{CharacterID: id, Name: n, Resolved: true}})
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

// next returns the next event that is not scan progress or a partial card
// (a new scan sends those before its final card; see nextAny).
func next(t *testing.T, s *Subscription) Event {
	t.Helper()
	for {
		ev := nextAny(t, s)
		if ev.Type == EventScanProgress || ev.Card != nil && ev.Card.Partial {
			continue
		}
		return ev
	}
}

// nextAny returns the next event of any kind.
func nextAny(t *testing.T, s *Subscription) Event {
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
		if ev := next(t, fast); ev.Type != EventCard {
			t.Fatalf("fast subscriber got %+v for scan %d", ev, i+1)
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

func (g *gatedSource) CardWithProgress(ctx context.Context, names []string, sys int32, s threat.Settings, onProgress func(stage string, done, total int), onPartial func(scan.Card)) (scan.Card, error) {
	if onProgress != nil {
		onProgress(scan.StageHistory, 0, 0)
	}
	return g.Card(ctx, names, sys, s)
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

func progressOf(t *testing.T, ev Event) string {
	t.Helper()
	if ev.Type != EventScanProgress {
		t.Fatalf("event = %+v, want scan_progress", ev)
	}
	return fmt.Sprintf("%d %s %d/%d", ev.SystemID, ev.Stage, ev.Done, ev.Total)
}

func TestPublishScanSendsProgressThenPartialThenFinal(t *testing.T) {
	h, src, _ := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Alice"))

	if got := progressOf(t, nextAny(t, s)); got != fmt.Sprintf("%d names 0/2", sysTama) {
		t.Fatalf("first progress = %s", got)
	}
	partial := nextAny(t, s)
	if partial.Type != EventCard || partial.Card == nil || !partial.Card.Partial || partial.Raised || partial.Scan == nil {
		t.Fatalf("partial = %+v", partial)
	}
	if got := progressOf(t, nextAny(t, s)); got != fmt.Sprintf("%d names 2/2", sysTama) {
		t.Fatalf("names progress = %s", got)
	}
	if got := progressOf(t, nextAny(t, s)); got != fmt.Sprintf("%d history 0/0", sysTama) {
		t.Fatalf("history progress = %s", got)
	}
	final := nextAny(t, s)
	if final.Type != EventCard || final.Card == nil || final.Card.Partial || final.Raised {
		t.Fatalf("final = %+v", final)
	}
	none(t, s)
	if src.quickCount() != 1 || src.count() != 1 {
		t.Fatalf("quick %d full %d scorings, want 1 and 1", src.quickCount(), src.count())
	}
}

func TestProgressThrottledKeepsLastOfStage(t *testing.T) {
	h, src, _ := newTestHub(t)
	src.steps = [][2]int{{500, 1500}, {1000, 1500}, {1500, 1500}}
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	var got []string
	for {
		ev := nextAny(t, s)
		if ev.Type == EventCard && !ev.Card.Partial {
			break
		}
		if ev.Type == EventScanProgress {
			got = append(got, progressOf(t, ev))
		}
	}
	// The clock never moved: 500 and 1000 fall inside 250 ms of the first
	// report and are dropped; the stage's last report and a new stage are not.
	want := fmt.Sprintf("[%[1]d names 0/1 %[1]d names 1500/1500 %[1]d history 0/0]", sysTama)
	if fmt.Sprint(got) != want {
		t.Fatalf("progress %v, want %s", got, want)
	}
}

func TestPartialCardDoesNotSwallowRaised(t *testing.T) {
	h, src, _ := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	if ev := next(t, s); ev.Raised || ev.Card.Result.Verdict.Level != threat.VerdictQuiet {
		t.Fatalf("first final = %+v", ev)
	}

	// The next scan is danger on the partial card and on the final one.
	src.setLevel(sysTama, threat.VerdictDanger)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0.Add(time.Minute), "Bob", "Alice"))
	var partial, final *Event
	for final == nil {
		ev := nextAny(t, s)
		switch {
		case ev.Type != EventCard:
		case ev.Card.Partial:
			partial = &ev
		default:
			final = &ev
		}
	}
	if partial == nil || partial.Raised || partial.Card.Result.Verdict.Level != threat.VerdictDanger {
		t.Fatalf("partial = %+v (a partial card is never raised)", partial)
	}
	if !final.Raised {
		t.Fatal("final danger after a quiet final not raised: the partial swallowed it")
	}
}

func TestPartialCardDoesNotSetRaisedBaseline(t *testing.T) {
	h, src, _ := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	// The very first card of a system is never raised, even when its
	// partial card was quieter.
	src.quickLevels[sysTama] = threat.VerdictQuiet
	src.setLevel(sysTama, threat.VerdictDanger)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	if ev := next(t, s); ev.Raised {
		t.Fatalf("first final raised against its own partial: %+v", ev)
	}
}

// blockingSource holds the first CardWithProgress call until release closes.
type blockingSource struct {
	*fakeSource
	once    sync.Once
	started chan struct{}
	release chan struct{}
}

func (b *blockingSource) CardWithProgress(ctx context.Context, names []string, sys int32, s threat.Settings, onProgress func(stage string, done, total int), onPartial func(scan.Card)) (scan.Card, error) {
	first := false
	b.once.Do(func() { first = true })
	if first {
		close(b.started)
		<-b.release
	}
	return b.fakeSource.CardWithProgress(ctx, names, sys, s, onProgress, onPartial)
}

func TestReplacedScanStopsSendingProgress(t *testing.T) {
	src := &blockingSource{fakeSource: newFakeSource(), started: make(chan struct{}), release: make(chan struct{})}
	fc := newFakeClock()
	h := NewHub(src, 2*time.Second, 15*time.Minute, fc.clock())
	t.Cleanup(h.Close)
	fc.blockUntil(t, 1)
	s := h.Subscribe("S", viewer("ua"), nil)

	done := make(chan struct{})
	go func() {
		defer close(done)
		h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	}()
	<-src.started
	nextAny(t, s) // progress
	nextAny(t, s) // partial

	// A newer scan of the same system replaces it while it is scoring.
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0.Add(time.Minute), "Alice"))
	for {
		ev := nextAny(t, s)
		if ev.Type == EventCard && !ev.Card.Partial {
			if ev.Scan.PilotNames[0] != "Alice" {
				t.Fatalf("final card of the old scan: %+v", ev)
			}
			break
		}
	}
	close(src.release)
	<-done
	none(t, s)
}

// holdSource is fakeSource whose CardWithProgress, while hold is set, waits
// for it to close (or for its context to end) before it reports and scores.
type holdSource struct {
	*fakeSource
	held chan struct{} // closed when a call starts waiting
	hold chan struct{}
}

func (h *holdSource) CardWithProgress(ctx context.Context, names []string, sys int32, s threat.Settings, onProgress func(stage string, done, total int), onPartial func(scan.Card)) (scan.Card, error) {
	h.fakeSource.mu.Lock()
	hold, held := h.hold, h.held
	h.fakeSource.mu.Unlock()
	if hold != nil {
		close(held)
		select {
		case <-hold:
		case <-ctx.Done():
			return scan.Card{}, ctx.Err()
		}
	}
	return h.fakeSource.CardWithProgress(ctx, names, sys, s, onProgress, onPartial)
}

func (h *holdSource) setHold() {
	h.fakeSource.mu.Lock()
	defer h.fakeSource.mu.Unlock()
	h.hold, h.held = make(chan struct{}), make(chan struct{})
}

func newHoldHub(t *testing.T) (*Hub, *holdSource, *fakeClock) {
	t.Helper()
	src := &holdSource{fakeSource: newFakeSource()}
	fc := newFakeClock()
	h := NewHub(src, 2*time.Second, 15*time.Minute, fc.clock())
	t.Cleanup(h.Close)
	fc.blockUntil(t, 1)
	return h, src, fc
}

// A re-score that finishes while a new scan is still scoring delivers that
// scan's final card; the scan's own late progress must not bring the bar back.
func TestNoProgressAfterFinalCardOfSameScan(t *testing.T) {
	h, src, fc := newHoldHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	next(t, s)

	src.setHold()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.PublishScan(context.Background(), scanOf("S", sysTama, t0.Add(time.Minute), "Bob"))
	}()
	<-src.held
	progressOf(t, nextAny(t, s))
	if ev := nextAny(t, s); ev.Card == nil || !ev.Card.Partial {
		t.Fatalf("want the partial card, got %+v", ev)
	}

	// Bob kills: the re-score delivers the new scan's final card first.
	src.setLevel(sysTama, threat.VerdictCaution)
	h.KillCommitted(killBy(1, 0, 0))
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	if ev := nextAny(t, s); ev.Type != EventCard || ev.Card.Partial || ev.Card.Result.Verdict.Level != threat.VerdictCaution {
		t.Fatalf("want the re-scored final card, got %+v", ev)
	}

	close(src.hold) // the publish now reports names and history, then scores
	<-done
	none(t, s)
}

// Closing the hub stops a background publish that is still scoring.
func TestCloseCancelsPublish(t *testing.T) {
	h, src, _ := newHoldHub(t)
	h.Subscribe("S", viewer("ua"), nil)
	src.setHold()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	}()
	<-src.held
	h.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("publish kept scoring after the hub closed")
	}
}

// RescoreAll re-scores every card that has a viewer, e.g. when the label
// quality changes and every card's note may change with it.
func TestRescoreAllRescoresEveryCard(t *testing.T) {
	h, src, fc := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	next(t, s)

	src.setLevel(sysTama, threat.VerdictCaution)
	h.RescoreAll()
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	if ev := next(t, s); ev.Type != "card" || ev.Card.Result.Verdict.Level != threat.VerdictCaution {
		t.Fatalf("event = %+v", ev)
	}
}

func TestListsChangedClosesUserPages(t *testing.T) {
	h, _, _ := newTestHub(t)
	a := h.Subscribe("S", viewer("ua"), nil)
	b := h.Subscribe("S", viewer("ub"), nil)
	h.ListsChanged([]string{"ua"})
	if ev := next(t, a); ev.Type != EventListsChanged {
		t.Fatalf("event = %+v, want lists_changed", ev)
	}
	closed(t, a)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	if ev := next(t, b); ev.Type != EventCard {
		t.Fatalf("other user's event = %+v", ev)
	}
}

func TestListsChangedAllClosesEveryPage(t *testing.T) {
	h, _, _ := newTestHub(t)
	subs := []*Subscription{h.Subscribe("S", viewer("ua"), nil), h.Subscribe("P", viewer("ub"), nil)}
	h.ListsChangedAll()
	for _, s := range subs {
		if ev := next(t, s); ev.Type != EventListsChanged {
			t.Fatalf("event = %+v, want lists_changed", ev)
		}
		closed(t, s)
	}
}

func TestListsChangedAllRefusesStaleEpoch(t *testing.T) {
	h, _, _ := newTestHub(t)
	v := viewer("ua")
	v.Epoch = h.Epoch()
	h.ListsChangedAll()
	closed(t, h.Subscribe("S", v, nil))
	v.Epoch = h.Epoch()
	s := h.Subscribe("S", v, nil)
	if !h.HasUserPage("S", "ua") {
		t.Fatal("a page with a fresh epoch was refused")
	}
	s.Close()
}

func TestStreamsCount(t *testing.T) {
	h, _, _ := newTestHub(t)
	if h.Streams() != 0 {
		t.Fatalf("streams %d", h.Streams())
	}
	a := h.Subscribe("S", viewer("ua"), nil)
	h.Subscribe("T", viewer("ub"), nil)
	if h.Streams() != 2 {
		t.Fatalf("streams %d", h.Streams())
	}
	a.Close()
	if h.Streams() != 1 {
		t.Fatalf("streams after close %d", h.Streams())
	}
}
