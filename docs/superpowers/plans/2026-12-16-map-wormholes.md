# Map Wormholes Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Draw every wormhole system on the Map tab in blocks grouped by class, with heat, pings, popups and the side panel working for them.

**Architecture:** Static data gains a wormhole class per system and region; `MapData` returns classed wormhole systems with no position; `map.js` lays them out in class blocks right of New Eden. The live stream then carries wormhole kills, which the Kills tab drops client-side.

**Tech Stack:** Go + Postgres (pgx), vanilla JS canvas, `node --test`.

**Spec:** `docs/superpowers/specs/2026-12-16-map-wormholes-design.md`

## Global Constraints

- Wormhole systems are ids 31000000–31999999. Class ids: 1–6 = C1–C6, 12 = Thera, 13 = Shattered, 14–18 = Drifter (one group). A system's own `wormhole_class_id` wins over its region's.
- No gate lines for J-space; a wormhole system is never "near" (not selectable as the Near system, not in Near suggestions).
- The map still opens fitted to New Eden only.
- UI says "capsuleer", not "pilot"; zKill links by ID in a new tab.
- No new dependencies.

## Review Focus

- A wormhole system whose region has no class and that has none itself (e.g. 31000000-range oddities): left off the map, not drawn at 0,0. Pinned in Task 2's store test.
- Toggle off, then a live wormhole kill: no ping, no popup, but heat still counted so toggling on shows it. Pinned in Task 4 (`visibleSystems`, `shouldShowKill` tests).
- Typing a wormhole name into Near: rejected with a notice, setting unchanged. Pinned in Task 4 (`nearCandidate` test).
- Kill cards and panel for a wormhole system show the class ("C5"), not "-1.0". Pinned in Task 3's `renderKillCard` test.
- Kills tab never lists a wormhole kill from the stream. Pinned in Task 5.

---

### Task 1: Static data stores wormhole class

**Files:**
- Create: `internal/dbschema/sql/023_wormhole_class.sql`
- Modify: `internal/staticdata/loader.go`, `internal/store/static.go`
- Test: `internal/staticdata/staticdata_test.go` (fixture regenerated with `-update`)

**Interfaces:**
- Produces: `store.StaticSystem.WormholeClass int16` and `store.StaticRegion.WormholeClass int16` (0 = none), stored in new nullable `systems.wormhole_class` / `regions.wormhole_class` (`SMALLINT`, 0 stored as NULL).

- [ ] Migration: add both columns; `UPDATE static_meta SET value = value || '+wh' WHERE key = 'build';` (forces a reload, like `018_map.sql`).
- [ ] Fixture: add region `11000001` (`"wormhole_class_id":5`, name `A-R00001`) to a new `regions.json` entry, and systems `31000001` "J100001" (region 11000001, no own class) and `31000005` "Thera" (region 11000001, own `"wormhole_class_id":12`), both with `"stargates_to_system_ids":[]` and no `position2_d`. Regenerate with `go test ./internal/staticdata -run TestWriteFixture -update`.
- [ ] Failing test `TestLoadWormholeClass`: after load, query via a new `store.SystemWormholeClasses(ctx) (map[int32]int16, error)` (system id → effective class, systems with one only): want `{31000001: 5, 31000005: 12}`.
- [ ] Implement: `refSystem`/`refRegion` gain `WormholeClass int16 \`json:"wormhole_class_id"\``; `ReplaceStatic` copies the columns; `SystemWormholeClasses` is `SELECT s.system_id, COALESCE(s.wormhole_class, r.wormhole_class) FROM systems s LEFT JOIN regions r USING (region_id) WHERE COALESCE(...) IS NOT NULL`.
- [ ] `go test ./internal/staticdata ./internal/store` passes; commit.

### Task 2: MapData and /api/map/systems include classed wormholes

**Files:**
- Modify: `internal/store/static.go` (`MapSystem`, `MapData`), `internal/web/handlers_map.go`
- Test: `internal/store/static_test.go`, `internal/web/handlers_map_test.go`

**Interfaces:**
- Produces: `store.MapSystem.Class int16` (0 for k-space; X, Y are 0 for wormholes); JSON system gains `"class"` (omitempty).

- [ ] Extend `TestMapDataFiltersSystems`: add region `{ID: 11000001, WormholeClass: 5}`, `J3` (31000003, region 11000001) and `J4` (31000004, own class 13, region 0). Existing J1/J2 (no class) stay excluded. Want ids `[1 2 31000003 31000004]`, classes 5 and 13, gates still `[[1 2]]`.
- [ ] Implement as a second `UNION ALL` branch selecting wormhole systems (31000000–31999999) with an effective class, `x`/`y` as 0, ordered by id overall.
- [ ] Handler test: `seedMap` adds one classed wormhole; `TestMapSystemsData` asserts it appears with `class` and k-space ones have none.
- [ ] `go test ./internal/store ./internal/web ./internal/app` passes; commit.

### Task 3: map.js wormhole layout and labels (pure)

**Files:**
- Modify: `static/map.js`
- Test: `scripts/map.test.cjs`

**Interfaces:**
- Produces:
  - `whGroup(cls: number): string` → `"1"`…`"6"`, `"12"`, `"13"`, `"drifter"` (14–18), else `String(cls)`.
  - `whLabel(cls: number): string` → `"C1"`…`"C6"`, `"Thera"`, `"Shattered"`, `"Drifter"`, else `"Class N"`.
  - `whColor(cls: number): string` (one hex per group).
  - `layoutWormholes(systems): {label:string, color:string, x:number, y:number}[]`: sets `x`, `y` on every system with `class` (mutates), returns one heading per group. Places groups in order C1…C6, Thera, Shattered, Drifter, then others; a 3-column grid of blocks starting right of the k-space bounding box (gap 8 % of its width) and top-aligned with its top; each block is a `ceil(sqrt(n))`-wide grid of its systems by name; cell = k-space width / 300; block pitch = (largest block side + 4) cells; heading 2 cells above its block's top centre.
  - `renderKillCard` shows `whLabel` in `whColor` instead of security for a classed system.

- [ ] Tests: `whLabel`/`whGroup` table (1, 6, 12, 13, 14, 18, 99); `layoutWormholes` on k-space `[{x:0,y:0},{x:300,y:100}]` + wormholes of classes 1,1,5,14: every wormhole `x > 300`, the two C1s share a block, no two wormholes at the same point, k-space untouched, headings `["C1","C5","Drifter"]`; `renderKillCard` for a class-5 system contains `C5` and not `-1.0`.
- [ ] Implement; `node --test scripts/map.test.cjs` passes; commit.

### Task 4: Map page draws, toggles and guards wormholes

**Files:**
- Modify: `static/map.js`, `static/map.html`, `static/styles.css` (only if the checkbox needs it)
- Test: `scripts/map.test.cjs`

**Interfaces:**
- Consumes: Task 3 functions.
- Produces: setting `showWormholes` (default `true`) in `DEFAULT_SETTINGS`; pure helpers `visibleSystems(systems, show)`, `shouldShowKill(sys, settings)` (false only for a classed system with `showWormholes` false), `nearCandidate(sys)` (false for classed systems).

- [ ] Tests for the three helpers and that `loadSettings` defaults `showWormholes` to true.
- [ ] `initMapData`: run `layoutWormholes`, keep headings in `mapState.whHeadings`; `makeView` / `sizeMapCanvas` fit only k-space systems; `byColor` uses `whColor` for classed systems.
- [ ] `drawMapLayer`: iterate `visibleSystems`; skip glows for hidden systems; draw headings (class color, same font as region names) at every zoom below `REGION_ZOOM_MAX` when shown. Click/hover use `visibleSystems`.
- [ ] `onMapKill`: merge heat always; ping, popup and panel update only if `shouldShowKill`.
- [ ] Panel: classed system shows `whLabel` in `whColor` and "<label> wormhole · <region>"; Near input rejects non-`nearCandidate` names ("<name> is a wormhole system, so nothing is ever within jumps of it."); suggestions skip them.
- [ ] `map.html`: `<label class="map-ctl"><input type="checkbox" id="map-wh"> Wormholes</label>` after the Popups control; change handler saves and redraws (closing the panel if it shows a hidden system).
- [ ] `node --test scripts/*.test.cjs` passes; check the page in the preview (`scripts/preview.cjs`); commit.

### Task 5: Kills tab ignores wormhole kills

**Files:** Modify `static/kills.js`; Test `scripts/kills.test.cjs`

- [ ] Test: `kfOnKill`-path helper `kfInFeed(kill)` false for `system_id` 31000005, true for 30000142.
- [ ] `kfOnKill` returns early when `!kfInFeed(kill)`.
- [ ] `node --test scripts/kills.test.cjs` passes; commit.
