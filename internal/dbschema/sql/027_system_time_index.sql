-- Kills in a list of systems over the last week, for the kill activity API.
-- A plain (transactional) build, as in 013: migrations run before ingest
-- starts, and a boot cancelled mid-build rolls back cleanly.
CREATE INDEX IF NOT EXISTS killmails_system_time_idx ON killmails (solar_system_id, killmail_time DESC);
