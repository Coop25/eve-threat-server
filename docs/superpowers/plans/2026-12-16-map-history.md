# Map History Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** History mode with a date range and timelapse on the map.
**Spec:** `docs/superpowers/specs/2026-12-16-map-history-design.md`
**Tech:** Go + pgx, vanilla JS canvas, `go test`, `node --test`, `tsc`.

## Review Focus

- Bad dates (`from > to`, a span over 366 days, `to` after today, garbage) return 400 and are never queried. Handler tests.
- A range with no kills: `systems` and `frames` are empty or sparse but present, and the page shows an empty map rather than an error. Handler test plus a JS `frameCounts` test.
- The hourly/daily boundary: a 3-day range is hourly (72 steps); 4 days is daily (4 steps). Handler test.
- Kills exactly at midnight of `to + 1` are excluded; kills at 00:00 of `from` are included. Store test.
- Live kills arriving in History: no ping or popup, still merged into the live heat. Covered by the `onMapKill` guard (DOM; checked manually).

### Task 1: store
- `store.HistoryBucket{Start time.Time; SystemID int32; Kills, Ganks int}`; `(*Store).MapHistory(ctx, from, until time.Time, hourly bool) ([]HistoryBucket, error)`: `date_trunc` in UTC, `[from, until)`, `mapKillFilter`, ordered by start and system.
- `SystemKills` gains `until time.Time` (`killmail_time < until`); its caller passes `Now()`.
- Test `TestMapHistoryBuckets`: kills at from 00:00, mid-day, `until` exactly (excluded), an NPC kill (excluded), and a gank; hourly and daily bucket counts.

### Task 2: handler
- `parseHistoryRange(q url.Values, now time.Time) (from, until time.Time, hourly bool, err error)`, unit tested.
- `handleMapHistory` builds totals and per-step frames, writes gzip when accepted, with a cache (`historyCache`: map + mutex, TTL by whether the range includes today, max 16 entries) and a semaphore (chan of size 2). The route goes in server.go under `lookup`; `MapStore` gains `MapHistory`.
- `handleMapSystemKills` honours `from`/`to` through `parseHistoryRange`.
- Tests: 400s, the 72-step versus 4-step boundary, frames content, gzip, and range kills.

### Task 3: map.js pure helpers (test first)
- `historyPreset(name, todayISO) -> {from,to}` for `7d`/`30d`/`year` (year = the last 365 days including today).
- `frameCounts(resp, index) -> Map<id,{kills,ganks}>` (`index < 0` gives the totals).
- `historyScale(resp, index) -> number`: `min(1, 8 / maxLevel)`, where maxLevel is over the totals when `index < 0`, or over all frames otherwise.
- `stepLabel(resp, index) -> string`: "Total 2026-12-01 – 2026-12-07", "2026-12-03", or "2026-12-03 14:00 UTC".

### Task 4: page
- Bar: `map-view` seg (Live/History); `#map-hist` controls row (from/to date inputs, preset seg, Play button, speed seg, Total button, range slider, label), hidden in Live; the Heat window control is hidden in History.
- `mapState.view` (name it `mode` to avoid clashing with the existing `view`), `mapState.hist` (resp, index, playing timer, speed).
- `drawMapLayer` and the label ranking use `activeHeat()` → `{counts, scale}`. Panel counts and kills follow the mode. `onMapKill` merges, then returns before pings and popups in History.
- Check in the scratch preview (add `/api/map/history` there); run all tests and `tsc`; commit.
