package web

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killfeed"
	"github.com/Coop25/eve-threat-server/internal/store"
)

const (
	// systemKillsWindow and systemKillsLimit bound a system's recent kills.
	systemKillsWindow = 24 * time.Hour
	systemKillsLimit  = 25
)

// heatWindows are the accepted ?window= values.
var heatWindows = map[string]time.Duration{
	"1h":  time.Hour,
	"6h":  6 * time.Hour,
	"24h": 24 * time.Hour,
}

type mapSystemJSON struct {
	ID       int32   `json:"id"`
	Name     string  `json:"name"`
	Security float64 `json:"security"`
	RegionID int32   `json:"region_id"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	// Class is the wormhole class, absent for k-space. A wormhole system's
	// x, y are its 3D position seen from above (0, 0 when unknown), in
	// another scale from k-space: the page lays J-space out itself and uses
	// them only for each region's shape.
	Class int16 `json:"class,omitempty"`
}

type mapRegionJSON struct {
	ID   int32  `json:"id"`
	Name string `json:"name"`
}

type mapHeatSystemJSON struct {
	SystemID int32 `json:"system_id"`
	Kills    int   `json:"kills"`
	Ganks    int   `json:"ganks"`
}

type mapRecentJSON struct {
	ID       int64  `json:"killmail_id"`
	SystemID int32  `json:"system_id"`
	Time     string `json:"time"`
	Ganked   bool   `json:"ganked"`
}

// etagMatches reports whether an If-None-Match header matches etag: a list of
// entity tags (weak ones compared weakly) or "*".
func etagMatches(header, etag string) bool {
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part == "*" || strings.TrimPrefix(part, "W/") == etag {
			return true
		}
	}
	return false
}

// handleMapSystems serves the map's systems, regions and gates, cached by the
// static data build. 503 until the coordinates have been loaded.
func (s *Server) handleMapSystems(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	build, err := s.deps.Map.StaticBuild(ctx)
	if err != nil {
		log.Printf("map: static build: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to load map")
		return
	}
	etag := `"` + build + `"`
	if build != "" && etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusNotModified)
		return
	}
	systems, regions, gates, err := s.deps.Map.MapData(ctx)
	if err != nil {
		log.Printf("map: data: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to load map")
		return
	}
	if len(systems) == 0 {
		writeError(w, http.StatusServiceUnavailable, "map data loading")
		return
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	out := struct {
		Systems []mapSystemJSON `json:"systems"`
		Regions []mapRegionJSON `json:"regions"`
		Gates   [][2]int32      `json:"gates"`
	}{make([]mapSystemJSON, 0, len(systems)), make([]mapRegionJSON, 0, len(regions)), gates}
	if out.Gates == nil {
		out.Gates = [][2]int32{}
	}
	for _, sy := range systems {
		out.Systems = append(out.Systems, mapSystemJSON{sy.ID, sy.Name, sy.Security, sy.RegionID, sy.X, sy.Y, sy.Class})
	}
	for _, rg := range regions {
		out.Regions = append(out.Regions, mapRegionJSON{rg.ID, rg.Name})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleMapHeat(w http.ResponseWriter, r *http.Request) {
	window := r.URL.Query().Get("window")
	if window == "" {
		window = "1h"
	}
	d, ok := heatWindows[window]
	if !ok {
		writeError(w, http.StatusBadRequest, "window must be 1h, 6h or 24h")
		return
	}
	since := s.deps.Now().Add(-d)
	heat, err := s.deps.Map.MapHeat(r.Context(), since)
	if err != nil {
		log.Printf("map: heat: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to load heat")
		return
	}
	// The live feed never publishes kills older than an hour, so only these
	// can be redelivered; the page uses them to dedupe against the counts.
	recentSince := s.deps.Now().Add(-time.Hour)
	if recentSince.Before(since) {
		recentSince = since
	}
	rk, err := s.deps.Map.MapRecent(r.Context(), recentSince)
	if err != nil {
		log.Printf("map: recent kills: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to load heat")
		return
	}
	recent := make([]mapRecentJSON, 0, len(rk))
	for _, k := range rk {
		recent = append(recent, mapRecentJSON{k.ID, k.SystemID, k.Time.UTC().Format(time.RFC3339), k.Ganked})
	}
	systems := make([]mapHeatSystemJSON, 0, len(heat))
	for _, h := range heat {
		systems = append(systems, mapHeatSystemJSON{h.SystemID, h.Kills, h.Ganks})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"window":  window,
		"since":   since.UTC().Format(time.RFC3339),
		"systems": systems,
		// recent_since is when "recent" starts; kills newer than it that are
		// missing from it arrived after the query ran.
		"recent_since": recentSince.UTC().Format(time.RFC3339),
		"recent":       recent,
	})
}

func (s *Server) handleMapSystemKills(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 32)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid system id")
		return
	}
	// The last 24 hours, or a History range (?from=&to=) with its
	// corporation and alliance filter.
	since, until := s.deps.Now().Add(-systemKillsWindow), s.deps.Now().Add(time.Minute)
	var filter store.KillFilter
	if q := r.URL.Query(); q.Has("from") || q.Has("to") {
		if since, until, _, err = parseHistoryRange(q, s.deps.Now()); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if filter, err = parseKillFilter(q); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	kms, err := s.deps.Map.SystemKills(r.Context(), int32(id), since, until, filter, systemKillsLimit)
	if err != nil {
		log.Printf("map: system kills: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to load kills")
		return
	}
	kills := s.deps.KillNamer.Name(r.Context(), kms)
	if kills == nil {
		kills = []killfeed.Kill{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"kills": kills})
}

// entitySearchLimit is the most corporations and alliances one search lists.
const entitySearchLimit = 10

type entityMatchJSON struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// handleMapEntities finds corporations and alliances by name for the History
// filter: ?q= lists the cached ones whose name starts with it; with
// ?exact=1, when none is called exactly that, ESI is asked for the exact name
// too (a corporation or alliance this server has not cached yet).
func (s *Server) handleMapEntities(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) > 100 {
		writeError(w, http.StatusBadRequest, "name too long")
		return
	}
	out := []entityMatchJSON{}
	if q == "" {
		writeJSON(w, http.StatusOK, map[string]any{"entities": out})
		return
	}
	matches, err := s.deps.Map.SearchEntities(r.Context(), q, entitySearchLimit)
	if err != nil {
		log.Printf("map: entity search: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to search")
		return
	}
	exact := false
	for _, m := range matches {
		out = append(out, entityMatchJSON{m.ID, m.Name, m.Kind})
		exact = exact || strings.EqualFold(m.Name, q)
	}
	if !exact && r.URL.Query().Get("exact") == "1" && s.deps.FindEntities != nil {
		found, err := s.deps.FindEntities(r.Context(), q)
		if err != nil {
			log.Printf("map: entity lookup: %v", err)
		}
		var add []entityMatchJSON
		for _, m := range found {
			if !slices.ContainsFunc(out, func(o entityMatchJSON) bool { return o.ID == m.ID }) {
				add = append(add, entityMatchJSON{m.ID, m.Name, m.Kind})
			}
		}
		out = append(add, out...)
	}
	writeJSON(w, http.StatusOK, map[string]any{"entities": out})
}

// handleMapStream is the SSE stream of live kills on the map. It ends when
// the feed drops the subscription (too slow, or shutdown) or the caller loses
// lookup access (checked on each ping); the page reconnects.
func (s *Server) handleMapStream(w http.ResponseWriter, r *http.Request) {
	sub := s.deps.KillFeed.Subscribe()
	defer sub.Close()

	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if _, err := fmt.Fprint(w, ": open\n\n"); err != nil {
		return
	}
	if err := rc.Flush(); err != nil {
		return
	}
	interval := s.deps.StreamPing
	if interval <= 0 {
		interval = pingInterval
	}
	ping := time.NewTicker(interval)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			// The page may have lost access since the stream opened.
			if !s.stillAllowed(r, PermLookup) {
				return
			}
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
		case k, ok := <-sub.Events():
			if !ok {
				return
			}
			data, err := json.Marshal(k)
			if err != nil {
				log.Printf("map stream: encode: %v", err)
				continue
			}
			if _, err := fmt.Fprintf(w, "event: kill\ndata: %s\n\n", data); err != nil {
				return
			}
		}
		if err := rc.Flush(); err != nil {
			return
		}
	}
}
