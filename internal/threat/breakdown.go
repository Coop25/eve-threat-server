package threat

import (
	"fmt"
	"time"
)

// Kill categories of ExplainKills. The first that applies is a kill's
// category, in the order of Categories.
const (
	CategoryFiltered     = "filtered"
	CategoryGank         = "gank"
	CategoryGankHull     = "gank_hull"
	CategoryFleet        = "fleet"
	CategoryHuntingPvE   = "hunting_pve"
	CategoryHuntingHull  = "hunting_hull"
	CategoryPod          = "pod"
	CategoryPodFollowUp  = "pod_followup"
	CategoryAntiGank     = "anti_gank"
	CategoryLegalHighsec = "legal_highsec"
	CategoryPvP          = "pvp"
)

// Categories lists every kill category in the order they are tried.
var Categories = []string{
	CategoryFiltered, CategoryGank, CategoryGankHull, CategoryFleet, CategoryHuntingPvE, CategoryHuntingHull,
	CategoryPod, CategoryPodFollowUp, CategoryAntiGank, CategoryLegalHighsec, CategoryPvP,
}

// categoryInfo is a category's short label and its general explanation.
var categoryInfo = map[string][2]string{
	CategoryFiltered:     {"Left out by your settings", "Not counted by your settings (window, space, structures, deployables or shuttles and rookie ships)"},
	CategoryGank:         {"Ganks", "Gank: CONCORD responded"},
	CategoryGankHull:     {"Highsec kills in gank ships", "Highsec kill in a Catalyst, Talos, Tornado or other attack battlecruiser"},
	CategoryFleet:        {"Fleet fights", "Fleet fight (50+ capsuleers): barely counts"},
	CategoryHuntingPvE:   {"Hunting PvE ships", "Hunting: killed a miner, hauler or other PvE ship solo or in a small gang"},
	CategoryHuntingHull:  {"Hunting in hunter hulls", "Hunting: flew a covert ops, bomber, recon, T3 cruiser or dictor"},
	CategoryPod:          {"Pods on their own", "Killed a pod on its own: finishes the player"},
	CategoryPodFollowUp:  {"Pods after their ships", "Pod of a ship they had just killed: part of that kill"},
	CategoryAntiGank:     {"Shooting gankers", "Shot a ganker: victim flew a gank ship in highsec (criminal, legal to shoot)"},
	CategoryLegalHighsec: {"Legal highsec kills", "Legal highsec kill: the victim was shootable (war target, suspect, criminal, duel or kill right)"},
	CategoryPvP:          {"PvP", "PvP against a combat ship: not hunting"},
}

// CategoryLabel is a category's short label, e.g. "Shooting gankers".
func CategoryLabel(c string) string { return categoryInfo[c][0] }

// CategoryText is a category's general explanation.
func CategoryText(c string) string { return categoryInfo[c][1] }

// GroupName names a PvE target, hunter hull or gank hull group, or "" for
// any other group.
func GroupName(id int32) string { return groupNames[id].one }

// KillExplanation says how one kill feeds the threat level.
type KillExplanation struct {
	// Index is the kill's position in ExplainKills' input.
	Index int
	// Category is one of Categories.
	Category string
	// Counts is true when the kill counts toward Hunter or Ganker: it is a
	// hunting kill, a gank or a highsec gank hull kill in Evaluate.
	Counts bool
	// Explanation is one sentence about this kill.
	Explanation string
	// Note, when set, says the kill is a recent nearby kill, which can raise
	// a capsuleer to caution on its own.
	Note string
}

// isGankShipVictim reports whether a highsec victim flew a gank ship: a gank
// hull (Catalyst, Talos, Tornado, attack battlecruiser) or a Thrasher. Other
// destroyers are not taken for gankers.
func isGankShipVictim(k killInfo) bool {
	return IsGankHull(k.VictimShipType, k.VictimShipGroup) || k.VictimShipType == ThrasherType
}

// ExplainKills classifies each of a capsuleer's kills the way Evaluate
// scores them under s, in input order. It runs the same filters and
// classification as Evaluate, so a kill marked Counts is exactly one that
// adds to the hunting kills, ganks or gank hull kills.
func ExplainKills(kills []KillFact, ctx Context, s Settings) []KillExplanation {
	out := make([]KillExplanation, len(kills))
	kept := make([]int, 0, len(kills))
	for i, k := range kills {
		out[i].Index = i
		if why := dropReason(k, ctx, s); why != "" {
			out[i].Category = CategoryFiltered
			out[i].Explanation = "Not counted by your settings (" + why + ")"
			continue
		}
		kept = append(kept, i)
	}
	infos := classify(kills, ctx, s) // the kept kills, in order

	// This capsuleer's highsec kills on gank ships, per victim, so the
	// victim's pod right after is anti-ganking too.
	gankShips := map[int64][]time.Time{}
	for _, k := range infos {
		if k.Space == Highsec && k.VictimCharacterID != 0 && !IsCapsule(k.VictimShipGroup) && !k.ganked && isGankShipVictim(k) {
			gankShips[k.VictimCharacterID] = append(gankShips[k.VictimCharacterID], k.Time)
		}
	}
	for j, k := range infos {
		e := &out[kept[j]]
		e.Category, e.Explanation = categorize(k, gankShips)
		e.Counts = k.hunting() || k.ganked || k.gankHull
		if k.recent && k.nearby && k.gang != gangFleet {
			e.Note = jumps(k.JumpsAway) + ", " + shortAge(ctx.Now.Sub(k.Time)) + " ago: counts as a nearby kill"
		}
	}
	return out
}

// categorize picks a kept kill's category and explanation.
func categorize(k killInfo, gankShips map[int64][]time.Time) (string, string) {
	switch {
	case k.ganked:
		return CategoryGank, CategoryText(CategoryGank)
	case k.gankHull:
		name, ok := gankTypeNames[k.AttackerShipType]
		if !ok {
			name = groupName(k.AttackerShipGroup)
		}
		return CategoryGankHull, "Highsec kill in " + article(name.one)
	case k.gang == gangFleet:
		return CategoryFleet, CategoryText(CategoryFleet)
	case k.pve && k.gang <= gangSmall:
		how := "solo"
		if k.gang != gangSolo {
			how = "in a small gang"
		}
		return CategoryHuntingPvE, "Hunting: killed " + article(groupName(k.VictimShipGroup).one) + " " + how
	case k.hull:
		return CategoryHuntingHull, "Hunting: flew " + article(groupName(k.AttackerShipGroup).one)
	case k.soloPod:
		return CategoryPod, CategoryText(CategoryPod)
	case IsCapsule(k.VictimShipGroup) && k.Space != Highsec && k.followUp:
		return CategoryPodFollowUp, CategoryText(CategoryPodFollowUp)
	case k.Space == Highsec && !IsCapsule(k.VictimShipGroup) && isGankShipVictim(k),
		k.Space == Highsec && IsCapsule(k.VictimShipGroup) && followsWithin(gankShips[k.VictimCharacterID], k.Time):
		return CategoryAntiGank, CategoryText(CategoryAntiGank)
	case k.Space == Highsec:
		return CategoryLegalHighsec, CategoryText(CategoryLegalHighsec)
	case k.pve:
		return CategoryPvP, "Killed " + article(groupName(k.VictimShipGroup).one) + " " + bigGang(k) + ": too big to count as hunting"
	case IsCapsule(k.VictimShipGroup) && !k.followUp:
		return CategoryPvP, "Killed a pod " + bigGang(k) + ": too big to count as hunting"
	default:
		return CategoryPvP, CategoryText(CategoryPvP)
	}
}

// bigGang words a kill's gang that is too big for hunting but not a fleet:
// 10-49 capsuleers, or a size neither the labels nor the count tell.
func bigGang(k killInfo) string {
	for _, l := range k.Labels {
		if _, ok := gangLabels[l]; ok {
			return "in a gang of 10+"
		}
	}
	if k.AttackerCount >= 10 {
		return "in a gang of 10+"
	}
	return "in a gang of unknown size"
}

// shortAge is "30m" under an hour, else whole hours ("3h"), else days.
func shortAge(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	default:
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	}
}
