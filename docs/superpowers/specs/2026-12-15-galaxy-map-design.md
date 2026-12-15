# Galaxy Map: Design

## Intent

A new **Map** tab (beside Scan, Profile and Admin) that shows where fighting
is happening across New Eden right now, so a capsuleer can see hot spots
(ganks especially) before undocking or picking a route. Kills arrive live from
the zKillboard feed the server already follows; the map keeps a heat map of
recent kills and pops up a card for the kills worth reading.

## Goals

- A pannable, zoomable 2D map of known space, systems colored by security.
- A heat glow per system from its kill count over a chosen window.
- Each live kill pings its system as it arrives.
- Popup cards for notable kills, with zKill links.
- Clicking a system lists its recent kills.

## Non-goals

- Wormhole space, Abyssal/void systems, routes or jump planning.
- Per-user saved map state on the server (localStorage is enough).
- Sovereignty, jump bridges, NPC data.

## Anti-goals

- A popup storm: by default only notable kills pop up.
- Slowing the scanner: the map stream must never block the live ingester or
  the hub that scores scan cards.

## What exists today (relevant)

- Every live kill the ingester inserts or changes calls
  `hub.KillCommitted(km)` (`internal/app/workers.go`, `internal/live/hub.go`).
- `systems` stores id, name, security, constellation, region; no
  coordinates. Static data comes from the EVE Ref reference-data tarball
  (`internal/staticdata/loader.go`); its `solar_systems.json` has
  `position2_d {x, y}` (the game's 2D map layout) for all 5,485 known-space
  systems, and `regions.json` has region names. The loader skips the load when
  the stored build matches.
- `killmails` holds a year of kills with time, system, victim, labels (a gank
  has the `ganked` label), `total_value`; indexed on `killmail_time`.
- Names: `ship_types` (ship names), `EntityNames` / `CharacterByID` caches
  (corp, alliance, character names). Uncached names are not looked up for the
  map.
- Pages: `static/*.html` + `*.js`, shared `styles.css`, `common.js`; pages are
  guarded by `requirePage`, APIs by `requireAPI(PermLookup, …)`. SSE pattern in
  `internal/web/sse.go`. Frontend tests are `node --test scripts/*.test.cjs`.

## Approach

One sensible way, building on what exists:

- **Coordinates:** a migration adds `x`, `y` (`DOUBLE PRECISION`, nullable) to
  `systems` and a `regions (region_id, name)` table, and clears the stored
  static build so the next static refresh reloads. The loader reads
  `position2_d` and `regions.json`.
- **Live feed:** a small in-memory broadcaster (new package, e.g.
  `internal/killfeed`) that `KillCommitted` (or a wrapper beside it in
  `workers.go`) publishes each kill to. Each map page subscribes with a buffered
  channel; a full buffer drops that subscriber (EventSource reconnects), never
  blocking the publisher. Only kills in known-space systems with coordinates
  are published. Kills older than 1 hour on arrival (late or refreshed items)
  are not published as live pings.
- **APIs (PermLookup):**
  - `GET /api/map/systems`: every gated known-space system with id, name,
    security, region id, x, y, plus region names and gate pairs (for drawing
    faint connection lines). Cacheable; changes only with static data (ETag on
    the static build).
  - `GET /api/map/heat?window=1h|6h|24h`: per system, kill count and gank
    count in the window, from `killmails` grouped by `solar_system_id`.
  - `GET /api/map/systems/{id}/kills`: the system's last 25 kills in 24h,
    same shape as a live kill event.
  - `GET /api/map/stream`: SSE, event `kill` per live kill.
- **Kill event shape:** killmail id, time, system id, victim character /
  corporation / alliance id and cached names, victim ship type id and name,
  total value, attacker count, labels (ganked, solo, npc, awox…).
- **Page:** `static/map.html` + `static/map.js`, Canvas 2D rendering (5k dots
  plus glows is cheap in canvas; SVG would be heavy). No new dependencies.

Rejected: SVG/DOM rendering (too many nodes to animate smoothly); a map
library (needs a dependency and tiles for something that is just dots);
reusing `/api/stream` (that stream is per scan session and closes on session
changes).

## The page

```
┌ Local Threat  Scan  Map  Profile  Admin ────────────── Signed in as … ┐
│ Heat: [1h] 6h 24h   Popups: (•) Notable ( ) All ( ) Off   Min ISK [100M]│
│ Near: [system…] within [5] jumps                                      │
├──────────────────────────────────────────────────────┬───────────────┤
│   · ·  ·    Region names at zoom                       │ ┌ Kill card ┐ │
│  ·  ●(glow)  ·   ·                                    │ │ Venture    │ │
│    · ·  ◎ping   ·                                    │ │ 12M · Jita │ │
│                                                        │ └────────────┘ │
└──────────────────────────────────────────────────────┴───────────────┘
```

- **Systems:** dots colored by security (the game's usual red→blue scale);
  gate lines faint. Pan by drag, zoom by wheel/pinch, zoomed around the cursor.
  System names appear past a zoom threshold; region names at mid zoom.
- **Heat:** a radial glow per system sized and brightened by
  `kills + 2 × ganks` in the window (log-scaled so Jita-style hubs don't wash
  everything out). The window choice reloads `/api/map/heat`; live kills add
  to the client-side counts; counts older than the window age out on a timer
  (the client keeps per-kill timestamps it has seen, and refetches heat every
  5 minutes to stay honest).
- **Ping:** each live kill animates an expanding ring on its system (~2s),
  red for a gank, white otherwise.
- **Popups:** "Notable" (default) pops a card when the kill is a gank, OR its
  value ≥ the min ISK (default 100M), OR it is within N jumps (default 5) of
  the "Near" system when one is set. "All" pops every kill; "Off" none. Cards
  stack in a corner, newest on top, max 5 shown, each fading after 10s
  (hover pauses the fade). Clicking a card centers the map on the system.
  Card: ship name, victim name (or "capsuleer" + id if uncached), corp/alliance
  names, value, system name with security, attacker count, labels, time.
  Links to zKill (kill, victim, system) by ID in a new tab.
- **Jump distance** for "Near" is computed client-side by BFS over the gate
  pairs already sent with `/api/map/systems`.
- **Side panel:** clicking a system opens a panel with its name, security,
  region, heat counts, and its recent kills from
  `/api/map/systems/{id}/kills` (same card layout, compact), plus a zKill
  system link.
- **Settings** (window, popup mode, min ISK, Near system, jumps) persist in
  localStorage.
- **Before static data has coordinates** (first start after deploy, before
  the reload finishes): the page says the map data is still loading and
  retries.

## Rules settled during review (builder's calls, flagged for the owner)

- **Repeat deliveries of a kill.** The ingester calls back again when zKill
  updates a kill, and a `ganked` label often arrives only in a later update.
  Events carry the killmail id; the client dedupes by id. A repeat updates the
  stored kill. Heat counts each id once, and a repeat that turns it into a
  gank adds the gank weight. It re-pings red and pops a card if the kill has
  just become notable. Otherwise a repeat is silent. The "older than 1 hour"
  rule is judged on `killmail_time`.
- **What counts.** NPC kills (`npc`, including CONCORD killing gankers) and
  `padding` kills are left out of heat, the live stream and popups. The map
  is about capsuleers fighting.
- **Which systems.** Known space (id < 31000000) with at least one stargate:
  that includes Pochven and Zarzakh and leaves out unreachable systems. "Near"
  jump counts follow gates only, so a system with no gate path is never
  "near".
- **Static reload.** If the post-migration static reload fails while old
  systems exist, the map would wait a full day for coordinates. While any
  system lacks coordinates, the refresh loop uses the short retry interval.

## Wording

Say "capsuleer", not "pilot". zKill links by ID, opening in a new tab.

## Left to the builder

- Exact colors and glow tuning, within the existing `styles.css` look.
- The broadcaster's buffer size and the stream's ping interval (reuse
  `pingInterval`).
- Test split: Go unit tests for the broadcaster, loader, store queries and
  handlers; node tests for map.js pure logic (projection, heat scaling,
  notable filter, BFS).
