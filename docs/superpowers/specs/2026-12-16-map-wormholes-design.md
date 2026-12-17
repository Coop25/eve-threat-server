# Map: Wormhole Systems — Design

## Intent

Show wormhole (J-space) systems on the Map tab, so you can see where
wormhole fighting is happening alongside known space. They aren't connected
by gates, so they get their own area of the map, grouped by wormhole class.

## Goals

- Every wormhole system on the map canvas, in blocks grouped by class:
  C1–C6, then Thera, shattered (C13) and Drifter systems.
- Heat glow, live pings, popups and the system side panel work for wormhole
  systems just as they do for known space.
- A "Show wormholes" checkbox in the map bar (on by default, saved in
  localStorage).

## Non-goals

- Wormhole connections, chain mapping or any route through J-space.
- Showing their real 3D layout.
- Wormhole kills on the Kills tab (it stays known space only).

## Anti-goals

- Making it look as if J-space were connected to New Eden: no gate lines, and
  "Near X within N jumps" never counts a wormhole system as near.

## Facts this rests on

- EVE Ref's `solar_systems.json` has no `position2_d` for wormhole systems
  (only 3D `position`, in a separate cluster), so the map must lay them out
  itself.
- Wormhole class is `wormhole_class_id` on `regions.json` entries (and on a few
  systems, e.g. Thera). Ids: 1–6 = C1–C6, 12 = Thera, 13 = shattered,
  14–18 = Drifter. A system's own class wins over its region's.
- Wormhole kills are already stored. They are left out of the map only by
  `MapData`'s `system_id < 31000000` filter and the `x/y IS NOT NULL` /
  "has a stargate" conditions; the live feed publishes only systems in
  `MapData` (`mapSystemSet`).

## Approach

Picked: **grouped by class** (over "real 3D shape beside New Eden", which
looks nicer but scatters each class across the cluster, so "where are the C5
fights?" isn't readable).

- **Static data:** a migration adds `wormhole_class SMALLINT` (nullable) to
  `systems` and to `regions`, and forces a static reload (same `+…` build
  suffix trick as `018_map.sql`). The loader reads `wormhole_class_id` from
  systems and regions; a wormhole system's class is its own, else its
  region's.
- **`MapData`:** additionally returns wormhole systems (31000000–31999999)
  with a class, with no x/y. JSON systems gain an optional `class` field;
  wormhole entries have `x`/`y` filled by the client layout, not the server.
  Gates are unchanged (none for J-space). Because `mapSystemSet` is built from
  `MapData`, the live stream then publishes wormhole kills too. The Kills tab
  drops wormhole kills from that stream on the client, so it doesn't change.
- **Layout (client, `map.js`, pure and unit-tested):** blocks to the right of
  New Eden's bounding box, in order C1…C6, Thera, Shattered, Drifter. Each
  block is a square-ish grid of its systems sorted by name, with a class
  heading drawn above it at every zoom, so J-space can be found from the
  opening view (builder's call; first written as "region-name zooms"). Spacing is
  scaled from k-space's typical system spacing so dots read the same size.
  The initial view still fits New Eden only; you pan right to reach J-space.
- **Drawing:** wormhole dots in one color per class (not the security scale).
  The side panel and kill cards show the class ("C5 wormhole") where the
  security number would go; region name stays as the sub-line.
- **Toggle off:** hides wormhole dots, headings, glows, pings and popups for
  wormhole systems; heat counts are still kept so turning it on is instant.

## Left to the builder

- Exact class colors, block spacing and heading styling, within the existing
  map look.
- Whether the "Near" system suggestions skip wormhole systems (they should:
  they can never be near anything).
