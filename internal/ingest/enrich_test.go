package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/zkill"
)

// zkillStub serves /api/kills/characterID/{id}/year/{y}/month/{m}/page/{p}/.
type zkillStub struct {
	mu    sync.Mutex
	paths []string
	pages map[string][]zkill.APIKill // key "id/y/m/p"
	code  int                        // non-zero: answer with this status
}

func (z *zkillStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.paths = append(z.paths, r.URL.Path)
	if z.code != 0 {
		w.WriteHeader(z.code)
		return
	}
	var id, y, m, p int
	fmt.Sscanf(r.URL.Path, "/api/kills/characterID/%d/year/%d/month/%d/page/%d/", &id, &y, &m, &p)
	kills := z.pages[fmt.Sprintf("%d/%d/%d/%d", id, y, m, p)]
	if kills == nil {
		kills = []zkill.APIKill{}
	}
	_ = json.NewEncoder(w).Encode(kills)
}

func (z *zkillStub) requests() []string {
	z.mu.Lock()
	defer z.mu.Unlock()
	return slices.Clone(z.paths)
}

func zkb(labels ...string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"labels": labels, "npc": false, "solo": true, "awox": false, "totalValue": 777.5})
	return b
}

func newEnrichClient(t *testing.T, z *zkillStub) *zkill.Client {
	t.Helper()
	srv := httptest.NewServer(z)
	t.Cleanup(srv.Close)
	return zkill.NewClient(zkill.Options{
		BaseR2Z2: srv.URL, BaseAPI: srv.URL, UserAgent: "test/1",
		Sleep: func(ctx context.Context, d time.Duration) error { return ctx.Err() },
	})
}

func enrichKM(id int64, at time.Time, src killmail.LabelSource, labels []string, chars ...int64) killmail.Killmail {
	km := killmail.Killmail{
		ID: id, Hash: "h", Time: at, SystemID: 30000142,
		Victim:        killmail.Victim{CharacterID: 9, ShipTypeID: 587},
		AttackerCount: len(chars), Labels: labels, LabelSource: src,
	}
	for _, c := range chars {
		km.Attackers = append(km.Attackers, killmail.Attacker{CharacterID: c})
	}
	return km
}

// runUntil runs the enricher until cond holds, then stops it.
func runUntil(t *testing.T, e *Enricher, cond func() bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.Run(ctx) }()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	ok := cond()
	cancel()
	<-done
	if !ok {
		t.Fatal("condition not reached in time")
	}
}

func labelsOf(t *testing.T, s *store.Store, id int64) ([]string, string) {
	t.Helper()
	var labels []string
	var src string
	err := s.Pool().QueryRow(context.Background(), `SELECT labels, labels_source FROM killmails WHERE killmail_id=$1`, id).Scan(&labels, &src)
	if err != nil {
		t.Fatal(err)
	}
	return labels, src
}

func TestEnrichUpgradesArchiveOnly(t *testing.T) {
	s := store.NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		enrichKM(1, now.Add(-time.Hour), killmail.SourceArchive, []string{"loc:highsec"}, 11),
		enrichKM(2, now.Add(-2*time.Hour), killmail.SourceArchive, []string{"loc:highsec"}, 11),
	}); err != nil {
		t.Fatal(err)
	}
	ym := store.YearMonth{Year: now.Year(), Month: int(now.Month())}
	z := &zkillStub{pages: map[string][]zkill.APIKill{
		fmt.Sprintf("11/%d/%d/1", ym.Year, ym.Month): {
			{KillmailID: 1, ZKB: zkb("ganked", "loc:highsec")},
			{KillmailID: 2, ZKB: json.RawMessage(`{"hash":"x"}`)}, // no labels: skipped
			{KillmailID: 404, ZKB: zkb("pvp")},                    // not stored: ignored
		},
	}}
	var notified [][]int64
	var mu sync.Mutex
	e := NewEnricher(newEnrichClient(t, z), s, func(ids []int64) {
		mu.Lock()
		notified = append(notified, ids)
		mu.Unlock()
	})
	e.Queue([]int64{11})
	runUntil(t, e, func() bool { mu.Lock(); defer mu.Unlock(); return len(notified) > 0 })

	labels, src := labelsOf(t, s, 1)
	if !slices.Equal(labels, []string{"ganked", "loc:highsec"}) || src != "enriched" {
		t.Fatalf("km1 = %v %s", labels, src)
	}
	if labels, src := labelsOf(t, s, 2); src != "archive" || !slices.Equal(labels, []string{"loc:highsec"}) {
		t.Fatalf("km2 (no labels in zkb) = %v %s", labels, src)
	}
	var solo bool
	var val float64
	if err := s.Pool().QueryRow(ctx, `SELECT solo, total_value FROM killmails WHERE killmail_id=1`).Scan(&solo, &val); err != nil || !solo || val != 777.5 {
		t.Fatalf("solo=%v value=%v err=%v", solo, val, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(notified) != 1 || !slices.Equal(notified[0], []int64{11}) {
		t.Fatalf("notified = %v", notified)
	}
}

func TestEnrichSkipsLive(t *testing.T) {
	s := store.NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		enrichKM(1, now.Add(-time.Hour), killmail.SourceLive, []string{"live-label"}, 11),
	}); err != nil {
		t.Fatal(err)
	}
	changed, err := s.ApplyEnrichedLabels(ctx, []store.EnrichedLabels{{KillmailID: 1, Labels: []string{"zkill"}}})
	if err != nil || len(changed) != 0 {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if labels, src := labelsOf(t, s, 1); src != "live" || !slices.Equal(labels, []string{"live-label"}) {
		t.Fatalf("live row changed: %v %s", labels, src)
	}
	// A character with only live kills has no archive months: no zKill request.
	z := &zkillStub{}
	spy := &spyStore{EnrichStore: s, done: make(chan struct{}, 1)}
	e := NewEnricher(newEnrichClient(t, z), spy, func([]int64) { t.Error("unexpected notification") })
	e.Queue([]int64{11})
	runUntil(t, e, func() bool { return len(spy.done) == 1 })
	time.Sleep(50 * time.Millisecond)
	if r := z.requests(); len(r) != 0 {
		t.Fatalf("requests = %v", r)
	}
}

// spyStore signals once ArchiveMonthsForCharacters has returned.
type spyStore struct {
	EnrichStore
	done chan struct{}
}

func (s *spyStore) ArchiveMonthsForCharacters(ctx context.Context, ids []int64, since time.Time) (map[int64][]store.YearMonth, error) {
	m, err := s.EnrichStore.ArchiveMonthsForCharacters(ctx, ids, since)
	select {
	case s.done <- struct{}{}:
	default:
	}
	return m, err
}

type fakeEnrichStore struct {
	months  map[int64][]store.YearMonth
	mu      sync.Mutex
	applied [][]store.EnrichedLabels
	errs    []string // SetIngestError calls as "banned:msg"
}

func (f *fakeEnrichStore) SetIngestError(_ context.Context, msg string, banned bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errs = append(f.errs, fmt.Sprintf("%v:%s", banned, msg))
	return nil
}

func (f *fakeEnrichStore) ArchiveMonthsForCharacters(_ context.Context, ids []int64, _ time.Time) (map[int64][]store.YearMonth, error) {
	return f.months, nil
}

func (f *fakeEnrichStore) ApplyEnrichedLabels(_ context.Context, items []store.EnrichedLabels) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.applied = append(f.applied, items)
	return []int64{5}, nil
}

func TestEnrichQueueDedup(t *testing.T) {
	e := NewEnricher(nil, &fakeEnrichStore{}, nil)
	e.Queue([]int64{1, 2, 1, 0})
	e.Queue([]int64{2, 3})
	if n := e.QueueLen(); n != 3 {
		t.Fatalf("len = %d", n)
	}
	ids := make([]int64, 0, 2100)
	for i := int64(100); i < 2200; i++ {
		ids = append(ids, i)
	}
	e.Queue(ids)
	if n := e.QueueLen(); n != 2000 {
		t.Fatalf("len after overflow = %d, want cap 2000", n)
	}
	// The newest scan is at the front; the oldest waiting IDs made room.
	if id, _ := e.pop(); id != 100 {
		t.Fatalf("head = %d, want 100 (newest scan first)", id)
	}
}

func popAll(e *Enricher) []int64 {
	var out []int64
	for {
		id, ok := e.pop()
		if !ok {
			return out
		}
		out = append(out, id)
	}
}

func TestEnrichNewestScanFirst(t *testing.T) {
	e := NewEnricher(nil, &fakeEnrichStore{}, nil)
	e.Queue([]int64{1, 2})
	e.Queue([]int64{3, 4})
	if got := popAll(e); !slices.Equal(got, []int64{3, 4, 1, 2}) {
		t.Fatalf("order = %v, want [3 4 1 2]", got)
	}
}

func TestEnrichQueueMovesUp(t *testing.T) {
	e := NewEnricher(nil, &fakeEnrichStore{}, nil)
	e.Queue([]int64{1, 2, 3})
	e.Queue([]int64{3})
	if got := popAll(e); !slices.Equal(got, []int64{3, 1, 2}) {
		t.Fatalf("order = %v, want [3 1 2]", got)
	}
}

func TestEnrichFullEvictsOldest(t *testing.T) {
	e := NewEnricher(nil, &fakeEnrichStore{}, nil)
	e.capacity = 3
	e.Queue([]int64{1, 2, 3})
	e.Queue([]int64{4})
	if n := e.QueueLen(); n != 3 {
		t.Fatalf("len = %d, want 3", n)
	}
	if got := popAll(e); !slices.Equal(got, []int64{4, 1, 2}) {
		t.Fatalf("order = %v, want [4 1 2]", got)
	}
	e.Queue([]int64{3}) // evicted earlier, so it can be queued again
	if got := popAll(e); !slices.Equal(got, []int64{3}) {
		t.Fatalf("re-queued = %v, want [3]", got)
	}
}

func TestEnrichPagesUntilShortPage(t *testing.T) {
	z := &zkillStub{pages: map[string][]zkill.APIKill{}}
	full := make([]zkill.APIKill, 200)
	for i := range full {
		full[i] = zkill.APIKill{KillmailID: int64(i + 1), ZKB: zkb("pvp")}
	}
	z.pages["7/2026/3/1"] = full
	z.pages["7/2026/3/2"] = []zkill.APIKill{{KillmailID: 999, ZKB: zkb("pvp")}}
	fs := &fakeEnrichStore{months: map[int64][]store.YearMonth{7: {{Year: 2026, Month: 3}}}}
	var mu sync.Mutex
	calls := 0
	e := NewEnricher(newEnrichClient(t, z), fs, func([]int64) { mu.Lock(); calls++; mu.Unlock() })
	e.Queue([]int64{7})
	runUntil(t, e, func() bool { mu.Lock(); defer mu.Unlock(); return calls == 2 })
	reqs := z.requests()
	if len(reqs) != 2 || !strings.HasSuffix(reqs[1], "/month/3/page/2/") {
		t.Fatalf("requests = %v", reqs)
	}
	if len(fs.applied) != 2 || len(fs.applied[0]) != 200 || len(fs.applied[1]) != 1 {
		t.Fatalf("applied batches wrong: %d", len(fs.applied))
	}
}

func TestEnrichRetriesAfterRateLimit(t *testing.T) {
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		first := n == 1
		mu.Unlock()
		if first {
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(429)
			return
		}
		_ = json.NewEncoder(w).Encode([]zkill.APIKill{{KillmailID: 1, ZKB: zkb("pvp")}})
	}))
	t.Cleanup(srv.Close)
	c := zkill.NewClient(zkill.Options{BaseR2Z2: srv.URL, BaseAPI: srv.URL, Sleep: func(ctx context.Context, d time.Duration) error { return nil }})
	fs := &fakeEnrichStore{months: map[int64][]store.YearMonth{7: {{Year: 2026, Month: 3}}}}
	var slept []time.Duration
	notified := make(chan struct{}, 1)
	e := NewEnricher(c, fs, func([]int64) { notified <- struct{}{} })
	e.SetClock(Clock{Sleep: func(ctx context.Context, d time.Duration) error { slept = append(slept, d); return nil }})
	e.Queue([]int64{7})
	runUntil(t, e, func() bool { return len(notified) == 1 })
	if len(slept) != 1 || slept[0] != 3*time.Second {
		t.Fatalf("slept = %v", slept)
	}
}

func TestEnrichStopsWhenBanned(t *testing.T) {
	z := &zkillStub{code: 403}
	fs := &fakeEnrichStore{months: map[int64][]store.YearMonth{7: {{Year: 2026, Month: 3}}, 8: {{Year: 2026, Month: 3}}}}
	e := NewEnricher(newEnrichClient(t, z), fs, nil)
	e.Queue([]int64{7, 8})
	done := make(chan error, 1)
	go func() { done <- e.Run(context.Background()) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop on ban")
	}
	if r := z.requests(); len(r) != 1 {
		t.Fatalf("requests = %v, want exactly 1", r)
	}
	fs.mu.Lock()
	errs := fs.errs
	fs.mu.Unlock()
	if len(errs) != 1 || !strings.HasPrefix(errs[0], "true:") {
		t.Fatalf("ban not recorded: %v", errs)
	}
	e.Queue([]int64{9})
	if e.QueueLen() != 0 {
		t.Fatal("queue accepts work after ban")
	}
}

func TestEnrichNotifiesHub(t *testing.T) {
	s := store.NewTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if _, err := s.UpsertKillmails(ctx, []killmail.Killmail{
		enrichKM(1, now.Add(-time.Hour), killmail.SourceArchive, nil, 11, 12),
	}); err != nil {
		t.Fatal(err)
	}
	z := &zkillStub{pages: map[string][]zkill.APIKill{
		fmt.Sprintf("11/%d/%d/1", now.Year(), int(now.Month())): {{KillmailID: 1, ZKB: zkb("pvp")}},
	}}
	got := make(chan []int64, 1)
	e := NewEnricher(newEnrichClient(t, z), s, func(ids []int64) { got <- ids })
	e.Queue([]int64{11})
	runUntil(t, e, func() bool { return len(got) == 1 })
	// All attackers of the changed kill are reported, not only the queued one.
	if ids := <-got; !slices.Equal(ids, []int64{11, 12}) {
		t.Fatalf("ids = %v", ids)
	}
}

func TestEnrichCooldown(t *testing.T) {
	fs := &fakeEnrichStore{months: map[int64][]store.YearMonth{}}
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	e := NewEnricher(nil, fs, nil)
	e.SetClock(Clock{Now: func() time.Time { mu.Lock(); defer mu.Unlock(); return now }})
	e.Queue([]int64{7})
	runUntil(t, e, func() bool { return e.QueueLen() == 0 && e.attempted(7) })
	e.Queue([]int64{7})
	if e.QueueLen() != 0 {
		t.Fatal("character re-queued inside the cooldown")
	}
	mu.Lock()
	now = now.Add(61 * time.Minute)
	mu.Unlock()
	e.Queue([]int64{7})
	if e.QueueLen() != 1 {
		t.Fatal("character not queued after the cooldown")
	}
}

// A capsuleer being enriched right now is not queued again by a new scan:
// that would run a second full pass straight after the first.
func TestEnrichSkipsInFlight(t *testing.T) {
	e := NewEnricher(nil, &fakeEnrichStore{}, nil)
	e.Queue([]int64{1})
	if id, ok := e.pop(); !ok || id != 1 {
		t.Fatalf("pop = %d, %v", id, ok)
	}
	e.Queue([]int64{1, 2})
	if got := popAll(e); !slices.Equal(got, []int64{2}) {
		t.Fatalf("queued while 1 is in flight = %v, want [2]", got)
	}
	// A failed attempt sets no cooldown: once it ends, 1 can be queued again.
	e.finished(1, false)
	e.Queue([]int64{1})
	if got := popAll(e); !slices.Equal(got, []int64{1}) {
		t.Fatalf("after a failed attempt = %v, want [1]", got)
	}
	// A finished attempt starts the cooldown.
	e.finished(1, true)
	e.Queue([]int64{1})
	if n := e.QueueLen(); n != 0 {
		t.Fatalf("queue after a finished attempt = %d, want 0 (cooldown)", n)
	}
}

// Moving waiting capsuleers up changes nothing the worker needs to know, so
// it is not woken; a newly added capsuleer wakes it.
func TestEnrichWakesOnlyForNewWork(t *testing.T) {
	e := NewEnricher(nil, &fakeEnrichStore{}, nil)
	e.Queue([]int64{1, 2})
	<-e.wake
	e.Queue([]int64{2})
	if len(e.wake) != 0 {
		t.Fatal("woken for a move up")
	}
	e.Queue([]int64{3})
	if len(e.wake) != 1 {
		t.Fatal("not woken for a new capsuleer")
	}
}

// One scan bigger than the whole queue keeps its first capsuleers (the top
// of local) and drops the rest of itself along with everything older.
func TestEnrichHugeScanKeepsItsHead(t *testing.T) {
	e := NewEnricher(nil, &fakeEnrichStore{}, nil)
	e.capacity = 3
	e.Queue([]int64{9})
	e.Queue([]int64{1, 2, 3, 4, 5})
	if got := popAll(e); !slices.Equal(got, []int64{1, 2, 3}) {
		t.Fatalf("queue = %v, want [1 2 3]", got)
	}
	e.Queue([]int64{4, 9})
	if got := popAll(e); !slices.Equal(got, []int64{4, 9}) {
		t.Fatalf("dropped capsuleers can be queued again: got %v, want [4 9]", got)
	}
}
