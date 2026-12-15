# Remove a Scanned System Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The owner of a board can remove a scanned system from it, after a confirmation, for every page of the board.

**Architecture:** The store deletes the board's saved scans of the system and returns the highest ID it deleted. The hub drops the live card, stops its scan, sends `card_expired` to the board's pages and ignores any scan of that system with an ID at or below the removed one. An owner-only endpoint ties the two together. The page shows a × on each tile to the owner and confirms before calling it.

**Tech Stack:** Go 1.27 (net/http, pgx, Postgres 17), plain browser JS with `// @ts-check`, node:test.

**Spec:** `docs/superpowers/specs/2026-12-15-remove-system-design.md`

## Global Constraints

- Endpoint: `DELETE /api/sessions/current/systems/{system_id}`; 204 on success (also when nothing was there), 403 `"only the board's owner can remove a system"` for anyone else, 400 for a bad ID.
- Owner means `CurrentSession(user).OwnerUserID == user`, the same rule as `is_owner` in `GET /api/sessions/current`. User admins get no extra right here.
- Pages are told with the existing `card_expired` event (`{system_id}`).
- Confirm copy: shared board `Remove <system> from the board for everyone?`; personal board `Remove <system> from your board?`.
- UI says "capsuleer", never "pilot".

## Review Focus

1. A page opening while the owner removes the system: it must not bring the system back (hub ignores scans with ID ≤ the removed ID). Test in Task 2.
2. A member calling the endpoint directly: 403 and nothing removed. Test in Task 3.
3. Removing a system whose scan is still being scored: the scan stops and no later `card_rows`/`card_done` for it reaches a page. Test in Task 2.
4. Re-scanning after a removal brings the system back as a fresh card, not compared with the removed scan. Test in Task 2.
5. Removing a system twice, or one already expired: 204, no error. Test in Task 3.

---

### Task 1: Store deletes a board's scans of a system

**Files:** Modify `internal/store/sessions.go`; Test `internal/store/sessions_test.go`

**Interfaces:**
- Produces: `func (s *Store) RemoveSystemScans(ctx context.Context, sessionID string, systemID int32) (maxID int64, err error)`; maxID is 0 when nothing was deleted.

- [ ] Test `TestRemoveSystemScans`: two scans of system 5 and one of system 6 in session P, one of system 5 in session Q; removing (P, 5) returns the second scan's ID; `LatestScansBySystem(P)` then has only system 6; Q's scan of 5 is still there; removing (P, 5) again returns 0, nil.
- [ ] Implement with `DELETE ... WHERE session_id=$1 AND solar_system_id=$2 RETURNING id`, keeping the max.
- [ ] Run `go test ./internal/store -run TestRemoveSystemScans`; commit.

### Task 2: Hub removes a system's card

**Files:** Modify `internal/live/hub.go`; Test `internal/live/hub_test.go`

**Interfaces:**
- Consumes: Task 1's maxID.
- Produces: `func (h *Hub) RemoveSystem(sessionID string, systemID int32, upTo int64)`.

- [ ] Tests:
  - `TestRemoveSystemTellsPages`: two pages of S see Tama; `RemoveSystem("S", sysTama, id)` sends each `card_expired` for Tama; a page of T gets nothing; a later kill by its capsuleer re-scores nothing.
  - `TestRemoveSystemIgnoresOlderScans`: after removal, `Subscribe` with the removed scan in `initial`, `Seed` of it and `PublishScan` of it all leave no card (`HasCard` false, no event); a new scan with a higher ID publishes a card with `Compared == false`.
  - `TestRemoveSystemStopsRunningScan`: with the fake scorer holding a scan mid-stream, removal sends `card_expired` and nothing else for that system follows.
  - `TestRemovedMarkerForgottenAfterTTL`: the marker is dropped by the expiry loop once a TTL has passed.
- [ ] Implement: `removed map[cardKey]removal{upTo int64, at time.Time}`; `RemoveSystem` deletes and cancels the entry, clears `shown`, sends `card_expired` to the session's subscriptions and stores the marker (keeping the larger upTo). `Subscribe`, `Seed` and `BeginScan` skip a scan whose ID ≤ the marker's upTo (`BeginScan` returns a no-op). `expire` drops markers older than the TTL.
- [ ] Run `go test -race ./internal/live`; commit.

### Task 3: Owner-only endpoint

**Files:** Modify `internal/web/server.go`, `internal/web/handlers_sessions.go`; Test `internal/web/handlers_scan_test.go`

**Interfaces:**
- Consumes: Tasks 1 and 2; adds `RemoveSystemScans` to `SessionStore`.
- Produces: `DELETE /api/sessions/current/systems/{system_id}` behind the lookup permission.

- [ ] Test `TestOwnerRemovesSystem`: owner shares, member joins, member scans Jita, both streams get the card; member's DELETE is 403 and both still have it; owner's DELETE is 204, both streams get `card_expired` for Jita, and a fresh stream for either shows no Jita card; a second DELETE is 204; `/systems/abc` is 400. A personal board's owner can remove their own system too.
- [ ] Implement `handleRemoveSystem`: parse the ID, load the current session, check owner, `RemoveSystemScans`, then `Hub.RemoveSystem`.
- [ ] Run `go test -race ./internal/web`; commit.

### Task 4: × on the tile with confirmation

**Files:** Modify `static/scan-render.js`, `static/app.js`, `static/styles.css`; Test `scripts/app.test.cjs`

**Interfaces:**
- Consumes: Task 3's endpoint; `state.session.is_owner`, `state.session.shared`.
- Produces: `renderTile(card, opts)` takes `opts.removable`; `removeConfirmText(name, shared)`.

- [ ] Tests: `renderTile` with `removable: true` has a `button.tile-remove` with `data-remove="<id>"` and `aria-label="Remove <system>"` outside the tile button (no nested buttons); without it there is none; `removeConfirmText("Jita", true)` and `(…, false)` give the exact copy above.
- [ ] Implement: the × is a sibling of the tile button in its `<li>`; `onTileClick` handles `[data-remove]` first: `confirm(...)`, then `DELETE`, a notify on error. The card leaves via `card_expired`. CSS: the × sits top-right of the tile over the badge's corner, shown on hover/focus-within, always on touch screens.
- [ ] Run `node --test scripts/*.test.cjs` and `npx --yes -p typescript@5.9.3 tsc -p tsconfig.json`; commit.
