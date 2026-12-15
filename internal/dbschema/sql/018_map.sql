ALTER TABLE systems ADD COLUMN IF NOT EXISTS x DOUBLE PRECISION, ADD COLUMN IF NOT EXISTS y DOUBLE PRECISION;

CREATE TABLE IF NOT EXISTS regions (
    region_id INTEGER PRIMARY KEY,
    name      TEXT NOT NULL
);

-- Force a static-data reload so existing installs pick up positions and regions.
DELETE FROM static_meta WHERE key = 'build';
