package store

import (
	"context"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
)

func mapKM(id int64, system int32, at time.Time, labels []string, npc bool) killmail.Killmail {
	km := testKM(id, at, killmail.SourceLive, labels)
	km.SystemID = system
	km.NPC = npc
	return km
}

func TestMapHeatCountsAndExcludes(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	since := now.Add(-time.Hour)
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		mapKM(1, 100, now.Add(-time.Minute), []string{}, false),
		mapKM(2, 100, now.Add(-2*time.Minute), []string{}, false),
		mapKM(3, 100, now.Add(-3*time.Minute), []string{"ganked"}, false),
		mapKM(4, 100, now.Add(-4*time.Minute), []string{}, true),
		mapKM(5, 100, now.Add(-5*time.Minute), []string{"padding"}, false),
		mapKM(6, 200, now.Add(-2*time.Hour), []string{}, false),
	}); err != nil {
		t.Fatal(err)
	}
	heat, err := s.MapHeat(ctx, since)
	if err != nil {
		t.Fatal(err)
	}
	if len(heat) != 1 || heat[0] != (SystemHeat{SystemID: 100, Kills: 3, Ganks: 1}) {
		t.Fatalf("heat = %+v", heat)
	}
}

func TestMapRecentListsCountingKills(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		mapKM(1, 100, now.Add(-time.Minute), []string{}, false),
		mapKM(2, 200, now.Add(-2*time.Minute), []string{"ganked"}, false),
		mapKM(3, 100, now.Add(-3*time.Minute), []string{}, true),
		mapKM(4, 100, now.Add(-4*time.Minute), []string{"padding"}, false),
		mapKM(5, 100, now.Add(-2*time.Hour), []string{}, false),
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.MapRecent(ctx, now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != 2 || !got[0].Ganked || !got[0].Time.Equal(now.Add(-2*time.Minute)) || got[1].ID != 1 || got[1].SystemID != 100 || got[1].Ganked {
		t.Fatalf("got %+v", got)
	}
}

func TestSystemKillsNewestFirst(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		mapKM(1, 100, now.Add(-3*time.Minute), []string{"ganked"}, false),
		mapKM(2, 100, now.Add(-1*time.Minute), []string{}, false),
		mapKM(3, 100, now.Add(-2*time.Minute), []string{}, true),
		mapKM(4, 100, now.Add(-4*time.Minute), []string{}, false),
		mapKM(5, 200, now.Add(-1*time.Minute), []string{}, false),
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.SystemKills(ctx, 100, now.Add(-time.Hour), now.Add(time.Minute), KillFilter{}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != 2 || got[1].ID != 1 {
		t.Fatalf("got %+v", got)
	}
	if got[1].Victim.ShipTypeID != 587 || got[1].TotalValue != 12.5 || got[1].AttackerCount != 1 || got[1].Labels[0] != "ganked" {
		t.Fatalf("fields %+v", got[1])
	}
	if got[0].Labels == nil || len(got[0].Labels) != 0 {
		t.Fatalf("labels = %#v, want empty non-nil", got[0].Labels)
	}
}

func TestCharacterNames(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	if err := s.SaveCharacters(ctx, []Character{{ID: 7, Name: "Seven", AffiliationCheckedAt: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	m, err := s.CharacterNames(ctx, []int64{7, 8})
	if err != nil || len(m) != 1 || m[7] != "Seven" {
		t.Fatalf("m=%v err=%v", m, err)
	}
}

func TestMapHistoryBuckets(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	until := from.Add(48 * time.Hour)
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		mapKM(1, 100, from, []string{}, false),                                           // first instant: in
		mapKM(2, 100, from.Add(30*time.Minute), []string{"ganked"}, false),               // same hour
		mapKM(3, 200, from.Add(25*time.Hour+5*time.Minute), []string{}, false),           // day 2, hour 25
		mapKM(4, 100, from.Add(26*time.Hour), []string{}, true),                          // NPC: out
		mapKM(5, 100, until, []string{}, false),                                          // until: out
		mapKM(6, 100, from.Add(-time.Second), []string{}, false),                         // before: out
		mapKM(7, 100, from.Add(47*time.Hour+59*time.Minute), []string{"padding"}, false), // padding: out
	}); err != nil {
		t.Fatal(err)
	}
	hourly, err := s.MapHistory(ctx, from, until, true, KillFilter{})
	if err != nil {
		t.Fatal(err)
	}
	want := []HistoryBucket{
		{Start: from, SystemID: 100, Kills: 2, Ganks: 1},
		{Start: from.Add(25 * time.Hour), SystemID: 200, Kills: 1},
	}
	if len(hourly) != len(want) {
		t.Fatalf("hourly = %+v", hourly)
	}
	for i := range want {
		if !hourly[i].Start.Equal(want[i].Start) || hourly[i].SystemID != want[i].SystemID || hourly[i].Kills != want[i].Kills || hourly[i].Ganks != want[i].Ganks {
			t.Fatalf("hourly[%d] = %+v, want %+v", i, hourly[i], want[i])
		}
	}
	daily, err := s.MapHistory(ctx, from, until, false, KillFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(daily) != 2 || !daily[1].Start.Equal(from.Add(24*time.Hour)) || daily[0].Kills != 2 {
		t.Fatalf("daily = %+v", daily)
	}
}

func TestSystemKillsUntil(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		mapKM(1, 100, now.Add(-time.Minute), []string{}, false),
		mapKM(2, 100, now.Add(-3*time.Hour), []string{}, false),
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.SystemKills(ctx, 100, now.Add(-4*time.Hour), now.Add(-time.Hour), KillFilter{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != 2 {
		t.Fatalf("got %+v", got)
	}
}
