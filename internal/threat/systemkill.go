package threat

// SystemKill is what a whole kill's category depends on.
type SystemKill struct {
	Space                                           Space
	Ganked                                          bool // labelled ganked
	AttackerCount                                   int  // the killmail's, NPCs included
	VictimShipType, VictimShipGroup, VictimCategory int32
	HunterHull                                      bool // any attacker flew a hunter hull
}

// SystemKillCategory is the category of a whole kill, the first that applies:
// "unclassified" (victim type not in the static data), "structure"
// (IsAnyStructure), "gank", "fleet", "other" (anti-ganking), "pve_victim",
// "hunter" or "other". The ExplainKills categories judge one capsuleer's part
// in a kill, so they do not fit here. Attacker counts are the killmail's own,
// not the gang labels.
func SystemKillCategory(k SystemKill) string {
	switch {
	case k.VictimCategory == 0:
		return "unclassified"
	case IsAnyStructure(k.VictimCategory):
		return "structure"
	case k.Ganked:
		return "gank"
	case k.AttackerCount >= 50:
		return "fleet"
	case k.Space == Highsec && isGankShipVictim(killInfo{KillFact: KillFact{
		VictimShipType: k.VictimShipType, VictimShipGroup: k.VictimShipGroup}}):
		return "other"
	case IsPvETarget(k.VictimShipGroup) && k.AttackerCount <= 9:
		return "pve_victim"
	case k.HunterHull:
		return "hunter"
	default:
		return "other"
	}
}
