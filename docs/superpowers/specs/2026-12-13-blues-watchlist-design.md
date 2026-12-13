# Blues and watchlist: design

Piece 3 of the improvement series. Approved in conversation on 2026-12-13.

## Intent

A corp should be able to mark friendlies as **blue**, so they never raise a verdict. It should also be able to **watch** known threats, so they always stand out, even with a clean killboard.

There are two kinds of list:

- **Server list.** One list for the whole server, kept by admins. It gives everyone the same shared picture.
- **Personal lists.** Each user can add their own entries on top.

The goal: one admin sets the blues once, and nobody's verdict is thrown off by friendlies.

## Goals

- List entries can be capsuleers, corporations or alliances. Each entry is blue or watched, with an optional note of up to 200 characters.
- A watched entry carries a level: **High** (the default) or **Caution**. The level is chosen per entry.
- **Server list.** Managed on the Admin page by users with manage-users permission.
- **Personal lists.** Managed on the Profile page. Only the owner can see their personal list.
- **How the lists combine.** For the same entity, the server entry wins. A personal entry can't override it.
- **Blue beats watched.** If any of a capsuleer's own entry, their corp or their alliance is blue, the capsuleer is blue. The one exception is that a personal entry never overrides the server list. The full order is: server blue, server watch, personal blue, personal watch. So a personal blue on an alliance can't hide a capsuleer the server watches (decided in the final review).
- **Adding an entry by name.** Type an exact name and choose capsuleer, corporation or alliance. The server resolves the name through ESI `/universe/ids/`.
- **Adding an entry from a card.** Each card row gets a small menu with these controls:
  - target: the capsuleer, their corp or their alliance;
  - level and note;
  - "Just me" or, for admins, "Everyone";
  - "Mark blue", "Watch" and "Remove".
- **Blue rows on the card:**
  - scored, so their kills still show, but their level becomes Low and their score 0;
  - excluded from the "possible fleet" group signal and group boosts;
  - sorted to the bottom and dimmed, with a BLUE badge instead of the level;
  - their first reason is "Blue: <note>" (or "Marked blue").
  - They never drive the verdict or trigger alerts.
- **Watched rows on the card:**
  - their level is raised to at least the entry's level, with the score placed inside that level's band;
  - a WATCH tag is shown;
  - the first reason is "Watchlist: <note>" (or "On the watchlist"), and other reasons are trimmed to keep three in total;
  - so the verdict reasons name the capsuleer, and a High watch triggers the Danger alerts and the dangerous-arrival alert.
- **Live updates.** A personal edit reconnects that user's pages. A server edit reconnects every open page. In both cases the cards rescore at once.

## Non-goals

- Importing lists from the EVE contact list or ESI standings (needs SSO scopes).
- Expiring entries.
- An audit history beyond "added by" and when.
- Lists affecting the kill breakdown window.

## Anti-goals

- Nobody's verdict may change without a list edit.
- A watched capsuleer must never be hidden.
- A personal list must never leak to another user.
- A note must never be rendered as HTML.

## Constraints

- `threat.Settings` is a map key in the live hub, so it must stay comparable. The lists travel as a pointer, `Settings.Lists *threat.Lists`, interned by content. Viewers with the same lists share one pointer, so they share one scoring.
- The threat package stays pure. It imports nothing from the project.
- The UI says "capsuleer", not "pilot". zKill links open by ID in a new tab.

## Approaches

1. **Apply the lists in the browser after scoring.** Cheap, but the verdict, group signal and alerts are computed on the server, so blues would still raise verdicts. Rejected.
2. **Store the lists in the scan service and look them up per card.** Every card scoring would query the lists for each viewer. It also cannot tell viewers apart once the hub has grouped them by Settings. Rejected.
3. **Carry the lists in Settings as an interned pointer, applied inside `threat.Evaluate`** (picked). The lists are loaded once per stream connect. The verdict, groups and alerts all follow from one place. Viewers with the same lists still share a scoring.

## Decided how

- **Storage.** New table `standings`:
  - `owner_user_id` is NULL for the server list and references `app_users` with ON DELETE CASCADE.
  - Other columns: `kind`, `entity_id`, `name`, `standing`, `level`, `note`, `added_by`, `created_at`.
  - The table has a unique key on (owner, kind, entity_id). Re-adding an entity updates it.
  - Limits: 2000 server entries and 500 per user.
- **API:**
  - `GET /api/standings` returns `{server, personal, can_edit_server}`.
  - `POST /api/standings` takes `{scope, kind, id?, name, standing, level, note}`. An id comes from a card. Otherwise the name is resolved.
  - `DELETE /api/standings/{scope}/{kind}/{id}`.
  - Every route needs lookup permission. Server scope also needs manage-users permission.
- **Live updates.** The hub gets `ListsChanged(userIDs)` and `ListsChangedAll()`. Both send a `lists_changed` event and close the pages. The page reconnects at once, and a refusal check based on the epoch covers the connect race.

## Left to the builder

The menu layout, the CSS, and the exact wording of empty states and errors.
