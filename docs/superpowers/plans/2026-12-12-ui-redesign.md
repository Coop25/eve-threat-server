# UI Redesign (Layout B "Split") Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the scan, profile and admin UI with the approved Layout B design, and add the three small server changes it needs.

**Architecture:** Plain HTML/CSS and `// @ts-check` browser JS under `static/`, embedded in the Go binary and served by `internal/web`. Pure render functions (HTML strings, every server string escaped) live in their own files and are tested with `node --test` through `scripts/app-source.cjs`; page wiring stays thin. A dev-only preview server feeds fixture data so layouts can be screenshotted without Discord login.

**Tech Stack:** Go 1.x (`net/http`, `embed`), Postgres-backed integration tests, vanilla JS (ES2022, no build), `node --test`, `tsc` type check (`npx --yes -p typescript@5.9.3 tsc -p tsconfig.json`), headless Microsoft Edge for screenshots.

**Spec:** `docs/superpowers/specs/2026-12-12-ui-redesign-design.md`
**Visual reference (read these, copy their CSS):** the approved mockups, saved into the repo by Task 3 at `docs/superpowers/specs/2026-12-12-ui-mockups/{scan,profile,admin}.html`.

## Global Constraints

- EVE characters are "capsuleers" in all UI text, never "pilots" (code identifiers may keep `pilot`).
- Every zKillboard link: `target="_blank" rel="noopener"`, by ID: `https://zkillboard.com/{character|corporation|alliance|system}/{id}/`.
- Dark-only, `color-scheme: dark`; colors only through the `:root` tokens copied from the scan mockup.
- No third-party requests at runtime: fonts are self-hosted woff2 files in `static/`.
- Every `.js` file under `static/` starts with `// @ts-check`; `tsc` passes.
- No inline handlers and no inline `<script>` in `static/*.html` (existing test `the page has no inline handlers and loads no inline scripts`).
- Never `window.confirm`/`alert`/`prompt`: confirmations are two-click buttons in the page ("End channel" → "Click again to end", resets after 3 s).
- Every server string goes through `escapeHtml` before reaching `innerHTML`.
- Severity is never color-only: each level always shows its word (DANGER/CAUTION/QUIET/UNKNOWN, HIGH/CAUTION/LOW/UNKNOWN).
- `prefers-reduced-motion: reduce` disables animations and smooth scrolling.
- Breakpoints: wide > 1500 px (sidebar 320, systems 360), ≤ 1500 (300/300), ≤ 1180 (systems become one horizontal row above the detail, tiles 260 px), ≤ 760 (single column, page scroll).
- Commits go on the current feature branch `Coop25/ui-full-page-layout`; never `master`.

## Review Focus

1. **Empty states:** no live systems at all (fresh personal session) → sidebar works, systems column says "No live systems yet. Paste local or scan from the desktop app.", detail shows nothing broken; test in Task 5 (`renderEmptyDetail`).
2. **Selected system expires or the stream reopens:** the selection falls back to the worst remaining system, or to the empty state; test in Task 5 (`pickSelected`).
3. **Huge local (300 capsuleers, long corp/alliance names, unresolved names with HTML):** one line per row, ellipsis, escaped; test in Task 5 (`renderRow` escaping + 300-row render).
4. **Non-owner in a channel:** sees count and Invite (share_url), no member names, no End button; test in Task 1 (Go) and Task 6 (`renderSessionBlock`).
5. **Card without a known system (`system_id` 0, `space: "unknown"`):** header says "Unknown system", no zKill system link; test in Task 5 (`renderDetail` unknown system).

---

### Task 1: Invite link for every channel member

**Files:**
- Modify: `internal/web/handlers_sessions.go` (`handleCurrentSession`)
- Test: `internal/web/handlers_settings_test.go` (extend `TestCurrentSessionNamesChannelOwner`)

**Interfaces:**
- Produces: `GET /api/sessions/current` JSON gains `"share_url": string` when `shared` is true (absent for personal sessions). Built as `strings.TrimRight(PublicBaseURL, "/") + "/s/" + ShareToken`, same as `handleShare`. Factor that into `func (s *Server) shareURL(token string) string` and use it in both handlers.

- [ ] **Step 1: Extend the test.** In `TestCurrentSessionNamesChannelOwner` add `ShareURL string \`json:"share_url"\`` to `v`; assert the guest's `v.ShareURL` ends with `"/s/"+token`; assert the owner's view also has it; assert the personal-session response does not contain `share_url`.
- [ ] **Step 2: Run** `task dev-db-up` then `ETS_TEST_DATABASE_URL=postgres://ets:ets@localhost:55432/ets?sslmode=disable go test ./internal/web -run TestCurrentSessionNamesChannelOwner` → FAIL (share_url missing).
- [ ] **Step 3: Implement** `shareURL` and set `out["share_url"]` inside the `if cur.Shared` block (the session row `cur` already carries `ShareToken`).
- [ ] **Step 4: Run** the same test → PASS; then `go test ./internal/web` → PASS.
- [ ] **Step 5: Commit** `feat(sessions): return the invite link to every channel member`.

### Task 2: Card expiry time and hunting-kill count

**Files:**
- Modify: `internal/web/sse.go` (`streamScanJSON`, `streamEvent`)
- Modify: `internal/threat/types.go` (`PilotScore`), `internal/threat/pilot.go` (where `ps.Hunter` is set)
- Test: `internal/threat/threat_test.go`, `internal/web/handlers_scan_test.go`, `internal/scan/service_test.go:430` (golden JSON)

**Interfaces:**
- Produces: stream `card` events' `scan` object gains `"expires_at": RFC3339` = `scan.created_at + Deps.CardTTL`.
- Produces: every row gains `"hunting_kills": int` (`threat.PilotScore.HuntingKills`), the `hunts` count `pilot.go` already computes.

- [ ] **Step 1: Write failing tests.** `TestHuntingKillsCounted` in `threat_test.go`: reuse the setup of `TestSoloPvEHunterIsDanger`, assert `ps.HuntingKills` equals the number of hunting kills fed in, and is 0 for a pilot with only fleet kills (setup of `TestFleetKillsBarelyCount`). In `TestStreamSendsInitialCards` decode `scan.expires_at` and assert it equals `created_at + 15m` (the default `CardTTL`).
- [ ] **Step 2: Run** `go test ./internal/threat ./internal/web -run 'TestHuntingKillsCounted|TestStreamSendsInitialCards'` → FAIL.
- [ ] **Step 3: Implement.** Add `HuntingKills int \`json:"hunting_kills"\`` after `Ganks`; set `ps.HuntingKills = hunts`. Add `ExpiresAt time.Time \`json:"expires_at"\`` to `streamScanJSON`, set from `sc.CreatedAt.Add(s.deps.CardTTL)`. Update the golden row JSON in `service_test.go:430` to include `"hunting_kills":0`.
- [ ] **Step 4: Run** `go test ./...` (with `ETS_TEST_DATABASE_URL`) → PASS.
- [ ] **Step 5: Commit** `feat: send card expiry and hunting-kill count to the browser`.

### Task 3: Fonts, design tokens, shared components, preview server

**Files:**
- Create: `static/barlow-semi-condensed-{400,500,600,700}.woff2`, `static/barlow-condensed-{600,700}.woff2`, `static/jetbrains-mono-{400,500}.woff2` (latin subsets, from `https://cdn.jsdelivr.net/npm/@fontsource/<family>@5.1.0/files/<family>-latin-<weight>-normal.woff2`; check each is a real woff2: starts with bytes `wOF2`)
- Create: `third_party/fonts/OFL.txt` (SIL OFL 1.1 text) and `third_party/fonts/README.md` (families, versions, source URLs)
- Modify: `static/embed.go` (`//go:embed *.html *.js *.css *.woff2`), `internal/web/static.go` (`staticTypes[".woff2"] = "font/woff2"`, and `Cache-Control: public, max-age=31536000, immutable` for `.woff2` only)
- Rewrite: `static/styles.css` (tokens, `@font-face`, base and shared components)
- Create: `docs/superpowers/specs/2026-12-12-ui-mockups/{scan,profile,admin}.html` (copy from `C:\Users\frank\AppData\Local\Temp\claude\88bcdc7d4fa04ab3\849aefeb-77df-4ec7-aa27-f0510c1c91e9\scratchpad\mockups\{b,profile,admin}.html`)
- Create: `scripts/preview.cjs`, `scripts/preview-fixtures.js`
- Test: `internal/web/server_test.go`

**Interfaces:**
- Produces CSS tokens (names exactly as in the scan mockup `:root`): `--bg --panel --panel-2 --panel-3 --line --line-2 --text --muted --faint --accent --accent-ink --accent-tint --danger --danger-solid --danger-tint --danger-edge --caution --caution-tint --caution-edge --quiet --quiet-tint --quiet-edge --unknown --unknown-tint --unknown-edge --sec-hi --sec-mid --sec-low --sec-null --sec-wh --focus --ui --display --mono`.
- Produces shared classes used by every page (copy rules from the mockups): `.block .block-h .block-b`, `.btn .btn-primary .btn-ghost .btn-danger .btn-sm .btn-block`, `.seg` (radio segmented control), `.chip` (checkbox chip), `.switch`, `.tip .tip-btn .tip-pop` (fixed-position, positioned by JS), `.lvl .lvl-{high,caution,low,unknown}`, `.badge`, `.tag .tag-hunter .tag-ganker`, `.raised-tag`, `.live`, `.topbar .brand-mark .tabs` (Profile/Admin header), `.toast`, `.sr`, `.v-{danger,caution,quiet,unknown}` (sets `--edge --tint --vc`; must win over component defaults: write it as `.banner.v-danger` etc. where a component sets its own defaults — the mockup had that bug).
- Produces in `common.js`: `positionFloating(el: HTMLElement, anchor: DOMRect): void` (place above the anchor, below if no room, clamped 8 px inside the viewport) and `confirmButton(btn: HTMLButtonElement, confirmLabel: string, onConfirm: () => void): void` (two-click confirm, resets after 3000 ms).
- Produces `node scripts/preview.cjs [port=5180]`: serves `static/*` at `/static/*`, and `/`, `/profile`, `/admin` as the static pages with `<script src="/preview-fixtures.js"></script>` inserted before the first `<script` tag. `preview-fixtures.js` replaces `window.fetch` and `window.EventSource` with fakes answering every API the pages call (`/api/me`, `/api/me/settings`, `/api/sessions/current`, `/api/systems`, `/api/tokens`, `/api/me/endpoint`, `/api/admin/*`) and emitting the 10 sample systems from the scan mockup as `card` events. Query `?members=14`, `?personal=1`, `?empty=1` switch fixture variants.

- [ ] **Step 1: Write the failing Go test** `TestStaticServesFonts`: `GET /static/barlow-semi-condensed-400.woff2` → 200, `Content-Type: font/woff2`, body starts with `wOF2`; `GET /static/nope.woff2` → 404.
- [ ] **Step 2: Run** `go test ./internal/web -run TestStaticServesFonts` → FAIL.
- [ ] **Step 3: Download fonts, add licence files, update `embed.go` and `static.go`.**
- [ ] **Step 4: Run** the test → PASS.
- [ ] **Step 5: Rewrite `styles.css`** with `@font-face` for each file (`font-display: swap`, fallback stacks as in the mockup), the tokens, and the shared classes. Keep the old page classes temporarily only if needed for the pages not yet migrated; Tasks 5–8 delete what they replace.
- [ ] **Step 6: Add `positionFloating` and `confirmButton` to `common.js`** with tests in `scripts/app.test.cjs`: `positionFloating` given a stub element (offsetWidth 260, offsetHeight 80) and anchor `{left: 10, top: 20, bottom: 40, width: 20}` in a 1000×800 window places it below (top 48) because there is no room above, and `left` is clamped to 8.
- [ ] **Step 7: Write `scripts/preview.cjs` and `scripts/preview-fixtures.js`** (both `// @ts-check` is not required: they are outside `static/`). Run `node scripts/preview.cjs` and open `http://localhost:5180/` → the page loads without console errors (the pages are still the old ones at this point).
- [ ] **Step 8: Run** `node --test scripts/*.test.cjs` and `npx --yes -p typescript@5.9.3 tsc -p tsconfig.json` → PASS.
- [ ] **Step 9: Commit** `feat(ui): self-hosted fonts, design tokens, shared components and a preview server`.

### Task 4: Raised tracking and other pure scan helpers

**Files:**
- Create: `static/scan-state.js` (pure, no DOM)
- Modify: `static/index.html` (load `scan-state.js` after `common.js`, before `app.js`)
- Test: `scripts/scan-state.test.cjs` (uses `loadApp()`)

**Interfaces (all exported as top-level functions):**
- `LEVEL_RANK = { low: 0, unknown: 1, caution: 2, high: 3 }`, `VERDICT_RANK = { quiet: 0, unknown: 1, caution: 2, danger: 3 }` (move from `app.js`).
- `sortSystems(cards: any[]): any[]` — verdict rank descending, then `scan.created_at` newest first, then `system_id` ascending. Does not mutate.
- `pickSelected(cards: any[], currentId: number|null): number|null` — `currentId` if still present, else the first of `sortSystems`, else `null`.
- `trackRaised(memory: Map<number, {scanAt: string, levels: Map<number,string>, raised: Map<number,string>}>, card: any): Map<number,string>` — returns character_id → previous level for rows whose level rank rose versus `memory`'s levels for `card.system_id`. Rules: rows first seen are never raised; raised entries persist while `card.scan.created_at` equals the remembered `scanAt`, and are dropped when a card with a different `scan.created_at` arrives (then the new comparison starts); updates `memory` in place.
- `moreBelowCount(rowBottoms: number[], viewBottom: number): number` — rows whose vertical middle is below `viewBottom` (callers pass `offsetTop + offsetHeight/2`).
- `zkillSystemURL(id: number): string` — `"https://zkillboard.com/system/" + id + "/"`; `""` for falsy id.
- `expiresIn(expiresAt: string, now: number): string` — `"29m"`, `"45s"`, `"expired"`.

- [ ] **Step 1: Write failing tests** in `scripts/scan-state.test.cjs`:
  - `sortSystems`: danger(older) before caution(newer) before unknown before quiet; equal verdict → newest first.
  - `pickSelected`: keeps 30002813 when present; falls back to worst when the current one is gone; `null` for `[]`.
  - `trackRaised`: first card → empty map; same scan re-scored with row 7 caution→high → `{7: "caution"}`; another re-score of the same scan with row 7 still high → still `{7: "caution"}`; low→unknown counts as raised; high→caution is not raised; a card with a new `scan.created_at` and row 7 high → empty map; memory survives being passed to a fresh call (simulates stream reopen).
  - `moreBelowCount([10, 30, 50, 70], 40)` → 2; `([], 40)` → 0.
  - `zkillSystemURL(30002813)` → `https://zkillboard.com/system/30002813/`; `zkillSystemURL(0)` → `""`.
  - `expiresIn` for +29m, +45s, −1s.
- [ ] **Step 2: Run** `node --test scripts/scan-state.test.cjs` → FAIL.
- [ ] **Step 3: Implement** `static/scan-state.js` and load it in `index.html`.
- [ ] **Step 4: Run** `node --test scripts/*.test.cjs` and `tsc` → PASS.
- [ ] **Step 5: Commit** `feat(ui): pure helpers for system order, selection and raised capsuleers`.

### Task 5: Scan render functions (tiles, detail, table, tooltips)

**Files:**
- Create: `static/scan-render.js` (pure HTML builders; loaded after `scan-state.js`)
- Modify: `static/app.js` only to rename its old `renderRow` to `renderCardRow` so the new `renderRow` can own the name (the old card wiring keeps working until Task 7 deletes it)
- Test: `scripts/app.test.cjs` (add the tests below; the old `renderCard` tests are deleted in Task 7 together with `renderCard`)

**Interfaces:**
- Consumes: Task 4 helpers; `escapeHtml`, `formatAge` from `common.js`.
- `renderTile(card, opts: {selected: boolean, meId?: string, now?: number}): string` — `<li><button class="tile v-{level}" data-system="{id}" aria-current="{selected}">` with name, security (class by band: `sec-hi` ≥ 0.65, `sec-mid` 0.45–0.65, `sec-low` 0.05–0.45, `sec-null` below 0.05, `sec-wh` when `space` is wormhole), space, badge, headline, `Driving …` (or "{n} capsuleers, all low threat" / "{n} capsuleers, {u} unknown" when unknowns exist), mix bar, `by {who} · {age}`, count.
- `renderSystemsEmpty(): string` — `No live systems yet. Paste local or scan from the desktop app.`
- `renderDetail(card, opts: {meId?: string, now?: number, showLow: boolean, raised: Map<number,string>, settings: any}): string` — header (name linked via `zkillSystemURL`, unknown system: plain "Unknown system"), banner, count strip, coverage note, unresolved note, table bar with the `#low-tg` switch, and the table inside `<div class="tbl-frame"><div class="tbl-wrap" id="tbl-wrap">…</div><button class="below" id="below" hidden tabindex="-1"></button></div>`. Rows sorted by level rank then score.
- `renderRow(row, raisedFrom: string|undefined, settings): string` — one line: name link (`row.zkill_url`), hunter/ganker tags, `▲ Raised`, corp `[ticker]`·alliance on one line (links from `corp_zkill_url`/`alliance_zkill_url`, `title` with the full text), kills, ganks, last kill, threat badge. Tooltips are `data-tip="{escaped tooltip HTML}" tabindex="0"` on the badge, each tag and the raised tag.
- `levelTip(row): string`, `tagTip(kind: "hunter"|"ganker", row, settings): string`, `raisedTip(row, from: string, systemName: string): string` — copy and structure from the scan mockup (`levelTip`, `tagTip`, `raisedTip`), using real fields: `score`, `reasons`, `hunting_kills` (hunter text: "{hunting_kills} hunting kills in your {window} window (you flag at {high_threat_kills})"), `ganks` vs `high_threat_ganks`.
- `renderEmptyDetail(): string` — nothing selected.

- [ ] **Step 1: Write failing tests** (in `app.test.cjs`, using the existing `card()`/`row()` builders):
  - `renderRow escapes names, corp and alliance` (`<script>` in each → `&lt;script&gt;`, no raw `<script`).
  - `renderRow links by ID in a new tab`: contains `href="https://zkillboard.com/character/1/"` and every `<a ` has `target="_blank" rel="noopener"`.
  - `renderRow puts hunter tag next to the name and the level badge alone in the last cell`.
  - `renderRow shows Raised with the previous level in its tooltip` (raisedFrom `"caution"` → `data-tip` contains `CAUTION` and `HIGH`).
  - `tagTip hunter uses hunting_kills and the user's threshold` (`hunting_kills: 5`, settings `{window: "90d", high_threat_kills: 3}` → contains `5 hunting kills`, `90d`, `3`).
  - `renderDetail links the system to zKillboard` and `renderDetail unknown system has no system link`.
  - `renderDetail with showLow false hides low rows and offers +N more`.
  - `renderDetail renders 300 rows on one line each` (no `<br`, 300 `<tr class="row-`).
  - `renderTile marks the selected tile and shows the verdict word`; `renderTile for unknown-only system says "unknown"`.
  - `every level badge carries its word` (HIGH/CAUTION/LOW/UNKNOWN).
- [ ] **Step 2: Run** `node --test scripts/app.test.cjs` → FAIL.
- [ ] **Step 3: Implement** `static/scan-render.js` (the page still runs the old wiring; Task 7 switches it).
- [ ] **Step 4: Run** all node tests and `tsc` → PASS.
- [ ] **Step 5: Commit** `feat(ui): render functions for system tiles, detail and capsuleer table`.

### Task 6: Scan page sidebar

**Files:**
- Modify: `static/index.html` (new page skeleton: `.app` grid with `<aside class="col side">`, `<section class="col tiles-col">`, `<main class="col detail" id="detail">`), `static/styles.css` (sidebar section), `static/app.js` (session, composer, scoring wiring), `static/common.js` (`readSettingsForm`/`fillSettingsForm` for radio groups)
- Test: `scripts/app.test.cjs`

**Interfaces:**
- Settings form ids/names (consumed by `readSettingsForm`/`fillSettingsForm`, same JSON as today): radios `name="window"` values `7d|30d|90d|1y`; radios `name="space"` values `all|highsec|lowsec|nullsec|wormhole` (labels All/HS/LS/NS/WH); checkboxes `#structures #deployables #padding` (labels Structures, Deployables, "Shuttles & rookie ships"); numbers `#kills #ganks` (no spinner arrows); checkbox `#sound`. Tooltip texts verbatim from the scan mockup (`tip-w`, `tip-s`, `tip-c`, `tip-h`, `tip-g`).
- `renderSessionBlock(cur: any, meId: string): string` — pure. Personal: "Just you" + **Share as channel** (`#share`). Channel: name, "You own this channel · N members" or "Owner: {name} · N members", member chips (owner only, `<ul class="members" id="members">`), **Invite to channel** (`#invite`, toggles `#invite-panel` with `#share-url` readonly = `cur.share_url` and `#copy-share`), `#leave`, `#end` (owner only).
- Member overflow (DOM, in `app.js`): `layoutMembers(ul: HTMLElement, open: boolean): void` — max three rows; else hide chips past row three and append `+N more` (`data-mem="more"`), shrinking until it stays on row three; open → `.expanded` (three-row height, scrolls) with a `Show less` chip. Re-run on resize.
- Desktop indicator: `desktopState(tokens: any[], now: number): "on"|"off"` — pure; `"on"` when any `last_used_at` is within 10 minutes. Polled every 60 s via `GET /api/tokens`; "off" shows a grey "No desktop app" linking `/profile`.

- [ ] **Step 1: Write failing tests:** `renderSessionBlock` for personal (has `#share`, no `#invite`), owner (has `#invite`, `#end`, member names, share_url in `#share-url` value), member (has `#invite`, no `#end`, no member names, "Owner: Alice"); escaping of owner/member names; `desktopState` (used 9 m ago → on, 11 m ago → off, never → off); `readSettingsForm`/`fillSettingsForm` round-trip with a stub DOM of radio groups.
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement** markup, CSS (sidebar never scrolls at normal height: `.side { overflow-x: hidden; overflow-y: auto }`, composer `flex: 1 1 auto` and textarea grows, nothing below its content size), tooltips via `positionFloating`, End via `confirmButton`, member overflow, desktop indicator, Ctrl+Enter, system autocomplete (unchanged API).
- [ ] **Step 4: Run** node tests and `tsc` → PASS. Run `node scripts/preview.cjs`; screenshot with headless Edge (`msedge --headless=new --disable-gpu --hide-scrollbars --window-size=W,H --screenshot=out.png http://localhost:5180/<query>`) at 1920×1080, 1078×1100 and 1078×900, plus `?members=14` and `?personal=1`; check: sidebar does not scroll at 1080 tall, no text outside boxes, Hunter/Ganker lines on one line with their "?", tooltips not clipped.
- [ ] **Step 5: Commit** `feat(ui): new scan sidebar with session, invite, paste box and scoring`.

### Task 7: Scan page systems column and detail area

**Files:**
- Modify: `static/app.js` (systems list, selection, collapse, horizontal scroller, detail, table behaviors, shared tooltip, stream wiring; delete `renderCard`, `renderCardRow`, `compareRows`, `zkillLink`, `sortCards`, `renderCards` and their tests; keep `tabTitle`, `shouldAlert`, `sessionLabel`), `static/styles.css` (systems + detail sections), `static/index.html` if needed
- Test: `scripts/app.test.cjs` (wiring-level tests only where a pure seam exists)

**Interfaces:**
- Consumes: Tasks 4–5 functions; Task 2 fields `scan.expires_at`, `hunting_kills`.
- State additions in `app.js`: `state.selected: number|null`, `state.showLow: boolean` (default true), `state.raisedMemory` (Task 4 `Map`, never cleared on stream reopen), `state.collapsed` (from `localStorage["tilesCollapsed"]`, wrapped in try/catch).
- Behaviors (from the spec, verified by screenshots): tile click selects; collapse button toggles `.app.tiles-collapsed` (wide: 78 px column of name + badge; ≤ 1180: chip row); ≤ 1180 the list is one horizontal row (`flex-direction: row; flex-wrap: nowrap; overflow-x: auto`), mouse wheel scrolls it sideways while it can move, edge fades via `.more-left/.more-right` only when that side has more, clicking a partly hidden tile scrolls it into view; detail table fills the remaining height (`.tbl-frame` flex 1, min-height 260 px) with sticky header; `#below` shows "▾ N more below" from `moreBelowCount`, click scrolls 80 % of the view; one shared `#ftip` tooltip for `[data-tip]` on mouseover/focusin (hidden on scroll, Escape, mouseout); "expires in" ticks with ages; selection kept across card updates via `pickSelected`; `card_expired` re-picks.
- Keep: SSE reconnect, settle window, `shouldAlert` + beep on `Event.raised`, `tabTitle`, settings save → reopen stream.

- [ ] **Step 1: Write failing tests:** `selection follows pickSelected after an expiry` and `raised memory survives a stream reopen` by driving `onCardEvent`/`onExpiredEvent` (exported top-level functions) in the vm with a stub `renderAll` (`state` is a top-level `const` reachable from the context).
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** node tests and `tsc` → PASS. Screenshots via the preview server at 1920×1080, 1500×900, 1078×1100 (expanded and collapsed), 400×900, and `?empty=1`; check every anti-goal in the spec (no page-level horizontal scroll, no clipped tooltip, "more below" visible, chips in one row).
- [ ] **Step 5: Commit** `feat(ui): live systems column and system detail with the capsuleer table`.

### Task 8: Profile page

**Files:**
- Modify: `static/profile.html`, `static/profile.js`, `static/styles.css` (profile section)
- Test: `scripts/profile.test.cjs` if present, else add tests to `scripts/admin.test.cjs`'s pattern in a new `scripts/profile.test.cjs`

**Interfaces:**
- Shared top bar (`.topbar`, tabs Scan · Profile · Admin with `aria-current="page"`, Admin hidden without `can_manage_users`, user, Sign out form posting `/auth/logout`). Same markup in Task 9.
- `renderTokenRows(tokens, now)` keeps its name; Revoke uses `confirmButton`.
- Settings section removed; `saveProfileSettings` and its wiring deleted; replaced by the "Scoring settings now live in the scan screen sidebar" note with a link to `/`.

- [ ] **Step 1: Write failing tests:** `renderTokenRows` escapes names and shows "never" for unused tokens; the profile page has no `#window` element (settings removed); no inline handlers.
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement** per the profile mockup (two columns ≥ 900 px).
- [ ] **Step 4: Run** tests and `tsc` → PASS; screenshot `/profile` at 1920 and 400 px.
- [ ] **Step 5: Commit** `feat(ui): restyle the profile page`.

### Task 9: Admin page

**Files:**
- Modify: `static/admin.html`, `static/admin.js`, `static/styles.css` (admin section)
- Test: `scripts/admin.test.cjs`

**Interfaces:**
- `renderHealth(h)` → summary bar + alert lines + five tiles (Live feed, Backfill, Coverage gaps, Label match, Enrichment queue), each `htile v-{quiet|caution|danger}` with a status chip; warning rules unchanged from today's `renderHealth` (e.g. `LAG_WARN_SECONDS`).
- `renderUsers`, `renderChannels` keep names and data; switches replace checkboxes (still `input[type=checkbox]` for the existing toggle handler); Remove, token revoke and End use `confirmButton` (the tests' `window.confirm` stub is no longer needed).

- [ ] **Step 1: Update tests:** existing `renderHealth`/`renderUsers`/`renderChannels` tests adjusted for new markup; add `renderHealth shows one alert line per problem and the worst state in the summary` (a gap + healthy feed → summary "1 warning").
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement** per the admin mockup.
- [ ] **Step 4: Run** tests and `tsc` → PASS; screenshot `/admin` at 1920, 1078 and 400 px.
- [ ] **Step 5: Commit** `feat(ui): restyle the admin page`.

### Task 10: Clean-up and full verification

**Files:**
- Modify: `static/styles.css` (delete every rule no page uses), `README.md` (one line on `node scripts/preview.cjs`)

- [ ] **Step 1:** `grep` each class in `styles.css` against `static/*.html` and `static/*.js`; delete unused rules.
- [ ] **Step 2: Run** `go test ./...` (with `ETS_TEST_DATABASE_URL`), `node --test scripts/*.test.cjs`, `tsc` → all PASS.
- [ ] **Step 3:** Final screenshot pass of `/`, `/profile`, `/admin` at 1920×1080, 1280×800, 1078×1100, 400×900; compare against the mockups; fix differences.
- [ ] **Step 4: Commit** `chore(ui): remove unused styles, document the preview server`.
