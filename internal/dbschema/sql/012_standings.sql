-- Blue and watch lists. owner_user_id NULL is the server list (kept by user
-- managers); otherwise the row is that user's personal entry, removed with
-- the user. An entity is on a list at most once: re-adding updates it.
CREATE TABLE IF NOT EXISTS standings (
    id            BIGSERIAL PRIMARY KEY,
    owner_user_id TEXT REFERENCES app_users (user_id) ON DELETE CASCADE,
    kind          TEXT NOT NULL CHECK (kind IN ('character', 'corporation', 'alliance')),
    entity_id     BIGINT NOT NULL CHECK (entity_id > 0),
    name          TEXT NOT NULL,
    standing      TEXT NOT NULL CHECK (standing IN ('blue', 'watch')),
    -- The least level of a watched entity; '' for blue.
    level         TEXT NOT NULL DEFAULT '' CHECK (level IN ('', 'high', 'caution')),
    note          TEXT NOT NULL DEFAULT '',
    added_by      TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX IF NOT EXISTS standings_entity_idx
    ON standings ((COALESCE(owner_user_id, '')), kind, entity_id);
