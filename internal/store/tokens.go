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

var (
	// ErrTokenInvalid means the token is malformed, unknown or revoked.
	ErrTokenInvalid = errors.New("invalid token")
	// ErrNoAccess means the token is valid but its user lacks lookup access.
	ErrNoAccess = errors.New("user has no access")
)

const (
	tokenPrefix = "ets_"
	// tokenRandomBytes is the secret's size; the encoded token length follows.
	tokenRandomBytes = 32
	tokenLen         = len(tokenPrefix) + 43 // base64url of 32 bytes, unpadded
	// lastUsedInterval bounds how often a busy token writes last_used_at.
	lastUsedInterval = time.Minute
)

// Token is a desktop API token's metadata; the secret is never stored.
type Token struct {
	ID         string
	UserID     string
	Name       string
	CreatedAt  time.Time
	LastUsedAt *time.Time
	RevokedAt  *time.Time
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

const tokenColumns = `id, user_id, name, created_at, last_used_at, revoked_at`

func scanToken(row pgx.Row) (Token, error) {
	var t Token
	err := row.Scan(&t.ID, &t.UserID, &t.Name, &t.CreatedAt, &t.LastUsedAt, &t.RevokedAt)
	return t, err
}

// CreateToken mints a token for an existing user (ErrUserNotFound otherwise,
// so a concurrent RemoveUser cannot leave a live token behind: the insert
// share-locks the user row that RemoveUser locks). The plain value is returned once;
// only its SHA-256 is stored.
func (s *Store) CreateToken(ctx context.Context, userID, name string) (string, Token, error) {
	secret := make([]byte, tokenRandomBytes)
	if _, err := rand.Read(secret); err != nil {
		return "", Token{}, err
	}
	plain := tokenPrefix + base64.RawURLEncoding.EncodeToString(secret)
	id, err := randomToken(12)
	if err != nil {
		return "", Token{}, err
	}
	tok, err := scanToken(s.pool.QueryRow(ctx, `
		INSERT INTO api_tokens (id, user_id, name, token_hash)
		SELECT $1, u.user_id, $3, $4 FROM app_users u WHERE u.user_id = $2 FOR SHARE OF u
		RETURNING `+tokenColumns, id, userID, name, hashToken(plain)))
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

// UserForToken resolves a plain token on every call (no cache, so revocation
// and access changes apply immediately). Unknown, revoked or malformed tokens,
// and tokens whose user has no app_users row,
// are ErrTokenInvalid; a token whose user lacks can_lookup is
// ErrNoAccess, returned together with the user ID so the caller can apply
// configured super-admins.
func (s *Store) UserForToken(ctx context.Context, plain string) (userID, tokenID string, err error) {
	if len(plain) != tokenLen || !strings.HasPrefix(plain, tokenPrefix) {
		return "", "", ErrTokenInvalid
	}
	var revoked, canLookup bool
	err = s.pool.QueryRow(ctx, `
		SELECT t.id, t.user_id, t.revoked_at IS NOT NULL, u.can_lookup
		FROM api_tokens t JOIN app_users u ON u.user_id = t.user_id
		WHERE t.token_hash = $1`, hashToken(plain)).Scan(&tokenID, &userID, &revoked, &canLookup)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", ErrTokenInvalid
	}
	if err != nil {
		return "", "", fmt.Errorf("look up token: %w", err)
	}
	if revoked {
		return "", "", ErrTokenInvalid
	}
	if _, err := s.pool.Exec(ctx, `
		UPDATE api_tokens SET last_used_at = NOW()
		WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < NOW() - make_interval(secs => $2))`,
		tokenID, lastUsedInterval.Seconds()); err != nil {
		log.Printf("update token last_used_at: %v", err)
	}
	if !canLookup {
		return userID, tokenID, ErrNoAccess
	}
	return userID, tokenID, nil
}
