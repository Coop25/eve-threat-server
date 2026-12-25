// Package app wires the services together and runs them until ctx ends.
package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/Coop25/eve-threat-server/internal/config"
	"github.com/Coop25/eve-threat-server/internal/esi"
	"github.com/Coop25/eve-threat-server/internal/ingest"
	"github.com/Coop25/eve-threat-server/internal/killfeed"
	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/live"
	"github.com/Coop25/eve-threat-server/internal/scan"
	"github.com/Coop25/eve-threat-server/internal/standings"
	"github.com/Coop25/eve-threat-server/internal/staticdata"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/threat"
	"github.com/Coop25/eve-threat-server/internal/trustedproxy"
	"github.com/Coop25/eve-threat-server/internal/web"
	"github.com/Coop25/eve-threat-server/internal/zkill"
	"github.com/Coop25/eve-threat-server/static"
)

const (
	shutdownTimeout = 30 * time.Second
	// rescoreDebounce is the live re-score window per card.
	rescoreDebounce = 2 * time.Second
	// esiTimeout bounds one ESI request.
	esiTimeout = 30 * time.Second
	// feedNameGather is how long the kill feed waits for more kills so one
	// ESI name lookup covers them; feedNameTimeout bounds that lookup (kills
	// then go out with the names already cached).
	feedNameGather  = 2 * time.Second
	feedNameTimeout = 5 * time.Second
)

// Options override where the app listens and which external services it
// talks to. The zero value is production: listen on cfg.Addr (and
// cfg.LocalAddr when set) and use the real R2Z2, zKillboard and ESI.
type Options struct {
	// Listener replaces listening on cfg.Addr.
	Listener net.Listener
	// LocalListener replaces listening on cfg.LocalAddr and enables the LAN
	// listener even when cfg.LocalAddr is empty.
	LocalListener net.Listener
	// MetricsListener replaces listening on cfg.MetricsAddr and enables the
	// metrics listener even when cfg.MetricsAddr is empty.
	MetricsListener net.Listener
	// Base URLs of R2Z2, the zKillboard query API and ESI ("" = the real one).
	R2Z2BaseURL, ZkillAPIBaseURL, ESIBaseURL string
}

// UserAgent is the outbound User-Agent for every external service.
func UserAgent(version string) string {
	return "eve-threat-server/" + version + " (+https://github.com/Coop25/eve-threat-server)"
}

// Run connects to the database, migrates it, starts the background workers
// and serves HTTP until ctx is cancelled, then shuts everything down
// gracefully. It returns an error only when startup fails or a listener
// stops unexpectedly; a background worker's failure is logged instead.
func Run(ctx context.Context, cfg config.Config, version string, opts Options) error {
	st, err := store.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	// Without live ingest, recent kills are missing: coverage must say so.
	st.SetLiveIngestEnabled(cfg.IngestLive)

	ua := UserAgent(version)
	staticdata.UserAgent = ua
	static, err := newStaticHolder(ctx, st)
	if err != nil {
		return err
	}
	m := newMetrics(version)
	ec := esi.NewClient(opts.ESIBaseURL, ua, externalClient(esiTimeout))
	ec.Observe = m.esiObserve
	cards := scan.NewService(esi.NewResolver(ec, st, nil), st, static.Load(), nil)
	cards.SetOnCardScored(m.cardScored)
	feedNames := esi.NewFeedNames(ec, st)
	hub := live.NewHub(scorer{cards, st, feedNames, static.Load}, rescoreDebounce, cfg.CardTTL, live.Clock{})
	defer hub.Close()
	zc := zkill.NewClient(zkill.Options{
		BaseR2Z2: opts.R2Z2BaseURL, BaseAPI: opts.ZkillAPIBaseURL, UserAgent: ua,
		R2Z2RPS: cfg.R2Z2RPS, APIInterval: cfg.ZkillAPIInterval,
		// No overall timeout: R2Z2 day files are long streamed downloads.
		// The zkill client bounds each request itself (30s per small
		// request, 60s without bytes on a day file).
		HTTP:    externalClient(0),
		Observe: m.zkillObserve,
	})

	g, gctx := errgroup.WithContext(ctx)
	w := workers{g: g, ctx: gctx}
	mapSet := &mapSystemSet{}
	if err := mapSet.rebuild(ctx, st); err != nil {
		log.Printf("map systems not loaded yet: %v", err)
	}
	feed := killfeed.New(newKillNamer(st, static.Load), mapSet.has, time.Now)
	feed.SetFiller(feedNames, feedNameGather, feedNameTimeout)
	w.start("kill feed", feed.Run)
	w.start("static data", func(ctx context.Context) error {
		return refreshStatic(ctx, st, cfg.StaticDataURL, static, func(snap *staticdata.Snapshot) {
			cards.SetSnapshot(snap)
			if err := mapSet.rebuild(ctx, st); err != nil {
				log.Printf("map systems reload failed: %v", err)
			}
		})
	})
	w.every("retention", retentionEvery, func(ctx context.Context) error {
		n, err := ingest.RunRetention(ctx, st, cfg.RetentionDays, time.Now())
		if err == nil && n > 0 {
			log.Printf("retention: deleted %d killmails", n)
		}
		return err
	})
	w.every("label quality", labelQualityEvery, func(ctx context.Context) error {
		return refreshLabelQuality(ctx, st, applyLabelQuality(cards.SetLabelQuality, hub.RescoreAll), time.Now())
	})
	w.every("scan pruning", pruneEvery, func(ctx context.Context) error {
		return st.PruneScans(ctx, time.Now().Add(-scanKeep))
	})
	var refresher *esi.Refresher
	if cfg.AffiliationRefresh {
		refresher = esi.NewRefresher(ec, st, esi.RefreshOptions{
			Batch: cfg.AffiliationBatch, MinWait: cfg.AffiliationWaitMin, MaxWait: cfg.AffiliationWaitMax,
			RefreshAfter: cfg.AffiliationRefreshAfter,
		})
		w.start("affiliation refresh", refresher.Run)
	}
	enr, err := startIngest(ctx, w, cfg, st, zc, hub, static, feed)
	if err != nil {
		return stopAll(w, err)
	}
	m.addGauges(st, zc, ec, hub, func() *ingest.Enricher { return enr })
	if cfg.AlertWebhookURL != "" {
		startAlerts(w, cfg, st, zc, m)
	}

	deps, err := webDeps(cfg, st)
	if err != nil {
		return stopAll(w, err)
	}
	deps.Hub = hub
	deps.Breakdowns = cards
	deps.Lookup = ec.LookupID
	deps.FindEntities = func(ctx context.Context, name string) ([]store.EntityMatch, error) {
		found, err := ec.LookupEntities(ctx, name)
		out := make([]store.EntityMatch, 0, len(found))
		for _, e := range found {
			out = append(out, store.EntityMatch{ID: e.ID, Name: e.Name, Kind: e.Kind})
		}
		return out, err
	}
	deps.Names = st
	deps.LabelQuality = cards.LabelQuality
	deps.Systems = func() web.SystemIndex { return static.Load() }
	deps.OnUserRemoved = hub.CloseUser
	deps.OnUserAccessChanged = hub.CloseUser
	deps.ZKill = zc
	deps.KillFeed = feed
	deps.Map = st
	deps.Kills = st
	deps.Activity = st
	deps.KillNamer = newKillNamer(st, static.Load)
	deps.FeedNames = feedNames
	deps.ESI = ec
	if refresher != nil {
		deps.Affiliations = refresher
	}
	if enr != nil {
		deps.Enricher = enr
	}
	handler := web.NewServer(deps)

	var servers []*http.Server
	serve := func(name string, l net.Listener, h http.Handler) {
		srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
		// Open streams never go idle; closing them lets Shutdown finish.
		srv.RegisterOnShutdown(hub.Close)
		servers = append(servers, srv)
		log.Printf("eve-threat-server %s: %s listening on %s", version, name, l.Addr())
		g.Go(func() error {
			if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
				return fmt.Errorf("%s listener: %w", name, err)
			}
			return nil
		})
	}
	pub, err := listener(opts.Listener, cfg.Addr)
	if err != nil {
		return stopAll(w, err)
	}
	var local net.Listener
	if opts.LocalListener != nil || cfg.LocalAddr != "" {
		if local, err = listener(opts.LocalListener, cfg.LocalAddr); err != nil {
			_ = pub.Close()
			return stopAll(w, err)
		}
	}
	var mtr net.Listener
	if opts.MetricsListener != nil || cfg.MetricsAddr != "" {
		if mtr, err = listener(opts.MetricsListener, cfg.MetricsAddr); err != nil {
			_ = pub.Close()
			if local != nil {
				_ = local.Close()
			}
			return stopAll(w, err)
		}
	}
	serve("public", pub, handler)
	if mtr != nil {
		serve("metrics", mtr, m.handler())
	}
	if local != nil {
		log.Printf("LAN listener on %s accepts plain HTTP for direct access only: never port-forward it or put it behind a proxy", local.Addr())
		serve("LAN", local, web.MarkLocal(handler))
	}

	<-gctx.Done() // ctx cancelled or a listener failed
	shutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	for _, srv := range servers {
		if err := srv.Shutdown(shutCtx); err != nil {
			log.Printf("shutdown: %v", err)
			_ = srv.Close()
		}
	}
	return g.Wait()
}

// stopAll cancels the started workers after a startup failure.
func stopAll(w workers, err error) error {
	w.g.Go(func() error { return err }) // cancels the group's context
	_ = w.g.Wait()
	return err
}

// listener returns l when set, otherwise listens on addr. It never returns
// a nil listener without an error.
func listener(l net.Listener, addr string) (net.Listener, error) {
	if l != nil {
		return l, nil
	}
	if addr == "" {
		return nil, errors.New("no listen address (set ETS_ADDR)")
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", addr, err)
	}
	return l, nil
}

// webDeps builds the web server's dependencies from the configuration.
func webDeps(cfg config.Config, st *store.Store) (web.Deps, error) {
	trusted, err := trustedproxy.Parse(cfg.TrustedProxies)
	if err != nil {
		return web.Deps{}, fmt.Errorf("ETS_TRUSTED_PROXIES: %w", err)
	}
	redirect := cfg.DiscordRedirectURL
	if redirect == "" && cfg.PublicBaseURL != "" {
		redirect = strings.TrimRight(cfg.PublicBaseURL, "/") + "/auth/callback"
	}
	eveRedirect := cfg.EVERedirectURL
	if eveRedirect == "" && cfg.PublicBaseURL != "" {
		eveRedirect = strings.TrimRight(cfg.PublicBaseURL, "/") + "/auth/eve/callback"
	}
	return web.Deps{
		DB:            st,
		Users:         st,
		Static:        static.FS,
		Sessions:      st,
		Tokens:        st,
		Health:        st,
		Standings:     st,
		Lists:         standings.NewCache(st).ListsFor,
		PublicBaseURL: cfg.PublicBaseURL,
		CardTTL:       cfg.CardTTL,
		ScanLimits:    scan.Limits{MaxLines: cfg.ScanMaxLines, MaxBytes: cfg.ScanMaxBytes},
		Auth: web.AuthConfig{
			ClientID:          cfg.DiscordClientID,
			ClientSecret:      cfg.DiscordClientSecret,
			RedirectURL:       redirect,
			EVEClientID:       cfg.EVEClientID,
			EVEClientSecret:   cfg.EVEClientSecret,
			EVERedirectURL:    eveRedirect,
			SessionSecret:     cfg.SessionSecret,
			SuperAdminUserIDs: cfg.SuperAdminUserIDs,
			CookieSecure:      cfg.CookieSecure,
			TrustedProxies:    trusted,
			ClientIPHeader:    cfg.ClientIPHeader,
		},
	}, nil
}

// scorer is the hub's live.Scorer: a *scan.Service whose NewStream returns
// the stream as a live.CardStream.
type scorer struct {
	*scan.Service
	names nameSource
	// fill caches the names of a kill's capsuleers that are not yet known.
	fill killfeed.Filler
	snap func() *staticdata.Snapshot
}

// KillHere implements live.Scorer.
func (s scorer) KillHere(ctx context.Context, km killmail.Killmail) (scan.KillHere, []store.Character) {
	if ctx.Err() != nil {
		return scan.NewKillHere(km, nil, s.snap()) // it waited too long for its turn
	}
	named := km // only the attackers that will be shown need a name
	named.Attackers = scan.KillersOf(km)
	// Its own limit, so that cached names are still read when ESI is slow.
	fctx, cancel := context.WithTimeout(ctx, feedNameTimeout)
	defer cancel()
	s.fill.Fill(fctx, []killmail.Killmail{named})
	ids := []int64{km.Victim.CharacterID}
	for _, a := range named.Attackers {
		ids = append(ids, a.CharacterID)
	}
	names, err := s.names.CharacterNames(ctx, ids)
	if err != nil {
		log.Printf("kill here: names: %v", err)
	}
	return scan.NewKillHere(km, names, s.snap())
}

func (s scorer) NewStream(names []string, systemID int32, set threat.Settings, base *scan.Card) live.CardStream {
	return s.Service.NewStream(names, systemID, set, base)
}
