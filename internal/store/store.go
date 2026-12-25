// Package store is the Postgres access layer.
package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coop25/eve-threat-server/internal/dbschema"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store wraps the connection pool.
type Store struct {
	pool    *pgxpool.Pool
	hooks   userHooks
	liveOff atomic.Bool // live ingest is not running in this process
}

// querier runs reads on the pool or inside a transaction.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// New connects to Postgres.
func New(ctx context.Context, url string) (*Store, error) {
	return newWithParams(ctx, url, nil)
}

func newWithParams(ctx context.Context, url string, params map[string]string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	for k, v := range params {
		cfg.ConnConfig.RuntimeParams[k] = v
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect database: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	st := &Store{pool: pool}
	st.registerSessionHooks()
	st.registerTokenHooks()
	return st, nil
}

// Close releases the pool.
func (s *Store) Close() { s.pool.Close() }

// Ping checks database connectivity.
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// Pool exposes the pool to sibling files in this package's callers that need
// raw queries (tests, migrations).
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// Migrate applies every embedded migration in name order.
func (s *Store) Migrate(ctx context.Context) error {
	names, err := dbschema.Names()
	if err != nil {
		return err
	}
	return dbschema.Apply(ctx, s.pool, names...)
}

// NewTestStore returns a Store bound to a fresh, fully migrated schema
// (ets_test_<random>) on ETS_TEST_DATABASE_URL, dropped on cleanup. The test
// is skipped when the variable is unset.
func NewTestStore(t testing.TB) *Store {
	t.Helper()
	url := os.Getenv("ETS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("ETS_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()

	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	schema := "ets_test_" + hex.EncodeToString(b[:])

	admin, err := New(ctx, url)
	if err != nil {
		t.Fatalf("connect test database: %v", err)
	}
	if _, err := admin.pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		admin.Close()
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.pool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		admin.Close()
	})

	s, err := newWithParams(ctx, url, map[string]string{"search_path": schema})
	if err != nil {
		t.Fatalf("connect test store: %v", err)
	}
	t.Cleanup(s.Close)
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return s
}
