package zkill

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestObserveOutcomes(t *testing.T) {
	codes := map[string]int{"/ephemeral/1.json": 200, "/ephemeral/2.json": 404, "/ephemeral/3.json": 429, "/ephemeral/4.json": 500, "/ephemeral/5.json": 418}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Write([]byte(`[]`))
			return
		}
		code := codes[r.URL.Path]
		w.WriteHeader(code)
		if code == 200 {
			w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	var mu sync.Mutex
	var got []string
	fc := &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	c := NewClient(Options{
		BaseR2Z2: srv.URL, BaseAPI: srv.URL, UserAgent: "t", Now: fc.Now, Sleep: fc.Sleep,
		Observe: func(kind, outcome string) { mu.Lock(); got = append(got, kind+":"+outcome); mu.Unlock() },
	})
	ctx := context.Background()
	for seq := int64(1); seq <= 5; seq++ {
		_, _ = c.Sequence(ctx, seq)
	}
	if _, err := c.CharacterMonth(ctx, 1, 2026, 1, 1); err != nil {
		t.Fatal(err)
	}
	srv.Close()
	_, _ = c.Sequence(ctx, 1)
	want := "[r2z2:2xx r2z2:404 r2z2:429 r2z2:5xx r2z2:other api:2xx r2z2:error]"
	if fmt.Sprint(got) != want {
		t.Fatalf("got %v want %s", got, want)
	}
}

func TestObserve403(t *testing.T) {
	var got []string
	c, _, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(403) })
	c.o.Observe = func(kind, outcome string) { got = append(got, kind+":"+outcome) }
	_, _ = c.Sequence(context.Background(), 1)
	if fmt.Sprint(got) != "[r2z2:403]" {
		t.Fatalf("got %v", got)
	}
}
