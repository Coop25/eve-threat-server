-- Proximity check radius for the threat score; 0 (the default) turns it off.
ALTER TABLE user_settings ADD COLUMN IF NOT EXISTS nearby_jumps INTEGER NOT NULL DEFAULT 0;
