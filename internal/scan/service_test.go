package scan

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/staticdata"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

var testNow = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

const (
	sysJita    int32 = 30000142
	sysNeigh   int32 = 30000144
	hunterCorp int64 = 5000
)

// fakeResolver resolves names from a fixed table.
type fakeResolver struct{ chars map[string]store.Character }

func (f fakeResolver) Resolve(_ context.Context, names []string) ([]store.Character, []string, error) {
	var found []store.Character
	var un []string
	for _, n := range names {
		if c, ok := f.chars[strings.ToLower(n)]; ok {
			found = append(found, c)
		} else {
			un = append(un, n)
		}
	}
	return found, un, nil
}

func newEnv(t testing.TB) (*store.Store, *staticdata.Snapshot) {
	t.Helper()
	st := store.NewTestStore(t)
	ctx := context.Background()
	err := st.ReplaceStatic(ctx, "test",
		[]store.StaticSystem{{ID: sysJita, Name: "Jita", Security: 0.9}, {ID: sysNeigh, Name: "Perimeter", Security: 0.9}},
		[]store.StaticNeighbour{{From: sysJita, To: sysNeigh}, {From: sysNeigh, To: sysJita}},
		[]store.StaticType{{ID: 100, Name: "Hauler", GroupID: 28, CategoryID: 6}, {ID: 200, Name: "Stealth Bomber", GroupID: 834, CategoryID: 6}})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := staticdata.NewSnapshot(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	return st, snap
}

func kill(id int64, at time.Time, sys int32, charID int64) killmail.Killmail {
	return killmail.Killmail{
		ID: id, Hash: "h", Time: at, SystemID: sys,
		Victim:        killmail.Victim{CharacterID: 9, CorporationID: 90, ShipTypeID: 100},
		AttackerCount: 1, Labels: []string{"solo"}, LabelSource: killmail.SourceLive,
		Attackers: []killmail.Attacker{{CharacterID: charID, CorporationID: hunterCorp, ShipTypeID: 200}},
	}
}

func resolver() fakeResolver {
	return fakeResolver{chars: map[string]store.Character{
		"bob hunter": {ID: 1001, Name: "Bob Hunter", CorporationID: hunterCorp},
	}}
}

func TestCardEndToEnd(t *testing.T) {
	st, snap := newEnv(t)
	ctx := context.Background()
	if _, err := st.UpsertKillmails(ctx, []killmail.Killmail{kill(1, testNow.Add(-2*time.Hour), sysNeigh, 1001)}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveEntityNames(ctx, map[int64]string{hunterCorp: "Hunters Inc"}); err != nil {
		t.Fatal(err)
	}
	svc := NewService(resolver(), st, snap, func() time.Time { return testNow })
	card, err := svc.Card(ctx, []string{"Bob Hunter"}, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	if len(card.Rows) != 1 {
		t.Fatalf("rows: %d", len(card.Rows))
	}
	r := card.Rows[0]
	if r.ZkillURL != "https://zkillboard.com/character/1001/" {
		t.Fatalf("url %q", r.ZkillURL)
	}
	if r.CorpName != "Hunters Inc" || r.CorpZkillURL != "https://zkillboard.com/corporation/5000/" || r.AllianceZkillURL != "" {
		t.Fatalf("row %+v", r)
	}
	if len(card.Watch.Corporations) != 1 || card.Watch.Corporations[0] != hunterCorp {
		t.Fatalf("watch %+v", card.Watch)
	}
	if card.SystemName != "Jita" || card.Space != threat.Highsec {
		t.Fatalf("system %q %q", card.SystemName, card.Space)
	}
	if r.Kills != 1 || !r.Resolved {
		t.Fatalf("score %+v", r.PilotScore)
	}
	if card.Hash == "" {
		t.Fatal("no hash")
	}
}

func TestCardUnresolvedWhenESIDown(t *testing.T) {
	st, snap := newEnv(t)
	svc := NewService(fakeResolver{}, st, snap, func() time.Time { return testNow })
	card, err := svc.Card(context.Background(), []string{"Bob Hunter", "Eve"}, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	if len(card.Unresolved) != 2 || len(card.Rows) != 2 {
		t.Fatalf("unresolved %v rows %d", card.Unresolved, len(card.Rows))
	}
	for _, r := range card.Rows {
		if r.Resolved || r.Level != threat.LevelUnknown || r.ZkillURL != "" {
			t.Fatalf("row %+v", r)
		}
	}
	if card.Result.Verdict.Level != threat.VerdictUnknown {
		t.Fatalf("verdict %q", card.Result.Verdict.Level)
	}
}

func TestCardHashStable(t *testing.T) {
	st, snap := newEnv(t)
	ctx := context.Background()
	svc := NewService(resolver(), st, snap, func() time.Time { return testNow })
	c1, err := svc.Card(ctx, []string{"Bob Hunter"}, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	c2, _ := svc.Card(ctx, []string{"Bob Hunter"}, sysJita, threat.DefaultSettings())
	if c1.Hash != c2.Hash {
		t.Fatal("hash not stable")
	}
	if _, err := st.UpsertKillmails(ctx, []killmail.Killmail{kill(2, testNow.Add(-time.Hour), sysNeigh, 1001)}); err != nil {
		t.Fatal(err)
	}
	c3, _ := svc.Card(ctx, []string{"Bob Hunter"}, sysJita, threat.DefaultSettings())
	if c3.Hash == c1.Hash {
		t.Fatal("hash did not change with a new kill")
	}
}

func TestCardGroupLabelUsesEntityName(t *testing.T) {
	st, snap := newEnv(t)
	ctx := context.Background()
	if err := st.SaveEntityNames(ctx, map[int64]string{hunterCorp: "Hunters Inc"}); err != nil {
		t.Fatal(err)
	}
	r := fakeResolver{chars: map[string]store.Character{
		"bob hunter": {ID: 1001, Name: "Bob Hunter", CorporationID: hunterCorp},
		"al hunter":  {ID: 1002, Name: "Al Hunter", CorporationID: hunterCorp},
	}}
	svc := NewService(r, st, snap, func() time.Time { return testNow })
	card, err := svc.Card(ctx, []string{"Bob Hunter", "Al Hunter"}, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	if len(card.Result.Groups) != 1 || card.Result.Groups[0].Label != "possible fleet: 2 in Hunters Inc" {
		t.Fatalf("groups %+v", card.Result.Groups)
	}
}

func BenchmarkCard100Pilots(b *testing.B) {
	st, snap := newEnv(b)
	ctx := context.Background()
	chars := map[string]store.Character{}
	var names []string
	var kms []killmail.Killmail
	id := int64(1)
	for p := 0; p < 100; p++ {
		cid := int64(2000 + p)
		name := fmt.Sprintf("Pilot %d", p)
		chars[strings.ToLower(name)] = store.Character{ID: cid, Name: name, CorporationID: hunterCorp + int64(p%10), AllianceID: 9000 + int64(p%3)}
		names = append(names, name)
		for k := 0; k < 20; k++ {
			sys := sysNeigh
			if k%2 == 0 {
				sys = sysJita
			}
			kms = append(kms, kill(id, testNow.Add(-time.Duration(id)*time.Minute), sys, cid))
			id++
		}
	}
	for i := 0; i < len(kms); i += store.MaxUpsertBatch {
		end := min(i+store.MaxUpsertBatch, len(kms))
		if _, err := st.UpsertKillmails(ctx, kms[i:end]); err != nil {
			b.Fatal(err)
		}
	}
	svc := NewService(fakeResolver{chars: chars}, st, snap, func() time.Time { return testNow })
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := svc.Card(ctx, names, sysJita, threat.DefaultSettings()); err != nil {
			b.Fatal(err)
		}
	}
}
