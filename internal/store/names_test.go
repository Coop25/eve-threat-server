package store

import (
	"context"
	"testing"
	"time"
)

func TestCharacterCacheRoundTrip(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	at := time.Date(2026, 3, 9, 12, 0, 0, 0, time.UTC)
	if err := s.SaveCharacters(ctx, []Character{
		{ID: 1, Name: "Alice Pilot", CorporationID: 10, AllianceID: 100, AffiliationCheckedAt: at},
		{ID: 2, Name: "Bob", CorporationID: 11, AffiliationCheckedAt: at},
	}); err != nil {
		t.Fatal(err)
	}
	// upsert changes affiliation
	if err := s.SaveCharacters(ctx, []Character{{ID: 2, Name: "Bob", CorporationID: 12, AllianceID: 101, AffiliationCheckedAt: at}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.CachedCharacters(ctx, []string{"alice pilot", "bob", "nobody"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["alice pilot"].Name != "Alice Pilot" || got["alice pilot"].AllianceID != 100 {
		t.Fatalf("alice: %+v", got)
	}
	if b := got["bob"]; b.CorporationID != 12 || b.AllianceID != 101 || !b.AffiliationCheckedAt.Equal(at) {
		t.Fatalf("bob: %+v", b)
	}
}

func TestEntityNamesRoundTrip(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	if err := s.SaveEntityNames(ctx, map[int64]string{10: "Corp A", 100: "Alliance A"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveEntityNames(ctx, map[int64]string{10: "Corp A2"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.EntityNames(ctx, []int64{10, 100, 999})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[10] != "Corp A2" || got[100] != "Alliance A" {
		t.Fatalf("got %v", got)
	}
}

func TestCharacterByID(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	at := time.Date(2026, 3, 9, 12, 0, 0, 0, time.UTC)
	if err := s.SaveCharacters(ctx, []Character{{ID: 7, Name: "Alice Pilot", CorporationID: 10, AllianceID: 100, AffiliationCheckedAt: at}}); err != nil {
		t.Fatal(err)
	}
	c, ok, err := s.CharacterByID(ctx, 7)
	if err != nil || !ok || c.Name != "Alice Pilot" || c.CorporationID != 10 || c.AllianceID != 100 || !c.AffiliationCheckedAt.Equal(at) {
		t.Fatalf("CharacterByID(7) = %+v, %v, %v", c, ok, err)
	}
	if _, ok, err := s.CharacterByID(ctx, 8); ok || err != nil {
		t.Fatalf("CharacterByID(8) = %v, %v, want not found", ok, err)
	}
}
