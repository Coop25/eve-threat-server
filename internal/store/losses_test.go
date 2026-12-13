package store

import (
	"context"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
)

func TestLossesSince(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	loss := func(id int64, age time.Duration, victim int64) killmail.Killmail {
		k := testKM(id, now.Add(-age), killmail.SourceLive, nil, killmail.Attacker{CharacterID: 5})
		k.Victim.CharacterID = victim
		return k
	}
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		loss(1, time.Hour, 42), loss(2, 3*time.Hour, 42), loss(3, 50*time.Hour, 42), loss(4, time.Hour, 43),
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.LossesSince(ctx, 42, now.Add(-48*time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].KillmailID != 1 || got[1].KillmailID != 2 {
		t.Fatalf("losses = %+v, want kills 1, 2", got)
	}
	if g := got[0]; g.ShipTypeID != 587 || g.SystemID != 30000142 || g.AttackerCount != 2 || g.TotalValue != 12.5 || !g.Time.Equal(now.Add(-time.Hour)) {
		t.Fatalf("loss = %+v", g)
	}
	if got, _ := s.LossesSince(ctx, 42, now.Add(-48*time.Hour), 1); len(got) != 1 {
		t.Fatalf("limit 1 gave %d", len(got))
	}
}

func TestLossesSinceIgnoresZero(t *testing.T) {
	s := NewTestStore(t)
	got, err := s.LossesSince(context.Background(), 0, time.Time{}, 10)
	if got != nil || err != nil {
		t.Fatalf("id 0 = %v, %v", got, err)
	}
}
