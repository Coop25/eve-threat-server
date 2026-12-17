package web

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Coop25/eve-threat-server/internal/store"
)

const (
	// historyMaxDays is the longest History range, in days.
	historyMaxDays = 366
	// historyHourlyDays is the longest range shown hour by hour; longer
	// ranges step by day.
	historyHourlyDays = 3
	// historyTTL is how long a past range's answer is reused; a range that
	// includes today is reused for historyTodayTTL only.
	historyTTL      = 5 * time.Minute
	historyTodayTTL = time.Minute
	// historyCacheBytes caps the cache's total size (gzipped answers); a
	// year of daily frames is a few MB.
	historyCacheBytes = 32 << 20
	// historyQueries is the most history queries that run at once.
	historyQueries = 2
	// historyMaxEntities is the most corporations and alliances one History
	// filter may name.
	historyMaxEntities = 20
)

// parseKillFilter reads ?corp= and ?alliance= (comma-separated IDs) and
// ?between=1. IDs are sorted and deduplicated so equal filters share a cache
// entry; between needs two or more IDs (a fight needs two sides) and is
// ignored otherwise.
func parseKillFilter(q url.Values) (store.KillFilter, error) {
	var f store.KillFilter
	read := func(key string) ([]int64, error) {
		var ids []int64
		for _, v := range q[key] {
			for _, part := range strings.Split(v, ",") {
				if part = strings.TrimSpace(part); part == "" {
					continue
				}
				id, err := strconv.ParseInt(part, 10, 64)
				if err != nil || id <= 0 {
					return nil, fmt.Errorf("%s must be a list of IDs", key)
				}
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		return slices.Compact(ids), nil
	}
	var err error
	if f.Corporations, err = read("corp"); err != nil {
		return f, err
	}
	if f.Alliances, err = read("alliance"); err != nil {
		return f, err
	}
	if len(f.Corporations)+len(f.Alliances) > historyMaxEntities {
		return f, fmt.Errorf("at most %d corporations and alliances", historyMaxEntities)
	}
	f.Between = q.Get("between") == "1" && len(f.Corporations)+len(f.Alliances) >= 2
	return f, nil
}

// parseHistoryRange reads ?from= and ?to= (UTC dates, inclusive): [from,
// until) covers them, hourly when the range is historyHourlyDays or shorter.
// The range must end no later than today and span at most historyMaxDays.
func parseHistoryRange(q url.Values, now time.Time) (from, until time.Time, hourly bool, err error) {
	from, err1 := time.Parse(time.DateOnly, q.Get("from"))
	to, err2 := time.Parse(time.DateOnly, q.Get("to"))
	if err1 != nil || err2 != nil {
		return from, until, false, errors.New("from and to must be dates (YYYY-MM-DD)")
	}
	today := now.UTC().Truncate(24 * time.Hour)
	switch {
	case to.Before(from):
		return from, until, false, errors.New("from must not be after to")
	case to.After(today):
		return from, until, false, errors.New("to must not be after today")
	}
	days := int(to.Sub(from)/(24*time.Hour)) + 1
	if days > historyMaxDays {
		return from, until, false, errors.New("the range must be at most 366 days")
	}
	return from, to.AddDate(0, 0, 1), days <= historyHourlyDays, nil
}

type historyEntry struct {
	gz      []byte // the gzipped JSON answer
	expires time.Time
}

// historyCache keeps recent History answers, gzipped, up to
// historyCacheBytes in all, and limits how many history queries run at once.
type historyCache struct {
	mu      sync.Mutex
	entries map[string]historyEntry
	size    int
	sem     chan struct{}
}

func newHistoryCache() *historyCache {
	return &historyCache{entries: map[string]historyEntry{}, sem: make(chan struct{}, historyQueries)}
}

func (c *historyCache) get(key string, now time.Time) (historyEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || now.After(e.expires) {
		return historyEntry{}, false
	}
	return e, true
}

// put stores e, dropping expired entries and then the soonest to expire
// until it fits; an answer bigger than the whole cache is not kept.
func (c *historyCache) put(key string, e historyEntry, now time.Time) {
	if len(e.gz) > historyCacheBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.drop(key)
	for k, old := range c.entries {
		if now.After(old.expires) {
			c.drop(k)
		}
	}
	for c.size+len(e.gz) > historyCacheBytes {
		var oldest string
		for k, old := range c.entries {
			if oldest == "" || old.expires.Before(c.entries[oldest].expires) {
				oldest = k
			}
		}
		c.drop(oldest)
	}
	c.entries[key] = e
	c.size += len(e.gz)
}

// drop removes key; the caller holds mu.
func (c *historyCache) drop(key string) {
	if old, ok := c.entries[key]; ok {
		c.size -= len(old.gz)
		delete(c.entries, key)
	}
}

type historyFrameJSON struct {
	S []int32 `json:"s"`
	K []int   `json:"k"`
	G []int   `json:"g"`
}

// handleMapHistory serves per-system kill counts for a date range: totals
// and one sparse frame per hour or day, for History mode and its timelapse.
func (s *Server) handleMapHistory(w http.ResponseWriter, r *http.Request) {
	now := s.deps.Now()
	from, until, hourly, err := parseHistoryRange(r.URL.Query(), now)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	filter, err := parseKillFilter(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	key := from.Format(time.DateOnly) + "/" + until.Format(time.DateOnly) + "/" + filter.Key()
	entry, ok := s.history.get(key, now)
	if !ok {
		select {
		case s.history.sem <- struct{}{}:
		case <-r.Context().Done():
			return
		}
		// Another request for the same range may have filled the cache
		// while this one waited for a turn.
		if entry, ok = s.history.get(key, now); !ok {
			entry, err = s.buildHistory(r, from, until, hourly, filter)
		}
		<-s.history.sem
		if err != nil {
			if r.Context().Err() != nil {
				return // the page gave up (a new range or closed); not a server error
			}
			log.Printf("map: history: %v", err)
			writeError(w, http.StatusInternalServerError, "failed to load history")
			return
		}
	}
	if !ok {
		ttl := historyTTL
		if until.After(now) {
			ttl = historyTodayTTL
		}
		entry.expires = now.Add(ttl)
		s.history.put(key, entry, now)
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Vary", "Accept-Encoding")
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		h.Set("Content-Encoding", "gzip")
		_, _ = w.Write(entry.gz)
		return
	}
	// Rare: a client without gzip gets it unpacked on the way out.
	zr, err := gzip.NewReader(bytes.NewReader(entry.gz))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load history")
		return
	}
	_, _ = io.Copy(w, zr)
}

func (s *Server) buildHistory(r *http.Request, from, until time.Time, hourly bool, filter store.KillFilter) (historyEntry, error) {
	buckets, err := s.deps.Map.MapHistory(r.Context(), from, until, hourly, filter)
	if err != nil {
		return historyEntry{}, err
	}
	step, stepDur := "day", 24*time.Hour
	if hourly {
		step, stepDur = "hour", time.Hour
	}
	steps := int(until.Sub(from) / stepDur)
	frames := make([]historyFrameJSON, steps)
	for i := range frames {
		frames[i] = historyFrameJSON{S: []int32{}, K: []int{}, G: []int{}}
	}
	totals := map[int32]*mapHeatSystemJSON{}
	var order []int32
	for _, b := range buckets {
		i := int(b.Start.Sub(from) / stepDur)
		if i < 0 || i >= steps {
			continue
		}
		f := &frames[i]
		f.S, f.K, f.G = append(f.S, b.SystemID), append(f.K, b.Kills), append(f.G, b.Ganks)
		t := totals[b.SystemID]
		if t == nil {
			t = &mapHeatSystemJSON{SystemID: b.SystemID}
			totals[b.SystemID] = t
			order = append(order, b.SystemID)
		}
		t.Kills += b.Kills
		t.Ganks += b.Ganks
	}
	systems := make([]mapHeatSystemJSON, 0, len(order))
	slices.Sort(order)
	for _, id := range order {
		systems = append(systems, *totals[id])
	}
	plain, err := json.Marshal(map[string]any{
		"from":    from.Format(time.DateOnly),
		"to":      until.AddDate(0, 0, -1).Format(time.DateOnly),
		"step":    step,
		"start":   from.Format(time.RFC3339),
		"steps":   steps,
		"systems": systems,
		"frames":  frames,
	})
	if err != nil {
		return historyEntry{}, err
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	if _, err := zw.Write(plain); err != nil {
		return historyEntry{}, err
	}
	if err := zw.Close(); err != nil {
		return historyEntry{}, err
	}
	return historyEntry{gz: gz.Bytes()}, nil
}
