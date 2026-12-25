package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killfeed"
	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/live"
	"github.com/Coop25/eve-threat-server/internal/standings"
	"github.com/Coop25/eve-threat-server/internal/staticdata"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/jackc/pgx/v5"
)

const (
	adminID  = "100000000000000001"
	userID   = "200000000000000002"
	otherID  = "300000000000000003"
	pageHTML = `<p>{{ID_KIND}}</p><code id="uid">{{USER_ID}}</code>`
)

type env struct {
	t       *testing.T
	st      *store.Store
	app     *httptest.Server
	srv     *Server
	removed []string
	mu      sync.Mutex
	deps    Deps
	hub     *live.Hub
	cards   *fakeCards // the hub's card source
	// breakdowns answers /api/capsuleers/{id}/breakdown.
	breakdowns *fakeBreakdowns
	// beforeSubscribe, when set, runs once in the stream handler's last
	// store read, just before it subscribes.
	beforeSubscribe func()
	// frozen, when set (see freeze), is the server's clock; otherwise it is
	// the wall clock. Guarded by mu.
	frozen *time.Time
	// eveURL is the fake EVE SSO server's base URL.
	eveURL string
}

// freeze stops the server's clock at at, for tests that must not depend on
// how long their requests take.
func (e *env) freeze(at time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.frozen = &at
}

// hookedSessions runs the env's beforeSubscribe hook inside LatestScansBySystem.
type hookedSessions struct {
	SessionStore
	e *env
}

func (h hookedSessions) LatestScansBySystem(ctx context.Context, sessionID string, since time.Time) ([]store.Scan, error) {
	h.e.mu.Lock()
	hook := h.e.beforeSubscribe
	h.e.beforeSubscribe = nil
	h.e.mu.Unlock()
	if hook != nil {
		hook()
	}
	return h.e.st.LatestScansBySystem(ctx, sessionID, since)
}

func (e *env) removedIDs() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.removed...)
}

// serve starts another app instance on the same store, secret and fake
// Discord, with the given super-admins (a restart or a second replica).
func (e *env) serve(supers []string) *httptest.Server {
	d := e.deps
	d.Auth.SuperAdminUserIDs = supers
	ts := httptest.NewServer(NewServer(d))
	e.t.Cleanup(ts.Close)
	return ts
}

// newEnv starts the app against fake Discord token and user endpoints. The
// OAuth code doubles as the Discord user ID.
func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, st: store.NewTestStore(t)}
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = r.ParseForm()
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "tok-" + r.PostForm.Get("code")})
		case "/me":
			id := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer tok-")
			_ = json.NewEncoder(w).Encode(map[string]string{"id": id, "username": "user" + id[:3], "global_name": "Name " + id[:3]})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(discord.Close)
	eve := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/token" {
			http.NotFound(w, r)
			return
		}
		if u, p, ok := r.BasicAuth(); !ok || u != "cid-eve" || p != "secret-eve" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = r.ParseForm()
		code := r.PostForm.Get("code")
		aud := []string{"cid-eve", "EVE Online"}
		if code == "badaud" {
			aud = []string{"other"}
			code = "90000009"
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": fakeEVEJWT(map[string]any{
			"sub": "CHARACTER:EVE:" + code, "name": "Char " + code[:3],
			"iss": "https://login.eveonline.com", "aud": aud,
			"exp": time.Now().Add(10 * time.Minute).Unix(),
		})})
	}))
	t.Cleanup(eve.Close)
	e.eveURL = eve.URL
	snap := testSnapshot(t, e.st)
	e.cards = &fakeCards{}
	e.breakdowns = &fakeBreakdowns{}
	e.hub = live.NewHub(e.cards, 2*time.Second, 15*time.Minute, live.Clock{})
	t.Cleanup(e.hub.Close)
	namer := fromKillmailNamer{}
	feed := killfeed.New(namer, func(int32) bool { return true }, time.Now)
	feedCtx, stopFeed := context.WithCancel(context.Background())
	t.Cleanup(stopFeed)
	go func() { _ = feed.Run(feedCtx) }()
	e.deps = Deps{
		DB: e.st, Users: e.st,
		Static: fstest.MapFS{
			"access-needed.html": {Data: []byte(pageHTML)},
			"index.html":         {Data: []byte("<title>index</title>")},
			"map.html":           {Data: []byte("<title>map</title>")},
			"kills.html":         {Data: []byte("<title>kills</title>")},
			"login.html":         {Data: []byte(`<a href="/auth/discord"></a><a href="/auth/eve"></a>`)},
			"app.js":             {Data: []byte("// app")},
			"styles.css":         {Data: []byte("/* css */")},
		},
		Auth: AuthConfig{
			ClientID: "cid", ClientSecret: "secret", RedirectURL: "http://app.test/auth/callback",
			SessionSecret:     strings.Repeat("s", 32),
			SuperAdminUserIDs: []string{adminID},
			AuthorizeURL:      discord.URL + "/authorize",
			TokenURL:          discord.URL + "/token",
			UserURL:           discord.URL + "/me",
			TrustedProxies:    testTrustedProxies(t, "127.0.0.0/8,::1/128", nil),
		},
		OnUserRemoved: func(id string) {
			e.mu.Lock()
			e.removed = append(e.removed, id)
			e.mu.Unlock()
			e.hub.CloseUser(id)
		},
		OnUserAccessChanged: func(id string) { e.hub.CloseUser(id) },
		Sessions:            hookedSessions{SessionStore: e.st, e: e},
		Tokens:              e.st,
		Activity:            e.st,
		Hub:                 e.hub,
		Breakdowns:          e.breakdowns,
		Standings:           e.st,
		Lists:               standings.NewCache(e.st).ListsFor,
		Lookup: func(_ context.Context, kind, name string) (int64, string, bool, error) {
			if kind == "alliance" && strings.EqualFold(name, "goons") {
				return 99, "Goons", true, nil
			}
			return 0, "", false, nil
		},
		FindEntities: func(_ context.Context, name string) ([]store.EntityMatch, error) {
			if strings.EqualFold(name, "goons") {
				// 1 is also cached (under an older name): listed once
				return []store.EntityMatch{{ID: 99, Name: "Goons", Kind: "alliance"}, {ID: 1, Name: "Goons", Kind: "alliance"}}, nil
			}
			return nil, nil
		},
		Systems:       func() SystemIndex { return snap },
		Map:           e.st,
		Kills:         e.st,
		KillFeed:      feed,
		KillNamer:     namer,
		PublicBaseURL: "https://ets.example",
		CardTTL:       15 * time.Minute,
		Now: func() time.Time {
			e.mu.Lock()
			defer e.mu.Unlock()
			if e.frozen != nil {
				return *e.frozen
			}
			return time.Now()
		},
	}
	srv := NewServer(e.deps)
	e.srv = srv
	e.app = httptest.NewServer(srv)
	t.Cleanup(e.app.Close)
	return e
}

// rebuild restarts the app from e.deps, which tests may have changed.
func (e *env) rebuild() {
	e.t.Helper()
	e.srv = NewServer(e.deps)
	e.app = httptest.NewServer(e.srv)
	e.t.Cleanup(e.app.Close)
}

// newEnvWithEVE is newEnv with EVE login configured next to Discord.
func newEnvWithEVE(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.deps.Auth.EVEClientID = "cid-eve"
	e.deps.Auth.EVEClientSecret = "secret-eve"
	e.deps.Auth.EVERedirectURL = "http://app.test/auth/eve/callback"
	e.deps.Auth.EVEAuthorizeURL = e.eveURL + "/authorize"
	e.deps.Auth.EVETokenURL = e.eveURL + "/token"
	e.rebuild()
	return e
}

// testSnapshot loads a few systems into the store and snapshots them.
func testSnapshot(t *testing.T, st *store.Store) *staticdata.Snapshot {
	t.Helper()
	ctx := context.Background()
	if err := st.ReplaceStatic(ctx, "test", []store.StaticSystem{
		{ID: sysTama, Name: "Tama", Security: 0.3},
		{ID: sysJita, Name: "Jita", Security: 0.9},
		{ID: 30000001, Name: "Tanoo", Security: 0.8},
	}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	snap, err := staticdata.NewSnapshot(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

type client struct {
	*http.Client
	e  *env
	ip string // sent as CF-Connecting-IP (the test proxy is trusted)
}

type ipTransport struct{ c *client }

func (t ipTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if t.c.ip != "" {
		r = r.Clone(r.Context())
		r.Header.Set("CF-Connecting-IP", t.c.ip)
	}
	return http.DefaultTransport.RoundTrip(r)
}

func (e *env) newClient() *client {
	jar, _ := cookiejar.New(nil)
	c := &client{e: e}
	c.Client = &http.Client{
		Transport:     ipTransport{c},
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return c
}

// login runs the OAuth dance as Discord user id from /auth/login (which goes
// straight to Discord when only Discord is configured) and returns the
// callback response.
func (c *client) login(id string) *http.Response {
	return c.oauthDance("/auth/login", "/auth/callback", id)
}

// loginDiscord is login started from /auth/discord, for envs that also
// configure EVE (where /auth/login is the chooser page).
func (c *client) loginDiscord(id string) *http.Response {
	return c.oauthDance("/auth/discord", "/auth/callback", id)
}

// loginEVE runs the EVE OAuth dance as character charID (the fake token
// endpoint treats the code as the character ID) and returns the callback
// response.
func (c *client) loginEVE(charID string) *http.Response {
	return c.oauthDance("/auth/eve", "/auth/eve/callback", charID)
}

// oauthDance starts a login at start, then calls callback with code and the
// state the start redirect carried.
func (c *client) oauthDance(start, callback, code string) *http.Response {
	c.e.t.Helper()
	resp, err := c.Get(c.e.app.URL + start)
	if err != nil {
		c.e.t.Fatal(err)
	}
	_ = resp.Body.Close()
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || loc.Query().Get("state") == "" {
		c.e.t.Fatalf("%s redirect = %q", start, resp.Header.Get("Location"))
	}
	cb, err := c.Get(c.e.app.URL + callback + "?code=" + code + "&state=" + loc.Query().Get("state"))
	if err != nil {
		c.e.t.Fatal(err)
	}
	_ = cb.Body.Close()
	return cb
}

func (c *client) do(method, path, body string) (int, string) {
	c.e.t.Helper()
	req, _ := http.NewRequest(method, c.e.app.URL+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (c *client) mustStatus(want int, method, path, body string) string {
	c.e.t.Helper()
	got, out := c.do(method, path, body)
	if got != want {
		c.e.t.Fatalf("%s %s = %d, want %d (%s)", method, path, got, want, out)
	}
	return out
}

func (c *client) me() (lookup, manage, super bool) {
	c.e.t.Helper()
	out := c.mustStatus(200, "GET", "/api/me", "")
	var v struct {
		Permissions map[string]bool `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		c.e.t.Fatal(err)
	}
	return v.Permissions["can_lookup"], v.Permissions["can_manage_users"], v.Permissions["is_super_admin"]
}

func TestLoginUnknownUserGetsAccessNeeded(t *testing.T) {
	e := newEnv(t)
	c := e.newClient()
	cb := c.login(userID)
	if cb.StatusCode != http.StatusFound || cb.Header.Get("Location") != "/access-needed" {
		t.Fatalf("callback = %d -> %q", cb.StatusCode, cb.Header.Get("Location"))
	}
	if page := c.mustStatus(200, "GET", "/access-needed", ""); !strings.Contains(page, userID) || !strings.Contains(page, "Discord user ID") {
		t.Fatalf("access-needed page lacks the Discord ID or its kind: %s", page)
	}
	if lookup, manage, _ := c.me(); lookup || manage {
		t.Fatal("unknown user must have no permissions")
	}
	c.mustStatus(403, "GET", "/api/admin/users", "")
	if users, _ := e.st.ListUsers(context.Background()); len(users) != 0 {
		t.Fatalf("login created users: %+v", users)
	}
}

func TestAdminAddsUserByIDThenLoginHasAccess(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	if cb := admin.login(adminID); cb.Header.Get("Location") != "/" {
		t.Fatalf("super-admin callback -> %q", cb.Header.Get("Location"))
	}
	admin.mustStatus(201, "POST", "/api/admin/users", `{"user_id":"`+userID+`","can_lookup":true,"can_manage_users":false}`)

	c := e.newClient()
	if cb := c.login(userID); cb.Header.Get("Location") != "/" {
		t.Fatalf("added user callback -> %q", cb.Header.Get("Location"))
	}
	if lookup, manage, super := c.me(); !lookup || manage || super {
		t.Fatalf("permissions = %v %v %v", lookup, manage, super)
	}
	if body := admin.mustStatus(200, "GET", "/api/admin/users", ""); !strings.Contains(body, userID) || !strings.Contains(body, "Name 200") {
		t.Fatalf("list = %s", body)
	}
}

func TestAdminGrantsReadAPI(t *testing.T) {
	e := newEnv(t)
	readAPI := func(c *client) bool {
		t.Helper()
		var v struct {
			Permissions map[string]bool `json:"permissions"`
		}
		if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/me", "")), &v); err != nil {
			t.Fatal(err)
		}
		got, ok := v.Permissions["can_read_api"]
		if !ok {
			t.Fatalf("/api/me lacks can_read_api: %+v", v.Permissions)
		}
		return got
	}
	admin := e.newClient()
	admin.login(adminID)
	if !readAPI(admin) {
		t.Fatal("a super-admin can read the API with nothing set")
	}
	if body := admin.mustStatus(200, "GET", "/api/admin/users", ""); !strings.Contains(body, `"can_read_api":true`) {
		t.Fatalf("super-admin view = %s", body)
	}
	admin.mustStatus(201, "POST", "/api/admin/users", `{"user_id":"`+userID+`","can_lookup":true}`)
	c := e.newClient()
	c.login(userID)
	if readAPI(c) {
		t.Fatal("a new user must not read the API")
	}
	c.mustStatus(403, "PATCH", "/api/admin/users/"+userID, `{"can_read_api":true}`)
	if out := admin.mustStatus(200, "PATCH", "/api/admin/users/"+userID, `{"can_read_api":true}`); !strings.Contains(out, `"can_read_api":true`) {
		t.Fatalf("patch = %s", out)
	}
	c.login(userID) // the patch revoked the old session
	if !readAPI(c) {
		t.Fatal("granted permission missing from /api/me")
	}
	// Switching something else leaves it granted.
	for _, body := range []string{`{"can_manage_users":true}`, `{"can_lookup":false}`, `{"can_lookup":true}`} {
		if out := admin.mustStatus(200, "PATCH", "/api/admin/users/"+userID, body); !strings.Contains(out, `"can_read_api":true`) {
			t.Fatalf("patch %s = %s", body, out)
		}
	}
}

func TestAddUserRejectsInvalidID(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	for _, id := range []string{"", "123", "1234567890123456", "123456789012345678901", "12345678901234567x", " 12345678901234567", "../etc/passwd", "eve:123", " 2117654321"} {
		body, _ := json.Marshal(map[string]any{"user_id": id, "can_lookup": true})
		if code, out := admin.do("POST", "/api/admin/users", string(body)); code != 400 {
			t.Errorf("user_id %q = %d (%s), want 400", id, code, out)
		}
	}
	admin.mustStatus(201, "POST", "/api/admin/users", `{"user_id":"12345678901234567","can_lookup":true}`)
	admin.mustStatus(201, "POST", "/api/admin/users", `{"user_id":"12345678901234567890","can_lookup":true}`)
	admin.mustStatus(415, "POST", "/api/admin/users", "") // no body, no content type
}

func TestAdminAddsEVECharacter(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	code, out := admin.do("POST", "/api/admin/users", `{"user_id":"2117654321","can_lookup":true}`)
	if code != 201 || !strings.Contains(out, `"user_id":"eve:2117654321"`) {
		t.Fatalf("add = %d %s", code, out)
	}
	admin.mustStatus(200, "PATCH", "/api/admin/users/eve:2117654321", `{"can_manage_users":true}`)
	admin.mustStatus(204, "DELETE", "/api/admin/users/eve%3A2117654321", "")
	admin.mustStatus(400, "DELETE", "/api/admin/users/2117654321", "")
}

func TestRemovedUserCannotSelfReturn(t *testing.T) {
	e := newEnv(t)
	var hooked atomic.Int32
	e.st.OnUserRemoved(func(context.Context, pgx.Tx, string) error { hooked.Add(1); return nil })
	admin := e.newClient()
	admin.login(adminID)
	admin.mustStatus(201, "POST", "/api/admin/users", `{"user_id":"`+userID+`","can_lookup":true}`)

	c := e.newClient()
	c.login(userID)
	c.me()

	admin.mustStatus(204, "DELETE", "/api/admin/users/"+userID, "")
	if got := e.removedIDs(); hooked.Load() != 1 || len(got) != 1 || got[0] != userID {
		t.Fatalf("hooks = %d, callbacks = %v", hooked.Load(), got)
	}
	c.mustStatus(401, "GET", "/api/me", "") // old session is dead

	// Signing in again gives a session but no access.
	if cb := c.login(userID); cb.Header.Get("Location") != "/access-needed" {
		t.Fatalf("re-login -> %q", cb.Header.Get("Location"))
	}
	if lookup, _, _ := c.me(); lookup {
		t.Fatal("removed user regained access by logging in")
	}
	admin.mustStatus(404, "DELETE", "/api/admin/users/"+userID, "")

	// An admin re-add restores access, but never revives the old session.
	admin.mustStatus(201, "POST", "/api/admin/users", `{"user_id":"`+userID+`","can_lookup":true}`)
	c2 := e.newClient()
	c2.login(userID)
	if lookup, _, _ := c2.me(); !lookup {
		t.Fatal("re-added user has no access")
	}
	c.mustStatus(401, "GET", "/api/me", "") // pre-add (version 0) session no longer valid
}

func TestPermissionChangeTakesEffectNextRequest(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	admin.mustStatus(201, "POST", "/api/admin/users", `{"user_id":"`+userID+`","can_lookup":true,"can_manage_users":true}`)
	c := e.newClient()
	c.login(userID)
	c.mustStatus(200, "GET", "/api/admin/users", "")

	// The bump kills the old session on the very next request; signing in
	// again yields the new permissions.
	admin.mustStatus(200, "PATCH", "/api/admin/users/"+userID, `{"can_manage_users":false}`)
	c.mustStatus(401, "GET", "/api/admin/users", "")
	c.login(userID)
	c.mustStatus(403, "GET", "/api/admin/users", "")
	if lookup, manage, _ := c.me(); !lookup || manage {
		t.Fatalf("after demote: lookup=%v manage=%v", lookup, manage)
	}
	admin.mustStatus(200, "PATCH", "/api/admin/users/"+userID, `{"can_lookup":false}`)
	c.mustStatus(401, "GET", "/api/me", "")
	c.login(userID)
	if lookup, _, _ := c.me(); lookup {
		t.Fatal("lookup not revoked")
	}
	admin.mustStatus(404, "PATCH", "/api/admin/users/"+otherID, `{"can_lookup":true}`)
	admin.mustStatus(400, "PATCH", "/api/admin/users/"+userID, `{}`)
}

func TestSuperAdminFromEnv(t *testing.T) {
	e := newEnv(t)
	c := e.newClient()
	c.login(adminID)
	if lookup, manage, super := c.me(); !lookup || !manage || !super {
		t.Fatalf("super-admin = %v %v %v", lookup, manage, super)
	}
	// The version-tracking row grants nothing by itself; permissions come from env.
	if u, found, _ := e.st.GetUser(context.Background(), adminID); !found || u.CanLookup || u.CanManageUsers {
		t.Fatalf("super-admin row = %+v found=%v", u, found)
	}
	if body := c.mustStatus(200, "GET", "/api/admin/users", ""); !strings.Contains(body, adminID) || !strings.Contains(body, `"is_super_admin":true`) {
		t.Fatalf("list = %s", body)
	}
	c.mustStatus(403, "PATCH", "/api/admin/users/"+adminID, `{"can_lookup":false}`)
	c.mustStatus(403, "DELETE", "/api/admin/users/"+adminID, "")
	c.mustStatus(400, "POST", "/api/admin/users", `{"user_id":"`+adminID+`","can_lookup":false}`)
	if lookup, manage, _ := c.me(); !lookup || !manage {
		t.Fatal("super-admin lost access")
	}
}

func TestNonAdminGets403OnAdminAPI(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	admin.mustStatus(201, "POST", "/api/admin/users", `{"user_id":"`+userID+`","can_lookup":true}`)
	c := e.newClient()
	c.mustStatus(401, "GET", "/api/admin/users", "")
	c.login(userID)
	for _, tc := range [][3]string{
		{"GET", "/api/admin/users", ""},
		{"POST", "/api/admin/users", `{"user_id":"` + otherID + `","can_lookup":true}`},
		{"PATCH", "/api/admin/users/" + userID, `{"can_manage_users":true}`},
		{"DELETE", "/api/admin/users/" + userID, ""},
	} {
		out := c.mustStatus(403, tc[0], tc[1], tc[2])
		if !strings.Contains(out, `"error"`) {
			t.Errorf("%s %s body = %s", tc[0], tc[1], out)
		}
	}
}

func TestLogoutRevokesSessionAndCrossOriginBlocked(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	admin.mustStatus(201, "POST", "/api/admin/users", `{"user_id":"`+userID+`","can_lookup":true}`)
	c := e.newClient()
	c.login(userID)
	appURL, _ := url.Parse(e.app.URL)
	copyJar := e.newClient() // a second browser holding a copy of the cookie
	copyJar.Jar.SetCookies(appURL, c.Jar.Cookies(appURL))
	c.mustStatus(303, "POST", "/auth/logout", "")
	copyJar.mustStatus(401, "GET", "/api/me", "")

	req, _ := http.NewRequest("POST", e.app.URL+"/api/admin/users", strings.NewReader(`{"user_id":"`+otherID+`","can_lookup":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err := admin.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("cross-site POST = %d, want 403", resp.StatusCode)
	}
}

func TestCallbackRejectsBadState(t *testing.T) {
	e := newEnv(t)
	c := e.newClient()
	resp, _ := c.Get(e.app.URL + "/auth/callback?code=" + userID + "&state=forged")
	_ = resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("forged state = %d", resp.StatusCode)
	}
	// A state is single use.
	resp, _ = c.Get(e.app.URL + "/auth/login")
	_ = resp.Body.Close()
	loc, _ := url.Parse(resp.Header.Get("Location"))
	cb := e.app.URL + "/auth/callback?code=" + userID + "&state=" + loc.Query().Get("state")
	for i, want := range []int{302, 400} {
		r, _ := c.Get(cb)
		_ = r.Body.Close()
		if r.StatusCode != want {
			t.Fatalf("callback #%d = %d, want %d", i, r.StatusCode, want)
		}
	}
}

func TestRequirePageAndAPIGuards(t *testing.T) {
	e := newEnv(t)
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) })
	e.srv.mux.Handle("GET /test/page", e.srv.requirePage(ok))
	e.srv.mux.Handle("GET /test/api", e.srv.requireAPI(PermLookup, ok))

	c := e.newClient()
	if code, _ := c.do("GET", "/test/page", ""); code != 302 {
		t.Fatalf("anonymous page = %d", code)
	}
	resp, _ := c.Get(e.app.URL + "/test/page")
	_ = resp.Body.Close()
	if resp.Header.Get("Location") != "/auth/login" {
		t.Fatalf("anonymous page -> %q", resp.Header.Get("Location"))
	}
	c.mustStatus(401, "GET", "/test/api", "")

	c.login(userID)
	resp, _ = c.Get(e.app.URL + "/test/page")
	_ = resp.Body.Close()
	if resp.Header.Get("Location") != "/access-needed" {
		t.Fatalf("no-access page -> %q", resp.Header.Get("Location"))
	}
	c.mustStatus(403, "GET", "/test/api", "")

	if _, err := e.st.AddUser(context.Background(), userID, true, false); err != nil {
		t.Fatal(err)
	}
	c = e.newClient()
	c.login(userID)
	if body := c.mustStatus(200, "GET", "/test/page", ""); body != "ok" {
		t.Fatalf("body = %q", body)
	}
	c.mustStatus(200, "GET", "/test/api", "")
}

func TestLoginFloodDoesNotBlockOthers(t *testing.T) {
	e := newEnv(t)
	flooder := e.newClient()
	flooder.ip = "198.51.100.1"
	limited := 0
	for i := 0; i < 5000; i++ {
		resp, err := flooder.Get(e.app.URL + "/auth/login")
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited == 0 {
		t.Fatal("per-IP limit never kicked in")
	}
	other := e.newClient()
	other.ip = "198.51.100.2"
	if cb := other.login(userID); cb.Header.Get("Location") != "/access-needed" {
		t.Fatalf("other client login -> %d %q", cb.StatusCode, cb.Header.Get("Location"))
	}
}

func TestOAuthStateSurvivesRestart(t *testing.T) {
	e := newEnv(t)
	c := e.newClient()
	resp, _ := c.Get(e.app.URL + "/auth/login")
	_ = resp.Body.Close()
	loc, _ := url.Parse(resp.Header.Get("Location"))
	// The callback lands on a different instance with no shared memory.
	second := e.serve([]string{adminID})
	appURL, _ := url.Parse(e.app.URL)
	secondURL, _ := url.Parse(second.URL)
	c.Jar.SetCookies(secondURL, c.Jar.Cookies(appURL))
	cb, err := c.Get(second.URL + "/auth/callback?code=" + userID + "&state=" + loc.Query().Get("state"))
	if err != nil {
		t.Fatal(err)
	}
	_ = cb.Body.Close()
	if cb.StatusCode != 302 {
		t.Fatalf("callback on second instance = %d", cb.StatusCode)
	}
}

func TestSuperAdminLogoutRevokes(t *testing.T) {
	e := newEnv(t)
	c := e.newClient()
	c.login(adminID)
	appURL, _ := url.Parse(e.app.URL)
	stolen := e.newClient()
	stolen.Jar.SetCookies(appURL, c.Jar.Cookies(appURL))
	stolen.mustStatus(200, "GET", "/api/me", "")
	c.mustStatus(303, "POST", "/auth/logout", "")
	stolen.mustStatus(401, "GET", "/api/me", "")
}

func TestSuperAdminRemovedFromEnvLosesAccess(t *testing.T) {
	e := newEnv(t)
	c := e.newClient()
	c.login(adminID)
	appURL, _ := url.Parse(e.app.URL)
	// Same store, but the ID is gone from ETS_SUPER_ADMIN_USER_IDS.
	noAdmins := e.serve(nil)
	noURL, _ := url.Parse(noAdmins.URL)
	c.Jar.SetCookies(noURL, c.Jar.Cookies(appURL))
	resp, err := c.Get(noAdmins.URL + "/api/admin/users")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("ex-super-admin admin API = %d, want 403", resp.StatusCode)
	}
}

func TestRejectedSessionCookieIsCleared(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	admin.mustStatus(201, "POST", "/api/admin/users", `{"user_id":"`+userID+`","can_lookup":true}`)
	c := e.newClient()
	c.login(userID)
	admin.mustStatus(204, "DELETE", "/api/admin/users/"+userID, "")
	resp, err := c.Get(e.app.URL + "/api/me")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	cleared := false
	for _, ck := range resp.Cookies() {
		if ck.Name == sessionCookieName && ck.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatal("rejected session cookie was not cleared")
	}
}

// fromKillmailNamer names kills without any names (IDs only).
type fromKillmailNamer struct{}

func (fromKillmailNamer) Name(_ context.Context, kms []killmail.Killmail) []killfeed.Kill {
	out := make([]killfeed.Kill, len(kms))
	for i, km := range kms {
		out[i] = killfeed.FromKillmail(km)
	}
	return out
}

func TestSafeReturnPath(t *testing.T) {
	cases := map[string]bool{
		"/": true, "/map": true, "/kills": true, "/profile": true, "/admin": true,
		"/?kiosk": true, "/map?kiosk": true, "/kills?kiosk": true,
		"/profile?kiosk": false, "/admin?kiosk": false, "/?kiosk&x=1": false, "/?kiosk=1": false,
		"/map?next=//evil": false, "//evil.example/x": false, "/api/me": false,
	}
	for p, want := range cases {
		if got := safeReturnPath(p); got != want {
			t.Errorf("safeReturnPath(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestReturnPath(t *testing.T) {
	cases := map[string]string{
		"/map?kiosk": "/map?kiosk", "/map?kiosk=0": "/map", "/kills?kiosk=1&x=2": "/kills?kiosk", "/": "/", "/?x=1": "/",
	}
	for raw, want := range cases {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := returnPath(u); got != want {
			t.Errorf("returnPath(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestReturnPathKioskOnlyOnKioskPages(t *testing.T) {
	for raw, want := range map[string]string{"/profile?kiosk": "/profile", "/admin?kiosk": "/admin", "/s/abc_1?kiosk": "/s/abc_1"} {
		u, _ := url.Parse(raw)
		if got := returnPath(u); got != want {
			t.Errorf("returnPath(%q) = %q, want %q", raw, got, want)
		}
		if !safeReturnPath(returnPath(u)) {
			t.Errorf("returnPath(%q) not safe", raw)
		}
	}
}
