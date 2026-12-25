package store

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMigrateIdempotent(t *testing.T) {
	s := NewTestStore(t)
	ctx := context.Background()
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("first migrate: %v", err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	var n int
	if err := s.Pool().QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n < 1 {
		t.Fatalf("expected recorded migrations, got %d", n)
	}
}

func TestPing(t *testing.T) {
	s := NewTestStore(t)
	if err := s.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestPoolConfig(t *testing.T) {
	const url = "postgres://u:p@localhost:5432/db?sslmode=disable"
	def, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	more := def.MaxConns + 1 // pgx's own default follows the CPUs
	for _, c := range []struct {
		url       string
		min, want int32
	}{
		{url, more, more},
		{url, 1, def.MaxConns},
		{url, minPoolConns, max(def.MaxConns, 8)},
		{url + "&pool_max_conns=3", more, 3},
		{url + "&pool_max_conns=400", more, 400},
		{"host=localhost dbname=db", more, more},
		{"host=localhost dbname=db pool_max_conns=2", more, 2},
	} {
		cfg, err := poolConfig(c.url, c.min)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.MaxConns != c.want {
			t.Errorf("%s, at least %d: %d connections, want %d", c.url, c.min, cfg.MaxConns, c.want)
		}
		if _, sent := cfg.ConnConfig.RuntimeParams["pool_max_conns"]; sent {
			t.Errorf("%s: pool_max_conns would be sent to Postgres", c.url)
		}
	}
	if _, err := poolConfig("postgres://%zz", 1); err == nil {
		t.Error("a bad URL was accepted")
	}
}
