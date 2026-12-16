ALTER TABLE ship_types ADD COLUMN IF NOT EXISTS group_name TEXT NOT NULL DEFAULT '';

-- Force a static-data reload (the build no longer matches EVE Ref's) so
-- existing installs pick up ship group names for the kill feed, while the old
-- data stays in use meanwhile.
UPDATE static_meta SET value = value || '+groups' WHERE key = 'build';
