package scan

import (
	"slices"
	"strconv"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/staticdata"
	"github.com/Coop25/eve-threat-server/internal/store"
)

// MaxKillersHere is how many of a kill's attackers a KillHere names.
const MaxKillersHere = 25

// KillHere is a kill in the system of a live card.
type KillHere struct {
	KillmailID int64     `json:"killmail_id"`
	Time       time.Time `json:"time"`
	VictimID   int64     `json:"victim_id,omitempty"`
	VictimName string    `json:"victim_name,omitempty"`
	ShipName   string    `json:"ship_name,omitempty"`
	Value      float64   `json:"value"`
	// Killers are the player attackers, the final blow first; only the first
	// MaxKillersHere have names. The rest let the page tag their rows.
	Killers     []Killer `json:"killers"`
	KillerCount int      `json:"killer_count"`
	ZkillURL    string   `json:"zkill_url"`
}

// Killer is one attacker; Name is empty when it is not known.
type Killer struct {
	CharacterID int64  `json:"character_id"`
	Name        string `json:"name,omitempty"`
}

// NewKillHere describes km with the names known by character ID, and returns
// its named killers as characters, with the affiliation the killmail shows.
func NewKillHere(km killmail.Killmail, names map[int64]string, snap *staticdata.Snapshot) (KillHere, []store.Character) {
	k := KillHere{
		KillmailID: km.ID, Time: km.Time, VictimID: km.Victim.CharacterID, VictimName: names[km.Victim.CharacterID],
		Value: km.TotalValue, KillerCount: len(km.Attackers), Killers: []Killer{},
		ZkillURL: "https://zkillboard.com/kill/" + strconv.FormatInt(km.ID, 10) + "/",
	}
	if snap != nil {
		k.ShipName = snap.ShipName(km.Victim.ShipTypeID)
	}
	var chars []store.Character
	for i, a := range finalBlowFirst(km) {
		n := ""
		if i < MaxKillersHere {
			n = names[a.CharacterID]
		}
		k.Killers = append(k.Killers, Killer{CharacterID: a.CharacterID, Name: n})
		if n != "" {
			chars = append(chars, store.Character{ID: a.CharacterID, Name: n, CorporationID: a.CorporationID, AllianceID: a.AllianceID, AffiliationCheckedAt: km.Time})
		}
	}
	return k, chars
}

// KillersOf returns the player attackers a KillHere names: the final blow
// first, at most MaxKillersHere.
func KillersOf(km killmail.Killmail) []killmail.Attacker {
	as := finalBlowFirst(km)
	return as[:min(len(as), MaxKillersHere)]
}

func finalBlowFirst(km killmail.Killmail) []killmail.Attacker {
	as := slices.Clone(km.Attackers)
	slices.SortStableFunc(as, func(a, b killmail.Attacker) int {
		switch {
		case a.FinalBlow == b.FinalBlow:
			return 0
		case a.FinalBlow:
			return -1
		}
		return 1
	})
	return as
}
