# Data Quality Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Warn on cards when estimated labels may be wrong, and enrich the newest scan's capsuleers first.

**Architecture:**
- `ingest.Enricher.Queue` puts new IDs at the front and evicts the oldest when full.
- `scan.Service` holds an atomic `LabelQuality`. `build` counts the card's archive-labelled kills and sets `Verdict.LabelWarning`.
- An app worker refreshes the quality every 30 minutes.
- The page renders the note.
- The admin health response says whether cards warn.

**Tech Stack:** Go + pgx; plain JS + node:test.

**Spec:** `docs/superpowers/specs/2026-12-13-data-quality-design.md`

## Global Constraints
- Threshold `LabelWarnBelow = 0.90`; minimum sample `LabelWarnMinSample = 200`; refresh every 30 minutes over the last 90 days.
- The warning never changes `Verdict.Level`.
- Copy says "capsuleer". Commits end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Review Focus
1. **No measurement yet** (zero LabelQuality) gives no warning (`TestLabelWarningNeedsMeasurement`).
2. **A kill shared by two capsuleers on the card** is counted once (`TestLabelWarningCountsDistinctKills`).
3. **Padding** only warns when the viewer turned padding off (`TestLabelWarningPaddingOnlyWhenExcluded`).
4. **A full queue** keeps the newest scan and drops the oldest waiting IDs (`TestEnrichFullEvictsOldest`).
5. **Pending rows on partial cards** don't contribute archive kills: they have no ID, so they are not loaded. This is pinned by construction (no extra test).

---

### Task 1: Newest scan first (ingest)
**Files:** Modify `internal/ingest/enrich.go`. Test `internal/ingest/enrich_test.go`.
- `Queue(ids)` keeps the given order of new and moved-up IDs and puts them at the front.
- Cooldown and ban behave as before.
- When the queue goes over capacity, IDs are evicted from the back; their `queued` entries are deleted and the eviction is logged once per overflow.

- [ ] **Tests:**
  - `TestEnrichNewestScanFirst`: Queue([1,2]) then Queue([3,4]) pops 3, 4, 1, 2.
  - `TestEnrichQueueMovesUp`: Queue([1,2,3]) then Queue([3]) pops 3, 1, 2.
  - `TestEnrichFullEvictsOldest`: at capacity 3, Queue([1,2,3]) then Queue([4]) gives length 3 and pops 4, 1, 2.
  - Update `TestEnrichQueueDedup` for the new order.
- [ ] Run and see them FAIL. Implement. Run and see them PASS. Commit: `feat(ingest): enrich the newest scan's capsuleers first`.

### Task 2: Label warning on cards (threat, scan)
**Files:** Modify `internal/threat/types.go` (`Verdict.LabelWarning string json:"label_warning,omitempty"`). Create `internal/scan/labels.go` and `internal/scan/labels_test.go`. Modify `internal/scan/service.go`.

**Produces:**
```go
type LabelQuality struct { GankedMatch, PaddingMatch float64; GankedSample, PaddingSample int }
const LabelWarnBelow = 0.90; const LabelWarnMinSample = 200
func (q LabelQuality) GankedLow() bool  // sample >= min && match < below
func (q LabelQuality) PaddingLow() bool
func (s *Service) SetLabelQuality(q LabelQuality)
func labelWarning(q LabelQuality, aks []store.AttackerKill, snap *staticdata.Snapshot, includePadding bool) string
```
- Distinct archive killmails are counted. A highsec kill is one where `threat.SecurityClass` gives Highsec.
- If gank labels are low and there are N highsec archive kills (N > 0): `Gank labels on N older kills are estimated (P% accurate); ganks may be miscounted until zKill labels arrive.`
- Otherwise, if padding labels are low, padding is excluded and there are M archive kills (M > 0): `Shuttle and rookie ship labels on M older kills are estimated (P% accurate); some may be counted or left out wrongly until zKill labels arrive.`
- Use "kill" when N is 1. P is rounded to a whole percent.
- [ ] **Tests:**
  - `TestLabelWarningNeedsMeasurement`.
  - `TestLabelWarningGank` (exact text, singular and plural).
  - `TestLabelWarningCountsDistinctKills`.
  - `TestLabelWarningIgnoresLiveAndEnriched`.
  - `TestLabelWarningPaddingOnlyWhenExcluded`.
  - `TestCardCarriesLabelWarning` (DB): Card with SetLabelQuality(low) and an archive highsec kill gives a non-empty `Verdict.LabelWarning` and the level is unchanged.
- [ ] Run and see them FAIL. Implement. Run and see them PASS. Commit: `feat(scan): warn when estimated labels may be wrong`.

### Task 3: Refresh worker, admin flag, page note (app, web, static)
**Files:**
- Modify `internal/app/workers.go` (or `app.go`): a goroutine that calls `st.LabelMatchRate(now-90d)` at start and then every 30 minutes, and calls `cards.SetLabelQuality`. An error is logged and the old value kept.
- Modify `internal/web/handlers_admin_health.go`: `labelStats` gains `CardsWarn bool json:"cards_warn"`, set from `scan.LabelQuality{...}.GankedLow() || ...PaddingLow()`.
- Modify `static/scan-render.js` (`renderDetail` adds `note note-labels` with the warning after the coverage note), `static/admin.js` (the tile foot reads "Cards warn: below 90%" when `cards_warn`, else "Approximate, over recent kills."), and `static/styles.css`.
- Tests: `internal/app/labels_test.go` (the refresh function sets the quality, using a fake source), `internal/web/handlers_admin_health_test.go` (`cards_warn`), and `scripts/app.test.cjs` / `scripts/admin.test.cjs`.

**Produces:** `func refreshLabelQuality(ctx context.Context, src labelSource, set func(scan.LabelQuality), now time.Time) error`, where `labelSource` has `LabelMatchRate`.
- [ ] Write the tests. Run and see them FAIL. Implement. Run and see them PASS (go and node, plus tsc). Commit: `feat: refresh label quality and show the warning`.

## Final checks
- `go vet ./...` and `go test -race ./...` pass; node tests and tsc pass.
