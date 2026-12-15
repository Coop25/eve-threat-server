package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Coop25/eve-threat-server/internal/store"
)

// link runs a link round trip: POST /auth/link/{provider}, then the provider
// callback with code (a Discord ID or EVE character ID) and the state.
func (c *client) link(provider, code string) *http.Response {
	c.e.t.Helper()
	req, _ := http.NewRequest("POST", c.e.app.URL+"/auth/link/"+provider, nil)
	resp, err := c.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	_ = resp.Body.Close()
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || loc.Query().Get("state") == "" {
		c.e.t.Fatalf("link start = %d -> %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	callback := "/auth/callback"
	if provider == "eve" {
		callback = "/auth/eve/callback"
	}
	cb, err := c.Get(c.e.app.URL + callback + "?code=" + code + "&state=" + loc.Query().Get("state"))
	if err != nil {
		c.e.t.Fatal(err)
	}
	_ = cb.Body.Close()
	return cb
}

func TestLinkEVEToDiscordAccount(t *testing.T) {
	e := newEnvWithEVE(t)
	ctx := context.Background()
	if _, err := e.st.AddUser(ctx, userID, true, false); err != nil {
		t.Fatal(err)
	}
	c := e.newClient()
	c.loginDiscord(userID)
	cb := c.link("eve", "90000001")
	if got := cb.Header.Get("Location"); got != "/profile?linked=eve" {
		t.Fatalf("link callback -> %q", got)
	}
	// Still signed in as the Discord account.
	if out := c.mustStatus(200, "GET", "/api/me", ""); !strings.Contains(out, `"id":"`+userID+`"`) ||
		!strings.Contains(out, `"id":"eve:90000001"`) {
		t.Fatalf("me = %s", out)
	}

	// Signing in with the character opens the same account.
	alt := e.newClient()
	if cb := alt.loginEVE("90000001"); cb.Header.Get("Location") != "/" {
		t.Fatalf("alt login -> %q", cb.Header.Get("Location"))
	}
	out := alt.mustStatus(200, "GET", "/api/me", "")
	if !strings.Contains(out, `"id":"`+userID+`"`) || !strings.Contains(out, `"current":true`) {
		t.Fatalf("alt me = %s", out)
	}
	if lookup, _, _ := alt.me(); !lookup {
		t.Fatal("linked login must have the account's access")
	}
	if u, _, _ := e.st.GetUser(ctx, userID); u.Username != "Name 200" {
		t.Fatalf("account name must stay the primary login's: %+v", u)
	}

	// Unlinking ends the character's session at once; the user cannot unlink
	// the login they are signed in with.
	alt.mustStatus(400, "DELETE", "/api/me/logins/eve:90000001", "")
	c.mustStatus(204, "DELETE", "/api/me/logins/eve:90000001", "")
	alt.mustStatus(401, "GET", "/api/me", "")
	c.mustStatus(404, "DELETE", "/api/me/logins/eve:90000001", "")
	if cb := alt.loginEVE("90000001"); cb.Header.Get("Location") != "/access-needed" {
		t.Fatalf("unlinked login -> %q", cb.Header.Get("Location"))
	}
}

func TestLinkMergesExistingAccount(t *testing.T) {
	e := newEnvWithEVE(t)
	ctx := context.Background()
	if _, err := e.st.AddUser(ctx, userID, true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.AddUser(ctx, "eve:90000001", false, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.PutStanding(ctx, store.StandingEntry{OwnerUserID: "eve:90000001", Kind: "character",
		EntityID: 5, Name: "Friend", Standing: "blue"}); err != nil {
		t.Fatal(err)
	}
	old := e.newClient()
	old.loginEVE("90000001")

	c := e.newClient()
	c.loginDiscord(userID)
	if got := c.link("eve", "90000001").Header.Get("Location"); got != "/profile?linked=eve&merged=1" {
		t.Fatalf("link callback -> %q", got)
	}
	if lookup, manage, _ := c.me(); !lookup || !manage {
		t.Fatalf("permissions not combined: %v %v", lookup, manage)
	}
	if st, _ := e.st.ListStandings(ctx, userID); len(st) != 1 {
		t.Fatalf("standings not merged: %+v", st)
	}
	// The absorbed account's old session is gone; a fresh sign-in lands in the account.
	old.mustStatus(401, "GET", "/api/me", "")
	old.loginEVE("90000001")
	if out := old.mustStatus(200, "GET", "/api/me", ""); !strings.Contains(out, `"id":"`+userID+`"`) {
		t.Fatalf("me = %s", out)
	}
	if removed := e.removedIDs(); len(removed) != 1 || removed[0] != "eve:90000001" {
		t.Fatalf("absorbed account's streams not closed: %v", removed)
	}
}

func TestLinkGuards(t *testing.T) {
	e := newEnvWithEVE(t)
	ctx := context.Background()

	// No session: back to sign-in. No access: refused.
	anon := e.newClient()
	req, _ := http.NewRequest("POST", e.app.URL+"/auth/link/eve", nil)
	resp, err := anon.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/auth/login" {
		t.Fatalf("anonymous link = %d -> %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	stranger := e.newClient()
	stranger.loginDiscord(otherID)
	stranger.mustStatus(403, "POST", "/auth/link/eve", "")

	if _, err := e.st.AddUser(ctx, userID, true, false); err != nil {
		t.Fatal(err)
	}
	c := e.newClient()
	c.loginDiscord(userID)
	c.mustStatus(404, "POST", "/auth/link/github", "")

	// A cross-site page cannot start a link.
	req, _ = http.NewRequest("POST", e.app.URL+"/auth/link/eve", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err = c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("cross-site link start = %d", resp.StatusCode)
	}

}

// The link cookie names the account it was started for: signing in as
// someone else in between turns the round trip into a refused link.
func TestLinkCookieBoundToAccount(t *testing.T) {
	e := newEnvWithEVE(t)
	ctx := context.Background()
	if _, err := e.st.AddUser(ctx, userID, true, false); err != nil {
		t.Fatal(err)
	}
	c := e.newClient()
	c.loginDiscord(userID)
	req, _ := http.NewRequest("POST", e.app.URL+"/auth/link/eve", nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	state, _ := url.Parse(resp.Header.Get("Location"))
	if _, err := e.st.AddUser(ctx, otherID, true, false); err != nil {
		t.Fatal(err)
	}
	other := e.newClient()
	other.loginDiscord(otherID)
	appURL, _ := url.Parse(e.app.URL)
	for _, k := range other.Jar.Cookies(appURL) {
		if k.Name == sessionCookieName {
			c.Jar.SetCookies(appURL, []*http.Cookie{k})
		}
	}
	cb, _ := c.Get(e.app.URL + "/auth/eve/callback?code=90000001&state=" + state.Query().Get("state"))
	_ = cb.Body.Close()
	if got := cb.Header.Get("Location"); got != "/profile?link_error=session" {
		t.Fatalf("mismatched link -> %d %q", cb.StatusCode, got)
	}
	if acct, ok, _ := e.st.AccountForLogin(ctx, "eve:90000001"); ok {
		t.Fatalf("linked to %s", acct)
	}
}

// A login an admin removed cannot come back through a link.
func TestLinkRemovedLoginRefused(t *testing.T) {
	e := newEnvWithEVE(t)
	ctx := context.Background()
	if _, err := e.st.AddUser(ctx, userID, true, false); err != nil {
		t.Fatal(err)
	}
	c := e.newClient()
	c.loginDiscord(userID)
	if _, err := e.st.AddUser(ctx, "eve:90000002", true, false); err != nil {
		t.Fatal(err)
	}
	if err := e.st.RemoveUser(ctx, "eve:90000002"); err != nil {
		t.Fatal(err)
	}
	if got := c.link("eve", "90000002").Header.Get("Location"); got != "/profile?link_error=removed" {
		t.Fatalf("removed login link -> %q", got)
	}
}

func TestSuperAdminThroughLinkedLogin(t *testing.T) {
	e := newEnvWithEVE(t)
	e.deps.Auth.SuperAdminUserIDs = []string{"eve:90000009"}
	e.rebuild()
	ctx := context.Background()
	if _, err := e.st.AddUser(ctx, userID, true, false); err != nil {
		t.Fatal(err)
	}
	c := e.newClient()
	c.loginDiscord(userID)
	c.link("eve", "90000009")
	if _, _, super := c.me(); !super {
		t.Fatal("account with a super-admin login must be a super-admin")
	}
	alt := e.newClient()
	alt.loginEVE("90000009")
	if _, found, _ := e.st.GetUser(ctx, "eve:90000009"); found {
		t.Fatal("signing in with a linked super-admin login must not create its own row")
	}
	out := c.mustStatus(200, "GET", "/api/admin/users", "")
	if strings.Count(out, `"user_id"`) != 1 || !strings.Contains(out, `"is_super_admin":true`) {
		t.Fatalf("users = %s", out)
	}
	c.mustStatus(403, "PATCH", "/api/admin/users/"+userID, `{"can_lookup":false}`)
}

func TestAdminLinkedLogins(t *testing.T) {
	e := newEnvWithEVE(t)
	ctx := context.Background()
	if _, err := e.st.AddUser(ctx, userID, true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.LinkLogin(ctx, userID, store.DiscordUser{ID: "eve:90000001", Username: "Alt"}); err != nil {
		t.Fatal(err)
	}
	admin := e.newClient()
	admin.loginDiscord(adminID)
	if out := admin.mustStatus(200, "GET", "/api/admin/users", ""); !strings.Contains(out, `"id":"eve:90000001"`) {
		t.Fatalf("users = %s", out)
	}
	if out := admin.mustStatus(409, "POST", "/api/admin/users", `{"user_id":"eve:90000001","can_lookup":true}`); !strings.Contains(out, userID) {
		t.Fatalf("add linked = %s", out)
	}
	admin.mustStatus(204, "DELETE", "/api/admin/users/"+userID+"/logins/eve:90000001", "")
	admin.mustStatus(404, "DELETE", "/api/admin/users/"+userID+"/logins/eve:90000001", "")
}
