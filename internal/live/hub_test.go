package live

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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

// fakeScorer makes fakeStreams. By default a stream scores the way a real
// one would, coarsely: every name at once from a per-system verdict level,
// each known name ("bob", "alice", "carol") a row with its character ID; the
// hash covers names, level and space filter. script, when set, sets up each
// new stream (scripted updates, a gate, an error).
type fakeScorer struct {
	mu        sync.Mutex
	levels    map[int32]threat.VerdictLevel
	lookups   [][2]int // onLookup reports each Run makes before scoring
	script    func(fs *fakeStream)
	bases     []*scan.Card // the base of each NewStream, in order
	streams   int          // NewStream calls
	runs      int
	refreshes int
	// refreshCalls are the IDs each Refresh was given; refreshRows, when
	// set, are rows the next Refresh reports as changed.
	refreshCalls []refreshCall
	refreshRows  []scan.Row
	overlap      bool // two Refresh calls of one stream ran at once
	// While refreshHold is set, Refresh waits for it after reading the level
	// (refreshHeld is closed when one does).
	refreshHold, refreshHeld chan struct{}
	seenErr                  error         // the next AddSeen returns it
	nameHold                 chan struct{} // KillHere waits for it, when set
	naming, namingMost       int           // KillHere calls running now, and at most
	// hub, when set, is checked by every Scorer and CardStream call: none may
	// run while the hub's mutex is held. underLock lists the calls that did.
	hub       *Hub
	underLock []string
}

// checkUnlocked records what as called under the hub's mutex when the mutex
// stays held for long: held by this very goroutine, it is never released
// while we wait (another goroutine holds it only briefly).
func (f *fakeScorer) checkUnlocked(what string) {
	f.mu.Lock()
	h := f.hub
	f.mu.Unlock()
	if h == nil {
		return
	}
	deadline := time.Now().Add(200 * time.Millisecond)
	for !h.mu.TryLock() {
		if time.Now().After(deadline) {
			f.mu.Lock()
			f.underLock = append(f.underLock, what)
			f.mu.Unlock()
			return
		}
		time.Sleep(100 * time.Microsecond)
	}
	h.mu.Unlock()
}

type refreshCall struct {
	chars, corps, allies []int64
	all                  bool
}

func (c refreshCall) String() string {
	return fmt.Sprintf("chars %v corps %v allies %v all %v", c.chars, c.corps, c.allies, c.all)
}

func newFakeScorer() *fakeScorer {
	return &fakeScorer{levels: map[int32]threat.VerdictLevel{}}
}

func (f *fakeScorer) NewStream(names []string, sys int32, set threat.Settings, base *scan.Card) CardStream {
	f.checkUnlocked("NewStream")
	fs := &fakeStream{f: f, names: names, sys: sys, set: set, base: base}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bases = append(f.bases, base)
	f.streams++
	if f.script != nil {
		f.script(fs)
	}
	return fs
}

func (f *fakeScorer) CachedIDs(_ context.Context, names []string) (map[string]int64, error) {
	f.checkUnlocked("CachedIDs")
	ids := map[string]int64{}
	for _, n := range names {
		if id, ok := pilotIDs[strings.ToLower(n)]; ok {
			ids[strings.ToLower(n)] = id
		}
	}
	return ids, nil
}

func (f *fakeScorer) KillHere(ctx context.Context, km killmail.Killmail) (scan.KillHere, []store.Character) {
	f.checkUnlocked("KillHere")
	if ctx.Err() != nil { // too late to look names up
		return scan.NewKillHere(km, nil, nil)
	}
	f.mu.Lock()
	f.naming++
	f.namingMost = max(f.namingMost, f.naming)
	hold := f.nameHold
	f.mu.Unlock()
	if hold != nil {
		<-hold
	}
	f.mu.Lock()
	f.naming--
	f.mu.Unlock()
	return scan.NewKillHere(km, map[int64]string{1: "Bob", 2: "Alice", 3: "Carol"}, nil)
}

func (f *fakeScorer) setLevel(sys int32, l threat.VerdictLevel) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.levels[sys] = l
}

func (f *fakeScorer) levelOf(sys int32) threat.VerdictLevel {
	f.mu.Lock()
	defer f.mu.Unlock()
	if l := f.levels[sys]; l != "" {
		return l
	}
	return threat.VerdictQuiet
}

func (f *fakeScorer) runCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.runs
}

func (f *fakeScorer) streamCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.streams
}

func (f *fakeScorer) calls() []refreshCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.refreshCalls)
}

func (f *fakeScorer) refreshCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refreshes
}

func (f *fakeScorer) holdRefresh() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refreshHold, f.refreshHeld = make(chan struct{}), make(chan struct{})
}

// fakeStream is one scripted or level-scored stream.
type fakeStream struct {
	f     *fakeScorer
	names []string
	sys   int32
	set   threat.Settings
	// base floors the verdict while names are still unscored, as a real
	// stream's does.
	base *scan.Card
	// onSnapshot, when set, runs at the start of every Snapshot.
	onSnapshot func()

	// Set by fakeScorer.script before the stream is used.
	updates   []scan.Update // Run emits these (nil: one update scored by level)
	runErr    error         // Run returns it after the updates
	gate      chan struct{} // Run waits for it before update gateAt (gateAt == len: before returning)
	gateAt    int
	reached   chan struct{} // closed when Run reaches the gate
	ignoreCtx bool          // the gate wait does not end with the context

	mu        sync.Mutex
	level     threat.VerdictLevel
	scored    int
	inRefresh int
}

var pilotIDs = map[string]int64{"bob": 1, "alice": 2, "carol": 3}

func (fs *fakeStream) Header() scan.Card {
	fs.f.checkUnlocked("Header")
	return scan.Card{SystemID: fs.sys}
}

func (fs *fakeStream) Run(ctx context.Context, emit func(scan.Update), onLookup func(done, total int)) error {
	fs.f.checkUnlocked("Run")
	fs.f.mu.Lock()
	fs.f.runs++
	lookups := fs.f.lookups
	fs.f.mu.Unlock()
	for _, l := range lookups {
		if onLookup != nil {
			onLookup(l[0], l[1])
		}
	}
	n := len(fs.updates)
	if fs.updates == nil {
		n = 1
	}
	for i := 0; i <= n; i++ {
		if fs.gate != nil && i == fs.gateAt {
			close(fs.reached)
			if fs.ignoreCtx {
				<-fs.gate
			} else {
				select {
				case <-fs.gate:
				case <-ctx.Done():
					reason := scan.ReasonScoring
					if errors.Is(ctx.Err(), context.DeadlineExceeded) {
						reason = scan.ReasonTimeout
					}
					return &scan.ScanError{Reason: reason, Err: ctx.Err()}
				}
			}
		}
		if i == n {
			break
		}
		var u scan.Update
		if fs.updates == nil {
			fs.mu.Lock()
			fs.level, fs.scored = fs.f.levelOf(fs.sys), len(fs.names)
			fs.mu.Unlock()
			c := fs.Snapshot()
			u = scan.Update{Rows: c.Rows, Result: c.Result, Scored: c.Scored, Total: c.Total}
		} else {
			u = fs.updates[i]
			fs.mu.Lock()
			fs.level, fs.scored = u.Result.Verdict.Level, u.Scored
			fs.mu.Unlock()
		}
		if emit != nil {
			emit(u)
		}
	}
	return fs.runErr
}

func (fs *fakeStream) Refresh(_ context.Context, chars, corps, allies []int64, all bool) (scan.Update, bool, error) {
	f := fs.f
	f.checkUnlocked("Refresh")
	lvl := f.levelOf(fs.sys)
	fs.mu.Lock()
	fs.inRefresh++
	if fs.inRefresh > 1 {
		f.mu.Lock()
		f.overlap = true
		f.mu.Unlock()
	}
	fs.mu.Unlock()
	f.mu.Lock()
	f.refreshes++
	f.refreshCalls = append(f.refreshCalls, refreshCall{chars, corps, allies, all})
	rows := f.refreshRows
	f.refreshRows = nil
	hold, held := f.refreshHold, f.refreshHeld
	f.refreshHold = nil
	f.mu.Unlock()
	if hold != nil {
		close(held)
		<-hold
	}
	fs.mu.Lock()
	changed := lvl != fs.level || len(rows) > 0
	fs.level = lvl
	fs.inRefresh--
	fs.mu.Unlock()
	c := fs.Snapshot()
	return scan.Update{Rows: rows, Result: c.Result, Scored: c.Scored, Total: c.Total}, changed, nil
}

func (fs *fakeStream) AddSeen(_ context.Context, chars []store.Character) (scan.Update, bool, error) {
	fs.f.checkUnlocked("AddSeen")
	fs.f.mu.Lock()
	err := fs.f.seenErr
	fs.f.seenErr = nil
	fs.f.mu.Unlock()
	if err != nil {
		return scan.Update{}, false, err
	}
	fs.mu.Lock()
	var u scan.Update
	for _, c := range chars {
		if slices.Contains(fs.names, c.Name) {
			continue
		}
		fs.names = append(slices.Clone(fs.names), c.Name)
		fs.scored++
		u.Rows = append(u.Rows, scan.Row{Key: strings.ToLower(c.Name), PilotScore: threat.PilotScore{CharacterID: c.ID, Name: c.Name, Resolved: true}})
	}
	fs.mu.Unlock()
	c := fs.Snapshot()
	u.Result, u.Scored, u.Total = c.Result, c.Scored, c.Total
	return u, len(u.Rows) > 0, nil
}

func (fs *fakeStream) Snapshot() scan.Card {
	fs.f.checkUnlocked("Snapshot")
	if fs.onSnapshot != nil {
		fs.onSnapshot()
	}
	fs.mu.Lock()
	lvl, scored := fs.level, fs.scored
	fs.mu.Unlock()
	if b := fs.base; b != nil && scored < len(fs.names) && threat.Rank(b.Result.Verdict.Level) > threat.Rank(lvl) {
		lvl = b.Result.Verdict.Level
	}
	c := scan.Card{SystemID: fs.sys, Scored: scored, Total: len(fs.names), Scanning: scored < len(fs.names)}
	c.Result.Verdict.Level = lvl
	if scored > 0 {
		for _, n := range fs.names {
			if id, ok := pilotIDs[strings.ToLower(n)]; ok {
				c.Watch.Characters = append(c.Watch.Characters, id)
				c.Rows = append(c.Rows, scan.Row{Key: strings.ToLower(n), PilotScore: threat.PilotScore{CharacterID: id, Name: n, Resolved: true}})
			}
		}
		c.Watch.Corporations = []int64{5000}
	}
	c.Hash = strings.Join(fs.names, ",") + "|" + string(lvl) + "|" + fs.set.SpaceFilter
	return c
}

func (fs *fakeStream) Watch() scan.Watch {
	fs.f.checkUnlocked("Watch")
	return fs.Snapshot().Watch
}

func newTestHub(t *testing.T) (*Hub, *fakeScorer, *fakeClock) {
	t.Helper()
	src := newFakeScorer()
	fc := newFakeClock()
	h := NewHub(src, 2*time.Second, 15*time.Minute, fc.clock())
	src.hub = h
	t.Cleanup(func() {
		src.mu.Lock()
		defer src.mu.Unlock()
		if len(src.underLock) > 0 {
			t.Errorf("called with the hub's mutex held: %v", src.underLock)
		}
	})
	t.Cleanup(h.Close)
	fc.blockUntil(t, 1) // the expiry loop
	return h, src, fc
}

func viewer(user string) Viewer { return Viewer{UserID: user, Settings: threat.DefaultSettings()} }

func scanOf(session string, sys int32, at time.Time, names ...string) store.Scan {
	return store.Scan{SessionID: session, SubmittedBy: "u", SystemID: sys, PilotNames: names, Source: "paste", CreatedAt: at}
}

// next returns the next event that is not scan progress, a card start or a
// batch of rows (a new scan sends those before its card_done; see nextAny).
func next(t *testing.T, s *Subscription) Event {
	t.Helper()
	for {
		ev := nextAny(t, s)
		switch ev.Type {
		case EventScanProgress, EventCardStart, EventCardRows:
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

// waitRefreshes waits until the scorer's streams have been refreshed n times.
func waitRefreshes(t *testing.T, src *fakeScorer, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for src.refreshCount() < n {
		if time.Now().After(deadline) {
			t.Fatalf("refreshes = %d, want %d", src.refreshCount(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

// isDone reports whether ev is a scan's finished card (card_done) or a
// snapshot (card).
func isDone(ev Event) bool { return ev.Type == EventCardDone || ev.Type == EventCard }

func TestPublishScanReachesAllSubscribers(t *testing.T) {
	h, _, _ := newTestHub(t)
	a := h.Subscribe("S", viewer("ua"), nil)
	b := h.Subscribe("S", viewer("ub"), nil)
	other := h.Subscribe("T", viewer("uc"), nil)

	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	for _, s := range []*Subscription{a, b} {
		ev := next(t, s)
		if ev.Type != EventCardDone || ev.SystemID != sysTama || ev.Card == nil || ev.Card.SystemID != sysTama {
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

// A store scan the hub lacks (after a restart) starts a view, streamed to
// the page like a new scan.
func TestSubscribeScoresInitialScans(t *testing.T) {
	h, _, _ := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), []store.Scan{
		scanOf("S", sysTama, t0, "Bob"),
		scanOf("S", sysJita, t0.Add(-20*time.Minute), "Alice"), // already faded
	})
	if ev := nextAny(t, s); ev.Type != EventCardStart || ev.SystemID != sysTama || ev.Scan == nil {
		t.Fatalf("event = %+v, want card_start", ev)
	}
	if ev := next(t, s); ev.Type != EventCardDone || ev.SystemID != sysTama || ev.Card.Hash == "" {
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
	if ev.Type != EventCardDone || ev.Card.Result.Verdict.Level != threat.VerdictCaution {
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

	src.setLevel(sysTama, threat.VerdictDanger)
	h.KillCommitted(killBy(42, 6000, 7000))
	h.CharactersEnriched([]int64{42})
	fc.Advance(5 * time.Second)
	none(t, s)
	if n := src.refreshCount(); n != 0 {
		t.Fatalf("re-scored an unwatched card %d times", n)
	}
}

func TestDebounceOnePerWindow(t *testing.T) {
	h, src, fc := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	next(t, s)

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
	if got := src.refreshCount(); got != 1 {
		t.Fatalf("re-scores = %d, want 1", got)
	}

	// A kill after the window opens a new one.
	src.setLevel(sysTama, threat.VerdictCaution)
	h.KillCommitted(killBy(1, 0, 0))
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	next(t, s)
	if got := src.refreshCount(); got != 2 {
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

func TestNoEventWhenNothingChanged(t *testing.T) {
	h, src, fc := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	next(t, s)

	h.KillCommitted(killBy(1, 0, 0))
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	waitRefreshes(t, src, 1)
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
	h.KillCommitted(killBy(1, 0, 0))
	fc.Advance(2 * time.Second)
	none(t, s)
	if src.refreshCount() != 0 {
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
	if ev := next(t, b); ev.Type != EventCardDone {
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
		// Read fast's events right away (not from a goroutine the scheduler may
		// leave behind), so only slow ever fills its buffer.
		if ev := next(t, fast); ev.Type != EventCardDone {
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
	src := newFakeScorer()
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

// viewOf returns the session's view of the system for the default settings.
func viewOf(h *Hub, session string, sys int32) *view {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.cards[cardKey{session, sys}]
	if e == nil {
		return nil
	}
	return e.views[threat.DefaultSettings()]
}

// waitStale waits until a re-score is queued on the view.
func waitStale(t *testing.T, h *Hub, session string, sys int32) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		v := viewOf(h, session, sys)
		h.mu.Lock()
		stale := v != nil && v.stale
		h.mu.Unlock()
		if stale {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no re-score was queued")
		}
		time.Sleep(time.Millisecond)
	}
}

// A kill while a view is being re-scored queues one more re-score after it;
// re-scores of one view never overlap, so an older one cannot land last.
func TestRescoresOfAViewNeverOverlap(t *testing.T) {
	h, src, fc := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	next(t, s)

	// Re-score A reads caution, then stalls.
	src.setLevel(sysTama, threat.VerdictCaution)
	src.holdRefresh()
	src.mu.Lock()
	hold, held := src.refreshHold, src.refreshHeld
	src.mu.Unlock()
	h.KillCommitted(killBy(1, 0, 0))
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	<-held

	// Another kill: its re-score waits for A.
	src.setLevel(sysTama, threat.VerdictDanger)
	h.KillCommitted(killBy(1, 0, 0))
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	waitStale(t, h, "S", sysTama)
	none(t, s)

	close(hold)
	if ev := next(t, s); ev.Card.Result.Verdict.Level != threat.VerdictCaution {
		t.Fatalf("first re-score = %+v", ev)
	}
	if ev := next(t, s); ev.Card.Result.Verdict.Level != threat.VerdictDanger {
		t.Fatalf("second re-score = %+v", ev)
	}
	none(t, s)
	src.mu.Lock()
	defer src.mu.Unlock()
	if src.overlap || src.refreshes != 2 {
		t.Fatalf("overlap %v refreshes %d, want no overlap and 2", src.overlap, src.refreshes)
	}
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
	if len(got) != 0 || src.runCount() != 1 {
		t.Fatalf("extra hook calls or scorings: %d, %d", len(got), src.runCount())
	}
}

func progressOf(t *testing.T, ev Event) string {
	t.Helper()
	if ev.Type != EventScanProgress {
		t.Fatalf("event = %+v, want scan_progress", ev)
	}
	return fmt.Sprintf("%d %s %d/%d", ev.SystemID, ev.Stage, ev.Done, ev.Total)
}

// updateAt is a scripted batch: scored of total names, verdict lvl.
func updateAt(lvl threat.VerdictLevel, scored, total int, rows ...string) scan.Update {
	u := scan.Update{Scored: scored, Total: total}
	u.Result.Verdict.Level = lvl
	for _, n := range rows {
		u.Rows = append(u.Rows, scan.Row{Key: strings.ToLower(n), PilotScore: threat.PilotScore{Name: n}})
	}
	return u
}

func TestPublishSendsStartRowsDone(t *testing.T) {
	h, src, _ := newTestHub(t)
	src.script = func(fs *fakeStream) {
		fs.updates = []scan.Update{
			updateAt(threat.VerdictQuiet, 1, 2, "Bob"),
			updateAt(threat.VerdictCaution, 2, 2, "Alice"),
		}
	}
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Alice", "bob"))

	start := nextAny(t, s)
	if start.Type != EventCardStart || start.Card == nil || start.Scan == nil || start.Total != 2 ||
		start.Card.Total != 2 || !start.Card.Scanning || start.Raised {
		t.Fatalf("start = %+v", start)
	}
	if got := progressOf(t, nextAny(t, s)); got != fmt.Sprintf("%d names 0/2", sysTama) {
		t.Fatalf("progress = %s", got)
	}
	for i, want := range []string{"bob", "alice"} {
		ev := nextAny(t, s)
		if ev.Type != EventCardRows || len(ev.Rows) != 1 || ev.Rows[0].Key != want || ev.Result == nil ||
			ev.Scored != i+1 || ev.Total != 2 || ev.Raised {
			t.Fatalf("rows %d = %+v", i, ev)
		}
	}
	done := nextAny(t, s)
	if done.Type != EventCardDone || done.Result == nil || done.Result.Verdict.Level != threat.VerdictCaution ||
		done.Card == nil || done.Card.Hash == "" || len(done.Card.Rows) != 0 || done.Raised {
		t.Fatalf("done = %+v", done)
	}
	none(t, s)
}

func TestProgressThrottledKeepsLastOfStage(t *testing.T) {
	h, src, _ := newTestHub(t)
	src.lookups = [][2]int{{500, 1500}, {1000, 1500}, {1500, 1500}}
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	var got []string
	for {
		ev := nextAny(t, s)
		if ev.Type == EventCardDone {
			break
		}
		if ev.Type == EventScanProgress {
			got = append(got, progressOf(t, ev))
		}
	}
	// The clock never moved: 500 and 1000 fall inside 250 ms of the first
	// report and are dropped; the stage's last report is not.
	want := fmt.Sprintf("[%[1]d names 0/1 %[1]d names 1500/1500]", sysTama)
	if fmt.Sprint(got) != want {
		t.Fatalf("progress %v, want %s", got, want)
	}
}

// A scan raises once per level it climbs to, and never on a system's first
// finished card.
func TestRaisedOncePerLevel(t *testing.T) {
	h, src, _ := newTestHub(t)
	src.script = func(fs *fakeStream) {
		if len(fs.names) == 1 { // the first scan: its first card is never raised
			fs.updates = []scan.Update{updateAt(threat.VerdictQuiet, 0, 1), updateAt(threat.VerdictCaution, 1, 1, "Bob")}
			return
		}
		fs.updates = []scan.Update{
			updateAt(threat.VerdictQuiet, 1, 3, "Bob"),
			updateAt(threat.VerdictDanger, 2, 3, "Alice"),
			updateAt(threat.VerdictDanger, 3, 3, "Carol"),
		}
	}
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	var raised []bool
	for {
		ev := nextAny(t, s)
		if ev.Type == EventCardRows || ev.Type == EventCardDone {
			raised = append(raised, ev.Raised)
		}
		if ev.Type == EventCardDone {
			break
		}
	}
	if fmt.Sprint(raised) != "[false false false]" {
		t.Fatalf("first scan raised %v", raised)
	}
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0.Add(time.Minute), "Bob", "Alice", "Carol"))
	raised = nil
	for {
		ev := nextAny(t, s)
		if ev.Type == EventCardRows || ev.Type == EventCardDone {
			raised = append(raised, ev.Raised)
		}
		if ev.Type == EventCardDone {
			break
		}
	}
	// Rows quiet, danger, danger, then the danger card_done.
	if fmt.Sprint(raised) != "[false true false false]" {
		t.Fatalf("raised %v, want only the first danger", raised)
	}
}

func TestRescanPassesBase(t *testing.T) {
	h, src, _ := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	first := next(t, s)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0.Add(time.Minute), "Bob", "Alice"))
	next(t, s)
	src.mu.Lock()
	defer src.mu.Unlock()
	if len(src.bases) != 2 || src.bases[0] != nil {
		t.Fatalf("bases = %v, want nil then the first card", src.bases)
	}
	if b := src.bases[1]; b == nil || b.Hash != first.Card.Hash || len(b.Rows) != 1 || b.Rows[0].Key != "bob" {
		t.Fatalf("second scan's base = %+v, want the first card %q", b, first.Card.Hash)
	}
}

func TestScanFailedEvent(t *testing.T) {
	h, src, _ := newTestHub(t)
	src.script = func(fs *fakeStream) {
		fs.updates = []scan.Update{updateAt(threat.VerdictQuiet, 1, 2, "Bob")}
		fs.runErr = &scan.ScanError{Reason: scan.ReasonLookup, Err: errors.New("esi down")}
	}
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Alice"))
	var types []string
	for {
		ev := nextAny(t, s)
		types = append(types, ev.Type)
		if ev.Type == EventScanFailed {
			if ev.Reason != scan.ReasonLookup || ev.SystemID != sysTama {
				t.Fatalf("failed = %+v", ev)
			}
			break
		}
	}
	if want := "[card_start scan_progress card_rows scan_failed]"; fmt.Sprint(types) != want {
		t.Fatalf("events %v, want %s", types, want)
	}
	none(t, s)
}

// A publish that runs out of time fails with the timeout reason.
func TestPublishTimeoutFails(t *testing.T) {
	h, src, _ := newTestHub(t)
	src.script = func(fs *fakeStream) {
		fs.gate, fs.reached = make(chan struct{}), make(chan struct{})
	}
	s := h.Subscribe("S", viewer("ua"), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	h.PublishScan(ctx, scanOf("S", sysTama, t0, "Bob"))
	if ev := next(t, s); ev.Type != EventScanFailed || ev.Reason != scan.ReasonTimeout {
		t.Fatalf("event = %+v, want scan_failed %q", ev, scan.ReasonTimeout)
	}
}

// gateFirst makes the stream of the scan whose first name is first stop
// before its update at, until the returned channel closes.
func gateFirst(src *fakeScorer, first string, at int, ignoreCtx bool) (gate, reached chan struct{}) {
	gate, reached = make(chan struct{}), make(chan struct{})
	src.script = func(fs *fakeStream) {
		if fs.names[0] != first {
			return
		}
		fs.updates = []scan.Update{updateAt(threat.VerdictQuiet, 1, 2, fs.names[0]), updateAt(threat.VerdictDanger, 2, 2, fs.names[1])}
		fs.gate, fs.reached, fs.gateAt, fs.ignoreCtx = gate, reached, at, ignoreCtx
	}
	return gate, reached
}

// A newer scan of the system stops the older one's events at once, even if
// its stream carries on.
func TestNewScanStopsOldStream(t *testing.T) {
	h, src, _ := newTestHub(t)
	gate, reached := gateFirst(src, "Bob", 1, true)
	s := h.Subscribe("S", viewer("ua"), nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Zed"))
	}()
	<-reached
	for _, want := range []string{EventCardStart, EventScanProgress, EventCardRows} {
		if ev := nextAny(t, s); ev.Type != want {
			t.Fatalf("event = %+v, want %s", ev, want)
		}
	}

	h.PublishScan(context.Background(), scanOf("S", sysTama, t0.Add(time.Minute), "Alice"))
	var types []string
	for {
		ev := nextAny(t, s)
		types = append(types, ev.Type)
		if ev.Scan != nil && ev.Scan.PilotNames[0] != "Alice" {
			t.Fatalf("event of the old scan: %+v", ev)
		}
		if ev.Type == EventCardDone {
			break
		}
	}
	if want := "[card_start scan_progress card_rows card_done]"; fmt.Sprint(types) != want {
		t.Fatalf("new scan's events %v, want %s", types, want)
	}
	close(gate) // the old stream emits its last batch and finishes
	<-done
	none(t, s)
}

// A stream the hub stopped (a newer scan replaced it) never says it failed.
func TestStoppedStreamSendsNoScanFailed(t *testing.T) {
	h, src, _ := newTestHub(t)
	_, reached := gateFirst(src, "Bob", 1, false)
	s := h.Subscribe("S", viewer("ua"), nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Zed"))
	}()
	<-reached
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0.Add(time.Minute), "Alice"))
	<-done // the old stream saw its context cancelled
	for {
		ev := nextAny(t, s)
		if ev.Type == EventScanFailed {
			t.Fatalf("stopped stream failed: %+v", ev)
		}
		if ev.Type == EventCardDone && ev.Scan.PilotNames[0] == "Alice" {
			break
		}
	}
	none(t, s)
}

// Closing the hub stops a background publish that is still scoring.
func TestCloseCancelsPublish(t *testing.T) {
	h, src, _ := newTestHub(t)
	_, reached := gateFirst(src, "Bob", 0, false)
	h.Subscribe("S", viewer("ua"), nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Zed"))
	}()
	<-reached
	h.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("publish kept scoring after the hub closed")
	}
}

// A re-score asked for while a new scan is still streaming runs once the
// stream has finished, never during it.
func TestRescoreDuringScanRunsAfterIt(t *testing.T) {
	h, src, fc := newTestHub(t)
	gate, reached := gateFirst(src, "Bob", 2, false)
	s := h.Subscribe("S", viewer("ua"), nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Alice"))
	}()
	<-reached
	src.setLevel(sysTama, threat.VerdictCaution)
	h.RescoreAll() // a kill only matches the IDs of a finished card
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	waitStale(t, h, "S", sysTama)
	if n := src.refreshCount(); n != 0 {
		t.Fatalf("refreshed %d times while the stream ran", n)
	}
	close(gate)
	<-done
	if ev := next(t, s); ev.Type != EventCardDone || ev.Card.Result.Verdict.Level != threat.VerdictDanger {
		t.Fatalf("scan's card_done = %+v", ev)
	}
	if ev := next(t, s); ev.Type != EventCardDone || ev.Card.Result.Verdict.Level != threat.VerdictCaution {
		t.Fatalf("re-score = %+v", ev)
	}
}

// A Jita-sized scan sends one event per batch and stays far under a page's
// buffer.
func TestBigScanEventCount(t *testing.T) {
	h, src, _ := newTestHub(t)
	const total, batches = 1738, 18
	names := make([]string, total)
	for i := range names {
		names[i] = fmt.Sprintf("Capsuleer %d", i)
	}
	src.lookups = [][2]int{{250, 1738}, {500, 1738}, {750, 1738}, {1000, 1738}, {1250, 1738}, {1500, 1738}, {1738, 1738}}
	src.script = func(fs *fakeStream) {
		for b := range batches {
			from, to := b*total/batches, (b+1)*total/batches
			fs.updates = append(fs.updates, updateAt(threat.VerdictQuiet, to, total, names[from:to]...))
		}
	}
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysJita, t0, names...))
	n := 0
	for {
		ev := nextAny(t, s)
		n++
		if ev.Type == EventCardDone {
			break
		}
	}
	if n > 30 {
		t.Fatalf("%d events for %d names, want at most 30", n, total)
	}
	if !h.HasUserPage("S", "ua") {
		t.Fatal("the page was dropped")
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
	if ev := next(t, s); !isDone(ev) || ev.Card.Result.Verdict.Level != threat.VerdictCaution {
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
	if ev := next(t, b); ev.Type != EventCardDone {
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

// Views for different settings stream side by side: each page gets rows
// before either view has finished.
func TestViewsOfTwoSettingsStreamSideBySide(t *testing.T) {
	h, src, _ := newTestHub(t)
	gate := make(chan struct{})
	reached := make(chan chan struct{}, 2)
	src.script = func(fs *fakeStream) {
		fs.updates = []scan.Update{updateAt(threat.VerdictQuiet, 1, 2, "Bob"), updateAt(threat.VerdictQuiet, 2, 2, "Alice")}
		fs.gate, fs.gateAt, fs.reached = gate, 1, make(chan struct{})
		reached <- fs.reached
	}
	hs := threat.DefaultSettings()
	hs.SpaceFilter = "highsec"
	a := h.Subscribe("S", viewer("ua"), nil)
	b := h.Subscribe("S", Viewer{UserID: "ub", Settings: hs}, nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Alice"))
	}()
	for range 2 {
		select {
		case r := <-reached:
			select {
			case <-r:
			case <-time.After(2 * time.Second):
				t.Fatal("a view did not start before the other finished")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("only one view was started")
		}
	}
	for _, s := range []*Subscription{a, b} {
		for {
			ev := nextAny(t, s)
			if ev.Type == EventCardDone {
				t.Fatalf("card_done before the gate opened: %+v", ev)
			}
			if ev.Type == EventCardRows {
				break
			}
		}
	}
	close(gate)
	<-done
	for _, s := range []*Subscription{a, b} {
		if ev := next(t, s); ev.Type != EventCardDone {
			t.Fatalf("event = %+v, want card_done", ev)
		}
	}
}

// A failed scan still watches the capsuleers it scored: a kill by one of
// them re-scores what the card has.
func TestFailedScanKeepsWatchAndRescores(t *testing.T) {
	h, src, fc := newTestHub(t)
	src.script = func(fs *fakeStream) {
		fs.updates = []scan.Update{updateAt(threat.VerdictQuiet, 1, 2, "Bob")}
		fs.runErr = &scan.ScanError{Reason: scan.ReasonLookup}
	}
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Alice"))
	if ev := next(t, s); ev.Type != EventScanFailed {
		t.Fatalf("event = %+v, want scan_failed", ev)
	}
	src.setLevel(sysTama, threat.VerdictDanger)
	h.KillCommitted(killBy(1, 0, 0)) // Bob, scored before the failure
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	// The card stays failed: changed rows, then scan_failed again, never a
	// card_done for a partial card.
	if ev := nextAny(t, s); ev.Type != EventCardRows || ev.Result.Verdict.Level != threat.VerdictDanger {
		t.Fatalf("re-score = %+v, want card_rows", ev)
	}
	if ev := nextAny(t, s); ev.Type != EventScanFailed || ev.Reason != scan.ReasonLookup {
		t.Fatalf("re-score = %+v, want scan_failed", ev)
	}
	none(t, s)
	h.mu.Lock()
	final := s.shown[sysTama].final
	h.mu.Unlock()
	if final {
		t.Fatal("a re-score of a failed card marked it final")
	}
}

// The hook gets a finished card when any view finished, even if the first
// one failed.
func TestOnCardBuiltPrefersFinishedView(t *testing.T) {
	h, src, _ := newTestHub(t)
	src.script = func(fs *fakeStream) {
		if fs.set.SpaceFilter != "highsec" {
			fs.updates = []scan.Update{updateAt(threat.VerdictQuiet, 0, 1)}
			fs.runErr = &scan.ScanError{Reason: scan.ReasonLookup}
		}
	}
	got := make(chan scan.Card, 2)
	h.SetOnCardBuilt(func(c scan.Card) { got <- c })
	hs := threat.DefaultSettings()
	hs.SpaceFilter = "highsec"
	h.Subscribe("S", viewer("ua"), nil)
	h.Subscribe("S", Viewer{UserID: "ub", Settings: hs}, nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	select {
	case c := <-got:
		if c.Scanning || !strings.HasSuffix(c.Hash, "|highsec") {
			t.Fatalf("hook card = %+v, want the finished highsec card", c)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("hook did not fire")
	}
}

// typesUntil lists the types of the page's events up to and including the first
// of type last.
func typesUntil(t *testing.T, s *Subscription, last string) []string {
	t.Helper()
	var types []string
	for {
		ev := nextAny(t, s)
		types = append(types, ev.Type)
		if ev.Type == last {
			return types
		}
	}
}

// A page that connects when its settings' view is done gets the snapshot,
// with nothing scored again.
func TestSubscribeDoneViewGetsSnapshotWithoutScoring(t *testing.T) {
	h, src, _ := newTestHub(t)
	a := h.Subscribe("S", viewer("ua"), nil)
	sc := scanOf("S", sysTama, t0, "Bob")
	h.PublishScan(context.Background(), sc)
	done := next(t, a)
	streams, runs := src.streamCount(), src.runCount()

	b := h.Subscribe("S", viewer("ub"), []store.Scan{sc}) // the store has it too
	ev := nextAny(t, b)
	if ev.Type != EventCard || ev.Card == nil || ev.Card.Hash != done.Card.Hash || len(ev.Card.Rows) != 1 || ev.Scan == nil {
		t.Fatalf("event = %+v, want the card snapshot", ev)
	}
	none(t, b)
	if src.streamCount() != streams || src.runCount() != runs || src.refreshCount() != 0 {
		t.Fatalf("connecting scored: streams %d->%d runs %d->%d refreshes %d",
			streams, src.streamCount(), runs, src.runCount(), src.refreshCount())
	}
}

// A page that connects while its settings' view is still streaming gets
// card_start and every row so far in one card_rows, then the rest as it comes.
func TestSubscribeMidScanGetsSnapshot(t *testing.T) {
	h, src, _ := newTestHub(t)
	gate, reached := gateFirst(src, "Bob", 1, false)
	a := h.Subscribe("S", viewer("ua"), nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Zed"))
	}()
	<-reached
	for _, want := range []string{EventCardStart, EventScanProgress, EventCardRows} {
		if ev := nextAny(t, a); ev.Type != want {
			t.Fatalf("a's event = %+v, want %s", ev, want)
		}
	}

	b := h.Subscribe("S", viewer("ub"), nil)
	start := nextAny(t, b)
	if start.Type != EventCardStart || start.Card == nil || !start.Card.Scanning || start.Total != 2 || start.Scan == nil {
		t.Fatalf("start = %+v", start)
	}
	rows := nextAny(t, b)
	if rows.Type != EventCardRows || len(rows.Rows) != 1 || rows.Rows[0].Key != "bob" || rows.Scored != 1 || rows.Total != 2 || rows.Result == nil {
		t.Fatalf("rows so far = %+v", rows)
	}
	none(t, b)

	close(gate)
	<-done
	if got := fmt.Sprint(typesUntil(t, b, EventCardDone)); got != "[card_rows card_done]" {
		t.Fatalf("b's events after joining %s", got)
	}
	if got := fmt.Sprint(typesUntil(t, a, EventCardDone)); got != "[card_rows card_done]" {
		t.Fatalf("a's events %s", got)
	}
	none(t, a)
	none(t, b)
	if src.streamCount() != 1 {
		t.Fatalf("streams = %d, want 1", src.streamCount())
	}
}

// A page whose settings no view has starts one, streamed to it and to every
// page with those settings that connects meanwhile.
func TestSubscribeNewSettingsStartsView(t *testing.T) {
	h, src, _ := newTestHub(t)
	hs := threat.DefaultSettings()
	hs.SpaceFilter = "highsec"
	gate, reached := make(chan struct{}), make(chan struct{})
	src.script = func(fs *fakeStream) {
		if fs.set == hs {
			fs.updates = []scan.Update{updateAt(threat.VerdictQuiet, 1, 2, "Bob"), updateAt(threat.VerdictDanger, 2, 2, "Zed")}
			fs.gate, fs.reached, fs.gateAt = gate, reached, 1
		}
	}
	a := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Zed"))
	next(t, a)

	b := h.Subscribe("S", Viewer{UserID: "ub", Settings: hs}, nil)
	<-reached
	for _, want := range []string{EventCardStart, EventScanProgress, EventCardRows} {
		if ev := nextAny(t, b); ev.Type != want {
			t.Fatalf("b's event = %+v, want %s", ev, want)
		}
	}
	c := h.Subscribe("S", Viewer{UserID: "uc", Settings: hs}, nil)
	for _, want := range []string{EventCardStart, EventCardRows} {
		if ev := nextAny(t, c); ev.Type != want {
			t.Fatalf("c's event = %+v, want %s", ev, want)
		}
	}
	close(gate)
	for _, s := range []*Subscription{b, c} {
		ev := next(t, s)
		if ev.Type != EventCardDone || !strings.HasSuffix(ev.Card.Hash, "|highsec") || ev.Result.Verdict.Level != threat.VerdictDanger {
			t.Fatalf("event = %+v, want the highsec card_done", ev)
		}
		none(t, s)
	}
	none(t, a)
	if src.streamCount() != 2 {
		t.Fatalf("streams = %d, want 2 (one per settings)", src.streamCount())
	}
}

// A page that connects after its view failed gets the card so far, then
// scan_failed; nothing is scored again.
func TestSubscribeFailedViewGetsSnapshotThenFailed(t *testing.T) {
	h, src, _ := newTestHub(t)
	src.script = func(fs *fakeStream) {
		fs.updates = []scan.Update{updateAt(threat.VerdictQuiet, 1, 2, "Bob")}
		fs.runErr = &scan.ScanError{Reason: scan.ReasonLookup}
	}
	a := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Zed"))
	if ev := next(t, a); ev.Type != EventScanFailed {
		t.Fatalf("event = %+v", ev)
	}
	b := h.Subscribe("S", viewer("ub"), nil)
	if ev := nextAny(t, b); ev.Type != EventCard || ev.Card == nil || len(ev.Card.Rows) != 1 {
		t.Fatalf("event = %+v, want the card so far", ev)
	}
	if ev := nextAny(t, b); ev.Type != EventScanFailed || ev.Reason != scan.ReasonLookup {
		t.Fatalf("event = %+v, want scan_failed", ev)
	}
	none(t, b)
	none(t, a)
	if src.streamCount() != 1 || src.runCount() != 1 {
		t.Fatalf("streams %d runs %d, want 1 and 1", src.streamCount(), src.runCount())
	}
}

// A re-score passes the IDs that matched (gathered over its window) and sends
// only the rows that changed; with the verdict unchanged, no card_done.
func TestRescoreSendsOnlyChangedRows(t *testing.T) {
	h, src, fc := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Alice"))
	next(t, s)

	src.mu.Lock()
	src.refreshRows = []scan.Row{{Key: "alice", PilotScore: threat.PilotScore{CharacterID: 2, Name: "Alice", Resolved: true}}}
	src.mu.Unlock()
	h.KillCommitted(killBy(2, 777, 0)) // Alice; corp 777 is on no card
	h.KillCommitted(killBy(1, 5000, 0))
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	ev := nextAny(t, s)
	if ev.Type != EventCardRows || len(ev.Rows) != 1 || ev.Rows[0].Key != "alice" || ev.Result == nil {
		t.Fatalf("event = %+v, want card_rows with alice alone", ev)
	}
	none(t, s)
	if got := fmt.Sprint(src.calls()); got != "[chars [1 2] corps [5000] allies [] all false]" {
		t.Fatalf("refresh calls %s", got)
	}

	// RescoreAll reloads everything; a changed verdict finishes the card again.
	src.setLevel(sysTama, threat.VerdictDanger)
	h.RescoreAll()
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	if ev := nextAny(t, s); ev.Type != EventCardDone || ev.Result.Verdict.Level != threat.VerdictDanger {
		t.Fatalf("event = %+v, want card_done danger", ev)
	}
	none(t, s)
	if calls := src.calls(); len(calls) != 2 || !calls[1].all {
		t.Fatalf("refresh calls %v, want a second with all", calls)
	}
}

// A kill while the view is still streaming waits for the run, then refreshes
// it once with the matched IDs.
func TestRescoreWhileRunningWaits(t *testing.T) {
	h, src, fc := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Carol", "Bob"))
	next(t, s)

	gate, reached := gateFirst(src, "Bob", 2, false)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.PublishScan(context.Background(), scanOf("S", sysTama, t0.Add(time.Minute), "Bob", "Alice"))
	}()
	<-reached
	src.setLevel(sysTama, threat.VerdictCaution)
	h.KillCommitted(killBy(1, 0, 0)) // Bob, on the last card
	h.KillCommitted(killBy(3, 0, 0)) // Carol, in the same window
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	waitStale(t, h, "S", sysTama)
	if n := src.refreshCount(); n != 0 {
		t.Fatalf("refreshed %d times while the stream ran", n)
	}
	close(gate)
	<-done
	if ev := next(t, s); ev.Type != EventCardDone || ev.Result.Verdict.Level != threat.VerdictDanger {
		t.Fatalf("scan's card_done = %+v", ev)
	}
	if ev := next(t, s); ev.Type != EventCardDone || ev.Result.Verdict.Level != threat.VerdictCaution {
		t.Fatalf("re-score = %+v", ev)
	}
	none(t, s)
	if got := fmt.Sprint(src.calls()); got != "[chars [1 3] corps [] allies [] all false]" {
		t.Fatalf("refresh calls %s, want one with the matched IDs", got)
	}
}

// A re-score that changes nothing sends nothing, to any page.
func TestRescoreNothingChangedSendsNothing(t *testing.T) {
	h, src, fc := newTestHub(t)
	hs := threat.DefaultSettings()
	hs.SpaceFilter = "highsec"
	a := h.Subscribe("S", viewer("ua"), nil)
	b := h.Subscribe("S", Viewer{UserID: "ub", Settings: hs}, nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	next(t, a)
	next(t, b)

	h.KillCommitted(killBy(1, 0, 0))
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	waitRefreshes(t, src, 2)
	h.RescoreAll()
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	waitRefreshes(t, src, 4)
	none(t, a)
	none(t, b)
}

// aliceRow is a changed row a re-score reports for Alice.
func aliceRow(t *testing.T, src *fakeScorer) {
	t.Helper()
	src.mu.Lock()
	defer src.mu.Unlock()
	src.refreshRows = []scan.Row{{Key: "alice", PilotScore: threat.PilotScore{CharacterID: 2, Name: "Alice", Resolved: true}}}
}

// A kill while no page is open is not scored for nobody, but a page that
// connects later gets the snapshot, then the rows the kill changed.
func TestReconnectAfterKillWithNoPageRefreshes(t *testing.T) {
	h, src, fc := newTestHub(t)
	a := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Alice"))
	next(t, a)
	a.Close()

	aliceRow(t, src)
	h.KillCommitted(killBy(2, 0, 0))
	fc.Advance(5 * time.Second)
	if n := src.refreshCount(); n != 0 {
		t.Fatalf("re-scored %d times with no page open", n)
	}

	b := h.Subscribe("S", viewer("ub"), nil)
	if ev := nextAny(t, b); ev.Type != EventCard || ev.Card == nil {
		t.Fatalf("event = %+v, want the snapshot", ev)
	}
	ev := nextAny(t, b)
	if ev.Type != EventCardRows || len(ev.Rows) != 1 || ev.Rows[0].Key != "alice" {
		t.Fatalf("event = %+v, want card_rows with alice", ev)
	}
	none(t, b)
	if got := fmt.Sprint(src.calls()); got != "[chars [2] corps [] allies [] all false]" {
		t.Fatalf("refresh calls %s", got)
	}
}

// A re-score while only pages of other settings are open re-scores theirs at
// once; the view nobody has open is re-scored when a page of it connects.
func TestRescoreOfViewWithoutPageWaitsForAPage(t *testing.T) {
	h, src, fc := newTestHub(t)
	hs := threat.DefaultSettings()
	hs.SpaceFilter = "highsec"
	a := h.Subscribe("S", viewer("ua"), nil)
	b := h.Subscribe("S", Viewer{UserID: "ub", Settings: hs}, nil)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Alice"))
	next(t, a)
	next(t, b)
	a.Close()

	src.setLevel(sysTama, threat.VerdictCaution)
	h.KillCommitted(killBy(2, 0, 0))
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	if ev := next(t, b); ev.Type != EventCardDone || ev.Result.Verdict.Level != threat.VerdictCaution {
		t.Fatalf("b's re-score = %+v", ev)
	}
	none(t, b)
	if n := src.refreshCount(); n != 1 {
		t.Fatalf("refreshes = %d, want b's alone", n)
	}

	c := h.Subscribe("S", viewer("uc"), nil)
	if ev := nextAny(t, c); ev.Type != EventCard || ev.Card.Result.Verdict.Level != threat.VerdictQuiet {
		t.Fatalf("event = %+v, want the quiet snapshot", ev)
	}
	if ev := nextAny(t, c); ev.Type != EventCardDone || ev.Result.Verdict.Level != threat.VerdictCaution {
		t.Fatalf("event = %+v, want the caution re-score", ev)
	}
	none(t, c)
}

// A re-scan that starts while the previous scan is still running (or failed)
// starts from that scan's card so far, which is floored by its own base: the
// verdict never drops below the last finished one while the new scan runs.
func TestRescanWhileOldScanRunsTakesItsBase(t *testing.T) {
	h, src, _ := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	src.setLevel(sysTama, threat.VerdictDanger)
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob"))
	if ev := next(t, s); ev.Result.Verdict.Level != threat.VerdictDanger {
		t.Fatalf("first card = %+v", ev)
	}

	_, reached := gateFirst(src, "Alice", 0, false)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.PublishScan(context.Background(), scanOf("S", sysTama, t0.Add(time.Minute), "Alice", "Zed"))
	}()
	<-reached
	h.PublishScan(context.Background(), scanOf("S", sysTama, t0.Add(2*time.Minute), "Carol"))
	<-done
	src.mu.Lock()
	defer src.mu.Unlock()
	if len(src.bases) != 3 {
		t.Fatalf("bases = %v, want 3", src.bases)
	}
	if b := src.bases[2]; b == nil || b.Result.Verdict.Level != threat.VerdictDanger {
		t.Fatalf("third scan's base = %+v, want the running scan's danger card", b)
	}
}

// A page that connects while batches keep landing during its snapshot stops
// retaking it after a few tries and joins: it gets the batches from then on
// and the rows so far.
func TestSubscribeMidScanJoinsDespiteBusyStream(t *testing.T) {
	h, src, _ := newTestHub(t)
	gate, reached := gateFirst(src, "Bob", 1, false)
	var busy, snaps atomic.Int32
	k := cardKey{"S", sysTama}
	set := threat.DefaultSettings()
	script := src.script
	src.script = func(fs *fakeStream) {
		script(fs)
		fs.onSnapshot = func() {
			snaps.Add(1)
			if busy.Add(-1) < 0 {
				busy.Store(0)
				return
			}
			h.mu.Lock()
			e := h.cards[k]
			gen, v := e.gen, e.views[set]
			h.mu.Unlock()
			h.sendRows(k, gen, set, v, updateAt(threat.VerdictQuiet, 1, 2, "Bob"))
		}
	}
	h.Subscribe("S", viewer("ua"), nil) // the scan's page
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.PublishScan(context.Background(), scanOf("S", sysTama, t0, "Bob", "Zed"))
	}()
	<-reached
	busy.Store(10)
	snaps.Store(0)
	b := h.Subscribe("S", viewer("ub"), nil)
	if ev := nextAny(t, b); ev.Type != EventCardStart {
		t.Fatalf("event = %+v, want card_start", ev)
	}
	var bob bool
	for !bob {
		ev := nextAny(t, b)
		if ev.Type != EventCardRows {
			t.Fatalf("event = %+v, want card_rows", ev)
		}
		bob = len(ev.Rows) == 1 && ev.Rows[0].Key == "bob"
	}
	if n := snaps.Load(); n > 5 {
		t.Fatalf("took the snapshot %d times, want a few", n)
	}
	busy.Store(0)
	close(gate)
	<-done
	if ev := next(t, b); ev.Type != EventCardDone {
		t.Fatalf("event = %+v, want card_done", ev)
	}
}

func scanWithID(id int64, session string, sys int32, at time.Time, names ...string) store.Scan {
	sc := scanOf(session, sys, at, names...)
	sc.ID = id
	return sc
}

// Removing a system tells every page of its session, and its card leaves
// the index.
func TestRemoveSystemTellsPages(t *testing.T) {
	h, src, fc := newTestHub(t)
	a := h.Subscribe("S", viewer("ua"), nil)
	b := h.Subscribe("S", viewer("ub"), nil)
	other := h.Subscribe("T", viewer("uc"), nil)
	h.PublishScan(context.Background(), scanWithID(7, "S", sysTama, t0, "Bob"))
	h.PublishScan(context.Background(), scanWithID(8, "T", sysTama, t0, "Bob"))
	next(t, a)
	next(t, b)
	next(t, other)

	h.RemoveSystem("S", sysTama, 7)
	for _, s := range []*Subscription{a, b} {
		if ev := next(t, s); ev.Type != EventCardExpired || ev.SystemID != sysTama {
			t.Fatalf("event = %+v", ev)
		}
	}
	none(t, other)
	if h.HasCard("S", sysTama) || !h.HasCard("T", sysTama) {
		t.Fatal("wrong cards left")
	}
	// Only T's card is re-scored by a kill of its capsuleer.
	src.setLevel(sysTama, threat.VerdictCaution)
	h.KillCommitted(killBy(1, 0, 0))
	fc.blockUntil(t, 2)
	fc.Advance(2 * time.Second)
	if ev := next(t, other); ev.Type != EventCardDone {
		t.Fatalf("other session event = %+v", ev)
	}
	none(t, a)
	if src.refreshCount() != 1 {
		t.Fatalf("%d re-scores, want 1", src.refreshCount())
	}
}

// A scan at or below the removed ID never brings the system back: a page
// that read the store just before the delete, a seed, or a submit in flight.
// A newer scan does, as a fresh card.
func TestRemoveSystemIgnoresOlderScans(t *testing.T) {
	h, _, _ := newTestHub(t)
	old := scanWithID(7, "S", sysTama, t0, "Bob")
	h.PublishScan(context.Background(), old)
	h.RemoveSystem("S", sysTama, 7)

	s := h.Subscribe("S", viewer("ua"), []store.Scan{old})
	h.Seed(old)
	h.PublishScan(context.Background(), scanWithID(6, "S", sysTama, t0, "Bob"))
	none(t, s)
	if h.HasCard("S", sysTama) {
		t.Fatal("removed system came back")
	}

	h.PublishScan(context.Background(), scanWithID(9, "S", sysTama, t0.Add(time.Minute), "Alice"))
	ev := next(t, s)
	if ev.Type != EventCardDone || ev.Card == nil || ev.Card.Compared {
		t.Fatalf("event = %+v, want a fresh card", ev)
	}
}

// Removing a system mid-scan stops the scan: nothing more of it is sent.
func TestRemoveSystemStopsRunningScan(t *testing.T) {
	h, src, _ := newTestHub(t)
	gate, reached := gateFirst(src, "Bob", 1, true)
	s := h.Subscribe("S", viewer("ua"), nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.PublishScan(context.Background(), scanWithID(7, "S", sysTama, t0, "Bob", "Zed"))
	}()
	<-reached
	for _, want := range []string{EventCardStart, EventScanProgress, EventCardRows} {
		if ev := nextAny(t, s); ev.Type != want {
			t.Fatalf("event = %+v, want %s", ev, want)
		}
	}
	h.RemoveSystem("S", sysTama, 7)
	if ev := nextAny(t, s); ev.Type != EventCardExpired {
		t.Fatalf("event = %+v, want card_expired", ev)
	}
	close(gate)
	<-done
	none(t, s)
}

// The memory of a removal lasts one card TTL.
func TestRemovedMarkerForgottenAfterTTL(t *testing.T) {
	h, _, fc := newTestHub(t)
	h.RemoveSystem("S", sysTama, 7)
	fc.Advance(15 * time.Minute)
	fc.blockUntil(t, 1)
	h.mu.Lock()
	n := len(h.removed)
	h.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d removal markers left after a TTL", n)
	}
}

// A scan newer than the removal (a re-scan that reached the hub between the
// store delete and RemoveSystem) is kept: it is still in the store.
func TestRemoveSystemKeepsNewerScan(t *testing.T) {
	h, _, _ := newTestHub(t)
	s := h.Subscribe("S", viewer("ua"), nil)
	h.PublishScan(context.Background(), scanWithID(12, "S", sysTama, t0, "Bob"))
	next(t, s)
	h.RemoveSystem("S", sysTama, 10)
	none(t, s)
	if !h.HasCard("S", sysTama) {
		t.Fatal("newer scan was removed")
	}
}
