package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
)

func TestKillFilterKey(t *testing.T) {
	if k := (KillFilter{}).Key(); k != "" {
		t.Fatalf("empty key %q", k)
	}
	if k := (KillFilter{Corporations: []int64{1, 2}, Alliances: []int64{3}, Between: true}).Key(); k != "c=1,2;a=3;between" {
		t.Fatalf("key %q", k)
	}
}

// filterKM is a map-counting kill in system 100: victim in corp/alliance,
// attackers in the given corp/alliance pairs.
func filterKM(id int64, at time.Time, victimCorp, victimAlliance int64, attackers ...[2]int64) killmail.Killmail {
	var atts []killmail.Attacker
	for i, a := range attackers {
		atts = append(atts, killmail.Attacker{CharacterID: id*10 + int64(i), CorporationID: a[0], AllianceID: a[1], ShipTypeID: 587})
	}
	km := testKM(id, at, killmail.SourceLive, []string{}, atts...)
	km.SystemID = 100
	km.Victim.CorporationID, km.Victim.AllianceID = victimCorp, victimAlliance
	return km
}

func TestMapHistoryFilter(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	until := from.Add(24 * time.Hour)
	at := from.Add(time.Hour)
	// Alliance 900 (corp 90) at war with alliance 800 (corp 80); 700 is a third party.
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		filterKM(1, at, 90, 900, [2]int64{80, 800}),                                     // 800 kills 900
		filterKM(2, at, 80, 800, [2]int64{90, 900}),                                     // 900 kills 800
		filterKM(3, at, 70, 700, [2]int64{80, 800}),                                     // 800 kills a third party
		filterKM(4, at, 90, 900, [2]int64{91, 900}),                                     // 900 friendly fire
		filterKM(5, at, 70, 700, [2]int64{71, 700}),                                     // nobody watched
		filterKM(6, at, 81, 0, [2]int64{90, 900}),                                       // 900 kills corp 81 (no alliance)
		filterKM(7, until, 90, 900, [2]int64{80, 800}),                                  // out of range
		filterKM(8, at.Add(time.Minute), 70, 700, [2]int64{80, 800}, [2]int64{80, 800}), // two attackers from one side: counted once
	}); err != nil {
		t.Fatal(err)
	}
	count := func(f KillFilter) int {
		t.Helper()
		b, err := s.MapHistory(ctx, from, until, false, f)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, x := range b {
			n += x.Kills
		}
		return n
	}
	if n := count(KillFilter{}); n != 7 {
		t.Fatalf("unfiltered = %d, want 7", n)
	}
	if n := count(KillFilter{Alliances: []int64{800}}); n != 4 { // 1, 2, 3, 8
		t.Fatalf("alliance 800 = %d, want 4", n)
	}
	if n := count(KillFilter{Corporations: []int64{90}}); n != 4 { // 1, 2, 4, 6
		t.Fatalf("corp 90 = %d, want 4", n)
	}
	if n := count(KillFilter{Alliances: []int64{800, 900}}); n != 6 { // all but 5
		t.Fatalf("800+900 = %d, want 6", n)
	}
	if n := count(KillFilter{Alliances: []int64{800, 900}, Between: true}); n != 2 { // 1, 2
		t.Fatalf("800 vs 900 = %d, want 2", n)
	}
	if n := count(KillFilter{Corporations: []int64{81}, Alliances: []int64{900}, Between: true}); n != 1 { // 6
		t.Fatalf("81 vs 900 = %d, want 1", n)
	}

	got, err := s.SystemKills(ctx, 100, from, until, KillFilter{Alliances: []int64{800, 900}, Between: true}, 10)
	if err != nil {
		t.Fatal(err)
	}
	ids := []int64{}
	for _, k := range got {
		ids = append(ids, k.ID)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []int64{1, 2}) {
		t.Fatalf("system kills = %v", ids)
	}
}

func TestSearchEntities(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	if err := s.SaveEntities(ctx, []Entity{
		{ID: 1, Name: "Goonswarm Federation", Kind: "alliance"},
		{ID: 2, Name: "Goon", Kind: "corporation"},
		{ID: 3, Name: "Goonies", Kind: ""}, // unknown kind: not offered
		{ID: 4, Name: "100%_Real", Kind: "corporation"},
		{ID: 5, Name: "100 Real", Kind: "corporation"},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.SearchEntities(ctx, "  GOON ", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != 2 || got[0].Kind != "corporation" || got[1].ID != 1 {
		t.Fatalf("goon = %+v", got)
	}
	if got, err := s.SearchEntities(ctx, "100%", 10); err != nil || len(got) != 1 || got[0].ID != 4 {
		t.Fatalf("wildcards are literal: %+v %v", got, err)
	}
	if got, err := s.SearchEntities(ctx, "", 10); err != nil || len(got) != 0 {
		t.Fatalf("empty: %+v %v", got, err)
	}
}
