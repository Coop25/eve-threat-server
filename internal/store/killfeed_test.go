package store

import (
	"context"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
)

func feedKM(id int64, system int32, at time.Time, ship int32, value float64, labels []string, npc bool) killmail.Killmail {
	km := mapKM(id, system, at, labels, npc)
	km.Victim.ShipTypeID = ship
	km.TotalValue = value
	return km
}

func withAttackers(km killmail.Killmail, as ...killmail.Attacker) killmail.Killmail {
	km.Attackers = as
	km.AttackerCount = len(as)
	return km
}

// seedFeed stores a day of kills: counting ones in hours 1 and 3, plus an
// NPC kill, a padding kill, a wormhole kill and one from the day before.
func seedFeed(t *testing.T, s *Store, day time.Time) {
	t.Helper()
	ctx := context.Background()
	if err := s.ReplaceStatic(ctx, "b", nil, nil, nil, []StaticType{
		{ID: 587, Name: "Rifter", GroupID: 25, CategoryID: 6, GroupName: "Frigate"},
		{ID: 620, Name: "Osprey", GroupID: 26, CategoryID: 6, GroupName: "Cruiser"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		feedKM(1, 100, day.Add(1*time.Hour+5*time.Minute), 587, 10e6, []string{}, false),
		feedKM(2, 100, day.Add(1*time.Hour+30*time.Minute), 587, 20e6, []string{"ganked"}, false),
		withAttackers(feedKM(3, 200, day.Add(3*time.Hour), 620, 500e6, []string{}, false),
			killmail.Attacker{CharacterID: 11, CorporationID: 110, AllianceID: 1100},
			killmail.Attacker{CharacterID: 12, CorporationID: 110}),
		feedKM(4, 200, day.Add(3*time.Hour+time.Minute), 999, 5e6, []string{}, false), // unknown type
		feedKM(5, 100, day.Add(2*time.Hour), 587, 9e9, []string{}, true),              // NPC
		feedKM(6, 100, day.Add(2*time.Hour), 587, 9e9, []string{"padding"}, false),    // padding
		feedKM(7, 31000005, day.Add(2*time.Hour), 587, 9e9, []string{}, false),        // wormhole
		feedKM(8, 100, day.Add(-time.Minute), 587, 9e9, []string{}, false),            // yesterday
	}); err != nil {
		t.Fatal(err)
	}
}

func TestKillDayStats(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	day := time.Now().UTC().Truncate(24 * time.Hour).Add(-24 * time.Hour)
	seedFeed(t, s, day)
	st, err := s.KillDayStats(ctx, day, 5, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.Kills != 4 || st.Ganks != 1 || st.ISK != 535e6 {
		t.Fatalf("totals = %d kills, %d ganks, %v isk", st.Kills, st.Ganks, st.ISK)
	}
	if st.Hours[1] != (HourStat{Kills: 2, ISK: 30e6}) || st.Hours[3] != (HourStat{Kills: 2, ISK: 505e6}) || st.Hours[2] != (HourStat{}) {
		t.Fatalf("hours = %+v", st.Hours)
	}
	want := []GroupCount{{Name: "Frigate", Kills: 2}, {Name: "", Kills: 1}, {Name: "Cruiser", Kills: 1}}
	if len(st.Groups) != 3 {
		t.Fatalf("groups = %+v", st.Groups)
	}
	for i, g := range want {
		if st.Groups[i] != g {
			t.Fatalf("groups = %+v, want %+v", st.Groups, want)
		}
	}
	top, err := s.KillDayStats(ctx, day, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(top.Groups) != 1 || top.Groups[0].Name != "Frigate" {
		t.Fatalf("top 1 groups = %+v", top.Groups)
	}
}

func TestFeedKillsNewestFirstAndBiggest(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	day := time.Now().UTC().Truncate(24 * time.Hour).Add(-24 * time.Hour)
	seedFeed(t, s, day)
	got, err := s.FeedKills(ctx, day, 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].ID != 4 || got[1].ID != 3 || got[2].ID != 2 {
		t.Fatalf("kills = %+v", got)
	}
	if got[2].Victim.ShipTypeID != 587 || got[2].TotalValue != 20e6 || len(got[2].Labels) != 1 {
		t.Fatalf("kill 2 = %+v", got[2])
	}
	big, err := s.BiggestKill(ctx, day, nil)
	if err != nil {
		t.Fatal(err)
	}
	if big == nil || big.ID != 3 || len(big.Attackers) != 2 {
		t.Fatalf("biggest = %+v", big)
	}
	if got[1].ID != 3 || len(got[1].Attackers) != 2 || len(got[0].Attackers) != 0 {
		t.Fatalf("attackers: kill 3 = %+v, kill 4 = %+v", got[1].Attackers, got[0].Attackers)
	}
	none, err := s.BiggestKill(ctx, day.Add(48*time.Hour), nil)
	if err != nil || none != nil {
		t.Fatalf("biggest of empty = %+v, %v", none, err)
	}
}

func TestFeedRecent(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	day := time.Now().UTC().Truncate(24 * time.Hour).Add(-24 * time.Hour)
	seedFeed(t, s, day)
	got, err := s.FeedRecent(ctx, day.Add(90*time.Minute), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].ID != 2 || !got[0].Ganked || got[0].Value != 20e6 || got[0].Group != "Frigate" ||
		got[1].ID != 3 || got[1].Group != "Cruiser" || got[2].ID != 4 || got[2].Group != "" {
		t.Fatalf("recent = %+v", got)
	}
	if !got[0].Time.Equal(day.Add(90 * time.Minute)) {
		t.Fatalf("time = %v", got[0].Time)
	}
}

func TestFeedSystemsFilter(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	day := time.Now().UTC().Truncate(24 * time.Hour).Add(-24 * time.Hour)
	seedFeed(t, s, day)
	systems := []int32{100}

	st, err := s.KillDayStats(ctx, day, 5, systems)
	if err != nil {
		t.Fatal(err)
	}
	if st.Kills != 2 || st.Ganks != 1 || st.ISK != 30e6 || st.Hours[3] != (HourStat{}) {
		t.Fatalf("stats = %+v", st)
	}
	if len(st.Groups) != 1 || st.Groups[0] != (GroupCount{Name: "Frigate", Kills: 2}) {
		t.Fatalf("groups = %+v", st.Groups)
	}

	kms, err := s.FeedKills(ctx, day, 10, systems)
	if err != nil {
		t.Fatal(err)
	}
	if len(kms) != 2 || kms[0].ID != 2 || kms[1].ID != 1 {
		t.Fatalf("kills = %+v", kms)
	}

	big, err := s.BiggestKill(ctx, day, systems)
	if err != nil {
		t.Fatal(err)
	}
	if big == nil || big.ID != 2 {
		t.Fatalf("biggest = %+v", big)
	}
	if none, err := s.BiggestKill(ctx, day, []int32{300}); err != nil || none != nil {
		t.Fatalf("biggest in a quiet system = %+v, %v", none, err)
	}

	recent, err := s.FeedRecent(ctx, day, systems)
	if err != nil {
		t.Fatal(err)
	}
	if len(recent) != 2 || recent[0].ID != 1 || recent[1].ID != 2 {
		t.Fatalf("recent = %+v", recent)
	}
}
