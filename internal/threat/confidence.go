package threat

// Confidence levels of a kill's category: how sure the breakdown is that it
// read the kill right.
const (
	// ConfidenceHigh: decided by facts on the killmail (ships, space, gang
	// size from zKillboard's labels) or a direct match (a CONCORD loss found).
	ConfidenceHigh = "high"
	// ConfidenceMedium: decided by a strong pattern with known exceptions,
	// or by a gang size counted from the attackers.
	ConfidenceMedium = "medium"
	// ConfidenceLow: decided with data missing (unknown space or gang size).
	ConfidenceLow = "low"
)

var confidenceRank = map[string]int{ConfidenceLow: 0, ConfidenceMedium: 1, ConfidenceHigh: 2}

// Confidence is how sure the breakdown is of a kill's category, and why.
type Confidence struct {
	Level string `json:"level"`
	Why   string `json:"why"`
}

// lower keeps the less confident of c and d (c on a tie).
func (c Confidence) lower(d Confidence) Confidence {
	if confidenceRank[d.Level] < confidenceRank[c.Level] {
		return d
	}
	return c
}

// gangSource says where a kill's gang size comes from: "label" (zKillboard),
// "count" (the attackers on the killmail, NPCs included) or "unknown".
func gangSource(k KillFact) string {
	for _, l := range k.Labels {
		if _, ok := gangLabels[l]; ok {
			return "label"
		}
	}
	if k.AttackerCount > 0 {
		return "count"
	}
	return "unknown"
}

// usesGang reports whether a category's answer rests on the gang size.
func usesGang(category string) bool {
	switch category {
	case CategoryFleet, CategoryHuntingPvE, CategoryPod, CategoryPvP:
		return true
	}
	return false
}

// confidenceOf rates a kept kill's category: the rule's own confidence,
// lowered when the gang size it rests on was counted or unknown, or when
// the space is unknown.
func confidenceOf(k killInfo, category string) Confidence {
	c := ruleConfidence(k, category)
	if usesGang(category) {
		switch gangSource(k.KillFact) {
		case "count":
			c = c.lower(Confidence{ConfidenceMedium, "The gang size comes from the attackers on the killmail, which include NPCs: zKillboard gave no size label"})
		case "unknown":
			c = c.lower(Confidence{ConfidenceLow, "The gang size is unknown: no zKillboard size label and no attacker count"})
		}
	}
	if k.Space == "" || k.Space == UnknownSpace {
		c = c.lower(Confidence{ConfidenceLow, "The system's security is unknown, so the highsec checks could not be told apart"})
	}
	return c
}

// ruleConfidence is how sure the rule that decided a kill is, on its own.
func ruleConfidence(k killInfo, category string) Confidence {
	switch category {
	case CategoryGank:
		if k.LabelsOurs {
			return Confidence{ConfidenceHigh, "One of the attackers lost their ship to CONCORD right after (we found the CONCORD kill ourselves): proof the attack was illegal"}
		}
		return Confidence{ConfidenceHigh, "zKillboard matched the kill to an attacker's loss to CONCORD: proof the attack was illegal"}
	case CategoryAntiGank:
		return Confidence{ConfidenceMedium, "A gank ship dying in highsec is almost always a ganker, but it could have been lost in a war or a duel"}
	case CategoryGankHull:
		return Confidence{ConfidenceMedium, "A ship built for ganking, but no CONCORD response was found: it may have been a war, a duel or a suspect, or a gank whose CONCORD kill is missing"}
	case CategoryFleet:
		return Confidence{ConfidenceHigh, "The gang size is on the killmail"}
	case CategoryHuntingPvE:
		return Confidence{ConfidenceHigh, "The victim's ship and the gang size are on the killmail"}
	case CategoryHuntingHull:
		if k.AttackerShipGroup == strategicCruiserGroup {
			return Confidence{ConfidenceMedium, "Strategic cruisers are often, but not always, fitted to cloak and hunt"}
		}
		return Confidence{ConfidenceHigh, "Their ship is on the killmail, and it is built for hunting"}
	case CategoryPod:
		return Confidence{ConfidenceHigh, "A pod, with no kill of theirs on its ship in the 5 minutes before"}
	case CategoryPodFollowUp:
		return Confidence{ConfidenceHigh, "Their kill on this capsuleer's ship is in the 5 minutes before"}
	case CategoryLegalHighsec:
		return Confidence{ConfidenceMedium, "Inferred: no CONCORD response was found, and killmails carry no war, suspect or duel flag"}
	default: // CategoryPvP
		return Confidence{ConfidenceHigh, "None of the threat signs apply: no PvE victim hunted, no hunter hull, no highsec"}
	}
}

// filteredConfidence is the confidence of a kill a setting leaves out.
var filteredConfidence = Confidence{ConfidenceHigh, "Your own settings leave it out"}

// strategicCruiserGroup is Strategic Cruiser, a hunter hull that is not
// always fitted to hunt.
const strategicCruiserGroup = 963
