package store

import (
	"context"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/dbschema"
	"github.com/Coop25/eve-threat-server/internal/killmail"
)

func TestSaveEntitiesKeepsKnownKind(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	if err := s.SaveEntities(ctx, []Entity{{ID: 10, Name: "Corp", Kind: "corporation"}, {ID: 20, Name: "Ally", Kind: "alliance"}, {ID: 30, Name: "Who"}}); err != nil {
		t.Fatal(err)
	}
	// A later save without a kind renames but keeps the kind.
	if err := s.SaveEntityNames(ctx, map[int64]string{10: "Corp Renamed"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveEntities(ctx, []Entity{{ID: 30, Name: "Who", Kind: "corporation"}}); err != nil {
		t.Fatal(err)
	}
	names, err := s.EntityNames(ctx, []int64{10})
	if err != nil || names[10] != "Corp Renamed" {
		t.Fatalf("names = %v %v", names, err)
	}
	c, err := s.CacheCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if c != (CacheCounts{Characters: 0, Corporations: 2, Alliances: 1, Unclassified: 0}) {
		t.Fatalf("counts = %+v", c)
	}
}

func TestCacheCountsCharacters(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	if err := s.SaveCharacters(ctx, []Character{{ID: 1, Name: "A"}, {ID: 2, Name: "B"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveEntityNames(ctx, map[int64]string{5: "Unknown kind"}); err != nil {
		t.Fatal(err)
	}
	c, err := s.CacheCounts(ctx)
	if err != nil || c.Characters != 2 || c.Unclassified != 1 {
		t.Fatalf("counts = %+v %v", c, err)
	}
}

func TestKillmailStats(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	empty, err := s.KillmailStats(ctx, time.Now().Add(-24*time.Hour))
	if err != nil || empty.Since != 0 || empty.HasOldest {
		t.Fatalf("empty = %+v %v", empty, err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		testKM(1, now.Add(-time.Hour), killmail.SourceLive, []string{}),
		testKM(2, now.Add(-2*time.Hour), killmail.SourceLive, []string{}),
		testKM(3, now.Add(-72*time.Hour), killmail.SourceLive, []string{}),
	}); err != nil {
		t.Fatal(err)
	}
	st, err := s.KillmailStats(ctx, now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if st.Since != 2 || !st.HasOldest || !st.Oldest.Equal(now.Add(-72*time.Hour)) || st.DBBytes <= 0 {
		t.Fatalf("stats = %+v", st)
	}
	// The total is Postgres's estimate: never negative.
	if st.Estimate < 0 {
		t.Fatalf("estimate = %d", st.Estimate)
	}
}

// The entity-kind migration classifies existing rows from the capsuleer
// cache and from attackers; re-running it is harmless.
func TestEntityKindMigrationClassifies(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	if err := s.SaveCharacters(ctx, []Character{{ID: 1, Name: "A", CorporationID: 10, AllianceID: 20}}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{testKM(1, now, killmail.SourceLive, []string{},
		killmail.Attacker{CharacterID: 2, CorporationID: 30, AllianceID: 40, ShipTypeID: 587})}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveEntityNames(ctx, map[int64]string{10: "C10", 20: "A20", 30: "C30", 40: "A40", 50: "NPC"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := s.Pool().Exec(ctx, dbschema.MustSQL("022_entity_kind.sql")); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.Pool().Query(ctx, `SELECT id, kind FROM entities ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[int64]string{}
	for rows.Next() {
		var id int64
		var kind string
		if err := rows.Scan(&id, &kind); err != nil {
			t.Fatal(err)
		}
		got[id] = kind
	}
	want := map[int64]string{10: "corporation", 20: "alliance", 30: "corporation", 40: "alliance", 50: ""}
	for id, k := range want {
		if got[id] != k {
			t.Fatalf("kinds = %v, want %v", got, want)
		}
	}
}
