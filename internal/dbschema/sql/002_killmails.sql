CREATE TABLE IF NOT EXISTS killmails (
    killmail_id           BIGINT PRIMARY KEY,
    hash                  TEXT NOT NULL,
    killmail_time         TIMESTAMPTZ NOT NULL,
    solar_system_id       INTEGER NOT NULL,
    victim_character_id   BIGINT NOT NULL DEFAULT 0,
    victim_corporation_id BIGINT NOT NULL DEFAULT 0,
    victim_alliance_id    BIGINT NOT NULL DEFAULT 0,
    victim_ship_type_id   INTEGER NOT NULL DEFAULT 0,
    attacker_count        INTEGER NOT NULL DEFAULT 0,
    labels                TEXT[] NOT NULL DEFAULT '{}',
    npc                   BOOLEAN NOT NULL DEFAULT FALSE,
    solo                  BOOLEAN NOT NULL DEFAULT FALSE,
    awox                  BOOLEAN NOT NULL DEFAULT FALSE,
    total_value           DOUBLE PRECISION NOT NULL DEFAULT 0,
    labels_source         TEXT NOT NULL CHECK (labels_source IN ('live', 'enriched', 'archive')),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS killmails_time_idx ON killmails (killmail_time);

CREATE TABLE IF NOT EXISTS killmail_attackers (
    killmail_id    BIGINT NOT NULL REFERENCES killmails (killmail_id) ON DELETE CASCADE,
    killmail_time  TIMESTAMPTZ NOT NULL,
    character_id   BIGINT NOT NULL DEFAULT 0,
    corporation_id BIGINT NOT NULL DEFAULT 0,
    alliance_id    BIGINT NOT NULL DEFAULT 0,
    ship_type_id   INTEGER NOT NULL DEFAULT 0,
    final_blow     BOOLEAN NOT NULL DEFAULT FALSE
);

CREATE INDEX IF NOT EXISTS killmail_attackers_killmail_idx ON killmail_attackers (killmail_id);
CREATE INDEX IF NOT EXISTS killmail_attackers_char_idx ON killmail_attackers (character_id, killmail_time DESC);
CREATE INDEX IF NOT EXISTS killmail_attackers_corp_idx ON killmail_attackers (corporation_id, killmail_time DESC);
CREATE INDEX IF NOT EXISTS killmail_attackers_alliance_idx ON killmail_attackers (alliance_id, killmail_time DESC);
