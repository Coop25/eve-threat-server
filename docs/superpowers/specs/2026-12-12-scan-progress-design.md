# Scan progress and results on the fly

Date: 2026-12-12. Status: approved by the owner ("do the scan progress and
results on the fly"; approach B+C).

## Why

A big local (a trade hub: 1,500–5,000 names) takes seconds to score. Today the
scan page shows nothing until the whole card is ready: no tile, no progress,
the Scan button stays disabled until `POST /api/scans` returns, which waits
for the card (up to `publishTimeout`, 30 s). Most of the wait is resolving
names the server has never seen at CCP (`POST /universe/ids/` in batches of
500, then affiliations in batches of 1,000).

## What the user sees

1. Scan returns at once (the paste box clears, "Scan submitted.").
2. Within about a second the system's tile and detail appear as a **partial
   card**: every capsuleer the server already knows (name cache) is scored
   with their real kills; names it has not seen yet are rows marked
   **looking up…** (not UNKNOWN). Hunters the user has scanned before are
   therefore visible almost immediately.
3. A **progress bar** on the tile and at the top of the detail says what is
   happening: "Looking up names 1,500 / 3,120", then "Checking kill history",
   then it disappears.
4. The **final card** replaces the partial one. The alert sound and the
   "▲ Raised" tag only fire on final cards.

Everyone watching the session (a channel) sees the same progress and partial
card.

## Server

### Resolver (internal/esi/resolver.go)

- `Cached(ctx, names) (found []store.Character, missing []string, err)`:
  cache only, no ESI; stale affiliations are used as they are.
- `Resolve` gains a progress hook: `ResolveWithProgress(ctx, names, onProgress
  func(done, total int))` reports names checked so far out of the names that
  needed ESI (after each `/universe/ids/` batch); `Resolve` calls it with a nil
  hook. `Client.resolveCharacters` takes the callback.

### Scan service (internal/scan)

- `NameResolver` gains `Cached` and `ResolveWithProgress` (update fakes).
- `Service.QuickCard(ctx, names, systemID, set) (Card, error)`: like `Card`
  but resolves with `Cached` only. Names not in the cache become rows with
  `pending: true` (`Resolved: false`), listed in `card.Pending` and **not**
  in `Unresolved`; the verdict ignores pending rows (they are neither
  unresolved nor scored). `card.Partial = true`.
- `Service.CardWithProgress(ctx, names, systemID, set, onProgress
  func(stage string, done, total int)) (Card, error)`: `Card` with stage
  reports: `"names"` (done/total from the resolver), then `"history"`
  (0/0) before the kill query. `Card` = `CardWithProgress` with a nil hook.
- New JSON: `scan.Row.Pending bool "pending"`, `Card.Partial bool "partial"`,
  `Card.Pending []string "pending"` (omitted when empty is fine either way;
  keep the golden JSON test in sync).
- Log one line per scored scan at info level: names, cached, ESI-resolved,
  durations of resolve / kill query / scoring (no names in the log).

### Hub (internal/live/hub.go)

- `CardSource` gains `QuickCard` and `CardWithProgress` (same signatures).
- New event type `EventScanProgress = "scan_progress"` with
  `{system_id, stage, done, total}` (add `Stage string`, `Done, Total int` to
  `Event`; the web layer serialises them).
- `PublishScan` becomes:
  1. put the card entry (as now);
  2. send `scan_progress {stage:"names", done:0, total:len(names)}` to the
     session's pages;
  3. for each distinct viewer settings: `QuickCard` → deliver as a `card`
     event with `Raised: false`, **without** updating `shown[system].level`
     (the level used for "raised") — only final cards update it; a partial
     card that is older than what the page has (gen/seq) is skipped as usual;
  4. `CardWithProgress` per settings as today's `scoreAndDeliver`, forwarding
     progress as `scan_progress` events (throttle: at most one per 250 ms per
     scan, always the last);
  5. final delivery exactly as today (raised computed against the last final
     level).
  - Re-scores (`rescoreAt`) are unchanged: no partials or progress.
  - If a newer scan for the same system replaces this one, stop sending its
    progress and partials (generation check, as for cards).
- `onCardBuilt` hook gets only the final card.

### Web (internal/web)

- `submitScan` stores the scan and starts `PublishScan` in a goroutine
  (context `WithoutCancel` + `publishTimeout`, as now) instead of waiting, so
  `POST /api/scans` and `POST /api/v1/scans` return at once. The desktop
  response's `delivered` (an open page exists) is unchanged.
- `sse.go`: `scan_progress` events are written as
  `event: scan_progress` / `data: {"system_id":…, "stage":…, "done":…, "total":…}`.

## Page (static/)

- `scan_progress` → store per system `{stage, done, total, at}`; render a slim
  progress bar on the system's tile (a placeholder tile if no card for that
  system exists yet: system name from the systems the page knows or "Scanning
  …", tile shows "Scanning N capsuleers…") and a line at the top of the
  detail: "Looking up names 1,500 / 3,120" / "Checking kill history".
  Progress clears when a final (non-partial) card for that system arrives, or
  after 60 s without news.
- `card` with `partial: true` → render as normal, but: no alert sound
  (`shouldAlert` false), no raised tracking (`trackRaised` not called), the
  tile/detail show the progress bar, and pending rows show **looking up…** in
  the threat column (dim, no badge colour), sorted after resolved rows; the
  count strip counts pending separately ("N looking up").
- Final card → as today.
- Respect `prefers-reduced-motion` (no animated stripes).

## Tests (TDD)

- esi: `Cached` returns cache hits only and makes no HTTP call; progress hook
  is called per batch with cumulative counts (httptest ESI).
- scan: `QuickCard` marks uncached names pending, not unresolved; verdict
  ignores pending; `CardWithProgress` reports `names` then `history`; golden
  JSON updated.
- live: `PublishScan` sends `scan_progress`, then a partial card (Raised
  false), then the final card; a partial danger card followed by a final
  danger card yields Raised on the final when the previous final level was
  lower (partial must not swallow it); a replaced scan stops sending.
- web: `POST /api/scans` returns before scoring finishes (fake card source
  that blocks until released); the stream then carries progress, partial and
  final events.
- page (node): progress rendering, partial card never alerts and never feeds
  `trackRaised`, pending rows render "looking up…", progress clears on the
  final card.

## Out of scope

- Partial cards per ESI batch (only one partial: cached names). Progress bars
  cover the rest.
- Re-score streaming.
