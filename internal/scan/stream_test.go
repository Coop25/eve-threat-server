package scan

import (
	"context"
	"errors"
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

// unstreamedCard is the card the unstreamed path (build) gives for names,
// resolved by streamResolver: the reference a streamed card must match.
func unstreamedCard(t *testing.T, svc *Service, names []string, set threat.Settings) Card {
	t.Helper()
	found, _, err := streamResolver().Resolve(context.Background(), names)
	if err != nil {
		t.Fatal(err)
	}
	card, _, err := svc.build(context.Background(), names, sysJita, set, found, nil)
	if err != nil {
		t.Fatal(err)
	}
	return card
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
	want := unstreamedCard(t, svc, []string{"Dora", "Carl"}, set)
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
	want := unstreamedCard(t, svc, names, set)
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

func TestStreamFloorKeepsOnlyCapsuleersStillOnCard(t *testing.T) {
	svc := newStreamEnv(t)
	set := threat.DefaultSettings()
	base, err := svc.Card(context.Background(), []string{"Bob Hunter", "Carl"}, sysJita, set)
	if err != nil {
		t.Fatal(err)
	}
	base.Result.Verdict.Level, base.Result.Verdict.Driving = threat.VerdictDanger, []int64{1001, 3001}
	stream := svc.NewStream([]string{"Carl", "Dora"}, sysJita, set, &base)
	v := stream.Snapshot().Result.Verdict
	if v.Level != threat.VerdictDanger || fmt.Sprint(v.Driving) != "[3001]" {
		t.Fatalf("floored verdict %s driving %v, want danger driven by Carl (3001) only", v.Level, v.Driving)
	}
	if fmt.Sprint(base.Result.Verdict.Driving) != "[1001 3001]" {
		t.Fatalf("base verdict changed: %v", base.Result.Verdict.Driving)
	}
}

func TestStreamFloorNeverLowersVerdict(t *testing.T) {
	svc := newStreamEnv(t)
	ctx := context.Background()
	set := threat.DefaultSettings()
	base, err := svc.Card(ctx, []string{"Carl"}, sysJita, set)
	if err != nil {
		t.Fatal(err)
	}
	base.Result.Verdict.Level = threat.VerdictQuiet
	names := []string{"Bob Hunter", "Carl", "Dora"}
	floored := svc.NewStream(names, sysJita, set, &base)
	plain := svc.NewStream(names, sysJita, set, nil)
	got, err := floored.add(ctx, charsOf(t, "Bob Hunter"), nil)
	if err != nil {
		t.Fatal(err)
	}
	want, err := plain.add(ctx, charsOf(t, "Bob Hunter"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if threat.Rank(want.Result.Verdict.Level) <= threat.Rank(threat.VerdictQuiet) {
		t.Fatalf("test needs a verdict above quiet, got %s", want.Result.Verdict.Level)
	}
	if !reflect.DeepEqual(got.Result.Verdict, want.Result.Verdict) {
		t.Fatalf("floor lowered the verdict: %+v, want %+v", got.Result.Verdict, want.Result.Verdict)
	}
}

// cachingResolver is partCachedResolver whose Resolve fails with err when set.
type cachingResolver struct {
	partCachedResolver
	err error
}

func (c cachingResolver) Resolve(ctx context.Context, names []string) ([]store.Character, []string, error) {
	if c.err != nil {
		return nil, nil, c.err
	}
	return c.partCachedResolver.Resolve(ctx, names)
}

// newCachingStreamEnv is newStreamEnv with a name cache holding only cached.
func newCachingStreamEnv(t *testing.T, cached []string, resolveErr error) *Service {
	t.Helper()
	svc := newStreamEnv(t)
	c := map[string]bool{}
	for _, n := range cached {
		c[strings.ToLower(n)] = true
	}
	svc.r = cachingResolver{partCachedResolver{streamResolver(), c}, resolveErr}
	return svc
}

func TestStreamRunsCachedFirst(t *testing.T) {
	svc := newCachingStreamEnv(t, []string{"Carl"}, nil)
	stream := svc.NewStream([]string{"Dora", "Carl"}, sysJita, threat.DefaultSettings(), nil)
	var updates []Update
	var lookups []string
	err := stream.Run(context.Background(), func(u Update) { updates = append(updates, u) },
		func(done, total int) { lookups = append(lookups, fmt.Sprintf("%d/%d", done, total)) })
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) != 2 || rowKeys(updates[0].Rows) != "carl" || rowKeys(updates[1].Rows) != "dora" {
		t.Fatalf("%d updates, first rows %q", len(updates), rowKeys(updates[0].Rows))
	}
	if fmt.Sprint(lookups) != "[1/1]" {
		t.Fatalf("lookups %v, want [1/1]", lookups)
	}
	if s := stream.Snapshot(); s.Scanning || s.Scored != 2 || rowKeys(s.Rows) != "carl,dora" {
		t.Fatalf("snapshot scanning %v scored %d rows %q", s.Scanning, s.Scored, rowKeys(s.Rows))
	}
}

func TestStreamDedupesNames(t *testing.T) {
	svc := newStreamEnv(t)
	svc.r = fakeResolver{chars: map[string]store.Character{
		"ann": {ID: 5001, Name: "Ann", CorporationID: 6000},
		"bob": {ID: 5002, Name: "Bob", CorporationID: 8000},
	}}
	stream := svc.NewStream([]string{"Ann", "ann", "Bob"}, sysJita, threat.DefaultSettings(), nil)
	var last Update
	if err := stream.Run(context.Background(), func(u Update) { last = u }, nil); err != nil {
		t.Fatal(err)
	}
	if last.Total != 2 || last.Scored != 2 {
		t.Fatalf("update scored %d/%d, want 2/2", last.Scored, last.Total)
	}
	s := stream.Snapshot()
	if s.Total != 2 || rowKeys(s.Rows) != "ann,bob" || s.Rows[0].Name != "Ann" {
		t.Fatalf("snapshot total %d rows %q", s.Total, rowKeys(s.Rows))
	}
	card, err := svc.Card(context.Background(), []string{"Ann", "ann", "Bob"}, sysJita, threat.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	if rowKeys(card.Rows) != "ann,bob" {
		t.Fatalf("Card rows %q, want one per capsuleer", rowKeys(card.Rows))
	}
}

func TestStreamBatchesBigLocal(t *testing.T) {
	svc := newStreamEnv(t)
	chars := map[string]store.Character{}
	var names []string
	for i := 0; i < 230; i++ {
		n := fmt.Sprintf("Capsuleer %d", i)
		names = append(names, n)
		chars[strings.ToLower(n)] = store.Character{ID: int64(20000 + i), Name: n}
	}
	svc.r = fakeResolver{chars: chars}
	stream := svc.NewStream(names, sysJita, threat.DefaultSettings(), nil)
	var sizes []int
	err := stream.Run(context.Background(), func(u Update) { sizes = append(sizes, len(u.Rows)) },
		func(done, total int) { t.Errorf("lookup %d/%d with every name cached", done, total) })
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(sizes) != "[100 100 30]" {
		t.Fatalf("emitted row counts %v, want [100 100 30]", sizes)
	}
}

// The corporation and alliance queries cost about the same whatever the
// number of IDs, so a big local loads them for the first batch (to show
// rows quickly) and then once for every other cached capsuleer, not once
// per batch.
func TestStreamLoadsEntitiesOnceAfterFirstBatch(t *testing.T) {
	svc := newStreamEnv(t)
	chars := map[string]store.Character{}
	var names []string
	for i := 0; i < 2*BatchSize+30; i++ {
		n := fmt.Sprintf("Capsuleer %d", i)
		names = append(names, n)
		chars[strings.ToLower(n)] = store.Character{ID: int64(20000 + i), Name: n, CorporationID: int64(50000 + i), AllianceID: int64(60000 + i)}
	}
	svc.r = fakeResolver{chars: chars}
	stream := svc.NewStream(names, sysJita, threat.DefaultSettings(), nil)
	var sizes []int
	if err := stream.Run(context.Background(), func(u Update) { sizes = append(sizes, len(u.Rows)) }, nil); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(sizes) != "[100 100 30]" {
		t.Fatalf("emitted row counts %v, want [100 100 30]", sizes)
	}
	if stream.took.entityLoads != 2 {
		t.Fatalf("entity data loaded %d times, want 2", stream.took.entityLoads)
	}
	if w := stream.Watch(); len(w.Corporations) != len(names) || len(w.Alliances) != len(names) {
		t.Fatalf("watch has %d corps, %d alliances, want %d each", len(w.Corporations), len(w.Alliances), len(names))
	}
}

func TestStreamLooksUpInChunks(t *testing.T) {
	svc := newStreamEnv(t)
	chars := map[string]store.Character{}
	var names []string
	for i := 0; i < 2*LookupChunk+10; i++ {
		n := fmt.Sprintf("Capsuleer %d", i)
		names = append(names, n)
		if i%2 == 0 { // every other name unknown at ESI too
			chars[strings.ToLower(n)] = store.Character{ID: int64(20000 + i), Name: n}
		}
	}
	svc.r = cachingResolver{partCachedResolver{fakeResolver{chars}, map[string]bool{}}, nil}
	stream := svc.NewStream(names, sysJita, threat.DefaultSettings(), nil)
	var lookups []string
	if err := stream.Run(context.Background(), nil, func(done, total int) {
		lookups = append(lookups, fmt.Sprintf("%d/%d", done, total))
	}); err != nil {
		t.Fatal(err)
	}
	n := len(names)
	if want := fmt.Sprintf("[%d/%d %d/%d %d/%d]", LookupChunk, n, 2*LookupChunk, n, n, n); fmt.Sprint(lookups) != want {
		t.Fatalf("lookups %v, want %s", lookups, want)
	}
	s := stream.Snapshot()
	if s.Scanning || s.Scored != n || len(s.Rows) != n || len(s.Unresolved) != n/2 {
		t.Fatalf("snapshot scanning %v scored %d rows %d unresolved %d", s.Scanning, s.Scored, len(s.Rows), len(s.Unresolved))
	}
}

// Run gives the same card as the unstreamed path when some names are cached,
// the rest are looked up across two ESI chunks and one name is not found.
func TestStreamRunMatchesCard(t *testing.T) {
	svc := newStreamEnv(t)
	chars := streamResolver().chars
	names := []string{"Bob Hunter", "Carl"}
	for i := 0; i < LookupChunk+20; i++ {
		n := fmt.Sprintf("Capsuleer %d", i)
		names = append(names, n)
		chars[strings.ToLower(n)] = store.Character{ID: int64(20000 + i), Name: n, CorporationID: 6000}
		if i == 100 {
			names = append(names, "Zed Unknown")
		}
	}
	names = append(names, "al hunter", "Dora") // in the second chunk
	cached := map[string]bool{"bob hunter": true, "carl": true}
	for i := 0; i < 10; i++ {
		cached[fmt.Sprintf("capsuleer %d", i)] = true
	}
	r := fakeResolver{chars: chars}
	svc.r = cachingResolver{partCachedResolver{r, cached}, nil}
	set := threat.DefaultSettings()

	found, _, err := r.Resolve(context.Background(), names)
	if err != nil {
		t.Fatal(err)
	}
	want, _, err := svc.build(context.Background(), names, sysJita, set, found, nil)
	if err != nil {
		t.Fatal(err)
	}

	stream := svc.NewStream(names, sysJita, set, nil)
	var lookups int
	if err := stream.Run(context.Background(), nil, func(int, int) { lookups++ }); err != nil {
		t.Fatal(err)
	}
	if lookups != 2 {
		t.Fatalf("%d lookups, want 2 chunks", lookups)
	}
	got := stream.Snapshot()
	if got.Hash != want.Hash {
		t.Fatalf("streamed card differs from the unstreamed one:\n got %+v\nwant %+v", got.Result.Verdict, want.Result.Verdict)
	}
	if !reflect.DeepEqual(got.Result.Groups, want.Result.Groups) || !reflect.DeepEqual(got.Unresolved, want.Unresolved) ||
		!reflect.DeepEqual(got.Watch, want.Watch) {
		t.Fatalf("groups/unresolved/watch differ:\n got %+v %v %+v\nwant %+v %v %+v",
			got.Result.Groups, got.Unresolved, got.Watch, want.Result.Groups, want.Unresolved, want.Watch)
	}
	if got.Scanning || got.Scored != len(names) || len(got.Unresolved) != 1 {
		t.Fatalf("snapshot scanning %v scored %d/%d unresolved %v", got.Scanning, got.Scored, len(names), got.Unresolved)
	}
}

func TestStreamESIErrorKeepsRows(t *testing.T) {
	boom := errors.New("database is down")
	svc := newCachingStreamEnv(t, []string{"Carl"}, boom)
	stream := svc.NewStream([]string{"Carl", "Dora"}, sysJita, threat.DefaultSettings(), nil)
	err := stream.Run(context.Background(), nil, nil)
	var se *ScanError
	if !errors.As(err, &se) || se.Reason != ReasonLookup || !errors.Is(err, boom) {
		t.Fatalf("error %v, want a ScanError %q wrapping the resolver's", err, ReasonLookup)
	}
	if s := stream.Snapshot(); !s.Scanning || rowKeys(s.Rows) != "carl" || s.Scored != 1 || s.Total != 2 {
		t.Fatalf("snapshot scanning %v rows %q scored %d/%d", s.Scanning, rowKeys(s.Rows), s.Scored, s.Total)
	}
}

// expiringCtx is a context whose deadline passes when expire is called.
type expiringCtx struct {
	context.Context
	done chan struct{}
}

func newExpiringCtx() *expiringCtx {
	return &expiringCtx{Context: context.Background(), done: make(chan struct{})}
}

func (c *expiringCtx) expire()               { close(c.done) }
func (c *expiringCtx) Done() <-chan struct{} { return c.done }
func (c *expiringCtx) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func TestStreamTimeout(t *testing.T) {
	svc := newStreamEnv(t)
	chars := map[string]store.Character{}
	var names []string
	for i := 0; i < BatchSize+10; i++ {
		n := fmt.Sprintf("Capsuleer %d", i)
		names = append(names, n)
		chars[strings.ToLower(n)] = store.Character{ID: int64(20000 + i), Name: n}
	}
	svc.r = fakeResolver{chars: chars}
	stream := svc.NewStream(names, sysJita, threat.DefaultSettings(), nil)
	ctx := newExpiringCtx()
	emits := 0
	err := stream.Run(ctx, func(Update) { emits++; ctx.expire() }, nil)
	var se *ScanError
	if !errors.As(err, &se) || se.Reason != ReasonTimeout || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error %v, want a ScanError %q", err, ReasonTimeout)
	}
	if s := stream.Snapshot(); emits != 1 || !s.Scanning || len(s.Rows) != BatchSize {
		t.Fatalf("emits %d, snapshot scanning %v rows %d", emits, s.Scanning, len(s.Rows))
	}
}

func TestScanErrorClassifiesDeadline(t *testing.T) {
	err := scanError(context.Background(), fmt.Errorf("query: %w", context.DeadlineExceeded), ReasonScoring)
	if err.Reason != ReasonTimeout {
		t.Fatalf("wrapped deadline classified %q", err.Reason)
	}
	if err := scanError(context.Background(), errors.New("x"), ReasonScoring); err.Reason != ReasonScoring || err.Error() != "scan: scoring failed: x" {
		t.Fatalf("store error classified %q (%v)", err.Reason, err)
	}
}

func TestCachedIDs(t *testing.T) {
	svc := newCachingStreamEnv(t, []string{"Carl"}, errors.New("no ESI call expected"))
	ids, err := svc.CachedIDs(context.Background(), []string{"CARL", "Dora"})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(ids) != "map[carl:3001]" {
		t.Fatalf("ids %v", ids)
	}
}

// runStream runs a stream over the names to the end.
func runStream(t *testing.T, svc *Service, names ...string) *Stream {
	t.Helper()
	stream := svc.NewStream(names, sysJita, threat.DefaultSettings(), nil)
	if err := stream.Run(context.Background(), nil, nil); err != nil {
		t.Fatal(err)
	}
	return stream
}

func TestRefreshSendsOnlyAffectedRow(t *testing.T) {
	svc := newStreamEnv(t)
	ctx := context.Background()
	stream := runStream(t, svc, "Bob Hunter", "Carl", "Dora")
	if _, err := svc.st.UpsertKillmails(ctx, []killmail.Killmail{kill(2, testNow.Add(-time.Hour), sysJita, 3001)}); err != nil {
		t.Fatal(err)
	}
	u, changed, err := stream.Refresh(ctx, []int64{3001}, nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || rowKeys(u.Rows) != "carl" || u.Scored != 3 || u.Total != 3 {
		t.Fatalf("changed %v rows %q scored %d/%d", changed, rowKeys(u.Rows), u.Scored, u.Total)
	}
	if got := stream.Snapshot().Rows[1]; got.Key != "carl" || got.Score != u.Rows[0].Score {
		t.Fatalf("snapshot row %+v, update row %+v", got, u.Rows[0])
	}
}

func TestRefreshNothingChanged(t *testing.T) {
	svc := newStreamEnv(t)
	stream := runStream(t, svc, "Bob Hunter", "Carl", "Dora")
	u, changed, err := stream.Refresh(context.Background(), []int64{1001, 3001}, []int64{hunterCorp}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if changed || len(u.Rows) != 0 {
		t.Fatalf("changed %v rows %q", changed, rowKeys(u.Rows))
	}
}

func TestRefreshAllReloadsLabels(t *testing.T) {
	svc := newStreamEnv(t)
	ctx := context.Background()
	stream := runStream(t, svc, "Bob Hunter", "Carl", "Dora")
	if _, err := svc.st.Pool().Exec(ctx, `UPDATE killmails SET labels = '{ganked}' WHERE killmail_id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := stream.Refresh(ctx, nil, nil, nil, false); err != nil || changed {
		t.Fatalf("without all: changed %v err %v", changed, err)
	}
	u, changed, err := stream.Refresh(ctx, nil, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || rowKeys(u.Rows) != "bob hunter" {
		t.Fatalf("changed %v rows %q", changed, rowKeys(u.Rows))
	}
}

func TestRefreshUsesCurrentTime(t *testing.T) {
	st, snap := newEnv(t)
	ctx := context.Background()
	if _, err := st.UpsertKillmails(ctx, []killmail.Killmail{
		kill(1, testNow.Add(-47*time.Hour), sysNeigh, 1001), kill(2, testNow.Add(-3*time.Hour), sysNeigh, 3001)}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveEntityNames(ctx, map[int64]string{hunterCorp: "Hunters Inc"}); err != nil {
		t.Fatal(err)
	}
	clock := testNow
	svc := NewService(streamResolver(), st, snap, func() time.Time { return clock })
	names := []string{"Bob Hunter", "Carl", "Dora"}
	stream := runStream(t, svc, names...)
	clock = testNow.Add(2 * time.Hour) // Bob's kill is now past 48 hours
	u, changed, err := stream.Refresh(ctx, nil, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("clock moved past a boundary but nothing changed")
	}
	fresh := svc.NewStream(names, sysJita, threat.DefaultSettings(), nil)
	if err := fresh.Run(ctx, nil, nil); err != nil {
		t.Fatal(err)
	}
	got, want := stream.Snapshot(), fresh.Snapshot()
	if !reflect.DeepEqual(got.Rows, want.Rows) || !reflect.DeepEqual(got.Result, want.Result) || got.Hash != want.Hash {
		t.Fatalf("refreshed card differs from a fresh scoring:\n%+v\n%+v", got, want)
	}
	if !reflect.DeepEqual(u.Result.Verdict, want.Result.Verdict) {
		t.Fatalf("update verdict %+v, want %+v", u.Result.Verdict, want.Result.Verdict)
	}
}
