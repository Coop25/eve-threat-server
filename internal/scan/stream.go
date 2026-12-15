package scan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

	mu     sync.Mutex
	inputs map[string]threat.PilotInput // scored capsuleers by key
	rows   map[string]Row               // carried and scored rows by key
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
		sent: map[string]string{}, inputs: map[string]threat.PilotInput{}, rows: map[string]Row{},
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
	if !st.holesLoaded {
		if err := st.s.loadHoles(ctx, &st.env, &st.took); err != nil {
			return Update{}, err
		}
		st.holesLoaded = true
	}
	batch := make([]threat.PilotInput, 0, len(chars))
	watch := newWatchList()
	for _, c := range chars {
		if _, in := st.index[strings.ToLower(c.Name)]; !in {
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
	if err := st.s.loadEntities(ctx, st.ent, watch.Corporations, watch.Alliances, &st.env, &st.took); err != nil {
		return Update{}, err
	}

	st.mu.Lock()
	defer st.mu.Unlock()
	for _, p := range batch {
		p.Kills = st.facts[p.CharacterID]
		st.inputs[strings.ToLower(p.Name)] = p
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
	pilots, isPending, nPending := st.pilots()
	res, rows := st.env.score(pilots, isPending, nPending, st.kills.kills, st.ent)
	var u Update
	for i, r := range rows {
		if isPending[i] {
			continue
		}
		h, err := rowHash(r)
		if err != nil {
			return Update{}, err
		}
		st.rows[r.Key] = r
		if st.sent[r.Key] != h {
			st.sent[r.Key] = h
			u.Rows = append(u.Rows, r)
		}
	}
	st.result = st.floored(res, len(st.inputs))
	u.Result, u.Scored, u.Total = st.result, len(st.inputs), len(st.order)
	return u, nil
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
// far.
func (st *Stream) floored(res threat.Result, scored int) threat.Result {
	res.Pilots = nil
	if scored < len(st.order) && st.floor != nil && threat.Rank(st.floor.Level) > threat.Rank(res.Verdict.Level) {
		res.Verdict = *st.floor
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
