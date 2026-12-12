package zkill

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// stallingClient talks to h with short body timeouts.
func stallingClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return NewClient(Options{
		BaseR2Z2: srv.URL, BaseAPI: srv.URL, UserAgent: "test-agent/1",
		R2Z2RPS: 100, APIInterval: time.Millisecond,
		RequestTimeout: 200 * time.Millisecond, StreamIdleTimeout: 200 * time.Millisecond,
	})
}

// stall sends the headers and part of a body, then hangs until the client
// gives up.
func stall(part string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(part))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	}
}

// within fails the test unless fn returns an error within 5s.
func within(t *testing.T, what string, fn func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatalf("%s: no error from a stalled body", what)
		}
		return err
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: hung on a stalled body", what)
		return nil
	}
}

func TestSmallEndpointsTimeOutOnStalledBody(t *testing.T) {
	c := stallingClient(t, stall(`{"sequence_id": 1, "esi": {`))
	ctx := context.Background()
	within(t, "Sequence", func() error { _, err := c.Sequence(ctx, 1); return err })
	within(t, "SequencePointer", func() error { _, err := c.SequencePointer(ctx); return err })
	within(t, "DayTotals", func() error { _, err := c.DayTotals(ctx); return err })
	within(t, "CharacterMonth", func() error { _, err := c.CharacterMonth(ctx, 1, 2026, 3, 1); return err })
}

func TestRawDayStopsWhenBodyGoesIdle(t *testing.T) {
	c := stallingClient(t, stall(`{"1": {"killmail_id": 1}, "2": {"killm`))
	var got []int64
	err := within(t, "RawDay", func() error {
		return c.RawDay(context.Background(), time.Now(), func(id int64, _ json.RawMessage) error {
			got = append(got, id)
			return nil
		})
	})
	if !errors.Is(err, ErrStalled) || len(got) != 1 {
		t.Fatalf("err = %v, got %v", err, got)
	}
}

func TestRawDaySlowButSteadyBodyCompletes(t *testing.T) {
	// 6 chunks 100ms apart: longer than the idle limit in total, never idle that long.
	c := stallingClient(t, func(w http.ResponseWriter, r *http.Request) {
		for i, part := range []string{`{"1": {"a": 1}`, `, "2": `, `{"a": 2}`, `, "3": {`, `"a": 3}`, `}`} {
			if i > 0 {
				time.Sleep(100 * time.Millisecond)
			}
			_, _ = w.Write([]byte(part))
			w.(http.Flusher).Flush()
		}
	})
	n := 0
	err := c.RawDay(context.Background(), time.Now(), func(int64, json.RawMessage) error { n++; return nil })
	if err != nil || n != 3 {
		t.Fatalf("err = %v, n = %d", err, n)
	}
}
