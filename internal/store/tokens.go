package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrTokenInvalid means the token is malformed, unknown or revoked.
var ErrTokenInvalid = errors.New("invalid token")

const (
	tokenPrefix = "ets_"
	// noScanTokenPrefix starts a token that cannot send scans. Servers from
	// before token permissions let any token scan; they refuse this prefix.
	noScanTokenPrefix = "etsr_"
	// tokenRandomBytes is the secret's size; the encoded length follows.
	tokenRandomBytes = 32
	tokenSecretLen   = 43 // base64url of 32 bytes, unpadded
	// lastUsedInterval bounds how often a busy token writes last_used_at.
	lastUsedInterval = time.Minute
)

// TokenPerms is what a token may do.
type TokenPerms struct {
	Scan      bool // send scans
	ReadKills bool // read kill activity
}

// Token is an API token's metadata; the secret is never stored.
type Token struct {
	ID         string
	UserID     string
	Name       string
	CreatedAt  time.Time
	LastUsedAt *time.Time
	RevokedAt  *time.Time
	Perms      TokenPerms
}

// TokenAuth is a live token and its owner's stored permissions. It does not
// know configured super-admins; the caller applies those.
type TokenAuth struct {
	UserID, TokenID           string
	Perms                     TokenPerms
	OwnerLookup, OwnerReadAPI bool
}

func hashToken(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}

// registerTokenHooks revokes all of a user's tokens when the user is removed.
func (s *Store) registerTokenHooks() {
	s.OnUserRemoved(func(ctx context.Context, tx pgx.Tx, userID string) error {
		if _, err := tx.Exec(ctx, `
			UPDATE api_tokens SET revoked_at = NOW()
			WHERE user_id = $1 AND revoked_at IS NULL`, userID); err != nil {
			return fmt.Errorf("revoke tokens: %w", err)
		}
		return nil
	})
}

const tokenColumns = `id, user_id, name, created_at, last_used_at, revoked_at, can_scan, can_read_kills`

func scanToken(row pgx.Row) (Token, error) {
	var t Token
	err := row.Scan(&t.ID, &t.UserID, &t.Name, &t.CreatedAt, &t.LastUsedAt, &t.RevokedAt,
		&t.Perms.Scan, &t.Perms.ReadKills)
	return t, err
}

// CreateToken mints a token for an existing user (ErrUserNotFound otherwise,
// so a concurrent RemoveUser cannot leave a live token behind: the insert
// share-locks the user row that RemoveUser locks). The plain value is returned once;
// only its SHA-256 is stored.
func (s *Store) CreateToken(ctx context.Context, userID, name string, p TokenPerms) (string, Token, error) {
	secret := make([]byte, tokenRandomBytes)
	if _, err := rand.Read(secret); err != nil {
		return "", Token{}, err
	}
	prefix := tokenPrefix
	if !p.Scan {
		prefix = noScanTokenPrefix
	}
	plain := prefix + base64.RawURLEncoding.EncodeToString(secret)
	id, err := randomToken(12)
	if err != nil {
		return "", Token{}, err
	}
	tok, err := scanToken(s.pool.QueryRow(ctx, `
		INSERT INTO api_tokens (id, user_id, name, token_hash, can_scan, can_read_kills)
		SELECT $1, u.user_id, $3, $4, $5, $6 FROM app_users u WHERE u.user_id = $2 FOR SHARE OF u
		RETURNING `+tokenColumns, id, userID, name, hashToken(plain), p.Scan, p.ReadKills))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", Token{}, ErrUserNotFound
	}
	if err != nil {
		return "", Token{}, fmt.Errorf("create token: %w", err)
	}
	return plain, tok, nil
}

// ListTokens returns the user's active (not revoked) tokens, newest first.
func (s *Store) ListTokens(ctx context.Context, userID string) ([]Token, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+tokenColumns+` FROM api_tokens
		WHERE user_id = $1 AND revoked_at IS NULL
		ORDER BY created_at DESC, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list tokens: %w", err)
	}
	defer rows.Close()
	var out []Token
	for rows.Next() {
		t, err := scanToken(rows)
		if err != nil {
			return nil, fmt.Errorf("list tokens: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeToken revokes a token owned by the actor, or any token when the
// actor is an admin. Revoking a revoked token succeeds; an unknown token or
// one the actor may not touch is ErrNotFound.
func (s *Store) RevokeToken(ctx context.Context, tokenID, actorUserID string, actorIsAdmin bool) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE api_tokens SET revoked_at = COALESCE(revoked_at, NOW())
		WHERE id = $1 AND (user_id = $2 OR $3)`, tokenID, actorUserID, actorIsAdmin)
	if err != nil {
		return fmt.Errorf("revoke token: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// validTokenForm reports whether plain looks like a token CreateToken made.
func validTokenForm(plain string) bool {
	secret, ok := strings.CutPrefix(plain, tokenPrefix)
	if !ok {
		secret, ok = strings.CutPrefix(plain, noScanTokenPrefix)
	}
	return ok && len(secret) == tokenSecretLen
}

// UserForToken resolves a plain token on every call (no cache, so revocation
// and access changes apply immediately). Unknown, revoked or malformed tokens,
// and tokens whose user has no app_users row, are ErrTokenInvalid. A token
// whose user lacks a permission still resolves: the caller decides what the
// token and its owner must be allowed to do.
func (s *Store) UserForToken(ctx context.Context, plain string) (TokenAuth, error) {
	if !validTokenForm(plain) {
		return TokenAuth{}, ErrTokenInvalid
	}
	var a TokenAuth
	var revoked bool
	err := s.pool.QueryRow(ctx, `
		SELECT t.id, t.user_id, t.revoked_at IS NOT NULL, t.can_scan, t.can_read_kills,
			u.can_lookup, u.can_read_api
		FROM api_tokens t JOIN app_users u ON u.user_id = t.user_id
		WHERE t.token_hash = $1`, hashToken(plain)).Scan(&a.TokenID, &a.UserID, &revoked,
		&a.Perms.Scan, &a.Perms.ReadKills, &a.OwnerLookup, &a.OwnerReadAPI)
	if errors.Is(err, pgx.ErrNoRows) {
		return TokenAuth{}, ErrTokenInvalid
	}
	if err != nil {
		return TokenAuth{}, fmt.Errorf("look up token: %w", err)
	}
	if revoked {
		return TokenAuth{}, ErrTokenInvalid
	}
	if _, err := s.pool.Exec(ctx, `
		UPDATE api_tokens SET last_used_at = NOW()
		WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < NOW() - make_interval(secs => $2))`,
		a.TokenID, lastUsedInterval.Seconds()); err != nil {
		log.Printf("update token last_used_at: %v", err)
	}
	return a, nil
}
