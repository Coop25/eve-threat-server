package app

import (
	"context"
	"testing"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/staticdata"
)

// cacheNames knows a name once Fill looked it up.
type cacheNames struct{ names map[int64]string }

func (c *cacheNames) Fill(_ context.Context, kms []killmail.Killmail) {
	for _, a := range kms[0].Attackers {
		c.names[a.CharacterID] = "Amy"
	}
}

func (c *cacheNames) CharacterNames(ctx context.Context, _ []int64) (map[int64]string, error) {
	return c.names, ctx.Err()
}

func (c *cacheNames) EntityNames(context.Context, []int64) (map[int64]string, error) { return nil, nil }

func TestScorerKillHereLooksNamesUpFirst(t *testing.T) {
	c := &cacheNames{names: map[int64]string{9: "Dorn"}}
	s := scorer{names: c, fill: c, snap: func() *staticdata.Snapshot { return nil }}
	k, chars := s.KillHere(context.Background(), killmail.Killmail{ID: 1, Victim: killmail.Victim{CharacterID: 9},
		Attackers: []killmail.Attacker{{CharacterID: 2, CorporationID: 3}}})
	if k.VictimName != "Dorn" || k.Killers[0].Name != "Amy" || len(chars) != 1 || chars[0].CorporationID != 3 {
		t.Fatalf("kill %+v chars %+v", k, chars)
	}
}
