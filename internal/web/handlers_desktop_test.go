package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
)

// mintToken has the signed-in client create a token and returns the secret
// and ID.
func mintToken(t *testing.T, c *client, name string) (plain, id string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"name": name})
	var v struct {
		Token string `json:"token"`
		ID    string `json:"id"`
		Name  string `json:"name"`
	}
	if err := json.Unmarshal([]byte(c.mustStatus(201, "POST", "/api/tokens", string(body))), &v); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(v.Token, "ets_") || v.ID == "" || v.Name != strings.TrimSpace(name) {
		t.Fatalf("token response = %+v", v)
	}
	return v.Token, v.ID
}

// mintTokenWith is mintToken for a token with the given permissions.
func mintTokenWith(t *testing.T, c *client, name string, scan, read bool) (plain, id string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"name": name, "can_scan": scan, "can_read_kills": read})
	var v struct {
		Token string `json:"token"`
		ID    string `json:"id"`
	}
	if err := json.Unmarshal([]byte(c.mustStatus(201, "POST", "/api/tokens", string(body))), &v); err != nil {
		t.Fatal(err)
	}
	if v.Token == "" || v.ID == "" {
		t.Fatalf("token response = %+v", v)
	}
	return v.Token, v.ID
}

// readerSignedIn is signedIn for a user with can_read_api.
func (e *env) readerSignedIn(admin *client, id string) *client {
	e.t.Helper()
	c := e.signedIn(admin, id)
	admin.mustStatus(200, "PATCH", "/api/admin/users/"+id, `{"can_read_api":true}`)
	c.login(id) // the patch revoked the first session
	return c
}

// setPerms writes a user's stored permissions directly.
func (e *env) setPerms(id string, lookup, readAPI bool) {
	e.t.Helper()
	tag, err := e.st.Pool().Exec(context.Background(),
		`UPDATE app_users SET can_lookup = $2, can_read_api = $3 WHERE user_id = $1`, id, lookup, readAPI)
	if err != nil || tag.RowsAffected() != 1 {
		e.t.Fatalf("set permissions of %s: %v, %v", id, tag, err)
	}
}

// failingLogins is a UserStore that cannot list linked logins.
type failingLogins struct{ UserStore }

func (failingLogins) ListLogins(context.Context, string) ([]store.Login, error) {
	return nil, errors.New("down")
}

// failingTokens is a TokenStore that cannot look a token up.
type failingTokens struct{ TokenStore }

func (failingTokens) UserForToken(context.Context, string) (store.TokenAuth, error) {
	return store.TokenAuth{}, errors.New("down")
}

// desktopPost sends a bearer-authenticated scan with no cookies.
func (e *env) desktopPost(token, body string, hdr ...string) (int, http.Header, string) {
	e.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, e.app.URL+"/api/v1/scans", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(b)
}

func (e *env) mustDesktop(want int, token, body string) string {
	e.t.Helper()
	got, _, out := e.desktopPost(token, body)
	if got != want {
		e.t.Fatalf("desktop post = %d, want %d (%s)", got, want, out)
	}
	return out
}

type desktopResp struct {
	Delivered      bool   `json:"delivered"`
	URL            string `json:"url"`
	Session        string `json:"session"`
	SystemResolved *bool  `json:"system_resolved"`
}

func (e *env) desktopOK(token, body string) desktopResp {
	e.t.Helper()
	var v desktopResp
	if err := json.Unmarshal([]byte(e.mustDesktop(200, token, body)), &v); err != nil {
		e.t.Fatal(err)
	}
	return v
}

func TestTokenShownOnceStoredHashed(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	plain, id := mintToken(t, admin, "  Laptop  ")

	list := admin.mustStatus(200, "GET", "/api/tokens", "")
	if strings.Contains(list, plain) || !strings.Contains(list, id) || !strings.Contains(list, `"Laptop"`) {
		t.Fatalf("list = %s", list)
	}
	var hash string
	if err := e.st.Pool().QueryRow(context.Background(), `SELECT token_hash FROM api_tokens WHERE id = $1`, id).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(plain))
	if hash != hex.EncodeToString(sum[:]) {
		t.Fatalf("stored hash = %q", hash)
	}
	if got := admin.mustStatus(200, "GET", "/api/me/endpoint", ""); !strings.Contains(got, `"url":"https://ets.example/api/v1/scans"`) {
		t.Fatalf("endpoint = %s", got)
	}
	admin.mustStatus(422, "POST", "/api/tokens", `{"name":"   "}`)
	admin.mustStatus(422, "POST", "/api/tokens", `{"name":"`+strings.Repeat("x", 65)+`"}`)
	e.newClient().mustStatus(401, "POST", "/api/tokens", `{"name":"a"}`)

	// Last used is shown once the token has been used.
	e.desktopOK(plain, `{"text":"Bob"}`)
	if got := admin.mustStatus(200, "GET", "/api/tokens", ""); strings.Contains(got, `"last_used_at":null`) {
		t.Fatalf("last_used_at not set: %s", got)
	}
}

func TestDesktopScanDeliveredWhenPageOpen(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	plain, _ := mintToken(t, admin, "pc")
	st := admin.openStream()
	// Wait for the stream to be registered with the hub.
	cur := admin.current()
	for range 100 {
		if e.hub.HasUserPage(cur.Session, adminID) {
			break
		}
		sleepBriefly()
	}

	v := e.desktopOK(plain, `{"text":"Bob\nAlice","system":"Tama","character":"  Scout One ","client":"eve-maj-preview/1.2.0"}`)
	if !v.Delivered || v.URL != "https://ets.example/" || v.Session != cur.Session || v.SystemResolved == nil || !*v.SystemResolved {
		t.Fatalf("response = %+v", v)
	}
	d := st.next().card(t)
	if d.SystemID != sysTama || d.Card.Hash != "Bob,Alice" || d.Scan.Source != "desktop" {
		t.Fatalf("card = %+v", d)
	}
	var character string
	if err := e.st.Pool().QueryRow(context.Background(),
		`SELECT scanner_character FROM intel_scans WHERE id = $1`, d.Scan.ID).Scan(&character); err != nil || character != "Scout One" {
		t.Fatalf("scanner character = %q, %v", character, err)
	}
}

func TestDesktopScanNotDeliveredWithoutPage(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	plain, _ := mintToken(t, admin, "pc")
	v := e.desktopOK(plain, `{"text":"Bob","system":30002813}`)
	if v.Delivered || v.Session == "" || v.URL != "https://ets.example/" {
		t.Fatalf("response = %+v", v)
	}
}

func TestRevokedTokenRejectedImmediately(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	plain, id := mintToken(t, admin, "pc")
	e.desktopOK(plain, `{"text":"Bob"}`)
	admin.mustStatus(204, "DELETE", "/api/tokens/"+id, "")
	e.mustDesktop(401, plain, `{"text":"Bob"}`)
	admin.mustStatus(204, "DELETE", "/api/tokens/"+id, "") // idempotent
	admin.mustStatus(404, "DELETE", "/api/tokens/nope", "")

	// Another user cannot revoke it, an admin can.
	other := e.signedIn(admin, otherID)
	p2, id2 := mintToken(t, admin, "second")
	other.mustStatus(404, "DELETE", "/api/tokens/"+id2, "")
	e.desktopOK(p2, `{"text":"Bob"}`)
	other.mustStatus(403, "GET", "/api/admin/users/"+adminID+"/tokens", "")
	if got := admin.mustStatus(200, "GET", "/api/admin/users/"+adminID+"/tokens", ""); !strings.Contains(got, id2) {
		t.Fatalf("admin list = %s", got)
	}
	admin.mustStatus(204, "DELETE", "/api/admin/tokens/"+id2, "")
	e.mustDesktop(401, p2, `{"text":"Bob"}`)
	e.mustDesktop(401, "", `{"text":"Bob"}`)
	e.mustDesktop(401, "ets_"+strings.Repeat("a", 43), `{"text":"Bob"}`)
	e.mustDesktop(401, "garbage", `{"text":"Bob"}`)
}

func TestRemovedUserTokenRejected(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	user := e.signedIn(admin, otherID)
	plain, _ := mintToken(t, user, "pc")
	e.desktopOK(plain, `{"text":"Bob"}`)

	admin.mustStatus(204, "DELETE", "/api/admin/users/"+otherID, "")
	e.mustDesktop(401, plain, `{"text":"Bob"}`)

	// A re-added user does not get the old token back.
	admin.mustStatus(201, "POST", "/api/admin/users", `{"user_id":"`+otherID+`","can_lookup":true}`)
	e.mustDesktop(401, plain, `{"text":"Bob"}`)
}

func TestDesktopTokenLostAccess(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	user := e.signedIn(admin, otherID)
	plain, _ := mintToken(t, user, "pc")
	admin.mustStatus(200, "PATCH", "/api/admin/users/"+otherID, `{"can_lookup":false}`)
	e.mustDesktop(403, plain, `{"text":"Bob"}`)
	admin.mustStatus(200, "PATCH", "/api/admin/users/"+otherID, `{"can_lookup":true}`)
	e.desktopOK(plain, `{"text":"Bob"}`)
}

func TestRateLimit429(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	plain, _ := mintToken(t, admin, "pc")
	other, _ := mintToken(t, admin, "other")
	// A slow machine must not refill the bucket between requests.
	e.freeze(time.Now())
	for i := range 5 {
		if got, _, out := e.desktopPost(plain, `{"text":"Bob"}`); got != 200 {
			t.Fatalf("request %d = %d (%s)", i, got, out)
		}
	}
	got, hdr, _ := e.desktopPost(plain, `{"text":"Bob"}`)
	if got != 429 {
		t.Fatalf("sixth request = %d, want 429", got)
	}
	if ra := hdr.Get("Retry-After"); ra != "1" {
		t.Fatalf("Retry-After = %q", ra)
	}
	// Buckets are per token.
	e.desktopOK(other, `{"text":"Bob"}`)
}

func TestDesktopScanGoesToJoinedChannel(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	chanID, token := admin.share()
	member := e.signedIn(admin, otherID)
	if code, _ := member.openLink(token); code != http.StatusFound {
		t.Fatalf("join status = %d", code)
	}
	plain, _ := mintToken(t, member, "pc")
	adminStream := admin.openStream()
	for range 100 {
		if e.hub.HasUserPage(chanID, adminID) {
			break
		}
		sleepBriefly()
	}
	v := e.desktopOK(plain, `{"text":"Bob","system":"Jita"}`)
	if v.Session != chanID || v.Delivered {
		t.Fatalf("response = %+v (channel %s)", v, chanID)
	}
	if d := adminStream.next().card(t); d.SystemID != sysJita || d.Scan.SubmittedBy != otherID || d.Scan.Source != "desktop" {
		t.Fatalf("channel card = %+v", d)
	}
}

func TestMessyTextAccepted(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	plain, _ := mintToken(t, admin, "pc")
	body, _ := json.Marshal(map[string]string{
		"text": "\r\n  Bob Smith \r\n\t\r\n###\r\nalice\r\nBOB SMITH\n<<noise>>\n\u00a0Carol-Ann\u00a0\r",
	})
	e.desktopOK(plain, string(body))
	var names []string
	if err := e.st.Pool().QueryRow(context.Background(),
		`SELECT pilot_names FROM intel_scans ORDER BY id DESC LIMIT 1`).Scan(&names); err != nil {
		t.Fatal(err)
	}
	if strings.Join(names, "|") != "Bob Smith|alice|Carol-Ann" {
		t.Fatalf("names = %q", names)
	}
}

func TestNoNames422(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	plain, _ := mintToken(t, admin, "pc")
	e.mustDesktop(422, plain, `{"text":"###\n!!"}`)
	e.mustDesktop(422, plain, `{"text":""}`)
	e.mustDesktop(422, plain, `{not json`)
	plain, _ = mintToken(t, admin, "big") // the first token spent its burst
	e.mustDesktop(413, plain, `{"text":"`+strings.Repeat("Bob\\n", 5001)+`"}`)
	e.mustDesktop(413, plain, `{"text":"`+strings.Repeat("x", 256*1024+1)+`"}`)
	e.mustDesktop(413, plain, `{"text":"`+strings.Repeat("x", 1<<20)+`"}`)
}

// An unrecognised system must not drop the scan: the card is built for an
// unknown system and the response says the system was not recognised.
func TestDesktopUnknownSystemFallsBack(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	plain, _ := mintToken(t, admin, "pc")
	st := admin.openStream()
	cur := admin.current()
	for range 100 {
		if e.hub.HasUserPage(cur.Session, adminID) {
			break
		}
		sleepBriefly()
	}
	for _, sys := range []string{`"Nowhere"`, `99999999`, `{"x":1}`} {
		v := e.desktopOK(plain, `{"text":"Bob","system":`+sys+`}`)
		if v.SystemResolved == nil || *v.SystemResolved || !v.Delivered {
			t.Fatalf("system %s: response = %+v", sys, v)
		}
		if d := st.next().card(t); d.SystemID != 0 || d.Card.Hash != "Bob" {
			t.Fatalf("system %s: card = %+v", sys, d)
		}
	}
	// No system sent: nothing to resolve, so the field is true.
	if v := e.desktopOK(plain, `{"text":"Bob"}`); v.SystemResolved == nil || !*v.SystemResolved {
		t.Fatalf("no system: response = %+v", v)
	}
}

func TestDesktopIgnoresCrossOriginCheck(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	plain, _ := mintToken(t, admin, "pc")
	got, _, out := e.desktopPost(plain, `{"text":"Bob"}`, "Origin", "https://tauri.localhost", "Sec-Fetch-Site", "cross-site")
	if got != 200 {
		t.Fatalf("cross-origin desktop post = %d (%s)", got, out)
	}
	// Cookie-authenticated routes stay protected.
	req, _ := http.NewRequest(http.MethodPost, e.app.URL+"/api/tokens", strings.NewReader(`{"name":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	resp, err := admin.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin cookie post = %d", resp.StatusCode)
	}
}

func TestTokenLimiterBounded(t *testing.T) {
	l := newTokenLimiter(1, 5)
	now := testNow
	for i := range tokenBucketMax + 50 {
		l.allow(string(rune('a'+i%26))+strings.Repeat("k", i/26), now)
	}
	if len(l.buckets) > tokenBucketMax {
		t.Fatalf("buckets = %d", len(l.buckets))
	}
}

var testNow = time.Unix(1_700_000_000, 0)

func sleepBriefly() { time.Sleep(20 * time.Millisecond) }

func TestAdminTokenRoutes(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	user := e.signedIn(admin, otherID)
	plain, id := mintToken(t, user, "pc")
	e.desktopOK(plain, `{"text":"Bob"}`)

	// A non-admin cannot use the admin route, even on their own token.
	user.mustStatus(403, "DELETE", "/api/admin/tokens/"+id, "")
	e.desktopOK(plain, `{"text":"Bob"}`)
	// An admin revokes another user's token.
	admin.mustStatus(204, "DELETE", "/api/admin/tokens/"+id, "")
	e.mustDesktop(401, plain, `{"text":"Bob"}`)
}

func TestSuperAdminTokenWorksWithoutLookupRow(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	plain, _ := mintToken(t, admin, "pc")
	if _, err := e.st.Pool().Exec(context.Background(),
		`UPDATE app_users SET can_lookup = FALSE WHERE user_id = $1`, adminID); err != nil {
		t.Fatal(err)
	}
	e.desktopOK(plain, `{"text":"Bob"}`)
}

func TestHeavilyEscapedScanAccepted(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	plain, _ := mintToken(t, admin, "pc")
	// 60 KiB of quotes: the JSON form (escaped quotes) is twice the text size,
	// over the old envelope allowance but under the text limit.
	text := "Bob" + "\n" + strings.Repeat("\"", 60*1024)
	b, _ := json.Marshal(map[string]string{"text": text})
	if len(b) <= 64<<10+8<<10 {
		t.Fatalf("test body too small: %d", len(b))
	}
	e.desktopOK(plain, string(b))
}

func TestTokenDefaultsToScanOnly(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	for name, c := range map[string]*client{
		"without can_read_api": e.signedIn(admin, otherID),
		"with can_read_api":    e.readerSignedIn(admin, userID),
	} {
		plain, _ := mintToken(t, c, "pc")
		if got := c.mustStatus(200, "GET", "/api/tokens", ""); !strings.Contains(got, `"can_scan":true`) || !strings.Contains(got, `"can_read_kills":false`) {
			t.Fatalf("%s: list = %s", name, got)
		}
		e.desktopOK(plain, `{"text":"Bob"}`)
	}
}

func TestTokenReadNeedsPermission(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	plainUser := e.signedIn(admin, otherID)
	for _, body := range []string{
		`{"name":"x","can_read_kills":true}`,
		`{"name":"x","can_scan":false,"can_read_kills":true}`,
	} {
		if got := plainUser.mustStatus(403, "POST", "/api/tokens", body); !strings.Contains(got, "you do not have permission to create this kind of token") {
			t.Fatalf("%s = %s", body, got)
		}
	}
	if got := plainUser.mustStatus(422, "POST", "/api/tokens", `{"name":"x","can_scan":false}`); !strings.Contains(got, "a token must be able to do something") {
		t.Fatalf("no permissions = %s", got)
	}
	if got := strings.TrimSpace(plainUser.mustStatus(200, "GET", "/api/tokens", "")); got != `{"tokens":[]}` {
		t.Fatalf("refused tokens were created: %s", got)
	}

	reader := e.readerSignedIn(admin, userID)
	reader.mustStatus(422, "POST", "/api/tokens", `{"name":"x","can_scan":false,"can_read_kills":false}`)
	mintTokenWith(t, reader, "both", true, true)
	if got := reader.mustStatus(200, "GET", "/api/tokens", ""); !strings.Contains(got, `"can_scan":true`) || !strings.Contains(got, `"can_read_kills":true`) {
		t.Fatalf("list = %s", got)
	}
}

func TestEndpointShowsActivity(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	const scans = "https://ets.example/api/v1/scans"
	endpoint := func(c *client) map[string]string {
		t.Helper()
		var v map[string]string
		if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/me/endpoint", "")), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	got := endpoint(e.readerSignedIn(admin, userID))
	if len(got) != 2 || got["url"] != scans || got["activity_url"] != "https://ets.example/api/v1/systems/activity" {
		t.Fatalf("with can_read_api = %v", got)
	}
	if got := endpoint(e.signedIn(admin, otherID)); len(got) != 1 || got["url"] != scans {
		t.Fatalf("without can_read_api = %v", got)
	}
}

func TestReadOnlyTokenCannotScan(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	// Not even a super-admin's.
	for _, c := range []*client{admin, e.readerSignedIn(admin, userID)} {
		plain, _ := mintTokenWith(t, c, "map", false, true)
		if got := e.mustDesktop(403, plain, `{"text":"Bob"}`); !strings.Contains(got, `"this token cannot send scans"`) {
			t.Fatalf("scan = %s", got)
		}
	}
	var n int
	if err := e.st.Pool().QueryRow(context.Background(), `SELECT count(*) FROM intel_scans`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("scans stored = %d, %v", n, err)
	}
}

func TestTokenOwnerCheckFails(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	plain, _ := mintToken(t, e.signedIn(admin, otherID), "pc")
	e.deps.Users = failingLogins{e.st}
	e.rebuild()
	// An owner with lookup needs no login query.
	e.desktopOK(plain, `{"text":"Bob"}`)
	e.setPerms(otherID, false, false)
	if got := e.mustDesktop(503, plain, `{"text":"Bob"}`); !strings.Contains(got, "token check unavailable") {
		t.Fatalf("scan = %s", got)
	}
}

func TestBearerAuthReadKillsToken(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	reader := e.readerSignedIn(admin, userID)
	read, readID := mintTokenWith(t, reader, "map", false, true)
	scan, _ := mintTokenWith(t, reader, "pc", true, false)
	adminRead, _ := mintTokenWith(t, admin, "map", false, true)
	adminScan, _ := mintTokenWith(t, admin, "pc", true, false)

	check := func(what, plain string, use tokenUse, want int, msg string) store.TokenAuth {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		if plain != "" {
			r.Header.Set("Authorization", "Bearer "+plain)
		}
		w := httptest.NewRecorder()
		auth, ok := e.srv.bearerAuth(w, r, use)
		if ok != (want == 200) || w.Code != want || !strings.Contains(w.Body.String(), msg) {
			t.Fatalf("%s: ok = %v, %d %s, want %d %q", what, ok, w.Code, w.Body, want, msg)
		}
		if ok && w.Body.Len() != 0 {
			t.Fatalf("%s: allowed but wrote %s", what, w.Body)
		}
		if !ok && auth != (store.TokenAuth{}) {
			t.Fatalf("%s: refused but returned %+v", what, auth)
		}
		if got := w.Header().Get("WWW-Authenticate"); (got == "Bearer") != (want == 401) {
			t.Fatalf("%s: WWW-Authenticate = %q", what, got)
		}
		return auth
	}
	const (
		invalid  = "missing or invalid token"
		tokenNo  = "this token cannot read kill activity"
		ownerNo  = "this account may not read kill activity"
		noAccess = "this account no longer has access"
		failed   = "token check unavailable"
	)

	if auth := check("reader", read, useReadKills, 200, ""); auth.UserID != userID || auth.TokenID != readID {
		t.Fatalf("auth = %+v", auth)
	}
	check("no token", "", useReadKills, 401, invalid)
	check("unknown token", "etsr_"+strings.Repeat("a", 43), useReadKills, 401, invalid)
	check("scan token", scan, useReadKills, 403, tokenNo)
	check("super-admin's scan token", adminScan, useReadKills, 403, tokenNo)
	check("unknown use", scan, tokenUse(99), 403, "")

	// Super-admins may read with nothing stored.
	e.setPerms(adminID, false, false)
	check("super-admin", adminRead, useReadKills, 200, "")

	e.setPerms(userID, true, false)
	check("owner without can_read_api", read, useReadKills, 403, ownerNo)
	check("scan by the same owner", scan, useScan, 200, "")
	e.setPerms(userID, false, true)
	check("owner without lookup", read, useReadKills, 403, noAccess)
	e.setPerms(userID, false, false)
	check("owner without either", read, useReadKills, 403, noAccess)

	// Super-admin through a linked login only.
	e.deps.Auth.SuperAdminUserIDs = []string{otherID}
	if _, err := e.st.LinkLogin(context.Background(), userID, store.DiscordUser{ID: otherID}); err != nil {
		t.Fatal(err)
	}
	e.rebuild()
	check("linked super-admin", read, useReadKills, 200, "")

	// A check that fails lets nothing through.
	e.deps.Users = failingLogins{e.st}
	e.rebuild()
	check("logins down", read, useReadKills, 503, failed)
	e.setPerms(userID, true, false)
	check("logins down, owner without can_read_api", read, useReadKills, 503, failed)
	e.setPerms(userID, true, true)
	check("logins down but not needed", read, useReadKills, 200, "")
	e.deps.Tokens = failingTokens{e.st}
	e.rebuild()
	check("tokens down", read, useReadKills, 503, failed)
	check("tokens down, scan", scan, useScan, 503, failed)
}
