package web

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
)

type standingsJSON struct {
	Server        []standingEntryJSON `json:"server"`
	Personal      []standingEntryJSON `json:"personal"`
	CanEditServer bool                `json:"can_edit_server"`
}

func getStandings(t *testing.T, c *client) standingsJSON {
	t.Helper()
	var out standingsJSON
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/standings", "")), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestStandingsPersonalIsPrivate(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	a := e.signedIn(admin, userID)
	b := e.signedIn(admin, otherID)
	a.mustStatus(200, "POST", "/api/standings", `{"scope":"personal","kind":"character","id":7,"name":"Alt","standing":"watch","note":"scout"}`)
	got := getStandings(t, a)
	if len(got.Personal) != 1 || got.Personal[0].Name != "Alt" || got.Personal[0].Level != "high" || got.CanEditServer {
		t.Fatalf("a = %+v", got)
	}
	if got := getStandings(t, b); len(got.Personal) != 0 || len(got.Server) != 0 {
		t.Fatalf("b sees %+v", got)
	}
}

func TestStandingsServerNeedsManageUsers(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	u := e.signedIn(admin, userID)
	body := `{"scope":"server","kind":"corporation","id":5,"name":"Friends Corp","standing":"blue"}`
	u.mustStatus(403, "POST", "/api/standings", body)
	u.mustStatus(403, "DELETE", "/api/standings/server/corporation/5", "")
	admin.mustStatus(200, "POST", "/api/standings", body)
	got := getStandings(t, u)
	if len(got.Server) != 1 || got.Server[0].Name != "Friends Corp" || got.Server[0].Level != "" {
		t.Fatalf("u sees %+v", got)
	}
	if !getStandings(t, admin).CanEditServer {
		t.Fatal("admin cannot edit the server list")
	}
}

func TestStandingsAddByName(t *testing.T) {
	e := newEnv(t)
	c := e.newClient()
	c.login(adminID)
	c.mustStatus(200, "POST", "/api/standings", `{"scope":"personal","kind":"alliance","name":" goons ","standing":"blue"}`)
	got := getStandings(t, c)
	if len(got.Personal) != 1 || got.Personal[0].ID != 99 || got.Personal[0].Name != "Goons" {
		t.Fatalf("personal = %+v", got.Personal)
	}
	out := c.mustStatus(404, "POST", "/api/standings", `{"scope":"personal","kind":"corporation","name":"Nobody","standing":"blue"}`)
	if !strings.Contains(out, `no corporation named \"Nobody\"`) {
		t.Fatalf("404 body = %s", out)
	}
	c.mustStatus(400, "POST", "/api/standings", `{"scope":"personal","kind":"alliance","name":"goons","standing":"watch","level":"low"}`)
	c.mustStatus(400, "POST", "/api/standings", `{"scope":"galaxy","kind":"alliance","name":"goons","standing":"blue"}`)
	c.mustStatus(400, "POST", "/api/standings", `{"scope":"personal","kind":"alliance","name":"","standing":"blue"}`)
}

func TestStandingsDelete(t *testing.T) {
	e := newEnv(t)
	c := e.newClient()
	c.login(adminID)
	c.mustStatus(200, "POST", "/api/standings", `{"scope":"personal","kind":"character","id":7,"name":"Alt","standing":"blue"}`)
	c.mustStatus(204, "DELETE", "/api/standings/personal/character/7", "")
	c.mustStatus(404, "DELETE", "/api/standings/personal/character/7", "")
	c.mustStatus(400, "DELETE", "/api/standings/personal/character/x", "")
}

func TestStandingsEditReconnectsStream(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	u := e.signedIn(admin, userID)
	mine := admin.openStream()
	theirs := u.openStream()
	admin.mustStatus(200, "POST", "/api/standings", `{"scope":"personal","kind":"character","id":7,"name":"Alt","standing":"blue"}`)
	if ev := mine.nextAny(); ev.typ != "lists_changed" {
		t.Fatalf("event = %+v, want lists_changed", ev)
	}
	mine.closed()
	theirs.quiet()
	admin.mustStatus(200, "POST", "/api/standings", `{"scope":"server","kind":"character","id":8,"name":"Alt2","standing":"blue"}`)
	if ev := theirs.nextAny(); ev.typ != "lists_changed" {
		t.Fatalf("event = %+v, want lists_changed", ev)
	}
	theirs.closed()
}

func TestStreamUsesLists(t *testing.T) {
	e := newEnv(t)
	c := e.newClient()
	c.login(adminID)
	c.mustStatus(200, "POST", "/api/standings", `{"scope":"personal","kind":"character","id":7,"name":"Alt","standing":"blue"}`)
	s := c.openStream()
	c.mustStatus(200, "POST", "/api/scans", `{"text":"Bob","system":"tama"}`)
	s.next().card(t)
	e.cards.mu.Lock()
	l := e.cards.lists
	e.cards.mu.Unlock()
	if l == nil || l.Characters[7].Standing != "blue" {
		t.Fatalf("scored with lists %+v, want character 7 blue", l)
	}
}

// With an id, the stored name is the server's own, not what the client sent;
// an id the server has never seen is refused.
func TestStandingsIDUsesKnownName(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if err := e.st.SaveCharacters(ctx, []store.Character{{ID: 7, Name: "Alt Pilot", AffiliationCheckedAt: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	d := e.deps
	d.Names = e.st
	ts := httptest.NewServer(NewServer(d))
	t.Cleanup(ts.Close)
	e.app = ts
	admin := e.newClient()
	admin.login(adminID)
	c := e.signedIn(admin, userID)
	c.mustStatus(200, "POST", "/api/standings", `{"scope":"personal","kind":"character","id":7,"name":"Not Their Name","standing":"blue"}`)
	if got := getStandings(t, c); len(got.Personal) != 1 || got.Personal[0].Name != "Alt Pilot" {
		t.Fatalf("stored %+v, want the server's name Alt Pilot", got.Personal)
	}
	c.mustStatus(404, "POST", "/api/standings", `{"scope":"personal","kind":"character","id":8,"name":"Anyone","standing":"blue"}`)
}
