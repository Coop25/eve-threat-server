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

// AddCharacters inserts characters the cache does not know yet, in one
// statement; a character already cached is left as it is (its name and
// affiliation may be fresher than the caller's).
func (s *Store) AddCharacters(ctx context.Context, cs []Character) error {
	if len(cs) == 0 {
		return nil
	}
	ids := make([]int64, len(cs))
	names := make([]string, len(cs))
	lowers := make([]string, len(cs))
	corps := make([]int64, len(cs))
	alliances := make([]int64, len(cs))
	checked := make([]time.Time, len(cs))
	for i, c := range cs {
		ids[i], names[i], lowers[i] = c.ID, c.Name, strings.ToLower(c.Name)
		corps[i], alliances[i], checked[i] = c.CorporationID, c.AllianceID, c.AffiliationCheckedAt
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO characters (id, name, name_lower, corporation_id, alliance_id, affiliation_checked_at)
		SELECT * FROM unnest($1::bigint[], $2::text[], $3::text[], $4::bigint[], $5::bigint[], $6::timestamptz[])
		ON CONFLICT (id) DO NOTHING`, ids, names, lowers, corps, alliances, checked); err != nil {
		return fmt.Errorf("add characters: %w", err)
	}
	return nil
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

// CheckedCharacter is a cached character's ID and when its affiliation was
// last checked.
type CheckedCharacter struct {
	ID        int64
	CheckedAt time.Time
}

// OldestCharacters returns up to limit cached characters whose affiliation
// was last checked before the cutoff, the longest ago first.
func (s *Store) OldestCharacters(ctx context.Context, before time.Time, limit int) ([]CheckedCharacter, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, affiliation_checked_at FROM characters WHERE affiliation_checked_at < $1
		ORDER BY affiliation_checked_at LIMIT $2`, before, limit)
	if err != nil {
		return nil, fmt.Errorf("oldest characters: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[CheckedCharacter])
}

// AffiliationUpdate is a character's corporation and alliance from ESI.
type AffiliationUpdate struct {
	ID, CorporationID, AllianceID int64
}

// SaveAffiliations records an affiliation check made at: the characters in
// got move to their corporation and alliance, and every character in asked
// is marked checked, so one ESI did not answer for is not asked again at
// once. A character checked after at (a newer killmail) is left alone.
func (s *Store) SaveAffiliations(ctx context.Context, asked []int64, got []AffiliationUpdate, at time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if len(got) > 0 {
		ids := make([]int64, len(got))
		corps := make([]int64, len(got))
		alliances := make([]int64, len(got))
		ats := make([]time.Time, len(got))
		for i, a := range got {
			ids[i], corps[i], alliances[i], ats[i] = a.ID, a.CorporationID, a.AllianceID, at
		}
		if _, err := tx.Exec(ctx, refreshAffiliationsSQL, ids, corps, alliances, ats); err != nil {
			return fmt.Errorf("save affiliations: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE characters SET affiliation_checked_at = $2
		 WHERE id = ANY($1) AND affiliation_checked_at < $2`, asked, at); err != nil {
		return fmt.Errorf("mark affiliations checked: %w", err)
	}
	return tx.Commit(ctx)
}

// AffiliationAges counts the cached characters, those last checked before
// the cutoff (stale), and returns the oldest check (ok false when the cache
// is empty).
func (s *Store) AffiliationAges(ctx context.Context, before time.Time) (total, stale int, oldest time.Time, ok bool, err error) {
	var old *time.Time
	err = s.pool.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE affiliation_checked_at < $1), min(affiliation_checked_at)
		  FROM characters`, before).Scan(&total, &stale, &old)
	if err != nil {
		return 0, 0, time.Time{}, false, fmt.Errorf("affiliation ages: %w", err)
	}
	if old != nil {
		oldest, ok = *old, true
	}
	return total, stale, oldest, ok, nil
}

// CharacterNames returns the cached names for the given character IDs;
// unknown IDs are absent.
func (s *Store) CharacterNames(ctx context.Context, ids []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT id, name FROM characters WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, fmt.Errorf("query character names: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("scan character name: %w", err)
		}
		out[id] = name
	}
	return out, rows.Err()
}
