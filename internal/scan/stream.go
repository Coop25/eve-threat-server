package scan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

// Update is what one batch (or one re-score) changed.
type Update struct {
	Rows   []Row         // new or changed rows since the last Update, in no set order
	Result threat.Result // verdict and groups over everything scored so far (Pilots nil)
	Scored int           // distinct names scored so far
	Total  int           // distinct names in the scan
}

// Stream scores one scan for one settings, a batch at a time, and reports
// only the rows each batch added or changed. Safe for one writer (add) and
// concurrent Snapshot readers.
type Stream struct {
	s      *Service
	header Card
	order  []string       // distinct names as first pasted, in scan order
	index  map[string]int // lower-cased name -> position in order
	floor  *threat.Verdict

	// Writer only.
	env         scoreEnv
	holesLoaded bool
	kills       *killCache
	facts       map[int64][]threat.KillFact
	ent         *entityData
	sent        map[string]string // key -> hash of the row last sent (or carried)
	took        buildTimings
	resolveTook time.Duration // name cache and ESI lookups (Run)
	cachedN     int           // distinct names the name cache knew (Run)
	esiFound    int           // distinct names found at ESI (Run)

	mu     sync.Mutex
	inputs map[string]threat.PilotInput // scored capsuleers by key
	rows   map[string]Row               // carried and scored rows by key
	seen   map[string]bool              // keys AddSeen put on the card
	result threat.Result                // so far, floored, Pilots nil
}

// NewStream starts scoring names (duplicates and case variants count once)
// in the system with set. base is the previous finished card for these
// settings, or nil: its rows of names still in the scan are carried over
// until re-scored, and its verdict is the floor of the verdict so far.
func (s *Service) NewStream(names []string, systemID int32, set threat.Settings, base *Card) *Stream {
	st := &Stream{
		s: s, header: s.header(systemID), index: map[string]int{},
		kills: &killCache{have: map[int64]bool{}}, facts: map[int64][]threat.KillFact{}, ent: newEntityData(),
		sent: map[string]string{}, inputs: map[string]threat.PilotInput{}, rows: map[string]Row{}, seen: map[string]bool{},
	}
	st.env = s.newScoreEnv(systemID, st.header.Space, set)
	for _, n := range names {
		key := strings.ToLower(n)
		if _, dup := st.index[key]; !dup {
			st.index[key] = len(st.order)
			st.order = append(st.order, n)
		}
	}
	if base != nil {
		v := base.Result.Verdict
		st.floor = &v
		for _, r := range base.Rows {
			r.Key = strings.ToLower(r.Name)
			if _, in := st.index[r.Key]; !in {
				continue
			}
			if _, done := st.rows[r.Key]; done {
				continue
			}
			// A row marked Seen keeps the mark: the page drops it when this
			// card starts, so it must count as changed once scored.
			h, err := rowHash(r)
			if err != nil {
				continue // not carried; it is sent once scored
			}
			st.rows[r.Key], st.sent[r.Key] = r, h
		}
	}
	pilots, isPending, nPending := st.pilots()
	res, _ := st.env.score(pilots, isPending, nPending, nil, st.ent)
	st.result = st.floored(res, 0)
	return st
}

// Header is the card's system: id, name, security and space only.
func (st *Stream) Header() Card { return st.header }

// add scores a batch: the characters resolved and the names that did not
// resolve. It loads kills only for characters not loaded yet and entity data
// only for corporations and alliances not loaded yet, re-evaluates every
// capsuleer scored so far (a group can raise one scored earlier) and returns
// the rows that are new or changed since they were last sent.
func (st *Stream) add(ctx context.Context, chars []store.Character, unresolved []string) (Update, error) {
	return st.addBatch(ctx, chars, unresolved, false)
}

// AddSeen puts capsuleers seen in the system after the scan on the card,
// scored like the rest, and returns the rows that changed. Those already
// scored are left as they are; changed is false when all were. Call it only
// when Refresh may be called.
func (st *Stream) AddSeen(ctx context.Context, chars []store.Character) (u Update, changed bool, err error) {
	var fresh []store.Character
	for _, c := range chars {
		if p, ok := st.inputs[strings.ToLower(c.Name)]; c.Name != "" && !(ok && p.Resolved) {
			fresh = append(fresh, c)
		}
	}
	if len(fresh) == 0 {
		return Update{}, false, nil
	}
	u, err = st.addBatch(ctx, fresh, nil, true)
	return u, err == nil, err
}

// addBatch is add; with extend, characters that are not in the scan join it
// (once their data is loaded, so a failure or a Snapshot meanwhile never
// shows them half done).
func (st *Stream) addBatch(ctx context.Context, chars []store.Character, unresolved []string, extend bool) (Update, error) {
	if !st.holesLoaded {
		if err := st.s.loadHoles(ctx, &st.env, &st.took); err != nil {
			return Update{}, err
		}
		st.holesLoaded = true
	}
	batch := make([]threat.PilotInput, 0, len(chars))
	watch := newWatchList()
	for _, c := range chars {
		if _, in := st.index[strings.ToLower(c.Name)]; !in && !extend {
			continue
		}
		p := threat.PilotInput{CharacterID: c.ID, Name: c.Name, CorporationID: c.CorporationID, AllianceID: c.AllianceID, Resolved: true}
		batch = append(batch, p)
		watch.add(p)
	}
	var need []int64
	for _, id := range watch.Characters {
		if !st.kills.have[id] {
			need = append(need, id)
		}
	}
	start := time.Now()
	aks, err := st.s.attackerKills(ctx, st.kills, need, st.env.since)
	if err != nil {
		return Update{}, err
	}
	st.took.killQuery += time.Since(start)
	for id, f := range killFacts(st.env.snap, st.env.near, aks) {
		st.facts[id] = f
	}
	// For the whole batch, not only need: a batch that failed after loading
	// the kills is tried again with them cached.
	concord, err := st.s.st.ConcordLossCounts(ctx, watch.Characters, st.env.since)
	if err != nil {
		return Update{}, err
	}
	for id, c := range concord {
		st.ent.concord[id] = c
	}
	if err := st.s.loadEntities(ctx, st.ent, watch.Corporations, watch.Alliances, &st.env, &st.took); err != nil {
		return Update{}, err
	}

	st.mu.Lock()
	defer st.mu.Unlock()
	for _, p := range batch {
		p.Kills = st.facts[p.CharacterID]
		key := strings.ToLower(p.Name)
		if _, in := st.index[key]; !in {
			st.index[key] = len(st.order)
			st.order = append(st.order, p.Name)
			st.seen[key] = true
		}
		st.inputs[key] = p
	}
	for _, n := range unresolved {
		key := strings.ToLower(n)
		i, in := st.index[key]
		if !in {
			continue
		}
		if p, ok := st.inputs[key]; ok && p.Resolved {
			continue
		}
		st.inputs[key] = threat.PilotInput{Name: st.order[i]}
	}
	u, _, err := st.rescore()
	return u, err
}

// rescore re-evaluates every capsuleer scored so far and returns the rows
// that are new or changed since they were last sent, and whether the verdict
// or groups differ from before. Call with mu held.
func (st *Stream) rescore() (u Update, verdictChanged bool, err error) {
	scoreStart := time.Now()
	defer func() { st.took.scoring += time.Since(scoreStart) }()
	pilots, isPending, nPending := st.pilots()
	res, rows := st.env.score(pilots, isPending, nPending, st.kills.kills, st.ent)
	for i, r := range rows {
		if isPending[i] {
			continue
		}
		r.Seen = st.seen[r.Key]
		h, err := rowHash(r)
		if err != nil {
			return Update{}, false, err
		}
		st.rows[r.Key] = r
		if st.sent[r.Key] != h {
			st.sent[r.Key] = h
			u.Rows = append(u.Rows, r)
		}
	}
	prev := st.result
	st.result = st.floored(res, len(st.inputs))
	verdictChanged = !reflect.DeepEqual(prev.Verdict, st.result.Verdict) || !reflect.DeepEqual(prev.Groups, st.result.Groups)
	u.Result, u.Scored, u.Total = st.result, len(st.inputs), len(st.order)
	return u, verdictChanged, nil
}

// Refresh reloads the kills of chars and the entity data of corps and allies
// (everything loaded when all is true, plus the coverage holes and label
// quality) and re-evaluates. Call only after Run finished, never concurrently
// with Run, add or itself (Snapshot and Watch may run meanwhile). changed is false
// when no row and neither the verdict nor the groups changed.
func (st *Stream) Refresh(ctx context.Context, chars, corps, allies []int64, all bool) (u Update, changed bool, err error) {
	// Advance the clock: the kill window, ages and the coverage are all
	// relative to now. A failed reload puts the old clock back.
	old := st.env
	defer func() {
		if err != nil {
			st.env = old
		}
	}()
	now := st.s.now()
	window := st.env.set.Window
	if window <= 0 {
		window = unlimitedWindow
	}
	st.env.now, st.env.since, st.env.tctx.Now = now, now.Add(-window), now
	if st.holesLoaded {
		if err := st.s.loadHoles(ctx, &st.env, &st.took); err != nil {
			return Update{}, false, err
		}
	}
	if all {
		st.mu.Lock()
		watch := newWatchList()
		for _, p := range st.inputs {
			if p.Resolved {
				watch.add(p)
			}
		}
		st.mu.Unlock()
		chars, corps, allies = watch.Characters, watch.Corporations, watch.Alliances
		st.env.labels = st.s.LabelQuality()
	}
	// Reload into fresh copies, so a failed query leaves the stream as it was.
	// Only the touched characters and entities are reloaded; the rest keep the
	// data they were loaded with (an approximation of at most the card's life
	// for the entity activity windows, which moved with the clock).
	var ids []int64
	for _, id := range chars {
		if st.kills.have[id] {
			ids = append(ids, id)
		}
	}
	start := time.Now()
	aks, err := st.s.st.AttackerKillsSince(ctx, ids, st.env.since)
	if err != nil {
		return Update{}, false, err
	}
	st.took.killQuery += time.Since(start)
	concord, err := st.s.st.ConcordLossCounts(ctx, ids, st.env.since)
	if err != nil {
		return Update{}, false, err
	}
	fresh := newEntityData()
	var corpIDs, allyIDs []int64
	for _, id := range corps {
		if st.ent.loaded[id] {
			corpIDs = append(corpIDs, id)
		}
	}
	for _, id := range allies {
		if st.ent.loaded[id] {
			allyIDs = append(allyIDs, id)
		}
	}
	if err := st.s.loadEntities(ctx, fresh, corpIDs, allyIDs, &st.env, &st.took); err != nil {
		return Update{}, false, err
	}

	drop := make(map[int64]bool, len(ids))
	for _, id := range ids {
		drop[id] = true
	}
	kept := st.kills.kills[:0:0]
	for _, ak := range st.kills.kills {
		if !drop[ak.CharacterID] && !ak.Killmail.Time.Before(st.env.since) {
			kept = append(kept, ak)
		}
	}
	st.kills.kills = append(kept, aks...)
	// Facts embed the clock (ages), so every character's are derived again.
	st.facts = killFacts(st.env.snap, st.env.near, st.kills.kills)
	for _, id := range slices.Concat(corpIDs, allyIDs) {
		delete(st.ent.recent, id)
		delete(st.ent.gankers, id)
		delete(st.ent.names, id)
	}
	for _, id := range ids {
		delete(st.ent.concord, id)
	}
	for id, c := range concord {
		st.ent.concord[id] = c
	}
	for id, a := range fresh.recent {
		st.ent.recent[id] = a
	}
	for id, g := range fresh.gankers {
		st.ent.gankers[id] = g
	}
	for id, n := range fresh.names {
		st.ent.names[id] = n
	}

	st.mu.Lock()
	defer st.mu.Unlock()
	for key, p := range st.inputs {
		if p.Resolved {
			p.Kills = st.facts[p.CharacterID]
			st.inputs[key] = p
		}
	}
	u, verdictChanged, err := st.rescore()
	if err != nil {
		return Update{}, false, err
	}
	return u, len(u.Rows) > 0 || verdictChanged, nil
}

// Watch lists the IDs of the capsuleers resolved so far.
func (st *Stream) Watch() Watch {
	st.mu.Lock()
	defer st.mu.Unlock()
	watch := newWatchList()
	for _, n := range st.order {
		if p, ok := st.inputs[strings.ToLower(n)]; ok && p.Resolved {
			watch.add(p)
		}
	}
	return watch.Watch
}

// Reasons a streamed scan failed, as the page shows them.
const (
	ReasonTimeout = "took longer than 2 minutes"
	ReasonLookup  = "name lookup at CCP failed"
	ReasonScoring = "scoring failed"
)

// ScanError is why Run stopped: Reason for the page, Err for the log.
type ScanError struct {
	Reason string
	Err    error
}

func (e *ScanError) Error() string {
	if e.Err == nil {
		return "scan: " + e.Reason
	}
	return "scan: " + e.Reason + ": " + e.Err.Error()
}

func (e *ScanError) Unwrap() error { return e.Err }

// scanError wraps err with reason, or with ReasonTimeout when the deadline
// passed (whatever call noticed it).
func scanError(ctx context.Context, err error, reason string) *ScanError {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		reason = ReasonTimeout
	}
	return &ScanError{Reason: reason, Err: err}
}

// Run resolves and scores every name, calling emit after each batch and
// onLookup(done, total) after each ESI chunk (total = names not cached).
// Names the name cache knows are scored first, BatchSize at a time, with
// their cached affiliations as they are; the rest are looked up at ESI
// LookupChunk at a time, each chunk's found capsuleers scored BatchSize at a
// time and its names not found added with the chunk's last batch. Either
// callback may be nil. On error the rows emitted so far stand; the error is
// a *ScanError.
func (st *Stream) Run(ctx context.Context, emit func(Update), onLookup func(done, total int)) (err error) {
	start := time.Now()
	defer func() {
		if err != nil {
			return
		}
		if f := st.s.onScored.Load(); f != nil && *f != nil {
			(*f)(time.Since(start))
		}
		logScored(ctx, slog.LevelInfo, len(st.order), st.cachedN, st.esiFound, st.resolveTook, st.took)
	}()
	known, _, err := st.s.r.Cached(ctx, st.order)
	st.resolveTook += time.Since(start)
	if err != nil {
		return scanError(ctx, fmt.Errorf("cached names: %w", err), ReasonScoring)
	}
	known = st.inScan(known)
	st.cachedN = len(known)
	if len(st.order) == 0 {
		// Nothing to score, but the verdict still needs the coverage.
		u, err := st.add(ctx, nil, nil)
		if err != nil {
			return scanError(ctx, err, ReasonScoring)
		}
		if emit != nil {
			emit(u)
		}
		return nil
	}
	if err := st.addBatches(ctx, known, nil, emit); err != nil {
		return err
	}
	have := make(map[string]bool, len(known))
	for _, c := range known {
		have[strings.ToLower(c.Name)] = true
	}
	var missing []string
	for _, n := range st.order {
		if !have[strings.ToLower(n)] {
			missing = append(missing, n)
		}
	}
	for from := 0; from < len(missing); from += LookupChunk {
		if err := ctx.Err(); err != nil {
			return scanError(ctx, err, ReasonLookup)
		}
		chunk := missing[from:min(from+LookupChunk, len(missing))]
		start := time.Now()
		found, _, err := st.s.r.Resolve(ctx, chunk)
		st.resolveTook += time.Since(start)
		if err != nil {
			return scanError(ctx, fmt.Errorf("resolve names: %w", err), ReasonLookup)
		}
		found = st.inScan(found)
		st.esiFound += len(found)
		if onLookup != nil {
			onLookup(from+len(chunk), len(missing))
		}
		got := make(map[string]bool, len(found))
		for _, c := range found {
			got[strings.ToLower(c.Name)] = true
		}
		// Every name of the chunk not found is unresolved, whatever spelling
		// the resolver gave it back in.
		var unresolved []string
		for _, n := range chunk {
			if !got[strings.ToLower(n)] {
				unresolved = append(unresolved, n)
			}
		}
		if err := st.addBatches(ctx, found, unresolved, emit); err != nil {
			return err
		}
	}
	return nil
}

// inScan keeps the characters whose name is in the scan, each once.
func (st *Stream) inScan(chars []store.Character) []store.Character {
	out := chars[:0:0]
	seen := make(map[string]bool, len(chars))
	for _, c := range chars {
		key := strings.ToLower(c.Name)
		if _, in := st.index[key]; in && !seen[key] {
			seen[key] = true
			out = append(out, c)
		}
	}
	return out
}

// addBatches scores chars BatchSize at a time, unresolved with the last
// batch (alone when chars is empty), emitting each batch's Update. After the
// first batch it loads the entity data of all the other chars at once: those
// queries cost about the same for 10 corporations as for 1,000, so one per
// batch would multiply their cost by the number of batches.
func (st *Stream) addBatches(ctx context.Context, chars []store.Character, unresolved []string, emit func(Update)) error {
	for from := 0; from < len(chars) || (from == 0 && len(unresolved) > 0); from += BatchSize {
		if err := ctx.Err(); err != nil {
			return scanError(ctx, err, ReasonScoring)
		}
		to := min(from+BatchSize, len(chars))
		if from == BatchSize {
			watch := newWatchList()
			for _, c := range chars[from:] {
				watch.add(threat.PilotInput{CharacterID: c.ID, CorporationID: c.CorporationID, AllianceID: c.AllianceID})
			}
			if err := st.s.loadEntities(ctx, st.ent, watch.Corporations, watch.Alliances, &st.env, &st.took); err != nil {
				return scanError(ctx, err, ReasonScoring)
			}
		}
		var un []string
		if to == len(chars) {
			un = unresolved
		}
		u, err := st.add(ctx, chars[from:to], un)
		if err != nil {
			return scanError(ctx, err, ReasonScoring)
		}
		if emit != nil {
			emit(u)
		}
	}
	return nil
}

// pilots lists every name in scan order: the scored inputs, and the rest as
// pending. Call with mu held (or before the stream is shared).
func (st *Stream) pilots() ([]threat.PilotInput, []bool, int) {
	pilots := make([]threat.PilotInput, len(st.order))
	isPending := make([]bool, len(st.order))
	nPending := 0
	for i, n := range st.order {
		if p, ok := st.inputs[strings.ToLower(n)]; ok {
			pilots[i] = p
			continue
		}
		pilots[i] = threat.PilotInput{Name: n}
		isPending[i] = true
		nPending++
	}
	return pilots, isPending, nPending
}

// floored drops the per-pilot scores and, while names are still unscored,
// keeps the previous card's verdict when it ranks higher than the verdict so
// far, naming as driving only the capsuleers still on the card. Call with mu
// held (or before the stream is shared), after st.rows is updated.
func (st *Stream) floored(res threat.Result, scored int) threat.Result {
	res.Pilots = nil
	if scored < len(st.order) && st.floor != nil && threat.Rank(st.floor.Level) > threat.Rank(res.Verdict.Level) {
		on := make(map[int64]bool, len(st.rows))
		for _, r := range st.rows {
			if r.CharacterID != 0 {
				on[r.CharacterID] = true
			}
		}
		v := *st.floor
		v.Driving = nil
		for _, id := range st.floor.Driving {
			if on[id] {
				v.Driving = append(v.Driving, id)
			}
		}
		res.Verdict = v
	}
	return res
}

// Snapshot is the card so far: every row (carried and scored) in scan
// order, the verdict so far (floored, as in Update), and Scanning, Scored
// and Total.
func (st *Stream) Snapshot() Card {
	st.mu.Lock()
	defer st.mu.Unlock()
	card := st.header
	card.Result = st.result
	card.Rows = make([]Row, 0, len(st.order))
	watch := newWatchList()
	for _, n := range st.order {
		key := strings.ToLower(n)
		if r, ok := st.rows[key]; ok {
			card.Rows = append(card.Rows, r)
		}
		if p, ok := st.inputs[key]; ok {
			if p.Resolved {
				watch.add(p)
			} else {
				card.Unresolved = append(card.Unresolved, n)
			}
		}
	}
	card.Watch = watch.Watch
	card.Scored, card.Total = len(st.inputs), len(st.order)
	card.Scanning = card.Scored < card.Total
	// A Row always marshals, so hashCard cannot fail here.
	card.Hash, _ = hashCard(card.Result.Verdict, card.Rows)
	return card
}

// rowHash hashes a row, to tell whether it changed since it was sent.
func rowHash(r Row) (string, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return "", fmt.Errorf("hash row: %w", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
