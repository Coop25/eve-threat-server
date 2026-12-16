package esi

import (
	"context"
	"errors"
	"testing"
	"time"
)

// clockClient is a client on a fake clock whose Sleep advances it and records
// how long it slept.
func clockClient(f *fakeESI) (*Client, *[]time.Duration, *time.Time) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	var slept []time.Duration
	c := NewClient(f.srv.URL, testUA, nil)
	c.Now = func() time.Time { return now }
	c.Sleep = func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		now = now.Add(d)
		return nil
	}
	return c, &slept, &now
}

func TestTooManyRequestsPausesForRetryAfter(t *testing.T) {
	f := newFakeESI(t)
	f.status = 429
	f.header = map[string]string{"Retry-After": "7"}
	c, slept, _ := clockClient(f)
	if _, err := c.Names(context.Background(), []int64{1}); err == nil {
		t.Fatal("want an error for 429")
	}
	if !c.Paused() {
		t.Fatal("not paused after 429")
	}
	f.status, f.header = 0, nil
	if _, err := c.Names(context.Background(), []int64{1}); err != nil {
		t.Fatal(err)
	}
	if len(*slept) != 1 || (*slept)[0] != 7*time.Second {
		t.Fatalf("slept %v, want [7s]", *slept)
	}
	if c.Paused() {
		t.Fatal("still paused")
	}
}

func TestErrorLimitedPausesUntilReset(t *testing.T) {
	f := newFakeESI(t)
	f.status = 420
	f.header = map[string]string{"X-ESI-Error-Limit-Remain": "0", "X-ESI-Error-Limit-Reset": "20"}
	c, _, now := clockClient(f)
	_, _ = c.Names(context.Background(), []int64{1})
	if !c.Paused() {
		t.Fatal("not paused after 420")
	}
	*now = now.Add(21 * time.Second)
	if c.Paused() {
		t.Fatal("paused past the reset")
	}
}

func TestTooManyRequestsWithoutHeadersPausesAMinute(t *testing.T) {
	f := newFakeESI(t)
	f.status = 429
	c, _, now := clockClient(f)
	_, _ = c.Names(context.Background(), []int64{1})
	*now = now.Add(59 * time.Second)
	if !c.Paused() {
		t.Fatal("want a pause of a minute")
	}
	*now = now.Add(2 * time.Second)
	if c.Paused() {
		t.Fatal("paused past a minute")
	}
}

func TestNearlyEmptyBucketPauses(t *testing.T) {
	f := newFakeESI(t)
	f.header = map[string]string{"X-Ratelimit-Limit": "150/15m", "X-Ratelimit-Remaining": "12", "X-Ratelimit-Group": "names"}
	c, _, _ := clockClient(f)
	if _, err := c.Names(context.Background(), []int64{1}); err != nil {
		t.Fatal(err)
	}
	if !c.Paused() {
		t.Fatal("12 of 150 tokens left should pause")
	}
	f2 := newFakeESI(t)
	f2.header = map[string]string{"X-Ratelimit-Limit": "150/15m", "X-Ratelimit-Remaining": "100"}
	c2, _, _ := clockClient(f2)
	if _, err := c2.Names(context.Background(), []int64{1}); err != nil {
		t.Fatal(err)
	}
	if c2.Paused() {
		t.Fatal("100 of 150 tokens left should not pause")
	}
}

func TestResolveIDsSplitsAroundInvalidIDs(t *testing.T) {
	f := newFakeESI(t)
	f.ents = map[int64]string{1: "One", 2: "Two", 3: "Three", 4: "Four", 6: "Six", 7: "Seven", 8: "Eight"}
	f.cats = map[int64]string{1: "character", 2: "corporation", 3: "alliance"}
	f.invalid = map[int64]bool{5: true}
	c, _, _ := clockClient(f)
	got, invalid, err := c.ResolveIDs(context.Background(), []int64{1, 2, 3, 4, 5, 6, 7, 8})
	if err != nil {
		t.Fatal(err)
	}
	if len(invalid) != 1 || invalid[0] != 5 {
		t.Fatalf("invalid = %v", invalid)
	}
	if len(got) != 7 || got[1] != (NamedID{Name: "One", Category: "character"}) || got[3].Category != "alliance" || got[8].Name != "Eight" {
		t.Fatalf("got %+v", got)
	}
	// 8 -> 4 ok + 4 bad -> 2 bad + 2 ok -> 1 bad + 1 ok: 1+2+2+2 calls.
	if n := f.count("/universe/names/"); n != 7 {
		t.Fatalf("calls = %d, want 7", n)
	}
}

func TestResolveIDsStopsSplittingWhenPaused(t *testing.T) {
	f := newFakeESI(t)
	f.invalid = map[int64]bool{5: true}
	f.header = map[string]string{"X-ESI-Error-Limit-Remain": "3", "X-ESI-Error-Limit-Reset": "30"}
	c, _, _ := clockClient(f)
	_, _, err := c.ResolveIDs(context.Background(), []int64{4, 5})
	if !errors.Is(err, ErrPaused) {
		t.Fatalf("err = %v, want ErrPaused", err)
	}
	if n := f.count("/universe/names/"); n != 1 {
		t.Fatalf("calls = %d, want 1", n)
	}
}

func TestResolveIDsRefusesWhilePaused(t *testing.T) {
	f := newFakeESI(t)
	f.status = 429
	c, _, _ := clockClient(f)
	_, _ = c.Names(context.Background(), []int64{1})
	f.status = 0
	if _, _, err := c.ResolveIDs(context.Background(), []int64{1}); !errors.Is(err, ErrPaused) {
		t.Fatalf("err = %v, want ErrPaused", err)
	}
	if n := f.count("/universe/names/"); n != 1 {
		t.Fatalf("calls = %d, want 1 (no call while paused)", n)
	}
}

func TestStatsCountRequestsAndBudget(t *testing.T) {
	f := newFakeESI(t)
	f.header = map[string]string{"X-ESI-Error-Limit-Remain": "97", "X-ESI-Error-Limit-Reset": "41"}
	c, _, now := clockClient(f)
	if s := c.Stats(); s.OK != 0 || s.BudgetKnown {
		t.Fatalf("fresh stats = %+v", s)
	}
	_, _ = c.Names(context.Background(), []int64{1})
	f.status = 404
	_, _ = c.Names(context.Background(), []int64{1})
	f.status = 502
	_, _ = c.Names(context.Background(), []int64{1})
	s := c.Stats()
	if s.OK != 1 || s.ClientErrors != 1 || s.ServerErrors != 1 || s.NoResponse != 0 {
		t.Fatalf("stats = %+v", s)
	}
	if !s.BudgetKnown || s.BudgetRemain != 97 || !s.BudgetResets.Equal(now.Add(41*time.Second)) || s.Paused {
		t.Fatalf("budget = %+v", s)
	}
	*now = now.Add(time.Minute)
	if s := c.Stats(); s.BudgetKnown {
		t.Fatalf("budget from a finished window still shown: %+v", s)
	}
}

func TestStatsCountNoResponse(t *testing.T) {
	c := NewClient("http://127.0.0.1:1", testUA, nil)
	_, _ = c.Names(context.Background(), []int64{1})
	if s := c.Stats(); s.NoResponse != 1 {
		t.Fatalf("stats = %+v", s)
	}
}
