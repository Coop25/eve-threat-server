package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Coop25/eve-threat-server/internal/activity"
	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	sysThera   = int32(31000005)
	sysUnknown = int32(39999999)

	askJita = `{"systems":[30000142]}`
)

// newActivityEnv is newEnv with static data these tests can count kills on.
// It returns the signed-in super-admin.
func newActivityEnv(t *testing.T) (*env, *client) {
	t.Helper()
	e := newEnv(t)
	if err := e.st.ReplaceStatic(context.Background(), "activity", []store.StaticSystem{
		{ID: sysThera, Name: "Thera", Security: -0.99},
		{ID: sysJita, Name: "Jita", Security: 0.9},
	}, nil, nil, []store.StaticType{
		{ID: 587, Name: "Rifter", GroupID: 25, CategoryID: 6, GroupName: "Frigate"},
		{ID: 11192, Name: "Buzzard", GroupID: 830, CategoryID: 6, GroupName: "Covert Ops"},
		{ID: 670, Name: "Capsule", GroupID: 29, CategoryID: 6, GroupName: "Capsule"},
	}); err != nil {
		t.Fatal(err)
	}
	admin := e.newClient()
	admin.login(adminID)
	return e, admin
}

// useActivity restarts the app on another activity store and time limit.
func (e *env) useActivity(st ActivityStore, timeout time.Duration) {
	e.t.Helper()
	e.deps.Activity = st
	e.srv = NewServer(e.deps)
	e.srv.activityTimeout = timeout
	e.app = httptest.NewServer(e.srv)
	e.t.Cleanup(e.app.Close)
}

// activityRequest is a kill activity request with no cookies.
func activityRequest(base, token, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, base+"/api/v1/systems/activity", strings.NewReader(body))
	req.RequestURI = "" // so that a client can send it too
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req
}

func (e *env) activityPost(token, body string) (int, http.Header, string) {
	e.t.Helper()
	resp, err := http.DefaultClient.Do(activityRequest(e.app.URL, token, body))
	if err != nil {
		e.t.Error(err) // not Fatal: some tests call this from other goroutines
		return 0, http.Header{}, ""
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(b)
}

func (e *env) mustActivity(want int, token, body string) string {
	e.t.Helper()
	got, hdr, out := e.activityPost(token, body)
	if got != want {
		e.t.Fatalf("activity = %d, want %d (%s)", got, want, out)
	}
	if cc := hdr.Get("Cache-Control"); cc != "no-store" {
		e.t.Fatalf("Cache-Control = %q", cc)
	}
	if ra := hdr.Get("Retry-After"); (ra == "5") != (want == 503) {
		e.t.Fatalf("%d with Retry-After = %q", got, ra)
	}
	return out
}

func (e *env) activityOK(token, body string) activity.Response {
	e.t.Helper()
	var v activity.Response
	if err := json.Unmarshal([]byte(e.mustActivity(200, token, body)), &v); err != nil {
		e.t.Fatal(err)
	}
	return v
}

// captureLog collects the log until the test ends. Read it only once whatever
// may log has finished.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(old) })
	return &buf
}

// activityFunc is an ActivityStore made of a function.
type activityFunc func(ctx context.Context, systems []int32) (store.ActivitySnapshot, error)

func (f activityFunc) SystemActivity(ctx context.Context, systems []int32, _, _ time.Time) (store.ActivitySnapshot, error) {
	return f(ctx, systems)
}

func TestActivityAnswer(t *testing.T) {
	e, admin := newActivityEnv(t)
	now := time.Date(2026, 12, 23, 20, 0, 0, 5e8, time.UTC)
	e.freeze(now)
	at := now.Add(-2 * time.Hour)
	if _, err := e.st.UpsertKillmails(context.Background(), []killmail.Killmail{{
		ID: 7, Hash: "h", Time: at, SystemID: sysThera, Labels: []string{}, LabelSource: killmail.SourceLive,
		Victim: killmail.Victim{ShipTypeID: 11192}, AttackerCount: 2,
		Attackers: []killmail.Attacker{
			{CharacterID: 11, CorporationID: 110, ShipTypeID: 587},
			{CharacterID: 12, CorporationID: 120, AllianceID: 1200, ShipTypeID: 587, FinalBlow: true},
		},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.MarkCaughtUp(context.Background(), now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	plain, _ := mintTokenWith(t, admin, "map", false, true)
	// A system asked for twice is listed once, where it was first.
	out := e.mustActivity(200, plain, `{"systems":[31000005,30000142,39999999,31000005],"window_hours":168}`)

	var got activity.Response
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	second := now.Truncate(time.Second)
	caughtUp, killed := second.Add(-time.Minute), second.Add(-2*time.Hour)
	one := activity.Count{Ships: 1}
	thera := activity.System{
		SystemID: sysThera, Known: true,
		Kills:      activity.Windows{Last24h: one, Last7d: one},
		Categories: activity.Categories{Other: 1}, GangSizes: activity.GangSizes{Small: 1},
		LastKillAt:       &killed,
		TopAttackerShips: []activity.TopShip{{Kind: "ship_group", ID: 25, Name: "Frigate", Count: 1}},
		Recent: []activity.Recent{{KillmailID: 7, At: killed, VictimShipTypeID: 11192, VictimShipName: "Buzzard",
			AttackerCount: 2, AttackerCorpID: 120, AttackerAllianceID: 1200, Category: "other"}},
	}
	thera.KillsByHour[18] = 1
	quiet := func(id int32, known bool) activity.System {
		return activity.System{SystemID: id, Known: known, TopAttackerShips: []activity.TopShip{}, Recent: []activity.Recent{}}
	}
	want := activity.Response{
		GeneratedAt: second, WindowHours: 168,
		Coverage: activity.Coverage{Live: true, CaughtUpAt: &caughtUp}, // no day is backfilled
		Systems:  []activity.System{thera, quiet(sysJita, true), quiet(sysUnknown, false)},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("answer = %s\nwant %+v", out, want)
	}

	// The names, at every level.
	var raw map[string]any
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatal(err)
	}
	keys := func(what string, v any, want ...string) map[string]any {
		t.Helper()
		m, _ := v.(map[string]any)
		slices.Sort(want)
		if got := slices.Sorted(maps.Keys(m)); !slices.Equal(got, want) {
			t.Fatalf("%s keys = %v, want %v", what, got, want)
		}
		return m
	}
	keys("answer", raw, "generated_at", "window_hours", "coverage", "systems")
	keys("coverage", raw["coverage"], "complete", "live", "caught_up_at")
	for i, v := range raw["systems"].([]any) {
		sys := keys("system", v, "system_id", "known", "kills", "categories", "gang_sizes", "last_kill_at",
			"kills_by_hour", "top_attacker_ships", "recent_kills")
		for _, w := range keys("kills", sys["kills"], "last_1h", "last_24h", "last_7d") {
			keys("window", w, "ships", "pods")
		}
		keys("categories", sys["categories"], "hunter", "pve_victim", "fleet", "gank", "structure", "other", "unclassified")
		keys("gang sizes", sys["gang_sizes"], "solo", "small", "medium", "large")
		if i == 0 {
			keys("top ship", sys["top_attacker_ships"].([]any)[0], "kind", "id", "name", "count")
			keys("recent kill", sys["recent_kills"].([]any)[0], "killmail_id", "at", "victim_ship_type_id", "victim_ship_name",
				"attacker_count", "attacker_corp_id", "attacker_alliance_id", "category")
		}
	}
	for _, s := range []string{`"generated_at":"2026-12-23T20:00:00Z"`, `"caught_up_at":"2026-12-23T19:59:00Z"`} {
		if !strings.Contains(out, s) {
			t.Errorf("answer lacks %s: %s", s, out)
		}
	}
}

func TestActivityAuth(t *testing.T) {
	e, admin := newActivityEnv(t)
	reader := e.readerSignedIn(admin, userID)
	read, _ := mintTokenWith(t, reader, "map", false, true)
	revoked, revokedID := mintTokenWith(t, reader, "old", false, true)
	reader.mustStatus(204, "DELETE", "/api/tokens/"+revokedID, "")
	scanOnly, _ := mintTokenWith(t, reader, "pc", true, false)
	adminRead, _ := mintTokenWith(t, admin, "map", false, true)

	e.mustActivity(401, "", askJita)
	e.mustActivity(401, revoked, askJita)
	e.mustActivity(403, scanOnly, askJita)
	e.mustActivity(200, read, askJita)
	e.mustActivity(200, adminRead, askJita)

	e.setPerms(userID, false, true)
	e.mustActivity(403, read, askJita)

	// Super-admin through a linked login only, with nothing stored.
	e.setPerms(userID, false, false)
	e.deps.Auth.SuperAdminUserIDs = []string{otherID}
	if _, err := e.st.LinkLogin(context.Background(), userID, store.DiscordUser{ID: otherID}); err != nil {
		t.Fatal(err)
	}
	e.rebuild()
	e.mustActivity(200, read, askJita)

	// Browsers stay out: unlike scans, this route has no cross-origin bypass.
	req := activityRequest(e.app.URL, read, askJita)
	req.Header.Set("Origin", "https://other.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin read = %d", resp.StatusCode)
	}
}

func TestActivityPermissionWithdrawn(t *testing.T) {
	e, admin := newActivityEnv(t)
	plain, _ := mintTokenWith(t, e.readerSignedIn(admin, userID), "both", true, true)
	e.mustActivity(200, plain, askJita)
	admin.mustStatus(200, "PATCH", "/api/admin/users/"+userID, `{"can_read_api":false}`)
	e.mustActivity(403, plain, askJita)
	e.desktopOK(plain, `{"text":"Bob"}`)
	admin.mustStatus(200, "PATCH", "/api/admin/users/"+userID, `{"can_read_api":true}`)
	e.mustActivity(200, plain, askJita)
}

func TestActivityCoverage(t *testing.T) {
	e, admin := newActivityEnv(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)
	e.freeze(now)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check := func(what string, complete, live bool, caughtUp *time.Time) {
		t.Helper()
		plain, _ := mintTokenWith(t, admin, "map", false, true)
		got := e.activityOK(plain, askJita)
		if want := (activity.Coverage{Complete: complete, Live: live, CaughtUpAt: caughtUp}); !reflect.DeepEqual(got.Coverage, want) {
			t.Errorf("%s: coverage = %+v, want %+v", what, got.Coverage, want)
		}
		if got.Systems[0].Kills != (activity.Windows{}) {
			t.Errorf("%s: kills = %+v", what, got.Systems[0].Kills)
		}
	}
	ago := func(d time.Duration) *time.Time {
		at := now.Add(-d)
		return &at
	}
	// Every day is there, so only the live feed is in question.
	for d := range 8 {
		must(e.st.MarkBackfillDay(ctx, now.AddDate(0, 0, -d), "done", 0, 0))
	}
	check("never caught up", false, false, nil)
	must(e.st.MarkCaughtUp(ctx, now.Add(-time.Minute)))
	check("caught up", true, true, ago(time.Minute))
	must(e.st.SetIngestError(ctx, "banned", true))
	check("banned", false, false, ago(time.Minute))
	must(e.st.SetIngestError(ctx, "", false))
	must(e.st.MarkCaughtUp(ctx, now.Add(-5*time.Minute)))
	check("caught up 5 minutes ago", true, true, ago(5*time.Minute))
	must(e.st.MarkCaughtUp(ctx, now.Add(-6*time.Minute)))
	check("caught up 6 minutes ago", false, false, ago(6*time.Minute))
	// A stamp made during the read is a little later than now. One far ahead is
	// from before the clock was set back, and says nothing.
	must(e.st.MarkCaughtUp(ctx, now.Add(time.Minute)))
	check("caught up a minute ahead", true, true, ago(-time.Minute))
	must(e.st.MarkCaughtUp(ctx, now.Add(time.Minute+time.Second)))
	check("caught up further ahead", false, false, ago(-time.Minute-time.Second))

	must(e.st.MarkCaughtUp(ctx, now.Add(-time.Minute)))
	must(e.st.RecordGap(ctx, now.AddDate(0, 0, -30), now.AddDate(0, 0, -30).Add(time.Hour)))
	must(e.st.RecordGap(ctx, now.AddDate(0, 0, -8), now.AddDate(0, 0, -7))) // ends as the window starts
	check("old gaps", true, true, ago(time.Minute))
	must(e.st.RecordGap(ctx, now.AddDate(0, 0, -1), now.AddDate(0, 0, -1).Add(time.Hour)))
	check("a gap yesterday", false, true, ago(time.Minute))
}

func TestActivityNotReady(t *testing.T) {
	e, admin := newActivityEnv(t)
	plain, _ := mintTokenWith(t, admin, "map", false, true)
	// As on a new server: newEnv has loaded static data already.
	if _, err := e.st.Pool().Exec(context.Background(), `DELETE FROM static_meta`); err != nil {
		t.Fatal(err)
	}
	e.mustActivity(503, plain, askJita)
}

func TestActivityInput(t *testing.T) {
	e, admin := newActivityEnv(t)
	systems := func(n int, id func(i int) int) string {
		ids := make([]int, n)
		for i := range ids {
			ids[i] = id(i)
		}
		b, _ := json.Marshal(map[string]any{"systems": ids})
		return string(b)
	}
	distinct := func(i int) int { return 30000001 + i }
	for _, c := range []struct {
		name, body string
		want       int
	}{
		{"no systems", `{"systems":[]}`, 422},
		{"systems left out", `{}`, 422},
		{"201 systems", systems(201, distinct), 422},
		{"201 copies", systems(201, func(int) int { return 30000142 }), 422},
		{"ID 0", `{"systems":[30000142,0]}`, 422},
		{"negative ID", `{"systems":[-1]}`, 422},
		{"ID past 32 bits", `{"systems":[30000142,2147483648]}`, 422},
		{"ID far below 0", `{"systems":[-2147483649]}`, 422},
		{"largest ID", `{"systems":[2147483647]}`, 200},
		{"ID past 64 bits", `{"systems":[9223372036854775808]}`, 400},
		{"201 IDs past 32 bits", systems(201, func(int) int { return 1 << 40 }), 422},
		{"ID as text", `{"systems":["30000142"]}`, 400},
		{"ID with a fraction", `{"systems":[30000142.5]}`, 400},
		{"another window", `{"systems":[30000142],"window_hours":24}`, 422},
		{"window 0", `{"systems":[30000142],"window_hours":0}`, 422},
		{"window null", `{"systems":[30000142],"window_hours":null}`, 200},
		{"200 systems", systems(200, distinct), 200},
		{"no window", askJita, 200},
		{"white space after", askJita + "\n ", 200},
		{"unknown field", `{"systems":[30000142],"since":1}`, 400},
		{"second object", askJita + `{}`, 400},
		{"stray brace", askJita + `}`, 400},
		{"not JSON", `systems`, 400},
		{"empty", ``, 400},
		{"spaces past the limit", askJita + strings.Repeat(" ", 9<<10), 413},
	} {
		plain, _ := mintTokenWith(t, admin, "map", false, true)
		got, _, out := e.activityPost(plain, c.body)
		if got != c.want {
			t.Errorf("%s = %d, want %d (%s)", c.name, got, c.want, out)
		}
		about := "system IDs must be between 1 and 2147483647"
		if !strings.Contains(c.name, "ID") || strings.HasPrefix(c.name, "201 ") {
			about = "systems must list 1 to 200 system IDs"
		}
		if got == 422 && !strings.Contains(c.name, "window") && !strings.Contains(out, about) {
			t.Errorf("%s: %s, want %q", c.name, out, about)
		}
	}

	plain, _ := mintTokenWith(t, admin, "map", false, true)
	req := activityRequest(e.app.URL, plain, askJita)
	req.Header.Set("Content-Type", "text/plain")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain = %d", resp.StatusCode)
	}
}

func TestActivityRateLimit(t *testing.T) {
	e, admin := newActivityEnv(t)
	plain, _ := mintTokenWith(t, admin, "both", true, true)
	e.freeze(time.Now())
	for range 5 {
		e.mustActivity(200, plain, askJita)
	}
	got, hdr, out := e.activityPost(plain, askJita)
	if got != 429 || hdr.Get("Retry-After") != "1" {
		t.Fatalf("sixth read = %d, Retry-After %q (%s)", got, hdr.Get("Retry-After"), out)
	}
	e.desktopOK(plain, `{"text":"Bob"}`)
}

// A published limit stays what it is when the scan limit is tuned.
func TestActivityRateIsItsOwn(t *testing.T) {
	e, _ := newActivityEnv(t)
	if l := e.srv.activityLimit; l.rate != 1 || l.burst != 5 {
		t.Errorf("activity limit = %v/s, burst %v; docs/activity-api.md says 1 and 5", l.rate, l.burst)
	}
	l := newTokenLimiter(2, 3)
	for i := range 3 {
		if ok, _ := l.allow("a", testNow); !ok {
			t.Fatalf("request %d refused", i+1)
		}
	}
	if ok, wait := l.allow("a", testNow); ok || wait != 500*time.Millisecond {
		t.Errorf("fourth = %v, wait %v; want refused for 500ms", ok, wait)
	}
	if ok, _ := l.allow("a", testNow.Add(500*time.Millisecond)); !ok {
		t.Error("refused after the wait")
	}
	if ok, _ := l.allow("a", testNow.Add(time.Hour)); !ok || l.buckets["a"].tokens != 2 {
		t.Errorf("after an hour %v tokens are left, want the burst less one", l.buckets["a"].tokens)
	}
}

// blockingActivity signals each read that gets in, then holds it until its
// context ends.
type blockingActivity struct {
	entered chan int32 // the first system asked for

	mu         sync.Mutex
	open       bool // answer at once instead
	inside     map[int32]int
	peak       int // most reads inside at once
	peakSystem int // most for one system
}

func (b *blockingActivity) SystemActivity(ctx context.Context, systems []int32, _, _ time.Time) (store.ActivitySnapshot, error) {
	b.mu.Lock()
	if b.open {
		b.mu.Unlock()
		return store.ActivitySnapshot{}, nil
	}
	b.inside[systems[0]]++
	total := 0
	for _, n := range b.inside {
		total += n
	}
	b.peak, b.peakSystem = max(b.peak, total), max(b.peakSystem, b.inside[systems[0]])
	b.mu.Unlock()
	b.entered <- systems[0]
	<-ctx.Done()
	b.mu.Lock()
	b.inside[systems[0]]--
	b.mu.Unlock()
	return store.ActivitySnapshot{}, fmt.Errorf("activity kills: %w", ctx.Err())
}

func TestActivityBusy(t *testing.T) {
	e, admin := newActivityEnv(t)
	// Each owner asks for a system of their own, which tells the reads apart.
	ask := []string{`{"systems":[1]}`, `{"systems":[2]}`, `{"systems":[3]}`}
	first, _ := mintTokenWith(t, admin, "map", false, true)
	again, _ := mintTokenWith(t, admin, "another token", false, true)
	second, _ := mintTokenWith(t, e.readerSignedIn(admin, userID), "map", false, true)
	third, _ := mintTokenWith(t, e.readerSignedIn(admin, otherID), "map", false, true)
	fake := &blockingActivity{entered: make(chan int32, 4), inside: map[int32]int{}}
	e.useActivity(fake, 2*time.Second)

	var wg sync.WaitGroup
	read := func(token, body string) {
		wg.Go(func() {
			got, hdr, out := e.activityPost(token, body)
			if got != 503 || hdr.Get("Retry-After") != "5" {
				t.Errorf("read %s = %d, Retry-After %q (%s)", body, got, hdr.Get("Retry-After"), out)
			}
		})
	}
	read(first, ask[0])
	read(second, ask[1])
	<-fake.entered
	<-fake.entered
	read(again, ask[0]) // the limit is the owner's, whichever token they use
	read(third, ask[2])
	wg.Wait()

	fake.mu.Lock()
	peak, peakSystem := fake.peak, fake.peakSystem
	fake.open = true
	fake.mu.Unlock()
	if peak != 2 || peakSystem != 1 {
		t.Errorf("peak = %d, for one owner %d, want 2 and 1", peak, peakSystem)
	}
	for _, token := range []string{first, second, third} {
		e.mustActivity(200, token, askJita)
	}
	e.srv.activityGate.mu.Lock()
	defer e.srv.activityGate.mu.Unlock()
	if n := len(e.srv.activityGate.owners); n != 0 {
		t.Errorf("owners still in the gate: %d", n)
	}
}

func TestActivityGate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newActivityGate()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		mustAcquire := func(owner string) func() {
			t.Helper()
			release, err := g.acquire(ctx, owner)
			if err != nil {
				t.Fatal(err)
			}
			return release
		}
		// wait starts an acquire and returns where its release arrives.
		wait := func(ctx context.Context, owner string) chan func() {
			got := make(chan func(), 1)
			go func() {
				release, err := g.acquire(ctx, owner)
				if (err == nil) != (release != nil) {
					t.Errorf("acquire %s: release %v, err %v", owner, release != nil, err)
				}
				got <- release
			}()
			synctest.Wait()
			return got
		}

		// The same owner waits although a slot is free, and leaves it free.
		a := mustAcquire("a")
		a2 := wait(ctx, "a")
		b := mustAcquire("b")
		c := wait(ctx, "c")
		if len(a2)+len(c) != 0 {
			t.Fatal("got in while both slots were held")
		}
		// One that gives up, at either wait, takes nothing with it.
		quit, giveUp := context.WithCancel(ctx)
		b2, d := wait(quit, "b"), wait(quit, "d")
		giveUp()
		if <-b2 != nil || <-d != nil {
			t.Fatal("got in after giving up")
		}
		b()
		synctest.Wait()
		if len(c) != 1 || len(a2) != 0 {
			t.Fatal("a freed slot must go to the other owner")
		}
		(<-c)()
		a()
		(<-a2)()
		if len(g.owners) != 0 || len(g.slots) != 0 {
			t.Fatalf("left behind: %d owners, %d slots", len(g.owners), len(g.slots))
		}
	})
}

// The time limit covers the body: a caller that stops sending is answered.
func TestActivitySlowBody(t *testing.T) {
	e, admin := newActivityEnv(t)
	plain, _ := mintTokenWith(t, admin, "map", false, true)
	e.useActivity(e.st, 300*time.Millisecond)
	conn, err := net.Dial("tcp", e.app.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := fmt.Fprintf(conn, "POST /api/v1/systems/activity HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\n"+
		"Content-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"systems\":", plain); err != nil {
		t.Fatal(err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(20 * time.Second)); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(conn)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(got); !strings.HasPrefix(s, "HTTP/1.1 503 ") || !strings.Contains(s, "\r\nRetry-After: 5\r\n") {
		t.Fatalf("answer = %s", s)
	}
}

// Whatever goes wrong, neither the log nor the answer has a system asked for.
func TestActivityFailureIsPrivate(t *testing.T) {
	e, admin := newActivityEnv(t)
	for _, c := range []struct {
		name string
		fail func() error
		log  string
	}{
		{"error", func() error { return errors.New("no such system 31000005") }, "system activity: read failed\n"},
		{"database error", func() error {
			return fmt.Errorf("activity kills 31000005: %w", &pgconn.PgError{Code: "22P02", Message: "bad value 31000005", Detail: "31000005"})
		}, "system activity: database error 22P02\n"},
		{"panic", func() error { panic("index 31000005") }, "system activity: panic (string)\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			plain, _ := mintTokenWith(t, admin, "map", false, true)
			fail := true
			e.useActivity(activityFunc(func(context.Context, []int32) (store.ActivitySnapshot, error) {
				if fail {
					return store.ActivitySnapshot{}, c.fail()
				}
				return store.ActivitySnapshot{}, nil
			}), time.Minute)
			logged := captureLog(t)
			// Called directly, so the log is complete when it returns.
			w := httptest.NewRecorder()
			e.srv.ServeHTTP(w, activityRequest("", plain, `{"systems":[31000005]}`))
			if w.Code != 500 || strings.Contains(w.Body.String(), "31000005") {
				t.Errorf("answer = %d %s", w.Code, w.Body)
			}
			if got := logged.String(); !strings.HasSuffix(got, c.log) || strings.Count(got, "\n") != 1 || strings.Contains(got, "31000005") {
				t.Errorf("log = %q, want %q", got, c.log)
			}
			// The failed read gave its slot back.
			fail = false
			w = httptest.NewRecorder()
			e.srv.ServeHTTP(w, activityRequest("", plain, `{"systems":[31000005]}`))
			if w.Code != 200 {
				t.Errorf("next read = %d %s", w.Code, w.Body)
			}
		})
	}
}

// A read Postgres stopped at its own limit is worth another try.
func TestActivityStatementTimeout(t *testing.T) {
	e, admin := newActivityEnv(t)
	plain, _ := mintTokenWith(t, admin, "map", false, true)
	e.useActivity(activityFunc(func(context.Context, []int32) (store.ActivitySnapshot, error) {
		return store.ActivitySnapshot{}, fmt.Errorf("activity kills: %w", &pgconn.PgError{Code: "57014"})
	}), time.Minute)
	if out := e.mustActivity(503, plain, askJita); !strings.Contains(out, "took too long; try again") {
		t.Errorf("answer = %s", out)
	}
}

func TestActivityCallerHangsUp(t *testing.T) {
	e, admin := newActivityEnv(t)
	plain, _ := mintTokenWith(t, admin, "map", false, true)
	ctx, hangUp := context.WithCancel(context.Background())
	defer hangUp()
	e.useActivity(activityFunc(func(ctx context.Context, _ []int32) (store.ActivitySnapshot, error) {
		hangUp()
		<-ctx.Done()
		return store.ActivitySnapshot{}, ctx.Err()
	}), time.Minute)
	logged := captureLog(t)
	w := httptest.NewRecorder()
	e.srv.ServeHTTP(w, activityRequest("", plain, askJita).WithContext(ctx))
	if w.Body.Len() != 0 || logged.Len() != 0 {
		t.Fatalf("answer = %d %s, log = %q", w.Code, w.Body, logged)
	}
}

// A failed token check says when to come back, for scans and reads alike.
func TestTokenCheckFailedRetryAfter(t *testing.T) {
	e, admin := newActivityEnv(t)
	plain, _ := mintTokenWith(t, e.readerSignedIn(admin, userID), "both", true, true)
	check := func(what string) {
		t.Helper()
		e.mustActivity(503, plain, askJita)
		if got, hdr, out := e.desktopPost(plain, `{"text":"Bob"}`); got != 503 || hdr.Get("Retry-After") != "5" {
			t.Errorf("%s: scan = %d, Retry-After %q (%s)", what, got, hdr.Get("Retry-After"), out)
		}
	}
	e.setPerms(userID, false, false)
	e.deps.Users = failingLogins{e.st}
	e.rebuild()
	check("owner check")
	e.deps.Tokens = failingTokens{e.st}
	e.rebuild()
	check("token lookup")
}
