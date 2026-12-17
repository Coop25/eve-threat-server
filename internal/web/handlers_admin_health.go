package web

import (
	"context"
	"log"
	"net/http"
	"reflect"
	"sync"
	"time"

	"github.com/Coop25/eve-threat-server/internal/esi"
	"github.com/Coop25/eve-threat-server/internal/scan"
	"github.com/Coop25/eve-threat-server/internal/store"
)

// labelStatsTTL is how long the label match rates are reused: computing them
// joins unindexed data, so the 30s auto-refresh must not trigger it each time.
const labelStatsTTL = 10 * time.Minute

// labelStatsWindow is the history the match rates are computed over.
const labelStatsWindow = 90 * 24 * time.Hour

// labelStatsTimeout bounds one computation, independent of the request that
// started it.
const labelStatsTimeout = 60 * time.Second

// HealthSource is the slice of the store the data health panel reads.
type HealthSource interface {
	IngestStatus(ctx context.Context) (store.IngestStatus, error)
	NewestKillTime(ctx context.Context) (time.Time, bool, error)
	BackfillProgress(ctx context.Context) (done, total int, err error)
	BackfillStatusCounts(ctx context.Context) (map[string]int, error)
	BackfillRechecking(ctx context.Context) (int, error)
	CoverageHolesAt(ctx context.Context, since, now time.Time) ([]store.Hole, error)
	LabelMatchRate(ctx context.Context, since time.Time) (ganked, padding float64, nGanked, nPadding int, err error)
	AffiliationAges(ctx context.Context, before time.Time) (total, stale int, oldest time.Time, ok bool, err error)
	CacheCounts(ctx context.Context) (store.CacheCounts, error)
	KillmailStats(ctx context.Context, since time.Time) (store.KillmailStats, error)
}

// ESIReporter reports the ESI client's requests and error budget
// (*esi.Client).
type ESIReporter interface{ Stats() esi.ClientStats }

// AffiliationReporter reports the background affiliation refresh
// (*esi.Refresher).
type AffiliationReporter interface{ Status() esi.RefreshStatus }

// FeedNameReporter reports the kill feed's ESI name lookups
// (*esi.FeedNames).
type FeedNameReporter interface{ Status() esi.FeedNameStatus }

// QueueLener reports the enrichment queue length (*ingest.Enricher).
type QueueLener interface{ QueueLen() int }

// BanReporter reports whether zKillboard traffic is stopped (*zkill.Client).
type BanReporter interface{ Banned() (bool, string) }

// isNil reports whether an interface value is nil or holds a nil pointer.
func isNil(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Interface, reflect.Chan:
		return rv.IsNil()
	}
	return false
}

type labelStats struct {
	GankedMatch   float64 `json:"ganked_match"`
	PaddingMatch  float64 `json:"padding_match"`
	GankedSample  int     `json:"ganked_sample"`
	PaddingSample int     `json:"padding_sample"`
	Sample        int     `json:"sample"`
	// CardsWarn is true when cards show the estimated-labels warning, which
	// they do below WarnBelow.
	CardsWarn bool    `json:"cards_warn"`
	WarnBelow float64 `json:"warn_below"`
}

// labelCache holds the last label stats and refreshes them in the
// background (stale-while-revalidate), so a slow aggregate never delays the
// health response. At most one refresh runs at a time.
type labelCache struct {
	mu       sync.Mutex
	at       time.Time
	stats    *labelStats
	inflight bool
}

// get returns the cached stats (nil before the first computation finishes)
// and whether a refresh is running. It never blocks on the computation.
func (c *labelCache) get(src HealthSource, now time.Time) (stats *labelStats, computing bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.inflight && (c.stats == nil || now.Sub(c.at) >= labelStatsTTL) {
		c.inflight = true
		go c.refresh(src, now)
	}
	return c.stats, c.inflight
}

func (c *labelCache) refresh(src HealthSource, now time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), labelStatsTimeout)
	defer cancel()
	g, p, ng, np, err := src.LabelMatchRate(ctx, now.Add(-labelStatsWindow))
	c.mu.Lock()
	defer c.mu.Unlock()
	c.inflight = false
	if err != nil {
		log.Printf("health: label match rate: %v", err)
		return // keep any stale value; retried on a later request
	}
	q := scan.LabelQuality{GankedMatch: g, PaddingMatch: p, GankedSample: ng, PaddingSample: np}
	c.stats = &labelStats{GankedMatch: g, PaddingMatch: p, GankedSample: ng, PaddingSample: np, Sample: ng + np,
		CardsWarn: q.GankedLow() || q.PaddingLow(), WarnBelow: scan.LabelWarnBelow}
	c.at = now
}

type liveHealth struct {
	Checkpoint   *int64     `json:"checkpoint"`
	LastSuccess  *time.Time `json:"last_success"`
	LastKillTime *time.Time `json:"last_kill_time"`
	LagSeconds   *int64     `json:"lag_seconds"`
	Error        string     `json:"error"`
	Banned       bool       `json:"banned"`
	BanReason    string     `json:"ban_reason"`
}

type backfillHealth struct {
	Done        int `json:"done"`
	Total       int `json:"total"`
	Partial     int `json:"partial"`
	Unavailable int `json:"unavailable"`
	Failed      int `json:"failed"`
	// Rechecking is the done or partial days still to be fetched again for
	// their CONCORD kills; they keep their status meanwhile.
	Rechecking int `json:"rechecking"`
}

// affiliationHealth is the background affiliation refresh: the character
// cache's ages and what the waves did. Times are null until they happen.
type affiliationHealth struct {
	Total             int        `json:"total"`
	Stale             int        `json:"stale"`
	Oldest            *time.Time `json:"oldest"`
	StaleAfterSeconds int64      `json:"stale_after_seconds"`
	MinAgeSeconds     int64      `json:"min_age_seconds"`
	Batch             int        `json:"batch"`
	MinWaitSeconds    int64      `json:"min_wait_seconds"`
	MaxWaitSeconds    int64      `json:"max_wait_seconds"`
	NextWave          *time.Time `json:"next_wave"`
	LastWave          *time.Time `json:"last_wave"`
	LastChecked       int        `json:"last_checked"`
	LastError         string     `json:"last_error"`
	Failures          int        `json:"failures"`
	Checked           int        `json:"checked"`
	// Offline is why waves are held back while Tranquility is down; "" when
	// they are not.
	Offline string `json:"offline"`
}

type gapJSON struct {
	Kind string    `json:"kind"` // "gap", "day" or "live"
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

type healthJSON struct {
	Live     liveHealth     `json:"live"`
	Backfill backfillHealth `json:"backfill"`
	Gaps     []gapJSON      `json:"gaps"`
	Labels   *labelStats    `json:"labels"`
	// LabelsComputing is true while the label stats are being (re)computed;
	// with Labels null it means the first computation has not finished.
	LabelsComputing bool `json:"labels_computing"`
	Enrichment      struct {
		Queued int `json:"queued"`
	} `json:"enrichment"`
	// Affiliations is null when the refresh is off.
	Affiliations *affiliationHealth `json:"affiliations"`
	// FeedNames is null when the kill feed does not look names up.
	FeedNames *feedNamesHealth `json:"feed_names"`
	Cache     cacheHealth      `json:"cache"`
	Database  databaseHealth   `json:"database"`
	// ESI is null when the server has no ESI client to report on.
	ESI *esiHealth `json:"esi"`
}

type cacheHealth struct {
	Characters   int64 `json:"characters"`
	Corporations int64 `json:"corporations"`
	Alliances    int64 `json:"alliances"`
	Unclassified int64 `json:"unclassified"`
}

type databaseHealth struct {
	// KillmailsEstimate is Postgres's estimate; null before it has one.
	KillmailsEstimate *int64     `json:"killmails_estimate"`
	Last24h           int64      `json:"last_24h"`
	Oldest            *time.Time `json:"oldest"`
	SizeBytes         int64      `json:"size_bytes"`
}

type esiHealth struct {
	OK           int        `json:"ok"`
	ClientErrors int        `json:"client_errors"`
	ServerErrors int        `json:"server_errors"`
	NoResponse   int        `json:"no_response"`
	BudgetRemain *int       `json:"budget_remain"`
	BudgetResets *time.Time `json:"budget_resets"`
	Paused       bool       `json:"paused"`
}

type feedNamesHealth struct {
	Lookups    int        `json:"lookups"`
	Saved      int        `json:"saved"`
	Invalid    int        `json:"invalid"`
	BadIDs     int        `json:"bad_ids"`
	Skipped    int        `json:"skipped"`
	Failures   int        `json:"failures"`
	LastError  string     `json:"last_error"`
	LastLookup *time.Time `json:"last_lookup"`
}

// handleAdminHealth reports ingest and data health for the admin page.
func (s *Server) handleAdminHealth(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	src := s.deps.Health
	now := s.deps.Now()
	fail := func(what string, err error) {
		log.Printf("health: %s: %v", what, err)
		writeError(w, http.StatusInternalServerError, "failed to load data health")
	}

	var out healthJSON
	st, err := src.IngestStatus(ctx)
	if err != nil {
		fail("ingest status", err)
		return
	}
	if st.HasCheckpoint {
		seq := st.Seq
		out.Live.Checkpoint = &seq
	}
	out.Live.LastSuccess = st.LastSuccess
	out.Live.Error = st.LastError
	out.Live.Banned, out.Live.BanReason = st.Banned, st.BanReason
	if !isNil(s.deps.ZKill) {
		if banned, reason := s.deps.ZKill.Banned(); banned {
			out.Live.Banned = true
			if reason != "" {
				out.Live.BanReason = reason
			}
		}
	}
	if newest, ok, err := src.NewestKillTime(ctx); err != nil {
		fail("newest kill", err)
		return
	} else if ok {
		lag := int64(now.Sub(newest) / time.Second)
		out.Live.LastKillTime, out.Live.LagSeconds = &newest, &lag
	}

	if out.Backfill.Done, out.Backfill.Total, err = src.BackfillProgress(ctx); err != nil {
		fail("backfill progress", err)
		return
	}
	counts, err := src.BackfillStatusCounts(ctx)
	if err != nil {
		fail("backfill counts", err)
		return
	}
	out.Backfill.Partial, out.Backfill.Unavailable, out.Backfill.Failed = counts["partial"], counts["unavailable"], counts["failed"]
	if out.Backfill.Rechecking, err = src.BackfillRechecking(ctx); err != nil {
		fail("backfill rechecking", err)
		return
	}

	// The same holes the scans check (open gaps, days with no data, a stalled
	// live feed), over the longest scan window, so admin and verdicts agree.
	holes, err := src.CoverageHolesAt(ctx, now.AddDate(0, 0, -365), now)
	if err != nil {
		fail("coverage holes", err)
		return
	}
	out.Gaps = make([]gapJSON, 0, len(holes))
	for _, h := range holes {
		out.Gaps = append(out.Gaps, gapJSON{Kind: h.Kind, From: h.Start, To: h.End})
	}

	out.Labels, out.LabelsComputing = s.labels.get(src, now)
	if out.Labels != nil && s.deps.LabelQuality != nil {
		// Say what the cards actually do. Copy: the cached stats are shared.
		lb := *out.Labels
		q := s.deps.LabelQuality()
		lb.CardsWarn = q.GankedLow() || q.PaddingLow()
		out.Labels = &lb
	}
	if !isNil(s.deps.Enricher) {
		out.Enrichment.Queued = s.deps.Enricher.QueueLen()
	}
	if !isNil(s.deps.Affiliations) {
		a, err := s.affiliationHealth(ctx, src, now)
		if err != nil {
			fail("affiliation ages", err)
			return
		}
		out.Affiliations = a
	}
	cc, err := src.CacheCounts(ctx)
	if err != nil {
		fail("cache counts", err)
		return
	}
	out.Cache = cacheHealth{cc.Characters, cc.Corporations, cc.Alliances, cc.Unclassified}
	ks, err := src.KillmailStats(ctx, now.Add(-24*time.Hour))
	if err != nil {
		fail("killmail stats", err)
		return
	}
	out.Database = databaseHealth{Last24h: ks.Since, SizeBytes: ks.DBBytes}
	if ks.Estimate > 0 {
		est := ks.Estimate
		out.Database.KillmailsEstimate = &est
	}
	if ks.HasOldest {
		o := ks.Oldest
		out.Database.Oldest = &o
	}
	if !isNil(s.deps.ESI) {
		es := s.deps.ESI.Stats()
		out.ESI = &esiHealth{OK: es.OK, ClientErrors: es.ClientErrors, ServerErrors: es.ServerErrors, NoResponse: es.NoResponse, Paused: es.Paused}
		if es.BudgetKnown {
			r, at := es.BudgetRemain, es.BudgetResets
			out.ESI.BudgetRemain, out.ESI.BudgetResets = &r, &at
		}
	}
	if !isNil(s.deps.FeedNames) {
		fs := s.deps.FeedNames.Status()
		out.FeedNames = &feedNamesHealth{
			Lookups: fs.Lookups, Saved: fs.Saved, Invalid: fs.Invalid, BadIDs: fs.BadIDs,
			Skipped: fs.Skipped, Failures: fs.Failures, LastError: fs.LastError,
		}
		if !fs.LastLookup.IsZero() {
			t := fs.LastLookup
			out.FeedNames.LastLookup = &t
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

// affiliationHealth combines the refresher's status with the cache's ages.
func (s *Server) affiliationHealth(ctx context.Context, src HealthSource, now time.Time) (*affiliationHealth, error) {
	st := s.deps.Affiliations.Status()
	out := &affiliationHealth{
		StaleAfterSeconds: int64(st.StaleAfter / time.Second), MinAgeSeconds: int64(st.MinAge / time.Second), Batch: st.Batch,
		MinWaitSeconds: int64(st.MinWait / time.Second), MaxWaitSeconds: int64(st.MaxWait / time.Second),
		LastChecked: st.LastChecked, LastError: st.LastError, Failures: st.Failures, Checked: st.Checked,
		Offline: st.Offline,
	}
	total, stale, oldest, ok, err := src.AffiliationAges(ctx, now.Add(-st.StaleAfter))
	if err != nil {
		return nil, err
	}
	out.Total, out.Stale = total, stale
	if ok {
		out.Oldest = &oldest
	}
	for _, t := range []struct {
		v   time.Time
		dst **time.Time
	}{{st.NextWave, &out.NextWave}, {st.LastWave, &out.LastWave}} {
		if !t.v.IsZero() {
			v := t.v
			*t.dst = &v
		}
	}
	return out, nil
}
