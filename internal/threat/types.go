// Package threat holds the pure scoring logic. It imports no other project
// package.
package threat

import "time"

// Space is the security class of a solar system.
type Space string

const (
	Highsec      Space = "highsec"
	Lowsec       Space = "lowsec"
	Nullsec      Space = "nullsec"
	Wormhole     Space = "wormhole"
	UnknownSpace Space = "unknown"
)

// Settings are the user's scoring settings. Callers must start from
// DefaultSettings() and change fields from there: the zero value excludes
// structures, deployables and padding and has thresholds of 0.
type Settings struct {
	// Window is how far back kills count. Zero or less means no limit.
	Window time.Duration
	// SpaceFilter is "all" (or empty) or one of "highsec", "lowsec",
	// "nullsec", "wormhole"; kills in other space are excluded.
	SpaceFilter        string
	IncludeStructures  bool
	IncludeDeployables bool
	IncludePadding     bool
	// HighThreatKills is how many hunting kills make a Hunter.
	HighThreatKills int
	// HighThreatGanks is how many ganks make a Ganker.
	HighThreatGanks int
	// NearbyJumps, when above 0, makes a recent (48 h) non-fleet kill at most
	// this many jumps from the scanned system a caution signal and weighs
	// nearby kills more. 0 (the default) turns the proximity check off.
	NearbyJumps int
	// Lists are the viewer's blue and watch entries; nil means none. It is
	// a pointer so Settings stay comparable: equal lists share one pointer.
	Lists *Lists
}

// DefaultSettings returns a 90 day window over all space with every kind of
// kill included, 3 hunting kills for a Hunter and 1 gank for a Ganker.
func DefaultSettings() Settings {
	return Settings{
		Window:             90 * 24 * time.Hour,
		SpaceFilter:        "all",
		IncludeStructures:  true,
		IncludeDeployables: true,
		IncludePadding:     true,
		HighThreatKills:    3,
		HighThreatGanks:    1,
	}
}

// ConcordWindow is how soon after a highsec kill CONCORD must kill one of
// its attackers for the kill to count as a gank.
const ConcordWindow = 10 * time.Minute

// KillFact is one kill a pilot took part in, as an attacker.
type KillFact struct {
	Time time.Time
	// JumpsAway is the distance from the current system; -1 is unknown.
	JumpsAway         int
	Space             Space
	Labels            []string
	AttackerCount     int
	AttackerShipType  int32
	AttackerShipGroup int32
	VictimShipGroup   int32
	VictimCategory    int32
	// VictimShipType tells a gank ship victim (anti-ganking) apart.
	VictimShipType int32
	// VictimCharacterID ties a pod kill to the ship kill before it; 0 when
	// the victim was not a player.
	VictimCharacterID int64
	// LabelsOurs is true when Labels were worked out here from zKillboard's
	// daily archive, which carries none, rather than given by zKillboard.
	LabelsOurs bool
}

// PilotInput is one pilot in local with their kills.
type PilotInput struct {
	CharacterID   int64
	Name          string
	CorporationID int64
	AllianceID    int64
	Resolved      bool
	Kills         []KillFact
}

// EntityActivity is a corporation's or alliance's recent kill activity.
type EntityActivity struct {
	Kills, Ganks int
	// Capped means the counts hit the query limit and are a lower bound.
	Capped bool
}

// Context is the situation a scan is scored in.
type Context struct {
	Now   time.Time
	Space Space
	// CoverageHoles means the kill history inside the window is incomplete.
	CoverageHoles bool
	// CoverageNote says which stretch is missing; the generic CoverageWarning
	// is used when it is empty.
	CoverageNote string
	// CoverageCaution, when set, is the headline of a caution verdict for a
	// room that would otherwise be quiet: the holes are serious enough (the
	// live feed is behind, or much of the window is missing) that "quiet"
	// cannot be trusted. Smaller holes only add the warning.
	CoverageCaution string
	// EntityRecent is recent activity keyed by corporation or alliance ID.
	EntityRecent map[int64]EntityActivity
}

// Level is a pilot's threat level.
type Level string

const (
	LevelUnknown Level = "unknown"
	LevelLow     Level = "low"
	LevelCaution Level = "caution"
	LevelHigh    Level = "high"
)

// PilotScore is the scored result for one pilot.
type PilotScore struct {
	CharacterID  int64  `json:"character_id"`
	Name         string `json:"name"`
	Resolved     bool   `json:"resolved"`
	Kills        int    `json:"kills"`
	Ganks        int    `json:"ganks"`
	HuntingKills int    `json:"hunting_kills"`
	// PodKills is how many of the HuntingKills are pod kills that stand on
	// their own (not the pod of a ship this pilot had just killed).
	PodKills int `json:"pod_kills"`
	// GankHullKills counts highsec kills in an attack battlecruiser
	// (Catalyst, Talos, Tornado, ...); two make a Ganker on their own.
	GankHullKills int        `json:"gank_hull_kills"`
	LastKill      *time.Time `json:"last_kill"`
	// SpaceKills counts the kills per kind of space (unknown space left
	// out); nil when there are none.
	SpaceKills map[Space]int `json:"space_kills,omitempty"`
	// Areas are the kinds of space this capsuleer is active in, most kills
	// first: at least minAreaKills non-fleet kills there, and at least
	// minAreaShare of their non-fleet kills in known space.
	Areas  []Space `json:"areas,omitempty"`
	Hunter bool    `json:"hunter"`
	Ganker bool    `json:"ganker"`
	// Score is 0-100 and never decreases with Level.
	Score int   `json:"score"`
	Level Level `json:"level"`
	// Reasons are plain language, most important first, at most 3.
	Reasons []string `json:"reasons"`
	// Standing is the blue or watch entry that applies, if any.
	Standing *Mark `json:"standing,omitempty"`
}

// VerdictLevel is the system verdict.
type VerdictLevel string

const (
	VerdictUnknown VerdictLevel = "unknown"
	VerdictQuiet   VerdictLevel = "quiet"
	VerdictCaution VerdictLevel = "caution"
	VerdictDanger  VerdictLevel = "danger"
)

// Verdict is the per-system answer.
type Verdict struct {
	Level    VerdictLevel `json:"level"`
	Headline string       `json:"headline"`
	// Driving are the pilots at the verdict's level, highest score first.
	Driving []int64 `json:"driving"`
	// Reasons are the driving pilots' top reasons, prefixed with the name.
	Reasons         []string `json:"reasons"`
	CoverageWarning string   `json:"coverage_warning"`
	// LabelWarning, when set, says estimated labels on this room's kills may
	// be wrong; it never changes Level. Set by the scan service.
	LabelWarning string `json:"label_warning,omitempty"`
}

// GroupSignal is a set of pilots in local who share a corp or alliance.
type GroupSignal struct {
	Label     string  `json:"label"`
	MemberIDs []int64 `json:"member_ids"`
}

// Result is the output of Evaluate.
type Result struct {
	Pilots  []PilotScore  `json:"pilots,omitempty"`
	Verdict Verdict       `json:"verdict"`
	Groups  []GroupSignal `json:"groups"`
}
