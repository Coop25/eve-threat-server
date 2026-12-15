# Sign in with EVE Online

## Intent
Let people sign in with an EVE Online character (EVE SSO) as well as Discord,
so corpmates who don't use Discord can get in. Access works exactly as it does
for Discord: an admin adds the character by its ID, and everyone else lands on
the access-needed page.

## Goals
- An "EVE Online" option on the login page next to Discord.
- Each EVE character is its own account, keyed `eve:<characterID>`, and an admin
  grants access to it like a Discord ID.
- On the admin users page, an EVE character's name links to its zKillboard
  page (`https://zkillboard.com/character/<id>/`, new tab).
- Deployments that configure only Discord behave exactly as they do today.

## Non-goals
- No corporation or alliance grants: grants are per character ID only.
- No linking a Discord account to an EVE character, and no grouping of alts.
- No ESI scopes. EVE SSO is used only to learn who the character is.
- No look-up of characters by name in the add form.

## Anti-goals
- Breaking existing Discord logins or the Discord redirect URL already
  registered with Discord.
- An EVE ID that could ever be mistaken for a Discord ID, or the other way round.

## Approaches
1. **A second OAuth provider inside the existing auth service, with namespaced
   user IDs (chosen).** The state cookie, session JWT, session versions and
   access checks stay as they are. Only the provider calls (authorize URL, code
   exchange, profile) differ. The users table already stores TEXT IDs.
2. A separate EVE users table and session type. That duplicates every access
   check, the admin routes and the revocation logic for no gain.
3. Bare numeric character IDs with no prefix. Character IDs (8–10 digits) and
   Discord IDs (17–20 digits) don't overlap today, but a bare ID hides the
   provider from every reader of the data and makes a later collision silent.

## Decisions
- **User ID:** `eve:<characterID>`, for example `eve:2117654321`. Discord IDs
  stay bare, so existing rows need no migration.
- **Config:** `ETS_EVE_CLIENT_ID`, `ETS_EVE_CLIENT_SECRET`, and
  `ETS_EVE_REDIRECT_URL` (defaults to `ETS_PUBLIC_BASE_URL` +
  `/auth/eve/callback`). EVE login is on when the ID and secret are set.
  On the LAN listener the redirect is built from the request's Host, the same
  way the Discord one is.
- **Routes:**
  - `GET /auth/login`: when both providers are configured, a small page with
    two buttons. When only one is, it redirects straight to that one, which is
    today's behavior.
  - `GET /auth/discord`: starts a Discord login.
  - `GET /auth/callback`: the Discord callback, unchanged.
  - `GET /auth/eve` and `GET /auth/eve/callback`: the EVE login and its
    callback.
  - All of them are rate limited per IP, like the Discord routes today.
- **EVE SSO (v2):** authorize at `https://login.eveonline.com/v2/oauth/authorize`
  with no scopes, and exchange the code at
  `https://login.eveonline.com/v2/oauth/token` with HTTP Basic client
  credentials. The access token is a JWT. Read `sub` (`CHARACTER:EVE:<id>`) and
  `name` from it, and check `iss` (`https://login.eveonline.com` or
  `login.eveonline.com`), that `aud` contains the client ID, and `exp`. The
  signature isn't checked against JWKS, because the token comes straight from
  CCP's token endpoint over TLS (the OIDC code-flow allowance). The URLs can
  be overridden in tests, like the Discord ones.
- **Profile:** the username is the character name. The avatar is
  `https://images.evetech.net/characters/<id>/portrait?size=64`.
- **Access-needed page:** shows the ID to copy (`eve:2117654321` or the Discord
  ID) and wording that fits the provider ("EVE character ID" or "Discord user
  ID").
- **Admin add form and API:** they accept a Discord ID (17–20 digits), an
  `eve:<1–10 digits>` ID, or a bare 1–10 digit number, which is taken as an
  EVE character ID and stored with the `eve:` prefix. One validator,
  `validUserID`, replaces `validSnowflake` wherever an admin route checks a
  user ID. The client-side check matches.
- **Admin users list:** EVE rows show a small "EVE" tag. The name links to
  zKillboard by character ID and opens in a new tab.
- **Super-admins:** `ETS_SUPER_ADMIN_USER_IDS` may list `eve:<id>` entries.
- **Docs:** add the EVE application setup (developers.eveonline.com,
  "Authentication Only", callback URL) to the README, and the new settings to
  `.env.example`.

## Left to the builder
- How the Discord and EVE provider code is split (an interface or two code
  paths) inside `internal/web`.
- The look of the login chooser page, in line with `access-needed.html`.
- Any other place that validates a user ID as a Discord snowflake (desktop
  tokens, channel members): find it and switch it to `validUserID`.
