package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	// ErrLoginLinked is returned when an operation needs a login that is not
	// linked to any account, but it is.
	ErrLoginLinked = errors.New("login is linked to an account")
	// ErrLoginRemoved is returned when linking a login an admin removed: it
	// must be re-added by an admin, not brought back through a link.
	ErrLoginRemoved = errors.New("login was removed by an admin")
)

// Login is an extra login linked to an account. An account's own user_id is
// its primary login and has no Login row.
type Login struct {
	LoginID    string
	UserID     string
	Username   string
	AvatarURL  string
	LinkedAt   time.Time
	LastUsedAt time.Time // zero when never used to sign in
}

const loginColumns = `login_id, user_id, username, avatar_url, linked_at, last_used_at`

func scanLogin(row pgx.Row) (Login, error) {
	var l Login
	var last *time.Time
	if err := row.Scan(&l.LoginID, &l.UserID, &l.Username, &l.AvatarURL, &l.LinkedAt, &last); err != nil {
		return Login{}, err
	}
	if last != nil {
		l.LastUsedAt = *last
	}
	return l, nil
}

// AccountForLogin returns the account a login is linked to.
func (s *Store) AccountForLogin(ctx context.Context, loginID string) (string, bool, error) {
	var acct string
	err := s.pool.QueryRow(ctx, `SELECT user_id FROM user_logins WHERE login_id = $1`,
		strings.TrimSpace(loginID)).Scan(&acct)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("account for login: %w", err)
	}
	return acct, true, nil
}

// TouchLinkedLogin is sign-in through a linked login: it refreshes the
// login's name, picture and last use and the account's last-active time, and
// returns the account. linked is false (and nothing changes) when the login is
// not linked to an account.
func (s *Store) TouchLinkedLogin(ctx context.Context, d DiscordUser) (User, bool, error) {
	id := strings.TrimSpace(d.ID)
	u, err := scanUser(s.pool.QueryRow(ctx, `
		WITH l AS (
			UPDATE user_logins SET username = $2, avatar_url = $3, last_used_at = NOW()
			WHERE login_id = $1 RETURNING user_id
		)
		UPDATE app_users a SET last_active_at = NOW()
		FROM l WHERE a.user_id = l.user_id
		RETURNING `+prefixed("a.", userColumns), id, d.Username, d.AvatarURL))
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, fmt.Errorf("touch linked login: %w", err)
	}
	return u, true, nil
}

// prefixed qualifies each column of a comma-separated list with p.
func prefixed(p, cols string) string {
	parts := strings.Split(cols, ",")
	for i, c := range parts {
		parts[i] = p + strings.TrimSpace(c)
	}
	return strings.Join(parts, ", ")
}

// ListLogins returns the account's linked logins, oldest link first.
func (s *Store) ListLogins(ctx context.Context, userID string) ([]Login, error) {
	return s.queryLogins(ctx, `SELECT `+loginColumns+` FROM user_logins WHERE user_id = $1
		ORDER BY linked_at, login_id`, strings.TrimSpace(userID))
}

// AllLogins returns every linked login, keyed by account.
func (s *Store) AllLogins(ctx context.Context) (map[string][]Login, error) {
	ls, err := s.queryLogins(ctx, `SELECT `+loginColumns+` FROM user_logins ORDER BY linked_at, login_id`)
	if err != nil {
		return nil, err
	}
	out := map[string][]Login{}
	for _, l := range ls {
		out[l.UserID] = append(out[l.UserID], l)
	}
	return out, nil
}

func (s *Store) queryLogins(ctx context.Context, sql string, args ...any) ([]Login, error) {
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("list logins: %w", err)
	}
	defer rows.Close()
	var out []Login
	for rows.Next() {
		l, err := scanLogin(rows)
		if err != nil {
			return nil, fmt.Errorf("list logins: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// LinkResult says what LinkLogin did.
type LinkResult struct {
	// Already is true when the login was already the account's.
	Already bool
	// Absorbed is the account merged into this one, "" when none was.
	Absorbed string
	// Notify lists the users whose intel session changed (the account, and
	// the members of a channel ended by the merge).
	Notify []string
}

// LinkLogin links login d to the account. A login that has no account is
// simply linked. A login that belongs to another account (as its own ID or a
// linked login) merges that account into this one: permissions are combined,
// this account's settings win, standings, tokens, logins, intel and channels
// move across, and the other account's row is deleted. A login an admin
// removed cannot be linked.
func (s *Store) LinkLogin(ctx context.Context, accountID string, d DiscordUser) (LinkResult, error) {
	a := strings.TrimSpace(accountID)
	login := strings.TrimSpace(d.ID)
	if a == "" || login == "" {
		return LinkResult{}, errors.New("account and login are required")
	}
	if a == login {
		return LinkResult{Already: true}, nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return LinkResult{}, fmt.Errorf("begin link: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// The other account: the login's account, or the login itself if it has a row.
	var b string
	err = tx.QueryRow(ctx, `
		SELECT COALESCE(
			(SELECT user_id FROM user_logins WHERE login_id = $1),
			(SELECT user_id FROM app_users WHERE user_id = $1), '')`, login).Scan(&b)
	if err != nil {
		return LinkResult{}, fmt.Errorf("find login account: %w", err)
	}
	if b == a {
		return LinkResult{Already: true}, nil
	}

	// Lock both rows in a fixed order so two crossing links cannot deadlock.
	ids := []string{a}
	if b != "" {
		ids = append(ids, b)
	}
	rows, err := tx.Query(ctx, `SELECT user_id FROM app_users WHERE user_id = ANY($1) ORDER BY user_id FOR UPDATE`, ids)
	if err != nil {
		return LinkResult{}, fmt.Errorf("lock accounts: %w", err)
	}
	locked := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return LinkResult{}, err
		}
		locked[id] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return LinkResult{}, err
	}
	if !locked[a] {
		return LinkResult{}, ErrUserNotFound
	}

	res := LinkResult{Notify: []string{a}}
	if b == "" || !locked[b] {
		var removed bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM app_user_readd_required WHERE user_id = $1)`,
			login).Scan(&removed); err != nil {
			return LinkResult{}, fmt.Errorf("check re-add requirement: %w", err)
		}
		if removed {
			return LinkResult{}, ErrLoginRemoved
		}
	} else {
		notify, err := mergeAccount(ctx, tx, a, b)
		if err != nil {
			return LinkResult{}, err
		}
		res.Absorbed = b
		res.Notify = append(res.Notify, notify...)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO user_logins (login_id, user_id, username, avatar_url)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (login_id) DO UPDATE
		SET user_id = EXCLUDED.user_id, username = EXCLUDED.username, avatar_url = EXCLUDED.avatar_url`,
		login, a, d.Username, d.AvatarURL); err != nil {
		return LinkResult{}, fmt.Errorf("link login: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM access_requests WHERE user_id = $1`, login); err != nil {
		return LinkResult{}, fmt.Errorf("clear access request: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return LinkResult{}, fmt.Errorf("commit link: %w", err)
	}
	return res, nil
}

// mergeAccount moves account b into account a inside tx and deletes b. b's own
// ID becomes a linked login of a. It returns the users of a channel it ended.
func mergeAccount(ctx context.Context, tx pgx.Tx, a, b string) ([]string, error) {
	// Each step takes $1 = a and $2 = b, except the onlyB ones ($1 = b).
	steps := []struct {
		what, sql string
		onlyB     bool
	}{
		{"combine permissions", `
			UPDATE app_users x SET can_lookup = x.can_lookup OR y.can_lookup,
				can_manage_users = x.can_manage_users OR y.can_manage_users,
				can_read_api = x.can_read_api OR y.can_read_api, updated_at = NOW()
			FROM app_users y WHERE x.user_id = $1 AND y.user_id = $2`, false},
		{"move settings", `
			UPDATE user_settings SET user_id = $1
			WHERE user_id = $2 AND NOT EXISTS (SELECT 1 FROM user_settings WHERE user_id = $1)`, false},
		{"drop settings", `DELETE FROM user_settings WHERE user_id = $1`, true},
		{"move standings", `
			UPDATE standings s SET owner_user_id = $1
			WHERE s.owner_user_id = $2 AND NOT EXISTS (
				SELECT 1 FROM standings x
				WHERE x.owner_user_id = $1 AND x.kind = s.kind AND x.entity_id = s.entity_id)`, false},
		{"move tokens", `UPDATE api_tokens SET user_id = $1 WHERE user_id = $2`, false},
		{"move logins", `UPDATE user_logins SET user_id = $1 WHERE user_id = $2`, false},
		{"keep the absorbed ID as a login", `
			INSERT INTO user_logins (login_id, user_id, username, avatar_url, linked_at, last_used_at)
			SELECT user_id, $1, username, avatar_url, NOW(), last_active_at FROM app_users WHERE user_id = $2
			ON CONFLICT (login_id) DO NOTHING`, false},
		{"move ended channels", `
			UPDATE intel_sessions SET owner_user_id = $1
			WHERE owner_user_id = $2 AND shared AND ended_at IS NOT NULL`, false},
		{"move open channel", `
			UPDATE intel_sessions SET owner_user_id = $1
			WHERE owner_user_id = $2 AND shared AND ended_at IS NULL
			  AND NOT EXISTS (SELECT 1 FROM intel_sessions WHERE owner_user_id = $1 AND shared AND ended_at IS NULL)`, false},
		{"move membership", `
			UPDATE intel_session_members SET user_id = $1
			WHERE user_id = $2 AND NOT EXISTS (SELECT 1 FROM intel_session_members WHERE user_id = $1)`, false},
		{"drop membership", `DELETE FROM intel_session_members WHERE user_id = $1`, true},
	}
	for _, st := range steps {
		args := []any{a, b}
		if st.onlyB {
			args = []any{b}
		}
		if _, err := tx.Exec(ctx, st.sql, args...); err != nil {
			return nil, fmt.Errorf("merge account: %s: %w", st.what, err)
		}
	}

	// b's personal intel goes into a's personal session.
	var bPersonal string
	err := tx.QueryRow(ctx, `SELECT id FROM intel_sessions WHERE owner_user_id = $1 AND NOT shared`, b).Scan(&bPersonal)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("merge account: read personal session: %w", err)
	}
	if bPersonal != "" {
		ap, err := personalSession(ctx, tx, a)
		if err != nil {
			return nil, fmt.Errorf("merge account: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE intel_scans SET session_id = $1 WHERE session_id = $2`, ap.ID, bPersonal); err != nil {
			return nil, fmt.Errorf("merge account: move scans: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM intel_sessions WHERE id = $1`, bPersonal); err != nil {
			return nil, fmt.Errorf("merge account: drop personal session: %w", err)
		}
	}

	// An open channel b still owns (a already had one) is ended.
	var notify []string
	var open string
	err = tx.QueryRow(ctx, `
		UPDATE intel_sessions SET ended_at = NOW()
		WHERE owner_user_id = $1 AND shared AND ended_at IS NULL RETURNING id`, b).Scan(&open)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("merge account: end channel: %w", err)
	}
	if open != "" {
		rows, err := tx.Query(ctx, `DELETE FROM intel_session_members WHERE session_id = $1 RETURNING user_id`, open)
		if err != nil {
			return nil, fmt.Errorf("merge account: end channel members: %w", err)
		}
		for rows.Next() {
			var u string
			if err := rows.Scan(&u); err != nil {
				rows.Close()
				return nil, err
			}
			notify = append(notify, u)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE intel_sessions SET owner_user_id = $1 WHERE id = $2`, a, open); err != nil {
			return nil, fmt.Errorf("merge account: re-own ended channel: %w", err)
		}
	}

	for _, q := range []string{
		`DELETE FROM access_requests WHERE user_id = $1`,
		`DELETE FROM app_user_readd_required WHERE user_id = $1`,
		`DELETE FROM app_users WHERE user_id = $1`,
	} {
		if _, err := tx.Exec(ctx, q, b); err != nil {
			return nil, fmt.Errorf("merge account: remove absorbed account: %w", err)
		}
	}
	return notify, nil
}

// UnlinkLogin removes a linked login from the account. The login becomes a
// separate identity with no access. ErrNotFound when it is not linked to the
// account.
func (s *Store) UnlinkLogin(ctx context.Context, accountID, loginID string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM user_logins WHERE user_id = $1 AND login_id = $2`,
		strings.TrimSpace(accountID), strings.TrimSpace(loginID))
	if err != nil {
		return fmt.Errorf("unlink login: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
