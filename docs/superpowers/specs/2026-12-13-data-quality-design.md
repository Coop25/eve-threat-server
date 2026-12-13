# Data quality: label warning and on-screen enrichment first (design)

Piece 5 of the improvement series. Approved in conversation on 2026-12-13.

## Intent
A scout must never take an estimated "no ganks" as fact. Enrichment should spend zKill's slow API budget on whoever is in local right now.

## Goals
- **Label warning on cards.** A card shows a note under the verdict when both of these hold:
  - the measured label match rate (`LabelMatchRate` over 90 days) is below **90%**, measured over at least **200** kills;
  - the card's capsuleers have kills in the window that still carry archive (estimated) labels.

  Which kills count:
  - **Gank labels:** archive-labelled highsec kills.
  - **Padding labels:** any archive-labelled kill, and only when the viewer has turned padding off.

  Example: "Gank labels on 37 older kills are estimated (82% accurate); ganks may be miscounted until zKill labels arrive."
  The note never changes the level. When enrichment upgrades the kills, the card rescores and the note shrinks or disappears.
- **The match rate.** It is computed in the background every 30 minutes and never while a card is scored. Until the first measurement there is no warning.
- **On-screen capsuleers jump the queue.** Each new scan's capsuleers go to the front of the enrichment queue, in the scan's order, so the newest scan is worked first. Capsuleers already waiting move up. When the queue is full, the oldest waiting capsuleers are evicted. The one-hour cooldown stays.
- **Admin page.** The "Label match" tile says whether cards are warning.

## Non-goals
- The warning does not change scoring or the verdict level.
- No per-capsuleer warning.

## Approaches
1. **Compute the match rate per card.** Rejected: the query is too heavy.
2. **A cached rate in the scan service, refreshed by a background worker (picked).** Each card only counts its own archive kills, which it already loads.

## Left to the builder
The exact wording of the admin tile, and the CSS.
