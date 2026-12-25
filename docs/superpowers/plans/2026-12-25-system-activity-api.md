# Kill Activity API Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let an approved user create a token that another tool can use to read kill activity for a list of systems, without giving existing tokens anything new.

**Architecture:** Two permission columns on `api_tokens` and one on `app_users`, checked in one shared bearer-token helper. One store call reads kills, system data and coverage in a single snapshot, a pure package (`internal/activity`) sums them, and a small handler adds the limits. The Profile and Admin pages get the switches.

**Tech Stack:** Go 1.27.4, Postgres 17 (pgx v5), plain JS with JSDoc types.

**Spec:** `docs/superpowers/specs/2026-12-25-system-activity-api-design.md`

## Global Constraints

- Existing tokens stay scan-only; `can_read_api` is off for every existing and new user.
- Limits: 200 systems, 168 hours, 8 KiB body, burst 5 at 1/s per token, 2 queries at once and 1 per owner, 4 s for body, wait and query together.
- Never log or store requested system IDs. Log database errors from this route by code only, never their text. No zKillboard or ESI calls from this route.
- UI copy says "capsuleer", never "pilot".
- Migrations are new files; never edit an applied one. If 026 is taken on `master` by then, use the next free numbers.
- Store and web tests **skip silently** without `ETS_TEST_DATABASE_URL`. Start Docker, run `task dev-db-up`, and set it to `postgres://ets:ets@localhost:55432/ets?sslmode=disable`. A skipped test is not a pass.
- Frontend checks: `node --test scripts/*.test.cjs` and `npx --yes -p typescript@5.9.3 tsc -p tsconfig.json`.

## Review Focus

1. The live feed is down and a system has no kills: the answer must not look like a complete "quiet" (Task 5).
2. An admin switches `can_read_api` off while a group's tool is polling: the next read fails, scans from the same token still work (Task 5).
3. A user without the permission posts `can_read_kills: true` by hand: refused, no token created (Task 2).
4. A tool polls too fast: its reads get 429 and the same owner's scans are unaffected (Task 5).
5. A brand-new server whose static data has not loaded: "try again", never pods counted as ships (Tasks 3 and 5).

## Files

| File | Change |
|---|---|
| `internal/dbschema/sql/026_token_permissions.sql`, `027_system_time_index.sql` | new |
| `internal/store/users.go`, `logins.go`, `tokens.go` | permission and token fields |
| `internal/store/activity.go`, `ingest.go` | new: the snapshot read; coverage works inside a transaction |
| `internal/threat/systemkill.go` | new: whole-kill category |
| `internal/activity/activity.go` | new: the response types; sums kills into systems |
| `internal/web/handlers_activity.go` | new: the endpoint |
| `internal/web/handlers_desktop.go`, `handlers_tokens.go`, `handlers_admin_users.go`, `auth.go`, `access.go`, `server.go` | permission checks and routing |
| `internal/app/app.go` | `deps.Activity = st` |
| `static/profile.*`, `static/admin.*`, `static/styles.css`, `scripts/*` | switches |
| `docker-compose.yml`, `Dockerfile` | longer health check start period |
| `docs/activity-api.md`, `docs/desktop-api.md`, `README.md` | docs |

---

### Task 1: The `can_read_api` user permission

**Files:** Create `026_token_permissions.sql`. Modify `internal/store/users.go`, `internal/store/logins.go`, `internal/web/auth.go`, `access.go`, `handlers_admin_users.go`. Test `internal/store/users_test.go`, `logins_test.go`, `internal/web/auth_test.go`.

**Interfaces — Produces:**
- `store.User.CanReadAPI bool`
- `type store.PermissionPatch struct { Lookup, ManageUsers, ReadAPI *bool }`
- `PatchUserPermissions(ctx, userID string, p PermissionPatch) (User, error)` (replaces the two `*bool` arguments; update the `UserStore` interface and callers)
- `web.Session.CanReadAPI bool`; JSON field `can_read_api` in `/api/me` permissions, admin user views and the admin PATCH body
- `AddUser` keeps its signature

- [ ] **Step 1: Write the failing tests**
  - `TestReadAPIPermission` (store): after `AddUser(ctx, id, true, false)`, `CanReadAPI` is false. Patching `{ReadAPI: &yes}` makes it true, keeps `CanLookup` true and raises `SessionVersion` by 1. Calling `AddUser` again makes it false.
  - Extend the merge test in `logins_test.go`: grant it to `acctB` before linking; after the merge `a.CanReadAPI` is true.
  - `TestAdminGrantsReadAPI` (web): PATCH `{"can_read_api":true}` on a normal user returns 200 with `"can_read_api":true`; after they sign in again, `/api/me` shows it. A non-admin's PATCH gets 403. The super-admin's `/api/me` shows true with nothing set.
- [ ] **Step 2: Run** `go test ./internal/store ./internal/web -run 'ReadAPI|Merge|Link' -v`. Expected: build failure on the new names.
- [ ] **Step 3: Write the migration** (it also serves Task 2)

```sql
-- What each token may do, and who may create tokens that read kill activity.
-- Tokens made before this only sent scans, and stay that way.
ALTER TABLE api_tokens ADD COLUMN IF NOT EXISTS can_scan BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE api_tokens ADD COLUMN IF NOT EXISTS can_read_kills BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE app_users ADD COLUMN IF NOT EXISTS can_read_api BOOLEAN NOT NULL DEFAULT FALSE;
```

- [ ] **Step 4: Implement.** Add the column to `userColumns` and `scanUser`. `AddUser`'s `ON CONFLICT` sets `can_read_api = FALSE`. `mergeAccount` ORs it. Session loading copies it from the row; super-admins get true there and in `userView`. "Nothing to update" now checks all three fields.
- [ ] **Step 5: Run** `go test ./internal/store ./internal/web`. Expected: PASS, with no skips under `-v`.
- [ ] **Step 6: Commit** `feat(admin): permission to create tokens that read kill activity`

### Task 2: Tokens with permissions

**Files:** Modify `internal/store/tokens.go`, `internal/web/handlers_tokens.go`, `handlers_desktop.go`. Test `internal/store/tokens_test.go`, `logins_test.go` (both old signatures are used there), `internal/web/handlers_desktop_test.go`.

**Interfaces**
- Consumes: `User.CanReadAPI`, `Session.CanReadAPI`.
- Produces:
  - `type store.TokenPerms struct { Scan, ReadKills bool }`; `store.Token` gains `Perms TokenPerms`
  - `CreateToken(ctx, userID, name string, p TokenPerms) (string, Token, error)`
  - `type store.TokenAuth struct { UserID, TokenID string; Perms TokenPerms; OwnerLookup, OwnerReadAPI bool }`
  - `UserForToken(ctx, plain string) (TokenAuth, error)`. Missing access is now `OwnerLookup` false, not an error; remove `ErrNoAccess`
  - `type tokenUse int` with `useScan`, `useReadKills`, and `func (s *Server) bearerAuth(w http.ResponseWriter, r *http.Request, use tokenUse) (store.TokenAuth, bool)`, which writes the 401, 403 or 503 itself
  - JSON fields `can_scan` and `can_read_kills` on tokens and in the `POST /api/tokens` body
  - `GET /api/me/endpoint` keeps `url` and adds `activity_url` (`<PublicBaseURL>/api/v1/systems/activity`) only when `sess.CanReadAPI`
  - test helper `mintTokenWith(t *testing.T, c *client, name string, scan, read bool) (plain, id string)`

- [ ] **Step 1: Write the failing tests**
  - `TestTokenPermsStored` (store): create with `{Scan: false, ReadKills: true}`; `ListTokens` and `UserForToken` return exactly those perms, with `OwnerReadAPI` false until patched on.
  - `TestTokenPrefix` (store): a token without scan starts `etsr_`, any other `ets_`; both resolve. The read-only one fails the old check, `len(plain) == 47 && HasPrefix(plain, "ets_")`.
  - `TestTokenUpgrade` (store): drop the three columns and 026's ledger row, insert a token row, call `Migrate`; the token is scan-only and its owner has no `can_read_api`.
  - Extend the merge test: `acctB`'s read token, suspended because B lacks `can_read_api`, works again once merged into an account that has it; a revoked one stays invalid.
  - `TestTokenDefaultsToScanOnly`: POST `{"name":"pc"}` lists as `can_scan` true, `can_read_kills` false, for a user with and without `can_read_api`.
  - `TestTokenReadNeedsPermission`: without `can_read_api`, `{"name":"x","can_read_kills":true}` gets 403 and the list stays empty; `{"name":"x","can_scan":false}` gets 422. With it, both on gets 201, and both off gets 422.
  - `TestEndpointShowsActivity`: with `can_read_api`, `activity_url` is `https://ets.example/api/v1/systems/activity`; without it the field is absent. `url` is unchanged for both.
  - `TestReadOnlyTokenCannotScan`: `mustDesktop(403, plain, `{"text":"Bob"}`)` returns `this token cannot send scans`, and `intel_scans` stays empty.
  - `TestTokenOwnerCheckFails`: with a `UserStore` whose `ListLogins` fails, a scan by an owner who has lookup gets 200 (no login query is needed), and one by an owner without it gets 503.
- [ ] **Step 2: Run** `go test ./internal/store ./internal/web -run Token -v`. Expected: build failure.
- [ ] **Step 3: Implement.** Body fields are `*bool`: missing means scan true, read false. Check "at least one" first (422, `a token must be able to do something`), then `can_read_kills` without `sess.CanReadAPI` (403, `you do not have permission to create this kind of token`). Move the token checks out of `handleDesktopScan` into `bearerAuth`, keeping today's messages. Its order: resolve the token (401, or 503 on a database error); the token's own permission for `use`, for super-admins too (403); then what the owner needs, lookup for both uses and `OwnerReadAPI` for reading. Only if that is missing, ask `accountSuperAdmin`: an error is 503, no is 403.
- [ ] **Step 4: Run** `go test ./internal/store ./internal/web`. Expected: PASS, including every existing desktop test with only signature edits.
- [ ] **Step 5: Commit** `feat(tokens): each token says what it may do`

### Task 3: One snapshot of kills and coverage, and the index

**Files:** Create `027_system_time_index.sql`, `internal/store/activity.go`, `internal/store/activity_test.go`. Modify `internal/store/ingest.go`, `docker-compose.yml`, `Dockerfile`.

**Interfaces — Produces:**

```go
type ActivityKill struct {
	ID                                              int64
	Time                                            time.Time
	SystemID                                        int32
	VictimShipType, VictimShipGroup, VictimCategory int32 // group and category 0: type not in static data
	VictimShipName                                  string
	AttackerCount                                   int // the killmail's, NPCs included
	Capsuleers                                      int // player attackers
	Ganked                                          bool
	AttackerGroups                                  []int32 // distinct ship groups capsuleers flew; no pods or unknown types
	FinalCorpID, FinalAllianceID                    int64
}

type ActivitySnapshot struct {
	Kills      []ActivityKill    // newest first, then highest ID
	Security   map[int32]float64 // the requested systems in the static data
	GroupNames map[int32]string  // names of every group in AttackerGroups
	Holes      []Hole
	CaughtUpAt *time.Time
}

var ErrStaticNotReady error

func (s *Store) SystemActivity(ctx context.Context, systems []int32, since, now time.Time) (ActivitySnapshot, error)
```

- [ ] **Step 1: Write the failing tests**
  - `TestSystemActivity`: seed ship types with `ReplaceStatic` and kills in 31000005, 30000142 and an unrequested system, plus an NPC kill, a padding kill, one older than `since` and one an hour in the future. Only the two requested systems' counting kills return, newest first, equal times by ID. A kill with one Stealth Bomber (group 834) among two capsuleers has 834 once in `AttackerGroups` (also when both flew one), `Capsuleers` 2 and the final blow's corporation, and `GroupNames[834]` is set; an attacker in a pod adds no group; one with an NPC final blow has IDs 0. A kill whose ship type is unknown returns with zero group and category. `Security` has only known systems.
  - `TestSystemActivityNeedsStatic`: with no static build stored, `ErrStaticNotReady`.
  - `TestSystemActivitySnapshot`: inside a repeatable-read transaction that has already read the open gap, another connection stores the missing kill and marks the day done; coverage read through that transaction still has the hole.
- [ ] **Step 2: Run** `go test ./internal/store -run SystemActivity -v`. Expected: build failure.
- [ ] **Step 3: Write the migration.** A comment in 013's style, then:

```sql
CREATE INDEX IF NOT EXISTS killmails_system_time_idx ON killmails (solar_system_id, killmail_time DESC);
```

- [ ] **Step 4: Implement.** Move the bodies of `OpenGaps` and `CoverageHolesAt` into helpers that take a pool or a transaction; the public methods keep their signatures and results. `SystemActivity` runs one read-only, repeatable-read transaction: static build, systems, kills, coverage. The kill query filters by `solar_system_id = ANY($1)`, time from `since` to before `now` plus 1 minute, and `mapKillFilter`; left-joins `ship_types`; and has a `LEFT JOIN LATERAL` over `killmail_attackers` for the count, the distinct groups and the final blow, with nullable columns coalesced. Select whether it is ganked, not the labels.
- [ ] **Step 5: Run** `go test ./internal/store ./internal/scan`. Expected: PASS, existing coverage tests unchanged.
- [ ] **Step 6: Measure** on a restored backup, or about 4.6 million generated kills with several attackers each if there is none: the index build time and size, and the query for the 200 busiest systems, alone and twice at once. Expected: under 2 s. If it is slower, stop and rework the query before Task 5. Record the numbers in the PR.
- [ ] **Step 7: Set `start_period: 10m`** in `docker-compose.yml`'s app health check and `--start-period=10m` in the Dockerfile. If the build measured over 5 minutes, use twice the measured time.
- [ ] **Step 8: Commit** `feat(store): a week of kills by system, with coverage`

### Task 4: Categories and sums

**Files:** Create `internal/threat/systemkill.go`, `internal/activity/activity.go`, and a test beside each.

**Interfaces**
- Consumes: `store.ActivitySnapshot`, `store.ActivityKill`.
- Produces:

```go
// threat
type SystemKill struct {
	Space                                           Space
	Ganked                                          bool
	AttackerCount                                   int
	VictimShipType, VictimShipGroup, VictimCategory int32
	HunterHull                                      bool
}
func SystemKillCategory(k SystemKill) string // "structure", "gank", "fleet", "pve_victim", "hunter", "other" or "unclassified"

// activity; Response, Coverage and System encode to exactly the spec's JSON
type Response struct {
	GeneratedAt time.Time `json:"generated_at"`
	WindowHours int       `json:"window_hours"`
	Coverage    Coverage  `json:"coverage"`
	Systems     []System  `json:"systems"`
}
func Summarize(snap store.ActivitySnapshot, systems []int32, now time.Time) []System
```

- [ ] **Step 1: Write the failing tests**
  - `TestSystemKillCategory`, a table with one row per spec rule plus the ties: a structure killed by 60 is `structure`; ganked freighter `gank`; barge killed by 60 `fleet`; highsec Catalyst victim with a hunter hull attacker `other`; barge by 9 `pve_victim`; barge by 10 without a hunter hull `other`, with one `hunter`; combat ship by a hunter hull `hunter`; victim category 0 `unclassified`, even when ganked.
  - `TestSummarize`: systems `[31000005, 30000142, 39999999]` return in that order. The quiet one has zero counts, 24 zero hours, `recent_kills` `[]` (not null) and `last_kill_at` null. The last has `known` false. Kills at 30 minutes, 5 hours and 3 days land in the right counts. A pod adds to `pods` and `last_kill_at` only; a structure adds to its category but not `ships`; a deployable adds nothing; an unclassified victim adds to `ships`. With 7 kills, `recent_kills` has the newest 5. Attackers of 1, 5, 6, 15 and 16 fill solo, small, medium, medium, large; a kill with 0 capsuleers fills none.
  - `TestTopAttackerShips`: groups on 3, 2, 2, 1, 1 and 1 kills give the first 5, ties by name, each `kind` `ship_group`; a pod kill adds nothing; none gives `[]`.
- [ ] **Step 2: Run** `go test ./internal/threat ./internal/activity -v`. Expected: build failure.
- [ ] **Step 3: Implement.** Compare `AttackerCount` with 50 and 9 directly; `gangOf` trusts labels first and would disagree with the spec. Use `isGankShipVictim`'s ship test for anti-ganking and `SecurityClass` for highsec. Hours are UTC hours of the day over the whole 7 days. `HunterHull` is any of `AttackerGroups` passing `threat.IsHunterHull`.
- [ ] **Step 4: Run** the tests again. Expected: PASS.
- [ ] **Step 5: Commit** `feat(activity): sort and sum a system's kills`

### Task 5: The endpoint

**Files:** Create `internal/web/handlers_activity.go`, `handlers_activity_test.go`. Modify `internal/web/server.go`, `internal/app/app.go`, and `newEnv` in `auth_test.go`.

**Interfaces**
- Consumes: `bearerAuth`, `mintTokenWith`, `SystemActivity`, `ErrStaticNotReady`, `activity.Summarize`.
- Produces: `Deps.Activity ActivityStore`, an interface with `SystemActivity`; `Server.activityLimit *tokenLimiter`; `Server.activityGate`, with `acquire(ctx context.Context, owner string) (release func(), err error)`, allowing 2 at once and 1 per owner; unexported field `activityTimeout time.Duration`, 4 s, shortened in tests.

Test setup: `newEnv`'s static data has neither 31000005 nor any ship types, so these tests call `ReplaceStatic` with both. Use a fresh token wherever the rate limit is not the subject: burst 5 is soon spent.

- [ ] **Step 1: Write the failing tests**
  - `TestActivityAnswer`: a kill in 31000005, a quiet 30000142 and an unknown 39999999; all listed with exact counts, `known` false only for the last. The response has exactly the spec's keys at every level, and `Cache-Control: no-store`.
  - `TestActivityAuth`: no token 401; revoked 401; scan-only token 403; owner without lookup but with `can_read_api` 403; a super-admin's read token 200, and also when super-admin comes only from a linked login and both stored permissions are false.
  - `TestActivityPermissionWithdrawn`: a both-permissions token reads (200). Admin PATCHes `can_read_api` false: the next read gets 403 and a scan with the same token gets 200. Granted again, it reads again.
  - `TestActivityCoverage`: never caught up, banned, and caught up 6 minutes ago each give `complete` and `live` false for a system with no kills. Caught up 1 minute ago with all days covered, both are true and `caught_up_at` is that time. An open gap from 30 days ago leaves `complete` true; one from yesterday makes it false with `live` true.
  - `TestActivityNotReady`: before `ReplaceStatic`, 503 with `Retry-After: 5`.
  - `TestActivityInput`: 0 and 201 systems, 201 copies of one ID, ID 0 and `window_hours` 24 get 422; 200 systems, and `window_hours` left out, get 200; an unknown field or a second JSON object after the first gets 400; a small object followed by 9 KiB of spaces gets 413.
  - `TestActivityRateLimit`: clock frozen, a both-permissions token reads 5 times; the sixth gets 429 with `Retry-After: 1`, and a scan with the same token still gets 200.
  - `TestActivityBusy`: a fake store that signals when entered and blocks until its context ends. Once two owners' reads are inside, start a second read by the first owner and one by a third owner: neither enters while both slots are held. All four end with 503 and `Retry-After: 5`, the peak is exactly 2, and a later read succeeds.
  - `TestActivityFailureIsPrivate`: a fake store failing with an error that contains the requested ID gets 500, and neither the captured log nor the body contains it.
- [ ] **Step 2: Run** `go test ./internal/web -run Activity -v`. Expected: build failure.
- [ ] **Step 3: Implement `handleSystemActivity`.** Order: `no-store`; 4 s context and the same read deadline through `http.ResponseController`; `bearerAuth(w, r, useReadKills)`; rate limit; the whole capped body, decoded strictly with nothing after it; validation; gate; store. Ignore holes that end at or before `since`. `live` is false when a hole has kind `live` or `CaughtUpAt` is over 5 minutes old; `complete` needs `live` and no remaining hole. Our own deadline and `ErrStaticNotReady` are 503; a caller that hung up gets nothing and no log line; anything else is 500, logged as a fixed message with the Postgres error code if there is one. Route it in `routeTokens` when `deps.Activity != nil`, and do **not** add a cross-origin bypass.
- [ ] **Step 4: Run** `go test ./...` and `go vet ./...`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(api): kill activity by system for other tools`

### Task 6: Profile and Admin pages

**Files:** Modify `static/profile.html`, `profile.js`, `admin.html`, `admin.js`, `styles.css`, `scripts/preview-fixtures.js`. Test `scripts/profile.test.cjs`, `scripts/admin.test.cjs`.

**Interfaces — Produces:** `tokenRequest(name, allowed, scan, read)` in `profile.js`, returning the POST body, and `tokenPermsError(allowed, scan, read)`, returning `""` or the message; `tokenAddresses(scan, read, endpoints)`, returning `{label, url}[]` for the new-token panel.

- [ ] **Step 1: Write the failing tests**
  - `tokenRequest("a", false, true, true)` is `{name: "a"}`; with allowed true it is `{name: "a", can_scan: true, can_read_kills: true}`.
  - `tokenPermsError(true, false, false)` is `Pick at least one thing this token can do.`; `tokenPermsError(false, false, false)` is `""`.
  - `renderTokenRows` shows a `Kill activity` tag for a `can_read_kills` token and `No scans` for one without `can_scan`; a scan-only token looks as it does today.
  - `tokenAddresses` gives only `Kill activity` for a read-only token, only `Scans` for a scan-only one, and both for both.
  - `renderPermissions({can_read_api: true})` includes `Can share kill activity`.
  - `renderUsers` has a `data-perm="can_read_api"` switch for a normal user, `colspan="3"` for a super-admin, and tags a token that can read kills.
  - Submitting the real form through the test page: with the choices hidden the POST body is `{name}` only; with them shown it carries both, and both return to their defaults afterwards.
- [ ] **Step 2: Run** `node --test scripts/profile.test.cjs scripts/admin.test.cjs`. Expected: FAIL.
- [ ] **Step 3: Implement.** In the token form, a `<fieldset id="token-perms" hidden>` titled "This token can", shown only when `me.permissions.can_read_api`:
  - ☑ **Send scans** — "For the desktop app: puts local on your Scan page"
  - ☐ **Read kill activity** — "For other tools: kills by system. Everyone using that tool can see it"

  Both return to their defaults after a token is created. Below them: "For another tool, untick Send scans." Change the revoke note to "Revoking stops that app at its next request." Change "Create a token for each PC that runs the app" and the empty-list text so they do not say every token is for the desktop app. Add a "Kill activity endpoint" copy row under the desktop one, hidden without `activity_url`, with a link "Read the kill activity docs" to `https://github.com/Coop25/eve-threat-server/blob/master/docs/activity-api.md`, and list the new token's addresses in the new-token panel, each with Copy. The Admin users table gets a **Kill activity** column after Manage users, titled "Off pauses their tokens' access to kills. Revoke a token to end it for good." The preview's fixtures keep both choices from the POST and gain a `?noread=1` option.
- [ ] **Step 4: Run** both frontend checks. Expected: PASS.
- [ ] **Step 5: Look at it.** `node scripts/preview.cjs`, then `/profile`, `/profile?noread=1` and `/admin` at 390 and 1440 px. Expected: no choices with `?noread=1`; nothing overflows.
- [ ] **Step 6: Commit** `feat(ui): choose what a token can do`

### Task 7: Integration guide, docs and final check

**Files:** Create `docs/activity-api.md`. Test `internal/activity/activity_test.go`. Modify `docs/desktop-api.md`, `README.md`.

- [ ] **Step 1: Write the failing test** `TestActivityDocExample` in `internal/activity/activity_test.go`: read `../../docs/activity-api.md`, take the JSON between `<!-- example-response -->` and `<!-- /example-response -->` (inside its code fence), decode it into `Response` with unknown fields refused, encode it again and compare the two as generic JSON: they are equal, so no field is missing, extra or renamed. Run `go test ./internal/activity -run Doc -v`. Expected: FAIL, no such file.
- [ ] **Step 2: Write `docs/activity-api.md`**, complete on its own: a reader, or their Claude, needs no other page and no access to this repository. In this order:
  1. What it is in two sentences, the full URL (`https://<server>/api/v1/systems/activity`: used as shown on the Profile page, nothing appended), and the raw link for tools: `https://raw.githubusercontent.com/Coop25/eve-threat-server/master/docs/activity-api.md`
  2. **Rules you must follow**, a short list: never report "quiet" unless `coverage.complete` and the system's `known` are true and the answer is fresh; never say nothing is happening now unless `coverage.live` is true; no answer means unknown, not safe; keep the token on a server, never in a browser, a log or a repository; follow `Retry-After`; ignore fields you do not know
  3. Getting a token: the server owner grants the permission, then Profile, Send scans unticked, Read kill activity ticked
  4. Request: headers, a field table, limits
  5. Response: the example between the markers, then a table of every field with its type, whether it can be null or empty, and its meaning, including the category order and gang sizes
  6. Status table: body, meaning, what to do, whether to retry
  7. Polling: one request at a time per token owner, cache for 60 s, ask only for stale or new systems, split lists over 200, burst 5 then 1 per second
  8. A curl example and a complete Go client using only the standard library: types, a 5 s timeout, `Retry-After`, and a `Quiet(system)` helper that applies the rules
  9. **Changes from the Scanning Buddy proposal**: `coverage`, `known` and `unclassified` are new; `fleet` means 50+ attackers; quiet systems are listed; no `top_attackers` or `top_victims`; only a 168-hour window; tokens need the permission
  10. **Checklist for an AI agent doing the integration**: ordered steps, and the cases to test against a fake server (complete and quiet, incomplete, not live, unknown system, 401, 403, 429 with `Retry-After`, 503, timeout)
- [ ] **Step 3: Check it.** The test passes. Copy the Go client into a temporary folder outside the repository, and it builds with `go vet` clean.
- [ ] **Step 4: Update `docs/desktop-api.md`:** the token needs Send scans, and a 403 can also be `this token cannot send scans` (make a new token).
- [ ] **Step 5: README.** A short "Kill activity for other tools" section, linked from the token steps:
  - granting the permission, and creating a token with Send scans unticked
  - one token serves a whole group, and revoking it cuts them all off
  - switching the permission off only pauses it; granting it again or merging accounts brings it back
  - this app does not log the requested systems; extra Postgres or proxy logging could
  - the first start after updating builds an index: the measured time and disk space, the compose file's new `start_period`, and `docker compose up -d` again if the tunnel did not start
  - rolling back: older versions refuse read-only tokens; tokens with both permissions can still send scans
- [ ] **Step 6: Run everything:** `go test ./...`, `go vet ./...`, both frontend checks. Expected: PASS with no database tests skipped.
- [ ] **Step 7: Commit** `docs: kill activity API`
