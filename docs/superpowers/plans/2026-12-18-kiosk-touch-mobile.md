# Kiosk Mode, Touch and Mobile Layout Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A `?kiosk` full-screen mode for Scan, Map and Kills, tap access to everything hover shows, and phone and tablet layouts.

**Architecture:** Everything lives on the existing pages. A `kiosk` class on `<html>` is set before first paint by an inline head script. Shared behaviour goes in `static/common.js`: kiosk chrome, wake lock, the signed-out/no-access overlay, tap tooltips and the phone tab bar. Layout is CSS media queries in `static/styles.css`, scoped to `html.kiosk`, `max-width: 760px`, `(hover: none)` or `(pointer: coarse)`. One small Go change keeps `?kiosk` through sign-in.

**Tech Stack:** Plain JS with JSDoc `// @ts-check` (no build step), CSS, Go `net/http`; tests are `node --test scripts/*.test.cjs` (vm-loaded scripts, see `scripts/app-source.cjs`) and `go test ./internal/web/`.

**Spec:** `docs/superpowers/specs/2026-12-18-kiosk-touch-mobile-design.md`

## Global Constraints

- The desktop layout must not change: every new rule is under `html.kiosk`, `@media (max-width: 760px)`, `@media (hover: none)` or `@media (pointer: coarse)`.
- Every `static/*.js` file starts with `// @ts-check`. Run `npx tsc -p tsconfig.json --noEmit` if tsc is available; otherwise the node tests are the gate.
- Never use a class or id starting with `ad-` / `ads-` (ad blockers hide those, and `scripts/static.test.cjs` checks for it).
- Copy says "capsuleer", never "pilot". zKill links go by ID and open in a new tab.
- Touch targets are at least 44×44 px under `(pointer: coarse)`. Input text is at least 16px on touch.
- Kiosk pages: `/`, `/map`, `/kills` only. Profile and Admin get touch and phone fixes, no kiosk.
- No service worker, manifest or offline mode.

## Review Focus

1. **A session that expires on a kiosk iPad:** the screen must show the "Signed out" overlay and must never keep showing stale data. Pinned in Task 1 (`api()` 401 in kiosk mode calls the overlay and does not navigate).
2. **`?kiosk=0`, or `?kiosk` mixed with other params (`/map?kiosk&x=1`):** `kiosk=0` means off; other params survive entering and leaving kiosk mode. Pinned in Task 1 (`kioskFromSearch` / `kioskURL` tests).
3. **A tap on a badge that is both a tooltip and an action** (a scan threat badge opens the breakdown): the tap does the action and shows no tooltip. Pinned in Task 4 (`tipOnTap` tests).
4. **A forged return cookie carrying a query** (`/?kiosk&next=//evil`): only the exact `?kiosk` suffix is accepted after sign-in. Pinned in Task 2 (Go `safeReturnPath` cases).
5. **Wake lock refused or released when the tab is hidden:** request it again on `visibilitychange`; show the hint once and never again after it's dismissed. Pinned in Task 1 (`requestWakeLock` test with a fake `navigator.wakeLock`).

---

### Task 1: Kiosk core (common.js + head flag)

**Files:**
- Modify: `static/common.js`, `static/index.html`, `static/map.html`, `static/kills.html`, `static/app.js` (stream 403), `static/kills.js` (stream 403), `static/map.js` (stream 403)
- Test: `scripts/kiosk.test.cjs` (new), `scripts/static.test.cjs`

**Interfaces:**
- Produces (globals in `common.js`):
  - `KIOSK_HEAD_SCRIPT: string`, the exact inline snippet (below), so the test can assert each page carries it verbatim.
  - `kioskFromSearch(search: string): boolean`, true when the `kiosk` param is present and not `"0"`.
  - `kioskURL(pathname: string, search: string, hash: string, on: boolean): string` returns `pathname + search + hash` with the `kiosk` param added (as bare `kiosk`, with no `=`) or removed, and other params kept in order.
  - `isKiosk(): boolean`, which reads `document.documentElement.classList.contains("kiosk")` (false when there's no document).
  - `accessLost(status: 401 | 403): void`. In kiosk mode it calls `kioskOverlay`. Otherwise 401 sends the browser to `/auth/login` and 403 to `/access-needed` (today's behaviour).
  - `kioskOverlay(kind: "signed-out" | "no-access"): void` adds one `#kiosk-overlay` (idempotent) covering the page. Signed-out copy: "Signed out" / "Tap to sign in" / small "If sign-in opens Safari, come back here afterwards." A tap runs `location.reload()` (the page guard sends you to login and remembers the kiosk URL; see Task 2). No-access copy: "Access removed" with a link to `/access-needed`.
  - `requestWakeLock(nav: any, onFail: () => void): Promise<void>` calls `nav.wakeLock.request("screen")`, and calls `onFail` if `nav.wakeLock` is missing or the request rejects.
  - `KIOSK_HINT_KEY = "ets-kiosk-hint-dismissed"`.
  - `wireKioskButton(btn: HTMLElement): void`: on click it tries `document.documentElement.requestFullscreen?.()` (errors ignored), then `location.href = kioskURL(..., true)`.
  - `initKiosk(): void` runs at load when `isKiosk()`. It adds the `#kiosk-exit` button (text "Exit kiosk"; it removes the param, then calls `document.exitFullscreen?.()` if fullscreen is on), requests the wake lock now and again on every `visibilitychange` to visible, and on failure shows `#kiosk-hint` ("This screen may sleep. Set Auto-Lock to Never in Settings." plus a × that writes `KIOSK_HINT_KEY` to localStorage) unless the key is already set.

Head snippet (exact; first thing after `<meta charset>` in the three pages):

```html
<script>(function(){var k=new URLSearchParams(location.search).get("kiosk");if(k!==null&&k!=="0")document.documentElement.classList.add("kiosk")})()</script>
```

- [ ] **Step 1: Write failing tests** in `scripts/kiosk.test.cjs`, loading `common.js` with `loadPage(["common.js"])` from `scripts/app-source.cjs`:
  - `kioskFromSearch`: `""`→false, `"?kiosk"`→true, `"?kiosk="`→true, `"?kiosk=1"`→true, `"?kiosk=0"`→false, `"?a=1&kiosk"`→true.
  - `kioskURL("/map", "?x=1", "#s", true)` → `"/map?x=1&kiosk#s"`; `kioskURL("/map", "?kiosk&x=1", "", false)` → `"/map?x=1"`; `kioskURL("/", "", "", false)` → `"/"`; `kioskURL("/", "?kiosk=0", "", true)` → `"/?kiosk"`.
  - `accessLost(401)` with `isKiosk` false sets `window.location.href` to `"/auth/login"`; `accessLost(403)` → `"/access-needed"`. With a stub `document.documentElement.classList.contains = () => true` and a recording `kioskOverlay` override, `accessLost(401)` calls it with `"signed-out"` and leaves `href` unset.
  - `api()` with a stubbed `fetch` returning 401 in kiosk mode calls `kioskOverlay("signed-out")`, does not set `href`, and still rejects.
  - `requestWakeLock({}, fail)` calls `fail`; `requestWakeLock({wakeLock:{request:()=>Promise.reject(new Error("x"))}}, fail)` calls `fail`; with a request that resolves, `fail` is not called.
  - In `scripts/static.test.cjs`: `index.html`, `map.html` and `kills.html` each contain `KIOSK_HEAD_SCRIPT` verbatim (read the constant from a vm-loaded `common.js`); `profile.html` and `admin.html` don't.
- [ ] **Step 2: Run** `node --test scripts/kiosk.test.cjs scripts/static.test.cjs`. Expected: FAIL (`kioskFromSearch is not defined`, missing snippet).
- [ ] **Step 3: Implement** the interfaces above in `common.js`, using `URLSearchParams` for `kioskFromSearch`/`kioskURL`. Change `api()`'s 401 branch to `accessLost(401)`. Add the head snippet to the three pages. In `app.js:1543`, `kills.js:775` and `map.js:1724`, replace `window.location.href = "/access-needed"` with `accessLost(403)`. Call `initKiosk()` from the existing `if (typeof document !== "undefined" && document.addEventListener)` block, guarded by `isKiosk()`. `loadApp` stubs have no `documentElement`, so `isKiosk` must handle that.
- [ ] **Step 4: Run** `node --test scripts/*.test.cjs`. Expected: all PASS.
- [ ] **Step 5: Commit** `feat(kiosk): ?kiosk flag, exit button, wake lock, signed-out overlay`.

### Task 2: Sign-in returns to the kiosk page

**Files:**
- Modify: `internal/web/auth.go` (`safeReturnPath`), `internal/web/access.go:56-57`
- Test: `internal/web/auth_test.go` (table test), `internal/web/handlers_scan_test.go` (`TestLoginReturnOnlyToOwnPages`)

**Interfaces:**
- Produces: `returnPath(u *url.URL) string` in `auth.go` returns `u.Path`, plus `"?kiosk"` when `u.Query().Has("kiosk") && u.Query().Get("kiosk") != "0"`.
- `safeReturnPath(p string) bool` now accepts `/kills`, and also accepts `"/?kiosk"`, `"/map?kiosk"` and `"/kills?kiosk"`, and nothing else with a `?`.

- [ ] **Step 1: Write failing tests.**
  - `TestSafeReturnPath` table: true for `/kills`, `/?kiosk`, `/map?kiosk`, `/kills?kiosk`; false for `/profile?kiosk`, `/?kiosk&x=1`, `/?kiosk=1`, `/map?next=//evil`, `//evil.example/x`.
  - `TestReturnPath`: `/map?kiosk` → `/map?kiosk`; `/map?kiosk=0` → `/map`; `/kills?kiosk=1&x=2` → `/kills?kiosk`; `/` → `/`.
  - Extend `TestLoginReturnOnlyToOwnPages`: add `/kills` and `/map?kiosk` to the paths, and expect `Location` to equal the path.
- [ ] **Step 2: Run** `go test ./internal/web/ -run 'SafeReturnPath|ReturnPath|LoginReturn'`. Expected: FAIL.
- [ ] **Step 3: Implement.** Add `returnPath`. In `access.go`, store `returnPath(r.URL)` when `safeReturnPath(returnPath(r.URL))`. Extend `safeReturnPath`: strip an exact `"?kiosk"` suffix only when the remainder is `/`, `/map` or `/kills`. `/kills` is only routed when the kill feed is wired, and an unrouted return just 404s, which is acceptable.
- [ ] **Step 4: Run** `go test ./internal/web/`. Expected: PASS (integration tests skip without `ETS_TEST_DATABASE_URL`; run `task test` if the dev DB is up).
- [ ] **Step 5: Commit** `feat(auth): keep ?kiosk through sign-in, allow /kills return`.

### Task 3: Kiosk look, Kiosk buttons, Home Screen

**Files:**
- Modify: `static/styles.css`, `static/index.html`, `static/map.html`, `static/kills.html`, `static/app.js`, `static/map.js`, `static/kills.js`, `internal/web/static.go`, `scripts/preview.cjs`
- Create: `static/apple-touch-icon.png` (180×180), `scripts/make-touch-icon.cjs`
- Test: `scripts/static.test.cjs`, `internal/web/static_test.go` (or the existing static test file)

**Interfaces:**
- Consumes: `wireKioskButton`, `isKiosk` (Task 1).
- Produces: a `<button type="button" class="kiosk-btn" id="kiosk-btn">Kiosk</button>` on each kiosk page: in the Scan sidebar `.brand` (after `.nav`), at the end of `.map-bar#map-settings`, and in the Kills `.page-h`. Each page's start code calls `wireKioskButton(byId("kiosk-btn"))`.

- [ ] **Step 1: Write failing tests.**
  - `static.test.cjs`: each of index/map/kills has `id="kiosk-btn"`. Every signed-in page (index, map, kills, profile, admin) has `<meta name="apple-mobile-web-app-capable" content="yes">`, `<meta name="mobile-web-app-capable" content="yes">`, `<meta name="apple-mobile-web-app-status-bar-style" content="black-translucent">` and `<link rel="apple-touch-icon" href="/static/apple-touch-icon.png">`. `static/apple-touch-icon.png` exists and starts with the PNG signature.
  - Go: `GET /static/apple-touch-icon.png` returns 200 with `Content-Type: image/png`.
- [ ] **Step 2: Run** `node --test scripts/static.test.cjs` and `go test ./internal/web/ -run Static`. Expected: FAIL.
- [ ] **Step 3: Implement.**
  - `scripts/make-touch-icon.cjs` is a dependency-free Node script (`zlib` + a hand-written PNG encoder). It draws the favicon's radar (two rings and crosshair, accent `#52c4e2` on `#0b1014`, matching `--accent` / `--bg` in styles.css) at 180×180 and writes `static/apple-touch-icon.png`. Run it once and commit the PNG.
  - Add `".png": "image/png"` to `staticTypes` and to `types` in `preview.cjs`. Add `"/map": "map.html"` to `pages` in `preview.cjs`, and add `/map` to its startup message. The fixtures have no map data, so the canvas stays empty in preview; only the bar and chrome can be checked there.
  - Add the meta/link tags to the five pages.
  - CSS under `html.kiosk`: hide `.topbar`, `.user-foot`, `#admin-link`, `.brand .nav`, `#settings`, `#kiosk-btn` and `.tile-remove`; raise the base font by a scale variable (≈1.15×). Show `#kiosk-exit` fixed top-right at `max(10px, env(safe-area-inset-top))`, about 60% opacity and 100% on focus or hover. `#kiosk-hint` is a bottom toast-style bar. `#kiosk-overlay` is a fixed, full-screen, centred panel with `z-index` above `.kb-back`. Make sure `.live` indicators stay visible on all three pages. The map page in kiosk mode fills the full height without the top bar.
  - Scan composer in kiosk mode: the `#scan-form` `.block-b` starts collapsed and the block header is a toggle button ("Scan local") with `aria-expanded`. Expanding it shows the paste box. A successful scan collapses it again. Wire this in `app.js` only when `isKiosk()`.
  - Map in kiosk mode starts in the Live view (ignore a stored History preference when `isKiosk()`).
- [ ] **Step 4: Run** `node --test scripts/*.test.cjs` and `go test ./internal/web/`. Expected: PASS. Then run `node scripts/preview.cjs` and take screenshots of `/?kiosk`, `/map?kiosk` and `/kills?kiosk` at 1024×768 and 820×1180. Check: no top bar, the Exit button is visible, the Live indicator is visible, and nothing overlaps.
- [ ] **Step 5: Commit** `feat(kiosk): kiosk layout, Kiosk buttons, Home Screen icon`.

### Task 4: Touch: tap tooltips, hover-only controls, target sizes, map

**Files:**
- Modify: `static/common.js`, `static/app.js` (`wireRichTips`), `static/kills.js` (`kfWireHoursTip`), `static/map.js` (`CLICK_PX`, zoom buttons), `static/map.html`, `static/styles.css`
- Test: `scripts/kiosk.test.cjs` (touch section), `scripts/map.test.cjs`

**Interfaces:**
- Produces (in `common.js`):
  - `TAP_ACTIONS = "a[href], button:not(.tip-btn), input, select, textarea, label, summary, [role=button], [data-breakdown]"`.
  - `tipOnTap(el: Element): boolean` is true when `el` (the `[data-tip]`, `[title]` or `.tip-btn` element) is not itself an action, and has no action ancestor, judged by `el.closest(TAP_ACTIONS)`. A `.tip-btn` is always true.
  - `wireTapTitles(): void` runs only when `matchMedia("(hover: none)").matches`. A `click` on a non-action `[title]` element shows its title text in one shared `#ttip` popover (placed with `positionFloating`). It moves the title into `data-title` while the popover is shown, so iOS doesn't also show it. A tap elsewhere, a scroll or Escape hides it. Called from common.js's load block on every page.
- `map.js`: `clickRadius(coarse: boolean): number` returns `CLICK_PX` (8) for a mouse and 20 for a coarse pointer. `wireMapCanvas` uses `clickRadius(e.pointerType !== "mouse")` at its `nearestSystem` click call.

- [ ] **Step 1: Write failing tests.**
  - `tipOnTap`, using fake elements with `matches`/`closest` (`closest(sel)` returns non-null when the test marks the element as inside an action):
    - a plain `<span data-tip>` → true
    - a `<button class="lvl" data-breakdown>` → false
    - a `<span title>` inside an `<a>` → false
    - a `.tip-btn` → true
  - `clickRadius(false) === 8`, `clickRadius(true) === 20`.
- [ ] **Step 2: Run** `node --test scripts/kiosk.test.cjs scripts/map.test.cjs`. Expected: FAIL.
- [ ] **Step 3: Implement.**
  - Add `tipOnTap`, `TAP_ACTIONS` and `wireTapTitles` to `common.js`.
  - In `app.js`'s `wireRichTips`, add a `click` listener: when `tipOnTap(el)`, toggle `showTip(el)`/`hideTip()`; a click outside any tip calls `hideTip()`. CSS `.tip-pop` (the "?" help) needs a JS toggle class `.tip.open` on tap, because iOS doesn't focus buttons on tap. Add `.tip.open .tip-pop { visibility: visible; opacity: 1; }` and toggle it from the same click handler in `common.js`.
  - In `kills.js`, switch `kfWireHoursTip` from `mousemove`/`mouseleave` to `pointermove`/`pointerleave`, and add `pointerdown`, so a tap on an hour bar shows its tip.
  - In `map.html` and `map.js`, add `+`/`−` buttons (`#map-zoom-in`, `#map-zoom-out`, with `aria-label` "Zoom in"/"Zoom out") at the canvas's bottom-left. They call `zoomMap(width/2, height/2, 1.4)` or `1/1.4`. Visible only under `(hover: none)`.
  - CSS `@media (hover: none)`: make visible every reveal that's hover-only today. Use the list from `grep -n ":hover" static/styles.css`: anything whose opacity or visibility depends on `:hover` gets an always-visible rule. `.tile-remove` and `.row-menu` already have one.
  - CSS `@media (pointer: coarse)`: `.btn`, `.seg label`, `.chip`, `.tip-btn`, `.tabs a`, `.col-toggle`, `.map-panel-x`, `.kb-x`, `.da-x` and `.linkbtn` get at least 44px (`min-height`/`min-width`, or a `::after` hit area where the visual size must stay). `input, select, textarea { font-size: max(16px, 1em); }`.
- [ ] **Step 4: Run** `node --test scripts/*.test.cjs`. Expected: PASS. Then in the preview, emulate touch (Chromium device mode, iPad) and confirm:
  - a tap on a kill tag shows its description
  - a tap on a scan threat badge opens the breakdown with no tooltip first
  - a tap on "?" shows its help
  - the map zoom buttons work.
- [ ] **Step 5: Commit** `feat(touch): tap tooltips, visible controls, 44px targets, map zoom buttons`.

### Task 5: Phone tab bar

**Files:**
- Modify: `static/common.js`, `static/styles.css`, and the start code that sets `#admin-link` (`app.js:1774`, `kills.js:838`, `map.js:2258`, `profile.js:256`, plus admin.js)
- Test: `scripts/kiosk.test.cjs` (tab bar section)

**Interfaces:**
- Produces:
  - `TAB_ITEMS = [{href:"/",label:"Scan",page:"main"},{href:"/map",label:"Map",page:"map"},{href:"/kills",label:"Kills",page:"kills"},{href:"/profile",label:"Profile",page:"profile"},{href:"/admin",label:"Admin",page:"admin",admin:true}]`
  - `tabBarHtml(page: string, isAdmin: boolean): string` returns `<nav class="tabbar" aria-label="Main">…</nav>`, with `aria-current="page"` on the current page and Admin only when `isAdmin`. Each link is an icon-free label link.
  - `mountTabBar(isAdmin: boolean): void` inserts or replaces `.tabbar` at the end of `<body>`, using `document.body.dataset.page`. Each page calls it wherever it sets `#admin-link` today, with the same boolean.
- [ ] **Step 1: Write failing tests.** `tabBarHtml("map", false)` contains 4 links, the Map link has `aria-current="page"`, and there's no `/admin`. `tabBarHtml("main", true)` contains 5 links and marks Scan current. The output contains no `ad-` classes.
- [ ] **Step 2: Run** `node --test scripts/kiosk.test.cjs`. Expected: FAIL.
- [ ] **Step 3: Implement.** CSS: `.tabbar` is `display: none` by default. Under `@media (max-width: 760px)` it is a fixed bottom bar with equal-width links, at least 48px tall, `padding-bottom: env(safe-area-inset-bottom)`. `body` gets padding-bottom equal to the bar height, and `.topbar .tabs` and `.brand .nav` are hidden. Hide it under `html.kiosk`. Lift `.toast`, `.corner` and `.map-panel` (in the existing 760px map rule) above the bar with `bottom: calc(var(--tabbar-h) + 8px)`. Keep a `.topbar .who` avatar but hide `.uname` at phone width.
- [ ] **Step 4: Run** `node --test scripts/*.test.cjs`. Expected: PASS. Screenshot `/`, `/map`, `/kills`, `/profile` and `/admin` at 390×844 in the preview: the bar shows at the bottom, the current tab is highlighted, and nothing is hidden behind it.
- [ ] **Step 5: Commit** `feat(mobile): bottom tab bar on phones`.

### Task 6: Phone page layouts

**Files:**
- Modify: `static/styles.css`, `static/index.html` (Scoring heading becomes a toggle), `static/app.js` (Scoring toggle), `static/kills.js` / `static/profile.js` (only if a cell needs a `data-label`)
- Test: `scripts/static.test.cjs` (markup checks), plus a screenshot pass

**Interfaces:**
- Produces: `#settings .block-h` holds a `<button type="button" class="set-fold" id="set-fold" aria-expanded="true" aria-controls="settings-body">`, and `.block-b` gets `id="settings-body"`. At phone width, `app.js` starts it collapsed (`aria-expanded="false"`, `hidden` on the body). At larger widths it is always open and the button is hidden by CSS.
- Table cells in `.kf-table` and `.pf-table` carry `data-label="<column header>"` so the CSS can show labels in card mode.

- [ ] **Step 1: Write failing tests** in `static.test.cjs`: `index.html` has `id="set-fold"` and `id="settings-body"`. Every `<td>` that `kills.js`'s row builder and `profile.html`/`profile.js`'s token table produce has a `data-label`. Check the builder source for `data-label=` on each `<td` in those functions, or render a row through the vm and inspect it.
- [ ] **Step 2: Run** `node --test scripts/static.test.cjs`. Expected: FAIL.
- [ ] **Step 3: Implement.**
  - Scan at ≤760px: order the composer first, then `.tiles-col` as a horizontal strip (`.tiles { display: flex; overflow-x: auto; scroll-snap-type: x mandatory; }` with tiles at `flex: 0 0 min(260px, 80vw); scroll-snap-align: start`), then `#detail`, then the folded settings. Hide `.tiles-foot` and the collapse toggle at that width.
  - Kills and Profile tables at ≤760px: `thead` is visually hidden, and `tr` becomes a block card with a border. `td` is `display: flex; justify-content: space-between`, and `td::before { content: attr(data-label); color: var(--muted); }`.
  - Admin at ≤760px: `.adm-table` wrapper `overflow-x: auto`.
  - Check tablet portrait (820×1180) on Scan. The existing 1180px two-column layout must fit; adjust only inside `@media (min-width: 761px) and (max-width: 1180px)`.
- [ ] **Step 4: Run** `node --test scripts/*.test.cjs`. Expected: PASS. Screenshot `/`, `/kills` and `/profile` at 390×844 and 820×1180, plus `/` at 1440×900 and 1920×1080. Compare the desktop shots with baseline shots of the same URLs taken from a separate `git worktree` of `master`: they must match.
- [ ] **Step 5: Commit** `feat(mobile): phone layouts for scan, kills and profile`.

### Task 7: Docs

**Files:**
- Modify: `README.md`

- [ ] **Step 1:** Add a short "Kiosk mode and mobile" section to README:
  - `?kiosk` on `/`, `/map` and `/kills`
  - Add to Home Screen from a kiosk page
  - wake lock needs HTTPS
  - the iOS sign-in caveat
- [ ] **Step 2: Run** `node --test scripts/*.test.cjs` and `go test ./...`. Expected: PASS.
- [ ] **Step 3: Commit** `docs: kiosk mode and mobile`.
