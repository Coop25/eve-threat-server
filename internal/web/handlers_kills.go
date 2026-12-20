package web

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Coop25/eve-threat-server/internal/killfeed"
)

const (
	// feedListLimit is how many of today's kills the page starts with.
	feedListLimit = 300
	// feedTopGroups is how many ship groups the "lost most" chart shows.
	feedTopGroups = 6
	// feedRecentWindow matches the live feed's oldest publishable kill: only
	// kills this recent can be delivered again by the stream.
	feedRecentWindow = time.Hour
	// maxWarSystems is how many systems war mode may watch.
	maxWarSystems = 20
	// wormholeSystemMin is the first wormhole system ID; known space is below.
	wormholeSystemMin = 31000000
)

// parseWarSystems reads ?systems=ID,… (war mode): nil when it is absent, else
// 1 to maxWarSystems distinct known-space system IDs.
func parseWarSystems(q url.Values) ([]int32, error) {
	if !q.Has("systems") {
		return nil, nil
	}
	var out []int32
	for part := range strings.SplitSeq(q.Get("systems"), ",") {
		id, err := strconv.ParseInt(part, 10, 32)
		if err != nil || id <= 0 || id >= wormholeSystemMin {
			return nil, errors.New("systems must be known-space system IDs")
		}
		if !slices.Contains(out, int32(id)) {
			out = append(out, int32(id))
		}
		if len(out) > maxWarSystems {
			return nil, fmt.Errorf("at most %d systems", maxWarSystems)
		}
	}
	return out, nil
}

type feedHourJSON struct {
	Kills int     `json:"kills"`
	ISK   float64 `json:"isk"`
}

type feedGroupJSON struct {
	Name  string `json:"name"`
	Kills int    `json:"kills"`
}

type feedRecentJSON struct {
	ID     int64   `json:"killmail_id"`
	Time   string  `json:"time"`
	Value  float64 `json:"total_value"`
	Ganked bool    `json:"ganked"`
	Group  string  `json:"ship_group"`
}

func (s *Server) handleKillsPage(w http.ResponseWriter, r *http.Request) {
	s.serveStatic(w, "kills.html", "text/html; charset=utf-8")
}

// handleKillsToday serves today's (UTC) kill feed: totals, hourly buckets, top
// ship groups lost, the biggest kill, the newest kills, and the last hour's
// kills so the page can apply repeat deliveries from the stream as changes.
// ?systems= narrows all of it to those systems (war mode).
func (s *Server) handleKillsToday(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	systems, err := parseWarSystems(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	now := s.deps.Now().UTC()
	day := now.Truncate(24 * time.Hour)
	fail := func(what string, err error) {
		log.Printf("kills: %s: %v", what, err)
		writeError(w, http.StatusInternalServerError, "failed to load kills")
	}
	stats, err := s.deps.Kills.KillDayStats(ctx, day, feedTopGroups, systems)
	if err != nil {
		fail("stats", err)
		return
	}
	kms, err := s.deps.Kills.FeedKills(ctx, day, feedListLimit, systems)
	if err != nil {
		fail("list", err)
		return
	}
	big, err := s.deps.Kills.BiggestKill(ctx, day, systems)
	if err != nil {
		fail("biggest", err)
		return
	}
	recentSince := now.Add(-feedRecentWindow)
	if recentSince.Before(day) {
		recentSince = day
	}
	rk, err := s.deps.Kills.FeedRecent(ctx, recentSince, systems)
	if err != nil {
		fail("recent", err)
		return
	}

	// Name the list and the biggest kill in one batch.
	if big != nil {
		kms = append(kms, *big)
	}
	named := s.deps.KillNamer.Name(ctx, kms)
	var biggest *killfeed.Kill
	if big != nil && len(named) > 0 {
		biggest = &named[len(named)-1]
		named = named[:len(named)-1]
	}
	if named == nil {
		named = []killfeed.Kill{}
	}

	hours := make([]feedHourJSON, 24)
	for i, h := range stats.Hours {
		hours[i] = feedHourJSON{h.Kills, h.ISK}
	}
	groups := make([]feedGroupJSON, 0, len(stats.Groups))
	for _, g := range stats.Groups {
		groups = append(groups, feedGroupJSON{g.Name, g.Kills})
	}
	recent := make([]feedRecentJSON, 0, len(rk))
	for _, k := range rk {
		recent = append(recent, feedRecentJSON{k.ID, k.Time.UTC().Format(time.RFC3339), k.Value, k.Ganked, k.Group})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"day_start": day.Format(time.RFC3339),
		"totals":    map[string]any{"kills": stats.Kills, "ganks": stats.Ganks, "isk": stats.ISK},
		"hours":     hours,
		"groups":    groups,
		"biggest":   biggest,
		"kills":     named,
		// recent_since is when "recent" starts; a streamed kill newer than it
		// and missing from "recent" arrived after this query.
		"recent_since": recentSince.Format(time.RFC3339),
		"recent":       recent,
	})
}
