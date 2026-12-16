package staticdata

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/Coop25/eve-threat-server/internal/store"
)

type systemInfo struct {
	name   string
	sec    float64
	region int32
}

// Snapshot is an in-memory, read-only view of the static data. It is safe for
// concurrent use because nothing mutates it after NewSnapshot returns.
type Snapshot struct {
	systems    map[int32]systemInfo
	byName     map[string]int32
	sorted     []int32 // system IDs by name, for SearchSystems
	neighbours map[int32][]int32
	group      map[int32]int32
	category   map[int32]int32
	shipName   map[int32]string
	groupName  map[int32]string // by type ID
	regionName map[int32]string // by region ID
}

// NewSnapshot loads the static tables into memory.
func NewSnapshot(ctx context.Context, st *store.Store) (*Snapshot, error) {
	systems, nbs, types, err := st.LoadStatic(ctx)
	if err != nil {
		return nil, fmt.Errorf("load snapshot: %w", err)
	}
	regions, err := st.RegionNames(ctx)
	if err != nil {
		return nil, fmt.Errorf("load snapshot: %w", err)
	}
	s := &Snapshot{
		systems:    make(map[int32]systemInfo, len(systems)),
		byName:     make(map[string]int32, len(systems)),
		neighbours: make(map[int32][]int32, len(systems)),
		group:      make(map[int32]int32, len(types)),
		category:   make(map[int32]int32, len(types)),
		shipName:   make(map[int32]string, len(types)),
		groupName:  make(map[int32]string, len(types)),
		regionName: regions,
	}
	for _, x := range systems {
		s.systems[x.ID] = systemInfo{name: x.Name, sec: x.Security, region: x.RegionID}
		s.byName[strings.ToLower(x.Name)] = x.ID
		s.sorted = append(s.sorted, x.ID)
	}
	sort.Slice(s.sorted, func(i, j int) bool {
		a, b := s.systems[s.sorted[i]].name, s.systems[s.sorted[j]].name
		if la, lb := strings.ToLower(a), strings.ToLower(b); la != lb {
			return la < lb
		}
		return a < b
	})
	for _, n := range nbs {
		s.neighbours[n.From] = append(s.neighbours[n.From], n.To)
	}
	for _, t := range types {
		s.group[t.ID] = t.GroupID
		s.category[t.ID] = t.CategoryID
		s.shipName[t.ID] = t.Name
		s.groupName[t.ID] = t.GroupName
	}
	return s, nil
}

// SystemSecurity returns the true security status of a system.
func (s *Snapshot) SystemSecurity(id int32) (float64, bool) {
	x, ok := s.systems[id]
	return x.sec, ok
}

// SystemName returns the system name, or "" when unknown.
func (s *Snapshot) SystemName(id int32) string { return s.systems[id].name }

// SystemRegionName returns the name of a system's region, or "" when unknown.
func (s *Snapshot) SystemRegionName(id int32) string {
	return s.regionName[s.systems[id].region]
}

// SystemByName looks a system up by name, ignoring case.
func (s *Snapshot) SystemByName(name string) (int32, bool) {
	id, ok := s.byName[strings.ToLower(strings.TrimSpace(name))]
	return id, ok
}

// SystemMatch is one SearchSystems result.
type SystemMatch struct {
	ID       int32
	Name     string
	Security float64
}

// SearchSystems returns up to limit systems whose name contains q, ignoring
// case: names starting with q first, then the rest, each in name order.
func (s *Snapshot) SearchSystems(q string, limit int) []SystemMatch {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" || limit <= 0 {
		return nil
	}
	var prefix, contains []SystemMatch
	for _, id := range s.sorted {
		x := s.systems[id]
		lower := strings.ToLower(x.name)
		switch {
		case strings.HasPrefix(lower, q):
			if len(prefix) < limit {
				prefix = append(prefix, SystemMatch{id, x.name, x.sec})
			}
		case strings.Contains(lower, q):
			if len(contains) < limit {
				contains = append(contains, SystemMatch{id, x.name, x.sec})
			}
		}
	}
	out := append(prefix, contains...)
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// ShipGroup returns the group ID of a type.
func (s *Snapshot) ShipGroup(typeID int32) (int32, bool) {
	g, ok := s.group[typeID]
	return g, ok
}

// ShipName returns the name of a type, or "" when unknown.
func (s *Snapshot) ShipName(typeID int32) string { return s.shipName[typeID] }

// ShipGroupName returns the name of a type's group ("Assault Frigate"), or ""
// when unknown.
func (s *Snapshot) ShipGroupName(typeID int32) string { return s.groupName[typeID] }

// ShipCategory returns the category ID of a type.
func (s *Snapshot) ShipCategory(typeID int32) (int32, bool) {
	c, ok := s.category[typeID]
	return c, ok
}

// JumpsWithin runs a breadth-first search over stargate links and returns the
// jump count of every system within max jumps of from, including from at 0.
func (s *Snapshot) JumpsWithin(from int32, max int) map[int32]int {
	out := map[int32]int{from: 0}
	frontier := []int32{from}
	for d := 1; d <= max && len(frontier) > 0; d++ {
		var next []int32
		for _, id := range frontier {
			for _, n := range s.neighbours[id] {
				if _, seen := out[n]; !seen {
					out[n] = d
					next = append(next, n)
				}
			}
		}
		frontier = next
	}
	return out
}
