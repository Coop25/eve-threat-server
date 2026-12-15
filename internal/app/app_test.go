package app

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/config"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/web"
)

const (
	smokeSeq      = 1000
	smokeKillID   = 140485350
	smokeAttacker = 91755520
	smokePilot    = "Smoke Pilot"
	smokeUser     = "200000000000000002"
	smokeSecret   = "0123456789abcdef0123456789abcdef"
)

// smokeEnvelope is the Task 4 live fixture, moved to an hour ago (inside
// every scoring window) and into a system of the static data fixture.
func smokeEnvelope(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("../killmail/testdata/live_envelope.json")
	if err != nil {
		t.Fatal(err)
	}
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatal(err)
	}
	esi := env["esi"].(map[string]any)
	esi["killmail_time"] = time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	esi["solar_system_id"] = 30000002
	env["sequence_id"] = smokeSeq
	out, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// fakeServices serves R2Z2, the zKill API, ESI and EVE Ref from one server.
type fakeServices struct {
	*httptest.Server
	served atomic.Int32 // times the live envelope was served
	zkb    atomic.Int32 // every R2Z2 and zKill API request
}

func fakes(t *testing.T) *fakeServices {
	t.Helper()
	envelope := smokeEnvelope(t)
	static, err := os.ReadFile("../staticdata/testdata/reference-mini.tar.xz")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeServices{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /r2z2/ephemeral/sequence.json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"sequence":1000}`)
	})
	mux.HandleFunc("GET /r2z2/ephemeral/{file}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("file") != "1000.json" {
			http.NotFound(w, r)
			return
		}
		f.served.Add(1)
		_, _ = w.Write(envelope)
	})
	mux.HandleFunc("GET /r2z2/history/totals.json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{}`)
	})
	mux.HandleFunc("GET /zkill/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `[]`)
	})
	mux.HandleFunc("POST /esi/universe/ids/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"characters":[{"id":91755520,"name":"Smoke Pilot"}]}`)
	})
	mux.HandleFunc("POST /esi/characters/affiliation/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `[{"character_id":91755520,"corporation_id":98754582,"alliance_id":1900696668}]`)
	})
	mux.HandleFunc("POST /esi/universe/names/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `[]`)
	})
	mux.HandleFunc("GET /everef/reference-data-latest.tar.xz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(static)
	})
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/r2z2/") || strings.HasPrefix(r.URL.Path, "/zkill/") {
			f.zkb.Add(1)
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeServices) options(pub, lan net.Listener) Options {
	return Options{
		Listener: pub, LocalListener: lan,
		R2Z2BaseURL: f.URL + "/r2z2", ZkillAPIBaseURL: f.URL + "/zkill", ESIBaseURL: f.URL + "/esi",
	}
}

// smokeConfig turns every worker on, against the fakes.
func smokeConfig(dbURL string, f *fakeServices) config.Config {
	return config.Config{
		DatabaseURL:      dbURL,
		SessionSecret:    smokeSecret,
		PublicBaseURL:    "http://ets.test",
		R2Z2RPS:          10,
		ZkillAPIInterval: 10 * time.Millisecond,
		BackfillDays:     2,
		RetentionDays:    365,
		CardTTL:          15 * time.Minute,
		IngestLive:       true,
		IngestBackfill:   true,
		Enrichment:       true,
		StaticDataURL:    f.URL + "/everef/reference-data-latest.tar.xz",
	}
}

// startApp runs the app until the returned stop (also run on cleanup), which
// fails the test if Run errors or does not stop within 20s.
func startApp(t *testing.T, cfg config.Config, opts Options) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg, "test", opts) }()
	stopped := false
	stop = func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run returned %v", err)
			}
		case <-time.After(20 * time.Second):
			t.Error("Run did not stop within 20s")
		}
	}
	t.Cleanup(stop)
	return stop
}

// testDatabase creates a scratch schema and returns a URL bound to it.
func testDatabase(t *testing.T) string {
	t.Helper()
	base := os.Getenv("ETS_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("ETS_TEST_DATABASE_URL not set")
	}
	var b [8]byte
	_, _ = rand.Read(b[:])
	schema := "ets_test_" + hex.EncodeToString(b[:])
	admin, err := store.New(context.Background(), base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Pool().Exec(context.Background(), "CREATE SCHEMA "+schema); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Pool().Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		admin.Close()
	})
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// eventually polls cond every 50ms until it holds or the timeout passes.
func eventually(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// quick is for requests that must answer promptly.
var quick = &http.Client{Timeout: 5 * time.Second}

func get(c *http.Client, u string) (int, string) {
	resp, err := c.Get(u)
	if err != nil {
		return 0, err.Error()
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// TestAppStartsAndServes runs the real wiring against the test database with
// fake R2Z2, zKill, ESI and EVE Ref servers. The card is read from the SSE
// stream (/api/stream), which is where the hub delivers it.
func TestAppStartsAndServes(t *testing.T) {
	dbURL := testDatabase(t)
	fk := fakes(t)
	pub, lan := listen(t), listen(t)
	stop := startApp(t, smokeConfig(dbURL, fk), fk.options(pub, lan))
	base := "http://" + pub.Addr().String()

	eventually(t, "/healthz", 10*time.Second, func() bool {
		code, _ := get(quick, base+"/healthz")
		return code == http.StatusOK
	})
	if code, _ := get(quick, "http://"+lan.Addr().String()+"/healthz"); code != http.StatusOK {
		t.Fatalf("LAN /healthz = %d", code)
	}

	st, err := store.New(context.Background(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	eventually(t, "the live killmail to be stored", 10*time.Second, func() bool {
		var n int
		err := st.Pool().QueryRow(context.Background(),
			`SELECT count(*) FROM killmails WHERE killmail_id = $1 AND labels_source = 'live'`, smokeKillID).Scan(&n)
		return err == nil && n == 1
	})
	if fk.served.Load() == 0 {
		t.Fatal("fake R2Z2 never served the envelope")
	}

	u, err := st.AddUser(context.Background(), smokeUser, true, false)
	if err != nil {
		t.Fatal(err)
	}
	ck, err := web.SessionCookie(smokeSecret, smokeUser, u.SessionVersion, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	baseURL, _ := url.Parse(base)
	jar.SetCookies(baseURL, []*http.Cookie{ck})
	c := &http.Client{Jar: jar, Timeout: 30 * time.Second}

	eventually(t, "static data to load", 10*time.Second, func() bool {
		_, body := get(c, base+"/api/systems?q=Beta")
		return strings.Contains(body, `"Beta"`)
	})

	streamCtx, closeStream := context.WithCancel(context.Background())
	defer closeStream()
	req, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, base+"/api/stream", nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream = %d", resp.StatusCode)
	}
	cards := make(chan string, 16)
	go func() {
		defer func() { _ = resp.Body.Close() }()
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
		event := ""
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: ") && (event == "card_start" || event == "card_rows"):
				// A new scan's card opens, then its rows come in batches.
				cards <- strings.TrimPrefix(line, "data: ")
			}
		}
	}()

	post, err := http.NewRequest(http.MethodPost, base+"/api/scans",
		strings.NewReader(`{"text":"`+smokePilot+`","system":"Beta"}`))
	if err != nil {
		t.Fatal(err)
	}
	post.Header.Set("Content-Type", "application/json")
	presp, err := c.Do(post)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(presp.Body)
	_ = presp.Body.Close()
	if presp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/scans = %d %s", presp.StatusCode, body)
	}

	next := func(what string) string {
		select {
		case data := <-cards:
			return data
		case <-time.After(10 * time.Second):
			t.Fatalf("no %s on the stream", what)
		}
		return ""
	}
	var start struct {
		Card struct {
			SystemName string `json:"system_name"`
		} `json:"card"`
	}
	if data := next("card_start"); json.Unmarshal([]byte(data), &start) != nil || start.Card.SystemName != "Beta" {
		t.Fatalf("card_start = %s, want Beta", data)
	}
	var rows struct {
		Rows []struct {
			CharacterID int64 `json:"character_id"`
			Kills       int   `json:"kills"`
		} `json:"rows"`
	}
	if data := next("card_rows"); json.Unmarshal([]byte(data), &rows) != nil || len(rows.Rows) != 1 ||
		rows.Rows[0].CharacterID != smokeAttacker || rows.Rows[0].Kills != 1 {
		t.Fatalf("card_rows = %s, want %s (id %d) on 1 kill", data, smokePilot, smokeAttacker)
	}
	closeStream()
	stop()
}

// TestBannedIngestStartsNothing: with a zKillboard ban recorded, live ingest,
// backfill and enrichment stay off and nothing is sent to R2Z2 or zKill.
func TestBannedIngestStartsNothing(t *testing.T) {
	dbURL := testDatabase(t)
	ctx := context.Background()
	st, err := store.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.SetIngestError(ctx, "zkill: banned (HTTP 403)", true); err != nil {
		t.Fatal(err)
	}
	fk := fakes(t)
	pub := listen(t)
	stop := startApp(t, smokeConfig(dbURL, fk), fk.options(pub, nil))
	base := "http://" + pub.Addr().String()
	eventually(t, "/healthz", 10*time.Second, func() bool {
		code, _ := get(quick, base+"/healthz")
		return code == http.StatusOK
	})
	// Backfill only waits for static data; give every worker time to start.
	eventually(t, "static data to load", 10*time.Second, func() bool {
		b, err := st.StaticBuild(ctx)
		return err == nil && b != ""
	})
	time.Sleep(time.Second)
	if n := fk.zkb.Load(); n != 0 {
		t.Fatalf("%d R2Z2/zKill requests while banned, want 0", n)
	}
	stop()
}

// TestRunWithoutAddrFails: no listener and no address is an error, not a panic.
func TestRunWithoutAddrFails(t *testing.T) {
	dbURL := testDatabase(t)
	fk := fakes(t)
	cfg := smokeConfig(dbURL, fk)
	cfg.Addr = ""
	cfg.IngestLive, cfg.IngestBackfill, cfg.Enrichment = false, false, false
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := Run(ctx, cfg, "test", fk.options(nil, nil)); err == nil || !strings.Contains(err.Error(), "address") {
		t.Fatalf("Run = %v, want an error about the missing address", err)
	}
}
