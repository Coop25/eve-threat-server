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
	raTotals  int
	raDay     map[string]int // day -> times RawDay streams one kill then returns RetryAfter
}

func (f *fakeDays) DayTotals(context.Context) (map[string]int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.totalsN++
	if f.raTotals > 0 {
		f.raTotals--
		return nil, &zkill.RetryAfterError{Wait: 90 * time.Second}
	}
	return f.totals, f.totalsErr
}

func (f *fakeDays) RawDay(_ context.Context, day time.Time, fn func(int64, json.RawMessage) error) error {
	f.mu.Lock()
	key := day.Format("20060102")
	f.requested = append(f.requested, key)
	err := f.errs[key]
	files := f.files[key]
	ra := f.raDay[key] > 0
	if ra {
		f.raDay[key]--
	}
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
		if ra {
			return &zkill.RetryAfterError{Wait: 45 * time.Second}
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
	_, err := runBackfillSleeps(t, st, src, days)
	return err
}

func runBackfillSleeps(t *testing.T, st *store.Store, src DaySource, days int) ([]time.Duration, error) {
	t.Helper()
	var sleeps []time.Duration
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	clk := Clock{
		Now: func() time.Time { return bfNow },
		Sleep: func(ctx context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			if d == backfillPassEvery {
				cancel()
			}
			return ctx.Err()
		},
	}
	err := NewBackfill(src, st, fakeStatic{}, clk, days).Run(ctx)
	if !errors.Is(err, context.Canceled) {
		return sleeps, err
	}
	return sleeps, nil
}

func dayStatus(t *testing.T, st *store.Store, day string) (status string, attempts, count int) {
	t.Helper()
	status, attempts, count, _ = dayRow(t, st, day)
	return
}

func dayRow(t *testing.T, st *store.Store, day string) (status string, attempts, count, skipped int) {
	t.Helper()
	err := st.Pool().QueryRow(context.Background(),
		`SELECT status, attempts, killmail_count, skipped_count FROM backfill_days WHERE day = $1::date`, day).Scan(&status, &attempts, &count, &skipped)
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

func TestBackfillMarksGanksAcrossMidnight(t *testing.T) {
	st := store.NewTestStore(t)
	concord := func(id int64, at string, victim int64) string {
		return fmt.Sprintf(`{"killmail_id":%d,"killmail_time":%q,"solar_system_id":30000001,
"victim":{"character_id":%d,"corporation_id":22,"ship_type_id":622},
"attackers":[{"corporation_id":1000125,"ship_type_id":17841,"final_blow":true}]}`, id, at, victim)
	}
	src := newFakeDays("20260308", "20260309")
	src.files["20260308"] = []string{
		// 11 ganks at 23:55; CONCORD kills 11 at 00:02, in the next day's file.
		rawKill(1, "2026-03-08T23:55:00Z", 9, 11),
		// 13's CONCORD kill comes 15 minutes later: too late to be this kill's.
		rawKill(3, "2026-03-08T23:50:00Z", 7, 13),
	}
	src.files["20260309"] = []string{
		concord(2, "2026-03-09T00:02:00Z", 11),
		concord(4, "2026-03-09T00:05:00Z", 13),
	}
	if err := runBackfill(t, st, src, 2); err != nil {
		t.Fatal(err)
	}
	labels := func(id int64) (l []string) {
		if err := st.Pool().QueryRow(context.Background(), `SELECT labels FROM killmails WHERE killmail_id = $1`, id).Scan(&l); err != nil {
			t.Fatal(err)
		}
		return
	}
	if !slices.Contains(labels(1), "ganked") {
		t.Fatalf("gank before midnight not marked: %v (days fetched %v)", labels(1), src.requested)
	}
	if slices.Contains(labels(3), "ganked") {
		t.Fatalf("kill 15 minutes before its CONCORD kill marked: %v", labels(3))
	}
}

// Days backfilled before CONCORD kills were kept are fetched once more,
// which labels a gank whose CONCORD kill fell after midnight.
func TestBackfillRerunsDaysWithoutConcordKills(t *testing.T) {
	st := store.NewTestStore(t)
	ctx := context.Background()
	src := newFakeDays("20260308", "20260309")
	src.files["20260308"] = []string{rawKill(1, "2026-03-08T23:55:00Z", 9, 11)}
	src.files["20260309"] = []string{`{"killmail_id":2,"killmail_time":"2026-03-09T00:02:00Z","solar_system_id":30000001,
"victim":{"character_id":11,"corporation_id":22,"ship_type_id":622},
"attackers":[{"corporation_id":1000125,"ship_type_id":17841,"final_blow":true}]}`}
	if err := runBackfill(t, st, src, 2); err != nil {
		t.Fatal(err)
	}
	// As it was before: both days done, nothing kept, the gank unlabelled.
	if _, err := st.Pool().Exec(ctx, `UPDATE backfill_days SET concord_checked = false, last_attempt_at = now() - interval '1 day';
        DELETE FROM concord_kills;
        UPDATE killmails SET labels = array_remove(labels, 'ganked')`); err != nil {
		t.Fatal(err)
	}
	src.requested = nil
	if err := runBackfill(t, st, src, 2); err != nil {
		t.Fatal(err)
	}
	if len(src.requested) != 2 {
		t.Fatalf("re-run fetched %v, want both days once", src.requested)
	}
	var labels []string
	if err := st.Pool().QueryRow(ctx, `SELECT labels FROM killmails WHERE killmail_id = 1`).Scan(&labels); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(labels, "ganked") {
		t.Fatalf("re-run did not label the gank: %v", labels)
	}
	for _, d := range []string{"2026-03-08", "2026-03-09"} {
		if status, _, _ := dayStatus(t, st, d); status != "done" {
			t.Fatalf("%s status %s", d, status)
		}
	}
	// Checked now: a third pass fetches nothing.
	src.requested = nil
	if err := runBackfill(t, st, src, 2); err != nil {
		t.Fatal(err)
	}
	if len(src.requested) != 0 {
		t.Fatalf("checked days fetched again: %v", src.requested)
	}
}

func TestBackfillPartialDayWhenKillmailSkipped(t *testing.T) {
	st := store.NewTestStore(t)
	ctx := context.Background()
	day := time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)
	if err := st.RecordGap(ctx, day.Add(time.Hour), day.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	src := newFakeDays("20260309")
	src.files["20260309"] = []string{
		rawKill(1, "2026-03-09T10:00:00Z", 9, 11),
		`{"killmail_id":5}`, // no killmail_time: FromArchive rejects it
		rawKill(2, "2026-03-09T11:00:00Z", 8, 12),
	}
	if err := runBackfill(t, st, src, 1); err != nil {
		t.Fatal(err)
	}
	if s, _, c, sk := dayRow(t, st, "2026-03-09"); s != "partial" || c != 2 || sk != 1 {
		t.Fatalf("status %s stored %d skipped %d", s, c, sk)
	}
	if g, _ := st.OpenGaps(ctx); len(g) != 1 {
		t.Fatalf("partial day resolved the gap: %v", g)
	}
	// The live feed started at midnight today and is current, so only the gap
	// and the partial day are holes.
	if err := st.SaveCheckpoint(ctx, 1, day.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkCaughtUp(ctx, bfNow); err != nil {
		t.Fatal(err)
	}
	holes, err := st.CoverageHolesAt(ctx, day, bfNow)
	if err != nil || len(holes) != 2 || holes[1].Status != "partial" {
		t.Fatalf("holes %+v %v", holes, err)
	}
	// Retried like unavailable: not before 6h, then again.
	src.requested = nil
	if err := runBackfill(t, st, src, 1); err != nil || len(src.requested) != 0 {
		t.Fatalf("retried early: %v %v", src.requested, err)
	}
	if _, err := st.Pool().Exec(ctx, `UPDATE backfill_days SET last_attempt_at = now() - interval '7 hours'`); err != nil {
		t.Fatal(err)
	}
	if err := runBackfill(t, st, src, 1); err != nil || len(src.requested) != 1 {
		t.Fatalf("not retried after 6h: %v %v", src.requested, err)
	}
	// Once the file parses, the day closes and the gap resolves.
	src.files["20260309"] = src.files["20260309"][:1]
	if _, err := st.Pool().Exec(ctx, `UPDATE backfill_days SET last_attempt_at = now() - interval '7 hours'`); err != nil {
		t.Fatal(err)
	}
	if err := runBackfill(t, st, src, 1); err != nil {
		t.Fatal(err)
	}
	if s, _, _, sk := dayRow(t, st, "2026-03-09"); s != "done" || sk != 0 {
		t.Fatalf("status %s skipped %d", s, sk)
	}
	if g, _ := st.OpenGaps(ctx); len(g) != 0 {
		t.Fatalf("gap not resolved: %v", g)
	}
}

func TestBackfillWaitsOutRetryAfter(t *testing.T) {
	st := store.NewTestStore(t)
	src := newFakeDays("20260309")
	src.raTotals = 1
	src.raDay = map[string]int{"20260309": 1}
	src.files["20260309"] = []string{
		rawKill(1, "2026-03-09T10:00:00Z", 9, 11),
		rawKill(2, "2026-03-09T11:00:00Z", 8, 12),
	}
	sleeps, err := runBackfillSleeps(t, st, src, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []time.Duration{90 * time.Second, 45 * time.Second, backfillPassEvery}
	if !slices.Equal(sleeps, want) {
		t.Fatalf("sleeps %v want %v", sleeps, want)
	}
	if !slices.Equal(src.requested, []string{"20260309", "20260309"}) {
		t.Fatalf("day not restarted once: %v", src.requested)
	}
	if s, _, c := dayStatus(t, st, "2026-03-09"); s != "done" || c != 2 {
		t.Fatalf("status %s count %d (kills duplicated or lost)", s, c)
	}
	var n int
	_ = st.Pool().QueryRow(context.Background(), `SELECT count(*) FROM killmails`).Scan(&n)
	if n != 2 {
		t.Fatalf("rows %d", n)
	}
}
