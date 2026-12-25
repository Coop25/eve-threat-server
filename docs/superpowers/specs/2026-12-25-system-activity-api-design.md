# Kill activity for other tools: design

Date: 2026-12-25
Status: approved in conversation, then revised after a review by Claude and Codex
(see Review), and corrected after the final review (see Changes after the final
review). The owner chose one token per group, and
token permissions picked on the Profile page behind an admin-granted permission.
Source: "Kill data for Scanning Buddy: a proposal for eve-threat-server" (2026-12-24)

## Why

Scanning Buddy, a self-hosted wormhole chain mapper for one small group, wants
kill counts for the systems near its users, for a risk panel and voice callouts.
This server already stores those kills, wormholes included. It must be able to
share them without weakening who can do what here, slowing scans, or letting
another tool say "quiet" when this server's data is incomplete.

**Non-goals:** top corporations and alliances; a live stream; windows
other than 7 days; changes to the threat score.

**Would make it a failure:** existing desktop tokens gaining read access; a read
token reaching scans, channels or lists; scans slowing down; a false "quiet".

## Approaches

- **Token permissions on the existing tokens (chosen).** One token form and one
  revoke list. Each token says what it may do.
- A separate token type made on the Admin page: the first proposal. Replaced by
  the owner's choice of the Profile page.
- Any desktop token may read (the original proposal): rejected, since every
  token already handed out would gain access.
- Tokens on the existing map routes: about 50 calls per refresh, and the other
  tool would have to copy our classification.

## Who can do what

- New user permission `can_read_api`, off for everyone. A user manager switches
  it on in the Admin page's users table. Super-admins always have it.
- Adding or re-adding a user leaves it off. Merging linked accounts combines it,
  like the other permissions.
- Each token has two permissions: **Send scans** (`can_scan`, on by default) and
  **Read kill activity** (`can_read_kills`, off by default). At least one is on.
- The Profile page shows the two choices only to users with `can_read_api`.
  Everyone else sees today's form and gets a scan-only token. The server
  enforces this too: hiding the choices is not the protection.
- The Profile page shows the kill activity address, with a Copy button, to users with
  `can_read_api`, next to the desktop app endpoint. The panel that shows a new token
  once also shows the address for each thing that token can do.
- Existing tokens become scan-only.
- A token that cannot send scans starts with `etsr_` instead of `ets_`. Versions of
  the server from before this change check only the token, not its permissions;
  they refuse the new prefix, so a rollback cannot turn a read-only token into
  one that sends scans.
- Reading needs all of: a live token with `can_read_kills`, an owner with lookup
  access, and an owner with `can_read_api`. All are checked on every request, so
  revoking the token or either permission works at once. Switching `can_read_api`
  off leaves the token's scan permission working.
- That switch **suspends** reading. Granting it again, or merging the account into
  one that has it, brings the owner's unrevoked tokens back. Revoking a token is
  permanent, and so is removing the user. The docs and the Admin page say so.
- One token may serve a whole group. For one, untick Send scans.
  People never added here then see this kill data through the other tool, and are
  cut off together.

## The endpoint

`POST /api/v1/systems/activity`, `Authorization: Bearer <token>`, body
`{"systems": [31000123, 30002813], "window_hours": 168}`.

- 1 to 200 systems, counted before duplicates are merged, each from 1 to 2147483647.
  `window_hours` may be left out or `null`; any value other than 168 is refused.
  Body at most 8 KiB, one JSON object and nothing after it.

```json
{"generated_at": "2026-12-23T20:00:00Z", "window_hours": 168,
 "coverage": {"complete": true, "live": true, "caught_up_at": "2026-12-23T19:58:30Z"},
 "systems": [{
   "system_id": 31000123, "known": true,
   "kills": {"last_1h": {"ships": 1, "pods": 0}, "last_24h": {"ships": 2, "pods": 1}, "last_7d": {"ships": 2, "pods": 1}},
   "categories": {"hunter": 1, "pve_victim": 1, "fleet": 0, "gank": 0, "structure": 0, "other": 0, "unclassified": 0},
   "gang_sizes": {"solo": 1, "small": 1, "medium": 0, "large": 0},
   "last_kill_at": "2026-12-23T19:30:00Z",
   "kills_by_hour": [0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0],
   "top_attacker_ships": [{"kind": "ship_group", "id": 834, "name": "Stealth Bomber", "count": 2}],
   "recent_kills": [
     {"killmail_id": 2, "at": "2026-12-23T19:30:00Z", "victim_ship_type_id": 11192, "victim_ship_name": "Buzzard",
      "attacker_count": 2, "attacker_corp_id": 1, "attacker_alliance_id": 0, "category": "hunter"},
     {"killmail_id": 1, "at": "2026-12-23T08:05:00Z", "victim_ship_type_id": 17480, "victim_ship_name": "Procurer",
      "attacker_count": 1, "attacker_corp_id": 1, "attacker_alliance_id": 0, "category": "pve_victim"}]
 }]}
```

- Every requested system is listed, in the order asked, quiet ones with zeros
  and `last_kill_at: null`. `known` is false for an ID not in the static data.
- NPC kills, padding and deployables never count. `ships` leaves out pods and
  structures. Categories, gang sizes, hours and recent kills leave out pods only.
  `last_kill_at` is the newest of all that count.
- Gang sizes count capsuleers: 1, 2-5, 6-15, 16+. A kill with none recorded is in
  no gang size.
- `recent_kills`: up to 5, newest first. The attacker corporation and alliance
  are the final blow's, 0 when an NPC had it.
- `top_attacker_ships`: up to 5 ship groups by how many of the 7 days' kills had a
  capsuleer flying one, most first, then by name. Counted per kill, not per
  attacker. Pods as victims or attackers, and unknown ship types, are left out.
- `coverage.complete` is false when any part of the 7 days may be missing, or when
  `live` is false.
- `coverage.live` is true when the live feed was at its head in the last 5 minutes
  (it is stamped about every 3, or every 5 in a quiet spell) and is neither off nor banned. `caught_up_at` is
  that moment, or null: kills after it may not be here yet. A 404 on the next feed
  file means the head only within 15 minutes of the last kill. After that the
  feed's sequence pointer has to agree, on every stamp. Once the pointer has
  shown that a file is missing, only reading on or gap recovery makes it live. A
  restart forgets this and asks the pointer again.
- Kills, system data and coverage are read in one database snapshot, so a backfill
  finishing halfway cannot make an empty answer look complete.
- Coverage is about the kills zKillboard published. It never means a system is safe.

**Category** of a whole kill, first match wins. The breakdown's categories judge
one capsuleer's part in a kill, so they cannot be reused as they are; the ship
lists are.

1. `unclassified`: the victim's ship type is not in the static data yet. It counts
   as a ship, so an unknown kill is never hidden
2. `structure`: the victim is in EVE category 65 (Structure), 46 (Orbitals: customs
   offices), 23 (Starbase) or 40 (Sovereignty Structures). Other pages keep their
   own rule, category 65 only
3. `gank`: labelled `ganked`
4. `fleet`: 50+ attackers
5. `other`: highsec, and the victim flew a gank ship (anti-ganking)
6. `pve_victim`: a PvE ship killed by at most 9
7. `hunter`: any attacker flew a hunter hull
8. `other`

Attacker counts here are the killmail's own, not the gang labels.

## Errors

| Status | When |
|---|---|
| 401 | token missing, wrong or revoked |
| 403 | the owner lost access, or the token or its owner may not read kills |
| 413 / 415 / 400 | body too large / not JSON content type / malformed |
| 422 | no systems, more than 200, an ID outside 1 to 2147483647, or another window |
| 429 | over the rate limit, with `Retry-After` |
| 503 | took over 4 seconds, or Postgres stopped the query at its own 4-second limit, or the static data has not loaded yet, with `Retry-After: 5`; or the token check failed |
| 500 | database error. A failed coverage check is an error, never "complete" |

A read-only token sent to `POST /api/v1/scans` gets 403.

## Protecting the server

- New index on kills by system and time. It is built once at startup, before
  ingest, so the first start after the update takes longer. The app's health check
  allows 10 minutes for it (today about 2), or Docker could give up on the app and
  not start the tunnel.
- Its own rate limit per token: burst 5, 1 per second. It shares nothing with
  the scan limit.
- At most 2 of these queries at once, and 1 per owner, so one group cannot hold
  both. The 4 seconds cover reading the body, waiting and the query.
- Postgres stops each statement after 4 seconds too, in case the cancel request
  does not reach it. The query uses no parallel workers, so one read takes one CPU.
- The connection pool has at least 8 connections, unless the database URL sets
  `pool_max_conns`, so two reads never hold more than a quarter of it.
- Database only: a request never causes a zKillboard or ESI call.
- No cross-origin exemption: a server sends no `Origin`, and browsers stay out.

## Privacy

This server never logs or stores the systems asked about. Database errors are
logged by their code only, since their text can repeat the values. Only the token's
"last used" time is kept, as today. The promise covers this app and the Postgres
settings in our compose file, not logging someone adds to Postgres or a proxy.
Through the tunnel, Cloudflare handles the traffic.

Accepted: scanning a capsuleer can correct the labels on their old kills, so someone
polling could see an old kill change category. It does not say who scanned or why.

## What Scanning Buddy must do

- **Not say "quiet" when `coverage.complete` is false, or claim nothing is
  happening now when `coverage.live` is false.** The same goes for a system with
  `known` false, and for a failed or old answer. Required before we give them a token.
- **Not hide kills it knows of.** A fresh answer with kills for a known system that
  is incomplete or not live is shown as "active, at least N".
- Refuse an answer with a field missing, or with a system missing, repeated or not
  asked for: read carelessly, each of those can look like "quiet".
- Expect fleet to mean 50+, and quiet systems to be listed.
- Keep the token on their server, and follow `Retry-After`.

## Documentation

`docs/activity-api.md` is the integration guide, public on GitHub. A developer, or
their Claude, must be able to integrate from that one page without reading this
repository or asking us. A test decodes its example answer, so it cannot drift from
the code. The Profile page links to it beside the address.

## Changes after the final review

Decided on 2026-12-25, after a review of the whole branch:

- **Structures** are four EVE categories here, not only 65. Customs offices,
  starbases and sovereignty structures were counted as ships before.
- **System IDs** too big for 32 bits get 422, like those below 1, instead of 400.
- **Load** is bounded in Postgres too. Measured with 2 CPUs, 4 GB, 4.6 million kills
  and realistic fleets: 0.8 s warm for the 200 busiest systems, alone or two at
  once. Parallel workers saved nothing measurable, and when forced they slowed
  scans more, so they are off. With nothing cached a read takes 9 to 10 s, and the
  third try succeeds.
- **`live` after 15 quiet minutes** needs the sequence pointer. Before, any 404 for
  up to 24 hours counted as the head, so a skipped file would have read as live.
  Two costs. The pointer may be read once in 5 minutes, so in a quiet spell a stamp
  comes about every 5 minutes and `live` can be false for a moment before each. And
  the pointer moves about every 51 kills, so a skipped file goes unnoticed until
  then.
- **"At least N"**: the first guide hid known kills when coverage was incomplete.
- The example answer contradicted itself and is corrected.

## Review

Reviewed on 2026-12-25 by Claude and by Codex, separately, before any code. Raised
and not adopted:

- **Checking the session again while a token is created**, for someone removed and
  re-added while their request is still arriving. Every permission is checked when
  the token is used, so it could do nothing the re-added user may not.
- **Limiting requests before the token check.** Scans work this way today; a check
  is one indexed lookup. Worth its own change if it is ever abused.
- **A gap that ended earlier on the first day of the window** can make that day read
  as incomplete. It errs towards "incomplete", so it stays.
- **Knowing at once when the live feed fails.** `caught_up_at` and the 5-minute limit
  bound it instead.
