package web

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/store"
)

// seedMap loads two connected systems with map coordinates.
func seedMap(t *testing.T, e *env) {
	t.Helper()
	x1, y1, x2, y2 := 1.0, 2.0, 3.0, 4.0
	if err := e.st.ReplaceStatic(context.Background(), "map-test", []store.StaticSystem{
		{ID: 30000001, Name: "Tanoo", Security: 0.8, RegionID: 10000001, X: &x1, Y: &y1},
		{ID: 30000002, Name: "Sasta", Security: 0.4, RegionID: 10000001, X: &x2, Y: &y2},
		{ID: 31000005, Name: "Thera", Security: -0.99, RegionID: 11000031, WormholeClass: 12},
	}, []store.StaticRegion{{ID: 10000001, Name: "Derelik"}, {ID: 11000031, Name: "K-R00033"}},
		[]store.StaticNeighbour{{From: 30000001, To: 30000002}, {From: 30000002, To: 30000001}}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestMapRoutesNeedLookup(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	admin.mustStatus(201, "POST", "/api/admin/users", `{"user_id":"`+otherID+`","can_lookup":false}`)
	nolookup := e.newClient()
	nolookup.login(otherID)
	anon := e.newClient()
	for _, p := range []string{"/api/map/systems", "/api/map/heat", "/api/map/systems/30000001/kills", "/api/map/stream"} {
		anon.mustStatus(401, "GET", p, "")
		nolookup.mustStatus(403, "GET", p, "")
	}
}

func TestMapSystemsLoading(t *testing.T) {
	e := newEnv(t)
	c := e.signedIn(e.newClient(), adminID)
	got := c.mustStatus(503, "GET", "/api/map/systems", "")
	if strings.TrimSpace(got) != `{"error":"map data loading"}` {
		t.Fatalf("body = %s", got)
	}
}

func TestMapSystemsData(t *testing.T) {
	e := newEnv(t)
	seedMap(t, e)
	c := e.signedIn(e.newClient(), adminID)
	var out struct {
		Systems []struct {
			ID       int32   `json:"id"`
			Name     string  `json:"name"`
			Security float64 `json:"security"`
			RegionID int32   `json:"region_id"`
			Class    *int16  `json:"class"`
			X, Y     float64
		} `json:"systems"`
		Regions []struct {
			ID   int32  `json:"id"`
			Name string `json:"name"`
		} `json:"regions"`
		Gates [][2]int32 `json:"gates"`
	}
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/map/systems", "")), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Systems) != 3 || out.Systems[0].Name != "Tanoo" || out.Systems[0].RegionID != 10000001 ||
		len(out.Regions) != 2 || out.Regions[0].Name != "Derelik" || len(out.Gates) == 0 {
		t.Fatalf("out = %+v", out)
	}
	if out.Systems[0].Class != nil || out.Systems[2].Name != "Thera" || out.Systems[2].Class == nil || *out.Systems[2].Class != 12 {
		t.Fatalf("classes = %+v", out.Systems)
	}
}

func TestMapSystemsETag(t *testing.T) {
	e := newEnv(t)
	seedMap(t, e)
	c := e.signedIn(e.newClient(), adminID)
	req, _ := http.NewRequest(http.MethodGet, e.app.URL+"/api/map/systems", nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	etag := resp.Header.Get("ETag")
	if resp.StatusCode != 200 || etag != `"map-test"` {
		t.Fatalf("status %d etag %q", resp.StatusCode, etag)
	}
	req, _ = http.NewRequest(http.MethodGet, e.app.URL+"/api/map/systems", nil)
	req.Header.Set("If-None-Match", etag)
	resp, err = c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotModified {
		t.Fatalf("status = %d, want 304", resp.StatusCode)
	}
}

func TestEtagMatches(t *testing.T) {
	cases := []struct {
		header string
		want   bool
	}{
		{`"b"`, true},
		{`W/"b"`, true},
		{`"a", "b"`, true},
		{`"a",W/"b"`, true},
		{`*`, true},
		{`"a"`, false},
		{`"bb"`, false},
		{``, false},
	}
	for _, c := range cases {
		if got := etagMatches(c.header, `"b"`); got != c.want {
			t.Errorf("etagMatches(%q) = %v, want %v", c.header, got, c.want)
		}
	}
}

func TestMapHeatWindow(t *testing.T) {
	e := newEnv(t)
	c := e.signedIn(e.newClient(), adminID)
	c.mustStatus(400, "GET", "/api/map/heat?window=2h", "")
	now := time.Now().UTC()
	if _, err := e.st.UpsertKillmails(context.Background(), []killmail.Killmail{
		{ID: 1, Hash: "h", Time: now.Add(-time.Minute), SystemID: 30000001, Labels: []string{"ganked"}, LabelSource: killmail.SourceLive},
	}); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Window      string    `json:"window"`
		Since       time.Time `json:"since"`
		RecentSince time.Time `json:"recent_since"`
		Recent      []struct {
			KillmailID int64     `json:"killmail_id"`
			SystemID   int32     `json:"system_id"`
			Time       time.Time `json:"time"`
			Ganked     bool      `json:"ganked"`
		} `json:"recent"`
		Systems []struct {
			SystemID int32 `json:"system_id"`
			Kills    int   `json:"kills"`
			Ganks    int   `json:"ganks"`
		} `json:"systems"`
	}
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/map/heat", "")), &out); err != nil {
		t.Fatal(err)
	}
	if out.Window != "1h" || len(out.Systems) != 1 || out.Systems[0].Kills != 1 || out.Systems[0].Ganks != 1 {
		t.Fatalf("out = %+v", out)
	}
	if len(out.Recent) != 1 || out.Recent[0].KillmailID != 1 || out.Recent[0].SystemID != 30000001 || !out.Recent[0].Ganked || out.Recent[0].Time.IsZero() || out.RecentSince.IsZero() {
		t.Fatalf("recent = %+v since %v", out.Recent, out.RecentSince)
	}
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/map/heat?window=6h", "")), &out); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(out.Since) - 6*time.Hour; out.Window != "6h" || d < 0 || d > time.Minute {
		t.Fatalf("window %q since %v", out.Window, out.Since)
	}
}

func TestMapSystemKills(t *testing.T) {
	e := newEnv(t)
	c := e.signedIn(e.newClient(), adminID)
	c.mustStatus(400, "GET", "/api/map/systems/abc/kills", "")
	now := time.Now().UTC()
	if _, err := e.st.UpsertKillmails(context.Background(), []killmail.Killmail{
		{ID: 5, Hash: "h", Time: now.Add(-time.Minute), SystemID: 30000001, Labels: []string{}, TotalValue: 7, LabelSource: killmail.SourceLive},
		{ID: 6, Hash: "h", Time: now.Add(-48 * time.Hour), SystemID: 30000001, Labels: []string{}, LabelSource: killmail.SourceLive},
		{ID: 7, Hash: "h", Time: now.Add(-time.Minute), SystemID: 30000002, Labels: []string{}, LabelSource: killmail.SourceLive},
	}); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Kills []struct {
			ID    int64   `json:"killmail_id"`
			Value float64 `json:"total_value"`
		} `json:"kills"`
	}
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/map/systems/30000001/kills", "")), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Kills) != 1 || out.Kills[0].ID != 5 || out.Kills[0].Value != 7 {
		t.Fatalf("out = %+v", out)
	}
	if got := c.mustStatus(200, "GET", "/api/map/systems/31000005/kills", ""); !strings.Contains(got, `"kills":[]`) {
		t.Fatalf("empty body = %s", got)
	}
}

func TestMapStreamDeliversKill(t *testing.T) {
	e := newEnv(t)
	c := e.signedIn(e.newClient(), adminID)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, e.app.URL+"/api/map/stream", nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("status %d type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	// The handler subscribes before it sends headers, so this is delivered.
	e.deps.KillFeed.Publish(killmail.Killmail{ID: 4242, Time: time.Now(), SystemID: 30000001, Labels: []string{}})
	sc := bufio.NewScanner(resp.Body)
	var typ string
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "event: ") {
			typ = strings.TrimPrefix(line, "event: ")
		}
		if strings.HasPrefix(line, "data: ") {
			if typ != "kill" || !strings.Contains(line, `"killmail_id":4242`) {
				t.Fatalf("event %q data %s", typ, line)
			}
			return
		}
	}
	t.Fatalf("no kill event: %v", sc.Err())
}

func TestMapPageServed(t *testing.T) {
	e := newEnv(t)
	anon := e.newClient()
	if code, _ := anon.do("GET", "/map", ""); code != http.StatusFound && code != http.StatusSeeOther {
		t.Fatalf("signed-out /map = %d, want a redirect", code)
	}
	c := e.signedIn(e.newClient(), adminID)
	if got := c.mustStatus(200, "GET", "/map", ""); !strings.Contains(got, "<title>map</title>") {
		t.Fatalf("body = %s", got)
	}
}

// A map stream ends at its next ping once the caller loses lookup access.
func TestMapStreamEndsOnRevoke(t *testing.T) {
	e := newEnv(t)
	e.deps.StreamPing = 50 * time.Millisecond
	e.app = e.serve([]string{adminID})
	admin := e.signedIn(e.newClient(), adminID)
	c := e.signedIn(admin, userID)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, e.app.URL+"/api/map/stream", nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	admin.mustStatus(200, "PATCH", "/api/admin/users/"+userID, `{"can_lookup":false}`)
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stream still open after access was revoked")
	}
}
