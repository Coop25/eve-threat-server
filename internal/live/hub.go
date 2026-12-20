// Package live keeps the in-memory index of the cards on screen, fans scans
// out to every open page of a session and re-scores cards when a pilot on
// them gets a new kill.
package live

import (
	"cmp"
	"context"
	"errors"
	"log"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/scan"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

const (
	// subscriptionBuffer is how many events a page may fall behind. A page
	// whose buffer is full is dropped (its channel closed) rather than
	// blocking the hub; EventSource reconnects and reloads its cards.
	subscriptionBuffer = 64
	// expiryInterval is how often faded cards are removed.
	expiryInterval = 30 * time.Second
	// scoreTimeout bounds a background re-score, and a page's own run of a
	// card no view had for its settings.
	scoreTimeout = 2 * time.Minute
	// progressInterval is the least time between a scan's progress events
	// (the name lookup); its last report, done == total, always goes out.
	progressInterval = 250 * time.Millisecond
	// snapshotTries is how often a page that connects mid-scan takes the
	// view's snapshot again because a batch landed meanwhile, before it joins
	// first and takes it after (see joinMidScanLocked).
	snapshotTries = 3
)

// Event types.
const (
	// EventCard is a whole card: the snapshot a page gets when it connects.
	EventCard = "card"
	// EventCardStart opens a new scan's card: Card is the header with the
	// scan difference and Total, Scan the scan.
	EventCardStart = "card_start"
	// EventCardRows is a batch: Rows new or changed since the last batch,
	// Result the verdict and groups so far, Scored of Total; Raised.
	EventCardRows = "card_rows"
	// EventCardDone finishes a card (or a re-score that changed it): Result,
	// and Card without rows (Unresolved, Watch, Hash); Raised.
	EventCardDone = "card_done"
	// EventScanFailed: the scan stopped (Reason); the card keeps its rows.
	EventScanFailed = "scan_failed"

	EventCardExpired    = "card_expired"
	EventSessionChanged = "session_changed"
	EventMembersChanged = "members_changed"
	EventScanProgress   = "scan_progress"
	// EventListsChanged: the viewer's blue or watch lists changed; the page
	// is closed and reconnects to be scored with the new lists.
	EventListsChanged = "lists_changed"
	// EventKillHere: somebody was killed in the system of a live card (Kill);
	// Quiet when only capsuleers blue to the viewer took part.
	EventKillHere = "kill_here"
)

// Scorer makes the streams that score cards; *scan.Service does, through
// an adapter (NewStream returns a *scan.Stream).
type Scorer interface {
	NewStream(names []string, systemID int32, set threat.Settings, base *scan.Card) CardStream
	// CachedIDs returns the character IDs the name cache knows, by
	// lower-cased name.
	CachedIDs(ctx context.Context, names []string) (map[string]int64, error)
	// KillHere describes a kill in a live card's system and returns its named
	// killers. It may look names up; names it cannot get stay empty.
	KillHere(ctx context.Context, km killmail.Killmail) (scan.KillHere, []store.Character)
}

// CardStream scores one scan for one settings; *scan.Stream satisfies it.
type CardStream interface {
	Header() scan.Card
	Run(ctx context.Context, emit func(scan.Update), onLookup func(done, total int)) error
	Refresh(ctx context.Context, chars, corps, allies []int64, all bool) (scan.Update, bool, error)
	// AddSeen puts capsuleers seen after the scan on the card; called like
	// Refresh, never at the same time.
	AddSeen(ctx context.Context, chars []store.Character) (scan.Update, bool, error)
	Snapshot() scan.Card
	Watch() scan.Watch
}

// Clock makes time and waiting injectable (same shape as ingest.Clock).
type Clock struct {
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error
}

// Viewer is one open page's user and scoring settings. Epoch is Hub.Epoch()
// read before the caller checked the user's access and current session:
// Subscribe refuses the page if the user's pages were closed since.
type Viewer struct {
	UserID   string
	Settings threat.Settings
	Epoch    uint64
}

// Event is pushed to a subscription; see the event types for what each
// carries. Scan is the scan the card was built from. Stage, Done and Total
// are set for "scan_progress" events (Total also counts a card's names).
type Event struct {
	Type     string         `json:"type"`
	SystemID int32          `json:"system_id"`
	Card     *scan.Card     `json:"card,omitempty"`
	Scan     *store.Scan    `json:"scan,omitempty"`
	Raised   bool           `json:"raised"` // the viewer's verdict level for this system went up
	Stage    string         `json:"stage,omitempty"`
	Done     int            `json:"done,omitempty"`
	Total    int            `json:"total,omitempty"`
	Rows     []scan.Row     `json:"rows,omitempty"`
	Result   *threat.Result `json:"result,omitempty"`
	Scored   int            `json:"scored,omitempty"`
	Reason   string         `json:"reason,omitempty"`
	Kill     *scan.KillHere `json:"kill,omitempty"`
	Quiet    bool           `json:"quiet,omitempty"`
}

// Subscription is one open page. Read Events until it is closed.
type Subscription struct {
	hub     *Hub
	session string
	viewer  Viewer
	ch      chan Event
	// Guarded by hub.mu.
	closed bool
	shown  map[int32]shown // what this page last got per system
}

type shown struct {
	gen uint64
	// done: the page has this generation's finished card (or its failure).
	done bool
	// level is the verdict "raised" compares against: the last finished
	// card's, or a higher one a scan already raised to; final is false until
	// the page got a finished card of the system.
	level threat.VerdictLevel
	final bool
}

// raise reports whether a verdict of level raises the page's card of the
// system and, if so, takes it as the level to compare against.
func (sh *shown) raise(level threat.VerdictLevel) bool {
	if !sh.final || threat.Rank(level) <= threat.Rank(sh.level) {
		return false
	}
	sh.level = level
	return true
}

// Events returns the event channel. It is closed when the subscription ends
// (Close, SessionChanged, CloseUser, a full buffer or hub shutdown).
func (s *Subscription) Events() <-chan Event { return s.ch }

// Close ends the subscription. It is safe to call more than once.
func (s *Subscription) Close() {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	s.hub.closeSubLocked(s)
}

type cardKey struct {
	session string
	system  int32
}

// entry is one live card: the latest scan for a (session, system), its
// scoring per viewer settings and the IDs on its most recent card.
type entry struct {
	scan    store.Scan
	gen     uint64 // changes whenever the scan is replaced
	chars   map[int64]struct{}
	corps   map[int64]struct{}
	allies  map[int64]struct{}
	pending bool    // a re-score is scheduled
	queued  rescore // what it reloads: the IDs matched over its window
	// ctx ends when the scan is replaced or expires (or the hub closes): it
	// stops the scan's streams.
	ctx    context.Context
	cancel context.CancelFunc
	views  map[threat.Settings]*view

	// The difference from the previous live scan of this system, stamped
	// on every card of this scan; ids maps lower-case names on the latest
	// scored card to character IDs, for the next scan's Left list.
	compared bool
	arrived  []string
	left     []scan.Departed
	ids      map[string]int64

	// base is the scan this one was compared with: the last scan of the
	// system whose final card reached a page. A scan replaced before that
	// happens hands its base on, so its arrivals are not lost.
	base      []string
	baseIDs   map[string]int64
	baseAt    time.Time
	hasBase   bool
	delivered bool // a final card of this scan was sent to a page

	// killsHere are the newest kills in the system, newest first (a new slice
	// per change: cards sent share it); seen are the killers they added to
	// the card, for views made later.
	killsHere []scan.KillHere
	seen      map[int64]store.Character
}

// newView makes a view of the entry whose run is about to start; the killers
// seen since the scan are added once it ends.
func (e *entry) newView() *view {
	v := &view{running: true}
	if len(e.seen) > 0 {
		v.stale = true
		v.queued.add(rescore{seen: e.seen})
	}
	return v
}

// view is a card scored for one settings: its stream and how far it got.
// Guarded by hub.mu; the stream's methods are never called with hub.mu held
// (they can take a while: a snapshot hashes every row).
//
// The view's pages are the session's pages with its settings whose shown
// card of the system is the view's generation: they got its card_start (or
// its snapshot) and get its batches, end and re-scores.
type view struct {
	stream  CardStream // nil until the run that made the view created it
	started bool       // card_start went out: pages that connect join mid-scan
	running bool       // Run or Refresh is in progress
	done    bool       // Run finished
	failed  bool       // Run failed (reason says why)
	reason  string
	// stale: a re-score was asked for while running (it runs after), or
	// while no page had the view (it runs when a page opens it).
	stale   bool
	queued  rescore         // what that re-score reloads
	waiters []*Subscription // pages to send card_start to once the stream exists
	// result is the verdict and groups pages last got, to tell whether a
	// re-score changed them.
	result threat.Result
	// version counts the batches and re-scores sent, so a snapshot taken
	// without the lock is known to be current.
	version uint64
	// base is the stream whose card the view's stream starts from, for a
	// newer scan made before the view's stream was.
	base CardStream
}

// rescore is what a re-score reloads: the matched characters, corporations
// and alliances, or everything (all); and the capsuleers it adds (seen).
type rescore struct {
	chars, corps, allies map[int64]struct{}
	all                  bool
	seen                 map[int64]store.Character
}

func (r *rescore) add(o rescore) {
	r.all = r.all || o.all
	addIDSet(&r.chars, o.chars)
	addIDSet(&r.corps, o.corps)
	addIDSet(&r.allies, o.allies)
	if len(o.seen) > 0 && r.seen == nil {
		r.seen = make(map[int64]store.Character, len(o.seen))
	}
	for id, c := range o.seen {
		r.seen[id] = c
	}
}

// run carries the re-score out on st: the new capsuleers first, then the
// reload. When the reload fails after capsuleers were added, their rows are
// still reported. r.seen is left set only when adding them failed.
func (r *rescore) run(ctx context.Context, st CardStream) (scan.Update, bool, error) {
	var added scan.Update
	grew := false
	if len(r.seen) > 0 {
		chars := make([]store.Character, 0, len(r.seen))
		for _, c := range r.seen {
			chars = append(chars, c)
		}
		slices.SortFunc(chars, func(a, b store.Character) int { return cmp.Compare(a.ID, b.ID) })
		var err error
		if added, grew, err = st.AddSeen(ctx, chars); err != nil {
			log.Printf("live: add killers to a card: %v", err)
			grew = false
		} else {
			r.seen = nil
		}
		if !r.all && len(r.chars)+len(r.corps)+len(r.allies) == 0 {
			return added, grew, err
		}
	}
	u, changed, err := st.Refresh(ctx, sortedIDs(r.chars), sortedIDs(r.corps), sortedIDs(r.allies), r.all)
	if !grew {
		return u, changed, err
	}
	if err != nil {
		log.Printf("live: re-score after adding killers: %v", err)
		return added, true, nil
	}
	if !changed {
		return added, true, nil
	}
	// The page merges rows by key, so the later ones win.
	u.Rows = slices.Concat(added.Rows, u.Rows)
	return u, true, nil
}

func addIDSet(dst *map[int64]struct{}, src map[int64]struct{}) {
	if len(src) == 0 {
		return
	}
	if *dst == nil {
		*dst = make(map[int64]struct{}, len(src))
	}
	for id := range src {
		(*dst)[id] = struct{}{}
	}
}

// sortedIDs lists a set of IDs in order.
func sortedIDs(m map[int64]struct{}) []int64 {
	out := make([]int64, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// sameScan reports whether a and b are the same stored scan.
func sameScan(a, b store.Scan) bool { return a.ID == b.ID && a.CreatedAt.Equal(b.CreatedAt) }

// stamp copies the entry's scan difference onto a card about to be sent.
func (e *entry) stamp(c *scan.Card) {
	c.Compared, c.Arrived, c.Left, c.KillsHere = e.compared, e.arrived, e.left, e.killsHere
}

// diffScans returns the names in next but not prev (as spelled in next) and
// those in prev but not next (with their IDs from ids), comparing case-
// insensitively and keeping each list in scan order without duplicates.
func diffScans(prev, next []string, ids map[string]int64) (arrived []string, left []scan.Departed) {
	inPrev := make(map[string]bool, len(prev))
	for _, n := range prev {
		inPrev[strings.ToLower(n)] = true
	}
	inNext := make(map[string]bool, len(next))
	for _, n := range next {
		k := strings.ToLower(n)
		if !inNext[k] && !inPrev[k] {
			arrived = append(arrived, n)
		}
		inNext[k] = true
	}
	seen := make(map[string]bool, len(prev))
	for _, n := range prev {
		k := strings.ToLower(n)
		if !inNext[k] && !seen[k] {
			left = append(left, scan.Departed{Name: n, CharacterID: ids[k]})
		}
		seen[k] = true
	}
	return arrived, left
}

func (e *entry) setWatch(w scan.Watch) {
	e.chars, e.corps, e.allies = idSet(w.Characters), idSet(w.Corporations), idSet(w.Alliances)
}

// addWatch adds the IDs on a card so far (a failed run's) to the watched
// ones and its capsuleers to ids.
func (e *entry) addWatch(c scan.Card) {
	for _, x := range []struct {
		ids []int64
		set *map[int64]struct{}
	}{{c.Watch.Characters, &e.chars}, {c.Watch.Corporations, &e.corps}, {c.Watch.Alliances, &e.allies}} {
		m := make(map[int64]struct{}, len(*x.set)+len(x.ids))
		for id := range *x.set {
			m[id] = struct{}{}
		}
		for id := range idSet(x.ids) {
			m[id] = struct{}{}
		}
		*x.set = m // a new map: the old one may be shared with the previous entry
	}
	ids := make(map[string]int64, len(e.ids)+len(c.Rows))
	for n, id := range e.ids {
		ids[n] = id
	}
	addIDs(ids, c.Rows)
	e.ids = ids
}

// addIDs maps the resolved rows' lower-cased names to their character IDs.
func addIDs(ids map[string]int64, rows []scan.Row) {
	for _, row := range rows {
		if row.Resolved && row.CharacterID != 0 {
			ids[strings.ToLower(row.Name)] = row.CharacterID
		}
	}
}

func idSet(ids []int64) map[int64]struct{} {
	m := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id != 0 {
			m[id] = struct{}{}
		}
	}
	return m
}

// matched returns the IDs among chars, corps and allies that the entry
// watches, and whether there were any.
func (e *entry) matched(chars, corps, allies []int64) (rescore, bool) {
	var r rescore
	found := false
	for _, x := range []struct {
		ids []int64
		set map[int64]struct{}
		dst *map[int64]struct{}
	}{{chars, e.chars, &r.chars}, {corps, e.corps, &r.corps}, {allies, e.allies, &r.allies}} {
		for _, id := range x.ids {
			if _, ok := x.set[id]; ok {
				addIDSet(x.dst, map[int64]struct{}{id: {}})
				found = true
			}
		}
	}
	return r, found
}

// Hub fans cards out to subscriptions and keeps them current. One mutex
// guards the index and subscriptions; scoring always runs without it and
// sends never block.
type Hub struct {
	src      Scorer
	debounce time.Duration
	ttl      time.Duration
	clock    Clock
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup

	mu      sync.Mutex
	stopped bool
	gen     uint64
	epoch   uint64            // bumped by SessionChanged and CloseUser
	changed map[string]uint64 // user -> epoch of their last close
	// allChanged is the epoch of the last close of every page (a server
	// list edit): pages that checked access before it are refused.
	allChanged uint64
	subs       map[string]map[*Subscription]struct{} // by session
	cards      map[cardKey]*entry
	// removed remembers, for one TTL, the systems an owner removed: a scan
	// of one at or below upTo is ignored, so it cannot come back.
	removed map[cardKey]removal

	onCardBuilt func(scan.Card) // see SetOnCardBuilt

	// announced are the kills announced as "kill_here", with their time: the
	// feed sends a kill again when its labels change.
	announced map[int64]time.Time
	naming    chan struct{} // one token per kill whose names are being looked up
	// killTimeout is killHereTimeout; tests shorten it.
	killTimeout time.Duration
}

// NewHub starts a hub. Re-scores of one card run at most once per debounce
// (trailing: the first matching kill schedules one at the window's end), and
// cards older than cardTTL since their scan expire. Call Close to stop it.
func NewHub(src Scorer, debounce, cardTTL time.Duration, clock Clock) *Hub {
	if clock.Now == nil {
		clock.Now = time.Now
	}
	if clock.Sleep == nil {
		clock.Sleep = sleep
	}
	ctx, cancel := context.WithCancel(context.Background())
	h := &Hub{
		src: src, debounce: debounce, ttl: cardTTL, clock: clock, ctx: ctx, cancel: cancel,
		subs: map[string]map[*Subscription]struct{}{}, cards: map[cardKey]*entry{},
		changed: map[string]uint64{}, removed: map[cardKey]removal{}, announced: map[int64]time.Time{},
		naming: make(chan struct{}, maxKillLookups), killTimeout: killHereTimeout,
	}
	h.wg.Add(1)
	go h.expireLoop()
	return h
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close closes every subscription and stops background work.
func (h *Hub) Close() {
	h.mu.Lock()
	h.stopped = true
	for _, set := range h.subs {
		for s := range set {
			h.closeSubLocked(s)
		}
	}
	h.mu.Unlock()
	h.cancel()
	h.wg.Wait()
}

// Subscribe opens a page on the session. initial are the latest scans per
// system (from the store); they are merged with newer scans already in the
// index (seeding the cards the hub lacks, e.g. after a restart). For each
// card the page gets the view for its settings: a finished view's snapshot
// as a "card" event; a view still streaming as "card_start" and one
// "card_rows" with every row so far, then the rest as it comes; a failed
// view's snapshot then "scan_failed". With no view for the settings one is
// started, streamed to every page with those settings.
func (h *Hub) Subscribe(sessionID string, v Viewer, initial []store.Scan) *Subscription {
	s := &Subscription{hub: h, session: sessionID, viewer: v, ch: make(chan Event, subscriptionBuffer), shown: map[int32]shown{}}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped || h.changed[v.UserID] > v.Epoch || h.allChanged > v.Epoch {
		// Shut down, or the user was moved or removed while the caller
		// was checking access: the page reconnects and checks again.
		s.closed = true
		close(s.ch)
		return s
	}
	set := h.subs[sessionID]
	if set == nil {
		set = map[*Subscription]struct{}{}
		h.subs[sessionID] = set
	}
	set[s] = struct{}{}

	now := h.clock.Now()
	latest := map[int32]store.Scan{}
	for _, sc := range initial {
		sc.SessionID = sessionID
		if h.removedLocked(sc) {
			continue
		}
		if cur, ok := latest[sc.SystemID]; !h.expired(sc, now) && (!ok || newer(sc, cur)) {
			latest[sc.SystemID] = sc
		}
	}
	for k, e := range h.cards {
		if k.session != sessionID || h.expired(e.scan, now) {
			continue
		}
		if cur, ok := latest[k.system]; !ok || !newer(cur, e.scan) {
			latest[k.system] = e.scan
		}
	}
	type job struct {
		gen uint64
		sc  store.Scan
	}
	jobs := make([]job, 0, len(latest))
	for sys, sc := range latest {
		k := cardKey{sessionID, sys}
		e := h.cards[k]
		if e == nil || newer(sc, e.scan) {
			e = h.putLocked(k, sc)
		}
		jobs = append(jobs, job{e.gen, e.scan})
	}
	if len(jobs) == 0 {
		return s
	}
	slices.SortFunc(jobs, func(a, b job) int {
		if newer(a.sc, b.sc) {
			return -1
		}
		return 1
	})
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		for _, j := range jobs {
			if !h.subscribeCard(s, cardKey{sessionID, j.sc.SystemID}, j.gen) {
				return
			}
		}
	}()
	return s
}

// subscribeCard gets a new page the card of generation gen from the view for
// its settings (see Subscribe). It returns false once the page is gone.
func (h *Hub) subscribeCard(s *Subscription, k cardKey, gen uint64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	set := s.viewer.Settings
	for try := 0; ; try++ {
		if s.closed {
			return false
		}
		if !h.live(k, gen) {
			return true // replaced or expired meanwhile
		}
		e := h.cards[k]
		v := e.views[set]
		switch {
		case v == nil:
			h.startViewLocked(s, k, e, set)
			return true
		case !v.started:
			v.waiters = append(v.waiters, s) // its stream is being made
			return true
		}
		if try >= snapshotTries && !v.done && !v.failed {
			if h.joinMidScanLocked(s, k, e, v) {
				return !s.closed
			}
			continue // the scan ended meanwhile: send its card whole
		}
		// The snapshot is taken without the lock; it is sent only if the
		// view sent nothing and did not end meanwhile (else it is taken again,
		// a few times: see joinMidScanLocked).
		st, ver, done, failed := v.stream, v.version, v.done, v.failed
		h.mu.Unlock()
		card := st.Snapshot()
		var header scan.Card
		if !done && !failed {
			header = st.Header()
		}
		h.mu.Lock()
		if s.closed || !h.live(k, gen) || e.views[set] != v || v.version != ver || v.done != done || v.failed != failed {
			continue
		}
		switch {
		case done, failed:
			h.sendSnapshotLocked(s, k, e, done, card)
			if failed {
				h.sendFailedLocked(s, k, gen, v.reason)
			}
			if v.stale && !v.running {
				// Re-scores asked for while no page had the view: the
				// page gets what they change after the snapshot.
				h.refreshQueuedLocked(k, gen, set, v)
			}
		default:
			// Mid-scan: the page joins the view's pages.
			h.sendStartLocked(s, k, e, header)
			h.sendRowsLocked(s, k, scan.Update{Rows: card.Rows, Result: card.Result, Scored: card.Scored, Total: card.Total})
		}
		return true
	}
}

// joinMidScanLocked joins s to v's pages while v is still streaming and
// batches keep landing while its snapshot is taken: card_start first, so the
// page misses no batch, then the snapshot's rows (taken after joining, so it
// has every row of the batches before; rows merge by key). It returns false
// when v's scan finished before the snapshot was sent: the page got the end
// without the rows so far. Called and returns with h.mu held; it releases it.
func (h *Hub) joinMidScanLocked(s *Subscription, k cardKey, e *entry, v *view) bool {
	st, gen := v.stream, e.gen
	h.mu.Unlock()
	header := st.Header()
	h.mu.Lock()
	if s.closed || !h.live(k, gen) || e.views[s.viewer.Settings] != v {
		return true
	}
	if v.done || v.failed {
		return false
	}
	h.sendStartLocked(s, k, e, header)
	h.mu.Unlock()
	card := st.Snapshot()
	h.mu.Lock()
	if s.closed || !h.live(k, gen) || e.views[s.viewer.Settings] != v {
		return true
	}
	if sh := s.shown[k.system]; sh.gen != gen || sh.done {
		return false
	}
	h.sendRowsLocked(s, k, scan.Update{Rows: card.Rows, Result: card.Result, Scored: card.Scored, Total: card.Total})
	return true
}

// startViewLocked starts a view of the card for set, which no view has, with
// s waiting for its card_start; it is streamed like a new scan's view.
func (h *Hub) startViewLocked(s *Subscription, k cardKey, e *entry, set threat.Settings) {
	v := e.newView()
	v.waiters = []*Subscription{s}
	e.views[set] = v
	gen, names, ectx := e.gen, e.scan.PilotNames, e.ctx
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		ctx, cancel := context.WithTimeout(ectx, scoreTimeout)
		defer cancel()
		h.openView(k, e, v, h.src.NewStream(names, k.system, set, nil))
		p := &progress{h: h, k: k, gen: gen, set: &set}
		p.report(scan.StageNames, 0, distinct(names))
		h.runView(ctx, k, gen, set, v, p)
	}()
}

// openView gives v its stream and sends card_start to the pages waiting for
// it, which become the view's pages.
func (h *Hub) openView(k cardKey, e *entry, v *view, st CardStream) {
	header := st.Header()
	h.mu.Lock()
	defer h.mu.Unlock()
	v.stream, v.base = st, nil
	if !h.live(k, e.gen) {
		return
	}
	v.started = true
	for _, s := range v.waiters {
		h.sendStartLocked(s, k, e, header)
	}
	v.waiters = nil
}

// sendStartLocked opens the card of e's scan on the page: header stamped
// with the scan difference, Total distinct names, Scanning.
func (h *Hub) sendStartLocked(s *Subscription, k cardKey, e *entry, header scan.Card) {
	card, scn := header, e.scan
	e.stamp(&card)
	total := distinct(scn.PilotNames)
	card.Scanning, card.Total = total > 0, total
	sh := s.shown[k.system]
	s.shown[k.system] = shown{gen: e.gen, level: sh.level, final: sh.final}
	h.sendLocked(s, Event{Type: EventCardStart, SystemID: k.system, Card: &card, Scan: &scn, Total: total})
}

// viewPagesLocked lists the session's pages with set whose card of the
// system is generation gen, finished (done) or still streaming.
func (h *Hub) viewPagesLocked(k cardKey, gen uint64, set threat.Settings, done bool) []*Subscription {
	var out []*Subscription
	for s := range h.subs[k.session] {
		if sh := s.shown[k.system]; s.viewer.Settings == set && sh.gen == gen && sh.done == done {
			out = append(out, s)
		}
	}
	return out
}

// HasCard reports whether the hub has a live card for the system in the
// session.
func (h *Hub) HasCard(sessionID string, systemID int32) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.cards[cardKey{sessionID, systemID}]
	return e != nil && !h.expired(e.scan, h.clock.Now())
}

// Seed gives the hub a system's last scan from the store when it has none
// (after a restart), so the next scan of the system is compared with it. It
// is not scored or sent; a page that opens scores it as usual.
func (h *Hub) Seed(sc store.Scan) {
	h.mu.Lock()
	defer h.mu.Unlock()
	k := cardKey{sc.SessionID, sc.SystemID}
	if h.stopped || h.cards[k] != nil || h.expired(sc, h.clock.Now()) || h.removedLocked(sc) {
		return
	}
	h.putLocked(k, sc)
}

// removal is a system an owner removed: the highest scan ID removed and when.
type removal struct {
	upTo int64
	at   time.Time
}

// removedLocked reports whether sc is a scan of a removed system that is not
// newer than the removal. Call with mu held.
func (h *Hub) removedLocked(sc store.Scan) bool {
	r, ok := h.removed[cardKey{sc.SessionID, sc.SystemID}]
	return ok && sc.ID <= r.upTo
}

// RemoveSystem takes the system off the session's board: its card leaves
// the index, its scan stops, the session's pages get "card_expired", and
// scans with an ID up to upTo (the highest the store removed) are ignored
// for one TTL, so a page that read the store just before cannot bring it
// back. A newer scan brings it back as a fresh card.
func (h *Hub) RemoveSystem(sessionID string, systemID int32, upTo int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped {
		return
	}
	k := cardKey{sessionID, systemID}
	if r, ok := h.removed[k]; !ok || upTo > r.upTo {
		h.removed[k] = removal{upTo: upTo, at: h.clock.Now()}
	}
	e := h.cards[k]
	if e == nil || e.scan.ID > upTo {
		// Nothing shown, or a scan newer than the removal (a re-scan that
		// came in meanwhile): it is still in the store, so it stays.
		return
	}
	delete(h.cards, k)
	e.cancel()
	for s := range h.subs[sessionID] {
		delete(s.shown, systemID)
		h.sendLocked(s, Event{Type: EventCardExpired, SystemID: systemID})
	}
}

// fillLeftIDs looks up, in the name cache, the IDs of capsuleers on the
// Left list that the base scan had none for (nobody saw it scored, or it was
// seeded from the store), so their zKillboard links work.
func (h *Hub) fillLeftIDs(ctx context.Context, k cardKey, gen uint64) {
	h.mu.Lock()
	e := h.cards[k]
	if e == nil || e.gen != gen {
		h.mu.Unlock()
		return
	}
	var missing []string
	for _, d := range e.left {
		if d.CharacterID == 0 {
			missing = append(missing, d.Name)
		}
	}
	h.mu.Unlock()
	if len(missing) == 0 {
		return
	}
	ids, err := h.src.CachedIDs(ctx, missing)
	if err != nil {
		log.Printf("live: left IDs (session %s, system %d): %v", k.session, k.system, err)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if e = h.cards[k]; e == nil || e.gen != gen {
		return
	}
	// A new slice: cards already sent share the old one.
	left := make([]scan.Departed, len(e.left))
	for i, d := range e.left {
		if d.CharacterID == 0 {
			d.CharacterID = ids[strings.ToLower(d.Name)]
		}
		left[i] = d
	}
	e.left = left
}

func newer(a, b store.Scan) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.After(b.CreatedAt)
	}
	return a.ID > b.ID
}

func (h *Hub) expired(sc store.Scan, now time.Time) bool { return now.Sub(sc.CreatedAt) >= h.ttl }

// putLocked replaces the (session, system) card with a new scan, stopping
// the old scan's streams.
func (h *Hub) putLocked(k cardKey, sc store.Scan) *entry {
	h.gen++
	ctx, cancel := context.WithCancel(h.ctx)
	e := &entry{scan: sc, gen: h.gen, ctx: ctx, cancel: cancel, views: map[threat.Settings]*view{}}
	if old := h.cards[k]; old != nil {
		old.cancel()
		// Keep the old IDs until the new card is scored.
		e.chars, e.corps, e.allies = old.chars, old.corps, old.allies
		e.killsHere = recentKills(old.killsHere, h.clock.Now())
		switch {
		case sameScan(old.scan, sc):
			// Put again (a page read it from the store before the submit
			// reached the hub): keep what was worked out for it.
			e.compared, e.arrived, e.left, e.ids = old.compared, old.arrived, old.left, old.ids
			e.killsHere, e.seen = old.killsHere, old.seen
			e.base, e.baseIDs, e.baseAt, e.hasBase, e.delivered = old.base, old.baseIDs, old.baseAt, old.hasBase, old.delivered
		case newer(sc, old.scan):
			// Compare with what pages last saw: the old scan if its card
			// went out, else whatever it was itself compared with.
			e.base, e.baseIDs, e.baseAt, e.hasBase = old.scan.PilotNames, old.ids, old.scan.CreatedAt, true
			if !old.delivered && old.hasBase {
				e.base, e.baseIDs, e.baseAt = old.base, old.baseIDs, old.baseAt
			}
			// Only while that scan was still live: a stale one would mark
			// everybody as new.
			if sc.CreatedAt.Sub(e.baseAt) < h.ttl {
				e.compared = true
				e.arrived, e.left = diffScans(e.base, sc.PilotNames, e.baseIDs)
			}
		}
	}
	h.cards[k] = e
	return e
}

func (h *Hub) subsLocked(session string) []*Subscription {
	out := make([]*Subscription, 0, len(h.subs[session]))
	for s := range h.subs[session] {
		out = append(out, s)
	}
	return out
}

// Streams is the number of open subscriptions (pages) across all sessions.
func (h *Hub) Streams() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, subs := range h.subs {
		n += len(subs)
	}
	return n
}

// Epoch returns the current close epoch; see Viewer.Epoch.
func (h *Hub) Epoch() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.epoch
}

// HasUserPage reports whether the user has a page open on the session.
func (h *Hub) HasUserPage(sessionID, userID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs[sessionID] {
		if s.viewer.UserID == userID {
			return true
		}
	}
	return false
}

// SetOnCardBuilt sets a callback run exactly once for each published scan,
// once its views' runs have ended (with no page, a view scored with default
// settings for the hook alone): with the first finished view's card or, when
// none finished (stopped or failed part-way), the first view's card so far.
// Never for re-scores or once per viewer. Call it before the hub is in use.
func (h *Hub) SetOnCardBuilt(f func(card scan.Card)) {
	h.mu.Lock()
	h.onCardBuilt = f
	h.mu.Unlock()
}

// PublishScan makes a new scan the session's card for its system, then
// streams it to each page on the session, scored for the page's settings
// (once per distinct settings): "card_start" and a "scan_progress" at once,
// a "card_rows" per scored batch and further progress while names are looked
// up, then "card_done" (or "scan_failed"). A newer scan of the same system
// stops the older one's events.
func (h *Hub) PublishScan(ctx context.Context, sc store.Scan) {
	h.BeginScan(sc)(ctx)
}

// BeginScan is PublishScan in two steps: it makes sc the session's card for
// its system and fixes the pages to send to now, and returns the scoring and
// delivery for the caller to run (for example in the background, after
// answering the request that submitted the scan).
func (h *Hub) BeginScan(sc store.Scan) (publish func(ctx context.Context)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped {
		return func(context.Context) {}
	}
	if h.removedLocked(sc) {
		return func(context.Context) {}
	}
	k := cardKey{sc.SessionID, sc.SystemID}
	old := h.cards[k]
	e := h.putLocked(k, sc)
	targets := h.subsLocked(sc.SessionID)
	cb := h.onCardBuilt
	var sets []threat.Settings
	for _, s := range targets {
		if !slices.Contains(sets, s.viewer.Settings) {
			sets = append(sets, s.viewer.Settings)
		}
	}
	if len(sets) == 0 && cb != nil {
		// No page: one view just for the hook, sent to nobody.
		sets = []threat.Settings{threat.DefaultSettings()}
	}
	// The streams are made by publish, without the lock. Until then the
	// views are running without a stream: the targets (and pages that
	// connect meanwhile) wait for card_start and re-scores queue behind them.
	views := make([]*view, len(sets))
	bases := make([]CardStream, len(sets))
	for i, set := range sets {
		if old != nil {
			// The old scan's card for set, finished or not (still running,
			// stopped just now or failed): its card so far is floored by its
			// own base, so the floor carries over. With no stream yet, the
			// old view's own base.
			if ov := old.views[set]; ov != nil {
				bases[i] = ov.base
				if ov.stream != nil {
					bases[i] = ov.stream
				}
			}
		}
		views[i] = e.newView()
		views[i].base = bases[i]
		for _, s := range targets {
			if s.viewer.Settings == set {
				views[i].waiters = append(views[i].waiters, s)
			}
		}
		e.views[set] = views[i]
	}
	return func(ctx context.Context) { h.publish(ctx, k, e, sets, views, bases, cb) }
}

// publish makes the views' streams (each starting from the matching base's
// card, when there is one), opens the card on the targets and runs the views
// side by side, then gives the hook a card.
func (h *Hub) publish(ctx context.Context, k cardKey, e *entry, sets []threat.Settings, views []*view, bases []CardStream, cb func(scan.Card)) {
	// A newer scan of the system, its expiry or closing the hub stops it.
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(e.ctx, cancel)
	defer stop()
	defer cancel()
	gen, sc := e.gen, e.scan
	h.fillLeftIDs(ctx, k, gen)
	if len(views) == 0 {
		return
	}
	for i, set := range sets {
		var base *scan.Card
		if bases[i] != nil {
			c := bases[i].Snapshot()
			base = &c
		}
		h.openView(k, e, views[i], h.src.NewStream(sc.PilotNames, sc.SystemID, set, base))
	}
	p := &progress{h: h, k: k, gen: gen}
	p.report(scan.StageNames, 0, distinct(sc.PilotNames))
	// Every view looks up the same names: the first one reports progress.
	cards := make([]scan.Card, len(views))
	finished := make([]bool, len(views))
	var wg sync.WaitGroup
	for i, set := range sets {
		var vp *progress
		if i == 0 {
			vp = p
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			cards[i], finished[i] = h.runView(ctx, k, gen, set, views[i], vp)
		}()
	}
	wg.Wait()
	if cb == nil {
		return
	}
	card := cards[0]
	if i := slices.Index(finished, true); i >= 0 {
		card = cards[i]
	}
	cb(card)
}

// distinct counts the names, case-insensitively.
func distinct(names []string) int {
	seen := make(map[string]bool, len(names))
	for _, n := range names {
		seen[strings.ToLower(n)] = true
	}
	return len(seen)
}

// live reports whether the (session, system) card is still generation gen
// and its streams have not been stopped. Call with mu held.
func (h *Hub) live(k cardKey, gen uint64) bool {
	e := h.cards[k]
	return !h.stopped && e != nil && e.gen == gen && e.ctx.Err() == nil
}

// runView runs v's stream (scored for set) to the end: each batch goes to the
// view's pages as "card_rows", lookups to p, and the end as "card_done" or
// "scan_failed". Nothing is sent once generation gen was stopped. A re-score
// asked for meanwhile runs after. It returns the card and whether the run
// finished while gen was live.
func (h *Hub) runView(ctx context.Context, k cardKey, gen uint64, set threat.Settings, v *view, p *progress) (scan.Card, bool) {
	var onLookup func(done, total int)
	if p != nil {
		onLookup = func(done, total int) { p.report(scan.StageNames, done, total) }
	}
	err := v.stream.Run(ctx, func(u scan.Update) { h.sendRows(k, gen, set, v, u) }, onLookup)
	card := v.stream.Snapshot()

	h.mu.Lock()
	defer h.mu.Unlock()
	v.running = false
	if !h.live(k, gen) {
		return card, false // stopped: not a failure
	}
	e := h.cards[k]
	v.result = card.Result
	pages := h.viewPagesLocked(k, gen, set, false)
	if err != nil {
		reason := scan.ReasonScoring
		if se := (*scan.ScanError)(nil); errors.As(err, &se) {
			reason = se.Reason
		}
		v.failed, v.reason = true, reason
		log.Printf("live: score card (session %s, system %d): %v", k.session, k.system, err)
		// The capsuleers it did score stay watched, for re-scores.
		e.addWatch(card)
		for _, s := range pages {
			h.sendFailedLocked(s, k, gen, reason)
		}
	} else {
		v.done = true
		e.setWatch(card.Watch)
		e.ids = make(map[string]int64, len(card.Rows))
		addIDs(e.ids, card.Rows)
		for _, s := range pages {
			h.sendDoneLocked(s, k, e, card)
		}
	}
	if v.stale {
		h.refreshQueuedLocked(k, gen, set, v)
	}
	return card, err == nil
}

// refreshQueuedLocked starts the re-score queued on v while it was running.
func (h *Hub) refreshQueuedLocked(k cardKey, gen uint64, set threat.Settings, v *view) {
	req, ectx := v.queued, h.cards[k].ctx
	v.stale, v.queued, v.running = false, rescore{}, true
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		ctx, cancel := context.WithTimeout(ectx, scoreTimeout)
		defer cancel()
		h.refreshView(ctx, k, gen, set, v, req)
	}()
}

// sendRows sends a batch to v's pages (scored with set) that are still
// streaming it, while the card is still generation gen.
func (h *Hub) sendRows(k cardKey, gen uint64, set threat.Settings, v *view, u scan.Update) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.live(k, gen) {
		return
	}
	v.version++
	for _, s := range h.viewPagesLocked(k, gen, set, false) {
		h.sendRowsLocked(s, k, u)
	}
}

func (h *Hub) sendRowsLocked(s *Subscription, k cardKey, u scan.Update) {
	sh := s.shown[k.system]
	raised := sh.raise(u.Result.Verdict.Level)
	s.shown[k.system] = sh
	res := u.Result
	h.sendLocked(s, Event{Type: EventCardRows, SystemID: k.system, Rows: u.Rows, Result: &res, Scored: u.Scored, Total: u.Total, Raised: raised})
}

// sendDoneLocked finishes the page's card with card (a snapshot), sent
// without its rows.
func (h *Hub) sendDoneLocked(s *Subscription, k cardKey, e *entry, card scan.Card) {
	sh := s.shown[k.system]
	raised := sh.raise(card.Result.Verdict.Level)
	sh.gen, sh.done, sh.level, sh.final = e.gen, true, card.Result.Verdict.Level, true
	s.shown[k.system] = sh
	e.delivered = true
	card.Rows = nil
	e.stamp(&card)
	res, scn := card.Result, e.scan
	h.sendLocked(s, Event{Type: EventCardDone, SystemID: k.system, Card: &card, Scan: &scn, Result: &res,
		Scored: card.Scored, Total: card.Total, Raised: raised})
}

// sendSnapshotLocked sends the page a view's card whole (finished when done).
func (h *Hub) sendSnapshotLocked(s *Subscription, k cardKey, e *entry, done bool, card scan.Card) {
	sh := s.shown[k.system]
	raised := sh.raise(card.Result.Verdict.Level)
	sh.gen, sh.done = e.gen, true
	if done {
		sh.level, sh.final = card.Result.Verdict.Level, true
	}
	s.shown[k.system] = sh
	e.delivered = true
	e.stamp(&card)
	scn := e.scan
	h.sendLocked(s, Event{Type: EventCard, SystemID: k.system, Card: &card, Scan: &scn, Raised: raised})
}

func (h *Hub) sendFailedLocked(s *Subscription, k cardKey, gen uint64, reason string) {
	sh := s.shown[k.system]
	sh.gen, sh.done = gen, true
	s.shown[k.system] = sh
	h.sendLocked(s, Event{Type: EventScanFailed, SystemID: k.system, Reason: reason})
}

// refreshView re-scores v's card after its run (v.running set by the caller),
// reloading what req names, and sends what changed to the view's pages that
// have the card: "card_rows" with the changed rows and, for a finished card
// whose verdict or groups changed, "card_done"; a failed card gets
// "scan_failed" again instead. It repeats while a re-score was queued
// meanwhile.
func (h *Hub) refreshView(ctx context.Context, k cardKey, gen uint64, set threat.Settings, v *view, req rescore) {
	for {
		u, changed, err := req.run(ctx, v.stream)
		var card scan.Card
		var watch scan.Watch
		if err == nil {
			if changed {
				card = v.stream.Snapshot()
				watch = card.Watch
			} else {
				watch = v.stream.Watch()
			}
		}
		h.mu.Lock()
		e := h.cards[k]
		if !h.live(k, gen) || e.views[set] != v {
			v.running = false // stopped
			h.mu.Unlock()
			return
		}
		switch {
		case err != nil:
			log.Printf("live: re-score card (session %s, system %d): %v", k.session, k.system, err)
		case v.failed:
			// A failed card's IDs are added to the other views' (it has
			// fewer capsuleers than a finished one).
			e.addWatch(scan.Card{Watch: watch, Rows: card.Rows})
		default:
			e.setWatch(watch)
			if changed {
				e.ids = make(map[string]int64, len(card.Rows))
				addIDs(e.ids, card.Rows)
			}
		}
		if err == nil && changed {
			h.sendRescoreLocked(k, e, set, v, u, card)
		}
		// Killers that could not be added are tried again with the next
		// re-score, or when a page opens the view.
		v.queued.add(rescore{seen: req.seen})
		if !v.stale {
			v.stale = len(req.seen) > 0
			v.running = false
			h.mu.Unlock()
			return
		}
		req = v.queued
		v.stale, v.queued = false, rescore{}
		h.mu.Unlock()
	}
}

// sendRescoreLocked sends a re-score's change (u; card the snapshot after
// it) to the view's pages that have its card.
func (h *Hub) sendRescoreLocked(k cardKey, e *entry, set threat.Settings, v *view, u scan.Update, card scan.Card) {
	verdict := !reflect.DeepEqual(v.result.Verdict, u.Result.Verdict) || !reflect.DeepEqual(v.result.Groups, u.Result.Groups)
	v.result = u.Result
	v.version++
	for _, s := range h.viewPagesLocked(k, e.gen, set, true) {
		switch {
		case v.failed:
			// Still a partial card: never card_done (nor a final level).
			h.sendRowsLocked(s, k, u)
			h.sendFailedLocked(s, k, e.gen, v.reason)
		default:
			if len(u.Rows) > 0 {
				h.sendRowsLocked(s, k, u)
			}
			if verdict || len(u.Rows) == 0 {
				h.sendDoneLocked(s, k, e, card)
			}
		}
	}
}

// KillCommitted schedules a re-score of every live card that shows one of
// the killmail's attackers (by character, corporation or alliance) or the
// capsuleer CONCORD killed, and announces it on the live cards of its system.
func (h *Hub) KillCommitted(km killmail.Killmail) {
	h.announceKill(km)
	var chars, corps, allies []int64
	if km.Concord {
		chars = append(chars, km.Victim.CharacterID)
	}
	for _, a := range km.Attackers {
		chars = append(chars, a.CharacterID)
		if a.CorporationID != 0 {
			corps = append(corps, a.CorporationID)
		}
		if a.AllianceID != 0 {
			allies = append(allies, a.AllianceID)
		}
	}
	h.match(chars, corps, allies)
}

const (
	// killHereWindow is how old a kill may be to be announced on the cards of
	// its system, and to stay on them when the system is scanned again.
	killHereWindow = 15 * time.Minute
	// maxKillsHere is how many kills a card lists.
	maxKillsHere = 5
	// killHereTimeout bounds waiting for and looking up a kill's names;
	// without them it is announced all the same.
	killHereTimeout = 10 * time.Second
	// maxKillLookups is how many kills' names are looked up at once; the
	// others wait their turn.
	maxKillLookups = 4
)

// recentKills keeps the kills at most killHereWindow old.
func recentKills(kills []scan.KillHere, now time.Time) []scan.KillHere {
	var out []scan.KillHere
	for _, k := range kills {
		if now.Sub(k.Time) <= killHereWindow {
			out = append(out, k)
		}
	}
	return out
}

// announceKill starts putting a fresh kill by capsuleers on the live cards
// of its system, once per killmail. Names are looked up in the background.
func (h *Hub) announceKill(km killmail.Killmail) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.clock.Now()
	if h.stopped || len(km.Attackers) == 0 || now.Sub(km.Time) > killHereWindow {
		return
	}
	if _, done := h.announced[km.ID]; done {
		return
	}
	open := false
	for k, e := range h.cards {
		open = open || (k.system != 0 && k.system == km.SystemID && !h.expired(e.scan, now))
	}
	if !open {
		return
	}
	for id, at := range h.announced {
		if now.Sub(at) > killHereWindow {
			delete(h.announced, id)
		}
	}
	h.announced[km.ID] = km.Time
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		ctx, cancel := context.WithTimeout(h.ctx, h.killTimeout)
		defer cancel()
		select {
		case h.naming <- struct{}{}:
			defer func() { <-h.naming }()
		case <-ctx.Done():
			// No turn in time (or the hub closed): announced without names.
		}
		kill, killers := h.src.KillHere(ctx, km)
		h.putKill(km, kill, killers)
	}()
}

// putKill lists the kill on every live card of its system and tells their
// pages. Killers join the cards scanned before the kill: they came after. On
// a card scanned since, the scan knows better who is still there.
func (h *Hub) putKill(km killmail.Killmail, kill scan.KillHere, killers []store.Character) {
	seen := make(map[int64]store.Character, len(killers))
	for _, c := range killers {
		seen[c.ID] = c
	}
	grow := map[*entry]bool{}
	h.mu.Lock()
	now := h.clock.Now()
	for k, e := range h.cards {
		if h.stopped || k.system != km.SystemID || h.expired(e.scan, now) {
			continue
		}
		kills := append([]scan.KillHere{kill}, e.killsHere...)
		slices.SortStableFunc(kills, func(a, b scan.KillHere) int { return b.Time.Compare(a.Time) })
		e.killsHere = kills[:min(len(kills), maxKillsHere)]
		for _, s := range h.subsLocked(k.session) {
			h.sendLocked(s, Event{Type: EventKillHere, SystemID: k.system, Kill: &kill, Quiet: onlyBlues(km, s.viewer.Settings.Lists)})
		}
		if len(seen) == 0 || km.Time.Before(e.scan.CreatedAt) {
			continue
		}
		next := rescore{}
		next.add(rescore{seen: e.seen})
		next.add(rescore{seen: seen})
		e.seen = next.seen // a new map: views may share the old one
		grow[e] = true
	}
	h.mu.Unlock()
	if len(grow) > 0 {
		h.rescoreWhere(func(e *entry) (rescore, bool) { return rescore{seen: seen}, grow[e] })
	}
}

// onlyBlues reports whether every player attacker is blue on the lists.
func onlyBlues(km killmail.Killmail, l *threat.Lists) bool {
	for _, a := range km.Attackers {
		m, ok := l.MarkFor(threat.PilotInput{CharacterID: a.CharacterID, CorporationID: a.CorporationID, AllianceID: a.AllianceID})
		if !ok || m.Standing != threat.StandingBlue {
			return false
		}
	}
	return len(km.Attackers) > 0
}

// CharactersEnriched schedules a re-score of every live card showing one of
// these characters (their kills' labels were upgraded).
func (h *Hub) CharactersEnriched(ids []int64) { h.match(ids, nil, nil) }

// RescoreAll re-scores every card that has a viewer, reloading everything,
// e.g. when the label quality changes and every card's note may change with
// it.
func (h *Hub) RescoreAll() {
	h.rescoreWhere(func(*entry) (rescore, bool) { return rescore{all: true}, true })
}

func (h *Hub) match(chars, corps, allies []int64) {
	h.rescoreWhere(func(e *entry) (rescore, bool) { return e.matched(chars, corps, allies) })
}

// rescoreWhere adds what want returns to the re-score of each card it
// accepts, scheduling a debounced one when none is pending. A card whose
// session has no page open is not scored for nobody: its views are marked
// stale, and re-scored when a page opens one (see subscribeCard).
func (h *Hub) rescoreWhere(want func(*entry) (rescore, bool)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped {
		return
	}
	for k, e := range h.cards {
		req, ok := want(e)
		if !ok {
			continue
		}
		if len(h.subs[k.session]) == 0 {
			for _, v := range e.views {
				v.stale = true
				v.queued.add(req)
			}
			continue
		}
		e.queued.add(req)
		if e.pending {
			continue
		}
		e.pending = true
		h.wg.Add(1)
		go h.rescoreAt(k, e.gen, h.clock.Now().Add(h.debounce))
	}
}

// rescoreAt re-scores the card at the end of its debounce window.
func (h *Hub) rescoreAt(k cardKey, gen uint64, due time.Time) {
	defer h.wg.Done()
	if err := h.clock.Sleep(h.ctx, due.Sub(h.clock.Now())); err != nil {
		return
	}
	h.mu.Lock()
	e := h.cards[k]
	if h.stopped || e == nil || e.gen != gen {
		// Expired, or replaced by a new scan that was scored fresh.
		h.mu.Unlock()
		return
	}
	// Kills from here on schedule the next window.
	req := e.queued
	e.pending, e.queued = false, rescore{}
	open := map[threat.Settings]bool{}
	for s := range h.subs[k.session] {
		open[s.viewer.Settings] = true
	}
	type job struct {
		set threat.Settings
		v   *view
		req rescore
	}
	var jobs []job
	for set, v := range e.views {
		switch {
		case v.running, !open[set]:
			// Re-scored once its run or re-score ends, or once a page of
			// its settings opens it.
			v.stale = true
			v.queued.add(req)
		case v.done || v.failed:
			// With what was queued while no page had it.
			r := v.queued
			r.add(req)
			v.stale, v.queued, v.running = false, rescore{}, true
			jobs = append(jobs, job{set, v, r})
		}
	}
	ectx := e.ctx
	h.mu.Unlock()
	if len(jobs) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ectx, scoreTimeout)
	defer cancel()
	for _, j := range jobs {
		h.refreshView(ctx, k, gen, j.set, j.v, j.req)
	}
}

// progress forwards a scan's progress as "scan_progress" events to the pages
// streaming its card (with settings set, unless nil) while the scan is still
// the card's generation, at most one per progressInterval (the last
// report, done == total, and the first of a stage always go out). Used from one goroutine.
type progress struct {
	h     *Hub
	k     cardKey
	gen   uint64
	set   *threat.Settings
	stage string
	last  time.Time
}

func (p *progress) report(stage string, done, total int) {
	now := p.h.clock.Now()
	if stage == p.stage && done < total && now.Sub(p.last) < progressInterval {
		return
	}
	p.stage, p.last = stage, now
	p.h.mu.Lock()
	defer p.h.mu.Unlock()
	if !p.h.live(p.k, p.gen) {
		return // replaced or expired
	}
	for s := range p.h.subs[p.k.session] {
		// Not to a page that already has this scan's card whole (another
		// settings' view reports).
		if sh := s.shown[p.k.system]; sh.gen != p.gen || sh.done || (p.set != nil && s.viewer.Settings != *p.set) {
			continue
		}
		p.h.sendLocked(s, Event{Type: EventScanProgress, SystemID: p.k.system, Stage: stage, Done: done, Total: total})
	}
}

// sendLocked delivers without blocking; a page whose buffer is full is
// dropped and will reconnect.
func (h *Hub) sendLocked(s *Subscription, ev Event) {
	if s.closed {
		return
	}
	select {
	case s.ch <- ev:
	default:
		log.Printf("live: dropping slow page of user %s on session %s", s.viewer.UserID, s.session)
		h.closeSubLocked(s)
	}
}

func (h *Hub) closeSubLocked(s *Subscription) {
	if s.closed {
		return
	}
	s.closed = true
	close(s.ch)
	if set := h.subs[s.session]; set != nil {
		delete(set, s)
		if len(set) == 0 {
			delete(h.subs, s.session)
		}
	}
}

// MembersChanged tells every page watching the session that someone joined
// or left it, so the pages reload their member list. The streams stay open.
func (h *Hub) MembersChanged(sessionID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.subsLocked(sessionID) {
		h.sendLocked(s, Event{Type: EventMembersChanged})
	}
}

// SessionChanged tells the users' pages their current session changed and
// closes them, so they reconnect to the new one.
func (h *Hub) SessionChanged(userIDs []string) {
	h.closeUsers(userIDs, EventSessionChanged)
}

// ListsChanged tells the users' pages their personal blue or watch list
// changed and closes them, so they reconnect and are scored with it.
func (h *Hub) ListsChanged(userIDs []string) {
	h.closeUsers(userIDs, EventListsChanged)
}

// ListsChangedAll is ListsChanged for every open page (the server list
// changed). A page that checked access before the call is refused when it
// subscribes, so it cannot keep the old lists.
func (h *Hub) ListsChangedAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.epoch++
	h.allChanged = h.epoch
	for _, set := range h.subs {
		for s := range set {
			h.sendLocked(s, Event{Type: EventListsChanged})
			h.closeSubLocked(s)
		}
	}
}

// CloseUser closes all of the user's pages (for a removed user).
func (h *Hub) CloseUser(userID string) {
	h.closeUsers([]string{userID}, "")
}

// closeUsers closes the users' pages, first sending them an event of type
// notify unless it is "".
func (h *Hub) closeUsers(userIDs []string, notify string) {
	users := make(map[string]bool, len(userIDs))
	for _, u := range userIDs {
		users[u] = true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.epoch++
	for u := range users {
		h.changed[u] = h.epoch
	}
	for _, set := range h.subs {
		for s := range set {
			if !users[s.viewer.UserID] {
				continue
			}
			if notify != "" {
				h.sendLocked(s, Event{Type: notify})
			}
			h.closeSubLocked(s)
		}
	}
}

func (h *Hub) expireLoop() {
	defer h.wg.Done()
	for {
		if err := h.clock.Sleep(h.ctx, expiryInterval); err != nil {
			return
		}
		h.expire(h.clock.Now())
	}
}

// expire drops cards older than the TTL and tells their session's pages.
// A card's views go with it: a view is made after its card's scan, so one
// whose settings no page has for a TTL has gone with its card by then.
func (h *Hub) expire(now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, r := range h.removed {
		if now.Sub(r.at) >= h.ttl {
			delete(h.removed, k)
		}
	}
	for k, e := range h.cards {
		if !h.expired(e.scan, now) {
			continue
		}
		delete(h.cards, k)
		e.cancel()
		for s := range h.subs[k.session] {
			delete(s.shown, k.system)
			h.sendLocked(s, Event{Type: EventCardExpired, SystemID: k.system})
		}
	}
}
