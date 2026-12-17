# Map System Locator Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Find-system box, Near bubble tint, and a Near locate button on the map.
**Spec:** `docs/superpowers/specs/2026-12-16-map-system-locator-design.md`
**Tech:** vanilla JS canvas (`static/map.js`), `node --test scripts/map.test.cjs`, `tsc`.

## Review Focus

- Find for a wormhole with Wormholes off: turns them on, then flies. Pinned by `findTarget` test.
- Empty / one-letter / no-match query: no suggestions, no error. Pinned by `findSystems` tests.
- Near bubble with Wormholes hidden or Near unset: nothing tinted. Covered by drawing only `nearJumps` ids that are shown.

### Task 1: pure helpers (test first)
- `findSystems(systems, q, limit=10) -> system[]`: per spec ordering; `q.trim().length < 1` → `[]`.
- `findTarget(sys, settings) -> {showWormholes:boolean}`: settings change needed to see `sys` (`showWormholes: true` when `sys.class`, else unchanged).
- Tests in `scripts/map.test.cjs`; commit.

### Task 2: page
- `map.html`: `<div class="map-find"><input id="map-find" list="map-find-options" placeholder="Find system…" autocomplete="off" aria-label="Find a system"><datalist id="map-find-options"></datalist></div>` in `.map-main`; `<button type="button" id="map-near-go" class="map-go" title="Show the Near system on the map">Locate</button>` after the jumps input.
- `styles.css`: `.map-find` absolute top 12px, centred, z-index 5; `.map-go` small button in the bar's look.
- `map.js`: `locateSystem(sys)` = apply `findTarget`, `focusMapSystem`, start pulse (`mapState.pulse = {systemId, start}`; drawn in `drawMap` as 3 staggered cyan rings over 2.5 s), `openSystemPanel`. Find box: `input` fills the datalist from `findSystems`; `change`/Enter resolves by exact name (case-insensitive) → `locateSystem`, else notice. Esc in the box clears it. Locate button: locate the Near system, or notice "Set a Near system first."
- `drawMapLayer`: before dots, fill a cyan circle (rgba(82,196,226,.22), radius dot+4) behind each shown system in `mapState.nearJumps`.
- Check in the scratch preview; `node --test scripts/*.test.cjs`, `tsc`; commit.
