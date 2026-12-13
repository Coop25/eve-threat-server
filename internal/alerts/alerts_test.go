package alerts

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

type recorder struct{ texts []string }

func (r *recorder) Notify(_ context.Context, text string) error {
	r.texts = append(r.texts, text)
	return nil
}

// rig is a watcher whose state and clock the test sets.
type rig struct {
	w     *Watcher
	n     *recorder
	state State
	err   error
	now   time.Time
	sent  []string
}

func newRig(adminURL string) *rig {
	r := &rig{n: &recorder{}, now: t0}
	r.state = State{LiveOn: true, HasCheckpoint: true, LastSuccess: t0}
	r.w = NewWatcher(func(context.Context) (State, error) { return r.state, r.err }, r.n, Options{
		Stall: 15 * time.Minute, AdminURL: adminURL,
		Now:    func() time.Time { return r.now },
		OnSent: func(c string) { r.sent = append(r.sent, c) },
	})
	return r
}

func (r *rig) check(t *testing.T) {
	t.Helper()
	_ = r.w.Check(context.Background())
}

func TestQuietWhenHealthy(t *testing.T) {
	r := newRig("")
	r.check(t)
	r.check(t)
	if len(r.n.texts) != 0 {
		t.Fatalf("sent %q", r.n.texts)
	}
}

func TestBannedTransitions(t *testing.T) {
	r := newRig("")
	r.check(t)
	r.state.Banned, r.state.BanReason = true, "HTTP 403 from r2z2: nope"
	r.check(t)
	r.check(t)
	r.state.Banned = false
	r.check(t)
	if len(r.n.texts) != 2 {
		t.Fatalf("sent %q", r.n.texts)
	}
	if !strings.Contains(r.n.texts[0], "HTTP 403 from r2z2: nope") || !strings.Contains(r.n.texts[0], "stopped") {
		t.Errorf("ban text %q", r.n.texts[0])
	}
	if !strings.Contains(r.n.texts[1], "running again") {
		t.Errorf("recovery text %q", r.n.texts[1])
	}
	if strings.Join(r.sent, ",") != "banned,banned" {
		t.Errorf("OnSent %v", r.sent)
	}
}

func TestStallAfterThreshold(t *testing.T) {
	r := newRig("")
	r.now = t0.Add(14 * time.Minute)
	r.check(t)
	if len(r.n.texts) != 0 {
		t.Fatalf("early: %q", r.n.texts)
	}
	r.now = t0.Add(16*time.Minute + 20*time.Second)
	r.check(t)
	r.check(t)
	if len(r.n.texts) != 1 || !strings.Contains(r.n.texts[0], "no success for 16m") {
		t.Fatalf("stall: %q", r.n.texts)
	}
	r.state.LastSuccess = r.now
	r.check(t)
	if len(r.n.texts) != 2 || !strings.Contains(r.n.texts[1], "current again") {
		t.Fatalf("recovery: %q", r.n.texts)
	}
}

func TestStallNeedsCheckpointAndLiveOn(t *testing.T) {
	for _, s := range []State{
		{LiveOn: false, HasCheckpoint: true, LastSuccess: t0},
		{LiveOn: true, HasCheckpoint: false},
	} {
		r := newRig("")
		r.state = s
		r.now = t0.Add(time.Hour)
		r.check(t)
		if len(r.n.texts) != 0 {
			t.Errorf("%+v sent %q", s, r.n.texts)
		}
	}
}

func TestBannedSuppressesStall(t *testing.T) {
	r := newRig("")
	r.state.Banned = true
	r.now = t0.Add(time.Hour)
	r.check(t)
	if len(r.n.texts) != 1 || !strings.Contains(r.n.texts[0], "403") {
		t.Fatalf("sent %q", r.n.texts)
	}
}

func TestGapEachOnceThenAllClear(t *testing.T) {
	r := newRig("")
	g1 := Gap{ID: 1, Start: t0.Add(-3 * time.Hour), End: t0.Add(-2 * time.Hour)}
	g2 := Gap{ID: 2, Start: t0.Add(-time.Hour), End: t0}
	r.state.Gaps = []Gap{g1}
	r.check(t)
	r.check(t)
	r.state.Gaps = []Gap{g1, g2}
	r.check(t)
	r.state.Gaps = nil
	r.check(t)
	r.check(t)
	if len(r.n.texts) != 3 {
		t.Fatalf("sent %q", r.n.texts)
	}
	if !strings.Contains(r.n.texts[0], "2026-12-13 09:00 to 2026-12-13 10:00 UTC") {
		t.Errorf("gap 1 text %q", r.n.texts[0])
	}
	if !strings.Contains(r.n.texts[1], "11:00 to 2026-12-13 12:00") {
		t.Errorf("gap 2 text %q", r.n.texts[1])
	}
	if !strings.Contains(r.n.texts[2], "All ingest gaps are backfilled") {
		t.Errorf("clear text %q", r.n.texts[2])
	}
}

func TestSourceErrorSendsNothing(t *testing.T) {
	r := newRig("")
	r.state.Banned = true
	r.check(t)
	r.err = errors.New("db down")
	r.check(t)
	r.err = nil
	r.check(t)
	if len(r.n.texts) != 1 {
		t.Fatalf("bad then error then bad: %q", r.n.texts)
	}
	r.state.Banned = false
	r.err = errors.New("db down")
	r.check(t)
	if len(r.n.texts) != 1 {
		t.Fatalf("error must not read as recovery: %q", r.n.texts)
	}
}

type failing struct{ calls int }

func (f *failing) Notify(context.Context, string) error { f.calls++; return errors.New("nope") }

func TestNotifyErrorIsNotResent(t *testing.T) {
	f := &failing{}
	st := State{Banned: true}
	w := NewWatcher(func(context.Context) (State, error) { return st, nil }, f, Options{Stall: time.Minute, Now: func() time.Time { return t0 }})
	_ = w.Check(context.Background())
	_ = w.Check(context.Background())
	if f.calls != 1 {
		t.Fatalf("notify calls %d", f.calls)
	}
}

func TestAdminURLAppended(t *testing.T) {
	r := newRig("https://threat.example.com/admin")
	r.state.Banned = true
	r.check(t)
	if len(r.n.texts) != 1 || !strings.HasSuffix(r.n.texts[0], "\nhttps://threat.example.com/admin") {
		t.Fatalf("sent %q", r.n.texts)
	}
}

// Review fix: a ban that starts while the feed is stalled must not send a
// false "current again".
func TestBanAfterStallSendsNoFalseRecovery(t *testing.T) {
	r := newRig("")
	r.now = t0.Add(20 * time.Minute)
	r.check(t)
	r.state.Banned = true
	r.check(t)
	for _, s := range r.n.texts {
		if strings.Contains(s, "current again") {
			t.Fatalf("false recovery: %q", r.n.texts)
		}
	}
	if len(r.n.texts) != 2 {
		t.Fatalf("want stall then ban: %q", r.n.texts)
	}
}

// Review fix: silence before this process started is downtime, not a stall.
func TestNoStallRightAfterStart(t *testing.T) {
	r := newRig("")
	r.state.LastSuccess = t0.Add(-2 * time.Hour) // the server was down
	r.check(t)
	if len(r.n.texts) != 0 {
		t.Fatalf("stall right after start: %q", r.n.texts)
	}
	r.now = t0.Add(16 * time.Minute)
	r.check(t)
	if len(r.n.texts) != 1 || !strings.Contains(r.n.texts[0], "no success for 16m") {
		t.Fatalf("stall measured from start: %q", r.n.texts)
	}
}

// Gaps found in one check (many open gaps after a restart) go out as one
// message, listing at most five.
func TestNewGapsInOneCheckAreOneMessage(t *testing.T) {
	r := newRig("")
	for i := range 7 {
		start := t0.Add(time.Duration(-2*(7-i)) * time.Hour)
		r.state.Gaps = append(r.state.Gaps, Gap{ID: int64(i + 1), Start: start, End: start.Add(time.Hour)})
	}
	r.check(t)
	if len(r.n.texts) != 1 {
		t.Fatalf("sent %d messages: %q", len(r.n.texts), r.n.texts)
	}
	text := r.n.texts[0]
	if !strings.HasPrefix(text, "7 ingest gaps recorded: 2026-12-12 22:00 to 2026-12-12 23:00, ") ||
		!strings.Contains(text, "and 2 more") || strings.Count(text, " to ") != 5 {
		t.Fatalf("text %q", text)
	}
	if len(r.sent) != 1 || r.sent[0] != "gap" {
		t.Fatalf("OnSent %v", r.sent)
	}
}
