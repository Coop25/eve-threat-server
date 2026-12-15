# Galaxy Map Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Map tab that draws known space from EVE Ref 2D positions, shows a kill heat map, pings live kills from the zKill feed, and pops up cards for notable kills.

**Architecture:** Static data gains system 2D coordinates and region names. A new `internal/killfeed` package receives every committed live kill from the ingester (non-blocking), resolves names once in its own goroutine, and fans finished kills out to SSE subscribers. Four new `/api/map/*` routes plus `/map` serve a Canvas 2D page (`static/map.html` + `static/map.js`) whose pure logic is unit-tested in node.

**Tech Stack:** Go (net/http, pgx), PostgreSQL, vanilla JS with `// @ts-check`, Canvas 2D, `node --test`.

**Spec:** `docs/superpowers/specs/2026-12-15-galaxy-map-design.md`

## Global Constraints

- No new Go or JS dependencies.
- Copy says "capsuleer", never "pilot".
- zKill links by ID (`https://zkillboard.com/kill/{id}/`, `/character/{id}/`, `/corporation/{id}/`, `/alliance/{id}/`, `/system/{id}/`), `target="_blank" rel="noopener"`.
- Every `static/*.js` starts with `// @ts-check`; no class/id starting `ad-`/`ads-` (enforced by `scripts/static.test.cjs`).
- All dynamic text into HTML goes through `escapeHtml` (common.js).
- Map systems: `system_id < 31000000` with at least one stargate.
- Excluded everywhere (heat, stream, system kills): `npc = true` kills and kills labelled `padding`.
- Gank = label `ganked`. Heat weight = `kills + 2 × ganks`, log-scaled.
- Heat windows: `1h`, `6h`, `24h`; default `1h`. Popup defaults: mode `notable`, min value 100,000,000 ISK, near-jumps 5, no near system. Cards: max 5 visible, fade after 10 s, hover pauses.
- Live kill not pinged/popped if `killmail_time` is older than 1 h on arrival.
- APIs use `requireAPI(PermLookup, …)`; the page uses `requirePage`.
- Run `task test` (needs `task dev-db-up`) and `task lint` before each commit.

## Review Focus

1. **A kill delivered twice** (zKill update) must not double-count heat or show two cards; a repeat that adds `ganked` re-pings red and pops if now notable. → Task 6 test `mergeKill dedupes and upgrades to gank`.
2. **Slow/stalled map page** must never block the ingester or other pages. → Task 3 test `TestPublishNeverBlocks` and `TestSlowSubscriberDropped`.
3. **First boot after deploy** (coordinates not loaded yet): `/api/map/systems` answers `503 {"error":"map data loading"}` and the page shows a loading note and retries. → Task 5 test `TestMapSystemsLoading`, Task 6 handles it in boot.
4. **Hostile names** (character/corp names containing HTML) in cards and the side panel. → Task 6 test `renderKillCard escapes names`.
5. **Kill in a system not on the map** (wormhole, unreachable) arriving live: dropped, no error. → Task 3 test `TestPublishFiltersOffMap`.

---

### Task 1: System coordinates and region names in static data

**Files:**
- Create: `internal/dbschema/sql/018_map.sql`
- Modify: `internal/store/static.go`, `internal/staticdata/loader.go`
- Test: `internal/staticdata/loader_failure_test.go` (reuse `buildArchive`), `internal/store/store_test.go` or a new `internal/store/static_test.go`

**Interfaces:**
- Produces:
  - `store.StaticSystem` gains `X, Y *float64` (nil when the archive has no `position2_d`).
  - `type StaticRegion struct { ID int32; Name string }`
  - `func (s *Store) ReplaceStatic(ctx, build string, systems []StaticSystem, regions []StaticRegion, neighbours []StaticNeighbour, types []StaticType) error` (regions inserted after `TRUNCATE … regions`).
  - `type MapSystem struct { ID int32; Name string; Security float64; RegionID int32; X, Y float64 }`
  - `func (s *Store) MapData(ctx) (systems []MapSystem, regions []StaticRegion, gates [][2]int32, err error)`: systems with non-null x/y, id < 31000000 and ≥1 neighbour; gates as unordered pairs (`system_id < neighbour_id`) between returned systems.
  - `func (s *Store) MapCoordsMissing(ctx) (bool, error)`: true when `systems` has rows and none has x set.

- [ ] **Step 1: Migration.** `018_map.sql`: `ALTER TABLE systems ADD COLUMN IF NOT EXISTS x DOUBLE PRECISION, ADD COLUMN IF NOT EXISTS y DOUBLE PRECISION;` `CREATE TABLE IF NOT EXISTS regions (region_id INTEGER PRIMARY KEY, name TEXT NOT NULL);` `DELETE FROM static_meta WHERE key = 'build';` (forces a reload). Check `internal/dbschema/schema.go` picks files up by name; register it if it lists them.
- [ ] **Step 2: Failing loader test** `TestLoadReadsPositionsAndRegions`: archive whose `solar_systems.json` has `"position2_d":{"x":1.5,"y":-2}` on one system and none on another, plus `regions.json` `{"10000001":{"region_id":10000001,"name":{"en":"Derelik"}}}`. After `Load`, `MapData` returns the positioned system with X=1.5, Y=-2 and region `{10000001,"Derelik"}`; the unpositioned one is absent. Also `TestLoadWithoutRegionsFile`: archive without `regions.json` still loads (regions empty) — the existing `reference-mini.tar.xz` fixture has none.
- [ ] **Step 3: Run** `go test ./internal/staticdata/ -run 'TestLoadReads|TestLoadWithout'` → FAIL (fields missing).
- [ ] **Step 4: Implement.** `refSystem` gains `Position2D *struct{X, Y float64} \`json:"position2_d"\``; add `refRegion{ID int32 \`json:"region_id"\`; Name map[string]string}`; `regions.json` joins the duplicate-file check but is not required; region with empty `name.en` is skipped. Store: write x/y (nil-able) in the systems COPY, the regions COPY, `MapData`, `MapCoordsMissing`. Update every `ReplaceStatic` caller and test.
- [ ] **Step 5: Store test** `TestMapDataFiltersSystems`: seed via `ReplaceStatic` a gated k-space system, a k-space system with no gates, a 31000001 wormhole with gates, and a positioned pair; assert only gated k-space positioned systems return and each gate pair appears once. `TestMapCoordsMissing`: true after seeding with nil X, false with X set, false on empty table.
- [ ] **Step 6: Run** `task test` → PASS.
- [ ] **Step 7: Commit** `feat(map): load system 2D positions and region names`.

### Task 2: Retry static load until coordinates exist

**Files:** Modify `internal/app/workers.go`; Test: `internal/app/app_test.go` (or a new small test of the wait function).

**Interfaces:**
- Consumes: `store.MapCoordsMissing`.
- Produces: `func staticWait(hasData, coordsMissing bool) time.Duration` → `staticRetry` if `!hasData || coordsMissing`, else `staticEvery`.

- [ ] **Step 1: Failing test** `TestStaticWait`: `(false,false)→5m`, `(true,true)→5m`, `(true,false)→24h`.
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement** `staticWait`; in `refreshStatic` read `st.MapCoordsMissing` after each attempt (an error reading it counts as missing) and log `"map coordinates not loaded yet; retrying static data in %s"` when it forces the short wait.
- [ ] **Step 4: Run** `go test ./internal/app/` → PASS.
- [ ] **Step 5: Commit** `fix(map): retry static data soon while map coordinates are missing`.

### Task 3: `internal/killfeed` broadcaster

**Files:** Create `internal/killfeed/feed.go`, `internal/killfeed/feed_test.go`.

**Interfaces:**
- Consumes: `killmail.Killmail`.
- Produces:
  ```go
  type Kill struct {
      KillmailID    int64     `json:"killmail_id"`
      Time          time.Time `json:"time"`
      SystemID      int32     `json:"system_id"`
      Victim        Party     `json:"victim"`
      TotalValue    float64   `json:"total_value"`
      AttackerCount int       `json:"attacker_count"`
      Labels        []string  `json:"labels"`
      Ganked        bool      `json:"ganked"`
  }
  type Party struct {
      CharacterID     int64  `json:"character_id,omitempty"`
      CharacterName   string `json:"character_name,omitempty"`
      CorporationID   int64  `json:"corporation_id,omitempty"`
      CorporationName string `json:"corporation_name,omitempty"`
      AllianceID      int64  `json:"alliance_id,omitempty"`
      AllianceName    string `json:"alliance_name,omitempty"`
      ShipTypeID      int32  `json:"ship_type_id,omitempty"`
      ShipName        string `json:"ship_name,omitempty"`
  }
  // Namer fills names from caches only (no ESI calls).
  type Namer interface { Name(ctx context.Context, kms []killmail.Killmail) []Kill }
  func Counts(km killmail.Killmail) bool // false for npc or "padding"
  func New(namer Namer, onMap func(systemID int32) bool, now func() time.Time) *Feed
  func (f *Feed) Run(ctx context.Context) error   // drains the queue, names, fans out
  func (f *Feed) Publish(km killmail.Killmail)     // never blocks
  func (f *Feed) Subscribe() *Sub
  func (s *Sub) Events() <-chan Kill              // closed when dropped or Close
  func (s *Sub) Close()
  ```
  Queue buffer 256 (full → drop the kill, count it in a `Dropped()` counter); per-subscriber buffer 64 (full → close that sub). `Publish` drops kills where `!Counts(km)`, `!onMap(km.SystemID)`, or `now().Sub(km.Time) > time.Hour`. `Run` names in batches of whatever is queued (up to 50).

- [ ] **Step 1: Failing tests** with a fake Namer: `TestPublishFansOut` (2 subs both get the Kill, labels and `Ganked` set from `ganked`), `TestPublishFiltersOffMap`, `TestPublishFiltersNPCAndPadding`, `TestPublishFiltersOld` (Time 61 min before `now`), `TestPublishNeverBlocks` (no `Run`, 1000 publishes return within 100 ms), `TestSlowSubscriberDropped` (unread sub's channel closes after >64 kills; a reading sub still gets all), `TestCloseIsIdempotent`.
- [ ] **Step 2: Run** `go test ./internal/killfeed/ -race` → FAIL (package missing).
- [ ] **Step 3: Implement** per Interfaces.
- [ ] **Step 4: Run** `go test ./internal/killfeed/ -race` → PASS.
- [ ] **Step 5: Commit** `feat(map): kill feed broadcaster for live map subscribers`.

### Task 4: Store queries and wiring the feed

**Files:** Create `internal/store/mapkills.go`, `internal/store/mapkills_test.go`, `internal/app/killnames.go` (+ test); Modify `internal/app/workers.go`, `internal/app/app.go`, `internal/web/server.go` (`Deps`).

**Interfaces:**
- Produces:
  - `type SystemHeat struct { SystemID int32; Kills, Ganks int }`
  - `func (s *Store) MapHeat(ctx, since time.Time) ([]SystemHeat, error)`: `killmails` with `killmail_time >= since`, `NOT npc`, `NOT 'padding' = ANY(labels)`, grouped by system; `Ganks` counts `'ganked' = ANY(labels)`.
  - `func (s *Store) SystemKills(ctx, systemID int32, since time.Time, limit int) ([]killmail.Killmail, error)`: same filters, newest first, victim fields, value, attacker count, labels, NPC/Solo/Awox (no attackers).
  - `app.killNamer` implementing `killfeed.Namer`: character names from `characters`, corp/alliance from `EntityNames`, ship names from the static snapshot's `ShipName`, one query per table per batch. Add `func (s *Store) CharacterNames(ctx, ids []int64) (map[int64]string, error)` if no batch lookup exists.
  - `web.Deps` gains `KillFeed *killfeed.Feed` and `Map MapStore` where
    `type MapStore interface { MapData(ctx) ([]store.MapSystem, []store.StaticRegion, [][2]int32, error); MapHeat(ctx, time.Time) ([]store.SystemHeat, error); SystemKills(ctx, int32, time.Time, int) ([]killmail.Killmail, error); StaticBuild(ctx) (string, error) }` and `KillNamer killfeed.Namer` (to name `SystemKills` results).
  - In `startIngest`: `ingest.NewLive(zc, st, func(km killmail.Killmail){ hub.KillCommitted(km); feed.Publish(km) }, clock)`. `feed.Run` started with `w.start("kill feed", feed.Run)`. `onMap` reads a map-system set built from `MapData` and rebuilt after each static reload (atomic pointer).

- [ ] **Step 1: Failing store tests** `TestMapHeatCountsAndExcludes` (seed: 2 kills + 1 ganked kill in system A, 1 npc and 1 padding kill in A, 1 kill in B older than `since` → A {Kills:3, Ganks:1}, B absent) and `TestSystemKillsNewestFirst` (limit honored, npc excluded).
- [ ] **Step 2: Failing namer test** `TestKillNamerUsesCaches`: seeded character + entity names and a snapshot ship name come back filled; unknown ids leave names empty.
- [ ] **Step 3: Run** → FAIL.
- [ ] **Step 4: Implement** per Interfaces and wire `app.go`/`workers.go`.
- [ ] **Step 5: Run** `task test` → PASS.
- [ ] **Step 6: Commit** `feat(map): heat and system-kill queries, feed wired to live ingest`.

### Task 5: Map HTTP routes

**Files:** Create `internal/web/handlers_map.go`, `internal/web/handlers_map_test.go`; Modify `internal/web/server.go`, `internal/web/handlers_admin_channels.go` (page handler beside `handleProfilePage`), test env in `internal/web/auth_test.go` (`newEnv` gets a `KillFeed`, `Map` = test store, `map.html` in the MapFS).

**Interfaces:**
- Routes (registered only when `Deps.Map != nil && Deps.KillFeed != nil`):
  - `GET /map` → `requirePage`, serves `map.html`.
  - `GET /api/map/systems` → `{"systems":[{"id","name","security","region_id","x","y"}],"regions":[{"id","name"}],"gates":[[a,b]]}`; `ETag: "<static build>"`, honour `If-None-Match` with 304; `503 {"error":"map data loading"}` when no systems.
  - `GET /api/map/heat?window=1h|6h|24h` (default `1h`; anything else → 400) → `{"window":"1h","since":RFC3339,"systems":[{"system_id","kills","ganks"}]}`.
  - `GET /api/map/systems/{id}/kills` → `{"kills":[killfeed.Kill]}`, last 24 h, limit 25; non-numeric id → 400.
  - `GET /api/map/stream` → SSE, `event: kill` with `killfeed.Kill` JSON; `: ping` every `pingInterval`; ends when the sub closes (client reconnects).

- [ ] **Step 1: Failing tests** `TestMapRoutesNeedLookup` (signed-out → 401 on all four APIs; user without lookup → 403), `TestMapSystemsLoading` (empty static → 503 body), `TestMapSystemsETag` (second request with `If-None-Match` → 304), `TestMapHeatWindow` (`window=2h` → 400; `6h` → since ≈ now−6h), `TestMapSystemKills`, `TestMapStreamDeliversKill` (publish through `e.deps.KillFeed` with the feed running → client reads `event: kill` with the id), `TestMapPageServed`.
- [ ] **Step 2: Run** `go test ./internal/web/ -run TestMap` → FAIL.
- [ ] **Step 3: Implement** following `sse.go`'s headers/flush pattern.
- [ ] **Step 4: Run** `task test` → PASS.
- [ ] **Step 5: Commit** `feat(map): map data, heat, system kills and live stream endpoints`.

### Task 6: Map page logic (`static/map.js` pure functions)

**Files:** Create `static/map.js`, `scripts/map.test.cjs`.

**Interfaces** (top-level functions, loaded via `loadPage(["common.js","map.js"])`):
- `secColor(sec: number) -> string` — keyed on `Math.round(sec*10)/10` (positive values below 0.05 round to 0.1, as in game): 1.0 `#2c75e1`, 0.9 `#399aeb`, 0.8 `#4ecef8`, 0.7 `#60dba3`, 0.6 `#71e554`, 0.5 `#f3fd82`, 0.4 `#dc6d07`, 0.3 `#ce440f`, 0.2 `#bb1116`, 0.1 `#722020`, ≤0.0 `#8d3264`.
- `makeView(systems, width, height) -> {scale, ox, oy, flipY}` fitting all x/y with 5 % margin; `toScreen(view, x, y) -> [sx, sy]`; `zoomAt(view, sx, sy, factor) -> view` keeps the point under the cursor fixed. `flipY` defaults to true; Task 7 Step 6 checks orientation (Jita north-west of Amarr, as on the in-game map) and flips the default if wrong.
- `heatLevel(kills, ganks) -> number` = `Math.log2(1 + kills + 2*ganks)`; 0 for none.
- `buildAdjacency(gates) -> Map<number, number[]>`; `jumpsWithin(adj, from, max) -> Map<number, number>` BFS.
- `newHeatState()`; `mergeKill(state, kill, now) -> {isNew, becameGank}` keyed by `killmail_id`; stores `{system_id, time, ganked}`; heat counts per system update once per id, `becameGank` adds the gank only.
- `ageOut(state, now, windowMs)` removes kills older than the window and their counts; `seedHeat(state, heatResponse)` replaces counts from `/api/map/heat` (seeded counts carry no ids; `ageOut` only removes kills it saw live, the 5-minute refetch keeps seeded counts honest).
- `isNotable(kill, settings, nearJumps: Map|null) -> boolean` — mode `all` → true, `off` → false, `notable` → `ganked || total_value >= settings.minValue || (nearJumps && nearJumps.has(kill.system_id))`.
- `formatIsk(v) -> string` (`1.2B`, `340M`, `12.5k`).
- `renderKillCard(kill, sysById) -> string` HTML: ship name (or `Type {id}`), victim name (or `Capsuleer {id}`), corp / alliance names, value, system name + security, attackers, label chips, zKill links per Global Constraints.
- `loadSettings(storage) / saveSettings(storage, s)` with defaults from Global Constraints under key `map-settings`.

- [ ] **Step 1: Failing tests** in `scripts/map.test.cjs`: `secColor bands`, `zoomAt keeps cursor point fixed`, `heatLevel log scales and weights ganks`, `jumpsWithin stops at max and ignores unreachable`, `mergeKill dedupes and upgrades to gank`, `ageOut drops old live kills`, `isNotable modes` (gank, 100M boundary inclusive, near, all, off), `renderKillCard escapes names` (EVIL name → no raw `<img`), `renderKillCard links by id in new tab`, `loadSettings defaults`.
- [ ] **Step 2: Run** `node --test scripts/map.test.cjs` → FAIL.
- [ ] **Step 3: Implement** the functions; file starts `// @ts-check`; page boot guarded by `document.body.dataset.page === "map"` (added in Task 7).
- [ ] **Step 4: Run** `node --test scripts/*.test.cjs` → PASS.
- [ ] **Step 5: Commit** `feat(map): map page logic (projection, heat, popups filter)`.

### Task 7: Map page, rendering and nav

**Files:** Create `static/map.html`; Modify `static/map.js` (boot + rendering), `static/styles.css`, nav in `static/index.html`, `static/profile.html`, `static/admin.html`.

- [ ] **Step 1: Page shell** `map.html` with `data-page="map"`, the shared topbar (copy profile.html's) with tabs Scan / Map (`aria-current`) / Profile / Admin; toolbar (heat window radios, popup mode radios, min ISK input in millions, Near system input using `/api/systems` search like the scan page, jumps number); `<canvas id="map-canvas">`; `#map-cards` stack; `#map-panel` side panel; `#map-status` for "Map data is still loading…". Add a `Map` link to the nav on the other three pages.
- [ ] **Step 2: Boot.** Load settings; fetch `/api/map/systems` (503 → status note, retry every 30 s); fetch heat; open `EventSource("/api/map/stream")`; refetch heat every 5 min and on window change; `ageOut` every 30 s.
- [ ] **Step 3: Render loop** (`requestAnimationFrame` only while something animates or the view changed): gate lines (low alpha), heat glows (radial gradients, additive `lighter` blend, radius/alpha from `heatLevel`), system dots by `secColor`, region names at mid zoom (centroid of region systems), system names past a zoom threshold, ping rings (2 s, red if ganked). Pan by drag, wheel/pinch zoom via `zoomAt`; respect `devicePixelRatio`; resize with the window.
- [ ] **Step 4: Live kills.** On `kill`: `mergeKill`; if `isNew || becameGank` → ping; if notable (and `isNew` or `becameGank`) → card (max 5, 10 s fade, hover pauses, click centres the system).
- [ ] **Step 5: Side panel.** Click a dot (nearest within 8 px) → panel with name, security, region, current counts, kills from `/api/map/systems/{id}/kills` via `renderKillCard`, zKill system link; Esc/× closes.
- [ ] **Step 6: Verify in the app.** `task run` against a database with live ingest on; open `/map`; check Jita/Amarr placement looks like the game map, pings appear, a card pops for a gank or ≥100M kill, settings survive reload, the side panel lists kills. Screenshot via the `run` skill.
- [ ] **Step 7: Run** `task test` and `task lint` → PASS.
- [ ] **Step 8: Commit** `feat(map): galaxy map tab with live kills, heat and popups`.
