# Breakdown Window Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add top attacking hulls, a 24-hour EVE-time activity strip and recent losses to the kill breakdown window.

**Architecture:**
- `scan.KillBreakdown` counts hulls and hours over every kill it already loads.
- A new store query lists losses through a new victim index.
- `static/breakdown.js` renders three compact sections from the same response.

**Tech Stack:** Go + pgx/Postgres 17; plain JS (tsc-checked) + node:test.

**Spec:** `docs/superpowers/specs/2026-12-13-breakdown-window-design.md`

## Global Constraints
- Top 5 hulls. Up to 10 losses. Hours are UTC, 24 bins. The busiest stretch is 4 hours and wraps past midnight.
- Copy says "capsuleer". zKill links by ID, with `target="_blank" rel="noopener"`.
- Losses never affect scoring.
- Migration `012_victim_index.sql` is the single statement `CREATE INDEX CONCURRENTLY IF NOT EXISTS killmails_victim_char_idx ON killmails (victim_character_id, killmail_time DESC);`.
- Commits end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Review Focus
1. A capsuleer with more than 200 kills: hull and hour counts must cover all of them (`TestBreakdownHullsCoverAllKills`).
2. A victim ID of 0 (NPC losses) must never be queried as "losses" (`TestLossesSinceIgnoresZero`).
3. Ties in hull counts must give a stable order (count desc, then name) (`TestBreakdownHullsTopFive`).
4. The busiest stretch must wrap midnight, e.g. 22:00–02:00 (`"busiest stretch wraps midnight"`).
5. A ship name or system name containing HTML must render as text (`"escapes hull and loss names"`).

---

### Task 1: Losses query and index (store)
**Files:** Create `internal/dbschema/sql/012_victim_index.sql`. Modify `internal/store/killmails.go`. Test `internal/store/killmails_test.go`.

**Produces:**
```go
type Loss struct { KillmailID int64; Time time.Time; SystemID int32; ShipTypeID int32; AttackerCount int; TotalValue float64 }
func (s *Store) LossesSince(ctx context.Context, characterID int64, since time.Time, limit int) ([]Loss, error) // newest first; nil for id <= 0
```
- [ ] **Tests:**
  - `TestLossesSince`: seed 3 kills with victim 42 (one before `since`) and 1 with another victim. The result is the 2 kills, newest first, and `limit` caps it.
  - `TestLossesSinceIgnoresZero`: an ID of 0 returns nil without querying.
- [ ] Run and see them FAIL. Implement. Run and see them PASS. Commit: `feat(store): list a capsuleer's losses`.

### Task 2: Hulls, hours and losses in the breakdown (scan)
**Files:** Modify `internal/scan/breakdown.go`. Test `internal/scan/breakdown_test.go`.

**Produces (JSON):**
- `Breakdown.Hulls []HullCount` as `hulls`. `HullCount{ShipTypeID int32 "ship_type_id"; Name string "name"; Count int "count"; Tag string "tag"}`, where the tag is "hunter", "gank" or "".
- `Breakdown.Hours [24]int` as `hours`.
- `Breakdown.Losses []BreakdownLoss` as `losses`. `BreakdownLoss{KillmailID "killmail_id"; Time "time"; SystemID "system_id"; SystemName "system_name"; Security "security"; ShipTypeID "ship_type_id"; ShipName "ship_name"; Attackers "attackers"; Value "value"; ZkillURL "zkill_url"}`.
- Constants: `MaxBreakdownHulls = 5`, `MaxBreakdownLosses = 10`.
- The hull tag uses `threat.IsGankHull(type, group)` → "gank", else `threat.IsHunterHull(group)` → "hunter".
- Hulls are sorted by count desc, then name. Ship type 0 is skipped.

- [ ] **Tests:**
  - `TestBreakdownHullsTopFive`: 6 hull types with tied counts, giving 5 hulls in the stated order, with tags.
  - `TestBreakdownHullsCoverAllKills`: 210 kills, so the hull counts sum to 210 and the hours sum to 210.
  - `TestBreakdownHoursUTC`.
  - `TestBreakdownLosses`: a seeded loss appears with ship name, system name, value and a zKill URL; `losses` is `[]`, not null, when there are none.
- [ ] Run and see them FAIL. Implement. Run and see them PASS. Commit: `feat(scan): hulls, hours and losses in the kill breakdown`.

### Task 3: Render the sections (frontend)
**Files:** Modify `static/breakdown.js` and `static/styles.css`. Test `scripts/breakdown.test.cjs`.

**Produces:**
- `busiestStretch(hours) -> {start, end, count} | null`: the 4-hour window with the most kills, earliest start on ties; null when there are no kills.
- `kbHulls(hulls)`, `kbHours(hours, nowHour)` and `kbLosses(losses, now)` return HTML.
- `renderBreakdown` puts these sections after the summary and before "By kind of kill", using the current UTC hour from `now`.
- [ ] **Tests:**
  - "busiest stretch wraps midnight" (kills at 23, 0 and 1 give 22:00–02:00 or 23:00–03:00 per the tie rule; assert 22–02 by setting hour 22 > 0).
  - "hull bars and tags".
  - "hours mark the current hour".
  - "losses link zKill by id in a new tab".
  - "no losses message".
  - "escapes hull and loss names".
- [ ] Run and see them FAIL. Implement. Run `node --test` and tsc and see them PASS. Commit: `feat(page): hulls, EVE-time activity and losses in the breakdown`.

## Final checks
- `go vet ./...` and `go test -race ./...` (with the DB) pass; `node --test scripts/*.test.cjs` and tsc pass.
- A preview screenshot of the breakdown dialog.
