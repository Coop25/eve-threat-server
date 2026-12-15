# Linked Logins Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let one account hold several logins (Discord and EVE characters), linked by the user from the profile page, merging any account a linked login already had.

**Architecture:** A `user_logins` table maps extra login IDs to an account's `user_id`. Sign-in resolves the login to its account; the session cookie carries both. Linking reuses the existing OAuth callbacks, flagged by a signed `ets_link` cookie set by a POST start route; merging runs in one store transaction.

**Tech Stack:** Go (net/http, pgx v5), PostgreSQL, vanilla JS static pages.

**Spec:** `docs/superpowers/specs/2026-12-15-linked-logins-design.md`

## Global Constraints
- Say "capsuleer", not "pilot", in UI copy; zKillboard links by ID, new tab.
- Existing session cookies (no `login` claim) keep working (login = subject).
- Link start routes are POST only and rate limited per IP.
- Integration tests need `ETS_TEST_DATABASE_URL` (`task dev-db-up`).

## Review Focus
- A session signed in through a login that is later unlinked must stop working on its next request.
- A super-admin ID that is a linked login: the account is a super-admin, and signing in with that login must not create a stray `app_users` row for it.
- Merging when both accounts have an open channel: B's channel ends, its members are told.
- Merging when both have a personal blue/watch entry for the same entity: no unique-index violation; A's entry wins.
- The link callback with a link cookie for a different account than the current session (signed out in between) must not link.

---

### Task 1: Store — logins table, sign-in resolution, link/merge, unlink

**Files:**
- Create: `internal/dbschema/sql/020_user_logins.sql`, `internal/store/logins.go`, `internal/store/logins_test.go`
- Modify: `internal/store/users.go` (AddUser refuses a linked login)

**Interfaces (Produces):**
- `type Login struct { LoginID, UserID, Username, AvatarURL string; LinkedAt, LastUsedAt time.Time }`
- `var ErrLoginLinked, ErrLoginRemoved error`
- `func (s *Store) TouchLinkedLogin(ctx, d DiscordUser) (account User, linked bool, err error)` — linked login: refreshes the login row and the account's last_active_at.
- `func (s *Store) AccountForLogin(ctx, loginID string) (accountID string, linked bool, err error)`
- `func (s *Store) ListLogins(ctx, userID string) ([]Login, error)` (linked only, oldest first)
- `func (s *Store) AllLogins(ctx) (map[string][]Login, error)` keyed by account
- `type LinkResult struct { Already bool; Absorbed string; Notify []string }`
- `func (s *Store) LinkLogin(ctx, accountID string, d DiscordUser) (LinkResult, error)`
- `func (s *Store) UnlinkLogin(ctx, accountID, loginID string) error` (ErrNotFound when not linked to it)

- [ ] Tests: `TestLinkFreshLogin` (mapping added, access request gone, TouchLinkedLogin returns account), `TestLinkRemovedLoginRefused` (ErrLoginRemoved), `TestLinkMergesAccount` (permissions OR'd; A's settings kept / B's moved when A has none; standings union with conflict dropped; tokens moved; B's personal scans in A's personal session; B row gone; B now a login of A; B's own links moved), `TestLinkMergeChannels` (B's open channel moved when A has none; ended + members in Notify when A has one), `TestLinkAlready`, `TestUnlinkLogin`, `TestAddUserRefusesLinkedLogin`.
- [ ] Run `go test ./internal/store -run 'Link|Unlink|AddUserRefuses'` → FAIL, then implement, then PASS.
- [ ] Commit.

### Task 2: Web — session login claim, super-admin by any login, link and unlink routes

**Files:** Modify `internal/web/auth.go`, `auth_handlers.go`, `access.go`, `handlers_admin_users.go`, `handlers_desktop.go`, `server.go`; Create `internal/web/handlers_logins.go`, `internal/web/logins_test.go`.

**Interfaces:**
- Consumes: Task 1 methods, added to `UserStore`.
- Produces: `POST /auth/link/{provider}` (discord|eve), `DELETE /api/me/logins/{id}`, `DELETE /api/admin/users/{id}/logins/{login}`; `/api/me` gains `logins: [{id, provider, username, avatar_url, primary, current}]`; `/api/admin/users` rows gain `logins`.
- `Session.LoginID string`; `sessionClaims.Login string \`json:"login,omitempty"\``.

- [ ] Tests: link EVE to a Discord account then EVE login lands in it with its permissions; link requires access (403) and POST (cross-site refused); link cookie for another account is ignored; unlink kills that login's session on next request; super-admin via linked login; admin add of linked login → 409; merge via web notifies.
- [ ] Implement, `go test ./internal/web` PASS, commit.

### Task 3: Profile and admin pages

**Files:** Modify `static/profile.html`, `static/profile.js`, `static/admin.js`, `static/styles.css`; `README.md`.

- [ ] Profile: "Linked logins" card listing logins (provider tag, name, EVE → zKill link new tab, "signed in now" on current, Unlink on linked rows), two forms POSTing to `/auth/link/discord` and `/auth/link/eve` (shown when that provider is configured), note that linking a login with its own account merges it; `?linked=` / `?link_error=` notice.
- [ ] Admin users: linked logins shown under each account with an unlink button.
- [ ] `node --test scripts/*.test.cjs`, `go vet ./...`, commit.
