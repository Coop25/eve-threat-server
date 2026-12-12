package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
)

func testKM(id int64, at time.Time, src killmail.LabelSource, labels []string, atts ...killmail.Attacker) killmail.Killmail {
	return killmail.Killmail{
		ID: id, Hash: "h", Time: at, SystemID: 30000142,
		Victim:        killmail.Victim{CharacterID: 9, CorporationID: 90, AllianceID: 900, ShipTypeID: 587},
		AttackerCount: len(atts) + 1, Labels: labels, TotalValue: 12.5,
		LabelSource: src, Attackers: atts,
	}
}

func countAttackers(t *testing.T, s *Store, id int64) int {
	t.Helper()
	var n int
	if err := s.Pool().QueryRow(context.Background(), `SELECT count(*) FROM killmail_attackers WHERE killmail_id=$1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestUpsertInsertsAndQueries(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	km := testKM(1, now, killmail.SourceLive, []string{"ganked"},
		killmail.Attacker{CharacterID: 11, CorporationID: 110, ShipTypeID: 622, FinalBlow: true},
		killmail.Attacker{CharacterID: 12, CorporationID: 110, ShipTypeID: 623})
	changed, err := s.UpsertKillmails(ctx, []killmail.Killmail{km})
	if err != nil || !slices.Equal(changed, []int64{1}) {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	got, err := s.AttackerKillsSince(ctx, []int64{11}, now.Add(-time.Hour))
	if err != nil || len(got) != 1 {
		t.Fatalf("got=%v err=%v", got, err)
	}
	if got[0].ShipTypeID != 622 || got[0].CharacterID != 11 || !slices.Equal(got[0].Killmail.Labels, []string{"ganked"}) ||
		got[0].Killmail.Victim.ShipTypeID != 587 || got[0].Killmail.LabelSource != killmail.SourceLive {
		t.Fatalf("unexpected %+v", got[0])
	}
}

func TestUpsertArchiveDoesNotDowngradeLive(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{testKM(1, now, killmail.SourceLive, []string{"ganked"},
		killmail.Attacker{CharacterID: 11})}); err != nil {
		t.Fatal(err)
	}
	changed, err := s.UpsertKillmails(ctx, []killmail.Killmail{testKM(1, now, killmail.SourceArchive, []string{},
		killmail.Attacker{CharacterID: 12})})
	if err != nil || len(changed) != 0 {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	got, _ := s.AttackerKillsSince(ctx, []int64{11}, now.Add(-time.Hour))
	if len(got) != 1 || !slices.Equal(got[0].Killmail.Labels, []string{"ganked"}) {
		t.Fatalf("got %+v", got)
	}
	if other, _ := s.AttackerKillsSince(ctx, []int64{12}, now.Add(-time.Hour)); len(other) != 0 {
		t.Fatal("skipped upsert replaced attackers")
	}
}

func TestUpsertEnrichedUpgradesArchive(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	a := killmail.Attacker{CharacterID: 11}
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{testKM(1, now, killmail.SourceArchive, nil, a)}); err != nil {
		t.Fatal(err)
	}
	changed, err := s.UpsertKillmails(ctx, []killmail.Killmail{testKM(1, now, killmail.SourceEnriched, []string{"camp"}, a)})
	if err != nil || !slices.Equal(changed, []int64{1}) {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	got, _ := s.AttackerKillsSince(ctx, []int64{11}, now.Add(-time.Hour))
	if len(got) != 1 || !slices.Equal(got[0].Killmail.Labels, []string{"camp"}) || got[0].Killmail.LabelSource != killmail.SourceEnriched {
		t.Fatalf("got %+v", got)
	}
}

func TestUpsertReplacesAttackers(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{testKM(1, now, killmail.SourceLive, nil,
		killmail.Attacker{CharacterID: 11}, killmail.Attacker{CharacterID: 12})}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{testKM(1, now, killmail.SourceLive, nil,
		killmail.Attacker{CharacterID: 13})}); err != nil {
		t.Fatal(err)
	}
	if n := countAttackers(t, s, 1); n != 1 {
		t.Fatalf("attackers=%d", n)
	}
	if got, _ := s.AttackerKillsSince(ctx, []int64{11, 12}, now.Add(-time.Hour)); len(got) != 0 {
		t.Fatalf("old attackers remain: %+v", got)
	}
}

func TestDeleteKillsBefore(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	a := killmail.Attacker{CharacterID: 11}
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		testKM(1, now.Add(-48*time.Hour), killmail.SourceLive, nil, a),
		testKM(2, now, killmail.SourceLive, nil, a)}); err != nil {
		t.Fatal(err)
	}
	n, err := s.DeleteKillsBefore(ctx, now.Add(-24*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if countAttackers(t, s, 1) != 0 || countAttackers(t, s, 2) != 1 {
		t.Fatal("attacker rows not cascaded correctly")
	}
}

func TestEntityKillsSince(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{testKM(1, now, killmail.SourceLive, nil,
		killmail.Attacker{CharacterID: 11, CorporationID: 110, AllianceID: 1100},
		killmail.Attacker{CharacterID: 12, CorporationID: 110, AllianceID: 1100})}); err != nil {
		t.Fatal(err)
	}
	got, err := s.EntityKillsSince(ctx, []int64{110}, nil, now.Add(-time.Hour))
	if err != nil || len(got) != 1 || got[0].CorporationID != 110 || got[0].Killmail.ID != 1 {
		t.Fatalf("corp got=%+v err=%v", got, err)
	}
	got, err = s.EntityKillsSince(ctx, nil, []int64{1100}, now.Add(-time.Hour))
	if err != nil || len(got) != 1 || got[0].AllianceID != 1100 {
		t.Fatalf("alliance got=%+v err=%v", got, err)
	}
}
