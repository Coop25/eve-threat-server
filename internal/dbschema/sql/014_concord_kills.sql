-- CONCORD kills seen in the daily archives: the capsuleer CONCORD killed and
-- when. The backfill marks a highsec archive kill "ganked" when one of its
-- attackers is here within 10 minutes after it. Kept apart from each day's
-- file so a gank just before midnight UTC still finds its CONCORD kill in
-- the next day's file, whichever day is loaded first.
CREATE TABLE IF NOT EXISTS concord_kills (
    killmail_id   BIGINT PRIMARY KEY,
    character_id  BIGINT NOT NULL,
    killmail_time TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS concord_kills_char_idx ON concord_kills (character_id, killmail_time);
CREATE INDEX IF NOT EXISTS concord_kills_time_idx ON concord_kills (killmail_time);
