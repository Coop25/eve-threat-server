package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Character is a cached EVE character with its last known affiliation.
// AllianceID is 0 when the corporation is in no alliance.
type Character struct {
	ID                   int64
	Name                 string
	CorporationID        int64
	AllianceID           int64
	AffiliationCheckedAt time.Time
}

// CachedCharacters returns cached characters keyed by lowercased name.
func (s *Store) CachedCharacters(ctx context.Context, lowerNames []string) (map[string]Character, error) {
	out := make(map[string]Character, len(lowerNames))
	if len(lowerNames) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, name_lower, corporation_id, alliance_id, affiliation_checked_at
		FROM characters WHERE name_lower = ANY($1)`, lowerNames)
	if err != nil {
		return nil, fmt.Errorf("query characters: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var c Character
		var lower string
		if err := rows.Scan(&c.ID, &c.Name, &lower, &c.CorporationID, &c.AllianceID, &c.AffiliationCheckedAt); err != nil {
			return nil, fmt.Errorf("scan character: %w", err)
		}
		out[lower] = c
	}
	return out, rows.Err()
}

// CharacterByID returns a cached character; ok is false when the cache does
// not know the ID.
func (s *Store) CharacterByID(ctx context.Context, id int64) (Character, bool, error) {
	var c Character
	err := s.pool.QueryRow(ctx, `
		SELECT id, name, corporation_id, alliance_id, affiliation_checked_at
		FROM characters WHERE id = $1`, id).Scan(&c.ID, &c.Name, &c.CorporationID, &c.AllianceID, &c.AffiliationCheckedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Character{}, false, nil
	}
	if err != nil {
		return Character{}, false, fmt.Errorf("query character %d: %w", id, err)
	}
	return c, true, nil
}

// SaveCharacters upserts characters by ID.
func (s *Store) SaveCharacters(ctx context.Context, cs []Character) error {
	if len(cs) == 0 {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, c := range cs {
		_, err := tx.Exec(ctx, `
			INSERT INTO characters (id, name, name_lower, corporation_id, alliance_id, affiliation_checked_at)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (id) DO UPDATE SET
				name = EXCLUDED.name, name_lower = EXCLUDED.name_lower,
				corporation_id = EXCLUDED.corporation_id, alliance_id = EXCLUDED.alliance_id,
				affiliation_checked_at = EXCLUDED.affiliation_checked_at`,
			c.ID, c.Name, strings.ToLower(c.Name), c.CorporationID, c.AllianceID, c.AffiliationCheckedAt)
		if err != nil {
			return fmt.Errorf("save character %d: %w", c.ID, err)
		}
	}
	return tx.Commit(ctx)
}

// SaveEntityNames upserts corporation and alliance names.
func (s *Store) SaveEntityNames(ctx context.Context, names map[int64]string) error {
	if len(names) == 0 {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for id, name := range names {
		if _, err := tx.Exec(ctx, `
			INSERT INTO entities (id, name, updated_at) VALUES ($1, $2, now())
			ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, updated_at = now()`, id, name); err != nil {
			return fmt.Errorf("save entity %d: %w", id, err)
		}
	}
	return tx.Commit(ctx)
}

// EntityNames returns the cached names for the given corporation/alliance IDs.
func (s *Store) EntityNames(ctx context.Context, ids []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT id, name FROM entities WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, fmt.Errorf("query entities: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("scan entity: %w", err)
		}
		out[id] = name
	}
	return out, rows.Err()
}

// KnownName returns the name this server has stored for a character,
// corporation or alliance ID; ok is false when it has none. Corporations and
// alliances share one table (EVE keeps their ID ranges apart).
func (s *Store) KnownName(ctx context.Context, kind string, id int64) (name string, ok bool, err error) {
	if kind == "character" {
		c, found, err := s.CharacterByID(ctx, id)
		return c.Name, found, err
	}
	if kind != "corporation" && kind != "alliance" {
		return "", false, nil
	}
	names, err := s.EntityNames(ctx, []int64{id})
	if err != nil {
		return "", false, err
	}
	name, ok = names[id]
	return name, ok, nil
}
