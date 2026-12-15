# Sign in with EVE Online Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add EVE SSO as a second login next to Discord, with per-character access granted by admins exactly like Discord IDs, and EVE characters on the users page linking to zKillboard.

**Architecture:** EVE SSO is a second OAuth provider inside the existing `authService` (`internal/web/auth.go`): it shares the state cookie, session JWT, session versions and access checks. EVE users are stored as `eve:<characterID>` in the existing `app_users` table (TEXT key, no migration). `/auth/login` becomes a chooser page only when both providers are configured.

**Tech Stack:** Go 1.x `net/http`, Postgres via pgx (`internal/store`), vanilla JS in `static/` tested with `node --test scripts/*.test.cjs`.

**Spec:** `docs/superpowers/specs/2026-12-15-eve-sso-login-design.md`

## Global Constraints

- EVE user ID format: `eve:<characterID>`, where characterID is 8–10 digits, no leading zero, ≤ 2147483647. Discord IDs stay bare 17–20 digits.
- EVE endpoints: authorize `https://login.eveonline.com/v2/oauth/authorize`, token `https://login.eveonline.com/v2/oauth/token`. Request no scopes (omit the `scope` parameter).
- Accepted JWT `iss`: `https://login.eveonline.com` or `login.eveonline.com`. `aud` must contain the client ID. `sub` is `CHARACTER:EVE:<id>`.
- Portrait URL stored as `https://images.evetech.net/characters/<id>/portrait` (the `size` query is added in the browser).
- zKillboard link: `https://zkillboard.com/character/<id>/`, `target="_blank" rel="noopener"`.
- Config: `ETS_EVE_CLIENT_ID`, `ETS_EVE_CLIENT_SECRET`, `ETS_EVE_REDIRECT_URL` (default `ETS_PUBLIC_BASE_URL` + `/auth/eve/callback`).
- Discord's `/auth/callback` URL and Discord-only behavior must not change.
- UI wording says "capsuleer", not "pilot".
- Commits end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- `task lint` (gofmt) and `task test` must pass. The tests need `ETS_TEST_DATABASE_URL` and `task dev-db-up`.

## Review Focus

1. An EVE token whose `aud` doesn't include our client ID, or whose `iss` is another host: the login must fail (502), not sign anyone in. Test it in Task 2.
2. An EVE character ID typed into the add form with surrounding spaces or a leading zero: reject it, as Discord IDs with spaces are rejected today. Test it in Task 1.
3. A Discord-only deployment: `/auth/login` must still redirect straight to Discord, and the existing `client.login` helper must keep working unchanged. Test it in Task 2.
4. Removing or patching an EVE user whose path ID contains `:`: `DELETE /api/admin/users/eve:2117654321` must work, and so must its `%3A`-encoded form. Test it in Task 1.
5. The EVE portrait size requested by the chat member list (48px): EVE's image server only serves powers of two, so 48 must become 64. Test it in Task 4.

---

### Task 1: User ID rules and the admin routes

**Files:**
- Create: `internal/web/userid.go`, `internal/web/userid_test.go`
- Modify: `internal/web/handlers_admin_users.go` (three `validSnowflake` calls), `internal/web/auth_test.go` (`TestAddUserRejectsNonSnowflake`)

**Interfaces:**
- Produces:
  - `func normalizeUserID(raw string) (string, bool)`: for the add form. A bare 17–20 digit ID is returned as is (Discord). `eve:<n>`, or a bare `<n>` of 8–10 digits, is returned as `eve:<n>`. Anything else returns false. No trimming.
  - `func validUserID(id string) bool`: canonical forms only (a bare snowflake, or `eve:<n>`).
  - `func eveCharacterID(id string) (int64, bool)`: the character ID from `eve:<n>`.
  - `func userProvider(id string) string`: `"eve"` or `"discord"`.
  - `validSnowflake` stays: the Discord profile check still uses it.

- [ ] **Step 1: Write the failing unit tests in `userid_test.go`**

  Write `TestNormalizeUserID` as a table:
  - `"200000000000000002"` → itself, true.
  - `"2117654321"` → `"eve:2117654321"`, true.
  - `"eve:90000001"` → `"eve:90000001"`, true.
  - Each of `""`, `"123"`, `"1234567890123456"`, `" 2117654321"`, `"2117654321 "`, `"02117654321"`, `"eve:0123456789"`, `"eve:2147483648"`, `"eve:"`, `"EVE:2117654321"`, `"eve:12a45678"`, `"../etc/passwd"` → `""`, false.

  Write `TestValidUserIDCanonicalOnly`:
  - `validUserID("2117654321")` is false, because a bare EVE ID isn't canonical.
  - `validUserID("eve:2117654321")` is true.
  - `validUserID("200000000000000002")` is true.

  Write `TestUserProvider`: `eve:1…` gives `"eve"`, and a snowflake gives `"discord"`.

- [ ] **Step 2: Add the integration test `TestAdminAddsEVECharacter` in `auth_test.go`**

  The admin logs in, then:
  - POST `{"user_id":"2117654321","can_lookup":true}` → 201, and the body contains `"user_id":"eve:2117654321"`.
  - PATCH `/api/admin/users/eve:2117654321` with `{"can_manage_users":true}` → 200.
  - DELETE `/api/admin/users/eve%3A2117654321` → 204.
  - DELETE `/api/admin/users/2117654321` → 400.

  Also update `TestAddUserRejectsNonSnowflake`, renamed to `TestAddUserRejectsInvalidID`: it keeps every current case (all still invalid) and adds `"eve:123"` and `" 2117654321"`.

- [ ] **Step 3: Run the tests and see them fail**

  Run `go test ./internal/web -run 'TestNormalizeUserID|TestValidUserID|TestUserProvider|TestAdminAddsEVECharacter|TestAddUserRejectsInvalidID'`. Expected: they fail with `undefined: normalizeUserID`, then a 400 on the EVE add.

- [ ] **Step 4: Implement `userid.go`, then switch the routes**

  - `handleAddUser`: `id, ok := normalizeUserID(body.UserID)`. On failure, the error text is `user_id must be a Discord user ID (17-20 digits) or an EVE character ID`. Use `id` from then on, including the super-admin check.
  - `handleUpdateUser` and `handleRemoveUser`: use `validUserID(id)`.

- [ ] **Step 5: Run `go test ./internal/web`. Expected: PASS**

- [ ] **Step 6: Commit** `feat(auth): accept EVE character IDs as users`

---

### Task 2: EVE SSO login, the login chooser and config

**Files:**
- Create: `internal/web/eve_sso.go`, `internal/web/eve_sso_test.go`, `static/login.html`
- Modify: `internal/web/auth.go`, `internal/web/auth_handlers.go`, `internal/web/server.go` (`routeAuth`), `internal/config/config.go`, `internal/app/app.go` (`webDeps`), `internal/web/auth_test.go` (`newEnv`), `.env.example`, `README.md`

**Interfaces:**
- Consumes: `eveCharacterID`, `userProvider` (Task 1).
- Produces:
  - Six new `AuthConfig` fields: `EVEClientID`, `EVEClientSecret`, `EVERedirectURL`, and the overrides `EVEAuthorizeURL` and `EVETokenURL` (defaulting to the Global Constraints URLs).
  - `type loginProfile struct{ ID, Name, AvatarURL string }`. `completeLogin(ctx, p loginProfile)` replaces the `discordProfile` parameter. The Discord callback maps its profile to this, keeping the current name and avatar rules.
  - `func (a *authService) eveEnabled(r *http.Request) bool` and `func (a *authService) eveRedirectURL(r *http.Request) string`. On the LAN listener the redirect is built from the request's Host with path `/auth/eve/callback`, mirroring `redirectURL`.
  - `func (a *authService) eveLoginURL(r *http.Request, state string) string`: `response_type=code`, `client_id`, `redirect_uri` and `state`, with no `scope`.
  - `func (a *authService) eveExchangeCode(ctx context.Context, code string) (string, error)`: POSTs a form with `grant_type=authorization_code` and `code`, using HTTP Basic `client_id:secret`, and returns `access_token`.
  - `func parseEVEToken(token, clientID string, now time.Time) (loginProfile, error)`: decodes the JWT payload without checking the signature, validates `iss`, `aud` (a string or an array), `exp` and `sub`, and requires a non-empty `name`. It returns `ID: "eve:<n>"`, `Name: name`, and `AvatarURL: https://images.evetech.net/characters/<n>/portrait`.
  - Routes, all wrapped in `rateLimitByIP`:
    - `GET /auth/login`: serves `login.html` when both providers are enabled, redirects straight to the one that is enabled, and returns 503 when none is.
    - `GET /auth/discord`: today's Discord start.
    - `GET /auth/eve`: the EVE start, with the same state cookie as Discord.
    - `GET /auth/eve/callback`: checks state, exchanges the code, parses the token, then calls `completeLogin`, with the same cookie, return-path and access-needed logic as `handleCallback`.
  - Config fields `EVEClientID`, `EVEClientSecret` and `EVERedirectURL` (envconfig `EVE_CLIENT_ID` and so on). `webDeps` fills in the default redirect.

- [ ] **Step 1: Write the failing parser tests in `eve_sso_test.go`**

  Add a test helper `fakeEVEJWT(claims map[string]any) string`: base64url JSON header, then the payload, then `.sig`. Then write `TestParseEVEToken`, where the valid claims are:
  `{"sub":"CHARACTER:EVE:2117654321","name":"Some Capsuleer","iss":"https://login.eveonline.com","aud":["cid-eve","EVE Online"],"exp":now+600}`
  - The valid claims return ID `eve:2117654321`, the name, and the portrait URL.
  - `iss` `"login.eveonline.com"` is also accepted.
  - `aud` as the single string `"cid-eve"` is accepted.
  - Each of these is an error: `aud` without `cid-eve`; `iss` `"https://evil.example"`; an expired `exp`; `sub` `"CHARACTER:EVE:abc"`; `sub` `"CORPORATION:EVE:1"`; an empty `name`; a token with 2 parts; a payload that isn't base64.

- [ ] **Step 2: Write the failing flow tests**

  In `newEnv`, add a fake EVE server next to the Discord one:
  - `/authorize` isn't used.
  - `/token` checks Basic auth `cid-eve:secret-eve` (401 otherwise) and returns `{"access_token": fakeEVEJWT(...)}`. The code is the character ID, and `aud` is `["cid-eve","EVE Online"]`. A code of `badaud` returns a token whose `aud` is `["other"]`.

  The EVE fields are left unset in the default env. Add `newEnvWithEVE(t)`, which sets them and rebuilds `e.app`. Add a client helper `loginEVE(charID string) *http.Response` that mirrors `login`, using `/auth/eve` and `/auth/eve/callback`.

  Then write the tests:
  - `TestEVELoginUnknownCharacterGetsAccessNeeded`: the callback redirects to `/access-needed`, the page contains `eve:2117654321`, and `/api/me` reports no lookup access.
  - `TestEVELoginAddedCharacterHasAccess`: the admin adds `2117654321`, the EVE login redirects to `/`, `/api/me` grants lookup with username `Char 211`, and the user's row has the portrait avatar.
  - `TestEVESuperAdminFromEnv`: with `SuperAdminUserIDs: []string{adminID, "eve:90000001"}`, the EVE login of `90000001` is a super-admin.
  - `TestEVECallbackRejectsWrongAudience`: code `badaud` returns 502 and sets no session cookie.
  - `TestEVECallbackRejectsBadState`: mirrors `TestCallbackRejectsBadState` on `/auth/eve/callback`.
  - `TestLoginChooser`:
    - With both providers set, `GET /auth/login` returns 200 and the body links `/auth/discord` and `/auth/eve`.
    - In the default env (Discord only), it still returns 302 to the Discord authorize URL, which the existing `login` helper covers.
    - With EVE only (Discord ID cleared), it returns 302 to the EVE authorize URL, and that URL has no `scope` parameter.
  - Add `"login.html": {Data: []byte(`<a href="/auth/discord"></a><a href="/auth/eve"></a>`)}` to the MapFS.

  The fake `/token` returns `name` = `"Char " + code[:3]`.

- [ ] **Step 3: Run `go test ./internal/web -run 'EVE|LoginChooser'`. Expected: FAIL (undefined symbols)**

- [ ] **Step 4: Implement it**

  Build the pieces in the Interfaces block.
  - The EVE callback logs failures as `eve login failed: %v`, and both the token-exchange and the token-parse failures answer 502 `eve login failed`.
  - `handleLogin` becomes the chooser. Move the current body into `handleDiscordLogin`.
  - `static/login.html`: two link-buttons, "Sign in with Discord" (`/auth/discord`) and "Sign in with EVE Online" (`/auth/eve`), styled like `access-needed.html` and linking the favicon (`scripts/static.test.cjs` checks for it). It starts with `<!doctype html>`.
  - `.env.example`: add a "EVE Online login" block after the Discord one, with the three settings and comments in the house style: register at developers.eveonline.com as "Authentication Only", with callback `<public base>/auth/eve/callback`, plus the LAN-listener note.
  - `README.md`: add a "### EVE Online application (optional)" subsection after the Discord application section, and in the add-user steps mention that EVE users see `eve:<id>` on the access-needed page.

- [ ] **Step 5: Run `go test ./... && node --test scripts/*.test.cjs`. Expected: PASS**

- [ ] **Step 6: Commit** `feat(auth): sign in with EVE Online`

---

### Task 3: Provider-aware wording on the server-rendered pages

**Files:**
- Modify: `internal/web/access.go` (`handleMe` and `handleAccessNeeded`), `static/access-needed.html`, `internal/web/auth_test.go` (`pageHTML` const), `internal/web/eve_sso_test.go`

**Interfaces:**
- Consumes: `userProvider` (Task 1).
- Produces: `/api/me` gains `"provider": "discord" | "eve"` inside `user`. The access-needed page replaces `{{ID_KIND}}` with `Discord user ID` or `EVE character ID`.

- [ ] **Step 1: Write the failing tests**

  Change `pageHTML` to `<p>{{ID_KIND}}</p><code id="uid">{{USER_ID}}</code>`.
  - `TestEVELoginUnknownCharacterGetsAccessNeeded` also asserts the page contains `EVE character ID`.
  - `TestLoginUnknownUserGetsAccessNeeded` asserts `Discord user ID`.
  - Add `TestMeReportsProvider`: an EVE session's `/api/me` has `"provider":"eve"`, and a Discord session's has `"provider":"discord"`.

- [ ] **Step 2: Run `go test ./internal/web -run 'AccessNeeded|MeReportsProvider'`. Expected: FAIL**

- [ ] **Step 3: Implement it**

  In `access-needed.html` the sentence becomes "Send this {{ID_KIND}} to an admin:".

- [ ] **Step 4: Run `go test ./internal/web`. Expected: PASS**

- [ ] **Step 5: Commit** `feat(auth): name the right ID kind on access-needed and /api/me`

---

### Task 4: Front end — the add form, the users list, avatars and the "signed in with" text

**Files:**
- Modify: `static/common.js` (`avatarImg` plus two helpers), `static/admin.js` (`addUserError`, `renderUsers`), `static/admin.html` (add-form label and help), `static/app.js` (around line 1772), `static/index.html` (line 105), `static/profile.js` (around line 166), `static/profile.html` (line 47), `static/styles.css`, `scripts/preview-fixtures.js` (line 678), `scripts/app.test.cjs`, `scripts/admin.test.cjs`

**Interfaces:**
- Consumes: `/api/me` `user.provider` (Task 3), and user IDs of the form `eve:<n>` (Task 1).
- Produces, in `common.js`:
  - `zkillCharacterURL(id: string): string`: `https://zkillboard.com/character/<n>/` for `eve:<n>`, or `""` otherwise.
  - `avatarImg(url, size)`: also accepts the prefix `https://images.evetech.net/characters/`. For EVE it rounds `size` up to the next of 32, 64, 128, 256 or 512.

- [ ] **Step 1: Write the failing tests**

  In `app.test.cjs`:
  - `avatarImg("https://images.evetech.net/characters/2117654321/portrait", 48)` contains `portrait?size=64`.
  - With size 128 it contains `size=128`.
  - `"https://images.evetech.net/types/1/icon"` returns `""`.
  - The Discord cases stay unchanged.
  - `zkillCharacterURL("eve:2117654321") === "https://zkillboard.com/character/2117654321/"`, and `zkillCharacterURL("200000000000000002") === ""`.

  In `admin.test.cjs`:
  - `addUserError` returns `""` for `2117654321`, `eve:2117654321` and an 18-digit ID.
  - It returns a non-empty error for `123`, `eve:12` and `abc`.
  - `renderUsers([{user_id:"eve:2117654321", username:"Some Capsuleer", can_lookup:true}], {}, "x")` contains `href="https://zkillboard.com/character/2117654321/"`, `target="_blank"`, `rel="noopener"` and `>EVE<`.
  - A Discord row contains no `zkillboard`.

- [ ] **Step 2: Run `node --test scripts/app.test.cjs scripts/admin.test.cjs`. Expected: FAIL**

- [ ] **Step 3: Implement it**

  - `admin.js`:
    - The regex becomes `/^(?:[0-9]{17,20}|(?:eve:)?[1-9][0-9]{7,9})$/`, and the error text is "Enter a Discord user ID (17 to 20 digits) or an EVE character ID."
    - In `renderUsers`, an EVE row wraps the escaped name in the zKill link and adds `<span class="adm-badge-you adm-badge-eve">EVE</span>`.
  - `admin.html`: the label becomes "Discord user ID or EVE character ID", and the side text becomes "by Discord or EVE ID". Add an EVE line to the help: "EVE: they see their eve:… ID on the access-needed page after signing in with EVE."
  - `index.html`: replace `(Discord)` with `(<span id="who-via">Discord</span>)`. `app.js` sets it to `EVE` when `state.me.user.provider === "eve"`.
  - `profile.html`: wrap the text in `<span id="acct-via">Signed in with Discord</span>` and give the svg `id="acct-via-icon"`. For EVE, `profile.js` sets the text to "Signed in with EVE Online" and hides the icon.
  - `styles.css`: `.adm-badge-eve` gets a distinct accent color.
  - `preview-fixtures.js`: the add-user check uses the same regex, and the preview "me" gains `provider: "discord"`.

- [ ] **Step 4: Run `task test` and `task lint`. Expected: PASS**

- [ ] **Step 5: Commit** `feat(admin): EVE characters on the users page link to zKillboard`
