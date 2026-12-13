# Blues and Watchlist Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let admins keep one server list, and each user a personal list, of blue and watched capsuleers, corps and alliances. The lists change scoring, verdicts, groups and alerts live.

**Architecture:** `threat.Lists` is an immutable map set, carried as `Settings.Lists *threat.Lists`. `threat.Evaluate` applies it:
- blues are forced to Low, get score 0 and are left out of the groups;
- watched capsuleers are raised to the entry's level.

The new package `internal/standings` loads one viewer's entries from the store and interns the resulting `*threat.Lists` by content. Viewers with equal lists share a pointer, and so share a scoring in the hub. Web routes edit the lists, and the hub closes the affected pages with a `lists_changed` event so they reconnect.

**Tech Stack:** Go 1.27 + pgx v5 + Postgres 17; plain JS (tsc-checked) + node:test.

**Spec:** `docs/superpowers/specs/2026-12-13-blues-watchlist-design.md`

## Global Constraints

- `threat` imports no project package; `threat.Settings` stays comparable (pointer field only).
- UI copy says "capsuleer", never "pilot"; zKill links by ID, `target="_blank" rel="noopener"`.
- Notes: at most 200 characters (runes), trimmed. Limits: 2000 server entries and 500 personal entries per user.
- Watch level is `high` (default) or `caution`. Standing is `blue` or `watch`. Kind is `character`, `corporation` or `alliance`.
- Blue wins over watched. For the same entity, the server entry wins over the personal one.
- Reasons: blue → `Blue: <note>` / `Marked blue`; watch → `Watchlist: <note>` / `On the watchlist`. At most 3 reasons in total.
- Every user-supplied string is escaped with `escapeHtml` in the browser.
- Commits end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- Test DB: `ETS_TEST_DATABASE_URL="postgres://ets:ets@localhost:15432/ets?sslmode=disable"`.

## Review Focus

1. **A capsuleer who is both watched (own entry) and in a blue alliance** must be blue. Pinned by `TestBlueBeatsWatchAcrossKinds`.
2. **Two viewers with equal lists built separately** must get the same pointer, or the hub would score twice. Pinned by `TestListsForInternsByContent`.
3. **An admin edit made while a page is connecting** must not leave that page with stale lists. Pinned by `TestListsChangedAllRefusesStaleEpoch`.
4. **Another user's personal list** must never show in GET /api/standings or in anyone else's scoring. Pinned by `TestStandingsPersonalIsPrivate`.
5. **A note containing `<img onerror>`** must render as text in the card menu, the WATCH tooltip and the list tables. Pinned by `standings.test.cjs` "escapes notes".

---

### Task 1: Scoring applies the lists (threat)

**Files:**
- Create: `internal/threat/lists.go`, `internal/threat/lists_test.go`
- Modify: `internal/threat/types.go` (Settings.Lists, PilotScore.Standing), `internal/threat/verdict.go` (Evaluate: marks; findGroups skips blues), `internal/threat/pilot.go` (scorePilot takes a mark)

**Interfaces — Produces:**
```go
type Standing string
const (StandingBlue Standing = "blue"; StandingWatch Standing = "watch")
type Mark struct {
    Standing Standing `json:"standing"`
    Level    Level    `json:"level,omitempty"` // watch only: LevelHigh or LevelCaution
    Note     string   `json:"note,omitempty"`
    Scope    string   `json:"scope"`           // "server" or "personal"
    Kind     string   `json:"kind"`            // "character", "corporation", "alliance": which entry matched
}
type Lists struct{ Characters, Corporations, Alliances map[int64]Mark } // never mutated after build
func (l *Lists) MarkFor(p PilotInput) (Mark, bool) // nil-safe
// Settings gains:  Lists *Lists  (nil = no lists)
// PilotScore gains: Standing *Mark `json:"standing,omitempty"`
```
MarkFor works like this:
- Look at the character, corp and alliance entries (skip IDs of 0). If any of them is blue, return the most specific blue mark.
- Otherwise, if any is watched, return the most specific watch mark, with Level set to the highest level among the watch matches.

- [ ] **Step 1: Write the failing tests** in `lists_test.go`. Each builds a PilotInput with hunting kills (or none) and runs `Evaluate` with `s := DefaultSettings(); s.Lists = &Lists{...}`:
  - `TestBlueIsLowAndQuiet`:
    - Setup: a Hunter (lowsec, 3 PvE solo kills) whose character is blue with note "corp mate".
    - Then: Level == LevelLow, Score == 0, Kills still 3, `Standing.Standing == "blue"`, `Reasons[0] == "Blue: corp mate"`, and the verdict is quiet "Looks quiet".
  - `TestBlueWithoutNote`: the first reason is "Marked blue".
  - `TestBlueLeftOutOfGroups`:
    - Setup: three capsuleers in the same corp and alliance; the corp is blue.
    - Then: `len(res.Groups) == 0`, and none of them carries a group-boost reason.
  - `TestWatchRaisesToHigh`:
    - Setup: a capsuleer with no kills, watched at High with note "gank alt".
    - Then: Level == LevelHigh, 70 <= Score <= 100, `Reasons[0] == "Watchlist: gank alt"`, verdict danger, and `Driving` holds the ID.
  - `TestWatchCautionKeepsHigherLevel`: a Hunter watched at Caution stays High, and the first reason is "Watchlist: …"; len(Reasons) <= 3.
  - `TestWatchWithoutNote`: the first reason is "On the watchlist".
  - `TestBlueBeatsWatchAcrossKinds`: the character is watched High and the alliance is blue, so the result is blue and Low.
  - `TestMarkForMostSpecific`: a corp watched Caution and a character watched High give Level High, Kind "character".
  - `TestNilListsUnchanged`: Evaluate with nil Lists gives the same as before (compare to a run without Lists).
  - `TestSettingsComparableWithLists`: two Settings with the same `*Lists` are `==`, and can be used as a map key.
- [ ] **Step 2: Run** `go test ./internal/threat/ -run 'Blue|Watch|MarkFor|NilLists|Comparable'`. Expected: FAIL (undefined: Lists).
- [ ] **Step 3: Implement.**
  - `Evaluate` computes `marks := make([]*Mark, len(pilots))` from `s.Lists.MarkFor` for resolved pilots, and passes them through `evaluateAs` to `scorePilot(in, kills, ctx, s, p, g, mark *Mark)`.
  - `findGroups` takes the marks and skips blue pilots.
  - In `scorePilot`:
    - Blue: after counting the kills, set Level Low and Score 0. Reasons = [blue reason] + the explain reasons, capped at 3 (blues skip the group boost).
    - Watch: after the level decision, raise the level if the mark's band is higher, then compute the band score as now. Reasons = [watch reason] + the explain reasons, capped at 3.
    - Set `ps.Standing = mark` (a copy).
- [ ] **Step 4: Run** `go test ./internal/threat/`. Expected: PASS (all old tests too).
- [ ] **Step 5: Commit** `feat(threat): apply blue and watch lists in scoring`.

### Task 2: Rows carry corp and alliance IDs (scan)

**Files:** Modify `internal/scan/service.go`; Test `internal/scan/service_test.go`

**Produces:** `Row.CorporationID int64 json:"corporation_id,omitempty"` and `Row.AllianceID int64 json:"alliance_id,omitempty"` (used by the card menu).

- [ ] **Step 1:** Add `TestRowsCarryAffiliationIDs`. It extends an existing seeded card test and asserts that a resolved row's CorporationID and AllianceID match the seeded character.
- [ ] **Step 2:** Run it. Expected: FAIL (unknown field).
- [ ] **Step 3:** Set the fields in `build`. Also add `TestCardAppliesLists`: a card built with `set.Lists` marking a seeded character blue has `Rows[i].Standing.Standing == "blue"` (this proves the Settings pass through).
- [ ] **Step 4:** `go test ./internal/scan/` (with the DB). Expected: PASS.
- [ ] **Step 5: Commit** `feat(scan): rows carry corporation and alliance ids`.

### Task 3: Standings storage (store)

**Files:** Create `internal/dbschema/sql/012_standings.sql`, `internal/store/standings.go`, `internal/store/standings_test.go`

**Produces:**
```go
type StandingEntry struct {
    OwnerUserID string // "" = server list
    Kind string; EntityID int64; Name string
    Standing string; Level string; Note string
    AddedBy string; CreatedAt time.Time
}
var ErrInvalidStanding = errors.New("invalid standing")
var ErrStandingLimit  = errors.New("list is full")
const MaxServerStandings = 2000; const MaxPersonalStandings = 500; const MaxStandingNote = 200
func (s *Store) StandingsFor(ctx, userID string) ([]StandingEntry, error) // server + that user's, server first, then by kind, name
func (s *Store) ListStandings(ctx, ownerUserID string) ([]StandingEntry, error) // one list ("" = server)
func (s *Store) PutStanding(ctx, e StandingEntry) (StandingEntry, error)       // validate + upsert, limit check
func (s *Store) RemoveStanding(ctx, ownerUserID, kind string, id int64) (bool, error)
```
SQL:
- `owner_user_id TEXT NULL REFERENCES app_users(user_id) ON DELETE CASCADE`.
- CHECK constraints on kind, standing and level.
- A unique index on `(COALESCE(owner_user_id,''), kind, entity_id)`.
- Upsert with `ON CONFLICT ((COALESCE(owner_user_id,'')), kind, entity_id) DO UPDATE`.

PutStanding:
- trims the note and rejects notes over 200 runes;
- rejects a bad kind, standing or level, and an entity id <= 0 (all ErrInvalidStanding);
- stores level "high" for blue entries, so the column is never empty;
- counts the owner's rows, excluding the same key, against the limit (ErrStandingLimit).

- [ ] **Step 1:** Write the tests:
  - `TestStandingsRoundTrip`: put a server entry and a personal one; StandingsFor(user) returns both; StandingsFor(other) returns only the server entry.
  - `TestStandingUpsert`: putting the same key twice changes the note and leaves one row.
  - `TestStandingValidation`: bad kind, note of 201 runes, level "low" → ErrInvalidStanding.
  - `TestStandingRemove`: true once, then false.
  - `TestStandingsCascadeOnUserRemoval`: RemoveUser deletes the personal rows.
  - `TestStandingLimit`: with the limit swapped through an unexported var `personalLimit`, the third put fails with ErrStandingLimit, and re-putting an existing key still works.
- [ ] **Step 2:** `go test ./internal/store/ -run Standing`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test ./internal/store/`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(store): standings table for blue and watch lists`.

### Task 4: ESI name lookup for any kind (esi)

**Files:** Modify `internal/esi/client.go`; Test `internal/esi/client_test.go`

**Produces:** `func (c *Client) LookupID(ctx context.Context, kind, name string) (id int64, canonical string, found bool, err error)`. It POSTs `[name]` to `/universe/ids/` and reads `characters`, `corporations` or `alliances` by kind, matching the name case-insensitively. A 404 means not found.

- [ ] **Step 1:** Write `TestLookupIDKinds` (a fake server returns all three arrays; each kind picks its own; an unknown name gives found=false) and `TestLookupIDNotFound404`.
- [ ] **Step 2:** Run. Expected: FAIL. **Step 3:** Implement. **Step 4:** PASS. **Step 5: Commit** `feat(esi): look up corporation and alliance ids by name`.

### Task 5: Lists for a viewer, interned (standings)

**Files:** Create `internal/standings/standings.go`, `internal/standings/standings_test.go`

**Produces:**
```go
type Source interface { StandingsFor(ctx context.Context, userID string) ([]store.StandingEntry, error) }
type Cache struct{ ... }            // safe for concurrent use
func NewCache(src Source) *Cache
func (c *Cache) ListsFor(ctx context.Context, userID string) (*threat.Lists, error) // nil when no entries
func Build(entries []store.StandingEntry) *threat.Lists // server entries win on the same key
```
ListsFor builds the lists, makes a canonical key from the sorted list `kind|id|standing|level|scope|note`, and returns the cached pointer for that key. When the map grows past 512 keys it is cleared, so old combinations do not pile up.

- [ ] **Step 1:** Write the tests:
  - `TestBuildServerWins`: the same character is personal blue and server watch, giving watch with scope "server".
  - `TestListsForInternsByContent`: two users with identical entries (a fake source) get the same pointer; a different note gives a different pointer.
  - `TestListsForEmptyIsNil`.
- [ ] **Step 2:** FAIL → **Step 3** implement → **Step 4** `go test ./internal/standings/` PASS → **Step 5: Commit** `feat(standings): intern each viewer's lists by content`.

### Task 6: Hub reconnects pages on list edits (live)

**Files:** Modify `internal/live/hub.go`; Test `internal/live/hub_test.go`

**Produces:**
- `const EventListsChanged = "lists_changed"`
- `func (h *Hub) ListsChanged(userIDs []string)`: send the event to the users' pages and close them, marking the users changed. This is `closeUsers` with that event.
- `func (h *Hub) ListsChangedAll()`: bump the epoch, set `h.allChanged = h.epoch`, then send and close on every page.
- Subscribe also refuses when `h.allChanged > v.Epoch`.

- [ ] **Step 1:** Write the tests:
  - `TestListsChangedClosesUserPages`: the user's subscription gets a lists_changed event, then its channel closes; another user's page stays open.
  - `TestListsChangedAllClosesEveryPage`.
  - `TestListsChangedAllRefusesStaleEpoch`: read Epoch, call ListsChangedAll, then Subscribe with the old epoch; the subscription is closed at once.
- [ ] **Step 2:** FAIL → **Step 3** implement → **Step 4** `go test -race ./internal/live/` PASS → **Step 5: Commit** `feat(live): reconnect pages when blue or watch lists change`.

### Task 7: Standings API and stream wiring (web, app)

**Files:**
- Create `internal/web/handlers_standings.go`, `internal/web/handlers_standings_test.go`
- Modify `internal/web/server.go` (Deps.Standings, Deps.Lists, routes), `internal/web/sse.go` (attach lists), `internal/web/auth_test.go` (env wiring), `internal/app/app.go` (wire the store, `standings.NewCache`, ESI lookup)

**Interfaces — Consumes:** the store methods from Task 3, `standings.Cache.ListsFor`, `esi.Client.LookupID` and the hub methods from Task 6.
**Produces:**
```go
type StandingsStore interface {
    ListStandings(ctx, owner string) ([]store.StandingEntry, error)
    PutStanding(ctx, e store.StandingEntry) (store.StandingEntry, error)
    RemoveStanding(ctx, owner, kind string, id int64) (bool, error)
}
type EntityLookup func(ctx context.Context, kind, name string) (int64, string, bool, error)
// Deps: Standings StandingsStore; Lookup EntityLookup; Lists func(ctx, userID string) (*threat.Lists, error)
```
Routes (lookup permission; scope "server" also needs CanManageUsers, otherwise 403 "only user managers can edit the server list"):
- `GET /api/standings` → `{"server":[e],"personal":[e],"can_edit_server":bool}`. Each `e` is `{kind,id,name,standing,level,note,created_at}`; blue entries leave out level.
- `POST /api/standings`, body `{scope,kind,id,name,standing,level,note}`:
  - The level defaults to "high" for a watch.
  - With id > 0, store the given name (trimmed; it must not be empty).
  - Otherwise resolve the name through Lookup. Not found → 404 `no <kind word> named "<name>"`. Lookup error → 502 "name lookup failed".
  - ErrInvalidStanding → 400. ErrStandingLimit → 409.
  - On success: personal → `Hub.ListsChanged([]string{userID})`; server → `Hub.ListsChangedAll()`. Respond 200 with the entry.
- `DELETE /api/standings/{scope}/{kind}/{id}` → 204, or 404 when absent. Reconnects pages the same way.

`handleStream` calls `Deps.Lists` when it is set and puts the result in `settings.Settings.Lists`. An error there gives 500 "failed to load lists".

- [ ] **Step 1:** Write the tests:
  - `TestStandingsPersonalIsPrivate`: user A adds a personal entry by id; user B's GET does not show it.
  - `TestStandingsServerNeedsManageUsers`: a lookup-only user gets 403 on a server POST; an admin gets 200 and the entry shows in the other user's `server` list.
  - `TestStandingsAddByName` (fake Lookup; unknown name gives 404).
  - `TestStandingsDelete`.
  - `TestStandingsEditReconnectsStream`: open the stream, add a personal entry, and the stream gets `event: lists_changed`.
  - `TestStreamUsesLists`: a fake Lists func returns a pointer, and the fake card source records the Settings it was called with; `.Lists` is that pointer.
- [ ] **Step 2:** FAIL → **Step 3** implement and wire `app.go` → **Step 4** `go test -race ./internal/web/ ./internal/app/` PASS → **Step 5: Commit** `feat(web): blue and watch list API, applied to live streams`.

### Task 8: Card UI: badges, sorting, row menu (frontend)

**Files:**
- Modify `static/scan-render.js`, `static/app.js`, `static/index.html`, `static/styles.css`, `scripts/preview-fixtures.js`
- Create `static/standings.js` (shared helpers, loaded before app.js, profile.js and admin.js), `scripts/standings.test.cjs`

**Produces (standings.js):**
- `standingReason(row)`
- `rowTargets(row)`: `[{kind, id, name, label}]` for the capsuleer, corp and alliance when present.
- `renderStandingMenu(row, canServer)`: HTML of the menu form with:
  - target select; level select (High selected); note input with maxlength 200;
  - scope radios "Just me" / "Everyone" (only when canServer);
  - buttons `data-standing-act="blue|watch|remove"`. Remove only shows when the row has a Standing whose scope the user can edit.
- `standingPayload(form)`: reads the form into the POST body.
- `renderStandingRows(entries, canEdit)`: list table rows with a Remove button per entry.
- `entityLink(kind, id, name)`: a zKill link by ID.

scan-render.js:
- `compareRows` puts blue rows after every non-blue row (pending stays last).
- `renderRow`:
  - for a blue row: adds class `row-blue`, and the badge reads `BLUE` (class `lvl lvl-blue`, still the breakdown button);
  - for a watched row: adds `<span class="tag tag-watch">watch</span>` with the note as its tooltip;
  - adds `<button class="row-menu" data-standing-menu="<character_id>" aria-haspopup="dialog" title="Blue or watch">⋯</button>` to resolved rows.

app.js:
- One popover `#standing-pop` is reused. Clicking `[data-standing-menu]` opens it for that row of the selected card.
- The buttons POST or DELETE to `/api/standings`, and `notify()` shows the result.
- On a `lists_changed` event the page calls `connect()` at once.

- [ ] **Step 1:** Write `scripts/standings.test.cjs`. It loads the helpers through `loadApp` (add standings.js to `scripts/app-source.cjs`) and checks:
  - "blue sorts last";
  - "blue badge replaces level";
  - "watch tag carries note";
  - "menu offers corp and alliance targets";
  - "menu hides Everyone without permission";
  - "remove only for an editable scope";
  - "escapes notes" (a note of `<img src=x onerror=alert(1)>` never appears unescaped in renderRow, renderStandingMenu or renderStandingRows output);
  - "payload reads the form".
- [ ] **Step 2:** `node --test scripts/standings.test.cjs`. Expected: FAIL.
- [ ] **Step 3:** Implement. Add a blue and a watched row to the preview fixtures.
- [ ] **Step 4:** `node --test scripts/*.test.cjs` and `npx --yes -p typescript@5.9.3 tsc -p tsconfig.json`. Expected: all pass and tsc is clean.
- [ ] **Step 5: Commit** `feat(page): blue and watch badges and a row menu on cards`.

### Task 9: List management on Profile and Admin pages

**Files:** Modify `static/profile.html`, `static/profile.js`, `static/admin.html`, `static/admin.js`, `static/styles.css`, `README.md`; Test `scripts/standings.test.cjs`

**Produces:** `wireStandingsBlock(root, scope, canEdit)` in standings.js. It loads `GET /api/standings`, renders that scope's rows and an add form (name, kind, standing, level and note; the level is disabled for blue), POSTs by name, and handles Remove.
- **Profile page:** a "My blues and watchlist" block (scope personal). It also shows the server list read-only underneath, so users know what already applies.
- **Admin page:** a "Server blues and watchlist" block (scope server).

- [ ] **Step 1:** Add tests: `"add form disables level for blue"` (the pure helper `addFormState(standing)` returns `{levelDisabled: true}` for blue), and "rows show kind word and note".
- [ ] **Step 2:** FAIL → **Step 3** implement, plus a README section "Blues and watchlist" → **Step 4** node tests and tsc pass → **Step 5: Commit** `feat(page): manage blue and watch lists on profile and admin`.

## Final checks

- `go vet ./...`, and `ETS_TEST_DATABASE_URL=… go test -race ./...`. Expected: exit 0.
- `node --test scripts/*.test.cjs` and tsc. Expected: pass.
- Preview screenshot (`node scripts/preview.cjs 5181`) shows the blue row dimmed at the bottom and the WATCH tag.
