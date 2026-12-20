# War Mode: Design

## Intent

Follow one war or big fight as it happens: watch a main system and a few
around it on the Kill Feed and the Map, with the feed's totals counting only
that area. Approved in conversation on 2026-12-19.

## Goals

- A **War mode** button on the Kills and Map pages. The setup (main system,
  jumps, system list) is shared by both pages of the same browser.
- Choosing the main system and a jump count fills the list; systems can then
  be removed or added by hand.
- **Kill feed:** kill count, ISK, biggest kill, last hour, both charts, hot
  systems, list and sound cover only the war systems. The heading says
  "War: Tama + 2 systems, today". Sort and filters apply on top.
- **Map (Live):** flies to the area, outlines the war systems, dims the rest.
  Heat, pings and popups come only from war systems; every kill there pops up
  unless popups are Off.
- Turning it off restores the normal feed and map with their old settings and
  keeps the war list for next time.

## Non-goals

- Sharing a war with other users; storing it on the server.
- Wormhole systems (the kill feed is known space only).
- Totals other than today's (they still reset at 00:00 UTC).
- Any change to the map's History view.

## Anti-goals

- Totals computed from a partly loaded list: they must be the server's.
- War mode overwriting the saved filters, Near system or popup settings.

## Approaches

1. **Server counts the area (picked):** `GET /api/kills/today` takes
   `systems=ID,…`; the shared live stream is filtered in the page. Right
   totals, small change, one stream.
2. Filter in the browser only: no server work, but the feed starts with just
   the newest 300 kills of New Eden, so totals and list would be wrong.
3. A saved war per user or per server with its own stream: follows you across
   devices, but needs tables, permissions and a second stream nobody asked for.

## Rules

- At most 20 systems, 0 to 5 jumps, default 1. When the jumps reach more than
  fits, the nearest are kept (then by name) and the page says so.
- Changing the main system or the jumps refills the list. The main system
  can't be removed.
- War mode with no main system shows the setup bar and filters nothing.
- Saved in localStorage; an open page follows changes made in another tab.
- `systems` must be 1 to 20 known-space IDs, else 400. Absent means all.
- Changing the area discards the feed's state and any reply still in flight
  for the old area. The live stream is held until the new totals load.

## Builder's calls

- `GET /api/systems/near?id=&jumps=` gives both pages the fill list, so the
  Kills page needn't load the map's data.
- The war setup bar and its storage live in a new `static/war.js`.
