package esi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
)

func TestRefresherWaitIsRandomWithinBoundsAndBacksOff(t *testing.T) {
	r := NewRefresher(nil, nil, RefreshOptions{Batch: 5000, MinWait: 5 * time.Minute, MaxWait: 20 * time.Minute})
	if r.opt.Batch != MaxRefreshBatch {
		t.Fatalf("batch = %d, want clamped to %d", r.opt.Batch, MaxRefreshBatch)
	}
	r.Rand = func(int64) int64 { return 0 }
	if got := r.wait(0); got != 5*time.Minute {
		t.Fatalf("lowest wait = %v", got)
	}
	r.Rand = func(n int64) int64 { return n - 1 }
	if got := r.wait(0); got != 20*time.Minute {
		t.Fatalf("highest wait = %v", got)
	}
	r.Rand = func(int64) int64 { return 0 }
	if got := r.wait(2); got != 20*time.Minute {
		t.Fatalf("after 2 failures = %v, want 4x the wait", got)
	}
	if got := r.wait(30); got != refreshMaxBackoff {
		t.Fatalf("after many failures = %v, want the cap %v", got, refreshMaxBackoff)
	}
	for range 1000 {
		r.Rand = func(n int64) int64 { return time.Now().UnixNano() % n }
		if got := r.wait(0); got < 5*time.Minute || got > 20*time.Minute {
			t.Fatalf("wait %v out of bounds", got)
		}
	}
}

// tqOnline is /status/ while Tranquility is up.
const tqOnline = `{"players":20000,"server_version":"3857798","start_time":"2026-12-15T11:05:33Z"}`

// affiliationServer answers /status/ (online), /characters/affiliation/ (corp = id+1000,
// alliance 77) and /universe/names/, recording each affiliation call.
func affiliationServer(t *testing.T) (*httptest.Server, func() [][]int64) {
	var mu sync.Mutex
	var calls [][]int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ids []int64
		_ = json.NewDecoder(r.Body).Decode(&ids)
		switch r.URL.Path {
		case "/status/":
			_, _ = w.Write([]byte(tqOnline))
		case "/characters/affiliation/":
			mu.Lock()
			calls = append(calls, ids)
			mu.Unlock()
			out := []map[string]int64{}
			for _, id := range ids {
				out = append(out, map[string]int64{"character_id": id, "corporation_id": id + 1000, "alliance_id": 77})
			}
			_ = json.NewEncoder(w).Encode(out)
		case "/universe/names/":
			out := []map[string]any{}
			for _, id := range ids {
				out = append(out, map[string]any{"id": id, "name": fmt.Sprintf("Entity %d", id)})
			}
			_ = json.NewEncoder(w).Encode(out)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() [][]int64 {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(calls)
	}
}

func TestRefresherWaveChecksOnlyStaleCharactersOldestFirst(t *testing.T) {
	st := store.NewTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	var cs []store.Character
	for i := int64(1); i <= 5; i++ {
		// 1 is the oldest; 5 was checked an hour ago and is fresh.
		at := now.Add(-time.Duration(100-i*10) * time.Hour)
		if i == 5 {
			at = now.Add(-time.Hour)
		}
		cs = append(cs, store.Character{ID: i, Name: fmt.Sprintf("C%d", i), CorporationID: 1, AffiliationCheckedAt: at})
	}
	if err := st.SaveCharacters(ctx, cs); err != nil {
		t.Fatal(err)
	}
	srv, calls := affiliationServer(t)
	r := NewRefresher(NewClient(srv.URL, testUA, nil), st, RefreshOptions{Batch: 3, MinWait: time.Minute, MaxWait: time.Minute})
	r.Now = func() time.Time { return now }

	n, err := r.Wave(ctx)
	if err != nil || n != 3 {
		t.Fatalf("first wave = %d %v, want 3", n, err)
	}
	n, err = r.Wave(ctx)
	if err != nil || n != 1 {
		t.Fatalf("second wave = %d %v, want 1 (only 4 is left stale)", n, err)
	}
	n, err = r.Wave(ctx)
	if err != nil || n != 0 {
		t.Fatalf("third wave = %d %v, want nothing to do", n, err)
	}
	got := calls()
	if fmt.Sprint(got) != "[[1 2 3] [4]]" {
		t.Fatalf("ESI calls %v, want [[1 2 3] [4]] and none for fresh 5", got)
	}
	c, _, err := st.CharacterByID(ctx, 2)
	if err != nil || c.CorporationID != 1002 || c.AllianceID != 77 || !c.AffiliationCheckedAt.Equal(now) {
		t.Fatalf("character 2 = %+v %v", c, err)
	}
	names, err := st.EntityNames(ctx, []int64{1002, 77})
	if err != nil || names[1002] != "Entity 1002" || names[77] != "Entity 77" {
		t.Fatalf("entity names = %v %v", names, err)
	}
	if k := entityKind(t, st, 1002); k != "corporation" {
		t.Fatalf("kind of 1002 = %q", k)
	}
	if k := entityKind(t, st, 77); k != "alliance" {
		t.Fatalf("kind of 77 = %q", k)
	}
}

func TestRefresherRunNeverStartsWithAWave(t *testing.T) {
	srv, calls := affiliationServer(t)
	r := NewRefresher(NewClient(srv.URL, testUA, nil), nil, RefreshOptions{Batch: 10, MinWait: 5 * time.Minute, MaxWait: 20 * time.Minute})
	var waits []time.Duration
	r.Sleep = func(ctx context.Context, d time.Duration) error {
		waits = append(waits, d)
		return context.Canceled // stop before the first wave
	}
	if err := r.Run(context.Background()); err != context.Canceled {
		t.Fatalf("run = %v", err)
	}
	if len(waits) != 1 || waits[0] < 5*time.Minute || len(calls()) != 0 {
		t.Fatalf("waits %v, calls %v: want one wait of at least 5m before any call", waits, calls())
	}
}

func TestRefresherSkipsWaveWhenErrorBudgetIsLow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-ESI-Error-Limit-Remain", "20")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, testUA, nil)
	if _, err := c.Affiliations(context.Background(), []int64{1}); err != nil {
		t.Fatal(err)
	}
	// A nil store would panic if the wave went on to query it.
	r := NewRefresher(c, nil, RefreshOptions{Batch: 10})
	if n, err := r.Wave(context.Background()); n != 0 || err != nil {
		t.Fatalf("wave = %d %v, want skipped", n, err)
	}
}

func TestRefresherRunsAgainOnceTheErrorWindowResets(t *testing.T) {
	st := store.NewTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	if err := st.SaveCharacters(ctx, []store.Character{{ID: 1, Name: "Old", CorporationID: 1, AffiliationCheckedAt: now.Add(-48 * time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	low := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if low {
			w.Header().Set("X-ESI-Error-Limit-Remain", "20")
			w.Header().Set("X-ESI-Error-Limit-Reset", "45")
		}
		_, _ = w.Write([]byte(`[{"character_id":1,"corporation_id":5,"alliance_id":0}]`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, testUA, nil)
	clock := now
	c.Now = func() time.Time { return clock }
	// A scan's call leaves a low budget; then nothing calls ESI.
	if _, err := c.Affiliations(ctx, []int64{1}); err != nil {
		t.Fatal(err)
	}
	low = false
	r := NewRefresher(c, st, RefreshOptions{Batch: 10})
	r.Now = func() time.Time { return clock }
	clock = now.Add(44 * time.Second)
	if n, err := r.Wave(ctx); n != 0 || err != nil {
		t.Fatalf("inside the error window: wave = %d %v, want skipped", n, err)
	}
	clock = now.Add(45 * time.Second)
	if n, err := r.Wave(ctx); n != 1 || err != nil {
		t.Fatalf("after the window reset: wave = %d %v, want it to run", n, err)
	}
}

func TestRefresherRunRecordsStatus(t *testing.T) {
	st := store.NewTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	if err := st.SaveCharacters(ctx, []store.Character{{ID: 1, Name: "Old", CorporationID: 1, AffiliationCheckedAt: now.Add(-48 * time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	fail := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/status/" {
			_, _ = w.Write([]byte(tqOnline))
			return
		}
		if fail {
			http.Error(w, "bad gateway", http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`[{"character_id":1,"corporation_id":5,"alliance_id":0}]`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, testUA, nil)
	r := NewRefresher(c, st, RefreshOptions{Batch: 10, MinWait: 5 * time.Minute, MaxWait: 5 * time.Minute})
	r.Now = func() time.Time { return now }
	var statuses []RefreshStatus
	sleeps := 0
	r.Sleep = func(ctx context.Context, d time.Duration) error {
		sleeps++
		if sleeps > 1 {
			statuses = append(statuses, r.Status())
		}
		if sleeps == 2 {
			fail = false
		}
		if sleeps == 3 {
			return context.Canceled
		}
		return nil
	}
	if err := r.Run(ctx); err != context.Canceled {
		t.Fatalf("run = %v", err)
	}
	if s := statuses[0]; s.Failures != 1 || s.LastError == "" || s.Checked != 0 || !s.NextWave.Equal(now.Add(10*time.Minute)) {
		t.Fatalf("after a failed wave: %+v (next wave should be doubled)", s)
	}
	if s := statuses[1]; s.Failures != 0 || s.LastError != "" || s.LastChecked != 1 || s.Checked != 1 || !s.LastWave.Equal(now) {
		t.Fatalf("after a good wave: %+v", s)
	}
}

func TestRefresherFillsTheCallOldestFirstOnceOneIsDue(t *testing.T) {
	st := store.NewTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	save := func(id int64, age time.Duration) {
		t.Helper()
		if err := st.SaveCharacters(ctx, []store.Character{{ID: id, Name: fmt.Sprintf("C%d", id), CorporationID: 1, AffiliationCheckedAt: now.Add(-age)}}); err != nil {
			t.Fatal(err)
		}
	}
	// Nothing over 6h: no wave, even with room to spare.
	save(1, 5*time.Hour)
	save(2, 3*time.Hour)
	save(3, 30*time.Minute) // under the 1h floor: never filler
	srv, calls := affiliationServer(t)
	r := NewRefresher(NewClient(srv.URL, testUA, nil), st, RefreshOptions{Batch: 10})
	r.Now = func() time.Time { return now }
	if s := r.Status(); s.StaleAfter != 6*time.Hour || s.MinAge != time.Hour {
		t.Fatalf("status = %+v, want due after 6h, filler from 1h", s)
	}
	if n, err := r.Wave(ctx); err != nil || n != 0 || len(calls()) != 0 {
		t.Fatalf("wave with nothing due = %d %v, calls %v", n, err, calls())
	}
	// One is due: it goes first, the 5h and 3h ones fill the call, the
	// 30-minute one does not.
	save(4, 7*time.Hour)
	if n, err := r.Wave(ctx); err != nil || n != 3 || fmt.Sprint(calls()) != "[[4 1 2]]" {
		t.Fatalf("wave = %d %v, calls %v: want [[4 1 2]]", n, err, calls())
	}
	// A small batch takes the oldest only.
	save(5, 8*time.Hour)
	save(6, 2*time.Hour)
	r.opt.Batch = 1
	if _, err := r.Wave(ctx); err != nil || fmt.Sprint(calls()[1]) != "[5]" {
		t.Fatalf("calls %v, want the 8h-old one alone", calls())
	}
}

func TestRefresherHoldsWavesWhileTranquilityIsOffline(t *testing.T) {
	st := store.NewTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC)
	if err := st.SaveCharacters(ctx, []store.Character{{ID: 1, Name: "Old", CorporationID: 1, AffiliationCheckedAt: now.Add(-48 * time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	// /status/ answers: up, down, staff only, open. The first wave fails
	// on its affiliation call, to see that the hold keeps that failure.
	answers := []string{"up", "503", "vip", "up"}
	var mu sync.Mutex
	statusCalls, affCalls := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/status/":
			a := answers[min(statusCalls, len(answers)-1)]
			statusCalls++
			switch a {
			case "503":
				http.Error(w, `{"error":"The datasource tranquility is temporarily unavailable"}`, http.StatusServiceUnavailable)
			case "vip":
				_, _ = w.Write([]byte(`{"players":3,"server_version":"1","start_time":"2026-12-15T11:20:00Z","vip":true}`))
			default:
				_, _ = w.Write([]byte(tqOnline))
			}
		case "/characters/affiliation/":
			affCalls++
			if affCalls == 1 {
				http.Error(w, "bad gateway", http.StatusBadGateway)
				return
			}
			if statusCalls < len(answers) {
				t.Errorf("affiliation call while Tranquility was down")
			}
			_, _ = w.Write([]byte(`[{"character_id":1,"corporation_id":5,"alliance_id":0}]`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer srv.Close()
	r := NewRefresher(NewClient(srv.URL, testUA, nil), st, RefreshOptions{Batch: 10, MinWait: 5 * time.Minute, MaxWait: 5 * time.Minute})
	r.Now = func() time.Time { return now }
	var waits []time.Duration
	var statuses []RefreshStatus
	r.Sleep = func(ctx context.Context, d time.Duration) error {
		waits = append(waits, d)
		statuses = append(statuses, r.Status())
		if len(waits) == 5 {
			return context.Canceled // the wait after the good wave
		}
		return nil
	}
	if err := r.Run(ctx); err != context.Canceled {
		t.Fatalf("run = %v", err)
	}
	// 5m, failed wave: 10m (backoff), held twice: OfflineRetry each, then
	// the good wave resets the wait to 5m.
	want := []time.Duration{5 * time.Minute, 10 * time.Minute, OfflineRetry, OfflineRetry, 5 * time.Minute}
	if fmt.Sprint(waits) != fmt.Sprint(want) {
		t.Fatalf("waits = %v, want %v", waits, want)
	}
	if affCalls != 2 {
		t.Fatalf("affiliation calls = %d, want the failed one and one once Tranquility was up", affCalls)
	}
	failed := statuses[1]
	if failed.Failures != 1 || failed.LastError == "" || failed.Offline != "" {
		t.Fatalf("after the failed wave: %+v", failed)
	}
	for i, why := range []string{"503", "VIP"} {
		s := statuses[2+i]
		if !strings.Contains(s.Offline, why) || s.Failures != 1 || s.LastError != failed.LastError || !s.LastWave.Equal(failed.LastWave) ||
			!s.NextWave.Equal(now.Add(OfflineRetry)) {
			t.Fatalf("held (%s): %+v, want the failed wave kept and the next try in %v", why, s, OfflineRetry)
		}
	}
	if s := statuses[4]; s.Offline != "" || s.LastError != "" || s.Failures != 0 || s.Checked != 1 {
		t.Fatalf("after the good wave: %+v", s)
	}
}

func TestRefresherAsksForStatusOnlyWhenAWaveWouldCall(t *testing.T) {
	st := store.NewTestStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC)
	if err := st.SaveCharacters(ctx, []store.Character{{ID: 1, Name: "Fresh", CorporationID: 1, AffiliationCheckedAt: now.Add(-2 * time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	r := NewRefresher(NewClient(srv.URL, testUA, nil), st, RefreshOptions{Batch: 10})
	r.Now = func() time.Time { return now }
	if n, err := r.Wave(ctx); n != 0 || err != nil || calls != 0 {
		t.Fatalf("nothing due: wave = %d %v with %d ESI calls, want none", n, err, calls)
	}
}

func TestTranquilityDownOnlyOnDowntimeAnswers(t *testing.T) {
	for _, tc := range []struct {
		code int
		body string
		down string
	}{
		{503, "down", "503"},
		{504, "timeout", "504"},
		{200, `{"players":3,"vip":true}`, "VIP"},
		{200, tqOnline, ""},
		{502, "bad gateway", ""}, // a blip: the wave decides
		{404, "not found", ""},   // a proxy without /status/ must not stop the waves
		{429, "slow down", ""},
		{200, `not json`, ""},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.code)
			_, _ = w.Write([]byte(tc.body))
		}))
		r := NewRefresher(NewClient(srv.URL, testUA, nil), nil, RefreshOptions{Batch: 10})
		got := r.tranquilityDown(context.Background())
		srv.Close()
		if (tc.down == "") != (got == "") || !strings.Contains(got, tc.down) {
			t.Errorf("HTTP %d %s: down = %q, want %q", tc.code, tc.body, got, tc.down)
		}
	}
}

func TestServerStatusDecodes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/status/" || r.Header.Get("Content-Type") != "" {
			t.Errorf("request %s %s, content type %q", r.Method, r.URL.Path, r.Header.Get("Content-Type"))
		}
		_, _ = w.Write([]byte(`{"server_version":"3857798","players":4469,"vip":false,"start_time":"2026-12-17T11:05:33Z"}`))
	}))
	defer srv.Close()
	st, err := NewClient(srv.URL, testUA, nil).ServerStatus(context.Background())
	if err != nil || st.Players != 4469 || st.VIP || st.ServerVersion != "3857798" || !st.StartTime.Equal(time.Date(2026, 12, 17, 11, 5, 33, 0, time.UTC)) {
		t.Fatalf("status = %+v %v", st, err)
	}
}
