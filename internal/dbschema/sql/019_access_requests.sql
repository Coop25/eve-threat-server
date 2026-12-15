-- Sign-ins by people who have no access yet, so an admin can see and add
-- them. One row per user ID; a sign-in again bumps attempts and last_seen_at.
-- Adding the user or dismissing the request deletes the row.
CREATE TABLE IF NOT EXISTS access_requests (
    user_id       TEXT PRIMARY KEY,
    username      TEXT NOT NULL DEFAULT '',
    avatar_url    TEXT NOT NULL DEFAULT '',
    attempts      INTEGER NOT NULL DEFAULT 1,
    first_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_seen_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS access_requests_last_seen_idx ON access_requests (last_seen_at DESC);
