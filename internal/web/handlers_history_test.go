package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/store"
)

func TestParseHistoryRange(t *testing.T) {
	now := time.Date(2026, 12, 16, 15, 4, 0, 0, time.UTC)
	q := func(from, to string) url.Values { return url.Values{"from": {from}, "to": {to}} }
	from, until, hourly, err := parseHistoryRange(q("2026-12-14", "2026-12-16"), now)
	if err != nil || !from.Equal(time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)) || !until.Equal(time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)) || !hourly {
		t.Fatalf("3 days = %v %v %v %v", from, until, hourly, err)
	}
	if _, _, hourly, err := parseHistoryRange(q("2026-12-13", "2026-12-16"), now); err != nil || hourly {
		t.Fatalf("4 days hourly=%v err=%v", hourly, err)
	}
	if _, _, _, err := parseHistoryRange(q("2025-12-16", "2026-12-16"), now); err != nil {
		t.Fatalf("366 days: %v", err)
	}
	for name, v := range map[string]url.Values{
		"missing":   {},
		"garbage":   q("yesterday", "2026-12-16"),
		"reversed":  q("2026-12-16", "2026-12-15"),
		"future":    q("2026-12-16", "2026-12-17"),
		"too long":  q("2025-12-15", "2026-12-16"),
		"only from": {"from": {"2026-12-01"}},
	} {
		if _, _, _, err := parseHistoryRange(v, now); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

type historyResp struct {
	From    string    `json:"from"`
	To      string    `json:"to"`
	Step    string    `json:"step"`
	Start   time.Time `json:"start"`
	Steps   int       `json:"steps"`
	Systems []struct {
		SystemID int32 `json:"system_id"`
		Kills    int   `json:"kills"`
		Ganks    int   `json:"ganks"`
	} `json:"systems"`
	Frames []struct {
		S []int32 `json:"s"`
		K []int   `json:"k"`
		G []int   `json:"g"`
	} `json:"frames"`
}

func TestMapHistory(t *testing.T) {
	e := newEnv(t)
	c := e.signedIn(e.newClient(), adminID)
	today := time.Now().UTC().Truncate(24 * time.Hour)
	day := func(d int) string { return today.AddDate(0, 0, d).Format(time.DateOnly) }
	c.mustStatus(400, "GET", "/api/map/history?from="+day(0)+"&to="+day(-1), "")
	c.mustStatus(400, "GET", "/api/map/history", "")

	if _, err := e.st.UpsertKillmails(context.Background(), []killmail.Killmail{
		{ID: 1, Hash: "h", Time: today.AddDate(0, 0, -2).Add(time.Hour), SystemID: 30000001, Labels: []string{"ganked"}, LabelSource: killmail.SourceLive},
		{ID: 2, Hash: "h", Time: today.AddDate(0, 0, -2).Add(90 * time.Minute), SystemID: 30000002, Labels: []string{}, LabelSource: killmail.SourceLive},
		{ID: 3, Hash: "h", Time: today.AddDate(0, 0, -1).Add(time.Hour), SystemID: 30000001, Labels: []string{}, LabelSource: killmail.SourceLive},
	}); err != nil {
		t.Fatal(err)
	}

	var h historyResp
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/map/history?from="+day(-2)+"&to="+day(0), "")), &h); err != nil {
		t.Fatal(err)
	}
	if h.Step != "hour" || h.Steps != 72 || len(h.Frames) != 72 || !h.Start.Equal(today.AddDate(0, 0, -2)) || h.From != day(-2) || h.To != day(0) {
		t.Fatalf("hourly = %+v", h)
	}
	if f := h.Frames[1]; len(f.S) != 2 || f.S[0] != 30000001 || f.K[0] != 1 || f.G[0] != 1 || f.S[1] != 30000002 {
		t.Fatalf("frame 1 = %+v", f)
	}
	if len(h.Frames[0].S) != 0 || len(h.Frames[25].S) != 1 {
		t.Fatalf("frames 0/25 = %+v %+v", h.Frames[0], h.Frames[25])
	}
	if len(h.Systems) != 2 || h.Systems[0].SystemID != 30000001 || h.Systems[0].Kills != 2 || h.Systems[0].Ganks != 1 {
		t.Fatalf("totals = %+v", h.Systems)
	}

	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/map/history?from="+day(-3)+"&to="+day(0), "")), &h); err != nil {
		t.Fatal(err)
	}
	if h.Step != "day" || h.Steps != 4 || len(h.Frames) != 4 || len(h.Frames[1].S) != 2 || h.Frames[2].K[0] != 1 {
		t.Fatalf("daily = %+v", h)
	}

	// an empty range still has every frame
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/map/history?from="+day(-30)+"&to="+day(-20), "")), &h); err != nil {
		t.Fatal(err)
	}
	if h.Steps != 11 || len(h.Frames) != 11 || len(h.Systems) != 0 || h.Frames[0].S == nil {
		t.Fatalf("empty = %+v", h)
	}

	// gzip when asked
	req, _ := http.NewRequest("GET", e.app.URL+"/api/map/history?from="+day(-2)+"&to="+day(0), nil)
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("gzip: %d %q", resp.StatusCode, resp.Header.Get("Content-Encoding"))
	}

	// a system's kills in a range
	var kills struct {
		Kills []struct {
			ID int64 `json:"killmail_id"`
		} `json:"kills"`
	}
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/map/systems/30000001/kills?from="+day(-2)+"&to="+day(-2), "")), &kills); err != nil {
		t.Fatal(err)
	}
	if len(kills.Kills) != 1 || kills.Kills[0].ID != 1 {
		t.Fatalf("range kills = %+v", kills)
	}
	c.mustStatus(400, "GET", "/api/map/systems/30000001/kills?from="+day(1)+"&to="+day(1), "")
}

func TestHistoryCacheBytes(t *testing.T) {
	c := newHistoryCache()
	now := time.Now()
	big := make([]byte, historyCacheBytes/2+1)
	c.put("a", historyEntry{gz: big, expires: now.Add(time.Minute)}, now)
	c.put("b", historyEntry{gz: big, expires: now.Add(2 * time.Minute)}, now)
	if _, ok := c.get("a", now); ok {
		t.Fatal("a kept past the byte cap")
	}
	if _, ok := c.get("b", now); !ok || c.size != len(big) {
		t.Fatalf("b missing or size %d", c.size)
	}
	c.put("b", historyEntry{gz: []byte("x"), expires: now.Add(time.Minute)}, now)
	if c.size != 1 {
		t.Fatalf("replacing b: size %d", c.size)
	}
	c.put("huge", historyEntry{gz: make([]byte, historyCacheBytes+1), expires: now.Add(time.Minute)}, now)
	if _, ok := c.get("huge", now); ok {
		t.Fatal("an answer over the cap was cached")
	}
	if _, ok := c.get("b", now.Add(2*time.Minute)); ok {
		t.Fatal("expired entry served")
	}
}

func TestMapHistoryPlainForNonGzipClient(t *testing.T) {
	e := newEnv(t)
	c := e.signedIn(e.newClient(), adminID)
	today := time.Now().UTC().Truncate(24 * time.Hour).Format(time.DateOnly)
	req, _ := http.NewRequest("GET", e.app.URL+"/api/map/history?from="+today+"&to="+today, nil)
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var h historyResp
	if err := json.NewDecoder(resp.Body).Decode(&h); err != nil || resp.Header.Get("Content-Encoding") != "" || h.Steps != 24 {
		t.Fatalf("plain: %v %q %+v", err, resp.Header.Get("Content-Encoding"), h)
	}
}

func TestParseKillFilter(t *testing.T) {
	f, err := parseKillFilter(url.Values{"corp": {"5, 3,5"}, "alliance": {"9"}, "between": {"1"}})
	if err != nil || len(f.Corporations) != 2 || f.Corporations[0] != 3 || f.Corporations[1] != 5 || f.Alliances[0] != 9 || !f.Between {
		t.Fatalf("f = %+v, %v", f, err)
	}
	if f, err := parseKillFilter(url.Values{"between": {"1"}}); err != nil || !f.Empty() || f.Between {
		t.Fatalf("between alone = %+v, %v", f, err)
	}
	if f, err := parseKillFilter(url.Values{"alliance": {"9"}, "between": {"1"}}); err != nil || f.Between {
		t.Fatalf("between one = %+v, %v", f, err)
	}
	var ids []string
	for i := 1; i <= historyMaxEntities; i++ {
		ids = append(ids, strconv.Itoa(i))
	}
	many := strings.Join(ids, ",")
	for name, v := range map[string]url.Values{
		"garbage":  {"corp": {"abc"}},
		"negative": {"alliance": {"-1"}},
		"zero":     {"corp": {"0"}},
		"too many": {"corp": {many}, "alliance": {"1000"}},
	} {
		if _, err := parseKillFilter(v); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestMapHistoryFiltered(t *testing.T) {
	e := newEnv(t)
	c := e.signedIn(e.newClient(), adminID)
	today := time.Now().UTC().Truncate(24 * time.Hour)
	day := today.AddDate(0, 0, -1).Format(time.DateOnly)
	at := today.AddDate(0, 0, -1).Add(time.Hour)
	if _, err := e.st.UpsertKillmails(context.Background(), []killmail.Killmail{
		{ID: 1, Hash: "h", Time: at, SystemID: 30000001, Labels: []string{}, LabelSource: killmail.SourceLive,
			Victim: killmail.Victim{CorporationID: 90, AllianceID: 900}, Attackers: []killmail.Attacker{{CorporationID: 80, AllianceID: 800}}},
		{ID: 2, Hash: "h", Time: at, SystemID: 30000002, Labels: []string{}, LabelSource: killmail.SourceLive,
			Victim: killmail.Victim{CorporationID: 70, AllianceID: 700}, Attackers: []killmail.Attacker{{CorporationID: 71}}},
	}); err != nil {
		t.Fatal(err)
	}
	base := "/api/map/history?from=" + day + "&to=" + day
	var h historyResp
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", base, "")), &h); err != nil || len(h.Systems) != 2 {
		t.Fatalf("unfiltered = %+v %v", h.Systems, err)
	}
	// a different filter is a different cache entry
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", base+"&alliance=800", "")), &h); err != nil || len(h.Systems) != 1 || h.Systems[0].SystemID != 30000001 {
		t.Fatalf("alliance 800 = %+v %v", h.Systems, err)
	}
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", base+"&corp=80&alliance=900&between=1", "")), &h); err != nil || len(h.Systems) != 1 {
		t.Fatalf("between = %+v %v", h.Systems, err)
	}
	c.mustStatus(400, "GET", base+"&corp=x", "")

	var kills struct {
		Kills []struct {
			ID int64 `json:"killmail_id"`
		} `json:"kills"`
	}
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/map/systems/30000002/kills?from="+day+"&to="+day+"&alliance=800", "")), &kills); err != nil || len(kills.Kills) != 0 {
		t.Fatalf("filtered system kills = %+v %v", kills, err)
	}
}

func TestMapEntities(t *testing.T) {
	e := newEnv(t)
	c := e.signedIn(e.newClient(), adminID)
	if err := e.st.SaveEntities(context.Background(), []store.Entity{{ID: 1, Name: "Goonswarm Federation", Kind: "alliance"}}); err != nil {
		t.Fatal(err)
	}
	var r struct {
		Entities []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
			Kind string `json:"kind"`
		} `json:"entities"`
	}
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/map/entities?q=goon", "")), &r); err != nil || len(r.Entities) != 1 || r.Entities[0].ID != 1 || r.Entities[0].Kind != "alliance" {
		t.Fatalf("local = %+v %v", r, err)
	}
	// ESI only when asked for the exact name and none is cached under it
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/map/entities?q=goons", "")), &r); err != nil || len(r.Entities) != 1 {
		t.Fatalf("no exact = %+v %v", r, err)
	}
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/map/entities?q=goons&exact=1", "")), &r); err != nil || len(r.Entities) != 2 || r.Entities[0].ID != 99 || r.Entities[0].Name != "Goons" {
		t.Fatalf("exact = %+v %v", r, err)
	}
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/map/entities?q=", "")), &r); err != nil || len(r.Entities) != 0 {
		t.Fatalf("empty = %+v %v", r, err)
	}
}
