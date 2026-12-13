-- Losses for the kill breakdown. A plain (transactional) build: migrations
-- run before ingest starts, and a boot cancelled mid-build rolls back
-- cleanly instead of leaving an INVALID index that IF NOT EXISTS would skip.
-- Partial: kills with no victim character (structures, deployables) are
-- never looked up.
CREATE INDEX IF NOT EXISTS killmails_victim_char_idx ON killmails (victim_character_id, killmail_time DESC)
    WHERE victim_character_id <> 0;
