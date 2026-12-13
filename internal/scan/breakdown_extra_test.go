package scan

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

const flyer int64 = 3001

// flyerEnv stores kills by flyer: ships[i] is the attacking ship of kill i,
// each an hour apart starting at start, on a Hauler in Jita.
func flyerEnv(t *testing.T, start time.Time, ships []int32) (*Service, *store.Store) {
	t.Helper()
	st, snap := newEnv(t)
	ctx := context.Background()
	if err := st.SaveCharacters(ctx, []store.Character{{ID: flyer, Name: "Flyer", CorporationID: hunterCorp, AffiliationCheckedAt: testNow}}); err != nil {
		t.Fatal(err)
	}
	var kms []killmail.Killmail
	for i, ship := range ships {
		kms = append(kms, shipKill(int64(1000+i), start.Add(-time.Duration(i)*time.Hour), sysJita, flyer, ship, int64(700+i), 100, 1, "solo"))
	}
	if _, err := st.UpsertKillmails(ctx, kms); err != nil {
		t.Fatal(err)
	}
	return NewService(fakeResolver{}, st, snap, func() time.Time { return testNow }), st
}

func TestBreakdownHullsTopFive(t *testing.T) {
	ships := []int32{typeVexor, typeVexor, typeVexor, typeRifter, typeRifter, typeTornado, typeTornado, 200, 200, typeProcurer, 100}
	svc, _ := flyerEnv(t, testNow.Add(-time.Hour), ships)
	b, err := svc.KillBreakdown(context.Background(), flyer, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range b.Hulls {
		got = append(got, h.Name+":"+strconv.Itoa(h.Count)+":"+h.Tag)
	}
	want := "Vexor Navy Issue:3:,Rifter:2:,Stealth Bomber:2:hunter,Tornado:2:gank,Hauler:1:"
	if strings.Join(got, ",") != want {
		t.Fatalf("hulls = %s\nwant    %s", strings.Join(got, ","), want)
	}
}

func TestBreakdownHullsCoverAllKills(t *testing.T) {
	ships := make([]int32, 210)
	for i := range ships {
		ships[i] = typeRifter
	}
	svc, _ := flyerEnv(t, testNow.Add(-time.Hour), ships)
	b, err := svc.KillBreakdown(context.Background(), flyer, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Kills) != MaxBreakdownKills {
		t.Fatalf("listed %d kills", len(b.Kills))
	}
	if len(b.Hulls) != 1 || b.Hulls[0].Count != 210 {
		t.Fatalf("hulls = %+v, want Rifter 210", b.Hulls)
	}
	sum := 0
	for _, n := range b.Hours {
		sum += n
	}
	if sum != 210 {
		t.Fatalf("hours sum to %d, want 210", sum)
	}
}

func TestBreakdownHoursUTC(t *testing.T) {
	start := time.Date(2026, 12, 11, 2, 30, 0, 0, time.FixedZone("x", 5*3600)) // 21:30 UTC the day before
	svc, _ := flyerEnv(t, start, []int32{typeRifter, typeRifter})
	b, err := svc.KillBreakdown(context.Background(), flyer, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	if b.Hours[21] != 1 || b.Hours[20] != 1 {
		t.Fatalf("hours = %v, want one kill at 20 and 21 UTC", b.Hours)
	}
}

func TestBreakdownLosses(t *testing.T) {
	svc, st := flyerEnv(t, testNow.Add(-time.Hour), []int32{typeRifter})
	b, err := svc.KillBreakdown(context.Background(), flyer, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(b)
	if !strings.Contains(string(raw), `"losses":[]`) {
		t.Fatalf("no losses should be [], got %s", raw)
	}
	loss := shipKill(5000, testNow.Add(-2*time.Hour), sysFar, 9, typeRifter, flyer, typeVexor, 3)
	loss.TotalValue = 1.5e8
	if _, err := st.UpsertKillmails(context.Background(), []killmail.Killmail{loss}); err != nil {
		t.Fatal(err)
	}
	b, err = svc.KillBreakdown(context.Background(), flyer, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Losses) != 1 {
		t.Fatalf("losses = %+v", b.Losses)
	}
	l := b.Losses[0]
	if l.ShipName != "Vexor Navy Issue" || l.SystemName != "Faraway" || l.Value != 1.5e8 || l.Attackers != 3 ||
		l.ZkillURL != "https://zkillboard.com/kill/5000/" || l.Security != -0.5 || l.Space != threat.Nullsec || l.KillmailID != 5000 {
		t.Fatalf("loss = %+v", l)
	}
}
