package threat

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
	// ThrasherType is the Thrasher, a common gank destroyer. It only tells
	// anti-ganking apart in the kill breakdown (a highsec victim in one); it
	// is not a gank hull for scoring.
	ThrasherType = 16242
	// GankHullGroup is Attack Battlecruiser.
	GankHullGroup = 1201
	// ShipCategory is the Ship category, pods included.
	ShipCategory = 6
	// StructureCategory is the Structure category.
	StructureCategory = 65
	// OrbitalCategory is the Orbitals category: customs offices.
	OrbitalCategory = 46
	// StarbaseCategory is the Starbase category: control towers and what
	// stands around them.
	StarbaseCategory = 23
	// SovereigntyCategory is the Sovereignty Structures category.
	SovereigntyCategory = 40
	// DeployableCategory is the Deployable category.
	DeployableCategory = 22
	// CapsuleGroup is Capsule: a pod, every variant included.
	CapsuleGroup = 29
)

// IsAnyStructure reports whether a victim of the category is a structure of
// any kind: a citadel, customs office, starbase or sovereignty structure. The
// score and the breakdown only know StructureCategory; this is for the kill
// activity API.
func IsAnyStructure(categoryID int32) bool {
	switch categoryID {
	case StructureCategory, OrbitalCategory, StarbaseCategory, SovereigntyCategory:
		return true
	}
	return false
}

// IsNPCCorp reports whether a corporation ID is an NPC corporation
// (1000000-1999999): the starter and school corps every new capsuleer joins,
// such as University of Caille. Sharing one says nothing about who flies
// together.
func IsNPCCorp(id int64) bool { return id >= 1000000 && id < 2000000 }

// IsCapsule reports whether the victim group is a pod.
func IsCapsule(groupID int32) bool { return groupID == CapsuleGroup }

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
func SecurityClass(sec float64, systemID int32) Space {
	switch {
	case systemID >= 31000000 && systemID <= 31999999:
		return Wormhole
	case sec >= 0.45:
		return Highsec
	case sec >= 0.05:
		return Lowsec
	default:
		return Nullsec
	}
}
