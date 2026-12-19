# Slim verdict banner Implementation Plan

**Goal:** Fold the verdict banner and count strip into one line, with a toggle.
**Architecture:** `renderDetail` gets `opts.slim`; `app.js` owns the remembered choice.
**Tech Stack:** plain JS and CSS in `static/`, Node tests in `scripts/`.
**Spec:** `docs/superpowers/specs/2026-12-19-slim-verdict-design.md`

## Global Constraints

- Say "capsuleer", never "pilot". Full banner unchanged apart from the arrow.
- `npx --yes -p typescript@5.9.3 tsc -p tsconfig.json` stays clean.

## Review Focus

- Many drivers: one row ending in "+N more"; opening it wraps.
- A live re-render while a chip or the arrow has focus: focus returns to it.
- Closing a breakdown after a re-render: focus returns to the control that opened it.
- Storage blocked: the toggle still works for the page.
- Kiosk button pressed in place (no reload): the banner goes slim.

### Task 1: Renderer (`static/scan-render.js`, `scripts/app.test.cjs`)

- [x] Failing tests: slim has `data-breakdown` chips with ids `drv-<id>`, no reasons, no
  `.strip`, non-zero counts only, escaped names, notes kept; full keeps zKill links;
  both have `#banner-toggle` with the right `aria-expanded`.
- [x] Implement `slimBanner(v, level, drivers, counts)` and `bannerToggle(slim)`.

### Task 2: State and wiring (`static/app.js`, `static/breakdown.js`, `scripts/app.test.cjs`)

- [x] Failing tests: `slimDefault(stored, kiosk)` for "1", "0" and null.
- [x] `toggleSlim()` stores `bannerSlim`; the Kiosk button re-renders the detail;
  `closeBreakdown` prefers the opener's id, then the row badge.

### Task 3: Styles (`static/styles.css`)

- [x] `.banner.slim`, chips and arrow at least 44px on coarse pointers; check by
  screenshot at iPad landscape and portrait, phone and desktop.
