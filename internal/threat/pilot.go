package threat

import (
	"fmt"
	"math"
	"time"
)

// Scoring weights and thresholds. All of the tuning lives here.
const (
	// weightSolo is a solo kill's base weight.
	weightSolo = 1.0
	// weightSmallGang is a 2-9 pilot kill's base weight.
	weightSmallGang = 0.8
	// weightMidGang is a 10-49 pilot kill's base weight.
	weightMidGang = 0.4
	// weightFleet is a 50+ pilot kill's base weight: 10% of a small gang kill.
	weightFleet = 0.08

	// multPvEVictim raises kills on PvE targets under the hunting profile.
	multPvEVictim = 2.0
	// multHunterHull raises kills made in hunter hulls under the hunting profile.
	multHunterHull = 1.5
	// multGanked raises kills labelled ganked under the highsec profile.
	multGanked = 3.0
	// multGankHull raises highsec kills made in gank hulls under the highsec profile.
	multGankHull = 2.0
	// multRecent raises kills inside recentWindow.
	multRecent = 2.0
	// multNearby raises kills at most Settings.NearbyJumps away.
	multNearby = 1.5

	// recentWindow is how new a kill must be to count as recent.
	recentWindow = 48 * time.Hour
	// gankHullKillsForGanker is how many highsec gank hull kills make a Ganker.
	// static/scan-render.js (GANK_HULL_KILLS_FOR_GANKER) quotes it in the ganker tooltip.
	gankHullKillsForGanker = 2
	// groupActivityBonus is added to a pilot's weight when a corp or alliance
	// group they are in has recent activity.
	groupActivityBonus = 5.0
	// scoreScale is the weight at which a pilot reaches about 63% of their
	// level's score band.
	scoreScale = 20.0
)

// scoreBands are the score ranges per level, so Score never decreases with
// Level.
var scoreBands = map[Level][2]int{
	LevelUnknown: {0, 0},
	LevelLow:     {0, 29},
	LevelCaution: {30, 69},
	LevelHigh:    {70, 100},
}

// profile is what drives a system's verdict.
type profile int

const (
	// profileHunt is lowsec, nullsec and wormholes: hunters drive it.
	profileHunt profile = iota
	// profileGank is highsec: gankers drive it.
	profileGank
)

// gang is the size class of a kill's attackers.
type gang int

const (
	gangSolo gang = iota
	gangSmall
	gangMid
	gangFleet
)

var gangWeight = map[gang]float64{
	gangSolo: weightSolo, gangSmall: weightSmallGang, gangMid: weightMidGang, gangFleet: weightFleet,
}

// gangLabels maps zKill's labels to gang sizes.
var gangLabels = map[string]gang{
	"solo": gangSolo, "#:1": gangSolo,
	"#:2+": gangSmall, "#:5+": gangSmall,
	"#:10+": gangMid, "#:25+": gangMid,
	"#:50+": gangFleet, "#:100+": gangFleet, "#:1000+": gangFleet,
}

// killInfo is a kill that passed the filters, with its classification.
type killInfo struct {
	KillFact
	gang     gang
	pve      bool // victim is a PvE target
	hull     bool // attacker flew a hunter hull
	ganked   bool // labelled ganked
	gankHull bool // attacker flew a gank hull in highsec, and the kill is not anti-ganking
	// antiGank is a highsec kill on a ganker: the victim flew a gank ship, or
	// was the pod of a ganker whose gank ship this pilot had just killed.
	antiGank bool
	recent   bool
	nearby   bool
	// soloPod is a pod kill outside highsec, solo or small gang, that is not
	// the follow-up of this pilot's own kill on the victim's ship: it
	// finishes a player on its own.
	soloPod bool
	// followUp is a pod kill within podFollowUp after this pilot killed the
	// same victim's ship.
	followUp bool
}

// hunting reports whether the kill counts toward Hunter. A kill on a ganker
// never does: anti-gankers fly hunter hulls too.
func (k killInfo) hunting() bool {
	return !k.antiGank && ((k.pve && k.gang <= gangSmall) || (k.hull && k.gang != gangFleet) || k.soloPod)
}

// podFollowUp is how soon after a ship kill the same pilot's kill on that
// victim's pod counts as part of the same kill.
const podFollowUp = 5 * time.Minute

// markSoloPods sets followUp on pod kills within podFollowUp after this pilot
// killed the same victim's ship, and soloPod on pod kills that count as
// hunting kills of their own: outside highsec, at most a small gang, and not
// a follow-up.
func markSoloPods(out []killInfo) {
	ships := map[int64][]time.Time{} // victim character -> this pilot's kills on their ships
	for _, k := range out {
		if k.VictimCharacterID != 0 && !IsCapsule(k.VictimShipGroup) {
			ships[k.VictimCharacterID] = append(ships[k.VictimCharacterID], k.Time)
		}
	}
	for i := range out {
		k := &out[i]
		if !IsCapsule(k.VictimShipGroup) {
			continue
		}
		k.followUp = followsWithin(ships[k.VictimCharacterID], k.Time)
		k.soloPod = k.Space != Highsec && k.gang <= gangSmall && !k.followUp
	}
}

// followsWithin reports whether at is at most podFollowUp after one of times.
func followsWithin(times []time.Time, at time.Time) bool {
	for _, t := range times {
		if !t.After(at) && at.Sub(t) <= podFollowUp {
			return true
		}
	}
	return false
}

func hasLabel(labels []string, l string) bool {
	for _, x := range labels {
		if x == l {
			return true
		}
	}
	return false
}

// gangOf takes the gang size from the labels; solo wins, otherwise the
// largest gang label. Without one it falls back to the attacker count.
func gangOf(k KillFact) gang {
	found, g := false, gangSolo
	for _, l := range k.Labels {
		if l == "solo" {
			return gangSolo
		}
		if lg, ok := gangLabels[l]; ok && (!found || lg > g) {
			found, g = true, lg
		}
	}
	if found {
		return g
	}
	switch n := k.AttackerCount; {
	case n == 1:
		return gangSolo
	case n >= 50:
		return gangFleet
	case n >= 10:
		return gangMid
	case n >= 2:
		return gangSmall
	default:
		return gangMid // unknown size: not counted as hunting, not discounted as a fleet
	}
}

// keep reports whether a kill passes the window and the filters.
func keep(k KillFact, ctx Context, s Settings) bool { return dropReason(k, ctx, s) == "" }

// dropReason says which setting drops a kill, or "" when it is kept.
func dropReason(k KillFact, ctx Context, s Settings) string {
	if s.Window > 0 && k.Time.Before(ctx.Now.Add(-s.Window)) {
		return fmt.Sprintf("outside your %d-day window", int(math.Round(s.Window.Hours()/24)))
	}
	if s.SpaceFilter != "" && s.SpaceFilter != "all" && k.Space != Space(s.SpaceFilter) {
		return "only " + s.SpaceFilter + " kills count"
	}
	if k.VictimCategory == StructureCategory && !s.IncludeStructures {
		return "structure kills are off"
	}
	if k.VictimCategory == DeployableCategory && !s.IncludeDeployables {
		return "deployable kills are off"
	}
	if !s.IncludePadding && hasLabel(k.Labels, "padding") {
		return "shuttle and rookie ship kills are off"
	}
	return ""
}

// classify filters a pilot's kills and classifies the rest.
func classify(kills []KillFact, ctx Context, s Settings) []killInfo {
	var out []killInfo
	for _, k := range kills {
		if !keep(k, ctx, s) {
			continue
		}
		out = append(out, killInfo{
			KillFact: k,
			gang:     gangOf(k),
			pve:      IsPvETarget(k.VictimShipGroup),
			hull:     IsHunterHull(k.AttackerShipGroup),
			ganked:   hasLabel(k.Labels, "ganked"),
			gankHull: k.Space == Highsec && IsGankHull(k.AttackerShipType, k.AttackerShipGroup),
			recent:   ctx.Now.Sub(k.Time) <= recentWindow,
			nearby:   s.NearbyJumps > 0 && k.JumpsAway >= 0 && k.JumpsAway <= s.NearbyJumps,
		})
	}
	markSoloPods(out)
	markAntiGank(out)
	return out
}

// markAntiGank sets antiGank on highsec kills of gankers and their pods,
// and clears gankHull on them: an anti-ganker often flies the same ships as
// the gankers they shoot (and hunter hulls), and that is neither ganking
// nor hunting. hunting() leaves these kills out.
func markAntiGank(out []killInfo) {
	gankShips := map[int64][]time.Time{} // victim character -> this pilot's kills on their gank ships
	for i := range out {
		k := &out[i]
		if k.Space == Highsec && !IsCapsule(k.VictimShipGroup) && isGankShipVictim(*k) {
			k.antiGank = true
			if k.VictimCharacterID != 0 && !k.ganked {
				gankShips[k.VictimCharacterID] = append(gankShips[k.VictimCharacterID], k.Time)
			}
		}
	}
	for i := range out {
		k := &out[i]
		if k.Space == Highsec && IsCapsule(k.VictimShipGroup) && followsWithin(gankShips[k.VictimCharacterID], k.Time) {
			k.antiGank = true
		}
		if k.antiGank {
			k.gankHull = false
		}
	}
}

// weight is a kill's contribution to the score under a profile.
func (k killInfo) weight(p profile) float64 {
	w := gangWeight[k.gang]
	switch p {
	case profileHunt:
		if k.pve {
			w *= multPvEVictim
		}
		if k.hull {
			w *= multHunterHull
		}
	case profileGank:
		if k.ganked {
			w *= multGanked
		}
		if k.gankHull {
			w *= multGankHull
		}
	}
	if k.recent {
		w *= multRecent
	}
	if k.nearby {
		w *= multNearby
	}
	return w
}

// groupBoost is the extra weight and reason a pilot gets from an active
// corp or alliance group in local.
type groupBoost struct {
	bonus  float64
	reason string
}

// scorePilot scores one pilot under a profile. A blue mark makes them Low
// with a score of 0; a watch mark raises them to at least its level. Either
// puts its reason first.
func scorePilot(in PilotInput, kills []killInfo, ctx Context, s Settings, p profile, g groupBoost, m *Mark) PilotScore {
	ps := PilotScore{CharacterID: in.CharacterID, Name: in.Name, Resolved: in.Resolved, Level: LevelUnknown}
	if !in.Resolved {
		ps.Reasons = []string{"name not resolved"}
		return ps
	}
	ps.Kills = len(kills)
	var hunts, gankHulls int
	recentNearby := false
	w := g.bonus
	for _, k := range kills {
		if ps.LastKill == nil || k.Time.After(*ps.LastKill) {
			t := k.Time
			ps.LastKill = &t
		}
		if k.hunting() {
			hunts++
		}
		if k.soloPod {
			ps.PodKills++
		}
		if k.ganked {
			ps.Ganks++
		}
		if k.gankHull {
			gankHulls++
		}
		if k.recent && k.nearby && k.gang != gangFleet {
			recentNearby = true
		}
		w += k.weight(p)
	}
	ps.HuntingKills = hunts
	ps.GankHullKills = gankHulls
	ps.Hunter = hunts >= max(1, s.HighThreatKills)
	ps.Ganker = (ps.Ganks > 0 && ps.Ganks >= s.HighThreatGanks) || gankHulls >= gankHullKillsForGanker

	ps.Level = LevelLow
	switch p {
	case profileHunt:
		if ps.Hunter {
			ps.Level = LevelHigh
		} else if hunts > 0 || ps.Ganks > 0 || ps.Ganker || recentNearby {
			ps.Level = LevelCaution
		}
	case profileGank:
		if ps.Ganker {
			ps.Level = LevelHigh
		} else if ps.Hunter || ps.Ganks > 0 || gankHulls > 0 || recentNearby {
			ps.Level = LevelCaution
		}
	}
	if m != nil && m.Standing == StandingWatch && scoreBands[m.Level][0] > scoreBands[ps.Level][0] {
		ps.Level = m.Level
	}
	band := scoreBands[ps.Level]
	ps.Score = band[0] + int(math.Round(float64(band[1]-band[0])*(1-math.Exp(-w/scoreScale))))
	ps.Reasons = explain(kills, ctx, p, g.reason)
	if m != nil {
		if m.Standing == StandingBlue {
			ps.Level, ps.Score = LevelLow, 0
		}
		ps.Reasons = append([]string{markReason(*m)}, ps.Reasons...)
		if len(ps.Reasons) > maxReasons {
			ps.Reasons = ps.Reasons[:maxReasons]
		}
		mk := *m
		ps.Standing = &mk
	}
	return ps
}
