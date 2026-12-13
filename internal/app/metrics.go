package app

import (
	"context"
	"net/http"
	"sort"
	"time"

	"github.com/Coop25/eve-threat-server/internal/esi"
	"github.com/Coop25/eve-threat-server/internal/ingest"
	"github.com/Coop25/eve-threat-server/internal/live"
	"github.com/Coop25/eve-threat-server/internal/metrics"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/zkill"
)

// appMetrics is the app's metrics registry. newMetrics registers the
// series fed by hooks (wire zkillObserve, esiObserve and cardScored into
// the clients); addGauges registers the ones read on each scrape.
type appMetrics struct {
	reg        *metrics.Registry
	zkillReqs  *metrics.Counter
	esiReqs    *metrics.Counter
	scanTime   *metrics.Histogram
	alertsSent *metrics.Counter
}

// newMetrics registers the hook-fed series and the build info.
func newMetrics(version string) *appMetrics {
	r := metrics.NewRegistry()
	m := &appMetrics{
		reg:        r,
		zkillReqs:  r.Counter("ets_zkill_requests_total", "zKillboard HTTP requests by kind (r2z2, api) and outcome.", "kind", "code"),
		esiReqs:    r.Counter("ets_esi_requests_total", "ESI HTTP requests by outcome.", "code"),
		scanTime:   r.Histogram("ets_scan_duration_seconds", "Time to build a full card, name lookup included.", metrics.DefaultDurationBuckets),
		alertsSent: r.Counter("ets_alerts_sent_total", "Discord alert messages sent, by condition.", "condition"),
	}
	r.Gauge("ets_build_info", "Build version.", "version").Set(1, version)
	return m
}

// addGauges registers the gauges computed on each scrape from the store,
// the clients and the hub. enr returns the enricher, or nil while there is
// none (enrichment off, or a recorded ban).
func (m *appMetrics) addGauges(st *store.Store, zc *zkill.Client, ec *esi.Client, hub *live.Hub, enr func() *ingest.Enricher) {
	r := m.reg

	one := func(v float64) []metrics.Sample { return []metrics.Sample{{Value: v}} }
	r.GaugeFunc("ets_ingest_lag_seconds", "Seconds since the newest stored killmail.", nil, func(ctx context.Context) ([]metrics.Sample, error) {
		t, ok, err := st.NewestKillTime(ctx)
		if err != nil || !ok {
			return nil, err
		}
		return one(time.Since(t).Seconds()), nil
	})
	r.GaugeFunc("ets_ingest_last_success_timestamp_seconds", "Unix time the live feed last succeeded.", nil, func(ctx context.Context) ([]metrics.Sample, error) {
		s, err := st.IngestStatus(ctx)
		if err != nil || s.LastSuccess == nil {
			return nil, err
		}
		return one(float64(s.LastSuccess.Unix())), nil
	})
	r.GaugeFunc("ets_ingest_open_gaps", "Coverage holes in the last 365 days (gaps, missing days, stalled feed).", nil, func(ctx context.Context) ([]metrics.Sample, error) {
		now := time.Now()
		holes, err := st.CoverageHolesAt(ctx, now.AddDate(0, 0, -365), now)
		if err != nil {
			return nil, err
		}
		return one(float64(len(holes))), nil
	})
	r.GaugeFunc("ets_backfill_days", "Archive backfill days by status.", []string{"status"}, func(ctx context.Context) ([]metrics.Sample, error) {
		counts, err := st.BackfillStatusCounts(ctx)
		if err != nil {
			return nil, err
		}
		out := make([]metrics.Sample, 0, len(counts))
		for status, n := range counts {
			out = append(out, metrics.Sample{Values: []string{status}, Value: float64(n)})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Values[0] < out[j].Values[0] })
		return out, nil
	})
	r.GaugeFunc("ets_enrichment_queue", "Capsuleers waiting for zKill label enrichment.", nil, func(context.Context) ([]metrics.Sample, error) {
		if e := enr(); e != nil {
			return one(float64(e.QueueLen())), nil
		}
		return one(0), nil
	})
	r.GaugeFunc("ets_zkill_banned", "1 while zKillboard traffic is stopped by a 403.", nil, func(ctx context.Context) ([]metrics.Sample, error) {
		if b, _ := zc.Banned(); b {
			return one(1), nil
		}
		s, err := st.IngestStatus(ctx)
		if err != nil {
			return nil, err
		}
		if s.Banned {
			return one(1), nil
		}
		return one(0), nil
	})
	r.GaugeFunc("ets_esi_error_limit_remain", "ESI's last X-ESI-Error-Limit-Remain.", nil, func(context.Context) ([]metrics.Sample, error) {
		if n, ok := ec.ErrorLimitRemain(); ok {
			return one(float64(n)), nil
		}
		return nil, nil
	})
	r.GaugeFunc("ets_live_streams", "Open live pages (SSE streams).", nil, func(context.Context) ([]metrics.Sample, error) {
		return one(float64(hub.Streams())), nil
	})
}

// zkillObserve, esiObserve and cardScored are the hooks for the zkill
// client, the ESI client and the scan service.
func (m *appMetrics) zkillObserve(kind, outcome string) { m.zkillReqs.Inc(kind, outcome) }
func (m *appMetrics) esiObserve(outcome string)         { m.esiReqs.Inc(outcome) }
func (m *appMetrics) cardScored(d time.Duration)        { m.scanTime.Observe(d.Seconds()) }

// handler serves the registry at /metrics and nothing else.
func (m *appMetrics) handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/metrics", m.reg.Handler())
	return mux
}
