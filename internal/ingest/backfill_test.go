package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/zkill"
)

// bfNow is "today" for backfill tests; the range is the days before it.
var bfNow = time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

type fakeStatic struct{}

func (fakeStatic) SystemSecurity(id int32) (float64, bool) { return 0.9, id == 30000001 }
func (fakeStatic) ShipGroup(int32) (int32, bool)           { return 0, false }
func (fakeStatic) ShipCategory(int32) (int32, bool)        { return 0, false }

type fakeDays struct {
	mu        sync.Mutex
	totals    map[string]int
	totalsErr error
	totalsN   int
	files     map[string][]string // day -> raw ESI killmails
	errs      map[string]error    // day -> error before streaming
	requested []string
}

func (f *fakeDays) DayTotals(context.Context) (map[string]int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.totalsN++
	return f.totals, f.totalsErr
}

func (f *fakeDays) RawDay(_ context.Context, day time.Time, fn func(int64, json.RawMessage) error) error {
	f.mu.Lock()
	key := day.Format("20060102")
	f.requested = append(f.requested, key)
	err := f.errs[key]
	files := f.files[key]
	f.mu.Unlock()
	if err != nil {
		return err
	}
	for _, raw := range files {
		var h struct {
			ID int64 `json:"killmail_id"`
		}
		_ = json.Unmarshal([]byte(raw), &h)
		if err := fn(h.ID, json.RawMessage(raw)); err != nil {
			return err
		}
	}
	return nil
}

func rawKill(id int64, at string, victimChar int64, attackerChars ...int64) string {
	var atts []string
	for _, c := range attackerChars {
		atts = append(atts, fmt.Sprintf(`{"character_id":%d,"corporation_id":22,"ship_type_id":622,"final_blow":true}`, c))
	}
	return fmt.Sprintf(`{"killmail_id":%d,"killmail_time":%q,"solar_system_id":30000001,
"victim":{"character_id":%d,"corporation_id":21,"ship_type_id":587},"attackers":[%s]}`,
		id, at, victimChar, strings.Join(atts, ","))
}

func newFakeDays(days ...string) *fakeDays {
	f := &fakeDays{totals: map[string]int{}, files: map[string][]string{}, errs: map[string]error{}}
	for _, d := range days {
		f.totals[d] = 1
	}
	return f
}

// runBackfill runs one pass: the run stops at its first hourly sleep.
func runBackfill(t *testing.T, st *store.Store, src DaySource, days int) error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	clk := Clock{
		Now: func() time.Time { return bfNow },
		Sleep: func(ctx context.Context, d time.Duration) error {
			if d == backfillPassEvery {
				cancel()
			}
			return ctx.Err()
		},
	}
	err := NewBackfill(src, st, fakeStatic{}, clk, days).Run(ctx)
	if !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

func dayStatus(t *testing.T, st *store.Store, day string) (status string, attempts, count int) {
	t.Helper()
	err := st.Pool().QueryRow(context.Background(),
		`SELECT status, attempts, killmail_count FROM backfill_days WHERE day = $1::date`, day).Scan(&status, &attempts, &count)
	if err != nil {
		t.Fatalf("day %s: %v", day, err)
	}
	return
}

func TestBackfillNewestFirst(t *testing.T) {
	st := store.NewTestStore(t)
	src := newFakeDays("20260307", "20260308", "20260309")
	if err := runBackfill(t, st, src, 3); err != nil {
		t.Fatal(err)
	}
	if want := []string{"20260309", "20260308", "20260307"}; !slices.Equal(src.requested, want) {
		t.Fatalf("requested %v want %v", src.requested, want)
	}
	if src.totalsN != 1 {
		t.Fatalf("DayTotals fetched %d times, want 1", src.totalsN)
	}
	if done, total, err := st.BackfillProgress(context.Background()); err != nil || done != 3 || total != 3 {
		t.Fatalf("progress %d/%d %v", done, total, err)
	}
}

func TestBackfillUnavailableDayRetriedLater(t *testing.T) {
	st := store.NewTestStore(t)
	ctx := context.Background()
	src := newFakeDays("20260309") // 0308 missing from totals, 0307 is a 404
	src.totals["20260307"] = 5
	src.errs["20260307"] = zkill.ErrNotFound
	if err := runBackfill(t, st, src, 3); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"2026-03-08", "2026-03-07"} {
		if s, _, _ := dayStatus(t, st, d); s != "unavailable" {
			t.Fatalf("%s status %s", d, s)
		}
	}
	// A rerun right away does not retry them.
	src.requested = nil
	if err := runBackfill(t, st, src, 3); err != nil {
		t.Fatal(err)
	}
	if len(src.requested) != 0 {
		t.Fatalf("retried too early: %v", src.requested)
	}
	// After 6h they are due again.
	if _, err := st.Pool().Exec(ctx, `UPDATE backfill_days SET last_attempt_at = now() - interval '7 hours' WHERE status = 'unavailable'`); err != nil {
		t.Fatal(err)
	}
	src.totals["20260308"] = 1
	delete(src.errs, "20260307")
	if err := runBackfill(t, st, src, 3); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"2026-03-08", "2026-03-07"} {
		if s, _, _ := dayStatus(t, st, d); s != "done" {
			t.Fatalf("%s status %s after retry", d, s)
		}
	}
}

func TestBackfillFailedDayBacksOffAndRetries(t *testing.T) {
	st := store.NewTestStore(t)
	ctx := context.Background()
	src := newFakeDays("20260309")
	src.errs["20260309"] = errors.New("boom")
	if err := runBackfill(t, st, src, 1); err != nil {
		t.Fatal(err)
	}
	if s, a, _ := dayStatus(t, st, "2026-03-09"); s != "failed" || a != 1 {
		t.Fatalf("status %s attempts %d", s, a)
	}
	src.requested = nil
	if err := runBackfill(t, st, src, 1); err != nil || len(src.requested) != 0 {
		t.Fatalf("retried inside backoff: %v %v", src.requested, err)
	}
	if _, err := st.Pool().Exec(ctx, `UPDATE backfill_days SET last_attempt_at = now() - interval '2 minutes'`); err != nil {
		t.Fatal(err)
	}
	delete(src.errs, "20260309")
	if err := runBackfill(t, st, src, 1); err != nil {
		t.Fatal(err)
	}
	if s, a, _ := dayStatus(t, st, "2026-03-09"); s != "done" || a != 0 {
		t.Fatalf("status %s attempts %d", s, a)
	}
}

func TestBackfillBanStops(t *testing.T) {
	st := store.NewTestStore(t)
	src := newFakeDays("20260309", "20260308")
	src.errs["20260309"] = fmt.Errorf("get: %w", zkill.ErrBanned)
	err := runBackfill(t, st, src, 2)
	if !errors.Is(err, zkill.ErrBanned) {
		t.Fatalf("err = %v", err)
	}
	if s, _ := st.IngestStatus(context.Background()); !s.Banned {
		t.Fatal("ban not recorded")
	}
	if len(src.requested) != 1 {
		t.Fatalf("kept going after ban: %v", src.requested)
	}
}

func TestBackfillIdempotent(t *testing.T) {
	st := store.NewTestStore(t)
	src := newFakeDays("20260309")
	src.files["20260309"] = []string{
		rawKill(1, "2026-03-09T10:00:00Z", 9, 11),
		rawKill(2, "2026-03-09T11:00:00Z", 8, 12),
	}
	count := func() (n int) {
		_ = st.Pool().QueryRow(context.Background(), `SELECT count(*) FROM killmails`).Scan(&n)
		return
	}
	for i := 0; i < 2; i++ {
		if err := runBackfill(t, st, src, 1); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Pool().Exec(context.Background(), `UPDATE backfill_days SET status = 'pending'`); err != nil {
			t.Fatal(err)
		}
		if n := count(); n != 2 {
			t.Fatalf("run %d: %d rows", i, n)
		}
	}
	if _, _, c := dayStatus(t, st, "2026-03-09"); c != 2 {
		t.Fatalf("count %d", c)
	}
}

func TestBackfillDoesNotDowngradeLive(t *testing.T) {
	st := store.NewTestStore(t)
	ctx := context.Background()
	live := killmail.Killmail{
		ID: 1, Hash: "abc", Time: time.Date(2026, 3, 9, 10, 0, 0, 0, time.UTC), SystemID: 30000001,
		Victim: killmail.Victim{CharacterID: 9, ShipTypeID: 587}, AttackerCount: 1,
		Labels: []string{"live-only"}, LabelSource: killmail.SourceLive,
		Attackers: []killmail.Attacker{{CharacterID: 11, ShipTypeID: 622}},
	}
	if _, err := st.UpsertKillmails(ctx, []killmail.Killmail{live}); err != nil {
		t.Fatal(err)
	}
	src := newFakeDays("20260309")
	src.files["20260309"] = []string{rawKill(1, "2026-03-09T10:00:00Z", 9, 11), rawKill(2, "2026-03-09T11:00:00Z", 8, 12)}
	if err := runBackfill(t, st, src, 1); err != nil {
		t.Fatal(err)
	}
	var source, hash string
	var labels []string
	if err := st.Pool().QueryRow(ctx, `SELECT labels_source, hash, labels FROM killmails WHERE killmail_id = 1`).Scan(&source, &hash, &labels); err != nil {
		t.Fatal(err)
	}
	if source != "live" || hash != "abc" || !slices.Equal(labels, []string{"live-only"}) {
		t.Fatalf("downgraded: %s %s %v", source, hash, labels)
	}
	var n int
	_ = st.Pool().QueryRow(ctx, `SELECT count(*) FROM killmails`).Scan(&n)
	if n != 2 {
		t.Fatalf("rows %d", n)
	}
}

// dayServer serves totals plus one hand-made day file keyed by killmail ID.
func dayServer(t *testing.T, day string, kills map[int64]string) *zkill.Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/history/totals.json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{%q:%d}`, day, len(kills))
	})
	mux.HandleFunc("/history/raw/"+day+".json", func(w http.ResponseWriter, _ *http.Request) {
		var parts []string
		for id, raw := range kills {
			parts = append(parts, fmt.Sprintf("%q:%s", fmt.Sprint(id), raw))
		}
		_, _ = fmt.Fprintf(w, `{%s}`, strings.Join(parts, ","))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return zkill.NewClient(zkill.Options{BaseR2Z2: srv.URL, UserAgent: "test", R2Z2RPS: 1000})
}

func TestBackfillMarksGanks(t *testing.T) {
	st := store.NewTestStore(t)
	c := dayServer(t, "20260309", map[int64]string{
		// 11 ganks victim 9 in highsec, then CONCORD kills 11 two minutes later.
		1: rawKill(1, "2026-03-09T12:00:00Z", 9, 11),
		2: `{"killmail_id":2,"killmail_time":"2026-03-09T12:02:00Z","solar_system_id":30000001,
"victim":{"character_id":11,"corporation_id":22,"ship_type_id":622},
"attackers":[{"corporation_id":1000125,"ship_type_id":17841,"final_blow":true}]}`,
		// An unrelated kill stays unmarked.
		3: rawKill(3, "2026-03-09T13:00:00Z", 7, 13),
	})
	if err := runBackfill(t, st, c, 1); err != nil {
		t.Fatal(err)
	}
	labels := func(id int64) (l []string) {
		if err := st.Pool().QueryRow(context.Background(), `SELECT labels FROM killmails WHERE killmail_id = $1`, id).Scan(&l); err != nil {
			t.Fatal(err)
		}
		return
	}
	if !slices.Contains(labels(1), "ganked") {
		t.Fatalf("gank not marked: %v", labels(1))
	}
	if slices.Contains(labels(3), "ganked") || slices.Contains(labels(2), "ganked") {
		t.Fatalf("over-marked: %v %v", labels(2), labels(3))
	}
}
