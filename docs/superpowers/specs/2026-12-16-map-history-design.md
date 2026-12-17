# Map: History Mode and Timelapse — Design

## Intent

Let capsuleers look back over the year of kills the server keeps: where the
hot spots were last week or month, and how fighting moved over time, as a
heat map for a chosen date range with a timelapse.

## Goals

- **Live | History** switch in the map bar. Live is today's map and stays the
  default on load.
- **History:** From and To dates (UTC, inclusive, any span up to 366 days, To
  no later than today) plus quick picks: 7 days, 30 days, Year. The map shows
  heat for the whole range. Clicking a system lists its newest 25 kills in the
  range.
- **Timelapse:** Play/Pause, speeds 1×/2×/4×, a slider to scrub, and a label
  with the step's date (and hour) in UTC. Steps are hourly when the range is 3
  days or less, otherwise daily (at most 366 steps). A "Total" button goes
  back to the whole-range view.
- No live pings or popups while in History. Live kills still count toward
  the live heat, so switching back to Live is instant.

## Non-goals

- Ranges older than the server's retention (they just come back empty).
- Other filters (ship type, alliance) and exporting.

## Approaches

Picked (approved): one history request returns whole-range totals plus every
step's counts, so playback runs locally without more requests. Rejected: a
request per step (hundreds of slow round trips while playing); a
pre-aggregated rollup table (a migration and an extra ingest write path, which
isn't needed while a day-grouped query over a year stays within seconds).

## How (decided)

- `GET /api/map/history?from=YYYY-MM-DD&to=YYYY-MM-DD` (lookup permission):
  `{from, to, step: "hour"|"day", start, steps, systems: [{system_id, kills,
  ganks}], frames: [{s: [system ids], k: [kills], g: [ganks]}]}`, with one
  frame per step (sparse) and the same NPC and padding exclusions as the live
  map. Gzipped when the client accepts it. Results are cached in memory for 5
  minutes (1 minute if the range includes today), and at most 2 history
  queries run at once.
- `GET /api/map/systems/{id}/kills?from=&to=` gives the system's kills in that
  range. Without the parameters it keeps today's last-24h behaviour.
- Heat in History is scaled so the hottest system in the view (the whole
  range, or the hottest frame of the timelapse) looks about as hot as a busy
  live system, and every frame of a timelapse uses the same scale.

## Left to the builder

Control styling within the map bar's look; step interval (about 400 ms at
1×).
