-- Losses for the kill breakdown. Built without blocking ingest; this file must
-- stay a single statement (CONCURRENTLY cannot run in a transaction block).
CREATE INDEX CONCURRENTLY IF NOT EXISTS killmails_victim_char_idx ON killmails (victim_character_id, killmail_time DESC);
