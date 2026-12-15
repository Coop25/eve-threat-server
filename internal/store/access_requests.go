package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// maxAccessRequests caps the access_requests list; the least recently seen
// are dropped first, so a flood of sign-ins cannot grow it without bound.
const maxAccessRequests = 200

// AccessRequest is someone who signed in without access.
type AccessRequest struct {
	UserID      string
	Username    string
	AvatarURL   string
	Attempts    int
	FirstSeenAt time.Time
	LastSeenAt  time.Time
}

// RecordAccessRequest notes a sign-in by a user with no access: a new row, or
// one more attempt with the profile refreshed.
func (s *Store) RecordAccessRequest(ctx context.Context, d DiscordUser) error {
	id := strings.TrimSpace(d.ID)
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO access_requests (user_id, username, avatar_url)
		VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE
		SET username = EXCLUDED.username, avatar_url = EXCLUDED.avatar_url,
			attempts = access_requests.attempts + 1, last_seen_at = NOW()`,
		id, d.Username, d.AvatarURL); err != nil {
		return fmt.Errorf("record access request: %w", err)
	}
	if _, err := s.pool.Exec(ctx, `
		DELETE FROM access_requests WHERE user_id IN (
			SELECT user_id FROM access_requests ORDER BY last_seen_at DESC, user_id OFFSET $1)`,
		maxAccessRequests); err != nil {
		return fmt.Errorf("prune access requests: %w", err)
	}
	return nil
}

// ListAccessRequests returns the requests, most recently seen first.
func (s *Store) ListAccessRequests(ctx context.Context) ([]AccessRequest, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT user_id, username, avatar_url, attempts, first_seen_at, last_seen_at
		FROM access_requests ORDER BY last_seen_at DESC, user_id`)
	if err != nil {
		return nil, fmt.Errorf("list access requests: %w", err)
	}
	defer rows.Close()
	var out []AccessRequest
	for rows.Next() {
		var r AccessRequest
		if err := rows.Scan(&r.UserID, &r.Username, &r.AvatarURL, &r.Attempts, &r.FirstSeenAt, &r.LastSeenAt); err != nil {
			return nil, fmt.Errorf("scan access request: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DismissAccessRequest deletes the request, if there is one.
func (s *Store) DismissAccessRequest(ctx context.Context, userID string) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM access_requests WHERE user_id = $1`, strings.TrimSpace(userID)); err != nil {
		return fmt.Errorf("dismiss access request: %w", err)
	}
	return nil
}
