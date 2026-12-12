package staticdata

import (
	"context"
	"fmt"
	"strings"

	"github.com/Coop25/eve-threat-server/internal/store"
)

type systemInfo struct {
	name string
	sec  float64
}

// Snapshot is an in-memory, read-only view of the static data. It is safe for
// concurrent use because nothing mutates it after NewSnapshot returns.
type Snapshot struct {
	systems    map[int32]systemInfo
	byName     map[string]int32
	neighbours map[int32][]int32
	group      map[int32]int32
	category   map[int32]int32
}

// NewSnapshot loads the static tables into memory.
func NewSnapshot(ctx context.Context, st *store.Store) (*Snapshot, error) {
	systems, nbs, types, err := st.LoadStatic(ctx)
	if err != nil {
		return nil, fmt.Errorf("load snapshot: %w", err)
	}
	s := &Snapshot{
		systems:    make(map[int32]systemInfo, len(systems)),
		byName:     make(map[string]int32, len(systems)),
		neighbours: make(map[int32][]int32, len(systems)),
		group:      make(map[int32]int32, len(types)),
		category:   make(map[int32]int32, len(types)),
	}
	for _, x := range systems {
		s.systems[x.ID] = systemInfo{name: x.Name, sec: x.Security}
		s.byName[strings.ToLower(x.Name)] = x.ID
	}
	for _, n := range nbs {
		s.neighbours[n.From] = append(s.neighbours[n.From], n.To)
	}
	for _, t := range types {
		s.group[t.ID] = t.GroupID
		s.category[t.ID] = t.CategoryID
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

// SystemByName looks a system up by name, ignoring case.
func (s *Snapshot) SystemByName(name string) (int32, bool) {
	id, ok := s.byName[strings.ToLower(strings.TrimSpace(name))]
	return id, ok
}

// ShipGroup returns the group ID of a type.
func (s *Snapshot) ShipGroup(typeID int32) (int32, bool) {
	g, ok := s.group[typeID]
	return g, ok
}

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
