-- Users are added by an admin by Discord user ID. A login for an unknown ID
-- grants nothing. session_version is bumped on every permission change,
-- logout and removal so signed session cookies stop validating at once.
CREATE TABLE IF NOT EXISTS app_users (
    user_id          TEXT PRIMARY KEY,
    username         TEXT NOT NULL DEFAULT '',
    avatar_url       TEXT NOT NULL DEFAULT '',
    can_lookup       BOOLEAN NOT NULL DEFAULT FALSE,
    can_manage_users BOOLEAN NOT NULL DEFAULT FALSE,
    session_version  BIGINT NOT NULL DEFAULT 1,
    last_active_at   TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Removed users. session_version keeps the last issued version so a re-add
-- starts strictly higher and any token minted before the removal stays dead.
CREATE TABLE IF NOT EXISTS app_user_readd_required (
    user_id         TEXT PRIMARY KEY,
    session_version BIGINT NOT NULL DEFAULT 1,
    blocked_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
