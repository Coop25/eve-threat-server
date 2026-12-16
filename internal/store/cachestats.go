package store

import (
	"context"
	"fmt"
	"time"
)

// Entity is a corporation or alliance name. Kind is "corporation",
// "alliance", or "" when the saver does not know.
type Entity struct {
	ID   int64
	Name string
	Kind string
}

// SaveEntities upserts corporation and alliance names. A save without a kind
// keeps the kind already stored.
func (s *Store) SaveEntities(ctx context.Context, es []Entity) error {
	if len(es) == 0 {
		return nil
	}
	ids := make([]int64, len(es))
	names := make([]string, len(es))
	kinds := make([]string, len(es))
	for i, e := range es {
		ids[i], names[i], kinds[i] = e.ID, e.Name, e.Kind
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO entities (id, name, kind, updated_at)
		SELECT id, name, kind, now() FROM unnest($1::bigint[], $2::text[], $3::text[]) AS u(id, name, kind)
		ON CONFLICT (id) DO UPDATE SET
			name = EXCLUDED.name, updated_at = now(),
			kind = CASE WHEN EXCLUDED.kind <> '' THEN EXCLUDED.kind ELSE entities.kind END`, ids, names, kinds); err != nil {
		return fmt.Errorf("save entities: %w", err)
	}
	return nil
}

// CacheCounts is how many names the caches hold.
type CacheCounts struct {
	Characters, Corporations, Alliances int64
	// Unclassified is corporations and alliances not known to be either.
	Unclassified int64
}

// CacheCounts counts the cached capsuleers, corporations and alliances.
func (s *Store) CacheCounts(ctx context.Context) (CacheCounts, error) {
	var c CacheCounts
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM characters`).Scan(&c.Characters); err != nil {
		return c, fmt.Errorf("count characters: %w", err)
	}
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE kind = 'corporation'), count(*) FILTER (WHERE kind = 'alliance'),
		       count(*) FILTER (WHERE kind NOT IN ('corporation', 'alliance'))
		  FROM entities`).Scan(&c.Corporations, &c.Alliances, &c.Unclassified); err != nil {
		return c, fmt.Errorf("count entities: %w", err)
	}
	return c, nil
}

// KillmailStats describes the stored killmails and the database.
type KillmailStats struct {
	// Estimate is Postgres's estimate of the killmail count (exact counts of
	// a year of kills are slow); 0 before the table was first analysed.
	Estimate int64
	// Since is the exact number of kills since the time asked about.
	Since int64
	// Oldest is the oldest kill kept; HasOldest is false with none stored.
	Oldest    time.Time
	HasOldest bool
	// DBBytes is the database's size on disk.
	DBBytes int64
}

// KillmailStats reports the stored killmails (all cheap: an estimate, index
// range scans) and the database size.
func (s *Store) KillmailStats(ctx context.Context, since time.Time) (KillmailStats, error) {
	var st KillmailStats
	var est float64
	if err := s.pool.QueryRow(ctx, `
		SELECT coalesce((SELECT reltuples FROM pg_class WHERE oid = 'killmails'::regclass), 0)`).Scan(&est); err != nil {
		return st, fmt.Errorf("killmail estimate: %w", err)
	}
	if est > 0 {
		st.Estimate = int64(est)
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM killmails WHERE killmail_time >= $1`, since).Scan(&st.Since); err != nil {
		return st, fmt.Errorf("recent killmails: %w", err)
	}
	var oldest *time.Time
	if err := s.pool.QueryRow(ctx, `SELECT min(killmail_time) FROM killmails`).Scan(&oldest); err != nil {
		return st, fmt.Errorf("oldest killmail: %w", err)
	}
	if oldest != nil {
		st.Oldest, st.HasOldest = *oldest, true
	}
	if err := s.pool.QueryRow(ctx, `SELECT pg_database_size(current_database())`).Scan(&st.DBBytes); err != nil {
		return st, fmt.Errorf("database size: %w", err)
	}
	return st, nil
}
