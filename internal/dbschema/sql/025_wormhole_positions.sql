-- Wormhole systems now keep their 3D position seen from above in x, y, for
-- the shape of each region's cloud on the galaxy map. Force a static-data
-- reload so existing installs pick them up, while the old data stays in use
-- meanwhile.
UPDATE static_meta SET value = value || '+whpos' WHERE key = 'build';
