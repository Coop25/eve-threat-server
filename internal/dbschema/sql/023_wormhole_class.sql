-- Wormhole class (EVE Ref wormhole_class_id: 1-6 = C1-C6, 12 Thera,
-- 13 shattered, 14-18 Drifter) for the galaxy map's J-space blocks. A
-- system's own class wins over its region's; NULL when it has none.
ALTER TABLE systems ADD COLUMN IF NOT EXISTS wormhole_class SMALLINT;
ALTER TABLE regions ADD COLUMN IF NOT EXISTS wormhole_class SMALLINT;

-- Force a static-data reload so existing installs pick up the classes, while
-- the old data stays in use meanwhile.
UPDATE static_meta SET value = value || '+wh' WHERE key = 'build';
