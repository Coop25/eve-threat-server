package app

import (
	"context"
	"log"
	"sync/atomic"

	"github.com/Coop25/eve-threat-server/internal/killfeed"
	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/staticdata"
	"github.com/Coop25/eve-threat-server/internal/store"
)

// nameSource is the cached-name lookups the namer needs.
type nameSource interface {
	CharacterNames(ctx context.Context, ids []int64) (map[int64]string, error)
	EntityNames(ctx context.Context, ids []int64) (map[int64]string, error)
}

// killNamer fills victim names from the database caches and the static
// snapshot, never from ESI. It implements killfeed.Namer.
type killNamer struct {
	names nameSource
	snap  func() *staticdata.Snapshot
}

func newKillNamer(names nameSource, snap func() *staticdata.Snapshot) *killNamer {
	return &killNamer{names: names, snap: snap}
}

// Name returns one Kill per killmail, in order. Names the caches lack stay
// empty; a failed lookup is logged and leaves that kind of name empty.
func (n *killNamer) Name(ctx context.Context, kms []killmail.Killmail) []killfeed.Kill {
	var chars, entities []int64
	seenC, seenE := map[int64]bool{}, map[int64]bool{}
	for _, km := range kms {
		if id := km.Victim.CharacterID; id != 0 && !seenC[id] {
			seenC[id] = true
			chars = append(chars, id)
		}
		for _, id := range []int64{km.Victim.CorporationID, km.Victim.AllianceID} {
			if id != 0 && !seenE[id] {
				seenE[id] = true
				entities = append(entities, id)
			}
		}
	}
	charNames, err := n.names.CharacterNames(ctx, chars)
	if err != nil {
		log.Printf("kill names: character names: %v", err)
	}
	entityNames, err := n.names.EntityNames(ctx, entities)
	if err != nil {
		log.Printf("kill names: corporation/alliance names: %v", err)
	}
	snap := n.snap()
	out := make([]killfeed.Kill, len(kms))
	for i, km := range kms {
		k := killfeed.FromKillmail(km)
		k.Victim.CharacterName = charNames[km.Victim.CharacterID]
		k.Victim.CorporationName = entityNames[km.Victim.CorporationID]
		k.Victim.AllianceName = entityNames[km.Victim.AllianceID]
		if snap != nil {
			k.Victim.ShipName = snap.ShipName(km.Victim.ShipTypeID)
			k.Victim.ShipGroup = snap.ShipGroupName(km.Victim.ShipTypeID)
			if sec, ok := snap.SystemSecurity(km.SystemID); ok {
				k.SystemName = snap.SystemName(km.SystemID)
				k.SystemSecurity = &sec
				k.RegionName = snap.SystemRegionName(km.SystemID)
			}
		}
		out[i] = k
	}
	return out
}

// mapSystemSet is the set of systems drawn on the map, swapped atomically
// whenever the static data is (re)loaded. Until it is first built, has
// reports false for every system.
type mapSystemSet struct {
	set atomic.Pointer[map[int32]struct{}]
}

// rebuild reloads the set from the stored map data.
func (m *mapSystemSet) rebuild(ctx context.Context, st *store.Store) error {
	systems, _, _, err := st.MapData(ctx)
	if err != nil {
		return err
	}
	set := make(map[int32]struct{}, len(systems))
	for _, s := range systems {
		set[s.ID] = struct{}{}
	}
	m.set.Store(&set)
	return nil
}

func (m *mapSystemSet) has(id int32) bool {
	set := m.set.Load()
	if set == nil {
		return false
	}
	_, ok := (*set)[id]
	return ok
}
