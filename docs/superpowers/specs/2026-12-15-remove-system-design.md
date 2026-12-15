# Remove a scanned system (owner only)

## Intent
The owner of a board (a shared channel, or their own personal board) can take a
scanned system off it before it expires: a system they left, or a mis-paste,
so the board shows only what matters now.

## Goals
- A small × on each system tile, shown only to the board's owner.
- Clicking it asks for confirmation (the owner asked for one).
- On confirm the system leaves every open page of the board at once, and stays
  gone after a reload. A system still being scanned stops scanning.
- Scanning the system again brings it back, as a fresh card.

## Non-goals
- No undo, no "hidden systems" list.
- Members and user admins cannot remove systems (owner only, as asked).

## Anti-goals
- A removed system coming back on a reload or on a page that was opening at
  the moment of removal.
- Members seeing a button that the server then refuses.

## Approaches
1. **Delete the board's saved scans of the system, drop the live card (chosen).**
   The board is rebuilt from the latest saved scan per system, so deleting
   them is what keeps it gone; the hub drops the card and tells pages the same
   way expiry does.
2. Hide the system with a "removed at" marker kept in the database. Keeps
   history, but adds a table and a filter to every board load for no gain:
   scans expire anyway.
3. Hide it in the browser only. Fails the "every page" and "after reload" goals.

## Decisions
- Endpoint `DELETE /api/sessions/current/systems/{system_id}` acting on the
  caller's current board; 403 unless the caller owns it, 204 on success (also
  when nothing was there).
- The server reuses the `card_expired` event, so pages already handle it.
- The hub remembers, per board and system, the highest scan ID removed, and
  ignores any older scan offered to it afterwards (a page that read the store
  just before the delete, or a submit in flight), so the system cannot sneak
  back. The memory lasts one card TTL.
- Confirmation is the browser's `confirm()` dialog: "Remove <system> from the
  board for everyone?" (personal board: "Remove <system> from your board?").

## Left to the builder
Exact × styling and placement on the tile; tests per layer.
