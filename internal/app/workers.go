package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/Coop25/eve-threat-server/internal/config"
	"github.com/Coop25/eve-threat-server/internal/ingest"
	"github.com/Coop25/eve-threat-server/internal/killfeed"
	"github.com/Coop25/eve-threat-server/internal/killmail"
	"github.com/Coop25/eve-threat-server/internal/live"
	"github.com/Coop25/eve-threat-server/internal/scan"
	"github.com/Coop25/eve-threat-server/internal/staticdata"
	"github.com/Coop25/eve-threat-server/internal/store"
	"github.com/Coop25/eve-threat-server/internal/zkill"
)

const (
	// staticEvery is how often EVE Ref static data is reloaded.
	staticEvery = 24 * time.Hour
	// staticRetry is the retry interval while there is no static data at all.
	staticRetry = 5 * time.Minute
	// staticHTTPTimeout bounds one static data download.
	staticHTTPTimeout = 10 * time.Minute
	retentionEvery    = 24 * time.Hour
	pruneEvery        = time.Hour
	// scanKeep is how long submitted scans are kept.
	scanKeep = 24 * time.Hour
)

// workers runs background jobs in an errgroup. A job's failure is logged and
// never cancels the group, so it cannot take the web server down.
type workers struct {
	g   *errgroup.Group
	ctx context.Context
}

// start runs fn once in the background.
func (w workers) start(name string, fn func(ctx context.Context) error) {
	w.g.Go(func() error {
		err := fn(w.ctx)
		switch {
		case w.ctx.Err() != nil:
		case errors.Is(err, zkill.ErrBanned):
			log.Printf("%s stopped: zKillboard refused this server (HTTP 403); all zKillboard traffic is off: %v", name, err)
		case err != nil:
			log.Printf("%s stopped: %v", name, err)
		default:
			log.Printf("%s finished", name)
		}
		return nil
	})
}

// every runs fn now and then every interval, logging failures.
func (w workers) every(name string, interval time.Duration, fn func(ctx context.Context) error) {
	w.start(name, func(ctx context.Context) error {
		for {
			if err := fn(ctx); err != nil && ctx.Err() == nil {
				log.Printf("%s failed: %v", name, err)
			}
			if err := sleep(ctx, interval); err != nil {
				return err
			}
		}
	})
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// staticHolder is the current static data snapshot, swapped atomically on
// every reload. It satisfies killmail.Static by reading the current one, so
// the backfill always classifies with the latest data.
type staticHolder struct {
	snap      atomic.Pointer[staticdata.Snapshot]
	ready     chan struct{} // closed once static data has been loaded
	readyOnce sync.Once
}

// newStaticHolder snapshots whatever static data the database already has.
func newStaticHolder(ctx context.Context, st *store.Store) (*staticHolder, error) {
	h := &staticHolder{ready: make(chan struct{})}
	if err := h.reload(ctx, st); err != nil {
		return nil, err
	}
	return h, nil
}

// reload snapshots the stored static data and swaps it in.
func (h *staticHolder) reload(ctx context.Context, st *store.Store) error {
	build, err := st.StaticBuild(ctx)
	if err != nil {
		return err
	}
	snap, err := staticdata.NewSnapshot(ctx, st)
	if err != nil {
		return err
	}
	h.snap.Store(snap)
	if build != "" {
		h.readyOnce.Do(func() { close(h.ready) })
	}
	return nil
}

func (h *staticHolder) Load() *staticdata.Snapshot { return h.snap.Load() }

func (h *staticHolder) hasData() bool {
	select {
	case <-h.ready:
		return true
	default:
		return false
	}
}

func (h *staticHolder) SystemSecurity(id int32) (float64, bool) { return h.Load().SystemSecurity(id) }
func (h *staticHolder) ShipGroup(typeID int32) (int32, bool)    { return h.Load().ShipGroup(typeID) }
func (h *staticHolder) ShipCategory(typeID int32) (int32, bool) { return h.Load().ShipCategory(typeID) }

// staticWait is how long refreshStatic sleeps before the next attempt: the
// short retry while there is no static data, or the map lacks system
// coordinates and the last load failed; otherwise the daily reload. Missing
// coordinates after a successful load mean the archive has none, which a
// retry will not fix.
func staticWait(hasData, coordsMissing, loadFailed bool) time.Duration {
	if !hasData || (coordsMissing && loadFailed) {
		return staticRetry
	}
	return staticEvery
}

// refreshStatic loads EVE Ref static data now and then daily, swapping the
// new snapshot into the holder and setSnap after each successful load. While
// the database has no static data at all it retries every few minutes.
func refreshStatic(ctx context.Context, st *store.Store, url string, h *staticHolder, setSnap func(*staticdata.Snapshot)) error {
	httpc := externalClient(staticHTTPTimeout)
	warnedNoCoords := false
	for {
		err := staticdata.Load(ctx, httpc, url, st)
		if err == nil {
			err = h.reload(ctx, st)
		}
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err == nil:
			setSnap(h.Load())
		case h.hasData():
			log.Printf("static data refresh failed, keeping the current data: %v", err)
		default:
			log.Printf("ERROR: no static data loaded (systems, ship types); scans cannot name systems and backfill is waiting. Retrying in %s: %v", staticRetry, err)
		}
		missing, merr := st.MapCoordsMissing(ctx)
		if merr != nil {
			log.Printf("could not check map coordinates, treating them as missing: %v", merr)
			missing = true
		}
		wait := staticWait(h.hasData(), missing, err != nil)
		if h.hasData() && missing {
			if err != nil {
				log.Printf("map coordinates not loaded yet; retrying static data in %s", wait)
			} else if !warnedNoCoords {
				warnedNoCoords = true
				log.Printf("WARN: the static archive has no 2D system positions; the galaxy map stays unavailable. Retrying with the daily reload")
			}
		}
		if err := sleep(ctx, wait); err != nil {
			return err
		}
	}
}

// startIngest starts live ingest, backfill and enrichment as configured,
// sharing one zKill client. None start while a zKillboard ban is recorded.
// It returns the enricher, or nil when enrichment is off.
func startIngest(ctx context.Context, w workers, cfg config.Config, st *store.Store, zc *zkill.Client, hub *live.Hub, static *staticHolder, feed *killfeed.Feed) (*ingest.Enricher, error) {
	status, err := st.IngestStatus(ctx)
	if err != nil {
		return nil, fmt.Errorf("read ingest status: %w", err)
	}
	if status.Banned {
		log.Printf("ERROR: a zKillboard ban is recorded (%s); live ingest, backfill and enrichment stay off until it is cleared", status.BanReason)
		return nil, nil
	}
	clock := ingest.Clock{Now: time.Now, Sleep: sleep}
	if cfg.IngestLive {
		l := ingest.NewLive(zc, st, func(km killmail.Killmail) {
			hub.KillCommitted(km)
			feed.Publish(km)
		}, clock)
		w.start("live ingest", l.Run)
	}
	if cfg.IngestBackfill {
		w.start("backfill", func(ctx context.Context) error {
			// Archive labels depend on ship and system data.
			select {
			case <-static.ready:
			case <-ctx.Done():
				return ctx.Err()
			}
			return ingest.NewBackfill(zc, st, static, clock, cfg.BackfillDays).Run(ctx)
		})
	}
	if !cfg.Enrichment {
		return nil, nil
	}
	enr := ingest.NewEnricher(zc, st, hub.CharactersEnriched)
	hub.SetOnCardBuilt(func(c scan.Card) { enr.Queue(c.Watch.Characters) })
	w.start("enrichment", enr.Run)
	return enr, nil
}
