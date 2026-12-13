package store

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func standingStore(t *testing.T, users ...string) (*Store, context.Context) {
	t.Helper()
	s := NewTestStore(t)
	ctx := context.Background()
	for _, u := range users {
		if _, err := s.AddUser(ctx, u, true, false); err != nil {
			t.Fatal(err)
		}
	}
	return s, ctx
}

func TestStandingsRoundTrip(t *testing.T) {
	s, ctx := standingStore(t, "111111111111111111", "222222222222222222")
	if _, err := s.PutStanding(ctx, StandingEntry{Kind: "alliance", EntityID: 99, Name: "Friends", Standing: "blue", AddedBy: "111111111111111111"}); err != nil {
		t.Fatal(err)
	}
	e, err := s.PutStanding(ctx, StandingEntry{OwnerUserID: "111111111111111111", Kind: "character", EntityID: 7, Name: "Alt", Standing: "watch", Level: "caution", Note: "  scout  "})
	if err != nil {
		t.Fatal(err)
	}
	if e.Note != "scout" || e.CreatedAt.IsZero() {
		t.Fatalf("put = %+v", e)
	}
	mine, err := s.StandingsFor(ctx, "111111111111111111")
	if err != nil || len(mine) != 2 || mine[0].OwnerUserID != "" || mine[1].Name != "Alt" || mine[1].Level != "caution" {
		t.Fatalf("mine = %+v, %v", mine, err)
	}
	other, err := s.StandingsFor(ctx, "222222222222222222")
	if err != nil || len(other) != 1 || other[0].Name != "Friends" || other[0].AddedBy != "111111111111111111" {
		t.Fatalf("other = %+v, %v", other, err)
	}
	server, err := s.ListStandings(ctx, "")
	if err != nil || len(server) != 1 {
		t.Fatalf("server = %+v, %v", server, err)
	}
}

func TestStandingUpsert(t *testing.T) {
	s, ctx := standingStore(t)
	for _, note := range []string{"one", "two"} {
		if _, err := s.PutStanding(ctx, StandingEntry{Kind: "corporation", EntityID: 5, Name: "Corp", Standing: "watch", Level: "high", Note: note}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.ListStandings(ctx, "")
	if err != nil || len(got) != 1 || got[0].Note != "two" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestStandingValidation(t *testing.T) {
	s, ctx := standingStore(t)
	ok := StandingEntry{Kind: "character", EntityID: 1, Name: "A", Standing: "watch", Level: "high"}
	bad := []func(e *StandingEntry){
		func(e *StandingEntry) { e.Kind = "faction" },
		func(e *StandingEntry) { e.Standing = "red" },
		func(e *StandingEntry) { e.Level = "low" },
		func(e *StandingEntry) { e.EntityID = 0 },
		func(e *StandingEntry) { e.Name = " " },
		func(e *StandingEntry) { e.Note = strings.Repeat("é", MaxStandingNote+1) },
	}
	for i, f := range bad {
		e := ok
		f(&e)
		if _, err := s.PutStanding(ctx, e); !errors.Is(err, ErrInvalidStanding) {
			t.Fatalf("case %d: err = %v, want ErrInvalidStanding", i, err)
		}
	}
	e := ok
	e.Note = strings.Repeat("é", MaxStandingNote)
	if _, err := s.PutStanding(ctx, e); err != nil {
		t.Fatalf("note at the limit: %v", err)
	}
	blue := StandingEntry{Kind: "character", EntityID: 2, Name: "B", Standing: "blue"}
	if got, err := s.PutStanding(ctx, blue); err != nil || got.Level != "" {
		t.Fatalf("blue = %+v, %v (blue has no level)", got, err)
	}
}

func TestStandingRemove(t *testing.T) {
	s, ctx := standingStore(t)
	if _, err := s.PutStanding(ctx, StandingEntry{Kind: "character", EntityID: 1, Name: "A", Standing: "blue"}); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, false} {
		got, err := s.RemoveStanding(ctx, "", "character", 1)
		if err != nil || got != want {
			t.Fatalf("remove %d = %v, %v; want %v", i, got, err, want)
		}
	}
}

func TestStandingsCascadeOnUserRemoval(t *testing.T) {
	s, ctx := standingStore(t, "111111111111111111")
	if _, err := s.PutStanding(ctx, StandingEntry{OwnerUserID: "111111111111111111", Kind: "character", EntityID: 1, Name: "A", Standing: "blue"}); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveUser(ctx, "111111111111111111"); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListStandings(ctx, "111111111111111111")
	if err != nil || len(got) != 0 {
		t.Fatalf("after removal = %+v, %v", got, err)
	}
}

func TestStandingLimit(t *testing.T) {
	s, ctx := standingStore(t, "111111111111111111")
	old := personalLimit
	personalLimit = 2
	t.Cleanup(func() { personalLimit = old })
	put := func(id int64) error {
		_, err := s.PutStanding(ctx, StandingEntry{OwnerUserID: "111111111111111111", Kind: "character", EntityID: id, Name: "A", Standing: "blue"})
		return err
	}
	if err := put(1); err != nil {
		t.Fatal(err)
	}
	if err := put(2); err != nil {
		t.Fatal(err)
	}
	if err := put(3); !errors.Is(err, ErrStandingLimit) {
		t.Fatalf("third = %v, want ErrStandingLimit", err)
	}
	if err := put(2); err != nil {
		t.Fatalf("re-put existing = %v", err)
	}
}

func TestStandingRejectsControlCharacters(t *testing.T) {
	s, ctx := standingStore(t)
	for _, e := range []StandingEntry{
		{Kind: "character", EntityID: 1, Name: "A", Standing: "blue", Note: "bad\x00note"},
		{Kind: "character", EntityID: 1, Name: "A", Standing: "blue", Note: "sep\x1fnote"},
		{Kind: "character", EntityID: 1, Name: "A\x00", Standing: "blue"},
	} {
		if _, err := s.PutStanding(ctx, e); !errors.Is(err, ErrInvalidStanding) {
			t.Fatalf("%q/%q: err = %v, want ErrInvalidStanding", e.Name, e.Note, err)
		}
	}
}
