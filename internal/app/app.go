// Package app wires the services together and runs them until ctx ends.
package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/Coop25/eve-threat-server/internal/config"
	"github.com/Coop25/eve-threat-server/internal/esi"
	"github.com/Coop25/eve-threat-server/internal/live"
	"github.com/Coop25/eve-threat-server/internal/scan"
	"github.com/Coop25/eve-threat-server/internal/staticdata"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/web"
	"github.com/Coop25/eve-threat-server/static"
)

const (
	shutdownTimeout = 30 * time.Second
	// rescoreDebounce is the live re-score window per card.
	rescoreDebounce = 2 * time.Second
)

// Run connects to the database, migrates it and serves HTTP until ctx is
// cancelled, then shuts down gracefully.
func Run(ctx context.Context, cfg config.Config, version string) error {
	st, err := store.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}

	snap, err := staticdata.NewSnapshot(ctx, st)
	if err != nil {
		return err
	}
	ua := "eve-threat-server/" + version + " (+https://github.com/Coop25/eve-threat-server)"
	cards := scan.NewService(esi.NewResolver(esi.NewClient("", ua, nil), st, nil), st, snap, nil)
	hub := live.NewHub(cards, rescoreDebounce, cfg.CardTTL, live.Clock{})
	defer hub.Close()

	deps := webDeps(cfg, st)
	deps.Hub = hub
	deps.Systems = func() web.SystemIndex { return snap }
	deps.OnUserRemoved = hub.CloseUser
	deps.OnUserAccessChanged = hub.CloseUser
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           web.NewServer(deps),
		ReadHeaderTimeout: 10 * time.Second,
	}
	// Open streams never go idle; closing them lets Shutdown finish.
	srv.RegisterOnShutdown(hub.Close)
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Printf("eve-threat-server %s listening on %s", version, cfg.Addr)

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
	}
	shutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}

// webDeps builds the web server's dependencies from the configuration.
func webDeps(cfg config.Config, st *store.Store) web.Deps {
	redirect := cfg.DiscordRedirectURL
	if redirect == "" && cfg.PublicBaseURL != "" {
		redirect = strings.TrimRight(cfg.PublicBaseURL, "/") + "/auth/callback"
	}
	return web.Deps{
		DB:            st,
		Users:         st,
		Static:        static.FS,
		Sessions:      st,
		Tokens:        st,
		Health:        st,
		PublicBaseURL: cfg.PublicBaseURL,
		CardTTL:       cfg.CardTTL,
		Auth: web.AuthConfig{
			ClientID:          cfg.DiscordClientID,
			ClientSecret:      cfg.DiscordClientSecret,
			RedirectURL:       redirect,
			SessionSecret:     cfg.SessionSecret,
			SuperAdminUserIDs: cfg.SuperAdminUserIDs,
			CookieSecure:      cfg.CookieSecure,
			TrustedProxies:    trustedProxies(cfg.TrustedProxies),
			ClientIPHeader:    cfg.ClientIPHeader,
		},
	}
}

// trustedProxies parses CIDRs or bare IPs; invalid entries are logged and skipped.
func trustedProxies(entries []string) []netip.Prefix {
	var out []netip.Prefix
	for _, e := range entries {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		if p, err := netip.ParsePrefix(e); err == nil {
			out = append(out, p)
		} else if a, err := netip.ParseAddr(e); err == nil {
			out = append(out, netip.PrefixFrom(a, a.BitLen()))
		} else {
			log.Printf("ignoring invalid ETS_TRUSTED_PROXIES entry %q", e)
		}
	}
	return out
}
