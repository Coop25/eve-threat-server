package staticdata

import "github.com/Coop25/eve-threat-server/internal/threat"

// Group and category IDs verified against EVE Ref on 2026-12-11.
var (
	// PvETargetGroups: Mining Barge, Exhumer, Hauler, Freighter, Blockade
	// Runner, Deep Space Transport, Expedition Frigate.
	PvETargetGroups = setOf(463, 543, 28, 513, 1202, 380, 1283)
	// HunterHullGroups: Covert Ops, Stealth Bomber, Force Recon Ship,
	// Strategic Cruiser, Heavy Interdiction Cruiser, Interdictor.
	HunterHullGroups = setOf(830, 834, 833, 963, 894, 541)
	// GankHullTypes: Catalyst, Talos, Tornado.
	GankHullTypes = setOf(16240, 4308, 4310)
	// PaddingVictimGroups: Shuttle, Corvette.
	PaddingVictimGroups = setOf(31, 237)
)

const (
	// GankHullGroup is Attack Battlecruiser.
	GankHullGroup = 1201
	// StructureCategory is the Structure category.
	StructureCategory = 65
	// DeployableCategory is the Deployable category.
	DeployableCategory = 22
)

func setOf(ids ...int32) map[int32]bool {
	m := make(map[int32]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

// IsPvETarget reports whether the group is a typical gank target.
func IsPvETarget(groupID int32) bool { return PvETargetGroups[groupID] }

// IsHunterHull reports whether the group is a hunter hull class.
func IsHunterHull(groupID int32) bool { return HunterHullGroups[groupID] }

// IsGankHull reports whether the ship is a gank hull, by type or by group.
func IsGankHull(typeID, groupID int32) bool {
	return GankHullTypes[typeID] || groupID == GankHullGroup
}

// IsPaddingVictim reports whether the victim group is a cheap padding ship.
func IsPaddingVictim(groupID int32) bool { return PaddingVictimGroups[groupID] }

// SecurityClass classifies a system. Highsec is security rounded to one
// decimal being at least 0.5 (true value at least 0.45); lowsec is 0.1 to 0.4;
// wormhole systems (IDs 31000000-31999999) are identified by ID.
func SecurityClass(sec float64, systemID int32) threat.Space {
	switch {
	case systemID >= 31000000 && systemID <= 31999999:
		return threat.Wormhole
	case sec >= 0.45:
		return threat.Highsec
	case sec >= 0.05:
		return threat.Lowsec
	default:
		return threat.Nullsec
	}
}
