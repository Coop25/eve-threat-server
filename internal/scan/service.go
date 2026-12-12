package scan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Coop25/eve-threat-server/internal/staticdata"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

const (
	// entityWindow is how far back corp and alliance activity is looked up.
	entityWindow = 7 * 24 * time.Hour
	// unlimitedWindow stands in for a Window of zero (no limit): the retention.
	unlimitedWindow = 365 * 24 * time.Hour
)

// NameResolver resolves character names; *esi.Resolver satisfies it.
type NameResolver interface {
	Resolve(ctx context.Context, names []string) ([]store.Character, []string, error)
}

// Service builds threat cards.
type Service struct {
	r    NameResolver
	st   *store.Store
	snap atomic.Pointer[staticdata.Snapshot]
	now  func() time.Time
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
}

// Row is one pilot on the card, in input order.
type Row struct {
	threat.PilotScore
	CorpName         string `json:"corp_name"`
	AllianceName     string `json:"alliance_name"`
	ZkillURL         string `json:"zkill_url"`
	CorpZkillURL     string `json:"corp_zkill_url"`
	AllianceZkillURL string `json:"alliance_zkill_url"`
}

// Watch lists the IDs on a card.
type Watch struct {
	Characters   []int64 `json:"characters"`
	Corporations []int64 `json:"corporations"`
	Alliances    []int64 `json:"alliances"`
}

// Card resolves the names, loads their kills and scores them. systemID 0
// means the system is unknown.
func (s *Service) Card(ctx context.Context, names []string, systemID int32, set threat.Settings) (Card, error) {
	now := s.now()
	snap := s.snap.Load()
	card := Card{SystemID: systemID, Space: threat.UnknownSpace}
	if systemID != 0 {
		if sec, ok := snap.SystemSecurity(systemID); ok {
			card.SystemName = snap.SystemName(systemID)
			card.Security = sec
			card.Space = threat.SecurityClass(sec, systemID)
		}
	}

	found, _, err := s.r.Resolve(ctx, names)
	if err != nil {
		return Card{}, fmt.Errorf("resolve names: %w", err)
	}
	byLower := make(map[string]store.Character, len(found))
	for _, c := range found {
		byLower[strings.ToLower(c.Name)] = c
	}

	window := set.Window
	if window <= 0 {
		window = unlimitedWindow
	}
	since := now.Add(-window)

	var charIDs, corpIDs, allianceIDs []int64
	seenC, seenCorp, seenAl := map[int64]bool{}, map[int64]bool{}, map[int64]bool{}
	pilots := make([]threat.PilotInput, 0, len(names))
	for _, n := range names {
		c, ok := byLower[strings.ToLower(n)]
		if !ok {
			card.Unresolved = append(card.Unresolved, n)
			pilots = append(pilots, threat.PilotInput{Name: n})
			continue
		}
		pilots = append(pilots, threat.PilotInput{
			CharacterID: c.ID, Name: c.Name, CorporationID: c.CorporationID,
			AllianceID: c.AllianceID, Resolved: true,
		})
		if !seenC[c.ID] {
			seenC[c.ID] = true
			charIDs = append(charIDs, c.ID)
		}
		if c.CorporationID != 0 && !seenCorp[c.CorporationID] {
			seenCorp[c.CorporationID] = true
			corpIDs = append(corpIDs, c.CorporationID)
		}
		if c.AllianceID != 0 && !seenAl[c.AllianceID] {
			seenAl[c.AllianceID] = true
			allianceIDs = append(allianceIDs, c.AllianceID)
		}
	}
	card.Watch = Watch{Characters: charIDs, Corporations: corpIDs, Alliances: allianceIDs}

	// Kills per pilot.
	aks, err := s.st.AttackerKillsSince(ctx, charIDs, since)
	if err != nil {
		return Card{}, err
	}
	var near map[int32]int
	if systemID != 0 && set.NearbyJumps > 0 {
		near = snap.JumpsWithin(systemID, set.NearbyJumps)
	}
	facts := killFacts(snap, near, aks)
	for i := range pilots {
		if pilots[i].Resolved {
			pilots[i].Kills = facts[pilots[i].CharacterID]
		}
	}

	recent, err := s.entityRecent(ctx, corpIDs, allianceIDs, now)
	if err != nil {
		return Card{}, err
	}
	holes, err := s.st.CoverageHolesAt(ctx, since, now)
	if err != nil {
		return Card{}, err
	}

	tctx := threat.Context{Now: now, Space: card.Space, CoverageHoles: len(holes) > 0, CoverageNote: coverageNote(holes, now),
		CoverageCaution: coverageCaution(holes, since, now), EntityRecent: recent}
	card.Result = threat.Evaluate(pilots, tctx, set)

	// Names and links.
	ids := make([]int64, 0, len(corpIDs)+len(allianceIDs))
	ids = append(ids, corpIDs...)
	ids = append(ids, allianceIDs...)
	ent, err := s.st.EntityNames(ctx, ids)
	if err != nil {
		return Card{}, err
	}
	card.Rows = make([]Row, len(pilots))
	for i, p := range pilots {
		row := Row{PilotScore: card.Result.Pilots[i]}
		if p.Resolved {
			row.ZkillURL = zkillURL("character", p.CharacterID)
			row.CorpName, row.CorpZkillURL = ent[p.CorporationID], zkillURL("corporation", p.CorporationID)
			row.AllianceName, row.AllianceZkillURL = ent[p.AllianceID], zkillURL("alliance", p.AllianceID)
		}
		card.Rows[i] = row
	}
	card.Result.Groups = enrichGroups(card.Result.Groups, pilots, ent)
	card.Hash, err = hashCard(card.Result.Verdict, card.Rows)
	if err != nil {
		return Card{}, err
	}
	return card, nil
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
			AttackerCount: k.AttackerCount, AttackerShipType: ak.ShipTypeID,
			AttackerShipGroup: g, VictimShipGroup: vg, VictimCategory: vc,
			VictimCharacterID: k.Victim.CharacterID,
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
