-- The affiliation refresher picks the cached characters checked longest ago.
CREATE INDEX IF NOT EXISTS characters_affiliation_checked_idx ON characters (affiliation_checked_at);
