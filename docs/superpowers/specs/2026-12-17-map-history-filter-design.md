# Map History: Corporation and Alliance Filter — Design

## Intent

Watch wars and other fights on the History map and timelapse: show only the
kills chosen corporations and alliances took part in.

## Goals

- An **Involving** box in the History bar: type a corporation or alliance
  name, pick a suggestion (or press Enter for an exact name), and it is added
  as a removable chip. Up to 20.
- Any side counts: a kill shows when the victim's or any attacker's
  corporation or alliance is one of them.
- **Only between them** (shown with two or more): only kills where one of
  them lost a ship to an attacker from another of them, not in the victim's
  own corporation or alliance (friendly fire and third parties drop out).
- The heat, timelapse and the system panel's kill list all use the filter.

## How

- `GET /api/map/history` and `GET /api/map/systems/{id}/kills` (with a range)
  take `corp=ID,…`, `alliance=ID,…` and `between=1`. IDs are sorted and
  deduplicated, and the filter is part of the History cache key.
- `GET /api/map/entities?q=` lists cached corporations and alliances whose
  name starts with `q`; with `exact=1` and no exact cached match it also asks
  ESI for that exact name.
- Attacker matches use the existing per-entity attacker indexes; migration 024
  adds partial victim corporation and alliance indexes.

## Non-goals

- Two named sides (A vs B) beyond "between them"; capsuleer or ship filters;
  a filter on the Live map.
