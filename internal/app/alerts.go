package app

import (
	"context"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/Coop25/eve-threat-server/internal/alerts"
	"github.com/Coop25/eve-threat-server/internal/config"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/zkill"
)

// alertEvery is how often the alert watcher reads the ingest state.
const alertEvery = time.Minute

// startAlerts runs the Discord alert watcher (cfg.AlertWebhookURL is set).
func startAlerts(w workers, cfg config.Config, st *store.Store, zc *zkill.Client, m *appMetrics) {
	src := func(ctx context.Context) (alerts.State, error) {
		is, err := st.IngestStatus(ctx)
		if err != nil {
			return alerts.State{}, err
		}
		gaps, err := st.OpenGaps(ctx)
		if err != nil {
			return alerts.State{}, err
		}
		s := alerts.State{
			Banned: is.Banned, BanReason: is.BanReason,
			LiveOn: cfg.IngestLive, HasCheckpoint: is.HasCheckpoint,
		}
		if b, reason := zc.Banned(); b {
			s.Banned = true
			if reason != "" {
				s.BanReason = reason
			}
		}
		// A quiet feed (EVE downtime) commits no kills but still reaches
		// its head: either counts as progress.
		for _, t := range []*time.Time{is.LastSuccess, is.CaughtUpAt} {
			if t != nil && t.After(s.LastSuccess) {
				s.LastSuccess = *t
			}
		}
		for _, g := range gaps {
			s.Gaps = append(s.Gaps, alerts.Gap{ID: g.ID, Start: g.Start, End: g.End})
		}
		return s, nil
	}
	admin := ""
	if cfg.PublicBaseURL != "" {
		admin = strings.TrimRight(cfg.PublicBaseURL, "/") + "/admin"
	}
	watcher := alerts.NewWatcher(src, alerts.NewDiscord(cfg.AlertWebhookURL, &http.Client{}), alerts.Options{
		Stall: cfg.AlertStall, AdminURL: admin,
		OnSent: func(c string) { m.alertsSent.Inc(c) },
	})
	log.Printf("alerts: Discord webhook on (stall after %s)", cfg.AlertStall)
	w.every("alerts", alertEvery, watcher.Check)
}
