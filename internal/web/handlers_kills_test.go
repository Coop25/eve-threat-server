package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
)

func TestKillsRoutesNeedLookup(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	admin.mustStatus(201, "POST", "/api/admin/users", `{"user_id":"`+otherID+`","can_lookup":false}`)
	nolookup := e.newClient()
	nolookup.login(otherID)
	anon := e.newClient()
	anon.mustStatus(401, "GET", "/api/kills/today", "")
	nolookup.mustStatus(403, "GET", "/api/kills/today", "")
}

func TestKillsPageServed(t *testing.T) {
	e := newEnv(t)
	anon := e.newClient()
	if code, _ := anon.do("GET", "/kills", ""); code != http.StatusFound && code != http.StatusSeeOther {
		t.Fatalf("signed-out /kills = %d, want a redirect", code)
	}
	c := e.signedIn(e.newClient(), adminID)
	if got := c.mustStatus(200, "GET", "/kills", ""); !strings.Contains(got, "<title>kills</title>") {
		t.Fatalf("body = %s", got)
	}
}

func TestKillsToday(t *testing.T) {
	e := newEnv(t)
	c := e.signedIn(e.newClient(), adminID)
	now := time.Now().UTC()
	day := now.Truncate(24 * time.Hour)
	// Keep every kill inside today and the last hour, whatever the clock says.
	at := func(back time.Duration) time.Time {
		t := now.Add(-back)
		if t.Before(day) {
			t = day
		}
		return t
	}
	if _, err := e.st.UpsertKillmails(context.Background(), []killmail.Killmail{
		{ID: 1, Hash: "h", Time: at(2 * time.Minute), SystemID: 30000001, Labels: []string{}, TotalValue: 10, AttackerCount: 2, LabelSource: killmail.SourceLive},
		{ID: 2, Hash: "h", Time: at(time.Minute), SystemID: 30000002, Labels: []string{"ganked"}, TotalValue: 30, AttackerCount: 5, LabelSource: killmail.SourceLive},
		{ID: 3, Hash: "h", Time: day.Add(-time.Hour), SystemID: 30000001, Labels: []string{}, TotalValue: 999, LabelSource: killmail.SourceLive},
		{ID: 4, Hash: "h", Time: at(time.Minute), SystemID: 30000001, Labels: []string{}, TotalValue: 999, NPC: true, LabelSource: killmail.SourceLive},
	}); err != nil {
		t.Fatal(err)
	}
	var out struct {
		DayStart time.Time `json:"day_start"`
		Totals   struct {
			Kills int     `json:"kills"`
			Ganks int     `json:"ganks"`
			ISK   float64 `json:"isk"`
		} `json:"totals"`
		Hours []struct {
			Kills int     `json:"kills"`
			ISK   float64 `json:"isk"`
		} `json:"hours"`
		Groups []struct {
			Name  string `json:"name"`
			Kills int    `json:"kills"`
		} `json:"groups"`
		Biggest *struct {
			ID int64 `json:"killmail_id"`
		} `json:"biggest"`
		Kills []struct {
			ID int64 `json:"killmail_id"`
		} `json:"kills"`
		RecentSince time.Time `json:"recent_since"`
		Recent      []struct {
			ID     int64   `json:"killmail_id"`
			Value  float64 `json:"total_value"`
			Ganked bool    `json:"ganked"`
			Group  string  `json:"ship_group"`
		} `json:"recent"`
	}
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/kills/today", "")), &out); err != nil {
		t.Fatal(err)
	}
	if !out.DayStart.Equal(day) {
		t.Fatalf("day_start = %v, want %v", out.DayStart, day)
	}
	if out.Totals.Kills != 2 || out.Totals.Ganks != 1 || out.Totals.ISK != 40 {
		t.Fatalf("totals = %+v", out.Totals)
	}
	if len(out.Hours) != 24 {
		t.Fatalf("hours = %d", len(out.Hours))
	}
	sum := 0
	for _, h := range out.Hours {
		sum += h.Kills
	}
	if sum != 2 {
		t.Fatalf("hour kills = %d", sum)
	}
	if len(out.Groups) != 1 || out.Groups[0].Name != "" || out.Groups[0].Kills != 2 {
		t.Fatalf("groups = %+v", out.Groups)
	}
	if out.Biggest == nil || out.Biggest.ID != 2 {
		t.Fatalf("biggest = %+v", out.Biggest)
	}
	if len(out.Kills) != 2 || out.Kills[0].ID != 2 || out.Kills[1].ID != 1 {
		t.Fatalf("kills = %+v", out.Kills)
	}
	if len(out.Recent) != 2 || out.Recent[0].ID != 1 || out.Recent[1].ID != 2 || !out.Recent[1].Ganked || out.Recent[1].Value != 30 {
		t.Fatalf("recent = %+v", out.Recent)
	}
	if d := now.Sub(out.RecentSince); d < 59*time.Minute || d > 61*time.Minute {
		if !out.RecentSince.Equal(day) {
			t.Fatalf("recent_since = %v", out.RecentSince)
		}
	}
}

func TestKillsTodayEmpty(t *testing.T) {
	e := newEnv(t)
	c := e.signedIn(e.newClient(), adminID)
	got := c.mustStatus(200, "GET", "/api/kills/today", "")
	for _, want := range []string{`"biggest":null`, `"kills":[]`, `"groups":[]`, `"recent":[]`} {
		if !strings.Contains(got, want) {
			t.Fatalf("body lacks %s: %s", want, got)
		}
	}
}

func TestKillsTodaySystems(t *testing.T) {
	e := newEnv(t)
	c := e.signedIn(e.newClient(), adminID)
	at := time.Now().UTC()
	if _, err := e.st.UpsertKillmails(context.Background(), []killmail.Killmail{
		{ID: 1, Hash: "h", Time: at, SystemID: 30000001, Labels: []string{"ganked"}, TotalValue: 900, LabelSource: killmail.SourceLive},
		{ID: 2, Hash: "h", Time: at, SystemID: 30000002, Labels: []string{}, TotalValue: 30, LabelSource: killmail.SourceLive},
	}); err != nil {
		t.Fatal(err)
	}
	type idJSON struct {
		ID int64 `json:"killmail_id"`
	}
	var out struct {
		Totals struct {
			Kills int     `json:"kills"`
			Ganks int     `json:"ganks"`
			ISK   float64 `json:"isk"`
		} `json:"totals"`
		Hours []struct {
			Kills int `json:"kills"`
		} `json:"hours"`
		Groups []struct {
			Kills int `json:"kills"`
		} `json:"groups"`
		Biggest *idJSON  `json:"biggest"`
		Kills   []idJSON `json:"kills"`
		Recent  []idJSON `json:"recent"`
	}
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/kills/today?systems=30000002", "")), &out); err != nil {
		t.Fatal(err)
	}
	if out.Totals.Kills != 1 || out.Totals.Ganks != 0 || out.Totals.ISK != 30 {
		t.Fatalf("totals = %+v", out.Totals)
	}
	sum := 0
	for _, h := range out.Hours {
		sum += h.Kills
	}
	if sum != 1 || len(out.Groups) != 1 || out.Groups[0].Kills != 1 {
		t.Fatalf("hour kills = %d, groups = %+v", sum, out.Groups)
	}
	if out.Biggest == nil || out.Biggest.ID != 2 {
		t.Fatalf("biggest = %+v", out.Biggest)
	}
	if len(out.Kills) != 1 || out.Kills[0].ID != 2 || len(out.Recent) != 1 || out.Recent[0].ID != 2 {
		t.Fatalf("kills = %+v, recent = %+v", out.Kills, out.Recent)
	}
}

func TestKillsTodayBadSystems(t *testing.T) {
	e := newEnv(t)
	c := e.signedIn(e.newClient(), adminID)
	ids := func(n int) string {
		var out []string
		for i := range n {
			out = append(out, strconv.Itoa(30000001+i))
		}
		return strings.Join(out, ",")
	}
	for _, bad := range []string{"", "abc", "0", "-1", "31000005", "30000001,", ids(21)} {
		c.mustStatus(400, "GET", "/api/kills/today?systems="+bad, "")
	}
	for _, good := range []string{ids(20), ids(20) + ",30000001"} {
		c.mustStatus(200, "GET", "/api/kills/today?systems="+good, "")
	}
}
