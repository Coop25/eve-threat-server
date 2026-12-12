-- ESI name cache: characters (with last known affiliation) and corp/alliance names.

CREATE TABLE IF NOT EXISTS characters (
    id                      BIGINT PRIMARY KEY,
    name                    TEXT NOT NULL,
    name_lower              TEXT NOT NULL,
    corporation_id          BIGINT NOT NULL DEFAULT 0,
    alliance_id             BIGINT NOT NULL DEFAULT 0,
    affiliation_checked_at  TIMESTAMPTZ NOT NULL DEFAULT 'epoch'
);
CREATE INDEX IF NOT EXISTS characters_name_lower_idx ON characters (name_lower);

CREATE TABLE IF NOT EXISTS entities (
    id          BIGINT PRIMARY KEY,
    name        TEXT NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
