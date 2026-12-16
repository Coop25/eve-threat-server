package store

import (
	"context"
	"fmt"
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

func TestKnownName(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	if err := s.SaveCharacters(ctx, []Character{{ID: 7, Name: "Alt Pilot", AffiliationCheckedAt: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveEntityNames(ctx, map[int64]string{500: "Corp", 600: "Alliance"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		kind string
		id   int64
		name string
		ok   bool
	}{
		{"character", 7, "Alt Pilot", true},
		{"corporation", 500, "Corp", true},
		{"alliance", 600, "Alliance", true},
		{"character", 8, "", false},
		{"corporation", 7, "", false}, // a character id is not a corporation
		{"alliance", 501, "", false},
	} {
		name, ok, err := s.KnownName(ctx, c.kind, c.id)
		if err != nil || name != c.name || ok != c.ok {
			t.Errorf("KnownName(%s, %d) = %q, %v, %v; want %q, %v", c.kind, c.id, name, ok, err, c.name, c.ok)
		}
	}
}

func TestStaleCharactersAndSaveAffiliations(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 3, 9, 12, 0, 0, 0, time.UTC)
	if err := s.SaveCharacters(ctx, []Character{
		{ID: 1, Name: "Oldest", CorporationID: 10, AffiliationCheckedAt: now.Add(-72 * time.Hour)},
		{ID: 2, Name: "Old", CorporationID: 10, AffiliationCheckedAt: now.Add(-48 * time.Hour)},
		{ID: 3, Name: "Fresh", CorporationID: 10, AffiliationCheckedAt: now.Add(-time.Hour)},
		{ID: 4, Name: "Older", CorporationID: 10, AffiliationCheckedAt: now.Add(-60 * time.Hour)},
	}); err != nil {
		t.Fatal(err)
	}
	ids := func(before time.Time, limit int) string {
		t.Helper()
		cs, err := s.OldestCharacters(ctx, before, limit)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]int64, len(cs))
		for i, c := range cs {
			out[i] = c.ID
		}
		return fmt.Sprint(out)
	}
	if got := ids(now.Add(-24*time.Hour), 2); got != "[1 4]" {
		t.Fatalf("stale = %v, want the two oldest [1 4]", got)
	}
	if cs, _ := s.OldestCharacters(ctx, now, 1); len(cs) != 1 || !cs[0].CheckedAt.Equal(now.Add(-72*time.Hour)) {
		t.Fatalf("oldest = %+v, want 1 checked 72h ago", cs)
	}
	// ESI answered for 1 only; 4 is still marked checked. 3 was checked
	// after this wave (say by a killmail) and keeps its newer data.
	if err := s.SaveAffiliations(ctx, []int64{1, 4, 3}, []AffiliationUpdate{
		{ID: 1, CorporationID: 20, AllianceID: 200},
		{ID: 3, CorporationID: 30},
	}, now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct {
		id         int64
		corp, ally int64
		at         time.Time
	}{
		{1, 20, 200, now.Add(-2 * time.Hour)},
		{4, 10, 0, now.Add(-2 * time.Hour)},
		{3, 10, 0, now.Add(-time.Hour)},
	} {
		c, _, err := s.CharacterByID(ctx, want.id)
		if err != nil {
			t.Fatal(err)
		}
		if c.CorporationID != want.corp || c.AllianceID != want.ally || !c.AffiliationCheckedAt.Equal(want.at) {
			t.Fatalf("character %d = %+v, want corp %d alliance %d at %v", want.id, c, want.corp, want.ally, want.at)
		}
	}
	if got := ids(now.Add(-24*time.Hour), 10); got != "[2]" {
		t.Fatalf("stale after save = %v, want [2]", got)
	}
}

func TestAddCharactersKeepsCachedOnes(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	old := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	fresh := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	if err := s.SaveCharacters(ctx, []Character{{ID: 1, Name: "Known", CorporationID: 10, AffiliationCheckedAt: fresh}}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddCharacters(ctx, []Character{
		{ID: 1, Name: "Known Renamed", CorporationID: 99, AffiliationCheckedAt: old},
		{ID: 2, Name: "New One", CorporationID: 20, AllianceID: 200, AffiliationCheckedAt: old},
	}); err != nil {
		t.Fatal(err)
	}
	c1, ok, err := s.CharacterByID(ctx, 1)
	if err != nil || !ok || c1.Name != "Known" || c1.CorporationID != 10 {
		t.Fatalf("cached character changed: %+v %v %v", c1, ok, err)
	}
	c2, ok, err := s.CharacterByID(ctx, 2)
	if err != nil || !ok || c2.Name != "New One" || c2.CorporationID != 20 || c2.AllianceID != 200 || !c2.AffiliationCheckedAt.Equal(old) {
		t.Fatalf("new character = %+v %v %v", c2, ok, err)
	}
	got, err := s.CachedCharacters(ctx, []string{"new one"})
	if err != nil || got["new one"].ID != 2 {
		t.Fatalf("by name = %+v %v", got, err)
	}
	if err := s.AddCharacters(ctx, nil); err != nil {
		t.Fatal(err)
	}
}
