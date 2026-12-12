package zkill

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (f *fakeClock) Now() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.t }
func (f *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	f.t = f.t.Add(d)
	f.mu.Unlock()
	return nil
}

func newTest(t *testing.T, h http.HandlerFunc) (*Client, *fakeClock, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	fc := &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	c := NewClient(Options{
		BaseR2Z2: srv.URL, BaseAPI: srv.URL, UserAgent: "test-agent/1",
		R2Z2RPS: 4, APIInterval: 2 * time.Second,
		Now: fc.Now, Sleep: fc.Sleep,
	})
	return c, fc, srv
}

func TestUserAgentSent(t *testing.T) {
	var ua string
	c, _, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		w.Write([]byte(`{"sequence": 42}`))
	})
	n, err := c.SequencePointer(context.Background())
	if err != nil || n != 42 {
		t.Fatalf("got %d %v", n, err)
	}
	if ua != "test-agent/1" {
		t.Fatalf("ua = %q", ua)
	}
}

func TestSequencePointerBareNumber(t *testing.T) {
	c, _, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("77\n")) })
	n, err := c.SequencePointer(context.Background())
	if err != nil || n != 77 {
		t.Fatalf("got %d %v", n, err)
	}
}

func TestLimiterSpacing(t *testing.T) {
	c, fc, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) })
	start := fc.Now()
	for i := 0; i < 5; i++ {
		if _, err := c.DayTotals(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if el := fc.Now().Sub(start); el < time.Second {
		t.Fatalf("elapsed %v < 1s", el)
	}
}

func TestSequence404IsErrNotFound(t *testing.T) {
	c, _, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	if _, err := c.Sequence(context.Background(), 5); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestSequenceDecodes(t *testing.T) {
	var path string
	c, _, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		w.Write([]byte(`{"killmail_id":9,"hash":"h","esi":{"a":1},"zkb":{"b":2},"sequence_id":5,"sequence_updated":6}`))
	})
	e, err := c.Sequence(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	if path != "/ephemeral/5.json" || e.KillmailID != 9 || e.Hash != "h" || e.SequenceID != 5 || e.SequenceUpdated == nil || *e.SequenceUpdated != 6 || string(e.ESI) != `{"a":1}` {
		t.Fatalf("path %q env %+v", path, e)
	}
}

func TestRetryAfterParsed(t *testing.T) {
	hdr := "7"
	c, _, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		if hdr != "" {
			w.Header().Set("Retry-After", hdr)
		}
		w.WriteHeader(429)
	})
	_, err := c.Sequence(context.Background(), 1)
	var ra *RetryAfterError
	if !errors.As(err, &ra) || ra.Wait != 7*time.Second {
		t.Fatalf("err = %v", err)
	}
	hdr = "garbage"
	_, err = c.Sequence(context.Background(), 1)
	if !errors.As(err, &ra) || ra.Wait != 10*time.Second {
		t.Fatalf("default: err = %v", err)
	}
}

func Test403BansClient(t *testing.T) {
	calls := 0
	c, _, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(403)
		w.Write([]byte("go away"))
	})
	if _, err := c.Sequence(context.Background(), 1); !errors.Is(err, ErrBanned) {
		t.Fatalf("err = %v", err)
	}
	if b, reason := c.Banned(); !b || reason == "" {
		t.Fatalf("banned=%v reason=%q", b, reason)
	}
	if _, err := c.Sequence(context.Background(), 2); !errors.Is(err, ErrBanned) {
		t.Fatal(err)
	}
	if _, err := c.CharacterMonth(context.Background(), 1, 2026, 1, 1); !errors.Is(err, ErrBanned) {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

func TestOtherStatusPlainError(t *testing.T) {
	c, _, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) })
	_, err := c.Sequence(context.Background(), 1)
	if err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrBanned) || !strings.Contains(err.Error(), "500") {
		t.Fatalf("err = %v", err)
	}
}

func TestPointerAtMostEvery5Min(t *testing.T) {
	calls := 0
	c, fc, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Write([]byte(`{"sequence":1}`))
	})
	ctx := context.Background()
	if _, err := c.SequencePointer(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SequencePointer(ctx); !errors.Is(err, ErrPointerTooSoon) {
		t.Fatalf("err = %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d", calls)
	}
	fc.Sleep(ctx, 5*time.Minute)
	if _, err := c.SequencePointer(ctx); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d", calls)
	}
}

func TestRawDayStreams(t *testing.T) {
	var path string
	c, _, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		w.Write([]byte(`{"30":{"a":1},"10":{"a":[1,2]},"20":{"a":"x"}}`))
	})
	var ids []int64
	var bodies []string
	err := c.RawDay(context.Background(), time.Date(2026, 3, 4, 15, 0, 0, 0, time.UTC), func(id int64, esi json.RawMessage) error {
		ids = append(ids, id)
		bodies = append(bodies, string(esi))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if path != "/history/raw/20260304.json" {
		t.Fatalf("path %q", path)
	}
	if len(ids) != 3 || ids[0] != 30 || ids[1] != 10 || ids[2] != 20 || bodies[1] != `{"a":[1,2]}` {
		t.Fatalf("ids %v bodies %v", ids, bodies)
	}
}

func TestRawDayCallbackErrorStops(t *testing.T) {
	c, _, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"1":{},"2":{}}`)) })
	boom := errors.New("boom")
	n := 0
	err := c.RawDay(context.Background(), time.Now(), func(int64, json.RawMessage) error { n++; return boom })
	if !errors.Is(err, boom) || n != 1 {
		t.Fatalf("err %v n %d", err, n)
	}
}

func TestRawDay404(t *testing.T) {
	c, _, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	if err := c.RawDay(context.Background(), time.Now(), nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestDayTotals(t *testing.T) {
	c, _, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/history/totals.json" {
			t.Errorf("path %s", r.URL.Path)
		}
		w.Write([]byte(`{"20260304":123,"20260305":4}`))
	})
	m, err := c.DayTotals(context.Background())
	if err != nil || m["20260304"] != 123 || len(m) != 2 {
		t.Fatalf("%v %v", m, err)
	}
}

func TestCharacterMonth(t *testing.T) {
	var path string
	c, fc, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		w.Write([]byte(`[{"killmail_id":1,"zkb":{"hash":"a"}},{"killmail_id":2,"zkb":{"hash":"b"}}]`))
	})
	start := fc.Now()
	ks, err := c.CharacterMonth(context.Background(), 99, 2026, 3, 2)
	if err != nil || len(ks) != 2 || ks[1].KillmailID != 2 || string(ks[0].ZKB) != `{"hash":"a"}` {
		t.Fatalf("%v %v", ks, err)
	}
	if path != "/api/kills/characterID/99/year/2026/month/3/page/2/" {
		t.Fatalf("path %q", path)
	}
	if _, err := c.CharacterMonth(context.Background(), 99, 2026, 3, 3); err != nil {
		t.Fatal(err)
	}
	if el := fc.Now().Sub(start); el < 2*time.Second {
		t.Fatalf("api not paced: %v", el)
	}
}

func TestCharacterMonthJSONError(t *testing.T) {
	c, _, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"error":"x"}`)) })
	_, err := c.CharacterMonth(context.Background(), 1, 2026, 1, 1)
	if err == nil || !strings.Contains(err.Error(), "x") {
		t.Fatalf("err = %v", err)
	}
}

func TestCancelledContext(t *testing.T) {
	c, _, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.DayTotals(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}
