package scan

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

// concordLoss is a live killmail of victim's Tornado lost to CONCORD.
func concordLoss(id int64, at time.Time, victim int64) killmail.Killmail {
	return killmail.Killmail{ID: id, Hash: "h", Time: at, SystemID: sysJita, LabelSource: killmail.SourceLive, NPC: true, Concord: true,
		Victim: killmail.Victim{CharacterID: victim, CorporationID: 90, ShipTypeID: typeTornado}, AttackerCount: 2, TotalValue: 7e7}
}

func TestConcordLossesOnRowsAndBreakdown(t *testing.T) {
	_, st := antiGankerEnv(t)
	ctx := context.Background()
	snap := func() *Service {
		_, sn := newEnv(t)
		return NewService(fakeResolver{}, st, sn, func() time.Time { return testNow })
	}()
	at := testNow.Add(-5 * time.Hour)
	if _, err := st.UpsertKillmails(ctx, []killmail.Killmail{
		// A gank: a Procurer and its pod, then the price.
		shipKill(900, at.Add(-3*time.Minute), sysJita, antiGanker, typeTornado, 700, typeProcurer, 1, "solo", "ganked"),
		shipKill(901, at.Add(-2*time.Minute), sysJita, antiGanker, typeTornado, 700, typeCapsule, 1, "solo"),
		concordLoss(902, at, antiGanker),
		// An attempt that failed, and one outside the window.
		concordLoss(903, testNow.Add(-2*time.Hour), antiGanker),
		concordLoss(904, testNow.Add(-100*24*time.Hour), antiGanker),
	}); err != nil {
		t.Fatal(err)
	}
	set := threat.DefaultSettings()
	b, err := snap.KillBreakdown(ctx, antiGanker, sysJita, set)
	if err != nil {
		t.Fatal(err)
	}
	c := b.Concord
	if c.Losses != 2 || c.NoKill != 1 || len(c.List) != 2 {
		t.Fatalf("concord %+v", c)
	}
	if f := c.List[0]; f.KillmailID != 903 || f.KillURL != "" || f.SystemName != "Jita" || f.Value != 7e7 {
		t.Fatalf("failed attempt %+v", f)
	}
	if g := c.List[1]; g.KillURL != "https://zkillboard.com/kill/900/" || g.KillShipName == "" || g.ShipName == "" {
		t.Fatalf("gank %+v", g)
	}

	char := store.Character{ID: antiGanker, Name: "Anti Ganker", CorporationID: hunterCorp}
	stream := snap.NewStream([]string{char.Name}, sysJita, set, nil)
	u, err := stream.add(ctx, []store.Character{char}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r := u.Rows[0]; r.ConcordLosses != 2 || r.ConcordNoKill != 1 {
		t.Fatalf("row %+v", r)
	}
	// A loss that comes in live shows after the re-score.
	if _, err := st.UpsertKillmails(ctx, []killmail.Killmail{concordLoss(905, testNow.Add(-time.Minute), antiGanker)}); err != nil {
		t.Fatal(err)
	}
	u, changed, err := stream.Refresh(ctx, []int64{antiGanker}, nil, nil, false)
	if err != nil || !changed || u.Rows[0].ConcordLosses != 3 {
		t.Fatalf("changed %v err %v rows %+v", changed, err, u.Rows)
	}
}

func TestAddSeenJoinsTheCard(t *testing.T) {
	svc := newStreamEnv(t)
	stream := runStream(t, svc, "Bob Hunter")
	carl := charsOf(t, "Carl")
	u, changed, err := stream.AddSeen(context.Background(), append(carl, charsOf(t, "Bob Hunter")...))
	if err != nil || !changed || rowKeys(u.Rows) != "carl" || u.Scored != 2 || u.Total != 2 {
		t.Fatalf("changed %v err %v rows %q %d/%d", changed, err, rowKeys(u.Rows), u.Scored, u.Total)
	}
	c := stream.Snapshot()
	if len(c.Rows) != 2 || c.Scanning || len(c.Watch.Characters) != 2 {
		t.Fatalf("snapshot %+v", c)
	}
	if _, changed, err = stream.AddSeen(context.Background(), carl); err != nil || changed {
		t.Fatalf("again: changed %v err %v", changed, err)
	}
	// The mark goes once a scan has them, and the row is sent again: the page
	// dropped it when that scan's card started.
	if !u.Rows[0].Seen {
		t.Fatalf("row not marked seen: %+v", u.Rows[0])
	}
	next := svc.NewStream([]string{"Bob Hunter", "Carl"}, 30002813, threat.DefaultSettings(), &c)
	var sent []Row
	if err := next.Run(context.Background(), func(u Update) { sent = append(sent, u.Rows...) }, nil); err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(sent, func(r Row) bool { return r.Key == "carl" }); i < 0 || sent[i].Seen {
		t.Fatalf("rescan sent %+v", sent)
	}
	// A failed load leaves the card as it was.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err = stream.AddSeen(ctx, charsOf(t, "Dora")); err == nil {
		t.Fatal("want an error")
	}
	if c = stream.Snapshot(); c.Scanning || c.Total != 2 {
		t.Fatalf("after a failure: %d/%d", c.Scored, c.Total)
	}
}

func TestNewKillHereNamesFinalBlowFirst(t *testing.T) {
	km := killmail.Killmail{ID: 7, Time: testNow}
	names := map[int64]string{}
	for i := int64(1); i <= 30; i++ {
		km.Attackers = append(km.Attackers, killmail.Attacker{CharacterID: i, CorporationID: 5, FinalBlow: i == 30})
		names[i] = fmt.Sprint("P", i)
	}
	delete(names, 1)
	k, chars := NewKillHere(km, names, nil)
	if k.KillerCount != 30 || len(k.Killers) != 30 || k.Killers[MaxKillersHere].Name != "" || k.Killers[MaxKillersHere].CharacterID == 0 || k.Killers[0].Name != "P30" || k.Killers[1].Name != "" {
		t.Fatalf("kill %+v", k)
	}
	if len(chars) != MaxKillersHere-1 || chars[0].ID != 30 || chars[0].CorporationID != 5 {
		t.Fatalf("chars %+v", chars)
	}
}

func TestAddSeenAgainAfterAPartialLoadCountsConcordLosses(t *testing.T) {
	svc := newStreamEnv(t)
	ctx := context.Background()
	stream := runStream(t, svc, "Bob Hunter")
	carl := charsOf(t, "Carl")
	if _, err := svc.st.UpsertKillmails(ctx, []killmail.Killmail{concordLoss(950, testNow.Add(-time.Hour), carl[0].ID)}); err != nil {
		t.Fatal(err)
	}
	// The first try got as far as the kills.
	if _, err := svc.attackerKills(ctx, stream.kills, []int64{carl[0].ID}, stream.env.since); err != nil {
		t.Fatal(err)
	}
	u, _, err := stream.AddSeen(ctx, carl)
	if err != nil || len(u.Rows) != 1 || u.Rows[0].ConcordLosses != 1 {
		t.Fatalf("err %v rows %+v", err, u.Rows)
	}
}
