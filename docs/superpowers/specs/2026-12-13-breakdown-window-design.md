# Breakdown window: hulls, activity and losses (design)

Piece 4 of the improvement series. Approved in conversation on 2026-12-13.

## Intent
When a scout clicks a capsuleer's threat badge, the kill breakdown window should help them decide fast: is this a covert-ops hunter who is usually online at this hour, and did they just lose their ship? The window already explains the score. This piece adds how the capsuleer flies.

## Goals
- **Ships they fly:**
  - their top 5 attacking hulls in the settings window, each with its kill count and a share bar;
  - hunter hulls and gank hulls are tagged;
  - the counts cover every kill in the window, not only the 200 kills the table lists.
- **Activity (EVE time):**
  - 24 columns of kills by UTC hour, with the current EVE hour marked;
  - a line under it naming the busiest 4-hour stretch (wrapping past midnight), e.g. "Most active 18:00–22:00 EVE".
- **Recent losses:**
  - the last 10 kills in the window where the capsuleer was the victim;
  - each shows when (as a zKill link that opens in a new tab), the system with its security, the ship lost, the attacker count and the ISK value;
  - when there are none: "No losses on record in this window";
  - the section is worded as the losses this server has, not a complete record.
- **Delivery:** everything comes in the same `GET /api/capsuleers/{id}/breakdown` response.

## Non-goals
- No change to the threat score or the verdict.
- No loss-based scoring.
- No per-weekday activity.

## Constraints
- **New index:** listing losses needs an index on `killmails (victim_character_id, killmail_time DESC)`. It is built with a plain transactional `CREATE INDEX` (changed from `CONCURRENTLY` in the final review). Migrations run before ingest starts, and a cancelled boot rolls the build back cleanly.
- **Wording:** "capsuleer", not "pilot". zKill links by ID, opening in a new tab. All times in EVE time (UTC).

## Approaches
1. **A second endpoint for losses.** Rejected: an extra round trip and loading state for a small list.
2. **Extend the breakdown response (picked).** The hull and hour counts are computed from the kills the breakdown already loads. Losses take one indexed query.

## Left to the builder
The exact layout of the blocks and the CSS.
