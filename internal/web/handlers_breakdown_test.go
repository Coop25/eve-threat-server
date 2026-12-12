package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/scan"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

// fakeBreakdowns knows character 2001 (one kill) and 2002 (no kills) and
// records the last call.
type fakeBreakdowns struct {
	mu     sync.Mutex
	calls  int
	id     int64
	system int32
	set    threat.Settings
	err    error
}

func (f *fakeBreakdowns) KillBreakdown(_ context.Context, id int64, system int32, set threat.Settings) (scan.Breakdown, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.id, f.system, f.set = id, system, set
	if f.err != nil {
		return scan.Breakdown{}, f.err
	}
	b := scan.Breakdown{
		Capsuleer: scan.BreakdownCapsuleer{CharacterID: id, Name: "<b>Anti</b>"},
		SystemID:  system,
		Summary:   scan.BreakdownSummary{Level: threat.LevelLow, WindowDays: 90, ByCategory: []scan.CategoryCount{}},
		Kills:     []scan.BreakdownKill{},
	}
	switch id {
	case 2001:
		b.Summary.Kills = 1
		b.Summary.ByCategory = append(b.Summary.ByCategory, scan.CategoryCount{Category: threat.CategoryAntiGank, Label: "Shooting gankers", Count: 1})
		b.Kills = append(b.Kills, scan.BreakdownKill{KillmailID: 77, Time: time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC),
			Category: threat.CategoryAntiGank, ZkillURL: "https://zkillboard.com/kill/77/"})
	case 2002:
	default:
		return scan.Breakdown{}, scan.ErrUnknownCharacter
	}
	return b, nil
}

func (f *fakeBreakdowns) last() (int, int64, int32, threat.Settings) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, f.id, f.system, f.set
}

func TestBreakdownNeedsLookup(t *testing.T) {
	e := newEnv(t)
	anon := e.newClient()
	anon.mustStatus(http.StatusUnauthorized, "GET", "/api/capsuleers/2001/breakdown", "")
	admin := e.newClient()
	admin.login(adminID)
	admin.mustStatus(201, "POST", "/api/admin/users", `{"user_id":"`+userID+`","can_lookup":false,"can_manage_users":true}`)
	c := e.newClient()
	c.login(userID)
	c.mustStatus(http.StatusForbidden, "GET", "/api/capsuleers/2001/breakdown", "")
	if calls, _, _, _ := e.breakdowns.last(); calls != 0 {
		t.Fatalf("%d breakdowns built for refused requests", calls)
	}
}

func TestBreakdownBadRequests(t *testing.T) {
	e := newEnv(t)
	c := e.newClient()
	c.login(adminID)
	for _, path := range []string{
		"/api/capsuleers/abc/breakdown", "/api/capsuleers/0/breakdown", "/api/capsuleers/-5/breakdown",
		"/api/capsuleers/99999999999999999999/breakdown",
		"/api/capsuleers/2001/breakdown?system=Jita", "/api/capsuleers/2001/breakdown?system=-1",
	} {
		if got, out := c.do("GET", path, ""); got != http.StatusBadRequest || !strings.Contains(out, `"error"`) {
			t.Errorf("GET %s = %d %s, want 400", path, got, out)
		}
	}
	if got, out := c.do("GET", "/api/capsuleers/42/breakdown", ""); got != http.StatusNotFound || !strings.Contains(out, "not known") {
		t.Errorf("unknown capsuleer = %d %s, want 404", got, out)
	}
	e.breakdowns.mu.Lock()
	e.breakdowns.err = errors.New("db down")
	e.breakdowns.mu.Unlock()
	if got, out := c.do("GET", "/api/capsuleers/2001/breakdown", ""); got != http.StatusInternalServerError || strings.Contains(out, "db down") {
		t.Errorf("store error = %d %s, want 500 without the cause", got, out)
	}
}

func TestBreakdownUsesSavedSettingsAndSystem(t *testing.T) {
	e := newEnv(t)
	c := e.newClient()
	c.login(adminID)
	put := `{"window":"30d","space_filter":"highsec","include_structures":false,"include_deployables":true,` +
		`"include_padding":true,"high_threat_kills":4,"high_threat_ganks":2,"nearby_jumps":3,"alert_sound":false}`
	c.mustStatus(200, "PUT", "/api/me/settings", put)

	out := c.mustStatus(200, "GET", "/api/capsuleers/2001/breakdown?system="+itoa32(sysJita), "")
	_, id, sys, set := e.breakdowns.last()
	if id != 2001 || sys != sysJita {
		t.Fatalf("breakdown of %d in %d", id, sys)
	}
	if set.Window != 30*day || set.SpaceFilter != "highsec" || set.IncludeStructures || set.HighThreatKills != 4 || set.HighThreatGanks != 2 || set.NearbyJumps != 3 {
		t.Fatalf("settings = %+v, want the saved ones", set)
	}
	var b struct {
		Capsuleer struct {
			CharacterID int64  `json:"character_id"`
			Name        string `json:"name"`
		} `json:"capsuleer"`
		SystemID int32 `json:"system_id"`
		Summary  struct {
			Kills      int    `json:"kills"`
			Level      string `json:"level"`
			WindowDays int    `json:"window_days"`
			ByCategory []struct {
				Category string `json:"category"`
				Count    int    `json:"count"`
			} `json:"by_category"`
		} `json:"summary"`
		Kills []struct {
			KillmailID int64  `json:"killmail_id"`
			Category   string `json:"category"`
			ZkillURL   string `json:"zkill_url"`
		} `json:"kills"`
	}
	if err := json.Unmarshal([]byte(out), &b); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if b.Capsuleer.CharacterID != 2001 || b.Capsuleer.Name != "<b>Anti</b>" || b.SystemID != sysJita || b.Summary.Kills != 1 ||
		b.Summary.Level != "low" || b.Summary.WindowDays != 90 || len(b.Summary.ByCategory) != 1 || len(b.Kills) != 1 ||
		b.Kills[0].ZkillURL != "https://zkillboard.com/kill/77/" || b.Kills[0].Category != "anti_gank" {
		t.Fatalf("breakdown = %+v", b)
	}

	// No system: 0. No kills: empty lists, not null.
	out = c.mustStatus(200, "GET", "/api/capsuleers/2002/breakdown", "")
	if _, _, sys, _ := e.breakdowns.last(); sys != 0 {
		t.Fatalf("system = %d, want 0", sys)
	}
	if !strings.Contains(out, `"kills":[]`) || !strings.Contains(out, `"by_category":[]`) {
		t.Fatalf("empty breakdown = %s", out)
	}
	// An unknown system ID still scores, as an unknown system.
	c.mustStatus(200, "GET", "/api/capsuleers/2002/breakdown?system=12345", "")
	if _, _, sys, _ := e.breakdowns.last(); sys != 0 {
		t.Fatalf("unknown system = %d, want 0", sys)
	}
}

func itoa32(n int32) string {
	b, _ := json.Marshal(n)
	return string(b)
}
