-- Coverage tracking for the live feed.
--   caught_up_at:        last time the live ingester reached the head of the
--                        feed (a 404 on the next sequence). Older than a few
--                        minutes means live data may be missing right now.
--   first_checkpoint_at: when the live feed first started. Every UTC day that
--                        lies wholly after it is covered by the live feed
--                        unless an open gap overlaps it.
ALTER TABLE ingest_state ADD COLUMN IF NOT EXISTS caught_up_at TIMESTAMPTZ;
ALTER TABLE ingest_state ADD COLUMN IF NOT EXISTS first_checkpoint_at TIMESTAMPTZ;

-- An install that already follows the feed is counted as live from now on;
-- earlier days keep relying on the backfill.
UPDATE ingest_state SET first_checkpoint_at = now() WHERE seq IS NOT NULL AND first_checkpoint_at IS NULL;

-- LabelMatchRate looks up NPC (CONCORD) kills by victim.
CREATE INDEX IF NOT EXISTS killmails_npc_victim_idx ON killmails (victim_character_id, killmail_time) WHERE npc;
