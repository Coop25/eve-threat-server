# Phone intel first: implementation plan

> **For agentic workers:** use superpowers:executing-plans. Executed natively in one session.

**Goal:** on a phone, the threat intel comes first and the controls fold away.

**Architecture:** same pages. CSS in the ≤760px blocks of `static/styles.css`, class hooks on
existing markup, and small fold buttons that only exist at phone width. `isPhone()` in
`common.js` picks the phone's starting state (folded, slim, low threats hidden).

**Spec:** `docs/superpowers/specs/2026-12-20-phone-intel-first-design.md`

## Global constraints

- ≤760px only. Kiosk, iPad and desktop unchanged: new table rules use `html:not(.kiosk)`.
- Plain JS with JSDoc types; `tsc -p tsconfig.json` and `node --test scripts/*.test.cjs` pass.
- Say "capsuleer". Touch targets at least 44px.

## Review focus

- Connection lost while the channel is folded: the state still shows in the one-line bar.
- Half-typed paste when the first system arrives: the paste box must stay open.
- Saved Kills filters hidden behind "Filters": the button says how many are on.
- No systems: the paste box opens, but not while the stream is still loading.
- Charts folded by the phone default must not overwrite the saved desktop choice.

## Tasks

- [x] **1. Scan page.** `isPhone(): boolean` in common.js (false in kiosk or without matchMedia).
  `phoneBarLabel(cur): string` and `scanFoldOpen(choice, empty, typed): boolean` in app.js, tested.
  `#phone-bar` in index.html with `#sess-fold`, `#phone-conn`, `#scan-fold`. Phone starts with
  compact system chips, slim verdict and low threats hidden. `renderRow` cells get `c-kills`,
  `c-ganks`, `c-last`, `c-lvl` and `data-unit`; CSS turns rows into cards.
- [x] **2. Breakdown.** Cells get `kb-sys`, `kb-att`, `kb-val`, `kb-with`, `kb-before`; all its tables
  become cards. Window sits above the tab bar, inside the safe areas.
- [x] **3. Map.** `#map-more` "Filters" button via `wireFold(btn, box)` in common.js; search,
  Live/History and the live dot stay in the row. History keeps its play controls; dates fold too.
- [x] **4. Kills.** `kfFilterCount(settings): number`, tested. `#kf-more` button, compact totals, hot
  systems in one sideways row, charts folded at start (`kf.chartsOpen`, saved only off-phone).
- [x] **5. Verify.** Tests, tsc, screenshots at 360, 390, 744 kiosk, 820 and 1440 before and after; README.
