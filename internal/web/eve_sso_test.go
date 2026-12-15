package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// fakeEVEJWT builds an unsigned-looking EVE access token: the app does not
// check the signature, only the claims.
func fakeEVEJWT(claims map[string]any) string {
	h, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	p, _ := json.Marshal(claims)
	return base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(p) + ".sig"
}

func TestParseEVEToken(t *testing.T) {
	now := time.Now()
	claims := func(mod func(map[string]any)) string {
		c := map[string]any{
			"sub": "CHARACTER:EVE:2117654321", "name": "Some Capsuleer",
			"iss": "https://login.eveonline.com", "aud": []string{"cid-eve", "EVE Online"},
			"exp": now.Add(10 * time.Minute).Unix(),
		}
		if mod != nil {
			mod(c)
		}
		return fakeEVEJWT(c)
	}
	p, err := parseEVEToken(claims(nil), "cid-eve", now)
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != "eve:2117654321" || p.Name != "Some Capsuleer" ||
		p.AvatarURL != "https://images.evetech.net/characters/2117654321/portrait" {
		t.Fatalf("profile = %+v", p)
	}
	for name, tok := range map[string]string{
		"bare issuer host": claims(func(c map[string]any) { c["iss"] = "login.eveonline.com" }),
		"string audience":  claims(func(c map[string]any) { c["aud"] = "cid-eve" }),
	} {
		if _, err := parseEVEToken(tok, "cid-eve", now); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, tok := range map[string]string{
		"wrong audience": claims(func(c map[string]any) { c["aud"] = []string{"other"} }),
		"wrong issuer":   claims(func(c map[string]any) { c["iss"] = "https://evil.example" }),
		"expired":        claims(func(c map[string]any) { c["exp"] = now.Add(-time.Minute).Unix() }),
		"bad sub":        claims(func(c map[string]any) { c["sub"] = "CHARACTER:EVE:abc" }),
		"not a character": claims(func(c map[string]any) {
			c["sub"] = "CORPORATION:EVE:1"
		}),
		"empty name": claims(func(c map[string]any) { c["name"] = "" }),
		"two parts":  "aaa.bbb",
		"not base64": "aaa.!!!.ccc",
	} {
		if _, err := parseEVEToken(tok, "cid-eve", now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestEVELoginUnknownCharacterGetsAccessNeeded(t *testing.T) {
	e := newEnvWithEVE(t)
	c := e.newClient()
	cb := c.loginEVE("2117654321")
	if cb.StatusCode != http.StatusFound || cb.Header.Get("Location") != "/access-needed" {
		t.Fatalf("callback = %d -> %q", cb.StatusCode, cb.Header.Get("Location"))
	}
	if page := c.mustStatus(200, "GET", "/access-needed", ""); !strings.Contains(page, "eve:2117654321") || !strings.Contains(page, "EVE character ID") {
		t.Fatalf("access-needed page lacks the EVE ID: %s", page)
	}
	if lookup, manage, _ := c.me(); lookup || manage {
		t.Fatal("unknown character must have no permissions")
	}
}

func TestEVELoginAddedCharacterHasAccess(t *testing.T) {
	e := newEnvWithEVE(t)
	if _, err := e.st.AddUser(context.Background(), "eve:2117654321", true, false); err != nil {
		t.Fatal(err)
	}
	c := e.newClient()
	cb := c.loginEVE("2117654321")
	if cb.StatusCode != http.StatusFound || cb.Header.Get("Location") != "/" {
		t.Fatalf("callback = %d -> %q", cb.StatusCode, cb.Header.Get("Location"))
	}
	if lookup, _, _ := c.me(); !lookup {
		t.Fatal("added character must have lookup access")
	}
	if out := c.mustStatus(200, "GET", "/api/me", ""); !strings.Contains(out, `"Char 211"`) {
		t.Fatalf("me = %s, want username Char 211", out)
	}
	u, ok, err := e.st.GetUser(context.Background(), "eve:2117654321")
	if err != nil || !ok {
		t.Fatalf("user row: %v %v", ok, err)
	}
	if u.Username != "Char 211" || u.AvatarURL != "https://images.evetech.net/characters/2117654321/portrait" {
		t.Fatalf("row = %+v", u)
	}
}

func TestEVESuperAdminFromEnv(t *testing.T) {
	e := newEnvWithEVE(t)
	e.deps.Auth.SuperAdminUserIDs = []string{adminID, "eve:90000001"}
	e.rebuild()
	c := e.newClient()
	c.loginEVE("90000001")
	if lookup, manage, super := c.me(); !lookup || !manage || !super {
		t.Fatalf("super-admin = %v %v %v", lookup, manage, super)
	}
}

func TestEVECallbackRejectsWrongAudience(t *testing.T) {
	e := newEnvWithEVE(t)
	c := e.newClient()
	cb := c.loginEVE("badaud")
	if cb.StatusCode != http.StatusBadGateway {
		t.Fatalf("wrong audience = %d, want 502", cb.StatusCode)
	}
	for _, ck := range cb.Cookies() {
		if ck.Name == sessionCookieName && ck.Value != "" && ck.MaxAge >= 0 {
			t.Fatal("wrong audience must not set a session cookie")
		}
	}
	appURL, _ := url.Parse(e.app.URL)
	for _, ck := range c.Jar.Cookies(appURL) {
		if ck.Name == sessionCookieName {
			t.Fatal("session cookie stored")
		}
	}
}

func TestEVECallbackRejectsBadState(t *testing.T) {
	e := newEnvWithEVE(t)
	c := e.newClient()
	resp, _ := c.Get(e.app.URL + "/auth/eve/callback?code=2117654321&state=forged")
	_ = resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("forged state = %d", resp.StatusCode)
	}
	// A state is single use.
	resp, _ = c.Get(e.app.URL + "/auth/eve")
	_ = resp.Body.Close()
	loc, _ := url.Parse(resp.Header.Get("Location"))
	cb := e.app.URL + "/auth/eve/callback?code=2117654321&state=" + loc.Query().Get("state")
	for i, want := range []int{302, 400} {
		r, _ := c.Get(cb)
		_ = r.Body.Close()
		if r.StatusCode != want {
			t.Fatalf("callback #%d = %d, want %d", i, r.StatusCode, want)
		}
	}
}

func TestLoginChooser(t *testing.T) {
	e := newEnvWithEVE(t)
	c := e.newClient()
	resp, err := c.Get(e.app.URL + "/auth/login")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("chooser = %d, cache %q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}
	if code, body := c.do("GET", "/auth/login", ""); code != 200 ||
		!strings.Contains(body, "/auth/discord") || !strings.Contains(body, "/auth/eve") {
		t.Fatalf("chooser body = %d %s", code, body)
	}
	// Each start redirects to its own provider.
	r, _ := c.Get(e.app.URL + "/auth/discord")
	_ = r.Body.Close()
	if r.StatusCode != 302 || !strings.HasPrefix(r.Header.Get("Location"), e.deps.Auth.AuthorizeURL) {
		t.Fatalf("/auth/discord = %d -> %q", r.StatusCode, r.Header.Get("Location"))
	}

	// EVE only: straight to EVE, with no scope.
	e.deps.Auth.ClientID = ""
	e.rebuild()
	r, _ = c.Get(e.app.URL + "/auth/login")
	_ = r.Body.Close()
	loc, _ := url.Parse(r.Header.Get("Location"))
	if r.StatusCode != 302 || !strings.HasPrefix(r.Header.Get("Location"), e.deps.Auth.EVEAuthorizeURL) {
		t.Fatalf("eve-only login = %d -> %q", r.StatusCode, r.Header.Get("Location"))
	}
	q := loc.Query()
	if _, has := q["scope"]; has || q.Get("client_id") != "cid-eve" || q.Get("response_type") != "code" ||
		q.Get("state") == "" || q.Get("redirect_uri") != "http://app.test/auth/eve/callback" {
		t.Fatalf("eve authorize query = %v", q)
	}

	// Neither: 503.
	e.deps.Auth.EVEClientID = ""
	e.rebuild()
	if code, _ := c.do("GET", "/auth/login", ""); code != 503 {
		t.Fatalf("no providers = %d, want 503", code)
	}
}

func TestMeReportsProvider(t *testing.T) {
	e := newEnvWithEVE(t)
	ev := e.newClient()
	ev.loginEVE("2117654321")
	if out := ev.mustStatus(200, "GET", "/api/me", ""); !strings.Contains(out, `"provider":"eve"`) {
		t.Fatalf("eve me = %s, want provider eve", out)
	}
	dc := newEnv(t).newClient()
	dc.login(userID)
	if out := dc.mustStatus(200, "GET", "/api/me", ""); !strings.Contains(out, `"provider":"discord"`) {
		t.Fatalf("discord me = %s, want provider discord", out)
	}
}

// EVE accepts plain-http callbacks only for localhost, so on the LAN listener
// EVE login is offered only when the page was opened as localhost.
func TestEVEHiddenOnLANUnlessLocalhost(t *testing.T) {
	e := newEnvWithEVE(t)
	lan := httptest.NewServer(MarkLocal(NewServer(e.deps)))
	t.Cleanup(lan.Close)
	c := e.newClient()
	get := func(host, path string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest("GET", lan.URL+path, nil)
		req.Host = host
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp
	}
	port := strings.TrimPrefix(lan.URL, "http://127.0.0.1:")

	// Opened by LAN address: Discord only, straight to it; the EVE start is off.
	if r := get("127.0.0.1:"+port, "/auth/login"); r.StatusCode != 302 ||
		!strings.HasPrefix(r.Header.Get("Location"), e.deps.Auth.AuthorizeURL) {
		t.Fatalf("LAN-address login = %d -> %q, want straight to Discord", r.StatusCode, r.Header.Get("Location"))
	}
	if r := get("127.0.0.1:"+port, "/auth/eve"); r.StatusCode != 503 {
		t.Fatalf("LAN-address /auth/eve = %d, want 503", r.StatusCode)
	}

	// Opened as localhost: both offered, EVE redirect built from that host.
	if r := get("localhost:"+port, "/auth/login"); r.StatusCode != 200 {
		t.Fatalf("localhost login = %d, want the chooser", r.StatusCode)
	}
	r := get("localhost:"+port, "/auth/eve")
	loc, _ := url.Parse(r.Header.Get("Location"))
	if want := "http://localhost:" + port + "/auth/eve/callback"; r.StatusCode != 302 || loc.Query().Get("redirect_uri") != want {
		t.Fatalf("localhost /auth/eve = %d -> %q, want redirect_uri %q", r.StatusCode, r.Header.Get("Location"), want)
	}
}
