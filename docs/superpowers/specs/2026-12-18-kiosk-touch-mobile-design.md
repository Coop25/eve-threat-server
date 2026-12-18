# Kiosk mode, touch and mobile/tablet layout

Date: 2026-12-18. Status: approved in conversation.

## Intent

Capsuleers want an iPad (or any tablet) propped beside their monitor showing one
tab of the site full-screen and live (most likely the Map or the Kills feed)
without needing to touch it much. They also want the whole site to be usable
with a finger, and to check things from a phone away from the PC.

## Goals

1. **Kiosk mode** for the Scan, Map and Kills tabs: a full-screen view of one tab,
   with no account chrome. It stays live and keeps the screen awake.
2. **Touch support everywhere**: anything reachable by hover is reachable by tap,
   and controls are big enough to hit with a finger.
3. **Phone and tablet layouts**: built for those screens, rather than the desktop
   columns stacked.

## Non-goals

- No native app, no service worker or offline mode, no push notifications.
- No rotating or swiping between tabs in kiosk mode. One tab stays put. (This can
  be added later; the user agreed to one tab.)
- No changes to scoring, data or APIs.
- Admin and Profile get touch fixes and the phone layout, but no kiosk mode.

## Anti-goals (failure even if it "works")

- The desktop layout changes or gets worse. Every change is scoped to kiosk mode,
  a narrow width, or `(hover: none)` / `(pointer: coarse)`.
- A kiosk screen that quietly stops updating (it falls asleep, the live stream
  drops without showing it, or a sign-in expires with no sign).
- Taps that do something by accident. For example, the first tap on a threat
  badge opens the breakdown when the user only meant to read its tooltip.

## Constraints

- Plain JS and CSS in `static/`, no build step and no framework. Code is typed with
  JSDoc and checked by `tsconfig.json`. Tests are Node `scripts/*.test.cjs`.
- `/static/{name}` serves only `.js`, `.css`, `.woff2` and `.svg`
  (`internal/web/static.go`). Anything new, such as an icon PNG or a manifest,
  needs its type added there.
- Wording rules: say "capsuleer", never "pilot". zKill links go by ID and open in
  a new tab.
- `scripts/preview.cjs` serves the pages with fixtures and is the way to look at
  layouts. It has no route for `/map` yet; add one.

## Approaches considered

1. **Mode and layout in CSS and JS on the existing pages** (picked). A `kiosk`
   class on `<html>`, plus media queries for width, hover and pointer. Shared JS
   in `common.js` covers kiosk, wake lock and tap-to-show tooltips. One codebase,
   so every new feature works in every mode.
2. **Separate kiosk/mobile pages** (`/m/...`). Simpler CSS per page, but it
   duplicates every renderer, and the two drift apart. Rejected.
3. **A dedicated "dashboard" page that combines tabs** for the iPad. That's the
   "screen of its own" option, which the user turned down in favour of one tab.

## Design

### Kiosk mode

- **Turning it on:** add `?kiosk` (any value, or none) to `/`, `/map` or `/kills`.
  Each of those pages also gets a "Kiosk" button: in the Scan sidebar header, the
  Map bar and the Kills page header. The button reloads the page with `?kiosk`
  added, and asks for fullscreen first where the browser allows it.
- **Detecting it:** a tiny inline script in each page's `<head>` sets
  `document.documentElement.classList.add("kiosk")` before first paint, so the
  chrome never flashes. `common.js` exposes `isKiosk()`.
- **What it hides:** the top bar (`.topbar`), sign-out and the admin link. On Scan the whole
  sidebar goes (channel controls, paste box, scoring): the kiosk is a display for the channel,
  whose members scan from their own PCs, so live systems and the detail take the screen.
  (Changed by the user on 2026-12-18; this replaces the earlier "Scan local" fold-out.)
- **What it enlarges:** base font size and touch targets go up, through CSS
  variables under `html.kiosk`. Tiles, kill cards and map labels get bigger.
- **Leaving it:** a small, semi-transparent "Exit kiosk" button in the
  top-right corner, clear of the safe area. It removes `?kiosk` and exits
  fullscreen.
- **Keeping it awake:** call `navigator.wakeLock.request("screen")` while the page
  is visible, and request it again on `visibilitychange`. Where the API is
  missing, do nothing quietly.
- **Staying honest:** the existing `.live` / `.live.bad` indicator must be
  visible in kiosk mode on all three tabs. If a request gets a 401 (session
  expired), kiosk mode shows a full-screen "Signed out: tap to sign in"
  overlay, never a silently stale screen.
- **Home Screen:** add `apple-mobile-web-app-capable`,
  `apple-mobile-web-app-status-bar-style` (black-translucent),
  `mobile-web-app-capable` and an `apple-touch-icon` (a PNG made from
  favicon.svg; add `.png` to `staticTypes`). iOS saves the current URL, so
  "Add to Home Screen" from a kiosk page opens straight into kiosk mode. No
  manifest is needed.

### Touch

- **Tooltips:** on `(hover: none)` devices, a tap on a `[data-tip]` element or a
  `.tip-btn` that is not itself an action shows its tooltip. A tap anywhere else,
  or a scroll, closes it. If the element is an action (a threat badge that opens
  the breakdown, or a link), the tap does the action and the tooltip is not shown
  first: whatever the tooltip says must also be reachable from the action's
  result (the breakdown already explains the badge). The builder lists every
  `data-tip` and hover-only reveal and decides each one under this rule.
- **Hover-only controls:** extend the existing `@media (hover: none)` rules so
  every control that appears only on hover is always visible on touch.
  (`.tile-remove` and `.row-menu` already are.)
- **Target size:** under `(pointer: coarse)`, interactive controls are at least
  44×44 px. Use padding or a pseudo-element to grow the hit area where the
  visual size must not change.
- **Map:** drag-pan, pinch-zoom and tap-to-open-panel already work
  (`wireMapCanvas`). Add a larger `CLICK_PX` for coarse pointers, and on-screen
  +/− zoom buttons on touch.
- **No accidental zoom:** inputs use at least 16px text on touch, so iOS does
  not zoom in when one is focused.

### Phone and tablet layouts

- **Breakpoints:** phone ≤ 760px (already used), tablet 761–1180px (the existing
  two-column breakpoint). Tablet portrait keeps the two-column Scan layout but
  checks it at 768/820/834px; tablet landscape (1024–1180) is the existing
  two-column layout.
- **Bottom tab bar (phone only):** a fixed bar at the bottom with Scan, Map,
  Kills and Profile (plus Admin when allowed), clear of the bottom safe area. It
  replaces `.tabs` in the top bar and the sidebar `.nav` at that width. The top
  bar shrinks to the brand and the avatar. Hidden in kiosk mode.
- **Scan on phone:** the order is the paste composer, then live systems as a
  horizontal swipeable strip (scroll-snap), then the detail. Scoring settings move
  into a collapsible "Scoring" section, closed by default.
- **Kills and Profile tables on phone:** each row becomes a card (CSS-only where
  possible, using `display: block` on rows and the cells' labels).
- **Map on phone:** the existing 760px rules stay. The bottom tab bar must not
  cover the panel, so offset `.map-panel` by the bar's height.
- **Admin on phone:** tables scroll sideways inside their wrapper. No card
  conversion.

## Calls made after review (designer's calls, not discussed with the user)

- **Sign-in from a kiosk returns to the kiosk.** "No API changes" covers the data
  APIs only. The sign-in return path may be widened: keep the query string, and
  allow `/map` and `/kills` in `safeReturnPath` (`internal/web/auth.go`) and in
  the path saved by `internal/web/access.go`. The overlay's tap starts sign-in in
  the same window. Known limit: an iOS Home Screen app keeps its own cookies,
  and if the OAuth flow finishes in Safari, the capsuleer re-opens the Home
  Screen icon once. Note that limit on the overlay ("If sign-in opens Safari,
  come back here afterwards").
- **Wake lock fallback:** when `navigator.wakeLock` is missing or the request is
  refused, show a dismissible one-time hint in kiosk mode: "This screen may sleep.
  Set Auto-Lock to Never in Settings." Dismissal is remembered in localStorage. No
  silent-video tricks.
- **Map and Kills in kiosk mode keep their own controls** (the Map bar's
  Live/History, Heat, filters; the Kills fold button), enlarged for touch. Only
  the account chrome goes. Kiosk opens the Map in Live view; if the capsuleer
  switches to History, the bar already shows that, which is honest enough.
- **401 and 403 both show the kiosk overlay.** 401 says "Signed out: tap to sign
  in". 403 says "Access removed" and links to `/access-needed`. Outside kiosk
  mode, today's redirects stay as they are. This covers `api()` and the
  reconnect handlers of the scan stream and the map stream.
- **The bottom tab bar is one shared piece**, built by `common.js` from a single
  list (Scan, Map, Kills, Profile, Admin when allowed: the same check that shows
  `#admin-link` today). It is injected on every signed-in page at phone width,
  with no markup repeated per page.

## Left to the builder

- Exact sizes, fonts and spacing within the rules above. Match the existing
  visual language.
- Whether the Kiosk button is an icon or text, and where exactly it sits.
- How the composer collapses in kiosk mode.
- Tests: unit-test the pure pieces (`isKiosk` URL parsing, the tap-tooltip
  decision, the kiosk URL builder) in the existing `scripts/*.test.cjs` style.
  Check layouts by screenshot through the preview server at phone, tablet and
  kiosk sizes.
