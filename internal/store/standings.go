package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// StandingEntry is one entry of a blue or watch list.
type StandingEntry struct {
	// OwnerUserID is the user whose personal list holds the entry; "" is
	// the server list.
	OwnerUserID string
	// Kind is "character", "corporation" or "alliance".
	Kind     string
	EntityID int64
	Name     string
	// Standing is "blue" or "watch".
	Standing string
	// Level is "high" or "caution" for a watch entry, "" for blue.
	Level     string
	Note      string
	AddedBy   string
	CreatedAt time.Time
}

var (
	// ErrInvalidStanding is returned for a malformed entry.
	ErrInvalidStanding = errors.New("invalid list entry")
	// ErrStandingLimit is returned when the list already holds its maximum.
	ErrStandingLimit = errors.New("list is full")
)

const (
	// MaxServerStandings caps the server list.
	MaxServerStandings = 2000
	// MaxPersonalStandings caps each user's personal list.
	MaxPersonalStandings = 500
	// MaxStandingNote is the longest note, in characters.
	MaxStandingNote = 200
)

// The limits as variables, so tests can lower them.
var (
	serverLimit   = MaxServerStandings
	personalLimit = MaxPersonalStandings
)

var standingKinds = map[string]bool{"character": true, "corporation": true, "alliance": true}

const standingColumns = `COALESCE(owner_user_id, ''), kind, entity_id, name, standing, level, note, added_by, created_at`

// StandingsFor returns the server list then the user's personal list, each
// ordered by kind and name.
func (s *Store) StandingsFor(ctx context.Context, userID string) ([]StandingEntry, error) {
	return s.queryStandings(ctx, `SELECT `+standingColumns+` FROM standings
		WHERE owner_user_id IS NULL OR owner_user_id = $1
		ORDER BY owner_user_id NULLS FIRST, kind, lower(name), entity_id`, userID)
}

// ListStandings returns one list: the server list for "", otherwise the
// user's personal list.
func (s *Store) ListStandings(ctx context.Context, ownerUserID string) ([]StandingEntry, error) {
	return s.queryStandings(ctx, `SELECT `+standingColumns+` FROM standings
		WHERE COALESCE(owner_user_id, '') = $1
		ORDER BY kind, lower(name), entity_id`, ownerUserID)
}

func (s *Store) queryStandings(ctx context.Context, sql string, arg string) ([]StandingEntry, error) {
	rows, err := s.pool.Query(ctx, sql, arg)
	if err != nil {
		return nil, fmt.Errorf("list standings: %w", err)
	}
	defer rows.Close()
	var out []StandingEntry
	for rows.Next() {
		var e StandingEntry
		if err := rows.Scan(&e.OwnerUserID, &e.Kind, &e.EntityID, &e.Name, &e.Standing, &e.Level, &e.Note, &e.AddedBy, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan standing: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list standings: %w", err)
	}
	return out, nil
}

// normalizeStanding validates e and trims its name and note. A watch entry
// with no level gets "high"; a blue entry's level is cleared.
func normalizeStanding(e StandingEntry) (StandingEntry, error) {
	e.Name = strings.TrimSpace(e.Name)
	e.Note = strings.TrimSpace(e.Note)
	switch {
	case !standingKinds[e.Kind]:
		return e, fmt.Errorf("%w: kind %q, want character, corporation or alliance", ErrInvalidStanding, e.Kind)
	case e.EntityID <= 0:
		return e, fmt.Errorf("%w: id must be positive", ErrInvalidStanding)
	case e.Name == "":
		return e, fmt.Errorf("%w: name is required", ErrInvalidStanding)
	case utf8.RuneCountInString(e.Note) > MaxStandingNote:
		return e, fmt.Errorf("%w: note is longer than %d characters", ErrInvalidStanding, MaxStandingNote)
	case hasControl(e.Name) || hasControl(e.Note):
		return e, fmt.Errorf("%w: name and note must not contain control characters", ErrInvalidStanding)
	}
	switch e.Standing {
	case "blue":
		e.Level = ""
	case "watch":
		if e.Level == "" {
			e.Level = "high"
		}
		if e.Level != "high" && e.Level != "caution" {
			return e, fmt.Errorf("%w: level %q, want high or caution", ErrInvalidStanding, e.Level)
		}
	default:
		return e, fmt.Errorf("%w: standing %q, want blue or watch", ErrInvalidStanding, e.Standing)
	}
	return e, nil
}

// hasControl reports whether s holds a control character (or invalid UTF-8,
// which Postgres would refuse).
func hasControl(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// PutStanding adds the entry, or updates it when the entity is already on
// that list. The list's size limit counts other entities only, so an
// existing entry can always be changed.
func (s *Store) PutStanding(ctx context.Context, e StandingEntry) (StandingEntry, error) {
	e, err := normalizeStanding(e)
	if err != nil {
		return e, err
	}
	limit := personalLimit
	if e.OwnerUserID == "" {
		limit = serverLimit
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return e, fmt.Errorf("begin put standing: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Serialise puts on one list so two at once cannot both pass the limit.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('standings:' || $1))`, e.OwnerUserID); err != nil {
		return e, fmt.Errorf("lock standings: %w", err)
	}
	var others int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM standings
		WHERE COALESCE(owner_user_id, '') = $1 AND NOT (kind = $2 AND entity_id = $3)`,
		e.OwnerUserID, e.Kind, e.EntityID).Scan(&others); err != nil {
		return e, fmt.Errorf("count standings: %w", err)
	}
	if others >= limit {
		return e, fmt.Errorf("%w: at most %d entries", ErrStandingLimit, limit)
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO standings (owner_user_id, kind, entity_id, name, standing, level, note, added_by)
		VALUES (NULLIF($1, ''), $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT ((COALESCE(owner_user_id, '')), kind, entity_id) DO UPDATE
		SET name = EXCLUDED.name, standing = EXCLUDED.standing, level = EXCLUDED.level,
			note = EXCLUDED.note, added_by = EXCLUDED.added_by, created_at = NOW()
		RETURNING created_at`,
		e.OwnerUserID, e.Kind, e.EntityID, e.Name, e.Standing, e.Level, e.Note, e.AddedBy).Scan(&e.CreatedAt)
	if err != nil {
		return e, fmt.Errorf("put standing: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return e, fmt.Errorf("commit standing: %w", err)
	}
	return e, nil
}

// RemoveStanding deletes the entry and reports whether it was there.
func (s *Store) RemoveStanding(ctx context.Context, ownerUserID, kind string, id int64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM standings
		WHERE COALESCE(owner_user_id, '') = $1 AND kind = $2 AND entity_id = $3`, ownerUserID, kind, id)
	if err != nil {
		return false, fmt.Errorf("remove standing: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}
