package web

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/Coop25/eve-threat-server/internal/scan"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Coop25/eve-threat-server/internal/esi"
	"github.com/Coop25/eve-threat-server/internal/store"
)

type fakeHealth struct {
	mu         sync.Mutex
	status     store.IngestStatus
	newest     *time.Time
	done, tot  int
	counts     map[string]int
	recheck    int
	holes      []store.Hole
	holesSince time.Time
	labelCalls int
	labelErr   error
	labelHold  chan struct{} // when set, LabelMatchRate blocks until closed
	affBefore  time.Time
	cache      store.CacheCounts
	kstats     store.KillmailStats
	kSince     time.Time
}

func (f *fakeHealth) CacheCounts(context.Context) (store.CacheCounts, error) { return f.cache, nil }
func (f *fakeHealth) KillmailStats(_ context.Context, since time.Time) (store.KillmailStats, error) {
	f.mu.Lock()
	f.kSince = since
	f.mu.Unlock()
	return f.kstats, nil
}

func (f *fakeHealth) IngestStatus(context.Context) (store.IngestStatus, error) {
	return f.status, nil
}
func (f *fakeHealth) NewestKillTime(context.Context) (time.Time, bool, error) {
	if f.newest == nil {
		return time.Time{}, false, nil
	}
	return *f.newest, true, nil
}
func (f *fakeHealth) BackfillProgress(context.Context) (int, int, error) { return f.done, f.tot, nil }
func (f *fakeHealth) BackfillStatusCounts(context.Context) (map[string]int, error) {
	return f.counts, nil
}
func (f *fakeHealth) BackfillRechecking(context.Context) (int, error) { return f.recheck, nil }
func (f *fakeHealth) CoverageHolesAt(_ context.Context, since, _ time.Time) ([]store.Hole, error) {
	f.mu.Lock()
	f.holesSince = since
	f.mu.Unlock()
	return f.holes, nil
}
func (f *fakeHealth) LabelMatchRate(context.Context, time.Time) (float64, float64, int, int, error) {
	f.mu.Lock()
	f.labelCalls++
	hold, err := f.labelHold, f.labelErr
	f.mu.Unlock()
	if hold != nil {
		<-hold
	}
	return 0.97, 0.88, 120, 340, err
}

func (f *fakeHealth) AffiliationAges(_ context.Context, before time.Time) (int, int, time.Time, bool, error) {
	f.mu.Lock()
	f.affBefore = before
	f.mu.Unlock()
	return 50000, 1200, time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC), true, nil
}

type fakeRefresher esi.RefreshStatus

func (r fakeRefresher) Status() esi.RefreshStatus { return esi.RefreshStatus(r) }

func (f *fakeHealth) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.labelCalls
}

type fakeQueue int

func (q fakeQueue) QueueLen() int { return int(q) }

type fakeBan struct {
	banned bool
	reason string
}

func (b fakeBan) Banned() (bool, string) { return b.banned, b.reason }

type healthEnv struct {
	*env
	now    *time.Time
	health *fakeHealth
	admin  *client
	srv2   *Server
}

// newHealthEnv serves the app with a fake health source and a controllable clock.
func newHealthEnv(t *testing.T, enr QueueLener, zk BanReporter, opts ...func(*Deps)) *healthEnv {
	t.Helper()
	e := newEnv(t)
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	h := &healthEnv{env: e, now: &now, health: &fakeHealth{}}
	d := e.deps
	d.Health, d.Enricher, d.ZKill = h.health, enr, zk
	d.Now = func() time.Time { return *h.now }
	for _, o := range opts {
		o(&d)
	}
	d.Static = fstest.MapFS{
		"index.html": {Data: []byte("<title>index</title>")}, "admin.html": {Data: []byte("<title>admin</title>")},
		"profile.html": {Data: []byte("<title>profile</title>")},
	}
	h.srv2 = NewServer(d)
	ts := httptest.NewServer(h.srv2)
	t.Cleanup(ts.Close)
	e.app = ts
	h.admin = e.newClient()
	h.admin.login(adminID)
	return h
}

func (h *healthEnv) get() map[string]any {
	h.t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(h.admin.mustStatus(200, "GET", "/api/admin/health", "")), &out); err != nil {
		h.t.Fatal(err)
	}
	return out
}

// waitLabels polls until the background label computation has landed.
func (h *healthEnv) waitLabels() map[string]any {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := h.get()
		if got["labels"] != nil {
			return got
		}
		if time.Now().After(deadline) {
			h.t.Fatal("label stats never computed")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestAdminHealthShape(t *testing.T) {
	h := newHealthEnv(t, fakeQueue(7), nil)
	newest := h.now.Add(-90 * time.Second)
	succ := h.now.Add(-time.Minute)
	h.health.status = store.IngestStatus{HasCheckpoint: true, Seq: 12345, LastSuccess: &succ, LastError: "boom"}
	h.health.newest = &newest
	h.health.done, h.health.tot = 300, 365
	h.health.counts = map[string]int{"partial": 2, "unavailable": 1, "failed": 3}
	h.health.recheck = 4
	h.health.holes = []store.Hole{
		{Kind: "gap", Start: h.now.Add(-48 * time.Hour), End: h.now.Add(-30 * time.Hour)},
		{Kind: "day", Start: h.now.Add(-4 * time.Hour), End: h.now.Add(-time.Hour), Status: "missing"},
	}

	first := h.get()
	if first["labels"] != nil || first["labels_computing"] != true {
		t.Fatalf("cold labels = %v computing=%v, want null and computing", first["labels"], first["labels_computing"])
	}
	got := h.waitLabels()
	live := got["live"].(map[string]any)
	if live["checkpoint"] != float64(12345) || live["lag_seconds"] != float64(90) || live["error"] != "boom" ||
		live["banned"] != false || live["last_kill_time"] == nil || live["ban_reason"] != "" {
		t.Fatalf("live = %v", live)
	}
	bf := got["backfill"].(map[string]any)
	if bf["done"] != float64(300) || bf["total"] != float64(365) || bf["partial"] != float64(2) ||
		bf["unavailable"] != float64(1) || bf["failed"] != float64(3) || bf["rechecking"] != float64(4) {
		t.Fatalf("backfill = %v", bf)
	}
	// Admin reports the same holes the scans use: open gaps, days without
	// data and a stalled live feed, over the last year.
	gaps := got["gaps"].([]any)
	if len(gaps) != 2 || gaps[0].(map[string]any)["from"] == nil || gaps[0].(map[string]any)["to"] == nil ||
		gaps[0].(map[string]any)["kind"] != "gap" || gaps[1].(map[string]any)["kind"] != "day" {
		t.Fatalf("gaps = %v", gaps)
	}
	h.health.mu.Lock()
	since := h.health.holesSince
	h.health.mu.Unlock()
	if want := h.now.AddDate(0, 0, -365); !since.Equal(want) {
		t.Fatalf("holes since %v, want %v", since, want)
	}
	lb := got["labels"].(map[string]any)
	if lb["ganked_match"] != 0.97 || lb["padding_match"] != 0.88 || lb["ganked_sample"] != float64(120) ||
		lb["padding_sample"] != float64(340) || lb["sample"] != float64(460) {
		t.Fatalf("labels = %v", lb)
	}
	// Padding is 88% over 340 kills: cards warn. (Ganks: 120 kills is too few.)
	if lb["cards_warn"] != true {
		t.Fatalf("cards_warn = %v, want true", lb["cards_warn"])
	}
	if lb["warn_below"] != scan.LabelWarnBelow {
		t.Fatalf("warn_below = %v, want %v", lb["warn_below"], scan.LabelWarnBelow)
	}
	if got["enrichment"].(map[string]any)["queued"] != float64(7) {
		t.Fatalf("enrichment = %v", got["enrichment"])
	}

	// No kills yet: lag is null, not 0; no enricher: queue is 0, no panic.
	h2 := newHealthEnv(t, (*fakeQueuePtr)(nil), (*fakeBanPtr)(nil))
	live2 := h2.get()["live"].(map[string]any)
	if v, present := live2["lag_seconds"]; !present || v != nil {
		t.Fatalf("lag with no kills = %v (present %v)", v, present)
	}
	if h2.get()["enrichment"].(map[string]any)["queued"] != float64(0) {
		t.Fatal("typed-nil enricher should report 0")
	}
	if got, _ := h2.admin.do("GET", "/api/admin/health", ""); got != 200 {
		t.Fatalf("status = %d", got)
	}
}

type fakeQueuePtr struct{}

func (*fakeQueuePtr) QueueLen() int { panic("nil enricher called") }

type fakeBanPtr struct{}

func (*fakeBanPtr) Banned() (bool, string) { panic("nil client called") }

func TestAdminHealthShowsBan(t *testing.T) {
	// The stored flag alone.
	h := newHealthEnv(t, nil, nil)
	h.health.status = store.IngestStatus{Banned: true, BanReason: "403 ACCESS DENIED from R2Z2"}
	live := h.get()["live"].(map[string]any)
	if live["banned"] != true || live["ban_reason"] != "403 ACCESS DENIED from R2Z2" {
		t.Fatalf("stored ban = %v", live)
	}
	// The live client's flag, even when nothing is stored yet.
	h = newHealthEnv(t, nil, fakeBan{banned: true, reason: "zkill blocked us"})
	live = h.get()["live"].(map[string]any)
	if live["banned"] != true || live["ban_reason"] != "zkill blocked us" {
		t.Fatalf("client ban = %v", live)
	}
	// Admins only.
	user := h.signedIn(h.admin, userID)
	user.mustStatus(403, "GET", "/api/admin/health", "")
	h.newClient().mustStatus(401, "GET", "/api/admin/health", "")
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAdminHealthCachesLabelStats(t *testing.T) {
	h := newHealthEnv(t, nil, nil)
	h.waitLabels()
	h.get()
	if n := h.health.calls(); n != 1 {
		t.Fatalf("label computations = %d, want 1 within the TTL", n)
	}
	// Expired: the stale stats are served at once while one refresh runs.
	*h.now = h.now.Add(labelStatsTTL + time.Second)
	if got := h.get(); got["labels"] == nil {
		t.Fatal("stale labels dropped while refreshing")
	}
	waitFor(t, "refresh", func() bool { return h.health.calls() == 2 })
	// A failing refresh keeps serving the stale stats.
	waitFor(t, "refresh to finish", func() bool { return !h.labelsInflight() })
	*h.now = h.now.Add(labelStatsTTL + time.Second)
	h.health.mu.Lock()
	h.health.labelErr = errors.New("db down")
	h.health.mu.Unlock()
	if lb := h.get()["labels"]; lb == nil {
		t.Fatal("stale labels dropped on error")
	}
	waitFor(t, "failing refresh", func() bool { return h.health.calls() == 3 })
	waitFor(t, "failing refresh to finish", func() bool { return !h.labelsInflight() })
	if lb := h.get()["labels"]; lb == nil {
		t.Fatal("stale labels dropped after failed refresh")
	}
}

// labelsInflight reports whether a background label refresh is running.
func (h *healthEnv) labelsInflight() bool {
	c := &h.srv2.labels
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.inflight
}

func TestAdminHealthSlowLabelStatsDoNotBlock(t *testing.T) {
	h := newHealthEnv(t, nil, fakeBan{banned: true, reason: "blocked"})
	h.health.labelHold = make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := h.newClient()
			c.login(adminID)
			var out map[string]any
			if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/admin/health", "")), &out); err != nil {
				t.Error(err)
				return
			}
			if out["labels"] != nil || out["labels_computing"] != true || out["live"].(map[string]any)["banned"] != true {
				t.Errorf("response while computing = %v", out)
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done: // answered while LabelMatchRate is still blocked
	case <-time.After(5 * time.Second):
		close(h.health.labelHold)
		t.Fatal("health responses waited on the label computation")
	}
	waitFor(t, "refresh start", func() bool { return h.health.calls() >= 1 })
	if n := h.health.calls(); n != 1 {
		t.Fatalf("label computations in flight = %d, want 1", n)
	}
	close(h.health.labelHold)
	got := h.waitLabels()
	if got["labels_computing"] != false || got["labels"].(map[string]any)["ganked_match"] != 0.97 {
		t.Fatalf("after compute = %v", got)
	}
	if n := h.health.calls(); n != 1 {
		t.Fatalf("label computations = %d, want 1", n)
	}
}

func TestAdminEndAnyChannel(t *testing.T) {
	h := newHealthEnv(t, nil, nil)
	owner := h.signedIn(h.admin, userID)
	member := h.signedIn(h.admin, otherID)
	id, token := owner.share()
	if code, _ := member.openLink(token); code != http.StatusFound {
		t.Fatalf("join = %d", code)
	}
	ownerStream, memberStream := owner.openStream(), member.openStream()

	var list struct {
		Channels []channelJSON `json:"channels"`
	}
	if err := json.Unmarshal([]byte(h.admin.mustStatus(200, "GET", "/api/admin/channels", "")), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Channels) != 1 || list.Channels[0].ID != id || list.Channels[0].OwnerID != userID || list.Channels[0].MemberCount != 2 {
		t.Fatalf("channels = %+v", list.Channels)
	}

	owner.mustStatus(403, "POST", "/api/admin/channels/"+id+"/end", "")
	owner.mustStatus(403, "GET", "/api/admin/channels", "")
	h.admin.mustStatus(204, "POST", "/api/admin/channels/"+id+"/end", "")
	for _, st := range []*stream{ownerStream, memberStream} {
		if evs := st.closed(); len(evs) != 1 || evs[0].typ != "session_changed" {
			t.Fatalf("events after admin end = %+v", evs)
		}
	}
	if cur := owner.current(); cur.Shared {
		t.Fatalf("owner still in channel: %+v", cur)
	}
	if cur := member.current(); cur.Shared {
		t.Fatalf("member still in channel: %+v", cur)
	}
	h.admin.mustStatus(404, "POST", "/api/admin/channels/"+id+"/end", "")
	if out := h.admin.mustStatus(200, "GET", "/api/admin/channels", ""); !strings.Contains(out, `"channels":[]`) {
		t.Fatalf("channels after end = %s", out)
	}
}

func TestProfileAndAdminPages(t *testing.T) {
	h := newHealthEnv(t, nil, nil)
	if out := h.admin.mustStatus(200, "GET", "/admin", ""); !strings.Contains(out, "admin") {
		t.Fatalf("/admin = %q", out)
	}
	if out := h.admin.mustStatus(200, "GET", "/profile", ""); !strings.Contains(out, "profile") {
		t.Fatalf("/profile = %q", out)
	}
	user := h.signedIn(h.admin, userID)
	user.mustStatus(403, "GET", "/admin", "")
	user.mustStatus(200, "GET", "/profile", "")
	anon := h.newClient()
	for _, p := range []string{"/admin", "/profile"} {
		if code, _ := anon.do("GET", p, ""); code != http.StatusFound {
			t.Fatalf("anonymous %s = %d, want redirect", p, code)
		}
	}
}

// With the cards' own label quality wired in, cards_warn says what cards
// actually do, even when the admin's measurement differs.
func TestAdminHealthCardsWarnFollowsCards(t *testing.T) {
	var q atomic.Pointer[scan.LabelQuality]
	q.Store(&scan.LabelQuality{}) // cards have no measurement yet: they don't warn
	h := newHealthEnv(t, (*fakeQueuePtr)(nil), (*fakeBanPtr)(nil), func(d *Deps) {
		d.LabelQuality = func() scan.LabelQuality { return *q.Load() }
	})
	lb := h.waitLabels()["labels"].(map[string]any)
	if lb["cards_warn"] != false {
		t.Fatalf("cards_warn = %v, want false (cards have no measurement)", lb["cards_warn"])
	}
	q.Store(&scan.LabelQuality{GankedMatch: 0.5, GankedSample: 1000})
	if got := h.get()["labels"].(map[string]any)["cards_warn"]; got != true {
		t.Fatalf("cards_warn = %v, want true", got)
	}
}

func TestAdminHealthAffiliations(t *testing.T) {
	off := newHealthEnv(t, nil, nil)
	if got := off.get(); got["affiliations"] != nil {
		t.Fatalf("refresh off: affiliations = %v, want null", got["affiliations"])
	}

	next := time.Date(2026, 12, 11, 12, 7, 0, 0, time.UTC)
	ref := fakeRefresher{Batch: 1000, MinWait: 5 * time.Minute, MaxWait: 20 * time.Minute, StaleAfter: 24 * time.Hour, MinAge: time.Hour,
		NextWave: next, LastChecked: 0, Failures: 2, LastError: "esi: HTTP 502", Checked: 3000,
		Offline: "ESI status answered HTTP 503"}
	h := newHealthEnv(t, nil, nil, func(d *Deps) { d.Affiliations = ref })
	a, ok := h.get()["affiliations"].(map[string]any)
	if !ok {
		t.Fatal("affiliations missing")
	}
	for k, want := range map[string]any{
		"total": 50000.0, "stale": 1200.0, "oldest": "2026-12-09T00:00:00Z", "stale_after_seconds": 86400.0, "min_age_seconds": 3600.0,
		"batch": 1000.0, "min_wait_seconds": 300.0, "max_wait_seconds": 1200.0, "next_wave": "2026-12-11T12:07:00Z",
		"last_wave": nil, "last_checked": 0.0, "last_error": "esi: HTTP 502", "failures": 2.0, "checked": 3000.0,
		"offline": "ESI status answered HTTP 503",
	} {
		if a[k] != want {
			t.Errorf("%s = %v, want %v", k, a[k], want)
		}
	}
	h.health.mu.Lock()
	defer h.health.mu.Unlock()
	if want := h.now.Add(-24 * time.Hour); !h.health.affBefore.Equal(want) {
		t.Fatalf("stale cutoff %v, want %v", h.health.affBefore, want)
	}
}

type fakeFeedNames esi.FeedNameStatus

func (f fakeFeedNames) Status() esi.FeedNameStatus { return esi.FeedNameStatus(f) }

func TestAdminHealthFeedNames(t *testing.T) {
	off := newHealthEnv(t, nil, nil)
	if got := off.get(); got["feed_names"] != nil {
		t.Fatalf("not wired: feed_names = %v, want null", got["feed_names"])
	}
	last := time.Date(2026, 12, 16, 12, 0, 5, 0, time.UTC)
	fn := fakeFeedNames{Lookups: 40, Saved: 900, Invalid: 2, BadIDs: 1, Skipped: 3, Failures: 1, LastError: "esi: HTTP 502", LastLookup: last}
	h := newHealthEnv(t, nil, nil, func(d *Deps) { d.FeedNames = fn })
	got, ok := h.get()["feed_names"].(map[string]any)
	if !ok {
		t.Fatal("feed_names missing")
	}
	for k, want := range map[string]any{
		"lookups": 40.0, "saved": 900.0, "invalid": 2.0, "bad_ids": 1.0, "skipped": 3.0, "failures": 1.0,
		"last_error": "esi: HTTP 502", "last_lookup": "2026-12-16T12:00:05Z",
	} {
		if got[k] != want {
			t.Errorf("%s = %v, want %v", k, got[k], want)
		}
	}
	none := newHealthEnv(t, nil, nil, func(d *Deps) { d.FeedNames = fakeFeedNames{} })
	if g := none.get()["feed_names"].(map[string]any); g["last_lookup"] != nil {
		t.Fatalf("no lookup yet: last_lookup = %v", g["last_lookup"])
	}
}

type fakeESIStats esi.ClientStats

func (f fakeESIStats) Stats() esi.ClientStats { return esi.ClientStats(f) }

func TestAdminHealthCacheDatabaseAndESI(t *testing.T) {
	oldest := time.Date(2025, 12, 12, 0, 0, 0, 0, time.UTC)
	resets := time.Date(2026, 12, 11, 12, 0, 41, 0, time.UTC)
	h := newHealthEnv(t, nil, nil, func(d *Deps) {
		d.ESI = fakeESIStats{OK: 2310, ClientErrors: 3, ServerErrors: 1, NoResponse: 2, BudgetRemain: 98, BudgetResets: resets, BudgetKnown: true}
	})
	h.health.cache = store.CacheCounts{Characters: 48213, Corporations: 6902, Alliances: 1140, Unclassified: 37}
	h.health.kstats = store.KillmailStats{Estimate: 8400000, Since: 12840, Oldest: oldest, HasOldest: true, DBBytes: 6 << 30}
	got := h.get()
	want := map[string]map[string]any{
		"cache":    {"characters": 48213.0, "corporations": 6902.0, "alliances": 1140.0, "unclassified": 37.0},
		"database": {"killmails_estimate": 8400000.0, "last_24h": 12840.0, "oldest": "2025-12-12T00:00:00Z", "size_bytes": float64(6 << 30)},
		"esi": {"ok": 2310.0, "client_errors": 3.0, "server_errors": 1.0, "no_response": 2.0, "budget_remain": 98.0,
			"budget_resets": "2026-12-11T12:00:41Z", "paused": false},
	}
	for section, fields := range want {
		m, ok := got[section].(map[string]any)
		if !ok {
			t.Fatalf("%s missing: %v", section, got[section])
		}
		for k, v := range fields {
			if m[k] != v {
				t.Errorf("%s.%s = %v, want %v", section, k, m[k], v)
			}
		}
	}
	h.health.mu.Lock()
	since := h.health.kSince
	h.health.mu.Unlock()
	if !since.Equal(h.now.Add(-24 * time.Hour)) {
		t.Fatalf("last 24h counted from %v", since)
	}

	bare := newHealthEnv(t, nil, nil)
	g := bare.get()
	if g["esi"] != nil {
		t.Fatalf("no ESI reporter: esi = %v", g["esi"])
	}
	db := g["database"].(map[string]any)
	if db["oldest"] != nil || db["killmails_estimate"] != nil {
		t.Fatalf("empty database = %v", db)
	}
	withESI := newHealthEnv(t, nil, nil, func(d *Deps) { d.ESI = fakeESIStats{} })
	if b := withESI.get()["esi"].(map[string]any); b["budget_remain"] != nil || b["budget_resets"] != nil {
		t.Fatalf("unknown budget = %v", b)
	}
}
