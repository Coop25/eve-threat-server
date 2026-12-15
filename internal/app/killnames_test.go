package app

import (
	"context"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/staticdata"
	"github.com/Coop25/eve-threat-server/internal/store"
)

func TestKillNamerUsesCaches(t *testing.T) {
	st := store.NewTestStore(t)
	ctx := context.Background()
	if err := st.SaveCharacters(ctx, []store.Character{{ID: 9, Name: "Victim One", AffiliationCheckedAt: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveEntityNames(ctx, map[int64]string{90: "Corp", 900: "Alli"}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceStatic(ctx, "b1", nil, nil, nil, []store.StaticType{{ID: 587, Name: "Rifter", GroupID: 25, CategoryID: 6}}); err != nil {
		t.Fatal(err)
	}
	snap, err := staticdata.NewSnapshot(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	n := newKillNamer(st, func() *staticdata.Snapshot { return snap })
	now := time.Now()
	out := n.Name(ctx, []killmail.Killmail{
		{ID: 1, Time: now, Victim: killmail.Victim{CharacterID: 9, CorporationID: 90, AllianceID: 900, ShipTypeID: 587}},
		{ID: 2, Time: now, Victim: killmail.Victim{CharacterID: 10, CorporationID: 91, ShipTypeID: 1}},
	})
	if len(out) != 2 {
		t.Fatalf("len = %d", len(out))
	}
	v := out[0].Victim
	if v.CharacterName != "Victim One" || v.CorporationName != "Corp" || v.AllianceName != "Alli" || v.ShipName != "Rifter" {
		t.Fatalf("named victim = %+v", v)
	}
	u := out[1].Victim
	if u.CharacterName != "" || u.CorporationName != "" || u.AllianceName != "" || u.ShipName != "" || u.CharacterID != 10 {
		t.Fatalf("unknown victim = %+v", u)
	}
	if out[0].KillmailID != 1 || out[1].KillmailID != 2 {
		t.Fatal("order not preserved")
	}
}
