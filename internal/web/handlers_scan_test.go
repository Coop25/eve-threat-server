package web

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/live"
	"github.com/Coop25/eve-threat-server/internal/scan"
	"github.com/Coop25/eve-threat-server/internal/staticdata"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
)

const (
	sysTama int32 = 30002813
	sysJita int32 = 30000142
)

// fakeCards is the hub's scorer: every card quiet, scored in one batch,
// its hash the pilot list. While gate is set, a stream's Run waits for it to
// close before it scores.
type fakeCards struct {
	mu   sync.Mutex
	gate chan struct{}
	// lists is the Lists of the last stream's settings.
	lists *threat.Lists
}

func (f *fakeCards) NewStream(names []string, sys int32, set threat.Settings, _ *scan.Card) live.CardStream {
	f.mu.Lock()
	f.lists = set.Lists
	f.mu.Unlock()
	return &fakeCardStream{f: f, names: names, sys: sys}
}

func (f *fakeCards) CachedIDs(context.Context, []string) (map[string]int64, error) {
	return map[string]int64{}, nil
}

func (f *fakeCards) KillHere(_ context.Context, km killmail.Killmail) (scan.KillHere, []store.Character) {
	return scan.NewKillHere(km, nil, nil)
}

type fakeCardStream struct {
	f      *fakeCards
	names  []string
	sys    int32
	mu     sync.Mutex
	scored bool
}

func (s *fakeCardStream) AddSeen(context.Context, []store.Character) (scan.Update, bool, error) {
	return scan.Update{}, false, nil
}

func (s *fakeCardStream) Header() scan.Card { return scan.Card{SystemID: s.sys} }

func (s *fakeCardStream) Run(ctx context.Context, emit func(scan.Update), _ func(done, total int)) error {
	s.f.mu.Lock()
	gate := s.f.gate
	s.f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return &scan.ScanError{Reason: scan.ReasonTimeout, Err: ctx.Err()}
		}
	}
	s.mu.Lock()
	s.scored = true
	s.mu.Unlock()
	c := s.Snapshot()
	if emit != nil {
		for i := 0; i < len(c.Rows); i += scan.BatchSize {
			end := min(i+scan.BatchSize, len(c.Rows))
			emit(scan.Update{Rows: c.Rows[i:end], Result: c.Result, Scored: end, Total: c.Total})
		}
	}
	return nil
}

// fakeRow is a realistic row for name: corp and alliance, reasons and zKill
// links, as the real scorer fills them.
func fakeRow(i int, name string) scan.Row {
	id := int64(90000000 + i)
	r := scan.Row{
		Key: strings.ToLower(name),
		PilotScore: threat.PilotScore{
			CharacterID: id, Name: name, Resolved: true, Kills: 3, Score: 12, Level: threat.LevelLow,
			Reasons: []string{"3 kills in the last 30 days"},
		},
		CorpName:      "Sample Industries",
		ZkillURL:      "https://zkillboard.com/character/" + strconv.FormatInt(id, 10) + "/",
		CorpZkillURL:  "https://zkillboard.com/corporation/98000001/",
		CorporationID: 98000001,
	}
	if i%2 == 0 { // about half of a local is in an alliance
		r.AllianceName, r.AllianceID = "Sample Alliance", 99000001
		r.AllianceZkillURL = "https://zkillboard.com/alliance/99000001/"
	}
	return r
}

func (s *fakeCardStream) Refresh(context.Context, []int64, []int64, []int64, bool) (scan.Update, bool, error) {
	return scan.Update{}, false, nil
}

func (s *fakeCardStream) Snapshot() scan.Card {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := scan.Card{SystemID: s.sys, Hash: strings.Join(s.names, ","), Total: len(s.names), Scanning: !s.scored}
	if s.scored {
		c.Scored = len(s.names)
	}
	c.Result.Verdict.Level = threat.VerdictQuiet
	if s.scored {
		for i, n := range s.names {
			c.Rows = append(c.Rows, fakeRow(i, n))
		}
		c.Result.Pilots = []threat.PilotScore{c.Rows[0].PilotScore}
	}
	return c
}

func (s *fakeCardStream) Watch() scan.Watch { return scan.Watch{} }

// hold makes scoring wait until the returned release is called.
func (f *fakeCards) hold() (release func()) {
	gate := make(chan struct{})
	f.mu.Lock()
	f.gate = gate
	f.mu.Unlock()
	return sync.OnceFunc(func() { close(gate) })
}

type sseEvent struct {
	typ  string
	data string
	// start is the data of the card_start that opened this card_done's card
	// (set by stream.next, which skips it).
	start string
}

type cardData struct {
	SystemID int32     `json:"system_id"`
	Raised   bool      `json:"raised"`
	Card     scan.Card `json:"card"`
	Scan     struct {
		ID              int64     `json:"id"`
		SubmittedBy     string    `json:"submitted_by"`
		SubmittedByName string    `json:"submitted_by_name"`
		Source          string    `json:"source"`
		CreatedAt       time.Time `json:"created_at"`
		ExpiresAt       time.Time `json:"expires_at"`
	} `json:"scan"`
}

// card parses a whole card ("card") or a finished one ("card_done").
func (ev sseEvent) card(t *testing.T) cardData {
	t.Helper()
	if ev.typ != "card" && ev.typ != "card_done" {
		t.Fatalf("event = %+v, want card or card_done", ev)
	}
	var d cardData
	if err := json.Unmarshal([]byte(ev.data), &d); err != nil {
		t.Fatalf("card data %q: %v", ev.data, err)
	}
	if ev.typ == "card_done" { // flat: no card or scan, just what the rows lack
		var done struct {
			Verdict    threat.Verdict `json:"verdict"`
			Unresolved []string       `json:"unresolved"`
			Hash       string         `json:"hash"`
		}
		if err := json.Unmarshal([]byte(ev.data), &done); err != nil {
			t.Fatalf("card_done data %q: %v", ev.data, err)
		}
		d.Card.Result.Verdict, d.Card.Unresolved, d.Card.Hash = done.Verdict, done.Unresolved, done.Hash
		if ev.start != "" {
			var st cardData
			if err := json.Unmarshal([]byte(ev.start), &st); err != nil {
				t.Fatalf("card_start data %q: %v", ev.start, err)
			}
			d.Scan, d.Card.Total = st.Scan, st.Card.Total
		}
	}
	return d
}

type stream struct {
	t      *testing.T
	events chan sseEvent
	starts map[int32]string // system -> data of the last card_start next skipped
}

// openStream connects to /api/stream and parses events in the background.
func (c *client) openStream() *stream {
	c.e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	c.e.t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, c.e.app.URL+"/api/stream", nil)
	resp, err := c.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		c.e.t.Fatalf("stream status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		c.e.t.Fatalf("content type = %q", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-cache, no-transform" {
		c.e.t.Fatalf("cache control = %q", cc)
	}
	s := &stream{t: c.e.t, events: make(chan sseEvent, 100)}
	go func() {
		defer close(s.events)
		defer func() { _ = resp.Body.Close() }()
		sc := bufio.NewScanner(resp.Body)
		var ev sseEvent
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if ev.typ != "" {
					s.events <- ev
				}
				ev = sseEvent{}
			case strings.HasPrefix(line, "event: "):
				ev.typ = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				ev.data = strings.TrimPrefix(line, "data: ")
			}
		}
	}()
	return s
}

// next returns the next event that is not scan progress, a card start or a
// batch of rows (a new scan sends those before its card_done; see nextAny).
func (s *stream) next() sseEvent {
	s.t.Helper()
	for {
		ev := s.nextAny()
		switch ev.typ {
		case "card_start":
			if s.starts == nil {
				s.starts = map[int32]string{}
			}
			var h struct {
				SystemID int32 `json:"system_id"`
			}
			_ = json.Unmarshal([]byte(ev.data), &h)
			s.starts[h.SystemID] = ev.data
			continue
		case "scan_progress", "card_rows":
			continue
		case "card_done":
			var h struct {
				SystemID int32 `json:"system_id"`
			}
			_ = json.Unmarshal([]byte(ev.data), &h)
			ev.start = s.starts[h.SystemID]
		}
		return ev
	}
}

// nextAny returns the next event of any kind.
func (s *stream) nextAny() sseEvent {
	s.t.Helper()
	select {
	case ev, ok := <-s.events:
		if !ok {
			s.t.Fatal("stream closed")
		}
		return ev
	case <-time.After(3 * time.Second):
		s.t.Fatal("timed out waiting for an event")
	}
	return sseEvent{}
}

// closed waits for the stream to end, returning the events before the end.
func (s *stream) closed() []sseEvent {
	s.t.Helper()
	var got []sseEvent
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev, ok := <-s.events:
			if !ok {
				return got
			}
			got = append(got, ev)
		case <-deadline:
			s.t.Fatalf("stream not closed (events %+v)", got)
		}
	}
}

func (s *stream) quiet() {
	s.t.Helper()
	select {
	case ev, ok := <-s.events:
		s.t.Fatalf("unexpected event %+v (open %v)", ev, ok)
	case <-time.After(100 * time.Millisecond):
	}
}

type currentJSON struct {
	Session string `json:"session"`
	Shared  bool   `json:"shared"`
	IsOwner bool   `json:"is_owner"`
	Members []struct {
		UserID   string `json:"user_id"`
		Username string `json:"username"`
	} `json:"members"`
}

func (c *client) current() currentJSON {
	c.e.t.Helper()
	var v currentJSON
	if err := json.Unmarshal([]byte(c.mustStatus(200, "GET", "/api/sessions/current", "")), &v); err != nil {
		c.e.t.Fatal(err)
	}
	return v
}

// share creates a channel and returns its ID and token.
func (c *client) share() (id, token string) {
	c.e.t.Helper()
	var v struct {
		ShareURL string `json:"share_url"`
		Session  string `json:"session"`
	}
	if err := json.Unmarshal([]byte(c.mustStatus(200, "POST", "/api/sessions/share", "{}")), &v); err != nil {
		c.e.t.Fatal(err)
	}
	const prefix = "https://ets.example/s/"
	if !strings.HasPrefix(v.ShareURL, prefix) || v.Session == "" {
		c.e.t.Fatalf("share = %+v", v)
	}
	return v.Session, strings.TrimPrefix(v.ShareURL, prefix)
}

// openLink follows a share link and returns the redirect target.
func (c *client) openLink(token string) (int, string) {
	c.e.t.Helper()
	resp, err := c.Get(c.e.app.URL + "/s/" + token)
	if err != nil {
		c.e.t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode, resp.Header.Get("Location")
}

// signedIn returns a client logged in as id, after the admin adds id with lookup.
func (e *env) signedIn(admin *client, id string) *client {
	e.t.Helper()
	if id != adminID {
		admin.mustStatus(201, "POST", "/api/admin/users", `{"user_id":"`+id+`","can_lookup":true}`)
	}
	c := e.newClient()
	c.login(id)
	return c
}

func TestStreamSendsInitialCards(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)

	var posted struct {
		Session string `json:"session"`
	}
	out := admin.mustStatus(200, "POST", "/api/scans", `{"text":"Bob\nAlice","system":"tama"}`)
	if err := json.Unmarshal([]byte(out), &posted); err != nil || posted.Session == "" {
		t.Fatalf("post scan = %s", out)
	}
	admin.mustStatus(200, "POST", "/api/scans", `{"text":"Carol","system":30000142}`)
	admin.mustStatus(200, "POST", "/api/scans", `{"text":"Dave","system":""}`)
	if cur := admin.current(); cur.Session != posted.Session || cur.Shared || !cur.IsOwner {
		t.Fatalf("current = %+v", cur)
	}

	st := admin.openStream()
	got := map[int32]cardData{}
	for range 3 {
		ev := st.next()
		keys := []string{`"system_id":`, `"verdict":{"level":"quiet"`, `"hash":`}
		if ev.typ == "card" { // a card_done is flat; its scan came with the card_start
			keys = append(keys, `"card":{"system_id":`, `"scan":{"id":`)
		}
		for _, key := range keys {
			if !strings.Contains(ev.data, key) {
				t.Fatalf("event data lacks %s: %s", key, ev.data)
			}
		}
		d := ev.card(t)
		got[d.SystemID] = d
	}
	if len(got) != 3 || got[sysTama].Card.Hash != "Bob,Alice" || got[sysJita].Card.Hash != "Carol" || got[0].Card.Hash != "Dave" {
		t.Fatalf("initial cards = %+v", got)
	}
	d := got[sysTama]
	if d.Scan.SubmittedBy != adminID || d.Scan.SubmittedByName == "" || d.Scan.Source != "paste" || d.Scan.CreatedAt.IsZero() {
		t.Fatalf("scan meta = %+v", d.Scan)
	}
	if want := d.Scan.CreatedAt.Add(15 * time.Minute); !d.Scan.ExpiresAt.Equal(want) {
		t.Fatalf("expires_at = %v, want created_at + 15m = %v", d.Scan.ExpiresAt, want)
	}
	st.quiet()

	// A new scan reaches the open page.
	admin.mustStatus(200, "POST", "/api/scans", `{"text":"Eve","system":"Tama"}`)
	if d := st.next().card(t); d.SystemID != sysTama || d.Card.Hash != "Eve" {
		t.Fatalf("live card = %+v", d)
	}
	if !e.hub.HasUserPage(posted.Session, adminID) {
		t.Fatal("hub does not see the open page")
	}
}

func TestPostScanValidation(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	body := func(text string, system any) string {
		b, _ := json.Marshal(map[string]any{"text": text, "system": system})
		return string(b)
	}
	admin.mustStatus(422, "POST", "/api/scans", body("  \n\t", ""))
	if out := admin.mustStatus(413, "POST", "/api/scans", body(strings.Repeat("Bob\n", 5001), "")); !strings.Contains(out, "at most 5000 lines and 256 KiB") {
		t.Fatalf("too many lines body = %s", out)
	}
	admin.mustStatus(413, "POST", "/api/scans", body(strings.Repeat("x", 256*1024+1), ""))
	admin.mustStatus(413, "POST", "/api/scans", body(strings.Repeat("x", 1<<20), ""))
	// A big trade-hub local now fits.
	admin.mustStatus(200, "POST", "/api/scans", body(strings.Repeat("Bob\n", 1500), ""))
	if out := admin.mustStatus(422, "POST", "/api/scans", body("Bob", "Nowhere")); !strings.Contains(out, `"unknown system"`) {
		t.Fatalf("unknown system body = %s", out)
	}
	admin.mustStatus(422, "POST", "/api/scans", body("Bob", 123))
	admin.mustStatus(422, "POST", "/api/scans", body("Bob", true))
	admin.mustStatus(200, "POST", "/api/scans", body("Bob", "30002813"))
	admin.mustStatus(415, "POST", "/api/scans", "")

	e.newClient().mustStatus(401, "POST", "/api/scans", body("Bob", ""))
	noAccess := e.newClient()
	noAccess.login(otherID)
	noAccess.mustStatus(403, "POST", "/api/scans", body("Bob", ""))
	noAccess.mustStatus(403, "GET", "/api/stream", "")
}

func TestSystemsAutocomplete(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	var got []struct {
		ID       int32   `json:"id"`
		Name     string  `json:"name"`
		Security float64 `json:"security"`
	}
	if err := json.Unmarshal([]byte(admin.mustStatus(200, "GET", "/api/systems?q=TA", "")), &got); err != nil {
		t.Fatal(err)
	}
	// Prefix matches first (Tama, Tanoo), then contains (Jita).
	if len(got) != 3 || got[0].Name != "Tama" || got[0].ID != sysTama || got[0].Security != 0.3 ||
		got[1].Name != "Tanoo" || got[2].Name != "Jita" {
		t.Fatalf("systems = %+v", got)
	}
	if out := strings.TrimSpace(admin.mustStatus(200, "GET", "/api/systems?q=", "")); out != "[]" {
		t.Fatalf("empty query = %s", out)
	}
}

func TestShareConflicts(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	u := e.signedIn(admin, userID)

	_, token := admin.share()
	admin.mustStatus(409, "POST", "/api/sessions/share", "{}") // already owns one
	admin.mustStatus(204, "POST", "/api/sessions/leave", "")
	if out := admin.mustStatus(409, "POST", "/api/sessions/share", "{}"); !strings.Contains(out, "already") {
		t.Fatalf("owns-channel body = %s", out)
	}

	if code, loc := u.openLink(token); code != http.StatusFound || loc != "/" {
		t.Fatalf("join = %d -> %q", code, loc)
	}
	if out := u.mustStatus(409, "POST", "/api/sessions/share", "{}"); !strings.Contains(out, "personal") {
		t.Fatalf("not-in-personal body = %s", out)
	}
	if code, _ := u.openLink("no-such-token"); code != http.StatusNotFound {
		t.Fatalf("bad token = %d", code)
	}
}

func TestShareMovesOwnerAndSeedsCards(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	admin.mustStatus(200, "POST", "/api/scans", `{"text":"Bob","system":"Tama"}`)
	st := admin.openStream()
	st.next()

	id, _ := admin.share()
	if evs := st.closed(); len(evs) != 1 || evs[0].typ != "session_changed" {
		t.Fatalf("events before close = %+v", evs)
	}
	if cur := admin.current(); cur.Session != id || !cur.Shared || !cur.IsOwner {
		t.Fatalf("current = %+v", cur)
	}
	// The channel starts with the personal session's cards.
	st = admin.openStream()
	if d := st.next().card(t); d.SystemID != sysTama || d.Card.Hash != "Bob" {
		t.Fatalf("seeded card = %+v", d)
	}
}

func TestEndChannelMovesMembersHome(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	owner := e.signedIn(admin, userID)
	member := e.signedIn(admin, otherID)

	id, token := owner.share()
	if code, loc := member.openLink(token); code != http.StatusFound || loc != "/" {
		t.Fatalf("join = %d -> %q", code, loc)
	}
	if cur := member.current(); cur.Session != id || !cur.Shared || cur.IsOwner || len(cur.Members) != 0 {
		t.Fatalf("member current = %+v", cur)
	}
	cur := owner.current()
	if cur.Session != id || !cur.IsOwner || len(cur.Members) != 2 {
		t.Fatalf("owner current = %+v", cur)
	}
	names := map[string]string{}
	for _, m := range cur.Members {
		names[m.UserID] = m.Username
	}
	if names[userID] == "" || names[otherID] == "" {
		t.Fatalf("members = %+v", cur.Members)
	}

	// Anyone in the channel can push to it.
	ownerStream := owner.openStream()
	memberStream := member.openStream()
	member.mustStatus(200, "POST", "/api/scans", `{"text":"Bob","system":"Jita"}`)
	ownerStream.next().card(t)
	memberStream.next().card(t)

	member.mustStatus(403, "POST", "/api/sessions/"+id+"/end", "")
	owner.mustStatus(204, "POST", "/api/sessions/"+id+"/end", "")
	for _, st := range []*stream{ownerStream, memberStream} {
		if evs := st.closed(); len(evs) != 1 || evs[0].typ != "session_changed" {
			t.Fatalf("events before close = %+v", evs)
		}
	}
	for _, c := range []*client{owner, member} {
		if cur := c.current(); cur.Shared || cur.Session == id {
			t.Fatalf("after end current = %+v", cur)
		}
	}
	if code, _ := member.openLink(token); code != http.StatusNotFound {
		t.Fatalf("ended link = %d", code)
	}
	owner.mustStatus(403, "POST", "/api/sessions/"+id+"/end", "") // no longer theirs
	admin.mustStatus(404, "POST", "/api/sessions/"+id+"/end", "")

	// A user manager can end someone else's channel.
	id2, _ := owner.share()
	admin.mustStatus(204, "POST", "/api/sessions/"+id2+"/end", "")
	if cur := owner.current(); cur.Shared {
		t.Fatalf("admin end left owner in channel: %+v", cur)
	}
}

func TestShareLinkRefusesNoAccess(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	_, token := admin.share()

	stranger := e.newClient()
	stranger.login(otherID) // signed in, never added: no can_lookup
	if code, loc := stranger.openLink(token); code != http.StatusFound || loc != "/access-needed" {
		t.Fatalf("no-access join = %d -> %q", code, loc)
	}
	if cur, err := e.st.CurrentSession(context.Background(), otherID); err != nil || cur.Shared {
		t.Fatalf("no-access user joined: %+v %v", cur, err)
	}
	if code, loc := e.newClient().openLink(token); code != http.StatusFound || loc != "/auth/login" {
		t.Fatalf("signed-out join = %d -> %q", code, loc)
	}
}

func TestRemovedUserStreamClosed(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	owner := e.signedIn(admin, userID)
	member := e.signedIn(admin, otherID)
	_, token := owner.share()
	member.openLink(token)

	ownerStream := owner.openStream()
	memberStream := member.openStream()
	admin.mustStatus(204, "DELETE", "/api/admin/users/"+userID, "")
	ownerStream.closed()
	// The removed owner's channel ended: its member is moved home.
	if evs := memberStream.closed(); len(evs) != 1 || evs[0].typ != "session_changed" {
		t.Fatalf("member events before close = %+v", evs)
	}
	if cur := member.current(); cur.Shared {
		t.Fatalf("member still in removed owner's channel: %+v", cur)
	}
	owner.mustStatus(401, "GET", "/api/stream", "")

	// A bumped session version is rejected when the stream connects.
	admin.mustStatus(200, "PATCH", "/api/admin/users/"+otherID, `{"can_manage_users":false}`)
	member.mustStatus(401, "GET", "/api/stream", "")
}

func TestAccessChangeClosesOpenStream(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	u := e.signedIn(admin, userID)
	st := u.openStream()
	admin.mustStatus(200, "PATCH", "/api/admin/users/"+userID, `{"can_lookup":false}`)
	st.closed()
	u.mustStatus(401, "GET", "/api/stream", "")
}

func TestStreamRefusedWhenUserClosedDuringConnect(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	u := e.signedIn(admin, userID)
	cur := u.current()
	// The user is removed after the handler checked access, before it subscribed.
	e.mu.Lock()
	e.beforeSubscribe = func() { e.hub.CloseUser(userID) }
	e.mu.Unlock()
	st := u.openStream()
	st.closed()
	if e.hub.HasUserPage(cur.Session, userID) {
		t.Fatal("a stream opened across CloseUser stayed subscribed")
	}
}

// A stream with nothing to send yet still writes a comment straight after its
// headers: proxies such as the Cloudflare Tunnel hold a response's headers
// until its first body bytes, so without it the page waited for the first
// ping (25 s) before it saw the stream open.
func TestStreamWritesRightAway(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, e.app.URL+"/api/stream", nil)
	resp, err := admin.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if cc := resp.Header.Get("Cache-Control"); cc != "no-cache, no-transform" {
		t.Fatalf("cache control = %q", cc)
	}
	first := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(resp.Body).ReadString('\n')
		first <- line
	}()
	select {
	case line := <-first:
		if !strings.HasPrefix(line, ":") {
			t.Fatalf("first line = %q, want an SSE comment", line)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no bytes within 2 s of the stream opening")
	}
}

// Opening an invite link while signed out goes through Discord login and then
// back to the link, so the visitor still joins the channel.
func TestInviteLinkSurvivesLogin(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	_, token := admin.share()
	admin.mustStatus(201, "POST", "/api/admin/users", `{"user_id":"`+userID+`","can_lookup":true}`)

	guest := e.newClient()
	if got, loc := guest.openLink(token); got != http.StatusFound || loc != "/auth/login" {
		t.Fatalf("signed-out link = %d %q, want 302 /auth/login", got, loc)
	}
	cb := guest.login(userID)
	if loc := cb.Header.Get("Location"); loc != "/s/"+token {
		t.Fatalf("after login = %q, want /s/%s", loc, token)
	}
	if got, loc := guest.openLink(token); got != http.StatusFound || loc != "/" {
		t.Fatalf("join = %d %q", got, loc)
	}
	if cur := guest.current(); !cur.Shared {
		t.Fatalf("guest not in the channel: %+v", cur)
	}
	// The return address is used once.
	if loc := guest.login(userID).Header.Get("Location"); loc != "/" {
		t.Fatalf("second login = %q, want /", loc)
	}
}

// Only the app's own pages are allowed as a return address.
func TestLoginReturnOnlyToOwnPages(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	for i, path := range []string{"/profile", "/admin", "/map", "/kills", "/map?kiosk", "/?kiosk"} {
		c := e.newClient()
		// Each sign-in from its own address: the login routes allow a burst
		// of 10 requests per IP, and this test makes more than that.
		c.ip = "203.0.113." + strconv.Itoa(i+1)
		resp, err := c.Get(e.app.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if loc := c.login(adminID).Header.Get("Location"); loc != path {
			t.Fatalf("%s: after login = %q", path, loc)
		}
	}
	// A hand-made cookie (not signed by the server) is ignored.
	c := e.newClient()
	base, _ := url.Parse(e.app.URL)
	c.Jar.SetCookies(base, []*http.Cookie{{Name: "ets_return", Value: base64.RawURLEncoding.EncodeToString([]byte("//evil.example/x")), Path: "/"}})
	if loc := c.login(adminID).Header.Get("Location"); loc != "/" {
		t.Fatalf("forged return = %q, want /", loc)
	}
}

// Everyone watching a channel hears when someone joins or leaves it.
func TestChannelMembersUpdateLive(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	_, token := admin.share()
	st := admin.openStream()

	guest := e.signedIn(admin, userID)
	if got, _ := guest.openLink(token); got != http.StatusFound {
		t.Fatalf("join = %d", got)
	}
	if ev := st.next(); ev.typ != "members_changed" {
		t.Fatalf("after join: event = %+v, want members_changed", ev)
	}
	guest.mustStatus(204, "POST", "/api/sessions/leave", "{}")
	if ev := st.next(); ev.typ != "members_changed" {
		t.Fatalf("after leave: event = %+v, want members_changed", ev)
	}
}

// postAsync sends a request from a goroutine and returns the status once it
// answers.
func (c *client) postAsync(path, body string) <-chan int {
	done := make(chan int, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodPost, c.e.app.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := c.Do(req)
		if err != nil {
			done <- 0
			return
		}
		_ = resp.Body.Close()
		done <- resp.StatusCode
	}()
	return done
}

// A big scan takes seconds to score: the request answers at once, and the
// stream carries the card's start and progress, then its rows and the
// finished card.
func TestPostScanAnswersBeforeScoringFinishes(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	plain, _ := mintToken(t, admin, "pc")
	st := admin.openStream()
	release := e.cards.hold()
	defer release()

	select {
	case code := <-admin.postAsync("/api/scans", `{"text":"Bob\nAlice","system":"Tama"}`):
		if code != http.StatusOK {
			t.Fatalf("POST /api/scans = %d", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("POST /api/scans waited for the card to be scored")
	}

	start := st.nextAny()
	for _, key := range []string{`"system_id":30002813`, `"card":{"system_id":30002813`, `"scan":{"id":`, `"total":2`} {
		if start.typ != "card_start" || !strings.Contains(start.data, key) {
			t.Fatalf("first event = %+v, want card_start with %s", start, key)
		}
	}
	if ev, want := st.nextAny(), `{"system_id":30002813,"stage":"names","done":0,"total":2}`; ev.typ != "scan_progress" || ev.data != want {
		t.Fatalf("second event = %+v, want scan_progress %s", ev, want)
	}
	st.quiet() // scoring is held

	release()
	if ev := st.nextAny(); ev.typ != "card_rows" || !strings.Contains(ev.data, `"scored":2,"total":2`) {
		t.Fatalf("event = %+v, want card_rows", ev)
	}
	finalEv := st.nextAny()
	finalEv.start = start.data
	final := finalEv.card(t)
	if final.Card.Hash != "Bob,Alice" || final.SystemID != sysTama || final.Raised || final.Scan.ID == 0 {
		t.Fatalf("final card = %+v", final)
	}

	// The desktop endpoint answers at once too, and still says whether a
	// page is open.
	release = e.cards.hold()
	defer release()
	got := make(chan desktopResp, 1)
	go func() { got <- e.desktopOK(plain, `{"text":"Carol","system":"Jita"}`) }()
	select {
	case v := <-got:
		if !v.Delivered {
			t.Fatalf("desktop response = %+v", v)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("POST /api/v1/scans waited for the card to be scored")
	}
	release()
	if d := st.next().card(t); d.SystemID != sysJita || d.Card.Hash != "Carol" {
		t.Fatalf("desktop final card = %+v", d)
	}
}

// The paste box answers before scoring, so it is rate-limited per user like
// the desktop endpoint (1 a second, bursts of 5).
func TestPostScanRateLimitedPerUser(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	u := e.signedIn(admin, userID)
	// A slow machine must not refill the bucket between requests.
	e.freeze(time.Now())
	for range 5 {
		admin.mustStatus(200, "POST", "/api/scans", `{"text":"Bob"}`)
	}
	req, _ := http.NewRequest(http.MethodPost, e.app.URL+"/api/scans", strings.NewReader(`{"text":"Bob"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := admin.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("sixth paste scan = %d, want 429", resp.StatusCode)
	}
	if ra := resp.Header.Get("Retry-After"); ra != "1" {
		t.Fatalf("Retry-After = %q", ra)
	}
	if out := admin.mustStatus(429, "POST", "/api/scans", `{"text":"Bob"}`); !strings.Contains(out, "too many scans") {
		t.Fatalf("429 body = %s", out)
	}
	// Buckets are per user.
	u.mustStatus(200, "POST", "/api/scans", `{"text":"Bob"}`)
}

// After a restart the hub has forgotten the last scan of each system; the
// first new scan is still compared with it (read from the store).
func TestFirstScanAfterRestartIsCompared(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	cur, err := e.st.CurrentSession(context.Background(), adminID)
	if err != nil {
		t.Fatal(err)
	}
	// Stored before the "restart": the hub never saw it.
	if _, err := e.st.AddScan(context.Background(), store.Scan{
		SessionID: cur.ID, SubmittedBy: adminID, SystemID: sysTama, PilotNames: []string{"Bob", "Zed"}, Source: "paste",
	}); err != nil {
		t.Fatal(err)
	}
	admin.mustStatus(200, "POST", "/api/scans", `{"text":"Zed\nAlice","system":"tama"}`)
	ev := admin.openStream().nextAny() // card_start, which has the difference
	if ev.typ != "card_start" || !strings.Contains(ev.data, `"compared":true`) || !strings.Contains(ev.data, `"arrived":["Alice"]`) ||
		!strings.Contains(ev.data, `"left":[{"name":"Bob"`) {
		t.Fatalf("card = %s", ev.data)
	}
}

// A scan arrives as a card in progress: card_start, batches of rows (each
// row keyed by its lower-cased name), then card_done without rows.
func TestStreamSendsCardInProgress(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	st := admin.openStream()
	var names []string
	for i := range 250 {
		names = append(names, "Capsuleer "+strconv.Itoa(i))
	}
	admin.mustStatus(200, "POST", "/api/scans", `{"text":`+strconv.Quote(strings.Join(names, "\n"))+`,"system":"Tama"}`)

	var start struct {
		SystemID int32 `json:"system_id"`
		Card     struct {
			Total    int  `json:"total"`
			Scanning bool `json:"scanning"`
		} `json:"card"`
		Scan struct {
			ID              int64  `json:"id"`
			SubmittedByName string `json:"submitted_by_name"`
		} `json:"scan"`
	}
	ev := st.nextAny()
	if ev.typ != "card_start" {
		t.Fatalf("first event = %s, want card_start", ev.typ)
	}
	if err := json.Unmarshal([]byte(ev.data), &start); err != nil {
		t.Fatal(err)
	}
	if start.SystemID != sysTama || start.Card.Total != 250 || !start.Card.Scanning || start.Scan.ID == 0 || start.Scan.SubmittedByName == "" {
		t.Fatalf("card_start = %s", ev.data)
	}

	keys, batches := map[string]bool{}, 0
	for {
		ev = st.nextAny()
		if ev.typ == "scan_progress" {
			continue
		}
		if ev.typ == "card_done" {
			break
		}
		if ev.typ != "card_rows" {
			t.Fatalf("event %s between start and done", ev.typ)
		}
		var rows struct {
			Rows []struct {
				Key string `json:"key"`
			} `json:"rows"`
			Scored  int `json:"scored"`
			Total   int `json:"total"`
			Verdict struct {
				Level string `json:"level"`
			} `json:"verdict"`
			Card json.RawMessage `json:"card"`
		}
		if err := json.Unmarshal([]byte(ev.data), &rows); err != nil {
			t.Fatal(err)
		}
		if rows.Card != nil || rows.Total != 250 || rows.Verdict.Level != "quiet" || len(rows.Rows) == 0 {
			t.Fatalf("card_rows = %.300s", ev.data)
		}
		for _, r := range rows.Rows {
			if r.Key == "" || r.Key != strings.ToLower(r.Key) {
				t.Fatalf("row key %q", r.Key)
			}
			keys[r.Key] = true
		}
		batches++
	}
	if batches < 2 || len(keys) != 250 {
		t.Fatalf("batches = %d, distinct rows = %d, want >= 2 and 250", batches, len(keys))
	}
	for _, bad := range []string{`"rows"`, `"card"`, `"pilots"`} {
		if strings.Contains(ev.data, bad) {
			t.Fatalf("card_done carries %s: %.300s", bad, ev.data)
		}
	}
	for _, want := range []string{`"verdict":`, `"groups":`, `"unresolved":`, `"watch":`, `"hash":`, `"raised":`} {
		if !strings.Contains(ev.data, want) {
			t.Fatalf("card_done lacks %s: %s", want, ev.data)
		}
	}
}

// A connecting page gets the whole card without the per-capsuleer scores of
// result.pilots (the rows carry them).
func TestSnapshotHasNoPilots(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	first := admin.openStream()
	admin.mustStatus(200, "POST", "/api/scans", `{"text":"Bob\nAlice","system":"tama"}`)
	for first.nextAny().typ != "card_done" { // finished: a connecting page gets a snapshot
	}
	st := admin.openStream()
	for {
		ev := st.nextAny()
		if ev.typ != "card" {
			continue
		}
		if strings.Contains(ev.data, `"pilots"`) {
			t.Fatalf("snapshot has pilots: %.400s", ev.data)
		}
		var d cardData
		if err := json.Unmarshal([]byte(ev.data), &d); err != nil || len(d.Card.Rows) != 2 || d.Card.Result.Verdict.Level != threat.VerdictQuiet {
			t.Fatalf("snapshot = %.400s (%v)", ev.data, err)
		}
		return
	}
}

// Jita-sized scan: the rows go out once, in batches, not as whole cards.
func TestStreamEventBytes(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	st := admin.openStream()
	var names []string
	for i := range 1738 {
		names = append(names, "Capsuleer "+strconv.Itoa(1000+i))
	}
	admin.mustStatus(200, "POST", "/api/scans", `{"text":`+strconv.Quote(strings.Join(names, "\n"))+`,"system":"Jita"}`)
	total := 0
	for {
		ev := st.nextAny()
		total += len(ev.typ) + len(ev.data)
		if ev.typ == "card_done" {
			break
		}
	}
	if total >= 1_000_000 {
		t.Fatalf("scan events = %d bytes, want < 1,000,000", total)
	}
	t.Logf("scan events = %d bytes", total)
}

// Only the board's owner can remove a scanned system; it leaves every page
// of the board and stays gone for a page opened afterwards.
func TestOwnerRemovesSystem(t *testing.T) {
	e := newEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	owner := e.signedIn(admin, userID)
	member := e.signedIn(admin, otherID)
	_, token := owner.share()
	member.openLink(token)

	ownerStream := owner.openStream()
	memberStream := member.openStream()
	member.mustStatus(200, "POST", "/api/scans", `{"text":"Bob","system":"Jita"}`)
	ownerStream.next().card(t)
	memberStream.next().card(t)

	path := "/api/sessions/current/systems/" + itoa32(sysJita)
	member.mustStatus(403, "DELETE", path, "")
	ownerStream.quiet()
	memberStream.quiet()

	owner.mustStatus(204, "DELETE", path, "")
	for _, st := range []*stream{ownerStream, memberStream} {
		ev := st.next()
		if ev.typ != "card_expired" || !strings.Contains(ev.data, `"system_id":`+itoa32(sysJita)) {
			t.Fatalf("event = %+v, want card_expired for Jita", ev)
		}
	}
	member.openStream().quiet()
	owner.mustStatus(204, "DELETE", path, "") // already gone
	owner.mustStatus(400, "DELETE", "/api/sessions/current/systems/abc", "")

	// On a personal board the user is its owner.
	member.mustStatus(204, "POST", "/api/sessions/leave", "")
	mine := member.openStream()
	member.mustStatus(200, "POST", "/api/scans", `{"text":"Bob","system":"Jita"}`)
	mine.next().card(t)
	member.mustStatus(204, "DELETE", path, "")
	if ev := mine.next(); ev.typ != "card_expired" {
		t.Fatalf("personal board event = %+v", ev)
	}
}

// nearEnv is newEnv on a map where Tama links to 24 systems ("S01".."S24"),
// S01 links on to Jita and Tama links to a wormhole system.
func nearEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	ctx := context.Background()
	systems := []store.StaticSystem{
		{ID: sysTama, Name: "Tama", Security: 0.3}, {ID: sysJita, Name: "Jita", Security: 0.9},
		{ID: 31000005, Name: "Thera", Security: -0.99},
	}
	link := func(a, b int32) []store.StaticNeighbour {
		return []store.StaticNeighbour{{From: a, To: b}, {From: b, To: a}}
	}
	nbs := append(link(sysTama, 31000005), link(30009001, sysJita)...)
	for i := int32(1); i <= 24; i++ {
		systems = append(systems, store.StaticSystem{ID: 30009000 + i, Name: fmt.Sprintf("S%02d", i), Security: 0.2})
		nbs = append(nbs, link(sysTama, 30009000+i)...)
	}
	if err := e.st.ReplaceStatic(ctx, "near", systems, nil, nbs, nil); err != nil {
		t.Fatal(err)
	}
	snap, err := staticdata.NewSnapshot(ctx, e.st)
	if err != nil {
		t.Fatal(err)
	}
	e.deps.Systems = func() SystemIndex { return snap }
	e.rebuild()
	return e
}

func TestSystemsNear(t *testing.T) {
	e := nearEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	type near struct {
		Systems []struct {
			ID       int32   `json:"id"`
			Name     string  `json:"name"`
			Security float64 `json:"security"`
			Jumps    int     `json:"jumps"`
		} `json:"systems"`
		Truncated bool `json:"truncated"`
	}
	get := func(q string) near {
		t.Helper()
		var out near
		if err := json.Unmarshal([]byte(admin.mustStatus(200, "GET", "/api/systems/near?"+q, "")), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// Jita sees S01 at 1 jump and Tama at 2.
	got := get(fmt.Sprintf("id=%d&jumps=2", sysJita))
	if got.Truncated || len(got.Systems) != 3 || got.Systems[0].Name != "Jita" || got.Systems[0].Jumps != 0 || got.Systems[0].Security != 0.9 ||
		got.Systems[1].Name != "S01" || got.Systems[1].Jumps != 1 || got.Systems[2].Name != "Tama" || got.Systems[2].Jumps != 2 {
		t.Fatalf("near Jita = %+v", got)
	}
	// jumps defaults to 1
	if got := get(fmt.Sprintf("id=%d", sysJita)); len(got.Systems) != 2 {
		t.Fatalf("default jumps = %+v", got)
	}
	if got := get(fmt.Sprintf("id=%d&jumps=0", sysTama)); len(got.Systems) != 1 || got.Systems[0].ID != sysTama {
		t.Fatalf("0 jumps = %+v", got)
	}
	// 25 in range: the nearest 20, by name within a jump count
	got = get(fmt.Sprintf("id=%d&jumps=1", sysTama))
	if !got.Truncated || len(got.Systems) != 20 || got.Systems[0].Name != "Tama" || got.Systems[1].Name != "S01" || got.Systems[19].Name != "S19" {
		t.Fatalf("near Tama = %+v", got)
	}
	// wormholes are left out
	for _, s := range got.Systems {
		if s.ID == 31000005 {
			t.Fatalf("near Tama lists a wormhole: %+v", got)
		}
	}
}

func TestSystemsNearErrors(t *testing.T) {
	e := nearEnv(t)
	admin := e.newClient()
	admin.login(adminID)
	tama := fmt.Sprintf("id=%d", sysTama)
	for _, q := range []string{"", "id=x", "id=31000005", tama + "&jumps=-1", tama + "&jumps=6", tama + "&jumps=x"} {
		admin.mustStatus(400, "GET", "/api/systems/near?"+q, "")
	}
	admin.mustStatus(404, "GET", "/api/systems/near?id=30999999", "")

	e.newClient().mustStatus(401, "GET", "/api/systems/near?"+tama, "")
	admin.mustStatus(201, "POST", "/api/admin/users", `{"user_id":"`+otherID+`","can_lookup":false}`)
	nolookup := e.newClient()
	nolookup.login(otherID)
	nolookup.mustStatus(403, "GET", "/api/systems/near?"+tama, "")
}
