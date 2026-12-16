# Kill Feed: Design

## Intent

A **Kills** tab (beside Map) that shows every capsuleer kill in New Eden as it
happens, with today's statistics above it: how many kills, how much ISK was
destroyed, the biggest kill, ISK destroyed per hour and the ship groups lost
most. The point is watching what is happening right now and spotting the big
or interesting kills as they land. Approved from the mockup on 2026-12-15.

## Goals

- A live list of kills that updates as they arrive, like the map's popups.
- Victim capsuleer, corporation and alliance names on every kill.
- Today's stats (EVE time, UTC day): kills, ganks, ISK destroyed, biggest kill,
  last hour; ISK per hour chart; top ship groups lost chart.
- Sort (newest, value, attackers) and filter (min ISK, ganks only, security band).

## Non-goals

- Attackers (who got the kill); the stream carries the victim only.
- Losses for one side (your corp/alliance/blues). The stats are all of New Eden.
- Wormhole kills: the feed shows the same kills as the map (gated known space,
  no NPC kills, no padding).

## Anti-goals

- **No new ESI lookups for names.** Names come from the server's caches only,
  as on the map; an uncached capsuleer shows as "capsuleer #id" with a zKill
  link. (The owner ruled this out to avoid spamming EVE's servers.)
- The list jumping around while you read it.
- Slowing the ingester (the page reuses the map's non-blocking kill feed).

## Approach

Reuse what the map built:

- **Live:** the page subscribes to the existing `/api/map/stream` SSE.
- **Kill event additions:** `system_name`, `system_security`, `region_name` and the victim's
  `ship_group` (EVE group name, e.g. "Assault Frigate") are added by the kill
  namer from the static snapshot, so the page needs no system list. Group
  names are new static data: a migration adds `ship_types.group_name` and
  forces a static reload; the loader reads group names from `groups.json`.
- **Today:** `GET /api/kills/today` (PermLookup) returns totals, 24 hourly
  buckets (kills, ISK), the top ship groups, the biggest kill, the newest 300
  kills (named), and the last hour's kill ids with value, gank flag and group
  so the page can apply repeat deliveries as deltas. Same kill filter as the
  map stream.
- **Page:** `static/kills.html` + `static/kills.js`, plain DOM and inline SVG,
  no new dependencies. Shared helpers (`formatIsk`, `secRound`, `secColor`)
  move from `map.js` to `common.js`.

Rejected: a separate kill stream (duplicates the feed); fetching
`/api/map/systems` on this page for system names (a large payload for three
fields); a hand-kept table of ship classes (EVE's group names are
authoritative and need no upkeep).

## Rules

- The page opens the stream first and holds events until today's data has
  loaded, then applies them, so nothing between the query and the stream is
  lost or double counted (dedupe by killmail id).
- A repeat delivery of a known kill updates its row and applies the change to
  the stats (value delta, newly ganked, group). A kill dated before today's
  00:00 UTC is listed but not counted.
- The list keeps the newest 500 kills. When sorted by Newest and scrolled down,
  new kills wait behind an "↑ N new" badge instead of shifting the list;
  scrolling to the top or clicking the badge shows them.
- At 00:00 UTC the page reloads today's data. It also refreshes the stats every
  10 minutes to stay honest.
- New rows flash briefly; ganks get a red edge and label; 1B+ values are gold.
- Links (ship → kill, victim, corp, alliance, system) go to zKill by ID in a
  new tab. Say "capsuleer", not "pilot".
- Settings (sort, filters) persist in localStorage.
