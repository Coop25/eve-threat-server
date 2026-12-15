ALTER TABLE systems ADD COLUMN IF NOT EXISTS x DOUBLE PRECISION, ADD COLUMN IF NOT EXISTS y DOUBLE PRECISION;

CREATE TABLE IF NOT EXISTS regions (
    region_id INTEGER PRIMARY KEY,
    name      TEXT NOT NULL
);

-- Force a static-data reload (the build no longer matches EVE Ref's) so
-- existing installs pick up positions and regions, while the old data stays
-- in use meanwhile.
UPDATE static_meta SET value = value || '+map' WHERE key = 'build';
