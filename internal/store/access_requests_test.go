package store

import (
	"context"
	"fmt"
	"testing"
)

func TestAccessRequests(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	const discord, eve = "200000000000000002", "eve:2117654321"

	if err := s.RecordAccessRequest(ctx, DiscordUser{ID: discord, Username: "Old", AvatarURL: "a"}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordAccessRequest(ctx, DiscordUser{ID: eve, Username: "Some Capsuleer", AvatarURL: "p"}); err != nil {
		t.Fatal(err)
	}
	// A second sign-in counts and refreshes the profile.
	if err := s.RecordAccessRequest(ctx, DiscordUser{ID: discord, Username: "New", AvatarURL: "b"}); err != nil {
		t.Fatal(err)
	}
	reqs, err := s.ListAccessRequests(ctx)
	if err != nil || len(reqs) != 2 {
		t.Fatalf("list = %+v, %v", reqs, err)
	}
	if r := reqs[0]; r.UserID != discord || r.Username != "New" || r.AvatarURL != "b" || r.Attempts != 2 ||
		r.LastSeenAt.Before(r.FirstSeenAt) {
		t.Fatalf("newest = %+v, want the Discord user, refreshed, 2 attempts", r)
	}
	if reqs[1].UserID != eve || reqs[1].Attempts != 1 {
		t.Fatalf("second = %+v", reqs[1])
	}

	// Adding the user clears the request and starts the row with its name.
	u, err := s.AddUser(ctx, eve, true, false)
	if err != nil || u.Username != "Some Capsuleer" || u.AvatarURL != "p" {
		t.Fatalf("add = %+v, %v", u, err)
	}
	// Dismissing deletes it; dismissing again is not an error.
	if err := s.DismissAccessRequest(ctx, discord); err != nil {
		t.Fatal(err)
	}
	if err := s.DismissAccessRequest(ctx, discord); err != nil {
		t.Fatal(err)
	}
	if reqs, _ := s.ListAccessRequests(ctx); len(reqs) != 0 {
		t.Fatalf("after add and dismiss = %+v", reqs)
	}
}

func TestAccessRequestsKeepNewest(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	for i := range maxAccessRequests + 5 {
		id := fmt.Sprintf("2%017d", i)
		if err := s.RecordAccessRequest(ctx, DiscordUser{ID: id}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.pool.Exec(ctx, `UPDATE access_requests SET last_seen_at = NOW() + make_interval(secs => $2) WHERE user_id = $1`, id, i); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RecordAccessRequest(ctx, DiscordUser{ID: "300000000000000003"}); err != nil {
		t.Fatal(err)
	}
	reqs, err := s.ListAccessRequests(ctx)
	if err != nil || len(reqs) != maxAccessRequests {
		t.Fatalf("kept %d, %v; want %d", len(reqs), err, maxAccessRequests)
	}
	var n int
	_ = s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM access_requests WHERE user_id = $1`, fmt.Sprintf("2%017d", 0)).Scan(&n)
	if n != 0 {
		t.Fatal("the oldest request must be pruned")
	}
}
