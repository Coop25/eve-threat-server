// Package metrics is a minimal Prometheus registry: counters, gauges,
// callback gauges and histograms, exposed in the text format (0.0.4). It
// exists so the app needs no client library for a dozen series.
package metrics

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultDurationBuckets are histogram buckets in seconds for request-like
// durations.
var DefaultDurationBuckets = []float64{0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10}

// Sample is one value of a callback gauge.
type Sample struct {
	Values []string // label values, in the order of the gauge's labels
	Value  float64
}

type collector interface {
	// write appends the series' sample lines (without HELP/TYPE).
	write(ctx context.Context, b *strings.Builder) error
}

type family struct {
	name, help, kind string
	c                collector
}

// Registry holds metric families. Safe for concurrent use.
type Registry struct {
	mu          sync.Mutex
	families    map[string]*family
	funcTimeout time.Duration
	scrapeErrs  *Counter
}

// NewRegistry returns an empty registry with the built-in
// ets_metrics_scrape_errors_total counter.
func NewRegistry() *Registry {
	r := &Registry{families: map[string]*family{}, funcTimeout: 5 * time.Second}
	r.scrapeErrs = r.Counter("ets_metrics_scrape_errors_total", "Callback gauges that failed during a scrape.", "metric")
	return r
}

func (r *Registry) add(name, help, kind string, c collector) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.families[name]; dup {
		panic("metrics: duplicate metric " + name)
	}
	r.families[name] = &family{name: name, help: help, kind: kind, c: c}
}

// vec stores one float per label-value combination.
type vec struct {
	name   string
	labels []string
	mu     sync.Mutex
	vals   map[string]*point
}

type point struct {
	values []string
	v      float64
}

func newVec(name string, labels []string) *vec {
	return &vec{name: name, labels: labels, vals: map[string]*point{}}
}

func (v *vec) point(values []string) *point {
	if len(values) != len(v.labels) {
		panic(fmt.Sprintf("metrics: %s wants %d label values, got %d", v.name, len(v.labels), len(values)))
	}
	key := strings.Join(values, "\xff")
	p, ok := v.vals[key]
	if !ok {
		p = &point{values: append([]string(nil), values...)}
		v.vals[key] = p
	}
	return p
}

func (v *vec) write(_ context.Context, b *strings.Builder) error {
	v.mu.Lock()
	ps := make([]Sample, 0, len(v.vals))
	for _, p := range v.vals {
		ps = append(ps, Sample{Values: p.values, Value: p.v})
	}
	v.mu.Unlock()
	writeSamples(b, v.name, v.labels, ps)
	return nil
}

func writeSamples(b *strings.Builder, name string, labels []string, ps []Sample) {
	sort.Slice(ps, func(i, j int) bool {
		return strings.Join(ps[i].Values, "\xff") < strings.Join(ps[j].Values, "\xff")
	})
	for _, p := range ps {
		writeLine(b, name, labels, p.Values, p.Value)
	}
}

func writeLine(b *strings.Builder, name string, labels, values []string, v float64) {
	b.WriteString(name)
	if len(labels) > 0 {
		b.WriteByte('{')
		for i, l := range labels {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(l)
			b.WriteString(`="`)
			b.WriteString(escape(values[i]))
			b.WriteByte('"')
		}
		b.WriteByte('}')
	}
	b.WriteByte(' ')
	b.WriteString(formatFloat(v))
	b.WriteByte('\n')
}

var escaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

func escape(s string) string { return escaper.Replace(s) }

func formatFloat(v float64) string {
	switch {
	case math.IsInf(v, 1):
		return "+Inf"
	case math.IsInf(v, -1):
		return "-Inf"
	case math.IsNaN(v):
		return "NaN"
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

// Counter is a monotonically increasing value per label set.
type Counter struct{ v *vec }

// Counter registers a counter.
func (r *Registry) Counter(name, help string, labels ...string) *Counter {
	c := &Counter{v: newVec(name, labels)}
	r.add(name, help, "counter", c.v)
	return c
}

// Inc adds 1 for the given label values.
func (c *Counter) Inc(values ...string) { c.Add(1, values...) }

// Add adds v (which must not be negative) for the given label values.
func (c *Counter) Add(v float64, values ...string) {
	c.v.mu.Lock()
	defer c.v.mu.Unlock()
	c.v.point(values).v += v
}

// Gauge is a value that goes up and down per label set. A label set never
// Set is not exported.
type Gauge struct{ v *vec }

// Gauge registers a gauge.
func (r *Registry) Gauge(name, help string, labels ...string) *Gauge {
	g := &Gauge{v: newVec(name, labels)}
	r.add(name, help, "gauge", g.v)
	return g
}

// Set sets the gauge for the given label values.
func (g *Gauge) Set(v float64, values ...string) {
	g.v.mu.Lock()
	defer g.v.mu.Unlock()
	g.v.point(values).v = v
}

type gaugeFunc struct {
	name   string
	labels []string
	fn     func(ctx context.Context) ([]Sample, error)
}

func (g *gaugeFunc) write(ctx context.Context, b *strings.Builder) error {
	ps, err := g.fn(ctx)
	if err != nil {
		return err
	}
	for _, p := range ps {
		if len(p.Values) != len(g.labels) {
			return fmt.Errorf("metrics: %s sample has %d label values, want %d", g.name, len(p.Values), len(g.labels))
		}
	}
	writeSamples(b, g.name, g.labels, ps)
	return nil
}

// GaugeFunc registers a gauge whose samples fn computes on every scrape.
// All callbacks of a scrape run concurrently under one deadline (5 s); when
// fn fails or overruns it, the gauge is left out of that scrape and the
// failure is counted in ets_metrics_scrape_errors_total.
func (r *Registry) GaugeFunc(name, help string, labels []string, fn func(ctx context.Context) ([]Sample, error)) {
	r.add(name, help, "gauge", &gaugeFunc{name: name, labels: labels, fn: fn})
	// Exported at 0 from the start, so rate() works before the first error.
	r.scrapeErrs.Add(0, name)
}

// Histogram counts observations into cumulative buckets.
type Histogram struct {
	name    string
	buckets []float64
	mu      sync.Mutex
	counts  []uint64 // per bucket, not cumulative
	sum     float64
	count   uint64
}

// Histogram registers a histogram with the given upper bounds (ascending).
func (r *Registry) Histogram(name, help string, buckets []float64) *Histogram {
	if !sort.Float64sAreSorted(buckets) {
		panic("metrics: buckets of " + name + " are not sorted")
	}
	h := &Histogram{name: name, buckets: append([]float64(nil), buckets...), counts: make([]uint64, len(buckets))}
	r.add(name, help, "histogram", h)
	return h
}

// Observe records one value.
func (h *Histogram) Observe(v float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if i := sort.SearchFloat64s(h.buckets, v); i < len(h.buckets) {
		h.counts[i]++
	}
	h.sum += v
	h.count++
}

func (h *Histogram) write(_ context.Context, b *strings.Builder) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	le := []string{"le"}
	var cum uint64
	for i, ub := range h.buckets {
		cum += h.counts[i]
		writeLine(b, h.name+"_bucket", le, []string{formatFloat(ub)}, float64(cum))
	}
	writeLine(b, h.name+"_bucket", le, []string{"+Inf"}, float64(h.count))
	writeLine(b, h.name+"_sum", nil, nil, h.sum)
	writeLine(b, h.name+"_count", nil, nil, float64(h.count))
	return nil
}

// Handler serves the registry in the Prometheus text format on GET and HEAD.
func (r *Registry) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body := r.render(req.Context())
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write([]byte(body))
	})
}

func (r *Registry) render(ctx context.Context) string {
	r.mu.Lock()
	fams := make([]*family, 0, len(r.families))
	for _, f := range r.families {
		fams = append(fams, f)
	}
	r.mu.Unlock()
	sort.Slice(fams, func(i, j int) bool { return fams[i].name < fams[j].name })

	// Callback gauges run first, all at once under one shared deadline, so
	// a hung database costs one timeout per scrape, not one per gauge.
	parts := make(map[string]string, len(fams))
	var mu sync.Mutex
	var wg sync.WaitGroup
	fctx, cancel := context.WithTimeout(ctx, r.funcTimeout)
	defer cancel()
	for _, f := range fams {
		if _, ok := f.c.(*gaugeFunc); !ok {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			var b strings.Builder
			if err := f.c.write(fctx, &b); err != nil {
				r.scrapeErrs.Inc(f.name)
				return
			}
			mu.Lock()
			parts[f.name] = b.String()
			mu.Unlock()
		}()
	}
	wg.Wait()

	var out strings.Builder
	for _, f := range fams {
		var body string
		if _, ok := f.c.(*gaugeFunc); ok {
			body = parts[f.name]
		} else {
			var b strings.Builder
			_ = f.c.write(ctx, &b)
			body = b.String()
		}
		if body == "" {
			continue
		}
		fmt.Fprintf(&out, "# HELP %s %s\n# TYPE %s %s\n", f.name, f.help, f.name, f.kind)
		out.WriteString(body)
	}
	return out.String()
}
