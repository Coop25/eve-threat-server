-- Intel sessions. Every user has one personal session (shared = false). A
-- channel is a shared session with a share_token; a user owns at most one
-- open channel. A user is in at most one channel (no membership row means
-- they are in their personal session).
CREATE TABLE IF NOT EXISTS intel_sessions (
    id            TEXT PRIMARY KEY,
    owner_user_id TEXT NOT NULL,
    shared        BOOLEAN NOT NULL DEFAULT FALSE,
    share_token   TEXT,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    ended_at      TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS intel_sessions_personal_idx
    ON intel_sessions (owner_user_id) WHERE NOT shared;
CREATE UNIQUE INDEX IF NOT EXISTS intel_sessions_open_channel_idx
    ON intel_sessions (owner_user_id) WHERE shared AND ended_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS intel_sessions_token_idx
    ON intel_sessions (share_token) WHERE share_token IS NOT NULL;

CREATE TABLE IF NOT EXISTS intel_session_members (
    user_id   TEXT PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES intel_sessions (id) ON DELETE CASCADE,
    joined_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS intel_session_members_session_idx ON intel_session_members (session_id);

-- solar_system_id 0 means the scan named no known system.
CREATE TABLE IF NOT EXISTS intel_scans (
    id                BIGSERIAL PRIMARY KEY,
    session_id        TEXT NOT NULL REFERENCES intel_sessions (id) ON DELETE CASCADE,
    submitted_by      TEXT NOT NULL DEFAULT '',
    scanner_character TEXT NOT NULL DEFAULT '',
    solar_system_id   INTEGER NOT NULL DEFAULT 0,
    pilot_names       TEXT[] NOT NULL DEFAULT '{}',
    source            TEXT NOT NULL CHECK (source IN ('paste', 'desktop')),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS intel_scans_session_idx ON intel_scans (session_id, solar_system_id, created_at DESC);
CREATE INDEX IF NOT EXISTS intel_scans_created_idx ON intel_scans (created_at);

CREATE TABLE IF NOT EXISTS user_settings (
    user_id             TEXT PRIMARY KEY,
    window_seconds      BIGINT NOT NULL,
    space_filter        TEXT NOT NULL,
    include_structures  BOOLEAN NOT NULL,
    include_deployables BOOLEAN NOT NULL,
    include_padding     BOOLEAN NOT NULL,
    high_threat_kills   INTEGER NOT NULL,
    high_threat_ganks   INTEGER NOT NULL,
    alert_sound         BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
