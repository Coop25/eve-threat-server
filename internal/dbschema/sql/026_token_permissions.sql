-- What each token may do, and who may create tokens that read kill activity.
-- Tokens made before this only sent scans, and stay that way.
ALTER TABLE api_tokens ADD COLUMN IF NOT EXISTS can_scan BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE api_tokens ADD COLUMN IF NOT EXISTS can_read_kills BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE app_users ADD COLUMN IF NOT EXISTS can_read_api BOOLEAN NOT NULL DEFAULT FALSE;
