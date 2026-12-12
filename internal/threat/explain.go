package threat

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// maxReasons is how many reasons a pilot or verdict carries.
const maxReasons = 3

// shipName is a singular and plural display name.
type shipName struct{ one, many string }

// groupNames names the PvE target groups and hunter and gank hull groups.
var groupNames = map[int32]shipName{
	463:  {"Mining Barge", "Mining Barges"},
	543:  {"Exhumer", "Exhumers"},
	28:   {"Hauler", "Haulers"},
	513:  {"Freighter", "Freighters"},
	1202: {"Blockade Runner", "Blockade Runners"},
	380:  {"Deep Space Transport", "Deep Space Transports"},
	1283: {"Expedition Frigate", "Expedition Frigates"},
	830:  {"Covert Ops", "Covert Ops"},
	834:  {"Stealth Bomber", "Stealth Bombers"},
	833:  {"Force Recon", "Force Recons"},
	963:  {"Strategic Cruiser", "Strategic Cruisers"},
	894:  {"Heavy Interdictor", "Heavy Interdictors"},
	541:  {"Interdictor", "Interdictors"},
	1201: {"Attack Battlecruiser", "Attack Battlecruisers"},
}

// gankTypeNames names the gank hull types.
var gankTypeNames = map[int32]shipName{
	16240: {"Catalyst", "Catalysts"},
	4308:  {"Talos", "Talos"},
	4310:  {"Tornado", "Tornadoes"},
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// unnamedShip is used for a group without an entry in groupNames.
var unnamedShip = shipName{"ship", "ships"}

// groupName names a ship group, falling back to "ship(s)".
func groupName(id int32) shipName {
	if n, ok := groupNames[id]; ok {
		return n
	}
	return unnamedShip
}

func article(word string) string {
	if word != "" && strings.ContainsRune("AEIOU", rune(word[0])) {
		return "an " + word
	}
	return "a " + word
}

// timePhrase spans from the oldest kill to now.
func timePhrase(kills []killInfo, now time.Time) string {
	oldest := kills[0].Time
	for _, k := range kills[1:] {
		if k.Time.Before(oldest) {
			oldest = k.Time
		}
	}
	d := now.Sub(oldest)
	if d <= 24*time.Hour {
		return "in the last 24 hours"
	}
	return fmt.Sprintf("in the last %d days", int(math.Ceil(d.Hours()/24)))
}

func jumps(n int) string {
	if n == 0 {
		return "in this system"
	}
	return fmt.Sprintf("%d %s away", n, plural(n, "jump", "jumps"))
}

// proximityPhrase is the closest known distance, or empty if none is known.
func proximityPhrase(kills []killInfo) string {
	lo, hi := -1, -1
	for _, k := range kills {
		if k.JumpsAway < 0 {
			continue
		}
		if lo < 0 || k.JumpsAway < lo {
			lo = k.JumpsAway
		}
		if k.JumpsAway > hi {
			hi = k.JumpsAway
		}
	}
	switch {
	case lo < 0:
		return ""
	case lo == hi:
		return ", " + jumps(lo)
	case lo == 0:
		return ", including in this system"
	default:
		return ", closest " + jumps(lo)
	}
}

func gangPhrase(kills []killInfo) string {
	solo, small := false, false
	for _, k := range kills {
		if k.gang == gangSolo {
			solo = true
		} else {
			small = true
		}
	}
	switch {
	case solo && small:
		return "solo and small-gang"
	case solo:
		return "solo"
	default:
		return "small-gang"
	}
}

// reason is one candidate reason; lower tier is more important, then
// higher weight.
type reason struct {
	tier   int
	weight float64
	text   string
}

// bucket is kills grouped under one key in first-seen order.
type bucket struct {
	key   int32
	kills []killInfo
}

func groupBy(kills []killInfo, key func(killInfo) (int32, bool)) []bucket {
	var out []bucket
	idx := map[int32]int{}
	for _, k := range kills {
		id, ok := key(k)
		if !ok {
			continue
		}
		i, seen := idx[id]
		if !seen {
			i = len(out)
			idx[id] = i
			out = append(out, bucket{key: id})
		}
		out[i].kills = append(out[i].kills, k)
	}
	return out
}

func filter(kills []killInfo, f func(killInfo) bool) []killInfo {
	var out []killInfo
	for _, k := range kills {
		if f(k) {
			out = append(out, k)
		}
	}
	return out
}

// explain builds a pilot's reasons, most important first, at most 3.
func explain(kills []killInfo, ctx Context, p profile, groupReason string) []string {
	if len(kills) == 0 {
		out := []string{"no kills in the window"}
		if groupReason != "" {
			out = append(out, groupReason)
		}
		return out
	}
	// Tiers per profile: the profile's own signal comes first.
	tierPvE, tierHull, tierGank, tierGankHull := 0, 1, 2, 3
	if p == profileGank {
		tierGank, tierGankHull, tierPvE, tierHull = 0, 1, 2, 3
	}
	const tierGroup, tierOther, tierFleet = 4, 5, 6

	var cands []reason
	add := func(tier int, ks []killInfo, text string) {
		w := 0.0
		for _, k := range ks {
			w += k.weight(p)
		}
		cands = append(cands, reason{tier, w, text + " " + timePhrase(ks, ctx.Now) + proximityPhrase(ks)})
	}

	pve := groupBy(filter(kills, func(k killInfo) bool { return k.pve && k.gang <= gangSmall }),
		func(k killInfo) (int32, bool) { return k.VictimShipGroup, true })
	for _, b := range pve {
		n, name := len(b.kills), groupName(b.key)
		add(tierPvE, b.kills, fmt.Sprintf("%s %s on %d %s",
			gangPhrase(b.kills), plural(n, "kill", "kills"), n, plural(n, name.one, name.many)))
	}
	if pods := filter(kills, func(k killInfo) bool { return k.soloPod }); len(pods) > 0 {
		n := len(pods)
		add(tierPvE, pods, fmt.Sprintf("%s %s on %d %s", gangPhrase(pods), plural(n, "kill", "kills"), n, plural(n, "pod", "pods")))
	}
	hulls := groupBy(filter(kills, func(k killInfo) bool { return k.hull && k.gang != gangFleet }),
		func(k killInfo) (int32, bool) { return k.AttackerShipGroup, true })
	for _, b := range hulls {
		n, name := len(b.kills), groupName(b.key)
		ship := name.many
		if n == 1 {
			ship = article(name.one)
		}
		add(tierHull, b.kills, fmt.Sprintf("%d %s in %s", n, plural(n, "kill", "kills"), ship))
	}
	if ganks := filter(kills, func(k killInfo) bool { return k.ganked }); len(ganks) > 0 {
		add(tierGank, ganks, fmt.Sprintf("%d %s", len(ganks), plural(len(ganks), "gank", "ganks")))
	}
	gankHulls := groupBy(filter(kills, func(k killInfo) bool { return k.gankHull }),
		func(k killInfo) (int32, bool) {
			if _, ok := gankTypeNames[k.AttackerShipType]; ok {
				return k.AttackerShipType, true
			}
			return -k.AttackerShipGroup, true // negative keys are groups
		})
	for _, b := range gankHulls {
		name, ok := gankTypeNames[b.key]
		if !ok {
			name = groupName(-b.key)
		}
		n := len(b.kills)
		ship := name.many
		if n == 1 {
			ship = article(name.one)
		}
		add(tierGankHull, b.kills, fmt.Sprintf("%d highsec %s in %s", n, plural(n, "kill", "kills"), ship))
	}
	if fleet := filter(kills, func(k killInfo) bool { return k.gang == gangFleet }); len(fleet) > 0 {
		add(tierFleet, fleet, fmt.Sprintf("%d fleet %s (50+ capsuleers)", len(fleet), plural(len(fleet), "kill", "kills")))
	}
	other := filter(kills, func(k killInfo) bool {
		return !k.hunting() && !k.ganked && !k.gankHull && k.gang != gangFleet
	})
	if len(other) > 0 {
		word := plural(len(other), "kill", "kills")
		if len(cands) > 0 {
			word = "other " + word
		}
		add(tierOther, other, fmt.Sprintf("%d %s", len(other), word))
	}
	if groupReason != "" {
		cands = append(cands, reason{tier: tierGroup, text: groupReason})
	}

	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.tier != b.tier {
			return a.tier < b.tier
		}
		if a.weight != b.weight {
			return a.weight > b.weight
		}
		return a.text < b.text
	})
	var out []string
	for _, c := range cands {
		if len(out) == maxReasons {
			break
		}
		out = append(out, c.text)
	}
	return out
}
