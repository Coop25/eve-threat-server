-- Extra logins (a Discord account or an EVE character) linked to an account.
-- An account's own user_id is its primary login and is never listed here.
-- Signing in with a login_id opens the account it is linked to.
CREATE TABLE IF NOT EXISTS user_logins (
    login_id     TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES app_users (user_id) ON DELETE CASCADE,
    username     TEXT NOT NULL DEFAULT '',
    avatar_url   TEXT NOT NULL DEFAULT '',
    linked_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_used_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS user_logins_user_idx ON user_logins (user_id);
