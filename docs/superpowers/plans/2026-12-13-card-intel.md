# Card Intel Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Cards show who arrived and who left since the previous scan, a dangerous arrival alerts, and alerts can raise browser notifications.

**Architecture:** The live hub diffs a new scan against the live scan it replaces and stamps every card it delivers with the result; the page renders it, decides arrival alerts per scan ID, and sends notifications while hidden.

**Tech Stack:** Go 1.27 (internal/live, internal/scan), plain browser JS checked by tsc, node:test.

**Spec:** `docs/superpowers/specs/2026-12-13-card-intel-design.md`

## Global Constraints

- UI copy says "capsuleer", never "pilot"; zKill links by character ID, `target="_blank" rel="noopener"`.
- No new dependencies. Frontend stays plain JS loaded by index.html, type-checked by `tsc -p tsconfig.json`.
- Diff only against a scan younger than the card TTL at the new scan's time.
- Re-scores and reconnects never re-alert an arrival already seen for that scan ID.

## Review Focus

1. Same capsuleer pasted with different case in the two scans → not new, not left. (Task 1 test `TestDiffIsCaseInsensitive`.)
2. A channel member's page that subscribes after the scan was delivered → still gets the diff. (Task 1 test `TestLateSubscriberGetsDiff`.)
3. Notification permission denied or API missing → switch reverts/hides, nothing throws. (Task 4 tests.)
4. Huge left list (hundreds leaving a trade hub) → line shows 8 names and "+N", not hundreds. (Task 2 test.)
5. Start-up burst of cards after a reload → no arrival alerts (settle window). (Task 3 test.)

---

### Task 1: Diff in the hub

**Files:** Modify `internal/scan/service.go`, `internal/live/hub.go`; Test `internal/live/hub_test.go`

**Interfaces — Produces:**
- `scan.Departed struct { Name string \`json:"name"\`; CharacterID int64 \`json:"character_id"\` }`
- `scan.Card` fields `Compared bool \`json:"compared"\``, `Arrived []string \`json:"arrived,omitempty"\``, `Left []Departed \`json:"left,omitempty"\``
- `func diffScans(prev, next []string, ids map[string]int64) (arrived []string, left []scan.Departed)` in hub.go (dedupe case-insensitively, keep first spelling, scan order).

- [ ] Write tests (fake source as in existing hub tests): `TestDiffArrivedAndLeft` (scan A,B,C then B,C,D within TTL → card compared, arrived [D], left [A with A's character ID from the first card]); `TestDiffIsCaseInsensitive`; `TestNoDiffWhenPreviousExpired` (second scan ≥ TTL after the first → compared false, no lists); `TestRescoreKeepsDiff` (kill committed after the second scan → re-scored card still has arrived [D]); `TestLateSubscriberGetsDiff`; `TestFirstScanNotCompared`; `TestDiffScans` table test incl. duplicates.
- [ ] Run `go test ./internal/live/` → FAIL (undefined).
- [ ] Implement: entry fields `compared bool; arrived []string; left []scan.Departed; ids map[string]int64`; `putLocked` computes the diff from `old` when `old.scan.ID != sc.ID && sc.CreatedAt.Sub(old.scan.CreatedAt) < h.ttl`; `scoreAndDeliver` sets `e.ids` from the first good card's rows (lower-cased name → CharacterID, resolved rows only) and stamps each card copy; `deliverPartial` stamps too.
- [ ] `go test -race ./internal/live/ ./internal/scan/ ./internal/web/` → PASS.
- [ ] Commit `feat(live): cards carry who arrived and left since the previous scan`.

### Task 2: Render arrivals and departures

**Files:** Modify `static/scan-render.js`, `static/styles.css`; Test `scripts/arrivals.test.cjs`

**Interfaces — Produces (scan-render.js):** `arrivedSet(card) -> Set<string>` (lower-case names, empty unless `card.compared`); `compareRows(a, b, arrived?)` new rows first within a level; `renderLeft(card) -> string` ("" when none); `renderRow` shows `<span class="tag tag-new" title="Not in the previous scan of this system">new</span>` when `extra.arrived` has the row name; `renderTile` adds `<span class="churn"><b class="in">+N</b> <b class="out">−M</b></span>` when compared and non-zero (each part only when non-zero).

- [ ] Tests: NEW tag on an arrived row (case-insensitive) and not on others or when `compared` is false; sort puts new rows first within a level but never above a higher level; left line with 3 names links IDs to `https://zkillboard.com/character/<id>/` in a new tab and plain text for ID 0; 200 left → 8 names and "+192" with all names in the title; tile shows "+2" and "−1" only when non-zero; escapes names.
- [ ] Run `node --test scripts/arrivals.test.cjs` → FAIL.
- [ ] Implement; pass `arrived` through `renderDetail` → `renderRow` extra; left line after the table frame.
- [ ] `node --test scripts/*.test.cjs` and `npx --yes -p typescript@5.9.3 tsc -p tsconfig.json` → PASS.
- [ ] Commit `feat(page): mark new arrivals and list who left local`.

### Task 3: Dangerous arrival alerts

**Files:** Modify `static/app.js`; Test `scripts/arrivals.test.cjs`

**Interfaces — Produces:** `dangerousArrivals(card) -> any[]` (arrived rows at level "high", non-partial, compared); `shouldAlert(event, settings)` keeps its contract for sound; new `alertReason(event) -> "danger" | "raised" | "arrival" | ""` used for corner alert, sound and notifications; `event.arrivalNew` is true only the first time the page sees `scan.id` for that system and outside the settle window (tracked in `state.arrivalSeen: Map<number, number>`).

- [ ] Tests: arrival of a High row on a Danger card that is not new and not raised → reason "arrival"; same scan ID again (re-score) → ""; partial card → ""; Caution arrival → ""; existing new-danger and raised cases unchanged; sound only when `alert_sound`.
- [ ] Run → FAIL.
- [ ] Implement in `onCardEvent`.
- [ ] All node tests + tsc → PASS.
- [ ] Commit `feat(page): a dangerous arrival alerts even in a danger system`.

### Task 4: Desktop notifications

**Files:** Modify `static/index.html`, `static/app.js`, `static/styles.css`; Test `scripts/arrivals.test.cjs`

**Interfaces — Produces:** `notificationText(card, reason) -> {title, body, tag}`; `notifyEnabled() / setNotifyEnabled(on)` over localStorage key `ets.notify`; `maybeNotify(card, reason)` (only when enabled, permission "granted", and `document.hidden || !document.hasFocus()`).

- [ ] Tests: text for arrival ("Tama · DANGER", body "Bob Hunter (new), Amy (new)"), for danger with 5 drivers (3 names + "+2"), tag `ets-system-<id>`; `maybeNotify` creates nothing when visible+focused, when permission is not granted, when disabled, or when `Notification` is undefined; creates one with the text when hidden.
- [ ] Run → FAIL.
- [ ] Implement: switch `#notify` beside `#sound` ("Desktop notifications"), hidden without the API; on enable call `Notification.requestPermission()`, on refusal uncheck and `notify("Notifications are blocked for this site. Allow them in the browser's site settings.", true)`; onclick → `window.focus()`, select the system, close.
- [ ] All node tests + tsc + `go test ./internal/web/` (static asset tests) → PASS.
- [ ] Commit `feat(page): optional desktop notifications for alerts`.
