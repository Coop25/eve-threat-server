package scan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/staticdata"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

const (
	// entityWindow is how far back corp and alliance activity is looked up.
	entityWindow = 7 * 24 * time.Hour
	// unlimitedWindow stands in for a Window of zero (no limit): the retention.
	unlimitedWindow = 365 * 24 * time.Hour
	// LookupChunk is how many unknown names are looked up at ESI at a time
	// (Stream.Run scores each chunk; CardWithProgress sends a partial card
	// after each).
	LookupChunk = 250
	// BatchSize is how many capsuleers a Stream scores per batch.
	BatchSize = 100
)

// NameResolver resolves character names; *esi.Resolver satisfies it.
type NameResolver interface {
	Resolve(ctx context.Context, names []string) ([]store.Character, []string, error)
	// Cached returns what the name cache knows, without calling ESI: the
	// characters found and the names it has not seen.
	Cached(ctx context.Context, names []string) ([]store.Character, []string, error)
	// ResolveWithProgress is Resolve reporting names checked at ESI so far
	// out of the names that needed it.
	ResolveWithProgress(ctx context.Context, names []string, onProgress func(done, total int)) ([]store.Character, []string, error)
}

// Progress stages reported by CardWithProgress (StageNames also names
// Stream.Run's onLookup progress).
const (
	// StageNames: looking up names the server has not seen (done/total).
	StageNames = "names"
	// StageHistory: loading and scoring the kill history (0/0).
	StageHistory = "history"
)

// CachedIDs returns the character IDs the name cache knows for names, by
// lower-cased name, without calling ESI.
func (s *Service) CachedIDs(ctx context.Context, names []string) (map[string]int64, error) {
	found, _, err := s.r.Cached(ctx, names)
	if err != nil {
		return nil, fmt.Errorf("cached names: %w", err)
	}
	ids := make(map[string]int64, len(found))
	for _, c := range found {
		ids[strings.ToLower(c.Name)] = c.ID
	}
	return ids, nil
}

// Service builds threat cards.
type Service struct {
	r    NameResolver
	st   *store.Store
	snap atomic.Pointer[staticdata.Snapshot]
	now  func() time.Time
	// labels is the latest label match rate (SetLabelQuality); nil until
	// measured.
	labels atomic.Pointer[LabelQuality]

	onScored atomic.Pointer[func(time.Duration)] // see SetOnCardScored
}

// NewService builds a Service. A nil now defaults to time.Now.
func NewService(r NameResolver, st *store.Store, snap *staticdata.Snapshot, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	s := &Service{r: r, st: st, now: now}
	s.snap.Store(snap)
	return s
}

// SetOnCardScored sets a function told how long each full card (Card or
// CardWithProgress, not QuickCard) took, name lookup included.
func (s *Service) SetOnCardScored(f func(d time.Duration)) { s.onScored.Store(&f) }

// SetSnapshot swaps in a refreshed static data snapshot.
func (s *Service) SetSnapshot(snap *staticdata.Snapshot) { s.snap.Store(snap) }

// Card is the scored picture of one system's local.
type Card struct {
	SystemID   int32         `json:"system_id"`
	SystemName string        `json:"system_name"`
	Security   float64       `json:"security"`
	Space      threat.Space  `json:"space"`
	Result     threat.Result `json:"result"`
	Rows       []Row         `json:"rows"`
	Unresolved []string      `json:"unresolved"`
	Watch      Watch         `json:"watch"` // IDs on this card, for live re-scoring
	Hash       string        `json:"hash"`  // sha256 of verdict+rows, to detect changes
	// Partial marks a card scored from the name cache only (QuickCard); the
	// final card follows.
	Partial bool `json:"partial"`
	// Pending are the names still being looked up on a partial card.
	Pending []string `json:"pending,omitempty"`
	// Compared is set when the live hub compared this scan with the
	// system's previous live scan; Arrived and Left are the difference
	// (Arrived as pasted, in scan order). The service leaves them empty.
	Compared bool       `json:"compared"`
	Arrived  []string   `json:"arrived,omitempty"`
	Left     []Departed `json:"left,omitempty"`
	// Scanning marks a streamed card still being scored; Scored and Total
	// count the distinct names scored so far and in the scan.
	Scanning bool `json:"scanning,omitempty"`
	Scored   int  `json:"scored,omitempty"`
	Total    int  `json:"total,omitempty"`
}

// Departed is a capsuleer in the previous scan who is not in this one.
// CharacterID is 0 when the previous card did not resolve the name.
type Departed struct {
	Name        string `json:"name"`
	CharacterID int64  `json:"character_id"`
}

// Row is one pilot on the card, in input order.
type Row struct {
	// Key is the lower-cased name: a row carries over between scans of a
	// system by it.
	Key string `json:"key"`
	threat.PilotScore
	// Pending marks a name still being looked up (partial cards only): it is
	// neither resolved nor unresolved yet, and not scored.
	Pending          bool   `json:"pending"`
	CorpName         string `json:"corp_name"`
	AllianceName     string `json:"alliance_name"`
	ZkillURL         string `json:"zkill_url"`
	CorpZkillURL     string `json:"corp_zkill_url"`
	AllianceZkillURL string `json:"alliance_zkill_url"`
	// CorporationID and AllianceID let the page mark the corp or alliance
	// blue or watched; 0 when unknown or none.
	CorporationID int64 `json:"corporation_id,omitempty"`
	AllianceID    int64 `json:"alliance_id,omitempty"`
	// CorpGankers and AllianceGankers count the other capsuleers who ganked
	// in the window while in this capsuleer's corporation or alliance (the
	// capsuleer themselves is not counted).
	CorpGankers     int `json:"corp_gankers,omitempty"`
	AllianceGankers int `json:"alliance_gankers,omitempty"`
}

// Watch lists the IDs on a card.
type Watch struct {
	Characters   []int64 `json:"characters"`
	Corporations []int64 `json:"corporations"`
	Alliances    []int64 `json:"alliances"`
}

// Card resolves the names (cached affiliations as they are), loads their
// kills and scores them: a Stream run to the end, one row per distinct name.
// systemID 0 means the system is unknown. It logs its timings at debug level
// (re-scores call it). An error is a *ScanError.
func (s *Service) Card(ctx context.Context, names []string, systemID int32, set threat.Settings) (Card, error) {
	start := time.Now()
	st := s.NewStream(names, systemID, set, nil)
	if err := st.Run(ctx, nil, nil); err != nil {
		return Card{}, err
	}
	card := st.Snapshot()
	if f := s.onScored.Load(); f != nil && *f != nil {
		(*f)(time.Since(start))
	}
	logScored(ctx, slog.LevelDebug, len(names), st.cachedN, st.esiFound, st.resolveTook, st.took)
	return card, nil
}

// logScored logs one line with a scored card's counts and timings (no names).
func logScored(ctx context.Context, level slog.Level, names, cached, esiResolved int, resolve time.Duration, t buildTimings) {
	slog.Log(ctx, level, "scan: card scored", "names", names, "cached", cached, "esi_resolved", esiResolved,
		"resolve", resolve.Round(time.Millisecond), "kill_query", t.killQuery.Round(time.Millisecond),
		"entity_activity", t.entityActivity.Round(time.Millisecond), "gankers", t.gankers.Round(time.Millisecond),
		"coverage", t.holes.Round(time.Millisecond), "entity_names", t.names.Round(time.Millisecond),
		"scoring", t.scoring.Round(time.Millisecond))
}

// CardWithProgress scores the names unstreamed (every name re-resolved, one
// row per name as pasted), reporting its stages: StageNames with the names
// looked up at ESI so far (only when some names needed ESI), then
// StageHistory before the kill query. A nil onProgress is allowed. With
// onPartial set, a big local's unknown names are looked up LookupChunk at a
// time and onPartial gets a partial card (like QuickCard's) after each chunk
// but the last, so the page fills in while the rest is looked up. It logs
// one info line with the counts and timings (no names).
func (s *Service) CardWithProgress(ctx context.Context, names []string, systemID int32, set threat.Settings, onProgress func(stage string, done, total int), onPartial func(Card)) (Card, error) {
	start := time.Now()
	needESI := 0
	var kc *killCache
	var found []store.Character
	var err error
	if onPartial != nil {
		kc = &killCache{have: map[int64]bool{}}
		found, needESI, err = s.resolveInChunks(ctx, names, systemID, set, onProgress, onPartial, kc)
	} else {
		found, _, err = s.r.ResolveWithProgress(ctx, names, func(done, total int) {
			needESI = total
			if onProgress != nil {
				onProgress(StageNames, done, total)
			}
		})
	}
	if err != nil {
		return Card{}, fmt.Errorf("resolve names: %w", err)
	}
	resolveTook := time.Since(start)
	if onProgress != nil {
		onProgress(StageHistory, 0, 0)
	}
	card, t, err := s.build(ctx, names, systemID, set, found, nil, kc)
	if err != nil {
		return Card{}, err
	}
	if f := s.onScored.Load(); f != nil && *f != nil {
		(*f)(time.Since(start))
	}
	cached := distinctNames(names) - needESI
	logScored(ctx, slog.LevelInfo, len(names), cached, len(found)-cached, resolveTook, t)
	return card, nil
}

// QuickCard is Card from the name cache alone, with no ESI call: names the
// cache does not know are pending rows (listed in Pending, not in
// Unresolved) and the verdict is built from the known capsuleers only. The
// card is marked Partial.
func (s *Service) QuickCard(ctx context.Context, names []string, systemID int32, set threat.Settings) (Card, error) {
	found, missing, err := s.r.Cached(ctx, names)
	if err != nil {
		return Card{}, fmt.Errorf("cached names: %w", err)
	}
	pending := make(map[string]bool, len(missing))
	for _, n := range missing {
		pending[strings.ToLower(n)] = true
	}
	card, _, err := s.build(ctx, names, systemID, set, found, pending, nil)
	if err != nil {
		return Card{}, err
	}
	card.Partial = true
	return card, nil
}

// resolveInChunks resolves names like ResolveWithProgress, but looks the
// names the cache does not know up LookupChunk at a time, reporting
// StageNames after each chunk and sending onPartial a partial card scored
// with the names known so far (the rest pending). It returns the characters
// found and how many names needed ESI.
func (s *Service) resolveInChunks(ctx context.Context, names []string, systemID int32, set threat.Settings, onProgress func(stage string, done, total int), onPartial func(Card), kc *killCache) ([]store.Character, int, error) {
	known, missing, err := s.r.Cached(ctx, names)
	if err != nil {
		return nil, 0, err
	}
	report := func(done, total int) {
		if onProgress != nil {
			onProgress(StageNames, done, total)
		}
	}
	if len(missing) <= LookupChunk {
		// One lookup is as fast as it gets: no partial cards.
		found, _, err := s.r.ResolveWithProgress(ctx, names, report)
		return found, len(missing), err
	}
	pending := make(map[string]bool, len(missing))
	for _, n := range missing {
		pending[strings.ToLower(n)] = true
	}
	for start := 0; start < len(missing); start += LookupChunk {
		end := min(start+LookupChunk, len(missing))
		got, _, err := s.r.Resolve(ctx, missing[start:end])
		if err != nil {
			return nil, 0, err
		}
		known = append(known, got...)
		for _, n := range missing[start:end] {
			delete(pending, strings.ToLower(n))
		}
		report(end, len(missing))
		if end == len(missing) {
			break
		}
		card, _, err := s.build(ctx, names, systemID, set, known, pending, kc)
		if err != nil {
			return nil, 0, err
		}
		card.Partial = true
		onPartial(card)
	}
	// The names found so far again, to refresh the cached ones' stale
	// corporations and alliances (the new ones are fresh: no ESI call).
	knownNames := make([]string, len(known))
	for i, c := range known {
		knownNames[i] = c.Name
	}
	found, _, err := s.r.Resolve(ctx, knownNames)
	return found, len(missing), err
}

// killCache keeps the kills already loaded for one card's characters, so the
// partial cards of a chunked lookup only query the newly found ones.
type killCache struct {
	have  map[int64]bool
	kills []store.AttackerKill
}

// attackerKills returns the kills of ids since the cutoff, from kc where it
// has them (kc nil: all from the store).
func (s *Service) attackerKills(ctx context.Context, kc *killCache, ids []int64, since time.Time) ([]store.AttackerKill, error) {
	if kc == nil {
		return s.st.AttackerKillsSince(ctx, ids, since)
	}
	var need []int64
	for _, id := range ids {
		if !kc.have[id] {
			need = append(need, id)
		}
	}
	if len(need) > 0 {
		aks, err := s.st.AttackerKillsSince(ctx, need, since)
		if err != nil {
			return nil, err
		}
		kc.kills = append(kc.kills, aks...)
		for _, id := range need {
			kc.have[id] = true
		}
	}
	want := make(map[int64]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	out := make([]store.AttackerKill, 0, len(kc.kills))
	for _, ak := range kc.kills {
		if want[ak.CharacterID] {
			out = append(out, ak)
		}
	}
	return out, nil
}

func distinctNames(names []string) int {
	seen := make(map[string]bool, len(names))
	for _, n := range names {
		seen[strings.ToLower(n)] = true
	}
	return len(seen)
}

// buildTimings are how long build's main steps took.
type buildTimings struct {
	killQuery, scoring                    time.Duration
	entityActivity, gankers, holes, names time.Duration
}

// header is a card with only its system filled in.
func (s *Service) header(systemID int32) Card {
	snap := s.snap.Load()
	card := Card{SystemID: systemID, Space: threat.UnknownSpace}
	if systemID != 0 {
		if sec, ok := snap.SystemSecurity(systemID); ok {
			card.SystemName = snap.SystemName(systemID)
			card.Security = sec
			card.Space = threat.SecurityClass(sec, systemID)
		}
	}
	return card
}

// scoreEnv is what every capsuleer of one card is scored against: the
// clock, the kill window, the system, the coverage of the kill history and
// the label quality. Coverage holes are filled in by loadHoles.
type scoreEnv struct {
	now, since time.Time
	snap       *staticdata.Snapshot
	near       map[int32]int // system IDs to jumps from the scanned system
	tctx       threat.Context
	labels     LabelQuality
	set        threat.Settings
}

// newScoreEnv sets up scoring for a card of the system (header's space),
// without any query.
func (s *Service) newScoreEnv(systemID int32, space threat.Space, set threat.Settings) scoreEnv {
	now := s.now()
	window := set.Window
	if window <= 0 {
		window = unlimitedWindow
	}
	e := scoreEnv{now: now, since: now.Add(-window), snap: s.snap.Load(), labels: s.LabelQuality(), set: set,
		tctx: threat.Context{Now: now, Space: space}}
	if systemID != 0 && set.NearbyJumps > 0 {
		e.near = e.snap.JumpsWithin(systemID, set.NearbyJumps)
	}
	return e
}

// loadHoles loads the kill history's coverage holes in the window into e.
func (s *Service) loadHoles(ctx context.Context, e *scoreEnv, t *buildTimings) error {
	start := time.Now()
	holes, err := s.st.CoverageHolesAt(ctx, e.since, e.now)
	if err != nil {
		return err
	}
	t.holes += time.Since(start)
	e.tctx.CoverageHoles = len(holes) > 0
	e.tctx.CoverageNote = coverageNote(holes, e.now)
	e.tctx.CoverageCaution = coverageCaution(holes, e.since, e.now)
	return nil
}

func (e *scoreEnv) spaceOf(sys int32) threat.Space {
	if sec, ok := e.snap.SystemSecurity(sys); ok {
		return threat.SecurityClass(sec, sys)
	}
	return threat.UnknownSpace
}

// entityData is what a card knows about its corporations and alliances
// (whose IDs do not collide, so they share the maps).
type entityData struct {
	loaded  map[int64]bool
	recent  map[int64]threat.EntityActivity
	gankers map[int64][]int64
	names   map[int64]string
}

func newEntityData() *entityData {
	return &entityData{loaded: map[int64]bool{}, recent: map[int64]threat.EntityActivity{},
		gankers: map[int64][]int64{}, names: map[int64]string{}}
}

// loadEntities loads the recent activity, ganker sets and names of the
// corporations and alliances that ent does not have yet.
func (s *Service) loadEntities(ctx context.Context, ent *entityData, corpIDs, allianceIDs []int64, e *scoreEnv, t *buildTimings) error {
	notLoaded := func(ids []int64) []int64 {
		var out []int64
		for _, id := range ids {
			if !ent.loaded[id] {
				out = append(out, id)
			}
		}
		return out
	}
	corps, alliances := notLoaded(corpIDs), notLoaded(allianceIDs)
	if len(corps) == 0 && len(alliances) == 0 {
		return nil
	}
	start := time.Now()
	recent, err := s.entityRecent(ctx, corps, alliances, e.now)
	if err != nil {
		return err
	}
	t.entityActivity += time.Since(start)
	start = time.Now()
	gankers, err := s.st.EntityGankersSince(ctx, corps, alliances, e.since)
	if err != nil {
		return err
	}
	t.gankers += time.Since(start)
	ids := append(append(make([]int64, 0, len(corps)+len(alliances)), corps...), alliances...)
	start = time.Now()
	names, err := s.st.EntityNames(ctx, ids)
	if err != nil {
		return err
	}
	t.names += time.Since(start)
	for id, a := range recent {
		ent.recent[id] = a
	}
	for id, g := range gankers {
		ent.gankers[id] = g
	}
	for id, n := range names {
		ent.names[id] = n
	}
	for _, id := range ids {
		ent.loaded[id] = true
	}
	return nil
}

// score evaluates the pilots (pending ones left out, see evaluate) and
// builds a row for each, in order. aks are the kills of the scored
// capsuleers, for the label warning.
func (e *scoreEnv) score(pilots []threat.PilotInput, isPending []bool, nPending int, aks []store.AttackerKill, ent *entityData) (threat.Result, []Row) {
	tctx := e.tctx
	tctx.EntityRecent = ent.recent
	res := evaluate(pilots, isPending, nPending, tctx, e.set)
	res.Verdict.LabelWarning = labelWarning(e.labels, aks, e.spaceOf, e.set.IncludePadding)
	rows := make([]Row, len(pilots))
	for i, p := range pilots {
		row := Row{Key: strings.ToLower(p.Name), PilotScore: res.Pilots[i], Pending: isPending[i]}
		if p.Resolved {
			row.ZkillURL = zkillURL("character", p.CharacterID)
			row.CorporationID, row.AllianceID = p.CorporationID, p.AllianceID
			row.CorpName, row.CorpZkillURL = ent.names[p.CorporationID], zkillURL("corporation", p.CorporationID)
			row.AllianceName, row.AllianceZkillURL = ent.names[p.AllianceID], zkillURL("alliance", p.AllianceID)
			row.CorpGankers = othersIn(ent.gankers[p.CorporationID], p.CharacterID)
			row.AllianceGankers = othersIn(ent.gankers[p.AllianceID], p.CharacterID)
		}
		rows[i] = row
	}
	res.Groups = enrichGroups(res.Groups, pilots, ent.names)
	return res, rows
}

// watchList builds a Watch, each ID listed once.
type watchList struct {
	Watch
	seenC, seenCorp, seenAl map[int64]bool
}

func newWatchList() *watchList {
	return &watchList{seenC: map[int64]bool{}, seenCorp: map[int64]bool{}, seenAl: map[int64]bool{}}
}

// add lists a resolved capsuleer's character, corporation and alliance IDs.
func (w *watchList) add(p threat.PilotInput) {
	if !w.seenC[p.CharacterID] {
		w.seenC[p.CharacterID] = true
		w.Characters = append(w.Characters, p.CharacterID)
	}
	if p.CorporationID != 0 && !w.seenCorp[p.CorporationID] {
		w.seenCorp[p.CorporationID] = true
		w.Corporations = append(w.Corporations, p.CorporationID)
	}
	if p.AllianceID != 0 && !w.seenAl[p.AllianceID] {
		w.seenAl[p.AllianceID] = true
		w.Alliances = append(w.Alliances, p.AllianceID)
	}
}

// build scores the names given the resolved characters. Names in pending
// (lowercased) become pending rows: not scored, not unresolved. kc, when
// set, reuses kills already loaded for this card.
func (s *Service) build(ctx context.Context, names []string, systemID int32, set threat.Settings, found []store.Character, pending map[string]bool, kc *killCache) (Card, buildTimings, error) {
	var t buildTimings
	card := s.header(systemID)
	env := s.newScoreEnv(systemID, card.Space, set)

	byLower := make(map[string]store.Character, len(found))
	for _, c := range found {
		byLower[strings.ToLower(c.Name)] = c
	}

	watch := newWatchList()
	pilots := make([]threat.PilotInput, 0, len(names))
	isPending := make([]bool, len(names))
	for i, n := range names {
		lower := strings.ToLower(n)
		c, ok := byLower[lower]
		if !ok {
			if pending[lower] {
				isPending[i] = true
				card.Pending = append(card.Pending, n)
			} else {
				card.Unresolved = append(card.Unresolved, n)
			}
			pilots = append(pilots, threat.PilotInput{Name: n})
			continue
		}
		p := threat.PilotInput{
			CharacterID: c.ID, Name: c.Name, CorporationID: c.CorporationID,
			AllianceID: c.AllianceID, Resolved: true,
		}
		pilots = append(pilots, p)
		watch.add(p)
	}
	card.Watch = watch.Watch

	// Kills per pilot.
	queryStart := time.Now()
	aks, err := s.attackerKills(ctx, kc, card.Watch.Characters, env.since)
	if err != nil {
		return Card{}, t, err
	}
	t.killQuery = time.Since(queryStart)
	scoreStart := time.Now()
	facts := killFacts(env.snap, env.near, aks)
	for i := range pilots {
		if pilots[i].Resolved {
			pilots[i].Kills = facts[pilots[i].CharacterID]
		}
	}

	ent := newEntityData()
	if err := s.loadEntities(ctx, ent, card.Watch.Corporations, card.Watch.Alliances, &env, &t); err != nil {
		return Card{}, t, err
	}
	if err := s.loadHoles(ctx, &env, &t); err != nil {
		return Card{}, t, err
	}
	card.Result, card.Rows = env.score(pilots, isPending, len(card.Pending), aks, ent)
	card.Hash, err = hashCard(card.Result.Verdict, card.Rows)
	if err != nil {
		return Card{}, t, err
	}
	t.scoring = time.Since(scoreStart)
	return card, t, nil
}

// evaluate scores the pilots, leaving pending ones (isPending, nPending of
// them) out of the scoring and the verdict: they come back as unknown,
// unscored entries in their place.
func evaluate(pilots []threat.PilotInput, isPending []bool, nPending int, tctx threat.Context, set threat.Settings) threat.Result {
	if nPending == 0 {
		return threat.Evaluate(pilots, tctx, set)
	}
	scored := make([]threat.PilotInput, 0, len(pilots)-nPending)
	for i, p := range pilots {
		if !isPending[i] {
			scored = append(scored, p)
		}
	}
	res := threat.Evaluate(scored, tctx, set)
	all := make([]threat.PilotScore, len(pilots))
	j := 0
	for i, p := range pilots {
		if isPending[i] {
			all[i] = threat.PilotScore{Name: p.Name, Level: threat.LevelUnknown}
			continue
		}
		all[i] = res.Pilots[j]
		j++
	}
	res.Pilots = all
	lookingUp := fmt.Sprintf("%d %s", nPending, map[bool]string{true: "capsuleer", false: "capsuleers"}[nPending == 1])
	switch {
	case len(scored) == 0:
		res.Verdict.Headline = "Looking up " + lookingUp
	case res.Verdict.Level == threat.VerdictQuiet:
		// Not safe yet: the rest of local is still being looked up.
		res.Verdict.Headline = "Looks quiet so far, looking up " + lookingUp
	}
	return res
}

// othersIn counts the IDs that are not self.
func othersIn(ids []int64, self int64) int {
	n := 0
	for _, id := range ids {
		if id != self {
			n++
		}
	}
	return n
}

func zkillURL(kind string, id int64) string {
	if id == 0 {
		return ""
	}
	return "https://zkillboard.com/" + kind + "/" + strconv.FormatInt(id, 10) + "/"
}

// killFacts turns attacker kills into scoring facts per character. near maps
// system IDs to jumps from the scanned system (nil when it is unknown).
func killFacts(snap *staticdata.Snapshot, near map[int32]int, aks []store.AttackerKill) map[int64][]threat.KillFact {
	spaces := map[int32]threat.Space{}
	facts := map[int64][]threat.KillFact{}
	for _, ak := range aks {
		k := ak.Killmail
		sp, ok := spaces[k.SystemID]
		if !ok {
			sp = threat.UnknownSpace
			if sec, known := snap.SystemSecurity(k.SystemID); known {
				sp = threat.SecurityClass(sec, k.SystemID)
			}
			spaces[k.SystemID] = sp
		}
		jumps := -1
		if j, in := near[k.SystemID]; in {
			jumps = j
		}
		g, _ := snap.ShipGroup(ak.ShipTypeID)
		vg, _ := snap.ShipGroup(k.Victim.ShipTypeID)
		vc, _ := snap.ShipCategory(k.Victim.ShipTypeID)
		facts[ak.CharacterID] = append(facts[ak.CharacterID], threat.KillFact{
			Time: k.Time, JumpsAway: jumps, Space: sp, Labels: k.Labels,
			LabelsOurs:    k.LabelSource == killmail.SourceArchive,
			AttackerCount: k.AttackerCount, AttackerShipType: ak.ShipTypeID,
			AttackerShipGroup: g, VictimShipGroup: vg, VictimCategory: vc,
			VictimCharacterID: k.Victim.CharacterID, VictimShipType: k.Victim.ShipTypeID,
		})
	}
	return facts
}

// entityRecent returns each corporation's and alliance's distinct killmails
// and ganks over the last 7 days, aggregated in SQL. Capped is never set: the
// counts are exact. IDs of 0 are dropped by the store (0 means "none" there
// and would match every unaffiliated attacker).
func (s *Service) entityRecent(ctx context.Context, corpIDs, allianceIDs []int64, now time.Time) (map[int64]threat.EntityActivity, error) {
	counts, err := s.st.EntityActivitySince(ctx, corpIDs, allianceIDs, now.Add(-entityWindow))
	if err != nil {
		return nil, err
	}
	out := make(map[int64]threat.EntityActivity, len(counts))
	for id, c := range counts {
		out[id] = threat.EntityActivity{Kills: c.Kills, Ganks: c.Ganks}
	}
	return out, nil
}

// enrichGroups replaces "in same corp/alliance" with the entity's name when
// it is cached, e.g. "possible fleet: 2 in Hunters Inc".
func enrichGroups(groups []threat.GroupSignal, pilots []threat.PilotInput, names map[int64]string) []threat.GroupSignal {
	if len(groups) == 0 {
		return groups
	}
	byID := map[int64]threat.PilotInput{}
	for _, p := range pilots {
		if p.Resolved {
			byID[p.CharacterID] = p
		}
	}
	out := make([]threat.GroupSignal, len(groups))
	for i, g := range groups {
		out[i] = g
		if len(g.MemberIDs) == 0 {
			continue
		}
		p := byID[g.MemberIDs[0]]
		for _, k := range []struct {
			suffix string
			id     int64
		}{{"in same corp", p.CorporationID}, {"in same alliance", p.AllianceID}} {
			if n := names[k.id]; n != "" && strings.HasSuffix(g.Label, k.suffix) {
				out[i].Label = strings.TrimSuffix(g.Label, k.suffix) + "in " + n
			}
		}
	}
	return out
}

// hashCard hashes the verdict and rows. Nothing time-of-render is in them.
func hashCard(v threat.Verdict, rows []Row) (string, error) {
	b, err := json.Marshal(struct {
		Verdict threat.Verdict
		Rows    []Row
	}{v, rows})
	if err != nil {
		return "", fmt.Errorf("hash card: %w", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
