# Streamed Scans Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A scan opens its card at once and fills it with capsuleers in batches as they are scored; re-scans update the card in place; nothing waits for the whole local, nothing is resent whole, and a failed scan says so.

**Architecture:** `internal/scan` gains a stateful `Stream` per (scan, viewer settings) that resolves names (cached first, then ESI chunks), scores them in batches, re-evaluates everything scored so far and emits only new or changed rows. The live hub keeps one stream ("view") per settings for each live card, streams its updates as `card_start` / `card_rows` / `card_done` / `scan_failed` events, serves snapshots from it on connect and re-scores it in place. The page merges these events into the card object it already renders.

**Tech Stack:** Go 1.27 (`internal/scan`, `internal/live`, `internal/web`), Postgres 17 (pgx), plain browser JS type-checked by `tsc -p tsconfig.json`, `node:test`.

**Spec:** `docs/superpowers/specs/2026-12-15-streamed-scan-design.md`

## Global Constraints

- UI copy says "capsuleer", never "pilot"; zKill links by ID, `target="_blank" rel="noopener"`.
- No new Go modules or npm packages.
- Scoring rules (`internal/threat`) do not change; a finished streamed card has the same rows and verdict as today's `Card` for the same input.
- Batch size `scan.BatchSize = 100`; ESI lookup chunk `scan.LookupChunk = 250`; publish limit stays `publishTimeout = 2 * time.Minute`; re-score limit becomes `scoreTimeout = 2 * time.Minute`.
- Rows are keyed by the lower-cased name: `Row.Key string \`json:"key"\``.
- The desktop scan API (`POST /api/v1/scans`) request and response do not change.
- Streamed scans use cached affiliations as they are (the background affiliation refresher keeps them fresh); they no longer re-resolve every cached name at ESI.
- Go tests that touch SQL need `task dev-db-up` and run with `ETS_TEST_DATABASE_URL` (as `task test` sets it).

## Review Focus

1. A newer scan of the same system arrives while the old one is still streaming → the old stream's events stop at once; the page never gets rows of both. (Task 5 `TestNewScanStopsOldStream`.)
2. The same capsuleer pasted twice, or in different case → one row, `total` counts distinct names. (Task 3 `TestStreamDedupesNames`.)
3. ESI fails half-way through a big first scan → rows scored so far stay, the page gets `scan_failed` "name lookup at CCP failed", no endless spinner. (Task 3 `TestStreamESIErrorKeepsRows`, Task 5 `TestScanFailedEvent`.)
4. A Jita-sized scan must not overflow a page's 64-event buffer → one event per batch, ≤ 25 events for 1,738 names including progress. (Task 5 `TestBigScanEventCount`.)
5. A page reconnecting mid-scan, or with settings no view has → gets `card_start` plus everything so far, or its own stream; never a 30 s rebuild that may come back empty. (Task 6 `TestSubscribeMidScanGetsSnapshot`, `TestSubscribeNewSettingsStartsView`.)

---

### Task 1: Per-query timings in the scan log

Ships first, alone, so the owner can deploy it and time one Jita scan (the running totals in Task 10 wait for those numbers).

**Files:** Modify `internal/scan/service.go`; Test `internal/scan/service_test.go`

**Interfaces — Produces:** `buildTimings` gains `entityActivity, gankers, holes, names time.Duration`; the `scan: card scored` log line gains `entity_activity`, `gankers`, `coverage`, `entity_names` (rounded to ms) next to `kill_query`.

- [ ] Write `TestBuildRecordsEachQueryTime`: build a card for the end-to-end fixture via `s.build`; assert every field of the returned `buildTimings` is `> 0`.
- [ ] `go test ./internal/scan/ -run TestBuildRecordsEachQueryTime` → FAIL (unknown fields).
- [ ] Time each store call in `build` into the new fields; add them to the log line in `card`.
- [ ] Test passes; `go test ./internal/scan/` passes.
- [ ] Commit `feat: log how long each scan query takes`.

### Task 2: `scan.Stream` scores batches and sends only what changed

**Files:** Create `internal/scan/stream.go`; Modify `internal/scan/service.go` (move the per-batch parts of `build` into helpers the stream calls); Test `internal/scan/stream_test.go`

**Interfaces — Produces:**
```go
const BatchSize = 100
const LookupChunk = 250

// Update is what one batch (or one re-score) changed.
type Update struct {
    Rows   []Row         // new or changed rows since the last Update, in no set order
    Result threat.Result // verdict and groups over everything scored so far (Pilots nil)
    Scored, Total int    // distinct names scored so far / in the scan
}

// Stream scores one scan for one settings. Safe for one writer (Run or
// Refresh) and concurrent Snapshot readers.
type Stream struct { /* mu, header Card, names, rows map[string]Row, sent map[string]string (key -> row hash), loaded kills/entities, baseline */ }

func (s *Service) NewStream(names []string, systemID int32, set threat.Settings, base *Card) *Stream
func (st *Stream) Header() Card                 // system id/name/security/space only
func (st *Stream) add(ctx context.Context, chars []store.Character, unresolved []string) (Update, error)
func (st *Stream) Snapshot() Card               // every row so far (carried + scored), verdict so far, Scanning, Scored, Total; Rows sorted in scan order
```
`Card` gains `Scanning bool \`json:"scanning,omitempty"\``, `Scored int \`json:"scored,omitempty"\``, `Total int \`json:"total,omitempty"\``; `Row` gains `Key`.

Rules `add` must follow:
- Load kills only for characters not loaded yet (reuse `killCache`), entity activity / gankers / names only for corporations and alliances not loaded yet; coverage holes and label quality once per stream.
- Run `threat.Evaluate` (via `evaluate`) over all scored inputs, build rows as `build` does, then emit each row whose hash differs from `sent[key]` and record it.
- **Carry-over:** `base` (the previous finished card for these settings, or nil) seeds `rows` and `sent` with its rows whose key is in `names`; those rows count as not scored until re-scored and are emitted again only if they changed.
- **Floor:** while `Scored < Total`, `Update.Result.Verdict` is `base`'s verdict when that ranks higher (`threat.Rank`) than the so-far verdict; once all are scored, the real verdict.

- [ ] Write tests (DB fixture from `service_test.go`'s `newEnv`):
  - `TestStreamBatchesEmitNewRows`: 3 names, two `add` calls (2 then 1) → first Update has 2 rows, second 1, `Scored` 2 then 3.
  - `TestStreamResendsRowChangedByGroup`: two hunters of one corp added in separate batches → second Update includes the first hunter again (group boost changed it).
  - `TestStreamUnchangedRowsNotResent`: add the same characters' batch, then a batch of an unrelated quiet capsuleer → second Update has exactly 1 row.
  - `TestStreamCarryOverAndFloor`: base card with a danger verdict and rows A,B; new names B,C → `Snapshot` has rows B (carried) and none for A; after adding C only, Update verdict level is danger (floor); after adding B unchanged, B is not in the Update and the verdict is the real one.
  - `TestStreamFinalMatchesCard`: adding all fixture names in batches of 1 gives a `Snapshot` whose rows and verdict equal `Service.Card` for the same input (compare with `hashCard`).
- [ ] `go test ./internal/scan/ -run TestStream` → FAIL (undefined).
- [ ] Implement `stream.go`; split `build` so `Card` and `Stream` share the row/verdict code (no duplicate scoring logic).
- [ ] Tests pass; whole `./internal/scan/` passes.
- [ ] Commit `feat: score a scan in batches that send only new or changed rows`.

### Task 3: `Stream.Run` resolves names in order and reports failures

**Files:** Modify `internal/scan/stream.go`, `internal/scan/service.go`; Test `internal/scan/stream_test.go`, `internal/scan/service_test.go`

**Interfaces:**
- Consumes: Task 2's `Stream`, `add`, `Update`.
- Produces:
```go
// Run resolves and scores every name, calling emit after each batch and
// onLookup(done, total) after each ESI chunk (total = names not cached).
// On error the rows emitted so far stand; the error is a *ScanError.
func (st *Stream) Run(ctx context.Context, emit func(Update), onLookup func(done, total int)) error

type ScanError struct{ Reason string; Err error } // Error(), Unwrap()
const (
    ReasonTimeout = "took longer than 2 minutes"
    ReasonLookup  = "name lookup at CCP failed"
    ReasonScoring = "scoring failed"
)
func (s *Service) CachedIDs(ctx context.Context, names []string) (map[string]int64, error) // lower-cased name -> ID, cache only
```
- `NameResolver` drops `ResolveWithProgress`; `Service.Card` becomes `NewStream(...).Run` with a nil emit, returning `Snapshot()`. Delete `QuickCard`, `CardWithProgress`, `resolveInChunks`, `StageHistory`, `Card.Partial`, `Card.Pending`, `Row.Pending`; keep `StageNames` for `onLookup` progress.

Order: `Cached(names)` → score cached characters in `BatchSize` batches → for the missing names in `LookupChunk` chunks: `Resolve(chunk)`, `onLookup`, score the found ones in `BatchSize` batches, add the not-found as unresolved rows with that chunk's last batch. Names are de-duplicated case-insensitively first (first spelling kept). `context.DeadlineExceeded` → `ReasonTimeout`; resolver error → `ReasonLookup`; store error → `ReasonScoring`.

- [ ] Write tests:
  - `TestStreamRunsCachedFirst`: resolver whose `Cached` knows A and `Resolve` knows B → first emitted Update contains A only.
  - `TestStreamDedupesNames`: names `["Ann", "ann", "Bob"]` → `Total` 2, one `ann` row.
  - `TestStreamBatchesBigLocal`: 230 cached fake characters → 3 emits of 100/100/30 rows.
  - `TestStreamESIErrorKeepsRows`: `Resolve` errors → `Run` returns `*ScanError` with `ReasonLookup`; `Snapshot` still has the cached rows and `Scanning` true.
  - `TestStreamTimeout`: context already past its deadline before the second batch → `ReasonTimeout`.
  - Update existing tests: drop `TestQuickCard*`, `TestCardWithProgress*`; `TestOnCardScoredCalledForFullCardOnly` keeps passing via `Card`.
- [ ] Run → FAIL; implement; run `go test ./internal/scan/ ./internal/esi/` → PASS (update the esi resolver and its fakes for the removed method).
- [ ] Commit `feat: stream a scan cached names first and say why it failed`.

### Task 4: `Stream.Refresh` re-scores in place

**Files:** Modify `internal/scan/stream.go`; Test `internal/scan/stream_test.go`

**Interfaces — Produces:**
```go
// Refresh reloads kills of chars, entity data of corps and allies (all
// loaded data when all is true; label quality and coverage too) and
// re-evaluates. changed is false when no row and not the verdict or groups changed.
func (st *Stream) Refresh(ctx context.Context, chars, corps, allies []int64, all bool) (u Update, changed bool, err error)
func (st *Stream) Watch() Watch
```

- [ ] Write tests: `TestRefreshSendsOnlyAffectedRow` (insert a new kill for one fixture capsuleer, `Refresh` with that char → Update has exactly that row); `TestRefreshNothingChanged` (`changed` false, no rows); `TestRefreshAllReloadsLabels` (relabel a kill in the store, `all` true → affected row changes).
- [ ] Run → FAIL; implement (drop the characters' kills from the cache and reload them; same for entity maps); PASS.
- [ ] Commit `feat: re-score a streamed card in place, sending changed rows`.

### Task 5: Hub publishes scans as streamed views

**Files:** Modify `internal/live/hub.go`; Test `internal/live/hub_test.go`

**Interfaces:**
- Consumes: `scan.Stream` via:
```go
type Scorer interface {
    NewStream(names []string, systemID int32, set threat.Settings, base *scan.Card) CardStream
    CachedIDs(ctx context.Context, names []string) (map[string]int64, error)
}
type CardStream interface {
    Header() scan.Card
    Run(ctx context.Context, emit func(scan.Update), onLookup func(done, total int)) error
    Refresh(ctx context.Context, chars, corps, allies []int64, all bool) (scan.Update, bool, error)
    Snapshot() scan.Card
    Watch() scan.Watch
}
```
  (`CardSource` is replaced; `app.go` wires `*scan.Service` through a one-line adapter.)
- Produces events:
```go
const (
    EventCardStart = "card_start" // Card: header + Compared/Arrived/Left + Total; Scan
    EventCardRows  = "card_rows"  // Rows, Result (verdict/groups), Scored, Total; Raised
    EventCardDone  = "card_done"  // Result, Unresolved, Watch, Hash; Raised
    EventScanFailed = "scan_failed" // Reason
)
```
  `Event` gains `Rows []scan.Row`, `Result *threat.Result`, `Scored, Total int`, `Reason string`. `EventCard` stays for snapshots only.
- `entry` gains `views map[threat.Settings]*view`; `view{stream CardStream; done, failed bool; reason string; level threat.VerdictLevel /* last finished verdict */; running bool}`.

Rules:
- `BeginScan`: new generation; for each distinct settings among the session's pages, `base` = the previous generation's view snapshot for those settings if done; send `card_start` to those pages at once, then run the view: each `emit` → `card_rows` (under the lock, only while `e.gen == gen`), `onLookup` → `scan_progress` (existing throttle); success → `card_done`; error → `scan_failed` with `ScanError.Reason`.
- `Raised` on `card_rows`/`card_done`: the update's verdict ranks above the page's `shown.level` (last finished level of this system for that page); then `shown.level` takes the new level so a scan raises once per level.
- `onCardBuilt` gets the first view's final `Snapshot()`; with no pages, run one view with `threat.DefaultSettings()` silently.
- `fillLeftIDs` uses `CachedIDs`.
- Delete `deliverPartial`, `deliverInterim`, the `QuickCard` paths.

- [ ] Write tests with a fake `CardStream` (emits scripted Updates; blocks on a channel when asked):
  - `TestPublishSendsStartRowsDone`: event order `card_start`, `scan_progress`, `card_rows`×2, `card_done`.
  - `TestNewScanStopsOldStream`: second scan of the system while the first's fake is blocked → after unblocking, no `card_rows` of the first reach the page.
  - `TestScanFailedEvent`: fake `Run` returns `&scan.ScanError{Reason: scan.ReasonLookup}` → `scan_failed` with that reason, after the rows already emitted.
  - `TestRaisedOncePerLevel`: rows updates quiet → danger → danger → `Raised` true only on the first danger.
  - `TestRescanPassesBase`: second scan's `NewStream` gets the first view's snapshot as `base`.
  - `TestBigScanEventCount`: real-size fake (1,738 names, 18 updates, 7 lookup reports) → ≤ 25 events, page not dropped.
  - Rewrite the existing hub tests that used `QuickCard`/`CardWithProgress` to the new events.
- [ ] Run `go test -race ./internal/live/` → FAIL; implement; PASS.
- [ ] Commit `feat: send scans as a card in progress filled by row batches`.

### Task 6: Hub snapshots on connect and re-scores views in place

**Files:** Modify `internal/live/hub.go`; Test `internal/live/hub_test.go`

**Interfaces:** Consumes Task 5's views and `CardStream.Refresh`/`Snapshot`/`Watch`. `scoreTimeout` = 2 min.

Rules:
- `Subscribe`: for each live card, the view for the page's settings: done → one `card` event with `Snapshot()`; running → `card_start` + one `card_rows` with every snapshot row; failed → snapshot `card` then `scan_failed`; no view → start one (streamed to every page with those settings). The `initial` store scans still seed cards the hub lacks (after a restart), which then start views.
- Re-scores (`rescoreAt`, `RescoreAll`, `CharactersEnriched`, `KillCommitted`): per done view, `Refresh` with the matched IDs (`all` for `RescoreAll`); changed → `card_rows` (+ `card_done` when verdict or groups changed). A running view marks itself pending and refreshes once when done.
- After a view finishes or refreshes, the entry's watch IDs (`setWatch`) and `ids` come from `Watch()` / the snapshot rows, so kill matching and the next scan's Left list keep working.
- Views of a card go with the card on expiry; a view whose settings no page has for one TTL is dropped.

- [ ] Write tests: `TestSubscribeDoneViewGetsSnapshotWithoutScoring` (fake counts `NewStream`/`Run` calls: none on connect); `TestSubscribeMidScanGetsSnapshot`; `TestSubscribeNewSettingsStartsView`; `TestRescoreSendsOnlyChangedRows`; `TestRescoreWhileRunningWaits`; `TestRescoreNothingChangedSendsNothing`.
- [ ] Run → FAIL; implement; `go test -race ./internal/live/` PASS.
- [ ] Commit `feat: open pages from stored cards and re-score them in place`.

### Task 7: Stream the new events to the browser

**Files:** Modify `internal/web/sse.go`, `internal/app/app.go` (adapter), `docs/desktop-api.md` only if it describes stream events; Test `internal/web/handlers_scan_test.go`

**Interfaces:** JSON per event (`system_id` on all):
- `card_start`: `{card: {system_id, system_name, security, space, compared, arrived, left, total, scanning: true}, scan}`
- `card_rows`: `{rows: [Row…], verdict, groups, scored, total, raised}`
- `card_done`: `{verdict, groups, unresolved, watch, hash, raised}`
- `scan_failed`: `{reason}`
- `card`: the snapshot card **without** `result.pilots` (set `Result.Pilots = nil`; add `omitempty` to the `pilots` tag).

- [ ] Write tests (the existing `openStream` helper): `TestStreamSendsCardInProgress` (submit through the API, read `card_start`, ≥1 `card_rows`, `card_done`; rows carry `key`); `TestSnapshotHasNoPilots`; `TestStreamEventBytes` (1,738 fake capsuleers through a fake scorer: total bytes of the scan's events < 1,000,000).
- [ ] Run → FAIL; implement; `go test ./internal/web/ ./internal/app/` PASS.
- [ ] Commit `feat: stream card_start, card_rows, card_done and scan_failed`.

### Task 8: Page merges streamed events (pure functions)

**Files:** Create `static/scan-stream.js` (loaded in `static/index.html` after `scan-state.js`); Test `scripts/scan-stream.test.cjs`

**Interfaces — Produces** (pure, no DOM; cards keep today's shape: `result.verdict`, `result.groups`, `rows`):
```js
/** @returns {any} card */ function applyStart(prev, ev)     // keeps prev rows whose key is not in ev.card.left; prev verdict kept; scanning, scored 0, total
/** @returns {any} card */ function applyRows(card, ev)      // upsert rows by key, set verdict/groups/scored/total
/** @returns {any} card */ function applyDone(card, ev)      // verdict, groups, unresolved, hash; scanning false
/** @returns {any} card */ function applyFailed(card, ev)    // scanning false, failed: reason
/** @returns {"arrival"|"danger"|"raised"|""} */ function batchAlert(card, ev, seen) // seen: Set of keys already alerted for this scan
```
`batchAlert`: "raised" if `ev.raised` and verdict is danger; "danger" if the card is new (first scan of the system, not settling) and the verdict just became danger; "arrival" if `ev.rows` has a `high` row whose key is in `card.arrived` and not in `seen`. At most one reason per call; the caller adds the batch's high arrival keys to `seen`.

- [ ] Write tests: start on an empty system; start on a shown system drops left rows and keeps the rest; rows upsert by key (case of name irrelevant); done clears scanning; failed keeps rows; `batchAlert` fires danger once, arrival once per capsuleer, nothing on an unchanged re-send.
- [ ] `node --test scripts/scan-stream.test.cjs` → FAIL; implement; PASS; `npx tsc -p tsconfig.json` clean.
- [ ] Commit `feat: merge streamed card events on the page`.

### Task 9: Page wiring, progress and failed state

**Files:** Modify `static/app.js`, `static/scan-render.js`, `static/styles.css`; Test `scripts/app.test.cjs`

**Interfaces:** Consumes Task 8. Handlers `onCardStartEvent`, `onCardRowsEvent`, `onCardDoneEvent`, `onScanFailedEvent` registered in `connect()`; `onCardEvent` stays for snapshots. Remove `partial`/`pending` handling (`firstSight` via partial, `dangerousArrivals`' partial check, `alertReason`'s partial check). A system's danger alert is cleared only by a `card_done` (or snapshot) whose verdict is below danger, never mid-scan. Tiles sort by `result.verdict` as today; the floor keeps a re-scanned system in place.

Copy (exact):
- Progress bar while names are looked up: existing text. While scoring: `Scoring 620 / 1,738` (`toLocaleString("en-US")`).
- Detail line under the rows while scanning: `… 620 scored, 1,118 to go`.
- Failed: progress bar replaced by `Scan stopped: <reason>`.

- [ ] Write tests in `app.test.cjs`: a start → rows(danger) sequence beeps once (sound on) and sets the alert; a following rows(danger) does not beep; a re-scan start of a danger system keeps the tile danger; `scan_failed` shows the stopped text and keeps rows; `progressText` for the scoring stage; reconnect snapshot with `scanning: true` shows progress.
- [ ] `node --test scripts/*.test.cjs` → FAIL; implement; PASS; `npx tsc -p tsconfig.json` clean.
- [ ] Commit `feat: show scans filling in, with progress and failures`.

### Task 10: Running totals per corporation and alliance (gated)

**STOP before this task.** It needs the owner's Jita timings from Task 1 deployed to production. Record them in the spec's Speed section. If the entity activity and ganker queries are not the bulk of the time, report to the owner instead of building this.

**Files:** Create `internal/dbschema/sql/018_entity_days.sql`; Modify `internal/store/killmails.go`, `internal/store/ingest.go` (and wherever labels are rewritten); Test `internal/store/killmails_test.go`

**Interfaces — Produces:** tables `entity_day_activity(entity_id bigint, day date, kills int, ganks int, PRIMARY KEY (entity_id, day))` and `entity_day_gankers(entity_id bigint, day date, character_id bigint, PRIMARY KEY (entity_id, day, character_id))`, filled by the migration from history and kept current on killmail insert and label change. `EntityActivitySince` and `EntityGankersSince` keep their signatures and exact results: whole days from these tables, the window's partial first day from the kill tables.

- [ ] Write tests: for random windows over seeded kills (including ones starting mid-day), the new `EntityActivitySince`/`EntityGankersSince` equal the old SQL's results (keep the old query as a test oracle); relabelling a kill to/from "ganked" updates both tables.
- [ ] Run → FAIL; implement; PASS; `task bench` no slower than before.
- [ ] Commit `perf: keep daily corp and alliance totals for scan scoring`.
