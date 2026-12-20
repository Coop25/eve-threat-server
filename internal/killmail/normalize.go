package killmail

import (
	"encoding/json"
	"fmt"
	"time"
)

// Static is the static data the archive label computation needs. It is
// satisfied by *staticdata.Snapshot.
type Static interface {
	SystemSecurity(systemID int32) (float64, bool)
	ShipGroup(typeID int32) (int32, bool)
	ShipCategory(typeID int32) (int32, bool)
}

// ConcordCorpID is the CONCORD corporation.
const ConcordCorpID = 1000125

type esiKillmail struct {
	KillmailID   int64     `json:"killmail_id"`
	KillmailTime time.Time `json:"killmail_time"`
	SolarSystem  int32     `json:"solar_system_id"`
	Victim       struct {
		CharacterID   int64 `json:"character_id"`
		CorporationID int64 `json:"corporation_id"`
		AllianceID    int64 `json:"alliance_id"`
		ShipTypeID    int32 `json:"ship_type_id"`
	} `json:"victim"`
	Attackers []esiAttacker `json:"attackers"`
}

type esiAttacker struct {
	CharacterID   int64 `json:"character_id"`
	CorporationID int64 `json:"corporation_id"`
	AllianceID    int64 `json:"alliance_id"`
	ShipTypeID    int32 `json:"ship_type_id"`
	FinalBlow     bool  `json:"final_blow"`
}

type zkbBlock struct {
	Hash       string    `json:"hash"`
	Labels     *[]string `json:"labels"`
	NPC        bool      `json:"npc"`
	Solo       bool      `json:"solo"`
	Awox       bool      `json:"awox"`
	TotalValue float64   `json:"totalValue"`
}

func parseESI(esi json.RawMessage) (esiKillmail, error) {
	var e esiKillmail
	if err := json.Unmarshal(esi, &e); err != nil {
		return e, fmt.Errorf("decode esi killmail: %w", err)
	}
	if e.KillmailID == 0 {
		return e, fmt.Errorf("esi killmail has no killmail_id")
	}
	if e.KillmailTime.IsZero() {
		return e, fmt.Errorf("esi killmail %d has no killmail_time", e.KillmailID)
	}
	return e, nil
}

func (e esiKillmail) base() Killmail {
	km := Killmail{
		ID:       e.KillmailID,
		Time:     e.KillmailTime.UTC(),
		SystemID: e.SolarSystem,
		Victim: Victim{
			CharacterID:   e.Victim.CharacterID,
			CorporationID: e.Victim.CorporationID,
			AllianceID:    e.Victim.AllianceID,
			ShipTypeID:    e.Victim.ShipTypeID,
		},
		AttackerCount: len(e.Attackers),
	}
	for _, a := range e.Attackers {
		if a.CorporationID == ConcordCorpID && km.Victim.CharacterID != 0 {
			km.Concord = true
		}
		if a.CharacterID == 0 {
			continue
		}
		// Field by field on purpose: a conversion would stop compiling, or
		// silently change meaning, when either struct gains a field.
		//lint:ignore S1016 explicit copy keeps the wire and domain types independent
		km.Attackers = append(km.Attackers, Attacker{
			CharacterID:   a.CharacterID,
			CorporationID: a.CorporationID,
			AllianceID:    a.AllianceID,
			ShipTypeID:    a.ShipTypeID,
			FinalBlow:     a.FinalBlow,
		})
	}
	return km
}

// FromLive normalizes an R2Z2 item: labels, npc, solo, awox and totalValue
// come from the zkb block.
func FromLive(esi, zkb json.RawMessage) (Killmail, error) {
	e, err := parseESI(esi)
	if err != nil {
		return Killmail{}, err
	}
	var z zkbBlock
	if err := json.Unmarshal(zkb, &z); err != nil {
		return Killmail{}, fmt.Errorf("decode zkb block: %w", err)
	}
	if z.Hash == "" || z.Labels == nil {
		return Killmail{}, fmt.Errorf("zkb block for killmail %d lacks hash or labels", e.KillmailID)
	}
	km := e.base()
	km.Hash = z.Hash
	km.Labels = *z.Labels
	km.NPC, km.Solo, km.Awox, km.TotalValue = z.NPC, z.Solo, z.Awox, z.TotalValue
	km.LabelSource = SourceLive
	return km, nil
}

// FromArchive normalizes a raw ESI killmail from a daily archive and computes
// its labels. The archive carries no zKill block, so the hash is empty.
func FromArchive(esi json.RawMessage, s Static) (Killmail, error) {
	e, err := parseESI(esi)
	if err != nil {
		return Killmail{}, err
	}
	km := e.base()
	km.LabelSource = SourceArchive
	km.Labels = ArchiveLabels(km, s)
	km.NPC = len(km.Attackers) == 0
	km.Solo = isSolo(km)
	return km, nil
}

// ConcordVictim reports the victim character and kill time when any raw
// attacker is CONCORD and the victim is a character.
func ConcordVictim(esi json.RawMessage) (characterID int64, at time.Time, ok bool) {
	var e esiKillmail
	if err := json.Unmarshal(esi, &e); err != nil || e.Victim.CharacterID == 0 {
		return 0, time.Time{}, false
	}
	for _, a := range e.Attackers {
		if a.CorporationID == ConcordCorpID {
			return e.Victim.CharacterID, e.KillmailTime.UTC(), true
		}
	}
	return 0, time.Time{}, false
}
