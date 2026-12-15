package store

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Coop25/eve-threat-server/internal/threat"
	"github.com/jackc/pgx/v5"
)

var (
	// ErrNotFound is returned for an unknown or ended channel.
	ErrNotFound = errors.New("not found")
	// ErrAlreadyOwnsChannel is returned by ShareFromPersonal when the user
	// already owns an open channel.
	ErrAlreadyOwnsChannel = errors.New("user already owns a channel")
	// ErrInvalidSettings wraps every SaveSettings validation failure.
	ErrInvalidSettings = errors.New("invalid settings")
	// ErrNotInPersonal is returned by ShareFromPersonal when the user's
	// current session is a channel.
	ErrNotInPersonal = errors.New("current session is not the personal session")
)

// Session is an intel session: a user's personal one or a shared channel.
type Session struct {
	ID          string
	OwnerUserID string
	Shared      bool
	ShareToken  string
	CreatedAt   time.Time
	EndedAt     *time.Time
}

// Scan is one submitted local-chat scan. SystemID 0 means unknown system.
type Scan struct {
	ID               int64
	SessionID        string
	SubmittedBy      string
	ScannerCharacter string
	SystemID         int32
	PilotNames       []string
	Source           string // "paste" or "desktop"
	CreatedAt        time.Time
}

// UserSettings are the scoring settings plus the browser alert preference.
type UserSettings struct {
	threat.Settings
	AlertSound bool
}

const sessionColumns = `s.id, s.owner_user_id, s.shared, COALESCE(s.share_token, ''), s.created_at, s.ended_at`

func scanSession(row pgx.Row) (Session, error) {
	var x Session
	err := row.Scan(&x.ID, &x.OwnerUserID, &x.Shared, &x.ShareToken, &x.CreatedAt, &x.EndedAt)
	return x, err
}

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// registerSessionHooks installs the built-in user-removal cleanup: memberships
// are deleted and an owned open channel is ended. Call ChannelsOwnedBy before
// RemoveUser to learn who needs telling.
func (s *Store) registerSessionHooks() {
	s.OnUserRemoved(func(ctx context.Context, tx pgx.Tx, userID string) error {
		if _, err := tx.Exec(ctx, `
			UPDATE intel_sessions SET ended_at = NOW()
			WHERE owner_user_id = $1 AND shared AND ended_at IS NULL`, userID); err != nil {
			return fmt.Errorf("end owned channels: %w", err)
		}
		// Drops the user's own membership and every member of the channels just ended.
		if _, err := tx.Exec(ctx, `
			DELETE FROM intel_session_members
			WHERE user_id = $1
			   OR session_id IN (SELECT id FROM intel_sessions WHERE owner_user_id = $1 AND shared)`, userID); err != nil {
			return fmt.Errorf("delete memberships: %w", err)
		}
		return nil
	})
}

func personalSession(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, userID string) (Session, error) {
	id, err := randomToken(16)
	if err != nil {
		return Session{}, err
	}
	if err := q.QueryRow(ctx, `
		INSERT INTO intel_sessions (id, owner_user_id, shared) VALUES ($1, $2, FALSE)
		ON CONFLICT (owner_user_id) WHERE NOT shared DO NOTHING
		RETURNING id`, id, userID).Scan(&id); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Session{}, fmt.Errorf("create personal session: %w", err)
	}
	x, err := scanSession(q.QueryRow(ctx,
		`SELECT `+sessionColumns+` FROM intel_sessions s WHERE s.owner_user_id = $1 AND NOT s.shared`, userID))
	if err != nil {
		return Session{}, fmt.Errorf("read personal session: %w", err)
	}
	return x, nil
}

// PersonalSession returns the user's personal session, creating it on first use.
func (s *Store) PersonalSession(ctx context.Context, userID string) (Session, error) {
	return personalSession(ctx, s.pool, userID)
}

// CurrentSession returns the channel the user is in, or their personal
// session when they are in none (a membership of an ended channel is cleaned up).
func (s *Store) CurrentSession(ctx context.Context, userID string) (Session, error) {
	x, err := scanSession(s.pool.QueryRow(ctx, `
		SELECT `+sessionColumns+` FROM intel_session_members m
		JOIN intel_sessions s ON s.id = m.session_id
		WHERE m.user_id = $1 AND s.ended_at IS NULL`, userID))
	if err == nil {
		return x, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Session{}, fmt.Errorf("current session: %w", err)
	}
	if _, err := s.pool.Exec(ctx, `
		DELETE FROM intel_session_members m USING intel_sessions x
		WHERE m.user_id = $1 AND x.id = m.session_id AND x.ended_at IS NOT NULL`, userID); err != nil {
		return Session{}, fmt.Errorf("clean membership: %w", err)
	}
	return s.PersonalSession(ctx, userID)
}

// ShareFromPersonal creates a channel owned by the user, seeded with the
// latest scan per system from their personal session created at or after
// since, and moves the owner into it.
func (s *Store) ShareFromPersonal(ctx context.Context, userID string, since time.Time) (Session, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Session{}, fmt.Errorf("begin share: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	personal, err := personalSession(ctx, tx, userID)
	if err != nil {
		return Session{}, err
	}
	// Serialise concurrent shares by this user so the owns-channel check below holds.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "intel:"+userID); err != nil {
		return Session{}, fmt.Errorf("lock user: %w", err)
	}
	var owns bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM intel_sessions WHERE owner_user_id = $1 AND shared AND ended_at IS NULL)`,
		userID).Scan(&owns); err != nil {
		return Session{}, fmt.Errorf("check owned channel: %w", err)
	}
	if owns {
		return Session{}, ErrAlreadyOwnsChannel
	}
	var inChannel bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM intel_session_members m JOIN intel_sessions s ON s.id = m.session_id
		WHERE m.user_id = $1 AND s.ended_at IS NULL)`, userID).Scan(&inChannel); err != nil {
		return Session{}, fmt.Errorf("check membership: %w", err)
	}
	if inChannel {
		return Session{}, ErrNotInPersonal
	}

	id, err := randomToken(16)
	if err != nil {
		return Session{}, err
	}
	token, err := randomToken(32)
	if err != nil {
		return Session{}, err
	}
	ch, err := scanSession(tx.QueryRow(ctx, `
		INSERT INTO intel_sessions AS s (id, owner_user_id, shared, share_token) VALUES ($1, $2, TRUE, $3)
		RETURNING `+sessionColumns, id, userID, token))
	if err != nil {
		return Session{}, fmt.Errorf("create channel: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO intel_scans (session_id, submitted_by, scanner_character, solar_system_id, pilot_names, source, created_at)
		SELECT DISTINCT ON (solar_system_id) $1, submitted_by, scanner_character, solar_system_id, pilot_names, source, created_at
		FROM intel_scans WHERE session_id = $2 AND created_at >= $3
		ORDER BY solar_system_id, created_at DESC, id DESC`, ch.ID, personal.ID, since); err != nil {
		return Session{}, fmt.Errorf("copy scans: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO intel_session_members (user_id, session_id) VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET session_id = EXCLUDED.session_id, joined_at = NOW()`,
		userID, ch.ID); err != nil {
		return Session{}, fmt.Errorf("move owner: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Session{}, fmt.Errorf("commit share: %w", err)
	}
	return ch, nil
}

// JoinByToken puts the user in the open channel with that token, replacing
// any current membership. Unknown or ended tokens give ErrNotFound.
func (s *Store) JoinByToken(ctx context.Context, userID, token string) (Session, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Session{}, fmt.Errorf("begin join: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ch, err := scanSession(tx.QueryRow(ctx, `
		SELECT `+sessionColumns+` FROM intel_sessions s
		WHERE s.share_token = $1 AND s.shared AND s.ended_at IS NULL FOR SHARE`, strings.TrimSpace(token)))
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, fmt.Errorf("find channel: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO intel_session_members (user_id, session_id) VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET session_id = EXCLUDED.session_id, joined_at = NOW()`,
		userID, ch.ID); err != nil {
		return Session{}, fmt.Errorf("join channel: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Session{}, fmt.Errorf("commit join: %w", err)
	}
	return ch, nil
}

// Leave returns the user to their personal session. A channel's owner leaving
// does not end it.
func (s *Store) Leave(ctx context.Context, userID string) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM intel_session_members WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("leave: %w", err)
	}
	return nil
}

// EndChannel ends the open channel and returns everyone to tell: its members
// plus the owner, deduplicated, owner first. Memberships are deleted.
func (s *Store) EndChannel(ctx context.Context, sessionID string) ([]string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin end channel: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var owner string
	err = tx.QueryRow(ctx, `
		UPDATE intel_sessions SET ended_at = NOW()
		WHERE id = $1 AND shared AND ended_at IS NULL RETURNING owner_user_id`, sessionID).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("end channel: %w", err)
	}
	rows, err := tx.Query(ctx, `
		DELETE FROM intel_session_members WHERE session_id = $1 RETURNING user_id`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("delete memberships: %w", err)
	}
	seen := map[string]bool{owner: true}
	out := []string{owner}
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			rows.Close()
			return nil, err
		}
		if !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit end channel: %w", err)
	}
	return out, nil
}

// ChannelMembers lists the users currently in the channel.
func (s *Store) ChannelMembers(ctx context.Context, sessionID string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT user_id FROM intel_session_members WHERE session_id = $1 ORDER BY joined_at, user_id`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("channel members: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) querySessions(ctx context.Context, where string, args ...any) ([]Session, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+sessionColumns+` FROM intel_sessions s WHERE `+where+` ORDER BY s.created_at, s.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// OpenChannels lists every channel that has not ended.
func (s *Store) OpenChannels(ctx context.Context) ([]Session, error) {
	return s.querySessions(ctx, `s.shared AND s.ended_at IS NULL`)
}

// ChannelsOwnedBy lists the user's open channels. Call it before RemoveUser
// (which ends them) to collect the members who must be told.
func (s *Store) ChannelsOwnedBy(ctx context.Context, userID string) ([]Session, error) {
	return s.querySessions(ctx, `s.owner_user_id = $1 AND s.shared AND s.ended_at IS NULL`, userID)
}

// AddScan stores a scan and returns it with its ID and time.
func (s *Store) AddScan(ctx context.Context, sc Scan) (Scan, error) {
	names := sc.PilotNames
	if names == nil {
		names = []string{}
	}
	err := s.pool.QueryRow(ctx, `
		INSERT INTO intel_scans (session_id, submitted_by, scanner_character, solar_system_id, pilot_names, source)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id, created_at`,
		sc.SessionID, sc.SubmittedBy, sc.ScannerCharacter, sc.SystemID, names, sc.Source).Scan(&sc.ID, &sc.CreatedAt)
	if err != nil {
		return Scan{}, fmt.Errorf("add scan: %w", err)
	}
	sc.PilotNames = names
	return sc, nil
}

// LatestScansBySystem returns the newest scan per system created at or after
// since, newest first.
func (s *Store) LatestScansBySystem(ctx context.Context, sessionID string, since time.Time) ([]Scan, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, session_id, submitted_by, scanner_character, solar_system_id, pilot_names, source, created_at FROM (
			SELECT DISTINCT ON (solar_system_id) *
			FROM intel_scans WHERE session_id = $1 AND created_at >= $2
			ORDER BY solar_system_id, created_at DESC, id DESC
		) t ORDER BY created_at DESC, id DESC`, sessionID, since)
	if err != nil {
		return nil, fmt.Errorf("latest scans: %w", err)
	}
	defer rows.Close()
	var out []Scan
	for rows.Next() {
		var x Scan
		if err := rows.Scan(&x.ID, &x.SessionID, &x.SubmittedBy, &x.ScannerCharacter, &x.SystemID,
			&x.PilotNames, &x.Source, &x.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// RemoveSystemScans deletes every scan of the system in the session and
// returns the highest ID deleted, 0 when there was none.
func (s *Store) RemoveSystemScans(ctx context.Context, sessionID string, systemID int32) (int64, error) {
	var maxID int64
	err := s.pool.QueryRow(ctx, `
		WITH d AS (DELETE FROM intel_scans WHERE session_id = $1 AND solar_system_id = $2 RETURNING id)
		SELECT coalesce(max(id), 0) FROM d`, sessionID, systemID).Scan(&maxID)
	if err != nil {
		return 0, fmt.Errorf("remove system scans: %w", err)
	}
	return maxID, nil
}

// PruneScans deletes scans older than before.
func (s *Store) PruneScans(ctx context.Context, before time.Time) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM intel_scans WHERE created_at < $1`, before); err != nil {
		return fmt.Errorf("prune scans: %w", err)
	}
	return nil
}

// GetSettings returns the user's settings, or the defaults (alert sound off)
// when none are saved.
func (s *Store) GetSettings(ctx context.Context, userID string) (UserSettings, error) {
	var u UserSettings
	var secs int64
	err := s.pool.QueryRow(ctx, `
		SELECT window_seconds, space_filter, include_structures, include_deployables, include_padding,
			high_threat_kills, high_threat_ganks, nearby_jumps, alert_sound
		FROM user_settings WHERE user_id = $1`, userID).Scan(&secs, &u.SpaceFilter,
		&u.IncludeStructures, &u.IncludeDeployables, &u.IncludePadding,
		&u.HighThreatKills, &u.HighThreatGanks, &u.NearbyJumps, &u.AlertSound)
	if errors.Is(err, pgx.ErrNoRows) {
		return UserSettings{Settings: threat.DefaultSettings()}, nil
	}
	if err != nil {
		return UserSettings{}, fmt.Errorf("get settings: %w", err)
	}
	u.Window = time.Duration(secs) * time.Second
	return u, nil
}

var validWindows = map[time.Duration]bool{
	7 * 24 * time.Hour: true, 30 * 24 * time.Hour: true, 90 * 24 * time.Hour: true, 365 * 24 * time.Hour: true,
}

var validSpaces = map[string]bool{"all": true, "highsec": true, "lowsec": true, "nullsec": true, "wormhole": true}

// MaxNearbyJumps caps the proximity check radius (Settings.NearbyJumps).
const MaxNearbyJumps = 10

// SaveSettings validates and stores the user's settings.
func (s *Store) SaveSettings(ctx context.Context, userID string, u UserSettings) error {
	if !validWindows[u.Window] {
		return fmt.Errorf("%w: window %v, want 7d, 30d, 90d or 365d", ErrInvalidSettings, u.Window)
	}
	if !validSpaces[u.SpaceFilter] {
		return fmt.Errorf("%w: space filter %q", ErrInvalidSettings, u.SpaceFilter)
	}
	if u.HighThreatKills < 1 || u.HighThreatGanks < 1 {
		return fmt.Errorf("%w: thresholds must be at least 1", ErrInvalidSettings)
	}
	if u.NearbyJumps < 0 || u.NearbyJumps > MaxNearbyJumps {
		return fmt.Errorf("%w: nearby jumps must be 0 to %d", ErrInvalidSettings, MaxNearbyJumps)
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO user_settings (user_id, window_seconds, space_filter, include_structures, include_deployables,
			include_padding, high_threat_kills, high_threat_ganks, nearby_jumps, alert_sound)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (user_id) DO UPDATE SET window_seconds = EXCLUDED.window_seconds,
			space_filter = EXCLUDED.space_filter, include_structures = EXCLUDED.include_structures,
			include_deployables = EXCLUDED.include_deployables, include_padding = EXCLUDED.include_padding,
			high_threat_kills = EXCLUDED.high_threat_kills, high_threat_ganks = EXCLUDED.high_threat_ganks,
			nearby_jumps = EXCLUDED.nearby_jumps, alert_sound = EXCLUDED.alert_sound, updated_at = NOW()`,
		userID, int64(u.Window/time.Second), u.SpaceFilter, u.IncludeStructures, u.IncludeDeployables,
		u.IncludePadding, u.HighThreatKills, u.HighThreatGanks, u.NearbyJumps, u.AlertSound); err != nil {
		return fmt.Errorf("save settings: %w", err)
	}
	return nil
}
