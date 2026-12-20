# Kills in an open system, and CONCORD losses: design

Date: 2026-12-20
Status: approved in conversation (the kill alert as described there; the
owner added the CONCORD tag and the extra detail in the kill breakdown)

## Why

Two ways the board could look calm while it is not:

1. A card is only re-scored when a new kill involves somebody already on it
   (or their corporation or alliance). A stranger who arrives after the paste
   and kills someone in that system changes nothing.
2. Only kills are scored. A ganker whose target survived still lost a ship to
   CONCORD; `concord_kills` has it, but nobody sees it.

## Kill in an open system

- A kill counts when it has a capsuleer among its attackers, happened in the
  system of a live card, and is at most 15 minutes old when it arrives. Each
  killmail is announced once (the feed resends kills whose labels change).
- Every page on that session gets a `kill_here` event: the tile flashes, the
  corner shows an alert naming the system and the kill, the alert sound plays
  if it is on and a desktop notification shows if those are on.
- **Quiet for blues:** when every attacker is blue to the viewer, the kill is
  still listed on the card but does not flash or sound.
- The card lists its newest kills (up to 5) above the table, each linked to
  zKillboard.
- Killers on the card get a **killed here** tag. If the kill happened after
  the scan, killers not on the card are added as ordinary scored rows (at most
  25 per kill, final blow first). If it happened before the scan they were
  already gone, so they are named on the line only.
- Killers stay visible when low-threat rows are hidden.
- A new scan replaces the list of capsuleers as always. Kills under 15 minutes
  old stay on the card.

The threat score and verdict rules do not change.

## CONCORD losses

- A **CONCORD ×N** tag on a row: ships lost to CONCORD in the viewer's window.
  Its tooltip says how many had no kill by them in the 10 minutes before. Not
  shown for blues. A hint only: it does not change the threat level.
- The kill breakdown gets a **Lost to CONCORD** section: the totals, then the
  newest 10 with time, system, ship, value and what they killed just before,
  or "no kill found".
- "No kill" is worded with care: usually a gank that failed, but it can also
  be a ship lost on purpose to pull CONCORD away, or a mistake.
- Live kills now record CONCORD losses at once. Until now they came only with
  the daily archive, up to a day late.

## Approaches

- **Killers as rows (chosen)** through the card's own stream, so they get
  scoring, tags and the breakdown like anyone else. A separate "killers" box
  would have been less code but a second, poorer table.
- **CONCORD in the score:** left out. A tag first; whether it should weigh in
  is a question for testing the score against past kills.

## Not included

- Kills that happened in a system before anyone had it open.
- Remembering kills on a card across a server restart.
