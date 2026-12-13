# Card intel: who arrived, who left, desktop notifications

Date: 2026-12-13
Status: approved (2026-12-13); second of five improvement pieces

## Intent

Catch the moment a hunter jumps into a system you are already watching. A
re-scan of a system replaces its card today, so a new arrival is buried among
the people who were already there, and a system already at Danger never
alerts again. The person playing usually has the game focused, so an alert
that only lives in the tab is missed.

## Goals

- Each card shows who arrived since the previous scan of that system and who
  left, the same for everyone in a channel, and surviving a page reload.
- A dangerous arrival (a capsuleer at High threat: Hunter or Ganker level)
  alerts like a new Danger card does, even when the system is already Danger
  (owner's call).
- Optional browser notifications for every alert, so they reach a player
  whose game window has focus.

## Non-goals

- Scan history beyond the previous scan of a system.
- Threat levels for capsuleers who left (they are not scored).
- Diffs across a server restart (the hub's memory is not persisted).

## Anti-goals

- Everyone marked "new" because the previous scan is stale.
- Repeat alerts for the same arrival on live re-scores or reconnects.
- Notifications that fire while the person is looking at the page (the
  corner alert covers that).

## Approaches

- *Chosen:* **diff in the hub.** When a scan replaces a (session, system)
  card whose scan is still live (younger than the card TTL, 15 minutes, at
  the new scan's time), the hub compares the two name lists
  (case-insensitive) and keeps the result on the card entry: arrived names,
  left names with their character IDs from the old card's rows. Every
  delivery of that scan (first card, partial card, re-scores, a page joining
  later) carries it. One answer per scan, shared by the channel.
- *Rejected:* diffing in the browser (lost on reload, a channel member who
  joins sees no diff, and two viewers could disagree); reading the previous
  scan from the database (works across restarts, but adds a query per scan
  for a rare case).

Notification preference:
- *Chosen:* stored in the browser (localStorage), because browser permission
  is per browser: on for the gaming PC, off for the laptop.
- *Rejected:* a server-side user setting like the alert sound.

## Design

### Server

- `scan.Card` gains `Compared bool` (a previous live scan was compared),
  `Arrived []string` (names as pasted, in scan order) and
  `Left []Departed` (`{name, character_id}`; ID 0 when the old card did not
  resolve it), JSON `compared`, `arrived`, `left`.
- `live` hub entry keeps `compared`, `arrived`, `left`, and `ids` (lower-case
  name → character ID, from its latest scored card's rows). `putLocked`
  computes the diff from the entry it replaces when that entry's scan is
  younger than the TTL at the new scan's time and is a different scan.
- Cards are stamped with the entry's diff in `scoreAndDeliver` and
  `deliverPartial` before sending.
- The card hash is unchanged (it covers verdict and rows), so re-scores
  still send only real changes.

### Page

- **Rows:** a resolved or pending row whose name is in `arrived` gets a
  "NEW" tag after its name and sorts first within its threat level.
- **Left line:** below the table, `Left local: A, B, C … +N` (first 8
  names, zKill links by ID in a new tab when known, the full list in the
  tooltip). Shown only when `left` is non-empty.
- **Tile:** `+N` / `−M` badges in the meta line when compared and non-zero.
- **Dangerous arrival alert:** on a final (non-partial) card, outside the
  start-up settle window, the first time the page sees that scan ID for the
  system: if any arrived row is High, the card alerts (corner alert, sound
  if on, notification if on). Re-scores of the same scan never re-alert.
- **Notifications:** a "Desktop notifications" switch beside "Sound on new
  danger". Turning it on asks for permission; if the browser refuses, the
  switch turns back off with a note saying how to allow it. Stored in
  localStorage (`ets.notify`). Fires for every alert (new Danger, raised to
  Danger, dangerous arrival) only while `document.hidden` or the window is
  unfocused. Title `<System> · DANGER` (the verdict), body the dangerous
  arrivals as "Name (new)" or else the driving capsuleers, at most 3 names
  then "+N"; tag per system so a newer one replaces it; clicking focuses the
  tab and opens that card.
- Hidden when the browser has no `Notification` API.

## Left to the builder

CSS details, exact tooltip copy, where the tile badges sit in the meta
line.
