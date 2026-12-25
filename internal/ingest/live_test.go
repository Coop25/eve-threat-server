package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/zkill"
)

var t0 = time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

type fakeClock struct {
	mu     sync.Mutex
	t      time.Time
	sleeps []time.Duration
	// onSleep runs after each recorded sleep (used to stop a run).
	onSleep func(n int)
}

func (f *fakeClock) clock() Clock { return Clock{Now: f.now, Sleep: f.sleep} }
func (f *fakeClock) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t
}
func (f *fakeClock) sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	f.t = f.t.Add(d)
	f.sleeps = append(f.sleeps, d)
	n := len(f.sleeps)
	cb := f.onSleep
	f.mu.Unlock()
	if cb != nil {
		cb(n)
	}
	return nil
}

type result struct {
	env zkill.Envelope
	err error
}

// fakeSource serves scripted results per sequence; the last result repeats.
// When a sequence has no script, onMissing runs (typically cancelling the run).
type fakeSource struct {
	mu        sync.Mutex
	script    map[int64][]result
	requested []int64
	pointers  []result
	pointerN  int
	onMissing func()
}

func newSource() *fakeSource { return &fakeSource{script: map[int64][]result{}} }

func (f *fakeSource) on(seq int64, rs ...result) { f.script[seq] = rs }

func (f *fakeSource) SequencePointer(ctx context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.pointers[min(f.pointerN, len(f.pointers)-1)]
	f.pointerN++
	return r.env.SequenceID, r.err
}

func (f *fakeSource) Sequence(ctx context.Context, seq int64) (zkill.Envelope, error) {
	f.mu.Lock()
	f.requested = append(f.requested, seq)
	rs := f.script[seq]
	if len(rs) == 0 {
		cb := f.onMissing
		f.mu.Unlock()
		if cb != nil {
			cb()
		}
		return zkill.Envelope{}, ctx.Err()
	}
	r := rs[0]
	if len(rs) > 1 {
		f.script[seq] = rs[1:]
	}
	f.mu.Unlock()
	return r.env, r.err
}

func ok(id int64, hash string, updated *int64) result {
	esi := fmt.Sprintf(`{"killmail_id":%d,"killmail_time":"2026-03-10T11:00:00Z","solar_system_id":30000142,
		"victim":{"character_id":9,"corporation_id":90,"ship_type_id":587},"attackers":[{"character_id":11,"final_blow":true,"ship_type_id":622}]}`, id)
	zkb := fmt.Sprintf(`{"hash":%q,"labels":["pvp"],"totalValue":1.5}`, hash)
	return result{env: zkill.Envelope{KillmailID: id, Hash: hash, ESI: json.RawMessage(esi), ZKB: json.RawMessage(zkb), SequenceUpdated: updated}}
}

func notFound() result   { return result{err: zkill.ErrNotFound} }
func ptr(n int64) result { return result{env: zkill.Envelope{SequenceID: n}} }
func i64(n int64) *int64 { return &n }

type harness struct {
	st     *store.Store
	src    *fakeSource
	clk    *fakeClock
	cancel context.CancelFunc
	t      *testing.T
	ctx    context.Context
	kills  []killmail.Killmail
	live   *Live
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, st: store.NewTestStore(t), src: newSource(), clk: &fakeClock{t: t0}}
	h.ctx, h.cancel = context.WithCancel(context.Background())
	t.Cleanup(h.cancel)
	h.src.onMissing = h.cancel
	h.live = NewLive(h.src, h.st, func(k killmail.Killmail) { h.kills = append(h.kills, k) }, h.clk.clock())
	return h
}

func (h *harness) run(t *testing.T) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- h.live.Run(h.ctx) }()
	select {
	case err := <-done:
		return err
	case <-time.After(20 * time.Second):
		t.Fatal("Run did not return")
		return nil
	}
}

func (h *harness) seed(t *testing.T, seq int64, at time.Time) {
	t.Helper()
	if err := h.st.SaveCheckpoint(context.Background(), seq, at); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) checkpoint(t *testing.T) int64 {
	t.Helper()
	seq, _, okc, err := h.st.GetCheckpoint(context.Background())
	if err != nil || !okc {
		t.Fatalf("checkpoint: %v %v", okc, err)
	}
	return seq
}

func TestStartsFromPointerWithoutCheckpoint(t *testing.T) {
	h := newHarness(t)
	h.src.pointers = []result{ptr(500)}
	h.src.on(500, ok(1, "a", nil))
	if err := h.run(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if !slices.Equal(h.src.requested, []int64{500, 501}) {
		t.Fatalf("requested %v", h.src.requested)
	}
	if got := h.checkpoint(t); got != 501 {
		t.Fatalf("checkpoint %d", got)
	}
}

func TestResumesFromCheckpoint(t *testing.T) {
	h := newHarness(t)
	h.seed(t, 77, t0.Add(-time.Minute))
	h.src.pointers = []result{ptr(9999)}
	h.src.on(77, ok(1, "a", nil))
	_ = h.run(t)
	if h.src.requested[0] != 77 || h.src.pointerN != 0 {
		t.Fatalf("requested %v pointer reads %d", h.src.requested, h.src.pointerN)
	}
}

func TestAdvancesExactlyOnce(t *testing.T) {
	h := newHarness(t)
	h.seed(t, 10, t0)
	h.src.on(10, ok(1, "a", nil))
	h.src.on(11, ok(2, "b", nil))
	h.src.on(12, ok(3, "c", nil))
	_ = h.run(t)
	if !slices.Equal(h.src.requested, []int64{10, 11, 12, 13}) {
		t.Fatalf("requested %v", h.src.requested)
	}
	if got := h.checkpoint(t); got != 13 {
		t.Fatalf("checkpoint %d", got)
	}
	if len(h.kills) != 3 {
		t.Fatalf("kills %d", len(h.kills))
	}
}

func Test404WaitsAtLeast6sSameSeq(t *testing.T) {
	h := newHarness(t)
	h.seed(t, 10, t0)
	h.src.on(10, notFound(), ok(1, "a", nil))
	_ = h.run(t)
	if !slices.Equal(h.src.requested[:2], []int64{10, 10}) {
		t.Fatalf("requested %v", h.src.requested)
	}
	if len(h.clk.sleeps) == 0 || h.clk.sleeps[0] != 6*time.Second {
		t.Fatalf("sleeps %v", h.clk.sleeps)
	}
}

func TestRepeated404Backoff(t *testing.T) {
	h := newHarness(t)
	h.seed(t, 10, t0)
	var rs []result
	for i := 0; i < 8; i++ {
		rs = append(rs, notFound())
	}
	h.src.on(10, append(rs, ok(1, "a", nil))...)
	_ = h.run(t)
	want := []time.Duration{6, 6, 12, 24, 48, 60, 60, 60}
	for i := range want {
		want[i] *= time.Second
	}
	if !slices.Equal(h.clk.sleeps[:8], want) {
		t.Fatalf("sleeps %v", h.clk.sleeps)
	}
	for _, d := range h.clk.sleeps {
		if d < 6*time.Second {
			t.Fatalf("sleep below 6s: %v", d)
		}
	}
}

func TestGapRecordedAfter24h(t *testing.T) {
	h := newHarness(t)
	last := t0.Add(-30 * time.Hour) // 2026-03-09 06:00 UTC; now is 03-10 12:00
	h.seed(t, 10, last)
	h.src.pointers = []result{ptr(900)}
	var rs []result
	for i := 0; i < 5; i++ {
		rs = append(rs, notFound())
	}
	h.src.on(10, rs...)
	h.src.on(900, ok(1, "a", nil))
	_ = h.run(t)

	gaps, err := h.st.OpenGaps(context.Background())
	if err != nil || len(gaps) != 1 {
		t.Fatalf("gaps %v %v", gaps, err)
	}
	if !gaps[0].Start.Equal(last) || gaps[0].End.Before(t0) {
		t.Fatalf("gap %+v", gaps[0])
	}
	var days []string
	rows, err := h.st.Pool().Query(context.Background(), `SELECT to_char(day,'YYYY-MM-DD') FROM backfill_days WHERE status='pending' ORDER BY day`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		_ = rows.Scan(&d)
		days = append(days, d)
	}
	if !slices.Equal(days, []string{"2026-03-09", "2026-03-10"}) {
		t.Fatalf("days %v", days)
	}
	if !slices.Contains(h.src.requested, 900) {
		t.Fatalf("did not continue from fresh pointer: %v", h.src.requested)
	}
}

func TestNoGapWhenRecent(t *testing.T) {
	h := newHarness(t)
	h.seed(t, 10, t0.Add(-time.Hour))
	h.src.pointers = []result{ptr(9)}
	var rs []result
	for i := 0; i < 6; i++ {
		rs = append(rs, notFound())
	}
	h.src.on(10, append(rs, ok(1, "a", nil))...)
	_ = h.run(t)
	if gaps, _ := h.st.OpenGaps(context.Background()); len(gaps) != 0 {
		t.Fatalf("unexpected gaps %v", gaps)
	}
}

func TestSequenceUpdatedRefreshes(t *testing.T) {
	h := newHarness(t)
	h.seed(t, 20, t0)
	h.src.on(21, ok(2, "b", i64(20)))
	for s := int64(22); s <= 24; s++ {
		h.src.on(s, ok(s, "x", nil))
	}
	// the refresh (second request of seq 20) returns a changed hash
	h.src.on(20, ok(1, "a", nil), ok(1, "a2", nil))
	_ = h.run(t)
	var refreshed bool
	for _, k := range h.kills {
		if k.ID == 1 && k.Hash == "a2" {
			refreshed = true
		}
	}
	if !refreshed {
		t.Fatalf("refresh not applied; requested %v", h.src.requested)
	}
	if h.checkpoint(t) != 25 {
		t.Fatalf("refresh moved checkpoint: %d", h.checkpoint(t))
	}
	// refresh happens after 5 forward items, not before
	if !slices.Equal(h.src.requested[:6], []int64{20, 21, 22, 23, 24, 20}) {
		t.Fatalf("requested %v", h.src.requested)
	}
}

func TestRefresh404Dropped(t *testing.T) {
	h := newHarness(t)
	h.seed(t, 20, t0)
	h.src.on(20, ok(1, "a", i64(5)))
	for s := int64(21); s <= 24; s++ {
		h.src.on(s, ok(s, "x", nil))
	}
	h.src.on(5, notFound())
	_ = h.run(t)
	if h.checkpoint(t) != 25 || !slices.Contains(h.src.requested, 5) {
		t.Fatalf("requested %v", h.src.requested)
	}
	if len(h.live.refreshQ) != 0 {
		t.Fatal("refresh queue not drained")
	}
}

func TestBannedStops(t *testing.T) {
	h := newHarness(t)
	h.seed(t, 10, t0)
	h.src.on(10, result{err: zkill.ErrBanned})
	err := h.run(t)
	if !errors.Is(err, zkill.ErrBanned) {
		t.Fatalf("err = %v", err)
	}
	st, err := h.st.IngestStatus(context.Background())
	if err != nil || !st.Banned || st.BanReason == "" {
		t.Fatalf("status %+v %v", st, err)
	}
}

func TestOnKillOnlyWhenChanged(t *testing.T) {
	h := newHarness(t)
	h.seed(t, 30, t0)
	h.src.on(30, ok(1, "a", nil))
	h.src.on(31, ok(1, "a", nil)) // identical re-delivery
	h.src.on(32, ok(1, "b", nil)) // changed
	_ = h.run(t)
	if len(h.kills) != 2 || h.kills[1].Hash != "b" {
		t.Fatalf("kills %+v", h.kills)
	}
	if h.checkpoint(t) != 33 {
		t.Fatalf("checkpoint %d", h.checkpoint(t))
	}
}

func TestBadItemNeverAdvances(t *testing.T) {
	h := newHarness(t)
	h.seed(t, 10, t0)
	h.src.on(10, result{env: zkill.Envelope{}}, result{err: errors.New("boom")}, ok(1, "a", nil))
	_ = h.run(t)
	if !slices.Equal(h.src.requested[:3], []int64{10, 10, 10}) {
		t.Fatalf("requested %v", h.src.requested)
	}
	if !slices.Equal(h.clk.sleeps[:2], []time.Duration{6 * time.Second, 12 * time.Second}) {
		t.Fatalf("sleeps %v", h.clk.sleeps)
	}
	st, _ := h.st.IngestStatus(context.Background())
	if st.LastError != "" {
		t.Fatalf("error not cleared on success: %q", st.LastError)
	}
}

func TestRetryAfterSleepsThenRetries(t *testing.T) {
	h := newHarness(t)
	h.seed(t, 10, t0)
	h.src.on(10, result{err: &zkill.RetryAfterError{Wait: 37 * time.Second}}, ok(1, "a", nil))
	_ = h.run(t)
	if h.clk.sleeps[0] != 37*time.Second || !slices.Equal(h.src.requested[:2], []int64{10, 10}) {
		t.Fatalf("sleeps %v requested %v", h.clk.sleeps, h.src.requested)
	}
}

func TestPointerTooSoonWaits(t *testing.T) {
	h := newHarness(t)
	h.src.pointers = []result{{err: zkill.ErrPointerTooSoon}, ptr(40)}
	h.src.on(40, ok(1, "a", nil))
	_ = h.run(t)
	if h.clk.sleeps[0] != pointerRetry || h.src.requested[0] != 40 {
		t.Fatalf("sleeps %v requested %v", h.clk.sleeps, h.src.requested)
	}
}

func (h *harness) pendingDays(t *testing.T) []string {
	t.Helper()
	rows, err := h.st.Pool().Query(context.Background(), `SELECT to_char(day,'YYYY-MM-DD') FROM backfill_days ORDER BY day`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var days []string
	for rows.Next() {
		var d string
		_ = rows.Scan(&d)
		days = append(days, d)
	}
	return days
}

func manyNotFound(n int) []result {
	rs := make([]result, n)
	for i := range rs {
		rs[i] = notFound()
	}
	return rs
}

func refreshScenario(h *harness, refreshRes ...result) {
	h.seed(h.t, 20, t0)
	h.src.on(20, ok(1, "a", i64(5)))
	for s := int64(21); s <= 24; s++ {
		h.src.on(s, ok(s, "x", nil))
	}
	h.src.on(5, refreshRes...)
}

func TestRefresh404SleepsBeforeNextRequest(t *testing.T) {
	h := newHarness(t)
	refreshScenario(h, notFound())
	_ = h.run(t)
	if !slices.Contains(h.src.requested, 5) {
		t.Fatalf("refresh never requested: %v", h.src.requested)
	}
	if !slices.Equal(h.clk.sleeps, []time.Duration{minWait}) {
		t.Fatalf("sleeps %v, want one 6s sleep after the refresh 404", h.clk.sleeps)
	}
}

func TestRefreshKeptOnTransientError(t *testing.T) {
	h := newHarness(t)
	refreshScenario(h, result{err: errors.New("boom")}, ok(5, "r", nil))
	_ = h.run(t)
	var got bool
	for _, k := range h.kills {
		if k.ID == 5 && k.Hash == "r" {
			got = true
		}
	}
	if !got || len(h.src.requested) < 2 || h.clk.sleeps[0] != minWait {
		t.Fatalf("refresh not retried: kills %d requested %v sleeps %v", len(h.kills), h.src.requested, h.clk.sleeps)
	}
}

func TestRefreshDroppedAfterAttemptCap(t *testing.T) {
	h := newHarness(t)
	refreshScenario(h, result{err: errors.New("boom")})
	_ = h.run(t)
	n := 0
	for _, s := range h.src.requested {
		if s == 5 {
			n++
		}
	}
	if n != maxRefreshAttempts || len(h.live.refreshQ) != 0 {
		t.Fatalf("attempts %d queue %v", n, h.live.refreshQ)
	}
	if st, _ := h.st.IngestStatus(context.Background()); st.LastError == "" {
		t.Fatal("dropped refresh not recorded as an error")
	}
}

func TestGapRecoveryIsNotRepeatedAfterRestart(t *testing.T) {
	h := newHarness(t)
	h.seed(t, 10, t0.Add(-30*time.Hour))
	h.src.pointers = []result{ptr(900)}
	h.src.on(10, manyNotFound(5)...)
	h.src.on(900, notFound())
	// Crash right after recovery: stop at the first 404 slept after the jump.
	h.clk.onSleep = func(n int) {
		if n == 6 {
			h.cancel()
		}
	}
	_ = h.run(t)
	if len(h.pendingDays(t)) != 2 {
		t.Fatalf("days %v", h.pendingDays(t))
	}
	if _, err := h.st.Pool().Exec(context.Background(), `UPDATE backfill_days SET status='done'`); err != nil {
		t.Fatal(err)
	}

	// Restart: new ingester and source, same store, many 404s at the fresh pointer.
	src := newSource()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src.onMissing = cancel
	src.pointers = []result{ptr(5000)}
	src.on(900, append(manyNotFound(8), ok(2, "b", nil))...)
	live := NewLive(src, h.st, nil, h.clk.clock())
	_ = live.Run(ctx)
	gaps, _ := h.st.OpenGaps(context.Background())
	if len(gaps) != 1 {
		t.Fatalf("gaps %+v", gaps)
	}
	var pending int
	_ = h.st.Pool().QueryRow(context.Background(), `SELECT count(*) FROM backfill_days WHERE status='pending'`).Scan(&pending)
	if pending != 0 || src.pointerN != 0 {
		t.Fatalf("recovery repeated: pending=%d pointer reads=%d", pending, src.pointerN)
	}
}

// skipCaughtUp drops caught-up stamps: a test with thousands of 404s would
// otherwise spend its time writing them.
type skipCaughtUp struct{ *store.Store }

func (skipCaughtUp) MarkCaughtUp(context.Context, time.Time) error { return nil }

func TestLaterOutageRecordsNewGap(t *testing.T) {
	h := newHarness(t)
	h.live = NewLive(h.src, skipCaughtUp{h.st}, func(k killmail.Killmail) { h.kills = append(h.kills, k) }, h.clk.clock())
	h.seed(t, 10, t0.Add(-30*time.Hour))
	h.src.pointers = []result{ptr(900), ptr(2000)}
	h.src.on(10, manyNotFound(5)...)
	h.src.on(900, ok(1, "a", nil))
	h.src.on(901, append(manyNotFound(1600), ok(2, "b", nil))...)
	h.src.on(2000, ok(3, "c", nil))
	_ = h.run(t)
	gaps, _ := h.st.OpenGaps(context.Background())
	if len(gaps) != 2 || !slices.Contains(h.src.requested, 2000) {
		t.Fatalf("gaps %+v requested tail %v", gaps, h.src.requested[max(0, len(h.src.requested)-3):])
	}
}

func TestGapCoversDaysCrossedWhileWaitingForPointer(t *testing.T) {
	h := newHarness(t)
	// 5 404s sleep 96s; the pointer wait is 30s: 23:58:04 -> 23:59:40 -> 00:00:10.
	h.clk.t = time.Date(2026, 3, 10, 23, 58, 4, 0, time.UTC)
	h.seed(t, 10, time.Date(2026, 3, 8, 12, 0, 0, 0, time.UTC))
	h.src.pointers = []result{{err: zkill.ErrPointerTooSoon}, ptr(900)}
	h.src.on(10, manyNotFound(5)...)
	h.src.on(900, ok(1, "a", nil))
	_ = h.run(t)
	days := h.pendingDays(t)
	if !slices.Contains(days, "2026-03-11") {
		t.Fatalf("days %v", days)
	}
}

// caughtUpAt reads the stored caught_up_at (nil when never stamped).
func (h *harness) caughtUpAt(t *testing.T) *time.Time {
	t.Helper()
	var at *time.Time
	err := h.st.Pool().QueryRow(context.Background(), `SELECT caught_up_at FROM ingest_state WHERE id = 1`).Scan(&at)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func TestLiveMarksCaughtUpAtHeadOfFeed(t *testing.T) {
	h := newHarness(t)
	h.seed(t, 10, t0)
	h.src.on(10, ok(1, "a", nil))
	h.src.on(11, notFound())
	h.clk.onSleep = func(n int) {
		if n == 1 {
			// Still catching up must not count: nothing is stamped before the 404.
			h.cancel()
		}
	}
	_ = h.run(t)
	if at := h.caughtUpAt(t); at == nil || !at.Equal(t0) {
		t.Fatalf("caught_up_at = %v, want %v", at, t0)
	}
}

func TestLiveCaughtUpStampsAreThrottled(t *testing.T) {
	// 404s at +0s, 6, 12, 24, 48, 96, 156, 216: stamps at +0s and +216s only.
	for _, tc := range []struct {
		sleeps int
		want   time.Duration
	}{{7, 0}, {8, 216 * time.Second}} {
		h := newHarness(t)
		h.seed(t, 10, t0)
		h.src.on(10, notFound())
		h.clk.onSleep = func(n int) {
			if n == tc.sleeps {
				h.cancel()
			}
		}
		_ = h.run(t)
		if at, want := h.caughtUpAt(t), t0.Add(tc.want); at == nil || !at.Equal(want) {
			t.Fatalf("after %d 404s caught_up_at = %v, want %v", tc.sleeps, at, want)
		}
	}
}

func TestLiveNotCaughtUpWhileCatchingUp(t *testing.T) {
	h := newHarness(t)
	h.seed(t, 10, t0)
	h.src.on(10, ok(1, "a", nil))
	h.src.on(11, ok(2, "b", nil))
	_ = h.run(t)
	if at := h.caughtUpAt(t); at != nil {
		t.Fatalf("caught_up_at = %v while catching up", at)
	}
}

func TestLiveNotCaughtUpWhenCheckpointExpired(t *testing.T) {
	h := newHarness(t)
	h.seed(t, 10, t0.Add(-25*time.Hour)) // older than the feed keeps files
	h.src.on(10, notFound())
	h.clk.onSleep = func(n int) {
		if n == 1 {
			h.cancel()
		}
	}
	_ = h.run(t)
	if at := h.caughtUpAt(t); at != nil {
		t.Fatalf("caught_up_at = %v for a 404 on an expired sequence", at)
	}
}

// captureSlog collects the log until the test ends.
func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

const aheadWarning = "the feed has gone on without the next sequence"

// A 404 long after the last kill is only the head of the feed when the
// sequence pointer, which names a file that exists, is not past it.
func TestLiveCaughtUpNeedsPointerWhenQuiet(t *testing.T) {
	const s = time.Second
	tooSoon := result{err: zkill.ErrPointerTooSoon}
	at := func(d time.Duration) *time.Time { v := t0.Add(d); return &v }
	for _, tc := range []struct {
		name     string
		quiet    time.Duration // since the last success
		pointers []result
		want     *time.Time // the stamp after three sleeps
		sleeps   []time.Duration
		reads    int // pointer reads
		warnings int
		banned   bool
	}{
		{"15 minutes", 15 * time.Minute, nil, at(0), []time.Duration{6 * s, 6 * s, 12 * s}, 0, 0, false},
		{"pointer on the last file read", time.Hour, []result{ptr(9)}, at(0), []time.Duration{6 * s, 6 * s, 12 * s}, 1, 0, false},
		{"pointer behind, as it often is", time.Hour, []result{ptr(2)}, at(0), []time.Duration{6 * s, 6 * s, 12 * s}, 1, 0, false},
		{"pointer on the missing file", time.Hour, []result{ptr(10)}, nil, []time.Duration{6 * s, 6 * s, 12 * s}, 1, 1, false},
		{"pointer ahead", time.Hour, []result{ptr(40)}, nil, []time.Duration{6 * s, 6 * s, 12 * s}, 1, 1, false},
		{"pointer too soon", time.Hour, []result{tooSoon}, nil, []time.Duration{6 * s, 6 * s, 12 * s}, 3, 0, false},
		{"pointer too soon, then level", time.Hour, []result{tooSoon, ptr(9)}, at(6 * s), []time.Duration{6 * s, 6 * s, 12 * s}, 2, 0, false},
		{"pointer ahead, then an older one", time.Hour, []result{ptr(40), ptr(9)}, nil, []time.Duration{6 * s, 6 * s, 12 * s}, 1, 1, false},
		{"pointer fails, then level", time.Hour, []result{{err: errors.New("boom")}, ptr(9)}, at(12 * s), []time.Duration{6 * s, 6 * s, 6 * s}, 2, 0, false},
		{"pointer rate limited, then level", time.Hour, []result{{err: &zkill.RetryAfterError{Wait: 37 * s}}, ptr(9)}, at(43 * s), []time.Duration{37 * s, 6 * s, 6 * s}, 2, 0, false},
		{"banned", time.Hour, []result{{err: zkill.ErrBanned}}, nil, nil, 1, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logged := captureSlog(t)
			h := newHarness(t)
			h.seed(t, 10, t0.Add(-tc.quiet))
			h.src.pointers = tc.pointers
			h.src.on(10, notFound())
			h.clk.onSleep = func(n int) {
				if n == 3 {
					h.cancel()
				}
			}
			if err := h.run(t); errors.Is(err, zkill.ErrBanned) != tc.banned {
				t.Fatalf("Run = %v", err)
			}
			got := h.caughtUpAt(t)
			if (got == nil) != (tc.want == nil) || got != nil && !got.Equal(*tc.want) {
				t.Errorf("caught_up_at = %v, want %v", got, tc.want)
			}
			if !slices.Equal(h.clk.sleeps, tc.sleeps) {
				t.Errorf("sleeps = %v, want %v", h.clk.sleeps, tc.sleeps)
			}
			if h.src.pointerN != tc.reads {
				t.Errorf("pointer reads = %d, want %d", h.src.pointerN, tc.reads)
			}
			if n := strings.Count(logged.String(), aheadWarning); n != tc.warnings {
				t.Errorf("warnings = %d, want %d: %s", n, tc.warnings, logged)
			}
			if h.checkpoint(t) != 10 {
				t.Errorf("checkpoint moved to %d", h.checkpoint(t))
			}
		})
	}
}

// Once a file is known to be missing, only reading on makes the feed live again.
func TestLivePointerAheadUntilProgress(t *testing.T) {
	h := newHarness(t)
	st := &stampLog{Store: h.st}
	h.src.pointers = []result{ptr(40), ptr(9)}
	h.live = NewLive(h.src, st, nil, h.clk.clock())
	h.seed(t, 10, t0.Add(-time.Hour))
	h.src.on(10, append(manyNotFound(20), ok(1, "a", nil))...)
	h.src.on(11, notFound())
	var read time.Time // when 10 came at last
	h.clk.onSleep = func(int) {
		if read.IsZero() && len(st.stamps) > 0 {
			read = h.clk.now()
			h.cancel()
		}
	}
	_ = h.run(t)
	if len(st.stamps) != 1 || h.checkpoint(t) != 11 {
		t.Fatalf("stamps = %v at checkpoint %d, want one, after reading 10", st.stamps, h.checkpoint(t))
	}
}

// Each time the feed goes on without us is worth a new warning.
func TestLivePointerAheadWarnsOncePerEpisode(t *testing.T) {
	logged := captureSlog(t)
	h := newHarness(t)
	h.seed(t, 10, t0.Add(-time.Hour))
	h.src.pointers = []result{ptr(40)}
	h.src.on(10, append(manyNotFound(4), ok(1, "a", nil))...)
	h.src.on(11, append(manyNotFound(25), ok(2, "b", nil))...) // well over 15 minutes
	_ = h.run(t)
	if n := strings.Count(logged.String(), aheadWarning); n != 2 {
		t.Errorf("warnings = %d, want 2: %s", n, logged)
	}
}

// limitedPointer refuses a pointer read within 5 minutes, as the client does.
type limitedPointer struct {
	*fakeSource
	now  func() time.Time
	last time.Time
}

func (p *limitedPointer) SequencePointer(ctx context.Context) (int64, error) {
	if now := p.now(); p.last.IsZero() || now.Sub(p.last) >= 5*time.Minute {
		p.last = now
		return p.fakeSource.SequencePointer(ctx)
	}
	return 0, zkill.ErrPointerTooSoon
}

type stampLog struct {
	*store.Store
	stamps []time.Time
}

func (s *stampLog) MarkCaughtUp(_ context.Context, at time.Time) error {
	s.stamps = append(s.stamps, at)
	return nil
}

// A quiet feed stays caught up for as long as the pointer agrees, however
// seldom the pointer may be read.
func TestLiveQuietFeedStaysCaughtUp(t *testing.T) {
	h := newHarness(t)
	st := &stampLog{Store: h.st}
	h.src.pointers = []result{ptr(9)}
	h.live = NewLive(&limitedPointer{fakeSource: h.src, now: h.clk.now}, st, nil, h.clk.clock())
	h.seed(t, 10, t0)
	h.src.on(10, manyNotFound(120)...) // about two hours
	h.clk.onSleep = func(n int) {
		if n == 120 {
			h.cancel()
		}
	}
	_ = h.run(t)
	if len(st.stamps) == 0 || h.clk.now().Sub(st.stamps[len(st.stamps)-1]) > 6*time.Minute {
		t.Fatalf("stamps = %v, now %v", st.stamps, h.clk.now())
	}
	for i := 1; i < len(st.stamps); i++ {
		if gap := st.stamps[i].Sub(st.stamps[i-1]); gap > 6*time.Minute {
			t.Errorf("no stamp for %v before %v", gap, st.stamps[i])
		}
	}
}

func TestLiveErrorTruncatedOnRuneBoundary(t *testing.T) {
	h := newHarness(t)
	h.seed(t, 10, t0)
	// "request (sequence 10): " is 23 bytes; the 2-byte rune then spans bytes 299-300.
	h.src.on(10, result{err: errors.New(strings.Repeat("a", 276) + "é" + strings.Repeat("b", 50))})
	h.clk.onSleep = func(n int) {
		if n == 1 {
			h.cancel()
		}
	}
	_ = h.run(t)
	st, err := h.st.IngestStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(st.LastError) || !strings.HasSuffix(st.LastError, "a") || len(st.LastError) != 299 {
		t.Fatalf("last error %q (%d bytes)", st.LastError, len(st.LastError))
	}
}
