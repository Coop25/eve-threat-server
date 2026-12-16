package esi

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/store"
)

var feedKillTime = time.Date(2026, 12, 16, 11, 59, 0, 0, time.UTC)

func feedKill() killmail.Killmail {
	return killmail.Killmail{
		ID: 1, Time: feedKillTime,
		Victim: killmail.Victim{CharacterID: 1, CorporationID: 10},
		Attackers: []killmail.Attacker{
			{CharacterID: 2, CorporationID: 20, AllianceID: 30},
			{CharacterID: 3, CorporationID: 20, AllianceID: 30},
		},
	}
}

func newFeedNames(t *testing.T, f *fakeESI) (*FeedNames, *store.Store, *Client) {
	st := store.NewTestStore(t)
	c, _, now := clockClient(f)
	fn := NewFeedNames(c, st)
	fn.Now = func() time.Time { return *now }
	return fn, st, c
}

func TestFeedNamesResolvesOnlyMisses(t *testing.T) {
	f := newFakeESI(t)
	f.ents = map[int64]string{2: "Atk Two", 3: "Atk Three", 20: "Corp Twenty", 30: "Alliance Thirty"}
	f.cats = map[int64]string{2: "character", 3: "character", 20: "corporation", 30: "alliance"}
	fn, st, _ := newFeedNames(t, f)
	ctx := context.Background()
	if err := st.SaveCharacters(ctx, []store.Character{{ID: 1, Name: "Victim", CorporationID: 10}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveEntityNames(ctx, map[int64]string{10: "Corp Ten"}); err != nil {
		t.Fatal(err)
	}
	fn.Fill(ctx, []killmail.Killmail{feedKill()})
	asked := slices.Clone(f.namesAsked)
	slices.Sort(asked)
	if !slices.Equal(asked, []int64{2, 3, 20, 30}) {
		t.Fatalf("asked ESI for %v", asked)
	}
	c, ok, err := st.CharacterByID(ctx, 2)
	if err != nil || !ok || c.Name != "Atk Two" || c.CorporationID != 20 || c.AllianceID != 30 || !c.AffiliationCheckedAt.Equal(feedKillTime) {
		t.Fatalf("attacker = %+v %v %v", c, ok, err)
	}
	ents, err := st.EntityNames(ctx, []int64{20, 30})
	if err != nil || ents[20] != "Corp Twenty" || ents[30] != "Alliance Thirty" {
		t.Fatalf("entities = %v %v", ents, err)
	}
	counts, err := st.CacheCounts(ctx)
	if err != nil || counts.Corporations != 1 || counts.Alliances != 1 || counts.Unclassified != 1 {
		// 10 was saved earlier without a kind; 20 and 30 come with theirs.
		t.Fatalf("counts = %+v %v", counts, err)
	}
	s := fn.Status()
	if s.Lookups != 1 || s.Saved != 4 || s.Failures != 0 || s.LastLookup.IsZero() {
		t.Fatalf("status = %+v", s)
	}
	// Everything is cached now: no second call.
	fn.Fill(ctx, []killmail.Killmail{feedKill()})
	if n := f.count("/universe/names/"); n != 1 {
		t.Fatalf("calls = %d", n)
	}
}

func TestFeedNamesSkipsInvalidIDsForADay(t *testing.T) {
	f := newFakeESI(t)
	f.ents = map[int64]string{1: "Victim", 10: "Corp", 20: "C20", 30: "A30", 3: "Three"}
	f.cats = map[int64]string{1: "character", 3: "character", 10: "corporation", 20: "corporation", 30: "alliance"}
	f.invalid = map[int64]bool{2: true}
	fn, st, _ := newFeedNames(t, f)
	ctx := context.Background()
	fn.Fill(ctx, []killmail.Killmail{feedKill()})
	if s := fn.Status(); s.Invalid != 1 || s.BadIDs != 1 {
		t.Fatalf("status = %+v", fn.Status())
	}
	if _, ok, _ := st.CharacterByID(ctx, 3); !ok {
		t.Fatal("valid IDs in the same batch were not saved")
	}
	before := f.count("/universe/names/")
	fn.Fill(ctx, []killmail.Killmail{feedKill()})
	if n := f.count("/universe/names/"); n != before {
		t.Fatalf("asked again for a known-bad ID: %d calls, was %d", n, before)
	}
	// A day later the ID is tried again.
	now := fn.Now()
	fn.Now = func() time.Time { return now.Add(25 * time.Hour) }
	fn.Fill(ctx, []killmail.Killmail{feedKill()})
	if n := f.count("/universe/names/"); n == before {
		t.Fatal("bad ID never retried")
	}
}

func TestFeedNamesSkipsWhileESIIsLimiting(t *testing.T) {
	f := newFakeESI(t)
	f.status = 429
	fn, _, c := newFeedNames(t, f)
	_, _ = c.Names(context.Background(), []int64{99}) // puts the client in a pause
	f.status = 0
	fn.Fill(context.Background(), []killmail.Killmail{feedKill()})
	if n := f.count("/universe/names/"); n != 1 {
		t.Fatalf("calls = %d, want only the one that paused", n)
	}
	if s := fn.Status(); s.Skipped != 1 || s.Lookups != 0 {
		t.Fatalf("status = %+v", s)
	}
}

func TestFeedNamesLeavesALowErrorBudgetToScans(t *testing.T) {
	f := newFakeESI(t)
	f.header = map[string]string{"X-ESI-Error-Limit-Remain": "40", "X-ESI-Error-Limit-Reset": "30"}
	fn, _, c := newFeedNames(t, f)
	if _, err := c.Names(context.Background(), []int64{99}); err != nil {
		t.Fatal(err)
	}
	fn.Fill(context.Background(), []killmail.Killmail{feedKill()})
	if n := f.count("/universe/names/"); n != 1 {
		t.Fatalf("calls = %d, want none from Fill", n)
	}
	if s := fn.Status(); s.Skipped != 1 {
		t.Fatalf("status = %+v", s)
	}
}

func TestFeedNamesRecordsFailures(t *testing.T) {
	f := newFakeESI(t)
	f.status = 502
	fn, _, _ := newFeedNames(t, f)
	fn.Fill(context.Background(), []killmail.Killmail{feedKill()})
	if s := fn.Status(); s.Failures != 1 || s.LastError == "" {
		t.Fatalf("status = %+v", s)
	}
}

func TestFeedNamesNothingToDo(t *testing.T) {
	f := newFakeESI(t)
	fn, _, _ := newFeedNames(t, f)
	fn.Fill(context.Background(), []killmail.Killmail{{ID: 9, Time: feedKillTime}})
	if f.total() != 0 {
		t.Fatal("called ESI with nothing to look up")
	}
}
