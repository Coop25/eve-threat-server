package alerts

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestDiscordPayload(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s %s", r.Method, r.Header.Get("Content-Type"))
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	d := NewDiscord(srv.URL, srv.Client())
	if err := d.Notify(context.Background(), strings.Repeat("é", 2500)); err != nil {
		t.Fatal(err)
	}
	if got["username"] != "eve-threat-server" {
		t.Errorf("username %v", got["username"])
	}
	if c, _ := got["content"].(string); utf8.RuneCountInString(c) != 2000 {
		t.Errorf("content runes %d", utf8.RuneCountInString(c))
	}
	am, _ := got["allowed_mentions"].(map[string]any)
	if p, ok := am["parse"].([]any); !ok || len(p) != 0 {
		t.Errorf("allowed_mentions %v", got["allowed_mentions"])
	}
}

func TestDiscordRetryAndRedaction(t *testing.T) {
	var slept []time.Duration
	sleep := func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }

	// 429 with retry_after, then success.
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if n == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"retry_after":1.5}`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	d := NewDiscord(srv.URL+"/api/webhooks/1/secret-token", srv.Client())
	d.Sleep = sleep
	if err := d.Notify(context.Background(), "x"); err != nil || n != 2 {
		t.Fatalf("err %v after %d requests", err, n)
	}
	if len(slept) != 1 || slept[0] != 1500*time.Millisecond {
		t.Fatalf("slept %v", slept)
	}
	srv.Close()

	// 500 twice: one retry, then an error without the URL.
	n, slept = 0, nil
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	d = NewDiscord(srv.URL+"/api/webhooks/1/secret-token", srv.Client())
	d.Sleep = sleep
	err := d.Notify(context.Background(), "x")
	if err == nil || n != 2 || len(slept) != 1 || slept[0] != 5*time.Second {
		t.Fatalf("err %v, %d requests, slept %v", err, n, slept)
	}
	if strings.Contains(err.Error(), "secret-token") || strings.Contains(err.Error(), srv.URL) || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("error %q", err)
	}
	srv.Close()

	// No server: a transport error without the URL.
	err = d.Notify(context.Background(), "x")
	if err == nil || strings.Contains(err.Error(), "secret-token") || strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("error %q", err)
	}
}

func TestDiscordDoesNotRetry4xx(t *testing.T) {
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	d := NewDiscord(srv.URL, srv.Client())
	d.Sleep = func(context.Context, time.Duration) error { return nil }
	if err := d.Notify(context.Background(), "x"); err == nil || n != 1 || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("err %v after %d", err, n)
	}
}

// A post that reached Discord but timed out waiting for the answer may have
// been accepted: it is not sent again, so the channel gets no duplicate.
func TestDiscordDoesNotRetryAfterSending(t *testing.T) {
	var n atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		_, _ = io.ReadAll(r.Body)
		<-release // accepted, but the answer is too slow
	}))
	defer srv.Close()
	defer close(release)
	d := NewDiscord(srv.URL, srv.Client())
	d.Timeout = 100 * time.Millisecond
	d.Sleep = func(context.Context, time.Duration) error { return nil }
	if err := d.Notify(context.Background(), "x"); err == nil || n.Load() != 1 {
		t.Fatalf("err %v after %d requests, want an error after 1", err, n.Load())
	}
}
