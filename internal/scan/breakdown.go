package scan

import (
	"context"
	"errors"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/Coop25/eve-threat-server/internal/staticdata"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

// MaxBreakdownKills is how many kills a Breakdown lists, newest first.
const MaxBreakdownKills = 200

// MaxBreakdownHulls is how many attacking hulls a Breakdown names.
const MaxBreakdownHulls = 5

// MaxBreakdownLosses is how many losses a Breakdown lists, newest first.
const MaxBreakdownLosses = 10

// ErrUnknownCharacter means the character ID is not in the name cache.
var ErrUnknownCharacter = errors.New("unknown character")

// Breakdown explains, kill by kill, why a capsuleer has the threat level
// they have under the viewer's settings.
type Breakdown struct {
	Capsuleer BreakdownCapsuleer `json:"capsuleer"`
	// SystemID is the system the level is scored for; 0 is unknown.
	SystemID int32            `json:"system_id"`
	Summary  BreakdownSummary `json:"summary"`
	// Kills are the newest MaxBreakdownKills kills in the window.
	Kills []BreakdownKill `json:"kills"`
	// Hulls are the ships they killed in most, over every kill in the
	// window: most kills first, then by name; at most MaxBreakdownHulls.
	Hulls []HullCount `json:"hulls"`
	// Hours counts every kill in the window by UTC (EVE time) hour.
	Hours [24]int `json:"hours"`
	// Losses are their newest losses in the window that this server has.
	Losses []BreakdownLoss `json:"losses"`
	// Concord is what they lost to CONCORD in the window.
	Concord BreakdownConcord `json:"concord"`
}

// BreakdownConcord counts a capsuleer's losses to CONCORD in the window;
// NoKill had no kill of theirs just before. List has the newest
// MaxBreakdownLosses.
type BreakdownConcord struct {
	Losses int                    `json:"losses"`
	NoKill int                    `json:"no_kill"`
	List   []BreakdownConcordLoss `json:"list"`
}

// BreakdownConcordLoss is one ship lost to CONCORD, with the kill it paid
// for; KillURL is empty when no kill was found.
type BreakdownConcordLoss struct {
	BreakdownLoss
	KillShipName string `json:"kill_ship_name"`
	KillURL      string `json:"kill_url"`
}

// HullCount is how many kills a capsuleer made in one ship type.
type HullCount struct {
	ShipTypeID int32  `json:"ship_type_id"`
	Name       string `json:"name"`
	Count      int    `json:"count"`
	// Tag is "gank" for a gank hull, "hunter" for a hunter hull, else "".
	Tag string `json:"tag"`
}

// BreakdownLoss is one kill where the capsuleer was the victim.
type BreakdownLoss struct {
	KillmailID int64        `json:"killmail_id"`
	Time       time.Time    `json:"time"`
	SystemID   int32        `json:"system_id"`
	SystemName string       `json:"system_name"`
	Security   float64      `json:"security"`
	Space      threat.Space `json:"space"`
	ShipTypeID int32        `json:"ship_type_id"`
	ShipName   string       `json:"ship_name"`
	Attackers  int          `json:"attackers"`
	Value      float64      `json:"value"`
	ZkillURL   string       `json:"zkill_url"`
}

// BreakdownCapsuleer names the capsuleer and links them on zKillboard.
type BreakdownCapsuleer struct {
	CharacterID      int64  `json:"character_id"`
	Name             string `json:"name"`
	CorpName         string `json:"corp_name"`
	AllianceName     string `json:"alliance_name"`
	ZkillURL         string `json:"zkill_url"`
	CorpZkillURL     string `json:"corp_zkill_url"`
	AllianceZkillURL string `json:"alliance_zkill_url"`
}

// BreakdownSummary counts every kill in the window, listed or not.
type BreakdownSummary struct {
	Kills   int          `json:"kills"`
	Counted int          `json:"counted"`
	Level   threat.Level `json:"level"`
	Hunter  bool         `json:"hunter"`
	Ganker  bool         `json:"ganker"`
	// WindowDays is the settings window in days; 0 means no limit.
	WindowDays int `json:"window_days"`
	// ByCategory has the counting categories first, then the biggest.
	ByCategory []CategoryCount `json:"by_category"`
}

// CategoryCount is how many kills fell in one category.
type CategoryCount struct {
	Category    string `json:"category"`
	Label       string `json:"label"`
	Count       int    `json:"count"`
	Counts      bool   `json:"counts"`
	Explanation string `json:"explanation"`
}

// BreakdownKill is one kill with its category.
type BreakdownKill struct {
	KillmailID       int64             `json:"killmail_id"`
	Time             time.Time         `json:"time"`
	SystemID         int32             `json:"system_id"`
	SystemName       string            `json:"system_name"`
	Security         float64           `json:"security"`
	Space            threat.Space      `json:"space"`
	VictimShipType   int32             `json:"victim_ship_type"`
	VictimShipName   string            `json:"victim_ship_name"`
	VictimGroupName  string            `json:"victim_group_name"`
	AttackerShipName string            `json:"attacker_ship_name"`
	Attackers        int               `json:"attackers"`
	Category         string            `json:"category"`
	Counts           bool              `json:"counts"`
	Explanation      string            `json:"explanation"`
	Note             string            `json:"note"`
	Steps            []threat.Step     `json:"steps"`
	Confidence       threat.Confidence `json:"confidence"`
	ZkillURL         string            `json:"zkill_url"`
}

// KillBreakdown loads a capsuleer's kills in the settings window (the same
// query and facts as a card), classifies each with threat.ExplainKills and
// scores them for systemID (0: unknown system), so the level matches the
// capsuleer's badge on a card of that system. It returns
// ErrUnknownCharacter when the name cache does not know characterID.
func (s *Service) KillBreakdown(ctx context.Context, characterID int64, systemID int32, set threat.Settings) (Breakdown, error) {
	c, ok, err := s.st.CharacterByID(ctx, characterID)
	if err != nil {
		return Breakdown{}, err
	}
	if !ok {
		return Breakdown{}, ErrUnknownCharacter
	}
	now := s.now()
	snap := s.snap.Load()
	space := threat.UnknownSpace
	if systemID != 0 {
		if sec, known := snap.SystemSecurity(systemID); known {
			space = threat.SecurityClass(sec, systemID)
		}
	}
	window := set.Window
	if window <= 0 {
		window = unlimitedWindow
	}
	aks, err := s.st.AttackerKillsSince(ctx, []int64{characterID}, now.Add(-window))
	if err != nil {
		return Breakdown{}, err
	}
	var near map[int32]int
	if systemID != 0 && set.NearbyJumps > 0 {
		near = snap.JumpsWithin(systemID, set.NearbyJumps)
	}
	facts := killFacts(snap, near, aks)[characterID] // in aks order: newest first
	tctx := threat.Context{Now: now, Space: space}
	exps := threat.ExplainKills(facts, tctx, set)
	score := threat.Evaluate([]threat.PilotInput{{CharacterID: characterID, Name: c.Name, Resolved: true, Kills: facts}}, tctx, set).Pilots[0]

	ent, err := s.st.EntityNames(ctx, []int64{c.CorporationID, c.AllianceID})
	if err != nil {
		return Breakdown{}, err
	}
	b := Breakdown{
		Capsuleer: BreakdownCapsuleer{
			CharacterID: characterID, Name: c.Name, CorpName: ent[c.CorporationID], AllianceName: ent[c.AllianceID],
			ZkillURL: zkillURL("character", characterID), CorpZkillURL: zkillURL("corporation", c.CorporationID),
			AllianceZkillURL: zkillURL("alliance", c.AllianceID),
		},
		SystemID: systemID,
		Summary: BreakdownSummary{
			Kills: len(facts), Level: score.Level, Hunter: score.Hunter, Ganker: score.Ganker,
			ByCategory: []CategoryCount{},
		},
		Kills: make([]BreakdownKill, 0, min(len(facts), MaxBreakdownKills)),
	}
	if set.Window > 0 {
		b.Summary.WindowDays = int(math.Round(set.Window.Hours() / 24))
	}
	byCat := map[string]int{}
	for i, e := range exps {
		if e.Counts {
			b.Summary.Counted++
		}
		j, seen := byCat[e.Category]
		if !seen {
			j = len(b.Summary.ByCategory)
			byCat[e.Category] = j
			b.Summary.ByCategory = append(b.Summary.ByCategory, CategoryCount{
				Category: e.Category, Label: threat.CategoryLabel(e.Category), Explanation: threat.CategoryText(e.Category),
			})
		}
		b.Summary.ByCategory[j].Count++
		b.Summary.ByCategory[j].Counts = b.Summary.ByCategory[j].Counts || e.Counts
		if i < MaxBreakdownKills {
			b.Kills = append(b.Kills, breakdownKill(snap, aks[i], facts[i], e))
		}
	}
	order := map[string]int{}
	for i, cat := range threat.Categories {
		order[cat] = i
	}
	b.Hulls = topHulls(snap, aks)
	for _, ak := range aks {
		b.Hours[ak.Killmail.Time.UTC().Hour()]++
	}
	losses, err := s.st.LossesSince(ctx, characterID, now.Add(-window), MaxBreakdownLosses)
	if err != nil {
		return Breakdown{}, err
	}
	b.Losses = make([]BreakdownLoss, 0, len(losses))
	for _, l := range losses {
		b.Losses = append(b.Losses, breakdownLoss(snap, l))
	}
	if b.Concord, err = s.breakdownConcord(ctx, snap, characterID, now.Add(-window)); err != nil {
		return Breakdown{}, err
	}
	sort.SliceStable(b.Summary.ByCategory, func(i, j int) bool {
		a, c := b.Summary.ByCategory[i], b.Summary.ByCategory[j]
		if a.Counts != c.Counts {
			return a.Counts
		}
		if a.Count != c.Count {
			return a.Count > c.Count
		}
		return order[a.Category] < order[c.Category]
	})
	return b, nil
}

func breakdownLoss(snap *staticdata.Snapshot, l store.Loss) BreakdownLoss {
	sec, known := snap.SystemSecurity(l.SystemID)
	sp := threat.UnknownSpace
	if known {
		sp = threat.SecurityClass(sec, l.SystemID)
	}
	return BreakdownLoss{
		KillmailID: l.KillmailID, Time: l.Time, SystemID: l.SystemID, SystemName: snap.SystemName(l.SystemID),
		Security: sec, Space: sp, ShipTypeID: l.ShipTypeID, ShipName: snap.ShipName(l.ShipTypeID), Attackers: l.AttackerCount,
		Value: l.TotalValue, ZkillURL: killURL(l.KillmailID),
	}
}

func killURL(id int64) string {
	return "https://zkillboard.com/kill/" + strconv.FormatInt(id, 10) + "/"
}

func (s *Service) breakdownConcord(ctx context.Context, snap *staticdata.Snapshot, characterID int64, since time.Time) (BreakdownConcord, error) {
	out := BreakdownConcord{List: []BreakdownConcordLoss{}}
	counts, err := s.st.ConcordLossCounts(ctx, []int64{characterID}, since)
	if err != nil {
		return out, err
	}
	out.Losses, out.NoKill = counts[characterID].Losses, counts[characterID].NoKill
	if out.Losses == 0 {
		return out, nil
	}
	list, err := s.st.ConcordLosses(ctx, characterID, since, MaxBreakdownLosses)
	if err != nil {
		return out, err
	}
	for _, l := range list {
		x := BreakdownConcordLoss{BreakdownLoss: breakdownLoss(snap, store.Loss{KillmailID: l.KillmailID, Time: l.Time,
			SystemID: l.SystemID, ShipTypeID: l.ShipTypeID, TotalValue: l.TotalValue})}
		if l.KillID != 0 {
			x.KillShipName, x.KillURL = snap.ShipName(l.KillShipTypeID), killURL(l.KillID)
		}
		out.List = append(out.List, x)
	}
	return out, nil
}

// topHulls counts the attacking ship types over every kill, most first and
// then by name; unknown ship types (0) are skipped.
func topHulls(snap *staticdata.Snapshot, aks []store.AttackerKill) []HullCount {
	counts := map[int32]int{}
	for _, ak := range aks {
		if ak.ShipTypeID != 0 {
			counts[ak.ShipTypeID]++
		}
	}
	out := make([]HullCount, 0, len(counts))
	for t, n := range counts {
		h := HullCount{ShipTypeID: t, Name: snap.ShipName(t), Count: n}
		if h.Name == "" {
			h.Name = "Ship #" + strconv.FormatInt(int64(t), 10)
		}
		g, _ := snap.ShipGroup(t)
		switch {
		case threat.IsGankHull(t, g):
			h.Tag = "gank"
		case threat.IsHunterHull(g):
			h.Tag = "hunter"
		}
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ShipTypeID < out[j].ShipTypeID
	})
	if len(out) > MaxBreakdownHulls {
		out = out[:MaxBreakdownHulls]
	}
	return out
}

func breakdownKill(snap *staticdata.Snapshot, ak store.AttackerKill, f threat.KillFact, e threat.KillExplanation) BreakdownKill {
	k := ak.Killmail
	sec, _ := snap.SystemSecurity(k.SystemID)
	victim := snap.ShipName(k.Victim.ShipTypeID)
	group := threat.GroupName(f.VictimShipGroup)
	if group == "" {
		group = victim
	}
	return BreakdownKill{
		KillmailID: k.ID, Time: k.Time, SystemID: k.SystemID, SystemName: snap.SystemName(k.SystemID),
		Security: sec, Space: f.Space, VictimShipType: k.Victim.ShipTypeID, VictimShipName: victim,
		VictimGroupName: group, AttackerShipName: snap.ShipName(ak.ShipTypeID), Attackers: k.AttackerCount,
		Category: e.Category, Counts: e.Counts, Explanation: e.Explanation, Note: e.Note, Steps: e.Steps, Confidence: e.Confidence,
		ZkillURL: "https://zkillboard.com/kill/" + strconv.FormatInt(k.ID, 10) + "/",
	}
}
