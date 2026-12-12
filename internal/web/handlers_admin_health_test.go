package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
)

type fakeHealth struct {
	mu         sync.Mutex
	status     store.IngestStatus
	newest     *time.Time
	done, tot  int
	counts     map[string]int
	gaps       []store.Gap
	labelCalls int
	labelErr   error
	labelHold  chan struct{} // when set, LabelMatchRate blocks until closed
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
func (f *fakeHealth) OpenGaps(context.Context) ([]store.Gap, error) { return f.gaps, nil }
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
}

// newHealthEnv serves the app with a fake health source and a controllable clock.
func newHealthEnv(t *testing.T, enr QueueLener, zk BanReporter) *healthEnv {
	t.Helper()
	e := newEnv(t)
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	h := &healthEnv{env: e, now: &now, health: &fakeHealth{}}
	d := e.deps
	d.Health, d.Enricher, d.ZKill = h.health, enr, zk
	d.Now = func() time.Time { return *h.now }
	d.Static = fstest.MapFS{
		"index.html": {Data: []byte("<title>index</title>")}, "admin.html": {Data: []byte("<title>admin</title>")},
		"profile.html": {Data: []byte("<title>profile</title>")},
	}
	ts := httptest.NewServer(NewServer(d))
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

func TestAdminHealthShape(t *testing.T) {
	h := newHealthEnv(t, fakeQueue(7), nil)
	newest := h.now.Add(-90 * time.Second)
	succ := h.now.Add(-time.Minute)
	h.health.status = store.IngestStatus{HasCheckpoint: true, Seq: 12345, LastSuccess: &succ, LastError: "boom"}
	h.health.newest = &newest
	h.health.done, h.health.tot = 300, 365
	h.health.counts = map[string]int{"partial": 2, "unavailable": 1, "failed": 3}
	h.health.gaps = []store.Gap{{Start: h.now.Add(-48 * time.Hour), End: h.now.Add(-30 * time.Hour)}}

	got := h.get()
	live := got["live"].(map[string]any)
	if live["checkpoint"] != float64(12345) || live["lag_seconds"] != float64(90) || live["error"] != "boom" ||
		live["banned"] != false || live["last_kill_time"] == nil || live["ban_reason"] != "" {
		t.Fatalf("live = %v", live)
	}
	bf := got["backfill"].(map[string]any)
	if bf["done"] != float64(300) || bf["total"] != float64(365) || bf["partial"] != float64(2) ||
		bf["unavailable"] != float64(1) || bf["failed"] != float64(3) {
		t.Fatalf("backfill = %v", bf)
	}
	gaps := got["gaps"].([]any)
	if len(gaps) != 1 || gaps[0].(map[string]any)["from"] == nil || gaps[0].(map[string]any)["to"] == nil {
		t.Fatalf("gaps = %v", gaps)
	}
	lb := got["labels"].(map[string]any)
	if lb["ganked_match"] != 0.97 || lb["padding_match"] != 0.88 || lb["ganked_sample"] != float64(120) ||
		lb["padding_sample"] != float64(340) || lb["sample"] != float64(460) {
		t.Fatalf("labels = %v", lb)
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

func TestAdminHealthCachesLabelStats(t *testing.T) {
	h := newHealthEnv(t, nil, nil)
	h.get()
	h.get()
	if n := h.health.calls(); n != 1 {
		t.Fatalf("label computations = %d, want 1 within the TTL", n)
	}
	*h.now = h.now.Add(labelStatsTTL + time.Second)
	h.get()
	if n := h.health.calls(); n != 2 {
		t.Fatalf("label computations after TTL = %d, want 2", n)
	}
	// A failing recompute keeps serving the stale stats.
	*h.now = h.now.Add(labelStatsTTL + time.Second)
	h.health.labelErr = errors.New("db down")
	if lb := h.get()["labels"]; lb == nil {
		t.Fatal("stale labels dropped on error")
	}
}

func TestAdminHealthLabelStatsNeverConcurrent(t *testing.T) {
	h := newHealthEnv(t, nil, nil)
	h.health.labelHold = make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := h.newClient()
			c.login(adminID)
			c.mustStatus(200, "GET", "/api/admin/health", "")
		}()
	}
	time.Sleep(300 * time.Millisecond)
	close(h.health.labelHold)
	wg.Wait()
	if n := h.health.calls(); n != 1 {
		t.Fatalf("label computations = %d, want 1 shared by concurrent requests", n)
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
