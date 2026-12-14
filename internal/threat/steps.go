package threat

import (
	"fmt"
	"strings"
	"time"
)

// Step is one check the kill breakdown ran on a kill, in the order they are
// tried. The checks stop at the first that matches: that one sets the kill's
// category.
type Step struct {
	// Check is the question, e.g. "Did CONCORD respond?".
	Check string `json:"check"`
	// Matched is true for the check that decided the kill (always the last).
	Matched bool `json:"matched"`
	// Detail is the evidence from the killmail, either way.
	Detail string `json:"detail"`
}

// CheckSettings is the first check of every kill.
const CheckSettings = "Left out by your settings?"

// rule is one check of categorize. test reports whether it matches and the
// evidence; text is the explanation on a match (nil: CategoryText).
type rule struct {
	category string
	check    string
	test     func(k killInfo, gankShips map[int64][]time.Time) (bool, string)
	text     func(k killInfo) string
}

// rules are categorize's checks, in the order of Categories (filtered aside).
var rules = []rule{
	{CategoryGank, "Did CONCORD respond (a gank)?", testGank, nil},
	{CategoryGankHull, "Highsec kill flown in a gank ship?", testGankHull, textGankHull},
	{CategoryFleet, "A fleet fight of 50+ capsuleers?", testFleet, nil},
	{CategoryHuntingPvE, "A PvE ship killed solo or in a small gang?", testHuntingPvE, textHuntingPvE},
	{CategoryHuntingHull, "Flew a hunter hull?", testHuntingHull, textHuntingHull},
	{CategoryPod, "A pod killed on its own outside highsec?", testPod, nil},
	{CategoryPodFollowUp, "The pod of a ship they had just killed?", testPodFollowUp, nil},
	{CategoryAntiGank, "Shot a ganker in highsec?", testAntiGank, nil},
	{CategoryLegalHighsec, "Any other highsec kill: was the victim legal to shoot?", testLegalHighsec, nil},
	{CategoryPvP, "Otherwise: PvP", testPvP, textPvP},
}

// categorize picks a kept kill's category and explanation, and the checks
// it took to get there (the settings check first).
func categorize(k killInfo, gankShips map[int64][]time.Time) (string, string, []Step) {
	steps := []Step{{Check: CheckSettings, Detail: "No: inside your window, and no space, structure, deployable or shuttle filter leaves it out"}}
	for _, r := range rules {
		ok, why := r.test(k, gankShips)
		steps = append(steps, Step{Check: r.check, Matched: ok, Detail: why})
		if !ok {
			continue
		}
		text := CategoryText(r.category)
		if r.text != nil {
			text = r.text(k)
		}
		return r.category, text, steps
	}
	panic("threat: the PvP rule matches every kill")
}

// filteredSteps is the trail of a kill a setting leaves out.
func filteredSteps(why string) []Step {
	return []Step{{Check: CheckSettings, Matched: true, Detail: "Yes: " + why}}
}

// spaceText is "lowsec", or "unknown space".
func spaceText(s Space) string {
	if s == "" || s == UnknownSpace {
		return "unknown space"
	}
	return string(s)
}

// gangDetail says a kill's gang size and where it comes from, e.g.
// `a small gang (2-9; zKillboard label "#:5+")`.
func gangDetail(k killInfo) string {
	size := map[gang]string{
		gangSolo: "solo", gangSmall: "a small gang (2-9)", gangMid: "a gang of 10-49", gangFleet: "a fleet of 50+",
	}[k.gang]
	label := ""
	for _, l := range k.Labels {
		if l == "solo" {
			label = l
			break
		}
		if g, ok := gangLabels[l]; ok && g == k.gang && label == "" {
			label = l
		}
	}
	switch {
	case label != "":
		return fmt.Sprintf("%s, from zKillboard's %q label", size, label)
	case k.AttackerCount > 0:
		return fmt.Sprintf("%s, from the %d %s on the killmail", size, k.AttackerCount, plural(k.AttackerCount, "attacker", "attackers"))
	default:
		return "a gang of unknown size (no size label, no attacker count)"
	}
}

func testGank(k killInfo, _ map[int64][]time.Time) (bool, string) {
	switch {
	case k.ganked:
		return true, "Yes: " + concordEvidence(k) + ", so the attack was illegal"
	case k.Space != Highsec:
		return false, "No: in " + spaceText(k.Space) + ", where there is no CONCORD"
	default:
		return false, "No: " + concordEvidence(k)
	}
}

// concordEvidence says how we know whether CONCORD killed one of a highsec
// kill's attackers. A killmail never names CONCORD for the victim: CONCORD
// shows up on its own killmail, for the ganker's ship, minutes later.
// zKillboard links the two and labels the kill "ganked"; kills that came
// only from its daily archive carry no labels, so we link them ourselves,
// across midnight too (see store.MarkMidnightGanks).
func concordEvidence(k killInfo) string {
	window := fmt.Sprintf("%d minutes", int(ConcordWindow/time.Minute))
	if k.LabelsOurs {
		const how = "This kill came from zKillboard's daily archive, which has no labels, so we checked the archive's CONCORD kills ourselves"
		if k.ganked {
			return "one of its attackers lost their ship to CONCORD within " + window + " after. " + how
		}
		return "none of its attackers lost a ship to CONCORD in the " + window + " after. " + how
	}
	if k.ganked {
		return `zKillboard labelled it "ganked": one of its attackers lost their ship to CONCORD right after`
	}
	return `zKillboard's labels for it (` + labelList(k.Labels) + `) have no "ganked". ` +
		"zKillboard adds that label when one of the attackers loses their ship to CONCORD right after the kill, so CONCORD did not respond"
}

// labelList joins labels for display, or says there are none.
func labelList(labels []string) string {
	if len(labels) == 0 {
		return "none"
	}
	return strings.Join(labels, ", ")
}

// attackerHullName names a gank hull the attacker flew.
func attackerHullName(k killInfo) string {
	if n, ok := gankTypeNames[k.AttackerShipType]; ok {
		return n.one
	}
	return groupName(k.AttackerShipGroup).one
}

func testGankHull(k killInfo, _ map[int64][]time.Time) (bool, string) {
	switch {
	case k.gankHull:
		return true, "Yes: in highsec, flying " + article(attackerHullName(k)) + ", a ship built for ganking"
	case k.Space != Highsec:
		return false, "No: not in highsec"
	default:
		return false, "No: their ship is not a Catalyst, Talos, Tornado or attack battlecruiser"
	}
}

func textGankHull(k killInfo) string { return "Highsec kill in " + article(attackerHullName(k)) }

func testFleet(k killInfo, _ map[int64][]time.Time) (bool, string) {
	if k.gang == gangFleet {
		return true, "Yes: " + gangDetail(k)
	}
	return false, "No: " + gangDetail(k)
}

func testHuntingPvE(k killInfo, _ map[int64][]time.Time) (bool, string) {
	switch {
	case !k.pve:
		return false, "No: the victim's ship is not a miner, hauler, freighter, transport or expedition frigate"
	case k.gang > gangSmall:
		return false, "No: the victim flew " + article(groupName(k.VictimShipGroup).one) + ", but they were in " + gangDetail(k) + ": too many for hunting"
	default:
		return true, "Yes: the victim flew " + article(groupName(k.VictimShipGroup).one) + ", and they were " + gangDetail(k)
	}
}

func textHuntingPvE(k killInfo) string {
	how := "solo"
	if k.gang != gangSolo {
		how = "in a small gang"
	}
	return "Hunting: killed " + article(groupName(k.VictimShipGroup).one) + " " + how
}

func testHuntingHull(k killInfo, _ map[int64][]time.Time) (bool, string) {
	if k.hull {
		return true, "Yes: they flew " + article(groupName(k.AttackerShipGroup).one) + ", a ship built for hunting"
	}
	return false, "No: their ship is not a covert ops, bomber, recon, strategic cruiser or (heavy) interdictor"
}

func textHuntingHull(k killInfo) string {
	return "Hunting: flew " + article(groupName(k.AttackerShipGroup).one)
}

func testPod(k killInfo, _ map[int64][]time.Time) (bool, string) {
	switch {
	case !IsCapsule(k.VictimShipGroup):
		return false, "No: the victim was not a pod"
	case k.soloPod:
		return true, "Yes: a pod in " + spaceText(k.Space) + ", " + gangDetail(k) + ", with no kill of theirs on its ship just before"
	case k.Space == Highsec:
		return false, "No: a pod, but in highsec"
	case k.followUp:
		return false, "No: a pod, but they had killed its ship just before"
	default:
		return false, "No: a pod, but they were in " + gangDetail(k)
	}
}

func testPodFollowUp(k killInfo, _ map[int64][]time.Time) (bool, string) {
	switch {
	case !IsCapsule(k.VictimShipGroup):
		return false, "No: the victim was not a pod"
	case k.Space == Highsec:
		return false, "No: a pod in highsec, which the next checks handle"
	case k.followUp:
		return true, fmt.Sprintf("Yes: they killed this capsuleer's ship at most %d minutes before, so the pod is part of that kill", int(podFollowUp/time.Minute))
	default:
		return false, fmt.Sprintf("No: no kill of theirs on this capsuleer's ship in the %d minutes before", int(podFollowUp/time.Minute))
	}
}

// victimGankName names a gank ship the victim flew.
func victimGankName(k killInfo) string {
	if k.VictimShipType == ThrasherType {
		return "Thrasher"
	}
	if n, ok := gankTypeNames[k.VictimShipType]; ok {
		return n.one
	}
	return groupName(k.VictimShipGroup).one
}

func testAntiGank(k killInfo, gankShips map[int64][]time.Time) (bool, string) {
	pod := IsCapsule(k.VictimShipGroup)
	switch {
	case k.Space != Highsec:
		return false, "No: not in highsec"
	case !pod && isGankShipVictim(k):
		return true, "Yes: the victim flew " + article(victimGankName(k)) + " in highsec. A ganker turns criminal the moment they shoot, so anyone may shoot them"
	case pod && followsWithin(gankShips[k.VictimCharacterID], k.Time):
		return true, "Yes: the pod of a ganker whose ship they had just killed in highsec"
	case pod:
		return false, "No: a pod, but not of a ganker whose ship they had just killed"
	default:
		return false, "No: the victim's ship is not a gank ship (Catalyst, Talos, Tornado, Thrasher or attack battlecruiser)"
	}
}

func testLegalHighsec(k killInfo, _ map[int64][]time.Time) (bool, string) {
	if k.Space == Highsec {
		return true, "Yes: a highsec kill where CONCORD did not respond, so the victim must have been legal to shoot: " +
			"a war target, a suspect or criminal, a duel or a kill right. Killmails carry no such flag, so this is inferred from CONCORD staying away"
	}
	return false, "No: in " + spaceText(k.Space) + ", where there is no CONCORD and any kill is legal"
}

func testPvP(k killInfo, _ map[int64][]time.Time) (bool, string) {
	switch {
	case k.pve:
		return true, "Yes: a PvE ship, but killed " + bigGang(k) + ": too many for hunting"
	case IsCapsule(k.VictimShipGroup) && !k.followUp:
		return true, "Yes: a lone pod, but killed " + bigGang(k) + ": too many for hunting"
	default:
		return true, "Yes: a fight against a combat ship, in no hunter hull: not hunting"
	}
}

func textPvP(k killInfo) string {
	switch {
	case k.pve:
		return "Killed " + article(groupName(k.VictimShipGroup).one) + " " + bigGang(k) + ": too big to count as hunting"
	case IsCapsule(k.VictimShipGroup) && !k.followUp:
		return "Killed a pod " + bigGang(k) + ": too big to count as hunting"
	default:
		return CategoryText(CategoryPvP)
	}
}
