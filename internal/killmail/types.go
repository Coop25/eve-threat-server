// Package killmail holds the domain types for killmails.
package killmail

import "time"

// LabelSource says where a killmail's labels came from. live and enriched
// outrank archive; an archive write never replaces them.
type LabelSource string

const (
	SourceLive     LabelSource = "live"
	SourceEnriched LabelSource = "enriched"
	SourceArchive  LabelSource = "archive"
)

// ConcordKill is a killmail on which CONCORD killed a capsuleer: what a
// gank leaves behind, minutes after the kill it punishes.
type ConcordKill struct {
	KillmailID  int64
	CharacterID int64
	Time        time.Time
}

// Victim is the killmail's victim. Zero IDs mean absent.
type Victim struct {
	CharacterID, CorporationID, AllianceID int64
	ShipTypeID                             int32
}

// Attacker is one player attacker (CharacterID != 0).
type Attacker struct {
	CharacterID, CorporationID, AllianceID int64
	ShipTypeID                             int32
	FinalBlow                              bool
}

// Killmail is a normalized killmail.
type Killmail struct {
	ID              int64
	Hash            string
	Time            time.Time
	SystemID        int32
	Victim          Victim
	AttackerCount   int // all attackers including NPCs
	Labels          []string
	NPC, Solo, Awox bool
	TotalValue      float64
	LabelSource     LabelSource
	// Concord is set when CONCORD was among the attackers of a capsuleer: a
	// ship lost for an illegal attack.
	Concord   bool
	Attackers []Attacker // player attackers only
}
