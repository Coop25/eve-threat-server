package threat

import (
	"fmt"
	"sort"
)

// CoverageWarning is set on a verdict when the window has history holes.
const CoverageWarning = "History incomplete for this window. Kills may be missing"

// Minimum members in local for a group signal.
const (
	minCorpGroup     = 2
	minAllianceGroup = 3
)

// Rank orders verdict levels: quiet < unknown < caution < danger. Unknown is
// not safe, so it ranks above quiet. static/app.js uses the same order.
func Rank(l VerdictLevel) int {
	switch l {
	case VerdictQuiet:
		return 0
	case VerdictUnknown:
		return 1
	case VerdictCaution:
		return 2
	case VerdictDanger:
		return 3
	}
	return 1 // an unrecognised level is treated as unknown
}

// Evaluate scores every pilot and builds the system verdict. Pilots come
// back in input order.
func Evaluate(pilots []PilotInput, ctx Context, s Settings) Result {
	marks := marksFor(pilots, s.Lists)
	groups, boosts := findGroups(pilots, marks, ctx)
	kills := make([][]killInfo, len(pilots))
	for i, p := range pilots {
		if p.Resolved {
			kills[i] = classify(p.Kills, ctx, s)
		}
	}
	var scores []PilotScore
	var v Verdict
	switch ctx.Space {
	case Highsec:
		scores, v = evaluateAs(pilots, marks, kills, ctx, s, boosts, profileGank)
	case Lowsec, Nullsec, Wormhole:
		scores, v = evaluateAs(pilots, marks, kills, ctx, s, boosts, profileHunt)
	default:
		// Unknown space: score both ways and keep the worse.
		scores, v = evaluateAs(pilots, marks, kills, ctx, s, boosts, profileGank)
		ns, nv := evaluateAs(pilots, marks, kills, ctx, s, boosts, profileHunt)
		if r, nr := Rank(v.Level), Rank(nv.Level); nr > r || (nr == r && totalScore(ns) > totalScore(scores)) {
			scores, v = ns, nv
		}
	}
	return Result{Pilots: scores, Verdict: v, Groups: groups}
}

func totalScore(ps []PilotScore) int {
	t := 0
	for _, p := range ps {
		t += p.Score
	}
	return t
}

func evaluateAs(pilots []PilotInput, marks []*Mark, kills [][]killInfo, ctx Context, s Settings, boosts map[int64]groupBoost, p profile) ([]PilotScore, Verdict) {
	scores := make([]PilotScore, len(pilots))
	for i, in := range pilots {
		var m *Mark
		if marks != nil {
			m = marks[i]
		}
		scores[i] = scorePilot(in, kills[i], ctx, s, p, boosts[in.CharacterID], m)
	}
	return scores, verdict(scores, ctx, p)
}

// verdict builds the system verdict from scored pilots.
func verdict(scores []PilotScore, ctx Context, p profile) Verdict {
	var v Verdict
	if ctx.CoverageHoles {
		v.CoverageWarning = CoverageWarning
		if ctx.CoverageNote != "" {
			v.CoverageWarning = ctx.CoverageNote
		}
	}
	resolved, unresolved := false, 0
	top := LevelLow
	for _, s := range scores {
		if !s.Resolved {
			unresolved++
			continue
		}
		resolved = true
		if scoreBands[s.Level][0] > scoreBands[top][0] {
			top = s.Level
		}
	}
	switch {
	case !resolved:
		v.Level, v.Headline = VerdictUnknown, "Unknown: no capsuleers resolved"
		return v
	case top == LevelHigh:
		v.Level = VerdictDanger
	case top == LevelCaution:
		v.Level = VerdictCaution
	case unresolved > 0:
		// Unresolved pilots have no data, so they are never shown as safe.
		v.Level = VerdictCaution
		v.Headline = fmt.Sprintf("Caution: %d %s not resolved", unresolved, plural(unresolved, "capsuleer", "capsuleers"))
		v.Reasons = []string{unresolvedReason(unresolved)}
		return v
	case ctx.CoverageCaution != "":
		// Never call a system quiet when recent or much of the kill history
		// may be missing; smaller holes only carry the warning.
		v.Level, v.Headline = VerdictCaution, ctx.CoverageCaution
		return v
	default:
		v.Level, v.Headline = VerdictQuiet, "Looks quiet"
		return v
	}

	var driving []PilotScore
	for _, s := range scores {
		if s.Resolved && s.Level == top {
			driving = append(driving, s)
		}
	}
	sort.SliceStable(driving, func(i, j int) bool {
		if driving[i].Score != driving[j].Score {
			return driving[i].Score > driving[j].Score
		}
		return driving[i].CharacterID < driving[j].CharacterID
	})
	n := len(driving)
	switch {
	case v.Level == VerdictCaution:
		v.Headline = fmt.Sprintf("Caution: %d %s worth watching", n, plural(n, "capsuleer", "capsuleers"))
	case p == profileGank:
		v.Headline = "Danger: gankers in local"
	default:
		v.Headline = fmt.Sprintf("Danger: %d likely %s", n, plural(n, "hunter", "hunters"))
	}
	// Reasons: each driving pilot's first reason, then their second, and so
	// on, so the top pilots all show up.
	for r := 0; r < maxReasons && len(v.Reasons) < maxReasons; r++ {
		for _, d := range driving {
			v.Driving = appendOnce(v.Driving, d.CharacterID)
			if r < len(d.Reasons) && len(v.Reasons) < maxReasons {
				v.Reasons = append(v.Reasons, displayName(d)+": "+d.Reasons[r])
			}
		}
	}
	if unresolved > 0 && len(v.Reasons) < maxReasons {
		v.Reasons = append(v.Reasons, unresolvedReason(unresolved))
	}
	return v
}

func unresolvedReason(n int) string {
	return fmt.Sprintf("%d %s not resolved, no kill data for them", n, plural(n, "capsuleer", "capsuleers"))
}

func appendOnce(ids []int64, id int64) []int64 {
	for _, x := range ids {
		if x == id {
			return ids
		}
	}
	return append(ids, id)
}

func displayName(p PilotScore) string {
	if p.Name != "" {
		return p.Name
	}
	return fmt.Sprintf("#%d", p.CharacterID)
}

// findGroups finds corp (2+) and alliance (3+) groups among resolved
// pilots that are not blue (marks may be nil), and the boost each member
// gets from a group with recent activity. NPC corps make no group.
func findGroups(pilots []PilotInput, marks []*Mark, ctx Context) ([]GroupSignal, map[int64]groupBoost) {
	var groups []GroupSignal
	boosts := map[int64]groupBoost{}
	scan := func(kind string, minMembers int, id func(PilotInput) int64) {
		var order []int64
		members := map[int64][]int64{}
		for i, p := range pilots {
			e := id(p)
			if !p.Resolved || e == 0 || (kind == "corp" && IsNPCCorp(e)) || (marks != nil && isBlue(marks[i])) {
				continue
			}
			if _, ok := members[e]; !ok {
				order = append(order, e)
			}
			members[e] = append(members[e], p.CharacterID)
		}
		for _, e := range order {
			m := members[e]
			if len(m) < minMembers {
				continue
			}
			label := fmt.Sprintf("possible fleet: %d in same %s", len(m), kind)
			groups = append(groups, GroupSignal{Label: label, MemberIDs: m})
			a, ok := ctx.EntityRecent[e]
			if !ok || (a.Kills == 0 && a.Ganks == 0) {
				continue
			}
			for _, c := range m {
				if _, done := boosts[c]; !done {
					boosts[c] = groupBoost{bonus: groupActivityBonus, reason: label + ", " + activityPhrase(kind, a)}
				}
			}
		}
	}
	scan("corp", minCorpGroup, func(p PilotInput) int64 { return p.CorporationID })
	scan("alliance", minAllianceGroup, func(p PilotInput) int64 { return p.AllianceID })
	return groups, boosts
}

func activityPhrase(kind string, a EntityActivity) string {
	more := ""
	if a.Capped {
		more = "+"
	}
	s := fmt.Sprintf("%s has %d%s recent %s", kind, a.Kills, more, plural(a.Kills, "kill", "kills"))
	if a.Ganks > 0 {
		s += fmt.Sprintf(", %d%s %s", a.Ganks, more, plural(a.Ganks, "gank", "ganks"))
	}
	return s
}
