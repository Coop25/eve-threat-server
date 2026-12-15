// Package live keeps the in-memory index of the cards on screen, fans scans
// out to every open page of a session and re-scores cards when a pilot on
// them gets a new kill.
package live

import (
	"context"
	"log"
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
	// scoreTimeout bounds a background re-score.
	scoreTimeout = 30 * time.Second
	// progressInterval is the least time between a scan's progress events
	// within one stage; a stage's last report and a new stage always go out.
	progressInterval = 250 * time.Millisecond
)

// Event types.
const (
	EventCard           = "card"
	EventCardExpired    = "card_expired"
	EventSessionChanged = "session_changed"
	EventMembersChanged = "members_changed"
	EventScanProgress   = "scan_progress"
	// EventListsChanged: the viewer's blue or watch lists changed; the page
	// is closed and reconnects to be scored with the new lists.
	EventListsChanged = "lists_changed"
)

// CardSource scores a card; *scan.Service satisfies it.
type CardSource interface {
	Card(ctx context.Context, names []string, systemID int32, s threat.Settings) (scan.Card, error)
	// QuickCard scores a partial card from the name cache alone.
	QuickCard(ctx context.Context, names []string, systemID int32, s threat.Settings) (scan.Card, error)
	// CardWithProgress is Card reporting its stages (scan.StageNames,
	// scan.StageHistory) and, with onPartial set, partial cards while a big
	// local's names are looked up.
	CardWithProgress(ctx context.Context, names []string, systemID int32, s threat.Settings, onProgress func(stage string, done, total int), onPartial func(scan.Card)) (scan.Card, error)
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

// Event is pushed to a subscription. Card and Scan are set for "card"
// events; Scan is the scan the card was built from. Stage, Done and Total
// are set for "scan_progress" events.
type Event struct {
	Type     string      `json:"type"` // "card", "card_expired", "session_changed", "scan_progress"
	SystemID int32       `json:"system_id"`
	Card     *scan.Card  `json:"card,omitempty"`
	Scan     *store.Scan `json:"scan,omitempty"`
	Raised   bool        `json:"raised"` // the viewer's verdict level for this system went up
	Stage    string      `json:"stage,omitempty"`
	Done     int         `json:"done,omitempty"`
	Total    int         `json:"total,omitempty"`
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
	gen  uint64
	seq  uint64 // entry.seq of the scoring that produced it
	hash string
	// level is the verdict of the last final (not partial) card sent, which
	// "raised" compares against; final is false until one was sent.
	level threat.VerdictLevel
	final bool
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

// entry is one live card: the latest scan for a (session, system) and the
// IDs on its most recent card.
type entry struct {
	scan    store.Scan
	gen     uint64 // changes whenever the scan is replaced
	chars   map[int64]struct{}
	corps   map[int64]struct{}
	allies  map[int64]struct{}
	pending bool   // a re-score is scheduled
	seq     uint64 // scorings started for this generation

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
}

// sameScan reports whether a and b are the same stored scan.
func sameScan(a, b store.Scan) bool { return a.ID == b.ID && a.CreatedAt.Equal(b.CreatedAt) }

// stamp copies the entry's scan difference onto a card about to be sent.
func (e *entry) stamp(c *scan.Card) {
	c.Compared, c.Arrived, c.Left = e.compared, e.arrived, e.left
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

func idSet(ids []int64) map[int64]struct{} {
	m := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id != 0 {
			m[id] = struct{}{}
		}
	}
	return m
}

func (e *entry) matches(chars, corps, allies []int64) bool {
	for _, x := range []struct {
		ids []int64
		set map[int64]struct{}
	}{{chars, e.chars}, {corps, e.corps}, {allies, e.allies}} {
		for _, id := range x.ids {
			if _, ok := x.set[id]; ok {
				return true
			}
		}
	}
	return false
}

// Hub fans cards out to subscriptions and keeps them current. One mutex
// guards the index and subscriptions; scoring always runs without it and
// sends never block.
type Hub struct {
	src      CardSource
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

	onCardBuilt func(scan.Card) // see SetOnCardBuilt
}

// NewHub starts a hub. Re-scores of one card run at most once per debounce
// (trailing: the first matching kill schedules one at the window's end), and
// cards older than cardTTL since their scan expire. Call Close to stop it.
func NewHub(src CardSource, debounce, cardTTL time.Duration, clock Clock) *Hub {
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
		changed: map[string]uint64{},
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
// index, scored for this viewer and sent as "card" events.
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
			h.mu.Lock()
			gone := s.closed
			h.mu.Unlock()
			if gone {
				return
			}
			ctx, cancel := context.WithTimeout(h.ctx, scoreTimeout)
			h.scoreAndDeliver(ctx, cardKey{sessionID, j.sc.SystemID}, j.gen, j.sc, []*Subscription{s}, false, nil)
			cancel()
		}
	}()
	return s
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
	if h.stopped || h.cards[k] != nil || h.expired(sc, h.clock.Now()) {
		return
	}
	h.putLocked(k, sc)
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
	c, err := h.src.QuickCard(ctx, missing, k.system, threat.DefaultSettings())
	if err != nil {
		log.Printf("live: left IDs (session %s, system %d): %v", k.session, k.system, err)
		return
	}
	ids := make(map[string]int64, len(c.Rows))
	for _, r := range c.Rows {
		if r.Resolved && r.CharacterID != 0 {
			ids[strings.ToLower(r.Name)] = r.CharacterID
		}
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

// putLocked replaces the (session, system) card with a new scan.
func (h *Hub) putLocked(k cardKey, sc store.Scan) *entry {
	h.gen++
	e := &entry{scan: sc, gen: h.gen}
	if old := h.cards[k]; old != nil {
		// Keep the old IDs until the new card is scored.
		e.chars, e.corps, e.allies = old.chars, old.corps, old.allies
		switch {
		case sameScan(old.scan, sc):
			// Put again (a page read it from the store before the submit
			// reached the hub): keep what was worked out for it.
			e.compared, e.arrived, e.left, e.ids = old.compared, old.arrived, old.left, old.ids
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
// with the first card scored for it (or one scored with default settings when
// no page produced one); never for re-scores or once per viewer. Call it
// before the hub is in use.
func (h *Hub) SetOnCardBuilt(f func(card scan.Card)) {
	h.mu.Lock()
	h.onCardBuilt = f
	h.mu.Unlock()
}

// PublishScan makes a new scan the session's card for its system, then
// scores it for each page on the session and sends the cards: first a
// "scan_progress" event, a partial card from the name cache (never raised)
// and further progress while the names are looked up and the kills scored,
// then the final card. A newer scan of the same system stops the older
// one's events.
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
	k := cardKey{sc.SessionID, sc.SystemID}
	gen := h.putLocked(k, sc).gen
	targets := h.subsLocked(sc.SessionID)
	cb := h.onCardBuilt
	return func(ctx context.Context) { h.publish(ctx, k, gen, sc, targets, cb) }
}

func (h *Hub) publish(ctx context.Context, k cardKey, gen uint64, sc store.Scan, targets []*Subscription, cb func(scan.Card)) {
	// Closing the hub stops the scoring.
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(h.ctx, cancel)
	defer stop()
	defer cancel()
	h.fillLeftIDs(ctx, k, gen)
	var card scan.Card
	var ok bool
	if len(targets) > 0 {
		p := &progress{h: h, k: k, gen: gen, targets: targets}
		p.report(scan.StageNames, 0, len(sc.PilotNames))
		h.deliverPartial(ctx, k, gen, sc, targets)
		card, ok = h.scoreAndDeliver(ctx, k, gen, sc, targets, false, p.report)
	}
	if cb == nil {
		return
	}
	if !ok {
		// No page produced a card (none open, or the scan was replaced
		// meanwhile): score one just for the hook. Watch IDs do not depend on
		// the settings, and nobody is sent this card.
		c, err := h.src.CardWithProgress(ctx, sc.PilotNames, sc.SystemID, threat.DefaultSettings(), nil, nil)
		if err != nil {
			log.Printf("live: score card for hook (session %s, system %d): %v", sc.SessionID, sc.SystemID, err)
			return
		}
		card = c
	}
	cb(card)
}

// KillCommitted schedules a re-score of every live card that shows one of
// the killmail's attackers (by character, corporation or alliance).
func (h *Hub) KillCommitted(km killmail.Killmail) {
	var chars, corps, allies []int64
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

// CharactersEnriched schedules a re-score of every live card showing one of
// these characters (their kills' labels were upgraded).
func (h *Hub) CharactersEnriched(ids []int64) { h.match(ids, nil, nil) }

// RescoreAll re-scores every card that has a viewer, e.g. when the label
// quality changes and every card's note may change with it.
func (h *Hub) RescoreAll() { h.rescoreWhere(func(*entry) bool { return true }) }

func (h *Hub) match(chars, corps, allies []int64) {
	h.rescoreWhere(func(e *entry) bool { return e.matches(chars, corps, allies) })
}

// rescoreWhere schedules a debounced re-score of each viewed card that want
// accepts and that has none pending.
func (h *Hub) rescoreWhere(want func(*entry) bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped {
		return
	}
	for k, e := range h.cards {
		if e.pending || len(h.subs[k.session]) == 0 || !want(e) {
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
	e.pending = false
	sc := e.scan
	targets := h.subsLocked(k.session)
	h.mu.Unlock()
	if len(targets) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(h.ctx, scoreTimeout)
	defer cancel()
	h.scoreAndDeliver(ctx, k, gen, sc, targets, true, nil)
}

type scored struct {
	card scan.Card
	err  error
}

// scoreAndDeliver scores sc once per distinct settings among targets
// (without the lock) and sends each target its card, provided the
// (session, system) card is still generation gen. A re-score is only sent
// to a page whose card hash changed. Scorings are numbered when they start,
// and a page never gets a result older than one it already has.
//
// It returns the first successfully scored card (ok false when nothing was
// scored or the card was replaced meanwhile). With onProgress set the cards
// are scored with CardWithProgress, reporting to it, and the partial cards it
// makes along the way go to the pages with those settings (deliverInterim).
func (h *Hub) scoreAndDeliver(ctx context.Context, k cardKey, gen uint64, sc store.Scan, targets []*Subscription, rescore bool, onProgress func(stage string, done, total int)) (first scan.Card, ok bool) {
	if len(targets) == 0 {
		return first, false
	}
	h.mu.Lock()
	e := h.cards[k]
	if e == nil || e.gen != gen {
		h.mu.Unlock()
		return first, false
	}
	e.seq++
	seq := e.seq
	h.mu.Unlock()
	cards := map[threat.Settings]scored{}
	for _, s := range targets {
		if _, ok := cards[s.viewer.Settings]; ok {
			continue
		}
		var c scan.Card
		var err error
		if onProgress != nil {
			set := s.viewer.Settings
			c, err = h.src.CardWithProgress(ctx, sc.PilotNames, sc.SystemID, set, onProgress, func(c scan.Card) {
				h.deliverInterim(k, gen, seq, sc, targets, set, c)
			})
		} else {
			c, err = h.src.Card(ctx, sc.PilotNames, sc.SystemID, s.viewer.Settings)
		}
		if err != nil {
			log.Printf("live: score card (session %s, system %d): %v", k.session, k.system, err)
		}
		cards[s.viewer.Settings] = scored{c, err}
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	e = h.cards[k]
	if e == nil || e.gen != gen {
		return first, false // replaced or expired meanwhile
	}
	for _, r := range cards {
		if r.err == nil {
			e.setWatch(r.card.Watch)
			e.ids = make(map[string]int64, len(r.card.Rows))
			for _, row := range r.card.Rows {
				if row.Resolved && row.CharacterID != 0 {
					e.ids[strings.ToLower(row.Name)] = row.CharacterID
				}
			}
			first, ok = r.card, true
			break
		}
	}
	for _, s := range targets {
		r := cards[s.viewer.Settings]
		if s.closed || r.err != nil {
			continue
		}
		prev, had := s.shown[k.system]
		if had && prev.gen == gen && (seq < prev.seq || rescore && prev.hash == r.card.Hash) {
			continue // older than what the page has, or unchanged
		}
		lvl := r.card.Result.Verdict.Level
		s.shown[k.system] = shown{gen: gen, seq: seq, hash: r.card.Hash, level: lvl, final: true}
		card, scn := r.card, sc
		e.stamp(&card)
		e.delivered = true
		h.sendLocked(s, Event{
			Type: EventCard, SystemID: k.system, Card: &card, Scan: &scn,
			Raised: prev.final && threat.Rank(lvl) > threat.Rank(prev.level),
		})
	}
	return first, ok
}

// deliverPartial scores a partial card (QuickCard) once per distinct
// settings among targets and sends it, provided the card is still generation
// gen and the page has nothing newer. A partial card is never raised and
// leaves the level "raised" compares against alone.
func (h *Hub) deliverPartial(ctx context.Context, k cardKey, gen uint64, sc store.Scan, targets []*Subscription) {
	h.mu.Lock()
	e := h.cards[k]
	if e == nil || e.gen != gen {
		h.mu.Unlock()
		return
	}
	e.seq++
	seq := e.seq
	h.mu.Unlock()
	cards := map[threat.Settings]scored{}
	for _, s := range targets {
		if _, ok := cards[s.viewer.Settings]; ok {
			continue
		}
		c, err := h.src.QuickCard(ctx, sc.PilotNames, sc.SystemID, s.viewer.Settings)
		if err != nil {
			log.Printf("live: partial card (session %s, system %d): %v", k.session, k.system, err)
		}
		cards[s.viewer.Settings] = scored{c, err}
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	e = h.cards[k]
	if e == nil || e.gen != gen {
		return
	}
	for _, s := range targets {
		r := cards[s.viewer.Settings]
		if s.closed || r.err != nil {
			continue
		}
		prev, had := s.shown[k.system]
		if had && prev.gen == gen && seq < prev.seq {
			continue // the page already has something newer for this scan
		}
		s.shown[k.system] = shown{gen: gen, seq: seq, hash: r.card.Hash, level: prev.level, final: prev.final}
		card, scn := r.card, sc
		e.stamp(&card)
		h.sendLocked(s, Event{Type: EventCard, SystemID: k.system, Card: &card, Scan: &scn})
	}
}

// deliverInterim sends a partial card made while a scan's names are still
// being looked up to the targets scored with set, as scoring seq of
// generation gen. Like deliverPartial it is never raised; a page that already
// has a final card of this scan, or a newer scoring, is left alone.
func (h *Hub) deliverInterim(k cardKey, gen, seq uint64, sc store.Scan, targets []*Subscription, set threat.Settings, c scan.Card) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e := h.cards[k]
	if e == nil || e.gen != gen {
		return
	}
	for _, s := range targets {
		if s.closed || s.viewer.Settings != set {
			continue
		}
		prev, had := s.shown[k.system]
		if had && prev.gen == gen && (seq < prev.seq || prev.final) {
			continue
		}
		s.shown[k.system] = shown{gen: gen, seq: seq, hash: c.Hash, level: prev.level, final: prev.final}
		card, scn := c, sc
		e.stamp(&card)
		h.sendLocked(s, Event{Type: EventCard, SystemID: k.system, Card: &card, Scan: &scn})
	}
}

// progress forwards a new scan's progress to its pages as "scan_progress"
// events while the scan is still the card's generation, at most one per
// progressInterval within a stage (a stage's last report, done == total, and
// the first report of a new stage always go out), except to a page that
// already has this scan's final card. Used from one goroutine.
type progress struct {
	h       *Hub
	k       cardKey
	gen     uint64
	targets []*Subscription
	stage   string
	last    time.Time
}

func (p *progress) report(stage string, done, total int) {
	now := p.h.clock.Now()
	if stage == p.stage && done < total && now.Sub(p.last) < progressInterval {
		return
	}
	p.stage, p.last = stage, now
	p.h.mu.Lock()
	defer p.h.mu.Unlock()
	if e := p.h.cards[p.k]; e == nil || e.gen != p.gen {
		return // replaced or expired
	}
	for _, s := range p.targets {
		if sh := s.shown[p.k.system]; sh.gen == p.gen && sh.final {
			continue // the page already has this scan's final card (a re-score got there first)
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
func (h *Hub) expire(now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, e := range h.cards {
		if !h.expired(e.scan, now) {
			continue
		}
		delete(h.cards, k)
		for s := range h.subs[k.session] {
			delete(s.shown, k.system)
			h.sendLocked(s, Event{Type: EventCardExpired, SystemID: k.system})
		}
	}
}
