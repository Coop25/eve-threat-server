// Package activity sums a week of kills into what the kill activity API says
// about each system.
package activity

import (
	"cmp"
	"slices"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

// Response is the kill activity answer. All its times are UTC, whole seconds.
type Response struct {
	GeneratedAt time.Time `json:"generated_at"`
	WindowHours int       `json:"window_hours"`
	Coverage    Coverage  `json:"coverage"`
	Systems     []System  `json:"systems"`
}

// Coverage says whether kills may be missing from the answer.
type Coverage struct {
	Complete   bool       `json:"complete"`     // no part of the window may be missing
	Live       bool       `json:"live"`         // the live feed was at its head lately
	CaughtUpAt *time.Time `json:"caught_up_at"` // when it last was, or nil
}

// System is the kills in one system.
type System struct {
	SystemID         int32      `json:"system_id"`
	Known            bool       `json:"known"` // in the static data
	Kills            Windows    `json:"kills"`
	Categories       Categories `json:"categories"`
	GangSizes        GangSizes  `json:"gang_sizes"`
	LastKillAt       *time.Time `json:"last_kill_at"`
	KillsByHour      [24]int    `json:"kills_by_hour"` // by UTC hour of the day, over the whole window
	TopAttackerShips []TopShip  `json:"top_attacker_ships"`
	Recent           []Recent   `json:"recent_kills"`
}

// Windows counts the kills in the last hour, day and week.
type Windows struct {
	Last1h  Count `json:"last_1h"`
	Last24h Count `json:"last_24h"`
	Last7d  Count `json:"last_7d"`
}

// Count is ships and pods destroyed. Structures are neither.
type Count struct {
	Ships int `json:"ships"`
	Pods  int `json:"pods"`
}

// Categories counts kills by threat.SystemKillCategory.
type Categories struct {
	Hunter       int `json:"hunter"`
	PvEVictim    int `json:"pve_victim"`
	Fleet        int `json:"fleet"`
	Gank         int `json:"gank"`
	Structure    int `json:"structure"`
	Other        int `json:"other"`
	Unclassified int `json:"unclassified"`
}

// GangSizes counts kills by how many capsuleers were on them: 1, 2-5, 6-15
// and 16 or more.
type GangSizes struct {
	Solo   int `json:"solo"`
	Small  int `json:"small"`
	Medium int `json:"medium"`
	Large  int `json:"large"`
}

// TopShip is a ship group attackers flew, and on how many kills.
type TopShip struct {
	Kind  string `json:"kind"` // "ship_group"
	ID    int32  `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// Recent is one of a system's newest kills.
type Recent struct {
	KillmailID         int64     `json:"killmail_id"`
	At                 time.Time `json:"at"`
	VictimShipTypeID   int32     `json:"victim_ship_type_id"`
	VictimShipName     string    `json:"victim_ship_name"`
	AttackerCount      int       `json:"attacker_count"`
	AttackerCorpID     int64     `json:"attacker_corp_id"`     // the final blow's, 0 for an NPC
	AttackerAllianceID int64     `json:"attacker_alliance_id"` // likewise
	Category           string    `json:"category"`
}

// How many recent kills and attacker ship groups a system lists.
const maxRecent, maxTopShips = 5, 5

// Summarize sums the snapshot's kills into the systems, in the order given.
// The snapshot holds one week of kills, newest first.
func Summarize(snap store.ActivitySnapshot, systems []int32, now time.Time) []System {
	bySystem := map[int32][]store.ActivityKill{}
	for _, k := range snap.Kills {
		if k.VictimCategory != threat.DeployableCategory {
			bySystem[k.SystemID] = append(bySystem[k.SystemID], k)
		}
	}
	out := make([]System, len(systems))
	for i, id := range systems {
		security, known := snap.Security[id]
		out[i] = summarizeSystem(bySystem[id], threat.SecurityClass(security, id), now, snap.GroupNames)
		out[i].SystemID, out[i].Known = id, known
	}
	return out
}

// summarizeSystem sums one system's kills, newest first and without
// deployables. Pods count only as pods and toward the last kill.
func summarizeSystem(kills []store.ActivityKill, space threat.Space, now time.Time, names map[int32]string) System {
	s := System{Recent: []Recent{}}
	flown := map[int32]int{} // attacker ship group: kills it was on
	for _, k := range kills {
		at := k.Time.UTC().Truncate(time.Second)
		if s.LastKillAt == nil {
			s.LastKillAt = &at
		}
		pod := threat.IsCapsule(k.VictimShipGroup)
		age := now.Sub(k.Time)
		s.Kills.Last7d.add(pod, k.VictimCategory)
		if age <= 24*time.Hour {
			s.Kills.Last24h.add(pod, k.VictimCategory)
		}
		if age <= time.Hour {
			s.Kills.Last1h.add(pod, k.VictimCategory)
		}
		if pod {
			continue
		}
		category := threat.SystemKillCategory(threat.SystemKill{
			Space: space, Ganked: k.Ganked, AttackerCount: k.AttackerCount,
			VictimShipType: k.VictimShipType, VictimShipGroup: k.VictimShipGroup, VictimCategory: k.VictimCategory,
			HunterHull: slices.ContainsFunc(k.AttackerGroups, threat.IsHunterHull),
		})
		s.Categories.add(category)
		s.GangSizes.add(k.Capsuleers)
		s.KillsByHour[at.Hour()]++
		for _, g := range k.AttackerGroups {
			flown[g]++
		}
		if len(s.Recent) < maxRecent {
			s.Recent = append(s.Recent, Recent{
				KillmailID: k.ID, At: at, VictimShipTypeID: k.VictimShipType, VictimShipName: k.VictimShipName,
				AttackerCount: k.AttackerCount, AttackerCorpID: k.FinalCorpID, AttackerAllianceID: k.FinalAllianceID,
				Category: category,
			})
		}
	}
	s.TopAttackerShips = topShips(flown, names)
	return s
}

func (c *Count) add(pod bool, victimCategory int32) {
	switch {
	case pod:
		c.Pods++
	case victimCategory != threat.StructureCategory:
		c.Ships++
	}
}

func (c *Categories) add(category string) {
	switch category {
	case "hunter":
		c.Hunter++
	case "pve_victim":
		c.PvEVictim++
	case "fleet":
		c.Fleet++
	case "gank":
		c.Gank++
	case "structure":
		c.Structure++
	case "other":
		c.Other++
	case "unclassified":
		c.Unclassified++
	}
}

func (g *GangSizes) add(capsuleers int) {
	switch {
	case capsuleers >= 16:
		g.Large++
	case capsuleers >= 6:
		g.Medium++
	case capsuleers >= 2:
		g.Small++
	case capsuleers == 1:
		g.Solo++
	}
}

// topShips returns the groups on the most kills, then by name.
func topShips(flown map[int32]int, names map[int32]string) []TopShip {
	out := []TopShip{}
	for id, n := range flown {
		out = append(out, TopShip{Kind: "ship_group", ID: id, Name: names[id], Count: n})
	}
	slices.SortFunc(out, func(a, b TopShip) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return out[:min(len(out), maxTopShips)]
}
