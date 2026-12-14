package scan

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

// Ship types newEnv loads besides the Hauler (100) and Stealth Bomber (200).
const (
	typeTornado  int32 = 4310
	typeCapsule  int32 = 670
	typeVexor    int32 = 17843
	typeRifter   int32 = 587
	typeProcurer int32 = 17480
)

const antiGanker int64 = 2001

// shipKill is a kill by charID, flying attackerShip, on victim's victimShip.
func shipKill(id int64, at time.Time, sys int32, charID int64, attackerShip int32, victim int64, victimShip int32, attackers int, labels ...string) killmail.Killmail {
	return killmail.Killmail{
		ID: id, Hash: "h", Time: at, SystemID: sys,
		Victim:        killmail.Victim{CharacterID: victim, CorporationID: 90, ShipTypeID: victimShip},
		AttackerCount: attackers, Labels: labels, LabelSource: killmail.SourceLive,
		Attackers: []killmail.Attacker{{CharacterID: charID, CorporationID: hunterCorp, ShipTypeID: attackerShip}},
	}
}

// antiGankerEnv stores an anti-ganker: 9 Tornadoes shot in Jita, each with
// its pod a minute later (18 kills), one Rifter in Jita, and one solo
// Procurer in nullsec 3 days ago.
func antiGankerEnv(t *testing.T) (*Service, *store.Store) {
	t.Helper()
	st, snap := newEnv(t)
	ctx := context.Background()
	if err := st.SaveCharacters(ctx, []store.Character{{ID: antiGanker, Name: "Anti Ganker", CorporationID: hunterCorp, AffiliationCheckedAt: testNow}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveEntityNames(ctx, map[int64]string{hunterCorp: "Hunters Inc"}); err != nil {
		t.Fatal(err)
	}
	var kms []killmail.Killmail
	for i := int64(0); i < 9; i++ {
		at := testNow.Add(-time.Duration(i+1) * 24 * time.Hour)
		kms = append(kms,
			shipKill(100+i, at, sysJita, antiGanker, typeVexor, 500+i, typeTornado, 4, "#:2+"),
			shipKill(200+i, at.Add(time.Minute), sysJita, antiGanker, typeVexor, 500+i, typeCapsule, 2, "#:2+"))
	}
	kms = append(kms,
		shipKill(300, testNow.Add(-12*time.Hour), sysJita, antiGanker, typeVexor, 600, typeRifter, 1, "solo"),
		shipKill(301, testNow.Add(-3*24*time.Hour-time.Hour), sysFar, antiGanker, typeVexor, 601, typeProcurer, 1, "solo"))
	if _, err := st.UpsertKillmails(ctx, kms); err != nil {
		t.Fatal(err)
	}
	return NewService(fakeResolver{chars: map[string]store.Character{"anti ganker": {ID: antiGanker, Name: "Anti Ganker", CorporationID: hunterCorp}}},
		st, snap, func() time.Time { return testNow }), st
}

func TestKillBreakdownOfAnAntiGanker(t *testing.T) {
	svc, _ := antiGankerEnv(t)
	ctx := context.Background()
	b, err := svc.KillBreakdown(ctx, antiGanker, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	c := b.Capsuleer
	if c.CharacterID != antiGanker || c.Name != "Anti Ganker" || c.CorpName != "Hunters Inc" ||
		c.ZkillURL != "https://zkillboard.com/character/2001/" || c.CorpZkillURL != "https://zkillboard.com/corporation/5000/" {
		t.Fatalf("capsuleer = %+v", c)
	}
	s := b.Summary
	if s.Kills != 20 || s.Counted != 1 || s.WindowDays != 90 || len(b.Kills) != 20 {
		t.Fatalf("summary = %+v, %d kills listed", s, len(b.Kills))
	}
	// The level is the badge's: the same as on a card for the same system.
	card, err := svc.Card(ctx, []string{"Anti Ganker"}, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	if row := card.Rows[0]; s.Level != row.Level || s.Hunter != row.Hunter || s.Ganker != row.Ganker {
		t.Fatalf("summary level %s hunter %v ganker %v, card row %s %v %v", s.Level, s.Hunter, s.Ganker, row.Level, row.Hunter, row.Ganker)
	}
	// Counting categories first, then the biggest.
	want := []CategoryCount{
		{Category: threat.CategoryHuntingPvE, Label: threat.CategoryLabel(threat.CategoryHuntingPvE), Count: 1, Counts: true, Explanation: threat.CategoryText(threat.CategoryHuntingPvE)},
		{Category: threat.CategoryAntiGank, Label: threat.CategoryLabel(threat.CategoryAntiGank), Count: 18, Explanation: threat.CategoryText(threat.CategoryAntiGank)},
		{Category: threat.CategoryLegalHighsec, Label: threat.CategoryLabel(threat.CategoryLegalHighsec), Count: 1, Explanation: threat.CategoryText(threat.CategoryLegalHighsec)},
	}
	if len(s.ByCategory) != len(want) {
		t.Fatalf("by_category = %+v", s.ByCategory)
	}
	for i := range want {
		if s.ByCategory[i] != want[i] {
			t.Fatalf("by_category[%d] = %+v, want %+v", i, s.ByCategory[i], want[i])
		}
	}

	// Newest first: the Rifter 12 hours ago.
	k := b.Kills[0]
	if k.KillmailID != 300 || !k.Time.Equal(testNow.Add(-12*time.Hour)) || k.SystemID != sysJita || k.SystemName != "Jita" ||
		k.Security != 0.9 || k.Space != threat.Highsec || k.VictimShipType != typeRifter || k.VictimShipName != "Rifter" ||
		k.AttackerShipName != "Vexor Navy Issue" || k.Attackers != 1 || k.Category != threat.CategoryLegalHighsec || k.Counts ||
		k.ZkillURL != "https://zkillboard.com/kill/300/" || k.Note != "" {
		t.Fatalf("kill[0] = %+v", k)
	}
	// A Tornado pod, then the Tornado.
	if k := b.Kills[1]; k.KillmailID != 200 || k.Category != threat.CategoryAntiGank || k.VictimShipName != "Capsule" {
		t.Fatalf("kill[1] = %+v", k)
	}
	if k := b.Kills[2]; k.KillmailID != 100 || k.VictimShipName != "Tornado" || k.VictimGroupName != "Attack Battlecruiser" ||
		!strings.HasPrefix(k.Explanation, "Shot a ganker") {
		t.Fatalf("kill[2] = %+v", k)
	}
	for _, k := range b.Kills {
		if k.KillmailID == 301 && (k.Category != threat.CategoryHuntingPvE || !k.Counts || k.VictimGroupName != "Mining Barge" ||
			k.Explanation != "Hunting: killed a Mining Barge solo" || k.SystemName != "Faraway" || k.Space != threat.Nullsec) {
			t.Fatalf("procurer kill = %+v", k)
		}
	}
}

func TestKillBreakdownFollowsSettingsAndSystem(t *testing.T) {
	svc, _ := antiGankerEnv(t)
	ctx := context.Background()
	set := threat.DefaultSettings()
	set.Window = 36 * time.Hour
	set.SpaceFilter = "nullsec"
	set.NearbyJumps = 2
	b, err := svc.KillBreakdown(ctx, antiGanker, sysNeigh, set)
	if err != nil {
		t.Fatal(err)
	}
	// Inside 36 hours: the Rifter, the first Tornado and its pod, all left out
	// by the nullsec filter.
	if b.Summary.Kills != 3 || b.Summary.Counted != 0 || b.Summary.WindowDays != 2 || b.Summary.Level != threat.LevelLow {
		t.Fatalf("summary = %+v", b.Summary)
	}
	if len(b.Summary.ByCategory) != 1 || b.Summary.ByCategory[0].Category != threat.CategoryFiltered || b.Summary.ByCategory[0].Count != 3 {
		t.Fatalf("by_category = %+v", b.Summary.ByCategory)
	}
	if k := b.Kills[0]; k.Explanation != "Not counted by your settings (only nullsec kills count)" {
		t.Fatalf("kill[0] = %+v", k)
	}

	// Nearby: the Rifter, 12 hours ago, one jump from Perimeter.
	set = threat.DefaultSettings()
	set.NearbyJumps = 2
	b, err = svc.KillBreakdown(ctx, antiGanker, sysNeigh, set)
	if err != nil {
		t.Fatal(err)
	}
	if k := b.Kills[0]; k.Note != "1 jump away, 12h ago: counts as a nearby kill" {
		t.Fatalf("kill[0] note = %q", k.Note)
	}
	if b.Summary.Level != threat.LevelCaution {
		t.Fatalf("a recent nearby kill makes caution, got %s", b.Summary.Level)
	}
	// No system: no distances, no note.
	b, err = svc.KillBreakdown(ctx, antiGanker, 0, set)
	if err != nil {
		t.Fatal(err)
	}
	if k := b.Kills[0]; k.Note != "" {
		t.Fatalf("kill[0] note without a system = %q", k.Note)
	}
}

func TestKillBreakdownCapsAt200Newest(t *testing.T) {
	st, snap := newEnv(t)
	ctx := context.Background()
	if err := st.SaveCharacters(ctx, []store.Character{{ID: antiGanker, Name: "Busy", AffiliationCheckedAt: testNow}}); err != nil {
		t.Fatal(err)
	}
	var kms []killmail.Killmail
	for i := int64(0); i < 205; i++ {
		kms = append(kms, shipKill(1000+i, testNow.Add(-time.Duration(i+1)*time.Hour), sysFar, antiGanker, typeVexor, 700+i, typeRifter, 1, "solo"))
	}
	if _, err := st.UpsertKillmails(ctx, kms); err != nil {
		t.Fatal(err)
	}
	svc := NewService(fakeResolver{}, st, snap, func() time.Time { return testNow })
	b, err := svc.KillBreakdown(ctx, antiGanker, 0, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	if b.Summary.Kills != 205 || len(b.Kills) != MaxBreakdownKills {
		t.Fatalf("summary kills %d, listed %d", b.Summary.Kills, len(b.Kills))
	}
	if b.Kills[0].KillmailID != 1000 || b.Kills[199].KillmailID != 1199 {
		t.Fatalf("listed %d .. %d, want the newest 200", b.Kills[0].KillmailID, b.Kills[199].KillmailID)
	}
	if b.Summary.ByCategory[0].Category != threat.CategoryPvP || b.Summary.ByCategory[0].Count != 205 {
		t.Fatalf("by_category counts every kill, not just the listed ones: %+v", b.Summary.ByCategory)
	}
}

func TestKillBreakdownUnknownAndEmpty(t *testing.T) {
	st, snap := newEnv(t)
	ctx := context.Background()
	svc := NewService(fakeResolver{}, st, snap, func() time.Time { return testNow })
	if _, err := svc.KillBreakdown(ctx, 42, sysJita, threat.DefaultSettings()); !errors.Is(err, ErrUnknownCharacter) {
		t.Fatalf("unknown character: err = %v", err)
	}
	if err := st.SaveCharacters(ctx, []store.Character{{ID: 42, Name: "Quiet", AffiliationCheckedAt: testNow}}); err != nil {
		t.Fatal(err)
	}
	b, err := svc.KillBreakdown(ctx, 42, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		`"capsuleer":{"character_id":42,"name":"Quiet","corp_name":"","alliance_name":"","zkill_url":"https://zkillboard.com/character/42/","corp_zkill_url":"","alliance_zkill_url":""}`,
		`"system_id":30000142`,
		`"summary":{"kills":0,"counted":0,"level":"low","hunter":false,"ganker":false,"window_days":90,"by_category":[]}`,
		`"kills":[]`,
		`"hulls":[]`,
		`"losses":[]`,
	} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("breakdown JSON lacks %s:\n%s", key, raw)
		}
	}
}

func TestBreakdownKillJSONIsSnakeCase(t *testing.T) {
	raw, err := json.Marshal(BreakdownKill{KillmailID: 1, Time: testNow, Category: "pvp",
		Steps:      []threat.Step{{Check: "Otherwise: PvP", Matched: true, Detail: "Yes"}},
		Confidence: threat.Confidence{Level: "high", Why: "W"}})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"killmail_id":1,"time":"2026-12-11T12:00:00Z","system_id":0,"system_name":"","security":0,"space":"","victim_ship_type":0,` +
		`"victim_ship_name":"","victim_group_name":"","attacker_ship_name":"","attackers":0,"category":"pvp","counts":false,` +
		`"explanation":"","note":"","steps":[{"check":"Otherwise: PvP","matched":true,"detail":"Yes"}],` +
		`"confidence":{"level":"high","why":"W"},"zkill_url":""}`
	if string(raw) != want {
		t.Fatalf("kill JSON =\n%s\nwant\n%s", raw, want)
	}
	raw, err = json.Marshal(CategoryCount{Category: "pvp", Label: "PvP", Count: 2, Explanation: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"category":"pvp","label":"PvP","count":2,"counts":false,"explanation":"x"}`; string(raw) != want {
		t.Fatalf("category JSON = %s, want %s", raw, want)
	}
}
