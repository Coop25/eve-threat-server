package scan

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

// streamResolver knows two hunters of one corp (Bob with a recent kill, so
// the corp is active) and two quiet capsuleers of other corps.
func streamResolver() fakeResolver {
	return fakeResolver{chars: map[string]store.Character{
		"bob hunter": {ID: 1001, Name: "Bob Hunter", CorporationID: hunterCorp},
		"al hunter":  {ID: 1002, Name: "Al Hunter", CorporationID: hunterCorp},
		"carl":       {ID: 3001, Name: "Carl", CorporationID: 6000},
		"dora":       {ID: 4001, Name: "Dora", CorporationID: 8000},
	}}
}

// newStreamEnv seeds Bob's kill and the corp name and returns the service.
func newStreamEnv(t *testing.T) *Service {
	t.Helper()
	st, snap := newEnv(t)
	ctx := context.Background()
	if _, err := st.UpsertKillmails(ctx, []killmail.Killmail{kill(1, testNow.Add(-2*time.Hour), sysNeigh, 1001)}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveEntityNames(ctx, map[int64]string{hunterCorp: "Hunters Inc"}); err != nil {
		t.Fatal(err)
	}
	return NewService(streamResolver(), st, snap, func() time.Time { return testNow })
}

// charsOf returns the resolver's characters for the names.
func charsOf(t *testing.T, names ...string) []store.Character {
	t.Helper()
	found, missing, err := streamResolver().Resolve(context.Background(), names)
	if err != nil || len(missing) > 0 {
		t.Fatalf("resolve %v: missing %v, err %v", names, missing, err)
	}
	return found
}

func rowKeys(rows []Row) string {
	keys := make([]string, len(rows))
	for i, r := range rows {
		keys[i] = r.Key
	}
	sort.Strings(keys)
	return strings.Join(keys, ",")
}

func TestStreamBatchesEmitNewRows(t *testing.T) {
	svc := newStreamEnv(t)
	ctx := context.Background()
	stream := svc.NewStream([]string{"Bob Hunter", "Carl", "Dora"}, sysJita, threat.DefaultSettings(), nil)
	if h := stream.Header(); h.SystemName != "Jita" || h.Space != threat.Highsec || len(h.Rows) != 0 {
		t.Fatalf("header %+v", h)
	}
	u, err := stream.add(ctx, charsOf(t, "Bob Hunter", "Carl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if rowKeys(u.Rows) != "bob hunter,carl" || u.Scored != 2 || u.Total != 3 {
		t.Fatalf("first update rows %q scored %d/%d", rowKeys(u.Rows), u.Scored, u.Total)
	}
	if u.Result.Pilots != nil {
		t.Fatalf("update carries pilots: %+v", u.Result.Pilots)
	}
	if s := stream.Snapshot(); !s.Scanning || s.Scored != 2 || s.Total != 3 || len(s.Rows) != 2 {
		t.Fatalf("snapshot mid-scan: scanning %v %d/%d rows %d", s.Scanning, s.Scored, s.Total, len(s.Rows))
	}
	u, err = stream.add(ctx, charsOf(t, "Dora"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if rowKeys(u.Rows) != "dora" || u.Scored != 3 || u.Total != 3 {
		t.Fatalf("second update rows %q scored %d/%d", rowKeys(u.Rows), u.Scored, u.Total)
	}
	s := stream.Snapshot()
	if s.Scanning || s.Scored != 3 || s.Total != 3 {
		t.Fatalf("snapshot done: scanning %v %d/%d", s.Scanning, s.Scored, s.Total)
	}
	if got := fmt.Sprint(s.Rows[0].Name, s.Rows[1].Name, s.Rows[2].Name); got != "Bob HunterCarlDora" {
		t.Fatalf("snapshot rows not in scan order: %s", got)
	}
}

func TestStreamResendsRowChangedByGroup(t *testing.T) {
	svc := newStreamEnv(t)
	ctx := context.Background()
	stream := svc.NewStream([]string{"Bob Hunter", "Al Hunter"}, sysJita, threat.DefaultSettings(), nil)
	u, err := stream.add(ctx, charsOf(t, "Bob Hunter"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if rowKeys(u.Rows) != "bob hunter" {
		t.Fatalf("first update rows %q", rowKeys(u.Rows))
	}
	before := u.Rows[0]
	u, err = stream.add(ctx, charsOf(t, "Al Hunter"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if rowKeys(u.Rows) != "al hunter,bob hunter" {
		t.Fatalf("second update rows %q, want both hunters", rowKeys(u.Rows))
	}
	for _, r := range u.Rows {
		if r.Key == "bob hunter" && r.Score <= before.Score {
			t.Fatalf("group did not raise Bob: %d then %d", before.Score, r.Score)
		}
	}
	if len(u.Result.Groups) != 1 || u.Result.Groups[0].Label != "possible fleet: 2 in Hunters Inc" {
		t.Fatalf("groups %+v", u.Result.Groups)
	}
}

func TestStreamUnchangedRowsNotResent(t *testing.T) {
	svc := newStreamEnv(t)
	ctx := context.Background()
	stream := svc.NewStream([]string{"Bob Hunter", "Carl", "Dora"}, sysJita, threat.DefaultSettings(), nil)
	if _, err := stream.add(ctx, charsOf(t, "Bob Hunter", "Carl"), nil); err != nil {
		t.Fatal(err)
	}
	// The same batch again changes nothing.
	u, err := stream.add(ctx, charsOf(t, "Bob Hunter", "Carl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(u.Rows) != 0 || u.Scored != 2 {
		t.Fatalf("repeat batch rows %q scored %d", rowKeys(u.Rows), u.Scored)
	}
	u, err = stream.add(ctx, charsOf(t, "Dora"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(u.Rows) != 1 || u.Rows[0].Key != "dora" {
		t.Fatalf("quiet capsuleer batch rows %q, want only dora", rowKeys(u.Rows))
	}
}

func TestStreamCarryOverAndFloor(t *testing.T) {
	svc := newStreamEnv(t)
	ctx := context.Background()
	set := threat.DefaultSettings()
	base, err := svc.Card(ctx, []string{"Bob Hunter", "Dora"}, sysJita, set)
	if err != nil {
		t.Fatal(err)
	}
	base.Result.Verdict.Level = threat.VerdictDanger
	stream := svc.NewStream([]string{"Dora", "Carl"}, sysJita, set, &base)
	s := stream.Snapshot()
	if rowKeys(s.Rows) != "dora" || s.Scored != 0 || s.Total != 2 || !s.Scanning {
		t.Fatalf("carried snapshot rows %q scored %d/%d scanning %v", rowKeys(s.Rows), s.Scored, s.Total, s.Scanning)
	}
	u, err := stream.add(ctx, charsOf(t, "Carl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if rowKeys(u.Rows) != "carl" {
		t.Fatalf("first update rows %q", rowKeys(u.Rows))
	}
	if u.Result.Verdict.Level != threat.VerdictDanger {
		t.Fatalf("verdict mid-scan %q, want the previous scan's danger as a floor", u.Result.Verdict.Level)
	}
	u, err = stream.add(ctx, charsOf(t, "Dora"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(u.Rows) != 0 {
		t.Fatalf("unchanged carried row resent: %q", rowKeys(u.Rows))
	}
	want, err := svc.Card(ctx, []string{"Dora", "Carl"}, sysJita, set)
	if err != nil {
		t.Fatal(err)
	}
	if u.Result.Verdict.Level == threat.VerdictDanger || !reflect.DeepEqual(u.Result.Verdict, want.Result.Verdict) {
		t.Fatalf("final verdict %+v, want %+v", u.Result.Verdict, want.Result.Verdict)
	}
	if s := stream.Snapshot(); rowKeys(s.Rows) != "carl,dora" || s.Scanning {
		t.Fatalf("final snapshot rows %q scanning %v", rowKeys(s.Rows), s.Scanning)
	}
}

func TestStreamFinalMatchesCard(t *testing.T) {
	svc := newStreamEnv(t)
	ctx := context.Background()
	set := threat.DefaultSettings()
	names := []string{"Bob Hunter", "Zed Unknown", "Carl", "al hunter", "Dora"}
	want, err := svc.Card(ctx, names, sysJita, set)
	if err != nil {
		t.Fatal(err)
	}
	stream := svc.NewStream(names, sysJita, set, nil)
	for _, n := range names {
		found, missing, err := streamResolver().Resolve(ctx, []string{n})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := stream.add(ctx, found, missing); err != nil {
			t.Fatal(err)
		}
	}
	got := stream.Snapshot()
	h, err := hashCard(got.Result.Verdict, got.Rows)
	if err != nil {
		t.Fatal(err)
	}
	if h != want.Hash || got.Hash != want.Hash {
		t.Fatalf("streamed card differs from Card:\n got %+v\n%+v\nwant %+v\n%+v", got.Result.Verdict, got.Rows, want.Result.Verdict, want.Rows)
	}
	if !reflect.DeepEqual(got.Result.Groups, want.Result.Groups) || !reflect.DeepEqual(got.Unresolved, want.Unresolved) ||
		!reflect.DeepEqual(got.Watch, want.Watch) {
		t.Fatalf("groups/unresolved/watch differ:\n got %+v %v %+v\nwant %+v %v %+v",
			got.Result.Groups, got.Unresolved, got.Watch, want.Result.Groups, want.Unresolved, want.Watch)
	}
	if got.Scanning || got.Scored != len(names) || got.Total != len(names) {
		t.Fatalf("snapshot scanning %v %d/%d", got.Scanning, got.Scored, got.Total)
	}
}
