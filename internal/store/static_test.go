package store

import (
	"context"
	"reflect"
	"testing"
)

func fp(v float64) *float64 { return &v }

func TestMapDataFiltersSystems(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	systems := []StaticSystem{
		{ID: 1, Name: "A", Security: 0.9, RegionID: 7, X: fp(1), Y: fp(2)},
		{ID: 2, Name: "B", Security: 0.5, RegionID: 7, X: fp(3), Y: fp(4)},
		{ID: 3, Name: "Lonely", Security: 0.5, RegionID: 7, X: fp(5), Y: fp(6)},           // no gates
		{ID: 31000001, Name: "J1", Security: -1, X: fp(7), Y: fp(8)},                      // wormhole
		{ID: 31000002, Name: "J2", Security: -1, X: fp(9), Y: fp(10)},                     // wormhole
		{ID: 4, Name: "NoPos", Security: 0.5, RegionID: 7},                                // gated, unpositioned
		{ID: 31000003, Name: "J3", Security: -1, RegionID: 11000001},                      // classed by region
		{ID: 31000004, Name: "J4", Security: -1, WormholeClass: 13, X: fp(11), Y: fp(12)}, // own class, positioned
	}
	nbs := []StaticNeighbour{
		{From: 1, To: 2}, {From: 2, To: 1},
		{From: 31000001, To: 31000002}, {From: 31000002, To: 31000001},
		{From: 2, To: 4}, {From: 4, To: 2},
	}
	if err := s.ReplaceStatic(ctx, "b", systems, []StaticRegion{{ID: 7, Name: "Seven"}, {ID: 11000001, Name: "A-R00001", WormholeClass: 5}}, nbs, nil); err != nil {
		t.Fatal(err)
	}
	got, regions, gates, err := s.MapData(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int32
	for _, m := range got {
		ids = append(ids, m.ID)
	}
	if !reflect.DeepEqual(ids, []int32{1, 2, 31000003, 31000004}) {
		t.Fatalf("ids = %v, want [1 2 31000003 31000004]", ids)
	}
	if got[0].Class != 0 || got[2].Class != 5 || got[3].Class != 13 || got[2].X != 0 || got[2].RegionID != 11000001 {
		t.Fatalf("classes = %+v", got)
	}
	if got[3].X != 11 || got[3].Y != 12 {
		t.Fatalf("wormhole position = %+v", got[3])
	}
	if got[0].X != 1 || got[0].Y != 2 || got[0].Name != "A" || got[0].RegionID != 7 {
		t.Fatalf("system = %+v", got[0])
	}
	if !reflect.DeepEqual(regions, []StaticRegion{{ID: 7, Name: "Seven"}, {ID: 11000001, Name: "A-R00001"}}) {
		t.Fatalf("regions = %+v", regions)
	}
	if !reflect.DeepEqual(gates, [][2]int32{{1, 2}}) {
		t.Fatalf("gates = %v, want [[1 2]]", gates)
	}
}

func TestMapCoordsMissing(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	check := func(want bool) {
		t.Helper()
		got, err := s.MapCoordsMissing(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("MapCoordsMissing = %v, want %v", got, want)
		}
	}
	check(false) // empty table
	if err := s.ReplaceStatic(ctx, "b", []StaticSystem{{ID: 1, Name: "A"}}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := s.ReplaceStatic(ctx, "c", []StaticSystem{{ID: 1, Name: "A", X: fp(1), Y: fp(1)}}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	check(false)
}
