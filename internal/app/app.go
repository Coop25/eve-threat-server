// Package app wires the services together and runs them until ctx ends.
package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/Coop25/eve-threat-server/internal/config"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/web"
	"github.com/Coop25/eve-threat-server/static"
)

const shutdownTimeout = 30 * time.Second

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

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           web.NewServer(webDeps(cfg, st)),
		ReadHeaderTimeout: 10 * time.Second,
	}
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
		DB:     st,
		Users:  st,
		Static: static.FS,
		Auth: web.AuthConfig{
			ClientID:          cfg.DiscordClientID,
			ClientSecret:      cfg.DiscordClientSecret,
			RedirectURL:       redirect,
			SessionSecret:     cfg.SessionSecret,
			SuperAdminUserIDs: cfg.SuperAdminUserIDs,
			CookieSecure:      cfg.CookieSecure,
		},
	}
}
