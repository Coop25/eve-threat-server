package killmail

import (
	"strconv"
	"time"

	"github.com/Coop25/eve-threat-server/internal/threat"
)

// gankWindow is how soon after a highsec kill CONCORD must kill an attacker
// for the kill to count as a gank.
const gankWindow = threat.ConcordWindow

// isSolo is exactly one player attacker and no NPC attackers.
func isSolo(km Killmail) bool {
	return len(km.Attackers) == 1 && km.AttackerCount == 1
}

// bucket is zKill's mutually exclusive attacker-count label.
func bucket(n int) string {
	switch {
	case n >= 100:
		return "#:100+"
	case n >= 50:
		return "#:50+"
	case n >= 25:
		return "#:25+"
	case n >= 10:
		return "#:10+"
	case n >= 5:
		return "#:5+"
	case n >= 2:
		return "#:2+"
	default:
		return "#:1"
	}
}

// ArchiveLabels computes the zKill-style labels for an archive killmail.
// NPC attackers are AttackerCount minus the player attackers.
func ArchiveLabels(km Killmail, s Static) []string {
	var labels []string
	if sec, ok := s.SystemSecurity(km.SystemID); ok {
		switch threat.SecurityClass(sec, km.SystemID) {
		case threat.Highsec:
			labels = append(labels, "loc:highsec")
		case threat.Lowsec:
			labels = append(labels, "loc:lowsec")
		case threat.Nullsec:
			labels = append(labels, "loc:nullsec")
		case threat.Wormhole:
			labels = append(labels, "loc:w-space")
		}
	}
	if km.Victim.ShipTypeID != 0 {
		if c, ok := s.ShipCategory(km.Victim.ShipTypeID); ok {
			labels = append(labels, "cat:"+strconv.Itoa(int(c)))
		}
	}
	if isSolo(km) {
		labels = append(labels, "solo")
	}
	labels = append(labels, bucket(km.AttackerCount))
	if len(km.Attackers) == 0 {
		labels = append(labels, "npc")
	} else {
		labels = append(labels, "pvp")
	}
	if km.Victim.ShipTypeID != 0 {
		if g, ok := s.ShipGroup(km.Victim.ShipTypeID); ok && threat.IsPaddingVictim(g) {
			labels = append(labels, "padding")
		}
	}
	return labels
}

// MarkArchiveGanks adds "ganked" to every highsec kill in day that has a
// player attacker who was killed by CONCORD within 10 minutes after it.
// concordKills maps a victim character ID to the times that character was
// killed by a killmail with a CONCORD attacker.
func MarkArchiveGanks(day []Killmail, concordKills map[int64][]time.Time) {
	for i := range day {
		km := &day[i]
		if !hasLabel(km.Labels, "loc:highsec") || hasLabel(km.Labels, "ganked") {
			continue
		}
		if gankedByConcord(km, concordKills) {
			km.Labels = append(km.Labels, "ganked")
		}
	}
}

func gankedByConcord(km *Killmail, concordKills map[int64][]time.Time) bool {
	for _, a := range km.Attackers {
		for _, t := range concordKills[a.CharacterID] {
			if d := t.Sub(km.Time); d >= 0 && d <= gankWindow {
				return true
			}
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
