package metrics

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func scrape(t *testing.T, r *Registry) string {
	t.Helper()
	rec := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/plain; version=0.0.4; charset=utf-8" {
		t.Fatalf("content type %q", ct)
	}
	b, _ := io.ReadAll(rec.Body)
	return string(b)
}

func TestExposition(t *testing.T) {
	r := NewRegistry()
	c := r.Counter("ets_x_total", "X things.", "code")
	c.Inc("2xx")
	c.Inc("2xx")
	c.Inc("404")
	g := r.Gauge("ets_y", "Y.")
	g.Set(1.5)
	h := r.Histogram("ets_d_seconds", "D.", []float64{0.5, 1})
	h.Observe(0.2)
	h.Observe(0.7)
	h.Observe(3)
	body := scrape(t, r)
	for _, want := range []string{
		"# HELP ets_x_total X things.\n# TYPE ets_x_total counter\n",
		`ets_x_total{code="2xx"} 2` + "\n",
		`ets_x_total{code="404"} 1` + "\n",
		"# TYPE ets_y gauge\nets_y 1.5\n",
		"# TYPE ets_d_seconds histogram\n",
		`ets_d_seconds_bucket{le="0.5"} 1` + "\n",
		`ets_d_seconds_bucket{le="1"} 2` + "\n",
		`ets_d_seconds_bucket{le="+Inf"} 3` + "\n",
		"ets_d_seconds_sum 3.9\n",
		"ets_d_seconds_count 3\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in\n%s", want, body)
		}
	}
	if strings.Index(body, "ets_d_seconds") > strings.Index(body, "ets_x_total") {
		t.Errorf("series not sorted by name:\n%s", body)
	}
}

func TestUnsetGaugeIsAbsent(t *testing.T) {
	r := NewRegistry()
	r.Gauge("ets_never_set", "Never set.")
	if body := scrape(t, r); strings.Contains(body, "ets_never_set ") {
		t.Fatalf("unset gauge exported:\n%s", body)
	}
}

func TestLabelEscaping(t *testing.T) {
	r := NewRegistry()
	r.Gauge("ets_l", "L.", "v").Set(1, "a\"b\\c\n")
	if body := scrape(t, r); !strings.Contains(body, `ets_l{v="a\"b\\c\n"} 1`) {
		t.Fatalf("bad escaping:\n%s", body)
	}
}

func TestGaugeFuncErrorSkipped(t *testing.T) {
	r := NewRegistry()
	r.GaugeFunc("ets_bad", "Bad.", nil, func(context.Context) ([]Sample, error) { return nil, errors.New("db down") })
	r.GaugeFunc("ets_ok", "Ok.", []string{"status"}, func(context.Context) ([]Sample, error) {
		return []Sample{{Values: []string{"done"}, Value: 3}}, nil
	})
	body := scrape(t, r)
	if !strings.Contains(body, `ets_ok{status="done"} 3`) {
		t.Errorf("missing ok sample:\n%s", body)
	}
	if strings.Contains(body, "ets_bad ") || strings.Contains(body, "ets_bad{") {
		t.Errorf("failed gauge exported:\n%s", body)
	}
	if !strings.Contains(body, `ets_metrics_scrape_errors_total{metric="ets_bad"} 1`) {
		t.Errorf("error not counted:\n%s", body)
	}
}

func TestGaugeFuncTimeout(t *testing.T) {
	r := NewRegistry()
	r.funcTimeout = 50 * time.Millisecond
	r.GaugeFunc("ets_slow", "Slow.", nil, func(ctx context.Context) ([]Sample, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	done := make(chan string)
	go func() { done <- scrape(t, r) }()
	select {
	case body := <-done:
		if !strings.Contains(body, `ets_metrics_scrape_errors_total{metric="ets_slow"} 1`) {
			t.Fatalf("timeout not counted:\n%s", body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("scrape did not finish")
	}
}

func TestDefaultFuncTimeout(t *testing.T) {
	if NewRegistry().funcTimeout != 5*time.Second {
		t.Fatal("default GaugeFunc timeout must be 5s")
	}
}

func TestHandlerRejectsPost(t *testing.T) {
	rec := httptest.NewRecorder()
	NewRegistry().Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/metrics", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestWrongLabelCountPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("no panic")
		}
	}()
	NewRegistry().Counter("ets_c_total", "C.", "a").Inc()
}

func TestDuplicateNamePanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("no panic")
		}
	}()
	r := NewRegistry()
	r.Gauge("ets_dup", "D.")
	r.Counter("ets_dup", "D.")
}

// Review fix: slow callbacks share one scrape deadline instead of each
// getting a full timeout in turn.
func TestSlowGaugesShareOneDeadline(t *testing.T) {
	r := NewRegistry()
	r.funcTimeout = 300 * time.Millisecond
	for _, n := range []string{"ets_s1", "ets_s2", "ets_s3"} {
		r.GaugeFunc(n, "Slow.", nil, func(ctx context.Context) ([]Sample, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
	}
	r.GaugeFunc("ets_fast", "Fast.", nil, func(context.Context) ([]Sample, error) { return []Sample{{Value: 1}}, nil })
	start := time.Now()
	body := scrape(t, r)
	if d := time.Since(start); d > 600*time.Millisecond {
		t.Fatalf("scrape took %v; three slow gauges must share one 300ms deadline", d)
	}
	if !strings.Contains(body, "ets_fast 1\n") {
		t.Fatalf("fast gauge missing:\n%s", body)
	}
}

// Every callback gauge has its error counter from the start (at 0), so a
// rate() over it works before the first failure.
func TestScrapeErrorsStartAtZero(t *testing.T) {
	r := NewRegistry()
	r.GaugeFunc("ets_ok", "Ok.", nil, func(context.Context) ([]Sample, error) { return []Sample{{Value: 1}}, nil })
	if body := scrape(t, r); !strings.Contains(body, `ets_metrics_scrape_errors_total{metric="ets_ok"} 0`) {
		t.Fatalf("no zero error counter:\n%s", body)
	}
}
