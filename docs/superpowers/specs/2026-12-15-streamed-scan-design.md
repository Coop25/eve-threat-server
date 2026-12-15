# Streamed scans: card in progress plus row batches

Date: 2026-12-15. Status: draft for the owner's approval. Approach chosen by
the owner ("go with card in progress plus row batches"); alert rule chosen by
the owner ("alert right away when a hunter shows up").

## Why

A big local takes far too long to show and sometimes never shows. Measured on
production on 2026-12-15 with a 1,738-name Jita local (names already cached):

| After submit | What the stream sent |
|---|---|
| +0.6 s | `scan_progress` names 0 / 1738 |
| +8 s | `scan_progress` history |
| +42 s | the first and only card (final) |

- No partial card arrived at all; the "quick" card (`QuickCard`) runs the
  same heavy queries as the final one.
- About 33 s of the 42 s is building the card (`Service.build`): kills of
  1,738 capsuleers, then activity, ganker sets and names of every corporation
  and alliance on the card.
- One Jita card is 1.58 MB of JSON: each capsuleer is sent twice
  (`result.pilots` and `rows`, ~330 bytes each). The stream sets
  `no-transform`, so Cloudflare does not compress it. Live re-scores in Jita
  re-sent the whole card about every 20 s (7.9 MB in 100 s).
- A page that connects or reconnects, and every live re-score, rebuilds each
  card from scratch under a 30 s limit (`scoreTimeout`, `Hub.Subscribe`,
  `rescoreAt`). A Jita build takes ~33 s, so a refresh can silently deliver
  nothing, and re-scores of big cards can silently fail.
- A first scan of mostly unknown names takes the chunked path
  (`resolveInChunks`), which builds a full card after every 250 names. That
  runs past the 2-minute publish limit (`publishTimeout`), the context is
  cancelled and the page is left on "Scanning 1738 capsuleers" forever, with
  no error.

The owner's goal: every system, Jita included, starts showing capsuleers
right away and fills in as they are scored. Nobody knows who is dangerous
until they are scored, so nothing may wait for the whole local.

## Goals

- The card appears at once, marked as scanning, with how far along it is.
- Capsuleers appear as they are scored, in batches, sorted into the list by
  danger as they arrive.
- The alert (sound, notification, danger highlight) fires as soon as a batch
  makes the card dangerous (a hunter or ganker shows up), not at the end.
- What a scan sends is proportional to the local, once: no whole-card resends.
- A scan that fails or runs out of time says so on the page; rows already
  shown stay.
- Every system gets faster, not just big ones.

Proposed targets (the builder's yardstick, not promises): Jita 1,738 cached
names: first rows < 1 s after submit, last rows < 10 s, under 1 MB sent per
page for the scan; a typical Jita re-score under 50 KB.

## Non-goals

- No separate cache server (Redis or similar). The live card already lives in
  the hub's memory for its 15 minutes; the slow part is building it, which a
  card cache does not help. Anything worth precomputing goes in Postgres.
- The desktop scan API (`POST /api/v1/scans`) does not change.
- Scoring rules (`internal/threat`) do not change.

## Anti-goals

- A scan that never finishes and never says why.
- Rows that jump around while the user reads them, beyond moving up when they
  get more dangerous.
- Alerting more than once for the same scan for the same thing.

## Approaches

| | How | Trade-off |
|---|---|---|
| **A. Card in progress plus row batches (chosen)** | `card_start`, then batches of new or changed rows, then `card_done` with the system-wide parts | Most work (new events, page merge logic, re-score diffs); the only one where both speed and bytes stay flat as locals grow |
| B. Whole card after each batch | Reuse today's partial-card path | Quickest to build; ~18 growing cards, ~15 MB per Jita scan, slower than today on a weak link |
| C. Page polls for rows | `GET rows after #N` until done | Simple server; breaks the live push model, every channel mate polls |

The owner picked A.

## Design

### What the page shows

```
Jita  ▸ scanning 620 / 1,738   worst so far: DANGER
 ───────────────────────────────────────────────
 ▲ Vex Kedrin        HIGH   14 ganks (7d)
 ▲ Zero Zark         MED     3 hunting kills
   Abishia           low     0 kills
   … 620 scored, 1,118 to go
```

- The tile and the detail appear on `card_start`, with the progress bar
  ("Looking up names …" while names are being resolved, then "Scoring 620 /
  1,738").
- Rows are added per batch and kept sorted by danger (the page's existing
  order). Unscored names are not drawn as rows; a single line counts them.
- The headline shows the worst level found so far; once done it is the
  normal verdict.
- **Re-scan of a system already on screen** (the owner's choice: keep the
  previous scan on screen and update it in place). Desktop clients re-send a
  system every time local changes, so this is the common case:
  - `card_start` of the new scan lists the names that left; their rows go at
    once (and feed the existing "left" list).
  - Capsuleers still there keep their last scores until re-scored; their
    rows are re-sent only if something changed.
  - New arrivals slot in as they are scored.
  - The tile and headline never show a lower level than the previous scan
    while the new one runs; the finished scan's verdict replaces it (and may
    be lower). The danger alert state is not cleared mid-scan.
  - A first scan of a system (nothing on screen) starts empty.
- On failure the progress bar becomes "Scan stopped: <reason>", the rows
  scored so far stay, and the tile keeps its worst-so-far level.

### Stream events

Rows are keyed by the capsuleer's name, lowercased (`k`), so a row carries
over from one scan of a system to the next. All events carry `system_id` and the scan's
generation/sequence, so a page drops anything older than what it has (as
today's `gen`/`seq`).

- `card_start`: system name, security, space, the `scan` object (as today),
  `total` names, the arrived/left comparison when available.
- `card_rows`: `rows` (each with `k`), new or changed since the last batch
  this page got; `scored` / `total`; `so_far` (the verdict level and headline
  over the rows scored so far); `raised` (see Alerts).
- `card_done`: the final verdict, groups, unresolved names, watch IDs, hash.
  `raised` as today.
- `scan_failed`: `reason` (for example "took longer than 2 minutes", "name
  lookup at CCP failed"). The card keeps the rows it has.
- `scan_progress` stays for the name-lookup stage.
- `card` (a whole card) stays only as the snapshot a page gets when it
  connects (or reconnects) to a finished card, and is slimmed: no
  `result.pilots` (rows already carry each score). A page connecting during a
  scan gets `card_start` plus one `card_rows` with everything scored so far.
- Builder's call (approved with this doc): the hub keeps the scored card in
  memory per (session, system, distinct viewer settings) for the card's
  life. A page connecting with settings already held gets the stored card
  as its snapshot, with no re-scoring; this removes the 30 s rebuild on every
  connect. A page whose settings no held card matches starts its own scoring
  run, streamed to it the same way. Memory is a few MB per Jita-sized card
  per settings, which is acceptable at this server's scale; cards go when
  they expire or the session has no pages.
- Re-scores work from the stored card: re-load data only for the capsuleers
  and entities the triggering kill or enrichment touches, re-run
  `threat.Evaluate` over all rows (CPU only), and send the diff. No 30 s
  rebuild of the whole card.
- Re-scores (a new kill, enrichment, list change) send one `card_rows` with
  only the rows that changed and, when the verdict or groups changed, a
  `card_done`. Nothing when nothing changed (as today's hash check).

### Scoring pipeline (per distinct viewer settings, as today)

1. Store the scan, send `card_start` and `scan_progress` at once (before any
   query).
2. Split names: cached (name cache) first, unknown after. Cached names are
   scored in batches of ~100 right away.
3. Unknown names are looked up at ESI in chunks (as today, 250); each chunk's
   names are scored and sent as soon as it returns. Lookups and scoring of
   the previous chunk may overlap.
4. Per batch: load kills of the batch's capsuleers only; load corp/alliance
   data only for corporations and alliances not already loaded for this
   scan; once-per-scan data (coverage holes, label quality, names of
   entities) is loaded once.
5. After each batch, run `threat.Evaluate` over every capsuleer scored so far
   (CPU only, cheap) and diff each row against what was last sent: send the
   new rows plus earlier rows whose score, level, reasons or tags changed
   (fleet groupings can raise a capsuleer scored earlier).
6. When all names are scored: `card_done`. The finished card is kept in the
   hub as today (for snapshots, re-scores and the next scan's comparison).

`QuickCard`, `resolveInChunks`' per-chunk full cards and `deliverPartial` /
`deliverInterim` are replaced by this pipeline.

### Alerts

The owner's rule: alert right away when a hunter shows up.

- After each batch, if `so_far` reaches the level that alerts today (a hunter
  or ganker on the card, i.e. danger), the page alerts at once: sound,
  notification, danger highlight, as a finished danger card does today.
- Builder's call (approved with this doc): within one scan, a batch alerts
  when it either makes the card dangerous or brings a dangerous capsuleer
  (hunter or ganker) who was not on the system's previous scan (an arrival).
  At most one alert per batch, and never twice for the same capsuleer in the
  same scan. `card_done` does not repeat an alert a batch already gave.
  Only danger alerts, as today.
- "▲ Raised" compares against the previous finished scan of the system, as
  today; it may now be set on a `card_rows` event.
- The start-up burst rule (`settleUntil`) and arrival alerts keep working.

### Speed

- **Measure first.** Extend the `scan: card scored` log line (and a metric)
  with each query's time: per-capsuleer kills, entity activity, ganker sets,
  coverage, names. This ships first; the streaming work does not wait for
  it. The owner deploys it and runs a Jita scan (the builder has no
  production access) and the numbers go in this doc. Only the running
  totals wait for those numbers.
- **Running totals in Postgres** for what is the same for every scan:
  per-corporation and per-alliance kill and gank counts and ganker sets,
  kept in daily buckets, updated when kills are ingested and when labels
  change, built for history by a migration. Results must stay exactly what
  they are today (builder's call, approved with this doc): whole days come
  from the buckets, the partial day at the edge of the window from the kill
  tables. Corp/alliance lookups become reads by ID. Build these for
  the queries the measurement shows are slow; if the measurement points
  elsewhere, bring the numbers to the owner before changing course.
- Per-capsuleer kills stay a query on kills (scoring needs each kill's
  system, jumps away and ships), but per batch, so the first rows do not wait
  for the rest.

### Time limit

The 2-minute limit stays as an upper bound, but is no longer silent: past it,
or on any scoring error, the pages get `scan_failed`, and the rows already
sent stay. With batches, a slow scan still shows most of its rows.

## Testing

- Service: batches come out in order (cached first), each row exactly once
  unless it changed, earlier rows re-sent when a fleet grouping changes them,
  `so_far` levels, failure mid-scan.
- Hub: generation/sequence ordering with batches, a page joining mid-scan,
  re-scores sending only changed rows, `scan_failed` on timeout.
- Page (`scripts/*.test.cjs`): merging batches by `k`, re-scan carry-over, sorting, alert once per
  level per scan, failed scan keeps rows, snapshot on reconnect.
- A golden size check: a 1,738-row scan's events stay under the byte target.

## Left to the builder

- Exact batch size (start at 100) and whether lookups and scoring overlap.
- Exact event field names beyond those above, and how `card_rows` encodes a
  row (the existing row JSON without `result.pilots` is fine).
- How the page draws the "N to go" line and the failed state, within the
  existing look.
- Table and index design for the running totals, once measured.
