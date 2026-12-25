package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrUserNotFound is returned when an operation targets a user with no
// app_users row.
var ErrUserNotFound = errors.New("user not found")

// User is a row of app_users.
type User struct {
	UserID         string
	Username       string
	AvatarURL      string
	CanLookup      bool
	CanManageUsers bool
	CanReadAPI     bool // may create tokens that read kill activity
	SessionVersion int64
	LastActiveAt   time.Time // zero when never seen
	CreatedAt      time.Time
}

// DiscordUser is the profile Discord reports at login.
type DiscordUser struct {
	ID        string
	Username  string
	AvatarURL string
}

// UserRemovedHook runs inside RemoveUser's transaction, so a failing hook
// rolls the removal back.
type UserRemovedHook func(ctx context.Context, tx pgx.Tx, userID string) error

type userHooks struct {
	mu    sync.RWMutex
	hooks []UserRemovedHook
}

// OnUserRemoved registers cleanup that RemoveUser runs in its transaction
// (tokens, channel memberships).
func (s *Store) OnUserRemoved(h UserRemovedHook) {
	s.hooks.mu.Lock()
	defer s.hooks.mu.Unlock()
	s.hooks.hooks = append(s.hooks.hooks, h)
}

const userColumns = `user_id, username, avatar_url, can_lookup, can_manage_users,
	can_read_api, session_version, last_active_at, created_at`

func scanUser(row pgx.Row) (User, error) {
	var u User
	var last *time.Time
	if err := row.Scan(&u.UserID, &u.Username, &u.AvatarURL, &u.CanLookup, &u.CanManageUsers,
		&u.CanReadAPI, &u.SessionVersion, &last, &u.CreatedAt); err != nil {
		return User{}, err
	}
	if last != nil {
		u.LastActiveAt = *last
	}
	return u, nil
}

// GetUser returns the user, or found=false when there is no row.
func (s *Store) GetUser(ctx context.Context, userID string) (User, bool, error) {
	u, err := scanUser(s.pool.QueryRow(ctx,
		`SELECT `+userColumns+` FROM app_users WHERE user_id = $1`, strings.TrimSpace(userID)))
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, fmt.Errorf("get user: %w", err)
	}
	return u, true, nil
}

// ListUsers returns every user, oldest first.
func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+userColumns+` FROM app_users ORDER BY created_at, user_id`)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, fmt.Errorf("list users: %w", err)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// AddUser creates the user (or resets an existing one's permissions) and
// clears any re-add requirement and access request. A new row takes its name
// and picture from the access request, when there is one. A new row starts one past the version
// captured when the user was removed, so older tokens never validate. An
// existing row's version is bumped so the change applies on the next request.
func (s *Store) AddUser(ctx context.Context, userID string, canLookup, canManage bool) (User, error) {
	id := strings.TrimSpace(userID)
	if id == "" {
		return User{}, errors.New("user id is required")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return User{}, fmt.Errorf("begin add user: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var linked bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_logins WHERE login_id = $1)`, id).Scan(&linked); err != nil {
		return User{}, fmt.Errorf("check linked login: %w", err)
	}
	if linked {
		return User{}, ErrLoginLinked
	}

	u, err := scanUser(tx.QueryRow(ctx, `
		INSERT INTO app_users (user_id, username, avatar_url, can_lookup, can_manage_users, session_version)
		VALUES ($1,
			COALESCE((SELECT username FROM access_requests WHERE user_id = $1), ''),
			COALESCE((SELECT avatar_url FROM access_requests WHERE user_id = $1), ''),
			$2, $3, COALESCE((SELECT session_version FROM app_user_readd_required WHERE user_id = $1), 0) + 1)
		ON CONFLICT (user_id) DO UPDATE
		SET can_lookup = EXCLUDED.can_lookup,
			can_manage_users = EXCLUDED.can_manage_users,
			can_read_api = FALSE,
			session_version = app_users.session_version + 1,
			updated_at = NOW()
		RETURNING `+userColumns, id, canLookup, canManage))
	if err != nil {
		return User{}, fmt.Errorf("add user: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM app_user_readd_required WHERE user_id = $1`, id); err != nil {
		return User{}, fmt.Errorf("clear re-add requirement: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM access_requests WHERE user_id = $1`, id); err != nil {
		return User{}, fmt.Errorf("clear access request: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return User{}, fmt.Errorf("commit add user: %w", err)
	}
	return u, nil
}

// UpdateUserPermissions sets both permissions and bumps session_version.
func (s *Store) UpdateUserPermissions(ctx context.Context, userID string, canLookup, canManage bool) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE app_users
		SET can_lookup = $2, can_manage_users = $3,
			session_version = session_version + 1, updated_at = NOW()
		WHERE user_id = $1`, strings.TrimSpace(userID), canLookup, canManage)
	if err != nil {
		return fmt.Errorf("update user permissions: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrUserNotFound
	}
	return nil
}

// RemoveUser requires the user to be re-added by an admin: in one transaction
// it records the re-add marker (with the bumped session version), deletes the
// row and runs the registered OnUserRemoved hooks.
func (s *Store) RemoveUser(ctx context.Context, userID string) error {
	id := strings.TrimSpace(userID)
	if id == "" {
		return errors.New("user id is required")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin remove user: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var version int64
	err = tx.QueryRow(ctx, `SELECT session_version + 1 FROM app_users WHERE user_id = $1 FOR UPDATE`, id).Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUserNotFound
	}
	if err != nil {
		return fmt.Errorf("read user for removal: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO app_user_readd_required (user_id, session_version)
		VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE
		SET blocked_at = NOW(),
			session_version = GREATEST(app_user_readd_required.session_version, EXCLUDED.session_version)`,
		id, version); err != nil {
		return fmt.Errorf("mark user for re-add: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM app_users WHERE user_id = $1`, id); err != nil {
		return fmt.Errorf("delete user: %w", err)
	}

	s.hooks.mu.RLock()
	hooks := append([]UserRemovedHook(nil), s.hooks.hooks...)
	s.hooks.mu.RUnlock()
	for _, h := range hooks {
		if err := h(ctx, tx, id); err != nil {
			return fmt.Errorf("user removal cleanup: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit remove user: %w", err)
	}
	return nil
}

// BumpSessionVersion invalidates every session issued to the user. It is a
// no-op when the user has no row.
func (s *Store) BumpSessionVersion(ctx context.Context, userID string) error {
	if _, err := s.pool.Exec(ctx, `
		UPDATE app_users SET session_version = session_version + 1, updated_at = NOW()
		WHERE user_id = $1`, strings.TrimSpace(userID)); err != nil {
		return fmt.Errorf("bump session version: %w", err)
	}
	return nil
}

// TouchUser refreshes the profile and last-active time of a known user. For an
// unknown user it changes nothing and returns found=false with the Discord
// profile filled in: a login never grants access.
func (s *Store) TouchUser(ctx context.Context, d DiscordUser) (User, bool, error) {
	id := strings.TrimSpace(d.ID)
	u, err := scanUser(s.pool.QueryRow(ctx, `
		UPDATE app_users
		SET username = $2, avatar_url = $3, last_active_at = NOW()
		WHERE user_id = $1
		RETURNING `+userColumns, id, d.Username, d.AvatarURL))
	if errors.Is(err, pgx.ErrNoRows) {
		return User{UserID: id, Username: d.Username, AvatarURL: d.AvatarURL}, false, nil
	}
	if err != nil {
		return User{}, false, fmt.Errorf("touch user: %w", err)
	}
	return u, true, nil
}

// PermissionPatch names the permissions to change; a nil field is left alone.
type PermissionPatch struct {
	Lookup, ManageUsers, ReadAPI *bool
}

// PatchUserPermissions changes only the non-nil permissions, merged in SQL so
// concurrent patches of different fields cannot overwrite each other, and
// bumps session_version. It returns the updated user.
func (s *Store) PatchUserPermissions(ctx context.Context, userID string, p PermissionPatch) (User, error) {
	u, err := scanUser(s.pool.QueryRow(ctx, `
		UPDATE app_users
		SET can_lookup = COALESCE($2, can_lookup),
			can_manage_users = COALESCE($3, can_manage_users),
			can_read_api = COALESCE($4, can_read_api),
			session_version = session_version + 1, updated_at = NOW()
		WHERE user_id = $1
		RETURNING `+userColumns, strings.TrimSpace(userID), p.Lookup, p.ManageUsers, p.ReadAPI))
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrUserNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("patch user permissions: %w", err)
	}
	return u, nil
}

// EnsureUser makes sure a version-tracking row exists without granting
// anything (both permissions false), so the user's sessions can be revoked.
// An existing row is left untouched. Used for env-configured super-admins,
// whose permissions come from configuration, not from this row.
func (s *Store) EnsureUser(ctx context.Context, userID string) error {
	id := strings.TrimSpace(userID)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin ensure user: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
		INSERT INTO app_users (user_id, session_version)
		VALUES ($1, COALESCE((SELECT session_version FROM app_user_readd_required WHERE user_id = $1), 0) + 1)
		ON CONFLICT (user_id) DO NOTHING`, id); err != nil {
		return fmt.Errorf("ensure user: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM app_user_readd_required WHERE user_id = $1`, id); err != nil {
		return fmt.Errorf("clear re-add requirement: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit ensure user: %w", err)
	}
	return nil
}
