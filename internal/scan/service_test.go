package scan

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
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
	sysFar     int32 = 30009999 // nullsec, not connected to Jita
	hunterCorp int64 = 5000
)

// fakeResolver resolves names from a fixed table.
type fakeResolver struct{ chars map[string]store.Character }

func (f fakeResolver) Cached(ctx context.Context, names []string) ([]store.Character, []string, error) {
	return f.Resolve(ctx, names)
}

func (f fakeResolver) ResolveWithProgress(ctx context.Context, names []string, _ func(done, total int)) ([]store.Character, []string, error) {
	return f.Resolve(ctx, names)
}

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
		[]store.StaticSystem{{ID: sysJita, Name: "Jita", Security: 0.9}, {ID: sysNeigh, Name: "Perimeter", Security: 0.9}, {ID: sysFar, Name: "Faraway", Security: -0.5}},
		[]store.StaticNeighbour{{From: sysJita, To: sysNeigh}, {From: sysNeigh, To: sysJita}},
		[]store.StaticType{{ID: 100, Name: "Hauler", GroupID: 28, CategoryID: 6}, {ID: 200, Name: "Stealth Bomber", GroupID: 834, CategoryID: 6},
			{ID: typeTornado, Name: "Tornado", GroupID: 1201, CategoryID: 6}, {ID: typeCapsule, Name: "Capsule", GroupID: 29, CategoryID: 6},
			{ID: typeVexor, Name: "Vexor Navy Issue", GroupID: 26, CategoryID: 6}, {ID: typeRifter, Name: "Rifter", GroupID: 25, CategoryID: 6},
			{ID: typeProcurer, Name: "Procurer", GroupID: 463, CategoryID: 6}})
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

func TestKillFactsEnrichment(t *testing.T) {
	_, snap := newEnv(t)
	mk := func(sys int32) store.AttackerKill {
		k := kill(1, testNow, sys, 1001)
		return store.AttackerKill{CharacterID: 1001, Killmail: k, ShipTypeID: 200}
	}
	aks := []store.AttackerKill{mk(sysJita), mk(sysNeigh), mk(sysFar), mk(12345)}
	got := killFacts(snap, snap.JumpsWithin(sysJita, 5), aks)[1001]
	wantJumps := []int{0, 1, -1, -1}
	wantSpace := []threat.Space{threat.Highsec, threat.Highsec, threat.Nullsec, threat.UnknownSpace}
	if len(got) != 4 {
		t.Fatalf("facts: %d", len(got))
	}
	for i, f := range got {
		if f.JumpsAway != wantJumps[i] || f.Space != wantSpace[i] {
			t.Fatalf("fact %d: jumps %d space %s", i, f.JumpsAway, f.Space)
		}
	}
	f := got[0]
	if f.AttackerShipType != 200 || f.AttackerShipGroup != 834 || f.VictimShipGroup != 28 || f.VictimCategory != 6 {
		t.Fatalf("ships: %+v", f)
	}
	// Unknown system for the scan: no jump data at all.
	for _, f := range killFacts(snap, nil, aks[:2])[1001] {
		if f.JumpsAway != -1 {
			t.Fatalf("jumps without system: %d", f.JumpsAway)
		}
	}
	// Unknown ships map to 0.
	unk := mk(sysJita)
	unk.ShipTypeID, unk.Killmail.Victim.ShipTypeID = 999, 998
	f = killFacts(snap, nil, []store.AttackerKill{unk})[1001][0]
	if f.AttackerShipGroup != 0 || f.VictimShipGroup != 0 || f.VictimCategory != 0 {
		t.Fatalf("unknown ships: %+v", f)
	}
	// Only labels from the daily archive are ours; enriched ones are zKillboard's.
	for src, ours := range map[killmail.LabelSource]bool{
		killmail.SourceLive: false, killmail.SourceEnriched: false, killmail.SourceArchive: true,
	} {
		k := mk(sysJita)
		k.Killmail.LabelSource = src
		if f := killFacts(snap, nil, []store.AttackerKill{k})[1001][0]; f.LabelsOurs != ours {
			t.Errorf("%s labels: LabelsOurs %v, want %v", src, f.LabelsOurs, ours)
		}
	}
}

func TestCardCoverageWarning(t *testing.T) {
	st, snap := newEnv(t)
	ctx := context.Background()
	set := threat.DefaultSettings()
	set.Window = 3 * 24 * time.Hour
	if err := st.EnsureBackfillRange(ctx, testNow.Add(-set.Window), testNow); err != nil {
		t.Fatal(err)
	}
	// testNow is not the real clock, so mark the days the card will check.
	for d := testNow.Add(-set.Window); !d.After(testNow); d = d.Add(24 * time.Hour) {
		if err := st.MarkBackfillDay(ctx, d, "done", 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.MarkCaughtUp(ctx, testNow.Add(-time.Minute)); err != nil { // live feed current
		t.Fatal(err)
	}
	svc := NewService(resolver(), st, snap, func() time.Time { return testNow })
	card, err := svc.Card(ctx, []string{"Bob Hunter"}, sysJita, set)
	if err != nil {
		t.Fatal(err)
	}
	if v := card.Result.Verdict; v.Level != threat.VerdictQuiet || v.CoverageWarning != "" {
		t.Fatalf("complete coverage: %+v", v)
	}
	if err := st.RecordGap(ctx, testNow.Add(-5*time.Hour), testNow.Add(-4*time.Hour)); err != nil {
		t.Fatal(err)
	}
	card, err = svc.Card(ctx, []string{"Bob Hunter"}, sysJita, set)
	if err != nil {
		t.Fatal(err)
	}
	// One hour of a three-day window: quiet, with the warning naming it.
	if v := card.Result.Verdict; v.CoverageWarning == "" || v.Level != threat.VerdictQuiet {
		t.Fatalf("small open gap: %+v", v)
	}
}

func TestCardStalledLiveFeedIsNotQuiet(t *testing.T) {
	st, snap := newEnv(t)
	ctx := context.Background()
	set := threat.DefaultSettings()
	set.Window = 3 * 24 * time.Hour
	// The live feed has followed every day in the window...
	if err := st.SaveCheckpoint(ctx, 1, testNow.Add(-10*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	// ...but has not been at the head of the feed for an hour.
	if err := st.MarkCaughtUp(ctx, testNow.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(resolver(), st, snap, func() time.Time { return testNow })
	card, err := svc.Card(ctx, []string{"Bob Hunter"}, sysJita, set)
	if err != nil {
		t.Fatal(err)
	}
	if v := card.Result.Verdict; v.CoverageWarning == "" || v.Level != threat.VerdictCaution || v.Headline != "Caution: live kill feed is behind" {
		t.Fatalf("stalled feed: %+v", v)
	}
	if err := st.MarkCaughtUp(ctx, testNow.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	card, err = svc.Card(ctx, []string{"Bob Hunter"}, sysJita, set)
	if err != nil {
		t.Fatal(err)
	}
	if v := card.Result.Verdict; v.Level != threat.VerdictQuiet || v.CoverageWarning != "" {
		t.Fatalf("current feed with no backfill rows: %+v", v)
	}
}

func TestCardMissingBackfillIsNotQuiet(t *testing.T) {
	st, snap := newEnv(t) // no backfill rows at all
	svc := NewService(resolver(), st, snap, func() time.Time { return testNow })
	card, err := svc.Card(context.Background(), []string{"Bob Hunter"}, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	if v := card.Result.Verdict; v.CoverageWarning == "" || v.Level != threat.VerdictCaution || v.Headline != "Caution: kill history incomplete" {
		t.Fatalf("verdict: %+v", v)
	}
}

func TestEntityRecentWindowAndGanks(t *testing.T) {
	st, snap := newEnv(t)
	ctx := context.Background()
	old := kill(1, testNow.Add(-8*24*time.Hour), sysJita, 1001)
	week := kill(2, testNow.Add(-6*24*time.Hour), sysJita, 1001)
	gank := kill(3, testNow.Add(-time.Hour), sysJita, 1001)
	gank.Labels = []string{"ganked"}
	gank.Attackers = append(gank.Attackers, killmail.Attacker{CharacterID: 1002, CorporationID: hunterCorp, ShipTypeID: 200})
	if _, err := st.UpsertKillmails(ctx, []killmail.Killmail{old, week, gank}); err != nil {
		t.Fatal(err)
	}
	svc := NewService(resolver(), st, snap, func() time.Time { return testNow })
	got, err := svc.entityRecent(ctx, []int64{hunterCorp}, nil, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if a := got[hunterCorp]; a.Kills != 2 || a.Ganks != 1 || a.Capped {
		t.Fatalf("activity: %+v", a)
	}
}

func TestCardZeroEntityIDsIgnored(t *testing.T) {
	st, snap := newEnv(t)
	ctx := context.Background()
	// An unaffiliated attacker (corp 0) with a gank kill.
	k := kill(1, testNow.Add(-time.Hour), sysJita, 7777)
	k.Labels = []string{"ganked"}
	k.Attackers[0].CorporationID = 0
	if _, err := st.UpsertKillmails(ctx, []killmail.Killmail{k}); err != nil {
		t.Fatal(err)
	}
	r := fakeResolver{chars: map[string]store.Character{"loner one": {ID: 1, Name: "Loner One"}, "loner two": {ID: 2, Name: "Loner Two"}}}
	svc := NewService(r, st, snap, func() time.Time { return testNow })
	card, err := svc.Card(ctx, []string{"Loner One", "Loner Two"}, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	if len(card.Watch.Corporations) != 0 || len(card.Watch.Alliances) != 0 {
		t.Fatalf("watch %+v", card.Watch)
	}
	if len(card.Result.Groups) != 0 {
		t.Fatalf("groups %+v", card.Result.Groups)
	}
	got, err := svc.entityRecent(ctx, []int64{0}, []int64{0}, testNow)
	if err != nil || len(got) != 0 {
		t.Fatalf("activity for id 0: %+v %v", got, err)
	}
}

func TestCardStoreErrorReturned(t *testing.T) {
	st, snap := newEnv(t)
	svc := NewService(resolver(), st, snap, func() time.Time { return testNow })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := svc.Card(ctx, []string{"Bob Hunter"}, sysJita, threat.DefaultSettings()); err == nil {
		t.Fatal("expected an error from a cancelled context")
	}
}

func TestCardMixedResolvedKeepsOrder(t *testing.T) {
	st, snap := newEnv(t)
	svc := NewService(resolver(), st, snap, func() time.Time { return testNow })
	names := []string{"Zed Unknown", "Bob Hunter", "Amy Unknown"}
	card, err := svc.Card(context.Background(), names, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	for i, n := range names {
		if card.Rows[i].Name != n {
			t.Fatalf("row %d is %q, want %q", i, card.Rows[i].Name, n)
		}
	}
	if !card.Rows[1].Resolved || card.Rows[0].Resolved || card.Rows[2].Resolved {
		t.Fatalf("resolved flags wrong: %+v", card.Rows)
	}
	if want := []string{"Zed Unknown", "Amy Unknown"}; fmt.Sprint(card.Unresolved) != fmt.Sprint(want) {
		t.Fatalf("unresolved %v", card.Unresolved)
	}
	if card.Result.Verdict.Level == threat.VerdictQuiet {
		t.Fatalf("verdict must not be quiet: %+v", card.Result.Verdict)
	}
}

func BenchmarkCard100Pilots(b *testing.B) {
	st, snap, names, chars := seedYear(b)
	ctx := context.Background()
	svc := NewService(storeResolver(b, st, chars), st, snap, func() time.Time { return testNow })
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := svc.Card(ctx, names, sysJita, threat.DefaultSettings()); err != nil {
			b.Fatal(err)
		}
	}
}

// cardLatencyBudget is twice the design's one-second target for a
// 100-capsuleer scan with warm caches, to absorb slow CI runners.
const cardLatencyBudget = 2 * time.Second

// TestCardLatencyBudget fails when the median of 5 warm 100-capsuleer cards
// over a year of seeded killmails takes longer than cardLatencyBudget.
func TestCardLatencyBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("seeds 300k killmails")
	}
	if raceEnabled {
		t.Skip("timing is meaningless under -race; CI runs this without it")
	}
	st, snap, names, chars := seedYear(t)
	ctx := context.Background()
	// The real resolver: the name-cache query is timed too.
	svc := NewService(storeResolver(t, st, chars), st, snap, func() time.Time { return testNow })
	card, err := svc.Card(ctx, names, sysJita, threat.DefaultSettings()) // warm-up
	if err != nil {
		t.Fatal(err)
	}
	if len(card.Rows) != len(names) || len(card.Unresolved) != 0 {
		t.Fatalf("card has %d rows (%d unresolved), want %d resolved", len(card.Rows), len(card.Unresolved), len(names))
	}
	var took []time.Duration
	for i := 0; i < 5; i++ {
		start := time.Now()
		if _, err := svc.Card(ctx, names, sysJita, threat.DefaultSettings()); err != nil {
			t.Fatal(err)
		}
		took = append(took, time.Since(start))
	}
	sorted := append([]time.Duration(nil), took...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	t.Logf("100-capsuleer card times: %v (median %v)", took, sorted[2])
	if sorted[2] > cardLatencyBudget {
		t.Fatalf("median card time %v is over the %v budget", sorted[2], cardLatencyBudget)
	}
}

func TestCardJSONIsSnakeCase(t *testing.T) {
	last := testNow
	c := Card{SystemID: sysJita, SystemName: "Jita", Hash: "h"}
	c.Watch.Characters = []int64{1}
	c.Result.Verdict = threat.Verdict{Level: threat.VerdictDanger, Driving: []int64{1}, CoverageWarning: "w"}
	c.Result.Groups = []threat.GroupSignal{{Label: "g", MemberIDs: []int64{1}}}
	c.Rows = []Row{{PilotScore: threat.PilotScore{CharacterID: 1, Name: "Bob", LastKill: &last, Level: threat.LevelHigh}, CorpName: "C", ZkillURL: "z"}}
	c.Result.Pilots = []threat.PilotScore{c.Rows[0].PilotScore}
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		`"system_id":`, `"system_name":`, `"security":`, `"space":`, `"unresolved":`, `"hash":`,
		`"watch":{"characters":[1],"corporations":null,"alliances":null}`,
		`"result":{"pilots":[`, `"verdict":{"level":"danger","headline":"","driving":[1],"reasons":null,"coverage_warning":"w"}`,
		`"groups":[{"label":"g","member_ids":[1]}]`,
		`"rows":[{"key":"","character_id":1,"name":"Bob","resolved":false,"kills":0,"ganks":0,"hunting_kills":0,"pod_kills":0,"gank_hull_kills":0,"last_kill":`,
		`"hunter":false,"ganker":false,"score":0,"level":"high","reasons":null,"pending":false,"corp_name":"C","alliance_name":"","zkill_url":"z","corp_zkill_url":"","alliance_zkill_url":""}`,
		`"partial":false`,
	} {
		if !strings.Contains(string(b), key) {
			t.Errorf("card JSON lacks %s:\n%s", key, b)
		}
	}
	if strings.Contains(string(b), `"pending":[`) {
		t.Errorf("a card with nothing pending lists pending names:\n%s", b)
	}
	c.Partial, c.Pending = true, []string{"Eve"}
	c.Rows = append(c.Rows, Row{PilotScore: threat.PilotScore{Name: "Eve", Level: threat.LevelUnknown}, Pending: true})
	b, err = json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"partial":true`, `"pending":["Eve"]`, `"name":"Eve","resolved":false`, `"pending":true`} {
		if !strings.Contains(string(b), key) {
			t.Errorf("partial card JSON lacks %s:\n%s", key, b)
		}
	}
}

// progressResolver resolves from a fixed table; its cache holds only the
// names in cached, and ResolveWithProgress reports one batch for the rest.
type progressResolver struct {
	fakeResolver
	cached map[string]bool
}

func (p progressResolver) Cached(_ context.Context, names []string) ([]store.Character, []string, error) {
	var found []store.Character
	var missing []string
	for _, n := range names {
		if c, ok := p.chars[strings.ToLower(n)]; ok && p.cached[strings.ToLower(n)] {
			found = append(found, c)
		} else {
			missing = append(missing, n)
		}
	}
	return found, missing, nil
}

func (p progressResolver) ResolveWithProgress(ctx context.Context, names []string, onProgress func(done, total int)) ([]store.Character, []string, error) {
	n := 0
	for _, name := range names {
		if !p.cached[strings.ToLower(name)] {
			n++
		}
	}
	if n > 0 && onProgress != nil {
		onProgress(n, n)
	}
	return p.Resolve(ctx, names)
}

func TestQuickCardMarksUncachedNamesPending(t *testing.T) {
	st, snap := newEnv(t)
	ctx := context.Background()
	if _, err := st.UpsertKillmails(ctx, []killmail.Killmail{
		kill(1, testNow.Add(-2*time.Hour), sysFar, 1001),
		kill(2, testNow.Add(-3*time.Hour), sysFar, 1001),
		kill(3, testNow.Add(-4*time.Hour), sysFar, 1001),
	}); err != nil {
		t.Fatal(err)
	}
	r := progressResolver{fakeResolver: fakeResolver{chars: map[string]store.Character{
		"bob hunter": {ID: 1001, Name: "Bob Hunter", CorporationID: hunterCorp},
		"new guy":    {ID: 1002, Name: "New Guy", CorporationID: 6000},
	}}, cached: map[string]bool{"bob hunter": true}}
	svc := NewService(r, st, snap, func() time.Time { return testNow })
	names := []string{"New Guy", "Bob Hunter", "Nobody"}
	card, err := svc.QuickCard(ctx, names, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	if !card.Partial || fmt.Sprint(card.Pending) != "[New Guy Nobody]" || len(card.Unresolved) != 0 {
		t.Fatalf("partial %v pending %v unresolved %v", card.Partial, card.Pending, card.Unresolved)
	}
	if len(card.Rows) != 3 || len(card.Result.Pilots) != 3 {
		t.Fatalf("rows %d pilots %d", len(card.Rows), len(card.Result.Pilots))
	}
	for i, n := range names {
		if card.Rows[i].Name != n {
			t.Fatalf("row %d is %q, want %q", i, card.Rows[i].Name, n)
		}
	}
	if p := card.Rows[0]; !p.Pending || p.Resolved || p.Level != threat.LevelUnknown || p.ZkillURL != "" {
		t.Fatalf("pending row %+v", p)
	}
	if b := card.Rows[1]; b.Pending || !b.Resolved || b.Kills != 3 {
		t.Fatalf("cached row %+v", b)
	}
	// Pending rows are neither unresolved nor scored: the verdict is Bob's
	// alone, with no "not resolved" reason.
	v := card.Result.Verdict
	if strings.Contains(v.Headline, "not resolved") || strings.Contains(fmt.Sprint(v.Reasons), "not resolved") {
		t.Fatalf("verdict counts pending names as unresolved: %+v", v)
	}
	full, err := svc.Card(ctx, []string{"Bob Hunter"}, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	if v.Level != full.Result.Verdict.Level || v.Headline != full.Result.Verdict.Headline {
		t.Fatalf("partial verdict %+v, Bob alone %+v", v, full.Result.Verdict)
	}
	if fmt.Sprint(card.Watch.Characters) != "[1001]" {
		t.Fatalf("watch %+v", card.Watch)
	}
}

func TestQuickCardNothingCached(t *testing.T) {
	st, snap := newEnv(t)
	r := progressResolver{fakeResolver: resolver(), cached: map[string]bool{}}
	svc := NewService(r, st, snap, func() time.Time { return testNow })
	card, err := svc.QuickCard(context.Background(), []string{"Bob Hunter", "Eve"}, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	if len(card.Pending) != 2 || len(card.Unresolved) != 0 || card.Result.Verdict.Level != threat.VerdictUnknown {
		t.Fatalf("card %+v", card)
	}
	if h := card.Result.Verdict.Headline; h != "Looking up 2 capsuleers" {
		t.Fatalf("headline %q", h)
	}
}

func TestCardWithProgressReportsStages(t *testing.T) {
	st, snap := newEnv(t)
	r := progressResolver{fakeResolver: resolver(), cached: map[string]bool{}}
	svc := NewService(r, st, snap, func() time.Time { return testNow })
	var got []string
	card, err := svc.CardWithProgress(context.Background(), []string{"Bob Hunter", "Eve"}, sysJita, threat.DefaultSettings(),
		func(stage string, done, total int) { got = append(got, fmt.Sprintf("%s %d/%d", stage, done, total)) },
		func(Card) { t.Fatal("no partial card for a small local") })
	if err != nil {
		t.Fatal(err)
	}
	if want := "[names 2/2 history 0/0]"; fmt.Sprint(got) != want {
		t.Fatalf("progress %v, want %s", got, want)
	}
	if card.Partial || len(card.Pending) != 0 || fmt.Sprint(card.Unresolved) != "[Eve]" {
		t.Fatalf("final card %+v", card)
	}
	for _, r := range card.Rows {
		if r.Pending {
			t.Fatalf("pending row on a final card: %+v", r)
		}
	}
}

func TestRowsCarryAffiliationIDs(t *testing.T) {
	st, snap := newEnv(t)
	r := fakeResolver{chars: map[string]store.Character{
		"bob hunter": {ID: 1001, Name: "Bob Hunter", CorporationID: hunterCorp, AllianceID: 7000},
	}}
	svc := NewService(r, st, snap, func() time.Time { return testNow })
	card, err := svc.Card(context.Background(), []string{"Bob Hunter"}, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	if row := card.Rows[0]; row.CorporationID != hunterCorp || row.AllianceID != 7000 {
		t.Fatalf("row ids = %d/%d, want %d/7000", row.CorporationID, row.AllianceID, hunterCorp)
	}
}

func TestCardAppliesLists(t *testing.T) {
	st, snap := newEnv(t)
	svc := NewService(resolver(), st, snap, func() time.Time { return testNow })
	set := threat.DefaultSettings()
	set.Lists = &threat.Lists{Characters: map[int64]threat.Mark{1001: {Standing: threat.StandingBlue}}}
	card, err := svc.Card(context.Background(), []string{"Bob Hunter"}, sysJita, set)
	if err != nil {
		t.Fatal(err)
	}
	if s := card.Rows[0].Standing; s == nil || s.Standing != threat.StandingBlue {
		t.Fatalf("standing = %+v, want blue", s)
	}
}

func TestOnCardScoredCalledForFullCardOnly(t *testing.T) {
	st, snap := newEnv(t)
	svc := NewService(resolver(), st, snap, func() time.Time { return testNow })
	var got []time.Duration
	svc.SetOnCardScored(func(d time.Duration) { got = append(got, d) })
	ctx := context.Background()
	if _, err := svc.Card(ctx, []string{"Bob Hunter"}, sysJita, threat.DefaultSettings()); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] <= 0 {
		t.Fatalf("after Card: %v", got)
	}
	if _, err := svc.QuickCard(ctx, []string{"Bob Hunter"}, sysJita, threat.DefaultSettings()); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("QuickCard must not report: %v", got)
	}
}

// chunkResolver knows every name; its cache holds the names in cached, and
// Resolve adds what it resolves to the cache. It counts Resolve calls.
type chunkResolver struct {
	progressResolver
	resolves *[][]string
}

func (c chunkResolver) Resolve(ctx context.Context, names []string) ([]store.Character, []string, error) {
	*c.resolves = append(*c.resolves, names)
	for _, n := range names {
		c.cached[strings.ToLower(n)] = true
	}
	return c.fakeResolver.Resolve(ctx, names)
}

func TestCardWithProgressSendsPartialCardsForBigLocal(t *testing.T) {
	st, snap := newEnv(t)
	chars := map[string]store.Character{}
	var names []string
	total := 2*LookupChunk + 10
	for i := 0; i < total; i++ {
		n := fmt.Sprintf("Pilot %d", i)
		names = append(names, n)
		chars[strings.ToLower(n)] = store.Character{ID: int64(10000 + i), Name: n, CorporationID: hunterCorp}
	}
	var resolves [][]string
	r := chunkResolver{progressResolver{fakeResolver{chars}, map[string]bool{"pilot 0": true}}, &resolves}
	svc := NewService(r, st, snap, func() time.Time { return testNow })
	var progress []string
	var partials []Card
	card, err := svc.CardWithProgress(context.Background(), names, sysJita, threat.DefaultSettings(),
		func(stage string, done, total int) {
			progress = append(progress, fmt.Sprintf("%s %d/%d", stage, done, total))
		},
		func(c Card) { partials = append(partials, c) })
	if err != nil {
		t.Fatal(err)
	}
	missing := total - 1
	want := fmt.Sprintf("[names %d/%d names %d/%d names %d/%d history 0/0]", LookupChunk, missing, 2*LookupChunk, missing, missing, missing)
	if fmt.Sprint(progress) != want {
		t.Fatalf("progress %v, want %s", progress, want)
	}
	if len(partials) != 2 {
		t.Fatalf("%d partial cards, want 2", len(partials))
	}
	for i, p := range partials {
		if !p.Partial || len(p.Pending) != missing-(i+1)*LookupChunk {
			t.Fatalf("partial %d: partial=%v pending=%d", i, p.Partial, len(p.Pending))
		}
	}
	// Three chunks, then one pass over every name found to refresh them.
	if len(resolves) != 4 || len(resolves[3]) != total {
		t.Fatalf("resolve calls %d (last %d names)", len(resolves), len(resolves[len(resolves)-1]))
	}
	if card.Partial || len(card.Pending) != 0 || len(card.Unresolved) != 0 || len(card.Rows) != total {
		t.Fatalf("final card: partial=%v pending=%d unresolved=%d rows=%d", card.Partial, len(card.Pending), len(card.Unresolved), len(card.Rows))
	}
}

func TestRowsCountGankersInCorpAndAlliance(t *testing.T) {
	st, snap := newEnv(t)
	ctx := context.Background()
	const ally int64 = 7000
	gank := func(id int64, char, corp int64) killmail.Killmail {
		k := kill(id, testNow.Add(-2*time.Hour), sysJita, char)
		k.Labels = []string{"ganked"}
		k.Attackers = []killmail.Attacker{{CharacterID: char, CorporationID: corp, AllianceID: ally, ShipTypeID: typeTornado}}
		return k
	}
	// Bob ganked; so did 2002 in his corp and 2003 in another corp of the alliance.
	if _, err := st.UpsertKillmails(ctx, []killmail.Killmail{
		gank(1, 1001, hunterCorp), gank(2, 2002, hunterCorp), gank(3, 2003, 6000),
	}); err != nil {
		t.Fatal(err)
	}
	r := fakeResolver{chars: map[string]store.Character{
		"bob hunter": {ID: 1001, Name: "Bob Hunter", CorporationID: hunterCorp, AllianceID: ally},
		"carl":       {ID: 3001, Name: "Carl", CorporationID: 6000, AllianceID: ally},
		"dora":       {ID: 4001, Name: "Dora", CorporationID: 8000},
	}}
	svc := NewService(r, st, snap, func() time.Time { return testNow })
	card, err := svc.Card(ctx, []string{"Bob Hunter", "Carl", "Dora"}, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	got := func(i int) string {
		return fmt.Sprintf("%d/%d", card.Rows[i].CorpGankers, card.Rows[i].AllianceGankers)
	}
	// Bob is not counted in his own corp or alliance.
	if got(0) != "1/2" || got(1) != "1/3" || got(2) != "0/0" {
		t.Fatalf("corp/alliance gankers: bob %s carl %s dora %s", got(0), got(1), got(2))
	}
}

func TestBuildRecordsEachQueryTime(t *testing.T) {
	st, snap := newEnv(t)
	ctx := context.Background()
	if _, err := st.UpsertKillmails(ctx, []killmail.Killmail{kill(1, testNow.Add(-2*time.Hour), sysNeigh, 1001)}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveEntityNames(ctx, map[int64]string{hunterCorp: "Hunters Inc"}); err != nil {
		t.Fatal(err)
	}
	svc := NewService(resolver(), st, snap, func() time.Time { return testNow })
	found, _, err := resolver().Cached(ctx, []string{"Bob Hunter"})
	if err != nil {
		t.Fatal(err)
	}
	_, tm, err := svc.build(ctx, []string{"Bob Hunter"}, sysJita, threat.DefaultSettings(), found, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, d := range map[string]time.Duration{
		"killQuery": tm.killQuery, "scoring": tm.scoring, "entityActivity": tm.entityActivity,
		"gankers": tm.gankers, "holes": tm.holes, "names": tm.names,
	} {
		if d <= 0 {
			t.Errorf("%s not measured: %v", name, d)
		}
	}
}
