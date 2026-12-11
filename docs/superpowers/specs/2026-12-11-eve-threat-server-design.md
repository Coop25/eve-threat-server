# EVE Threat Server: design

Date: 2026-12-11
Status: draft for review (builder check done; owner answered live
re-scoring and public repo)

## Intent

A self-hosted web app that tells a player how safe the system they are in is
from gankers and hunters. You give it local (the pilot list from the in-game
Local channel), and in about a second it gives a verdict for the system and
the pilots driving it.

It replaces the GitHub Pages "EVE Local Threat Report" for the owner's corp.
That page has to ask zKillboard about every pilot on every scan, is limited to
a few months of history and around 50 zKill requests a minute, and can only
count kills, not judge what kind of threat a pilot is. This server keeps its
own year of killmails, fed live from zKillboard, so it can answer instantly
and score "is this pilot a hunter?" rather than "does this pilot have kills?".

Who uses it: the owner and their corp mates. They mostly paste local (or have
it sent from the desktop app eve-maj-preview) and check pilots. Access is
given by the owner, one Discord user ID at a time.

The GitHub Pages version stays up, unchanged, for people without an account.

## Goals

- A clear safety verdict for the system, with the pilots behind it, about one
  second after local arrives.
- Works anywhere in New Eden; the signals that matter change with the system's
  security (see Threat model).
- The most current data available: new kills are ingested from zKillboard's
  live feed within seconds of zKillboard publishing them.
- One year of killmail history.
- Access only for Discord users the owner (or another admin) has added by ID.
- The desktop app eve-maj-preview can send local to the server with a
  personal, revocable token, and the open page updates in place.
- Shared sessions that act as a group intel channel.
- Runs as one `docker compose` stack on the owner's home machine, reachable
  from anywhere through a Cloudflare Tunnel.

## Non-goals

- Pilot, corp or alliance detail pages or search. Clicking a pilot, corp or
  alliance opens its zKillboard page.
- Scan history. A session shows current intel only.
- A Discord bot, or Discord server (guild) membership checks.
- A self-service "request access" queue. Unknown users are told to send their
  Discord ID to an admin.
- Data older than one year.
- Any change to the GitHub Pages version.

## Anti-goals (would make it a failure even if it works)

- Breaking zKillboard's usage rules or getting the server's IP banned (see
  Constraints). A ban would cut off live data for everyone.
- Calling a system safe because data is missing. Missing or unresolved data
  must show as unknown, never as "0 kills, safe".
- Silent gaps: if live ingestion misses a period, it must be recorded and
  backfilled, and the admin page must show it, not pretend coverage is
  complete.
- Anyone without access seeing scan results, or a revoked token or removed
  user still working.

## Constraints

- **zKillboard R2Z2 rules** (from zKillboard's own client instructions,
  `setup/r2z2/AGENTS.md` in the zKillboard repo, and `public/llms.txt`):
  - Under 15 requests per second per IP across everything.
  - A descriptive `User-Agent` with a project URL. Use the repo URL. Do not
    put the owner's email in it.
  - Live feed: start from a saved checkpoint, or once from
    `/ephemeral/sequence.json` if there is none. Fetch
    `/ephemeral/{sequence}.json` in order. Fetch the pointer no more than
    once every few minutes.
  - On 404, wait at least 6 seconds and retry the same sequence. Repeated
    404s (more than about 11 a minute) can get the IP banned.
  - Upsert by `killmail_id`. Handle `sequence_updated` by refreshing that
    earlier file, separately from the forward checkpoint.
  - Live files are kept for at least 24 hours. An outage longer than that is a
    gap that must be backfilled from the daily archives.
  - Daily archives: `/history/totals.json`, `/history/{YYYYMMDD}.json`, and
    `/history/raw/{YYYYMMDD}.json` (full ESI killmails, no `zkb` metadata).
    Never overwrite live `zkb` data with an archive record.
  - Honor `Retry-After` on 429. Stop all requests on `403 ACCESS DENIED` and
    report it on the admin page. Never rotate IPs.
- **zKillboard query API** (`/api/kills/...`, used only for label
  enrichment): cache responses, space requests out, read JSON `error` fields
  even on 200, and stop on access blocks.
- **ESI**: follow CCP's error-limit headers. Use bulk endpoints
  (`/universe/ids/`, `/characters/affiliation/`, `/universe/names/`).
- **Stack**: follow the owner's existing MemeIndex pattern
  (`F:/GitHub/MemeIndex`): Go, Postgres 17, Discord OAuth, signed session
  cookies, super-admins in `.env`, an image published to GHCR, a
  `cloudflared` service in a `tunnel` compose profile, an optional LAN-only
  listener, SQL schema files applied at startup, and a TypeScript/JS frontend
  served by the Go app.
- **New repo**: `Coop25/eve-threat-server`, **public** (name is my call;
  public is the owner's call). Default branch `master`, SemVer tags. Being
  public lets the R2Z2 and zKill `User-Agent` carry a reachable project URL
  (`https://github.com/Coop25/eve-threat-server`) and keeps the GHCR image
  public, so the home machine pulls it without a registry login.

## Approaches considered

| | Approach | Trade-off |
|---|---|---|
| **A (chosen)** | One Go app container that serves the site and API, pushes live updates, follows the R2Z2 feed and runs backfill. Compose services: `postgres`, `app`, `cloudflared`. Per-kill rows are stored and scores computed on demand. | Fewest moving parts, same shape as MemeIndex. A redeploy pauses ingestion briefly, which is harmless because the feed resumes from its checkpoint (24h retention). |
| B | The same image run as two containers, one web and one ingester. | Isolates a heavy backfill or bad deploy, but adds a container plus cross-process notification. Only worth it on a weak box or with frequent redeploys. |
| C | Store daily per-pilot totals instead of per-kill rows. | Smaller and slightly faster, but loses system, victim ship and gang size per kill, which the hunter scoring needs. Adding a signal later would mean reprocessing the archives. Rejected. |

The owner picked **A**.

## Design

### Components (all in one Go binary)

1. **Web and API server**: pages, JSON API, Discord OAuth, admin panel.
2. **Live hub**: one SSE (server-sent events) stream per open page. A scan
   pushed to a session is broadcast to every page watching it. The hub also
   re-scores cards on screen when new kills arrive (see Live re-scoring).
3. **Live ingester**: follows R2Z2 as described in Constraints and keeps a
   durable checkpoint. When a checkpoint falls outside the 24h retention,
   it records a gap, restarts from the pointer, and queues the missing UTC
   dates for archive backfill.
4. **Archive backfill**: on first start, loads the last 365 days from
   `/history/raw/{YYYYMMDD}.json`, oldest first or newest first (builder's
   call). It is restartable and idempotent, tracks each day's status, and
   retries days that are not published yet. It also handles gap days from
   the ingester. It shares the same R2Z2 rate limiter as live ingestion.
   Large daily files are processed with bounded memory.
5. **Static data cache**: system security, constellation, region and stargate
   adjacency, plus ship type → group → category, loaded from ESI into Postgres
   on first start and refreshed occasionally. It is used for computed labels,
   ship classification and "nearby" (jump distance). The source is the
   builder's call: ESI, or EVE Ref's SDE export.
6. **Label enrichment** (see Labels): a background, rate-limited zKill API
   worker that upgrades approximate archive labels to exact ones for pilots
   who actually appear in scans.
7. **Retention job**: daily, deletes kills older than 365 days plus a small
   margin.

### Data model (Postgres)

Killmail data:

- `killmails`: `killmail_id` (PK), `hash`, `killmail_time`, `solar_system_id`,
  victim `character_id`, `corporation_id`, `alliance_id`, `ship_type_id`,
  `attacker_count`, `labels` (text[]), `npc`, `solo`, `awox`, `total_value`,
  `labels_source` (`live` | `archive` | `enriched`), `updated_at`.
- `killmail_attackers`: `killmail_id`, `character_id`, `corporation_id`,
  `alliance_id`, `ship_type_id`, `final_blow`. Player attackers only; NPC rows
  are dropped. Indexed on `(character_id, killmail_time)`,
  `(corporation_id, killmail_time)` and `(alliance_id, killmail_time)`. Time
  can be denormalized onto this table so a pilot's kills in a window are read
  from one index.
- Raw killmail JSON is not stored (my call, to save disk). Everything scoring
  needs is in the columns above. If a future signal needs more, the archives
  can be reprocessed.
- `ingest_state`: live checkpoint sequence, last success time, last error,
  and banned/paused flag.
- `ingest_gaps`: start/end time, detected at, resolved at.
- `backfill_days`: date, status (pending / done / unavailable / failed),
  attempts, killmail count, last attempt.
- Static data: `systems`, `stargates` (or an adjacency table),
  `ship_types` (type → group → category, name).
- Name cache: `characters` (`id`, `name`, `corporation_id`, `alliance_id`,
  `affiliation_checked_at`), and `entities` for corp and alliance names.

App data (users and permissions copied from MemeIndex's shape):

- `app_users`: as in MemeIndex (`user_id` = Discord ID, username, avatar,
  `session_version`, `last_active_at`), with the permissions `can_lookup` and
  `can_manage_users`.
- `app_user_readd_required`: as in MemeIndex. A removed user can only come
  back by an admin re-adding them.
- `api_tokens`: `id`, `user_id`, `name` (for example "Gaming PC"),
  `token_hash` (store only a hash; the token is shown once), `created_at`,
  `last_used_at`, `revoked_at`.
- `user_settings`: per-user filters (space filter, include structures,
  deployables and padding, kill and gank thresholds, time window, alert
  sound).
- `intel_sessions`: `id`, `owner_user_id`, `shared` (bool), `share_token`
  (unguessable, for the share link), `created_at`, `ended_at`. Each user has
  exactly one personal session, created on first use.
- `session_memberships`: `user_id`, `session_id`, `joined_at`. Each user's
  current session (personal or joined) is where their scans go.
- `scans`: `id`, `session_id`, `submitted_by`, `scanner_character` (optional),
  `solar_system_id` (optional), `pilot_names` (text[]), `source` (`paste` |
  `desktop`), `created_at`. Only the latest scan per system per session
  matters; older scans can be pruned after a day.

### Labels: exact versus approximate

zKillboard's labels feed the scoring: `ganked`, `padding`, `loc:*`, `cat:*`,
`solo`, and gang size `#:*`.

- **Live kills** carry zKill's exact `zkb` (labels, solo, npc, awox, value).
  Stored as `labels_source = live`.
- **Archive kills** have no `zkb`. Compute what can be computed exactly:
  - `loc:` from system security,
  - `cat:` from the victim ship's category,
  - solo and gang size from the attacker count,
  - npc from whether there are no player attackers.

  `ganked` and `padding` are zKill heuristics, so they get the builder's best
  approximation:
  - **ganked:** highsec, and the attackers lost their ships to CONCORD soon
    after.
  - **padding:** a cheap or worthless victim ship, or a known padding
    pattern.

  Stored as `labels_source = archive`. Validate both approximations against
  live data (where both are known) and report the match rate on the admin
  page.
- **Enrichment.** When a scan includes a pilot whose kills in the window still
  include `archive` labels, queue that pilot. The worker fetches the
  affected months from zKill's `/api/kills/characterID/{id}/year/{y}/month/{m}/`
  (up to 200 per page), copies zKill's labels onto those killmails, and marks
  them `enriched`. It is limited to a conservative rate and never blocks a
  scan; the page updates over SSE when better data arrives. Over 12 months
  the approximate data ages out anyway.
- Never downgrade: an archive record must not overwrite `live` or `enriched`
  labels.

### Threat model

The verdict answers one question: is this system relatively safe from
gankers and from players who hunt others?

**Per pilot**, over the user's time window (7d / 30d / 90d / 1y, default 90d):

- **Kills on PvE targets**: victims in mining barges and exhumers,
  industrials, freighters, and ratting or mission ships (by ship group).
  These weigh more than kills on PvP ships.
- **Gang size**: solo and small-gang kills (zKill's `#:1` to `#:5`) weigh
  more than large fleet kills (`#:100+`), which barely count.
- **Ganks**: kills labelled `ganked`, and use of gank ships (Catalyst,
  Talos, Tornado and similar, by ship group or type).
- **Hunting ships**: kills made in covert ops, stealth bombers, force recons
  and other cloaky hunting hulls (by ship group).
- **Recency and proximity**: kills in the last 24–48h, and kills in this
  system or within a few jumps of it, weigh most. This needs the current
  system, which comes from eve-maj-preview or a manual system picker.
- **Corp and alliance context**: as on the current page, members of the same
  corp or alliance in local together count as a "possible fleet", and the
  group's own recent activity adds weight.

**Per system:** the verdict combines the pilots' scores with the system's
security:

- **Highsec:** gank signals dominate.
- **Lowsec, nullsec, wormholes:** hunting signals dominate (PvE victims,
  solo or small gang, cloaky hulls, recent nearby kills).
- **Unknown system:** score both ways and take the worse.

Verdict levels (wording is the builder's call within this spirit): "Looks
quiet", "Caution", "Danger", each with the pilots that caused it.

Pilots whose names don't resolve, or who exist but have zero kills in the
data, are shown as such. Zero kills is a real answer only because the database
covers the whole window. If ingestion has an open gap inside the window, the
verdict says so.

Exact weights are left to the builder, with these requirements: each pilot
row and the verdict carry a short plain-language reason ("solo kills on 4
Retrievers in the last 2 days, 1 jump away"). The scoring lives in one place
with unit tests. Thresholds the user can set today stay settable.

### Scan flow

1. Input arrives as text from the paste box or from the desktop endpoint.
2. Parse pilot names, one per line, trimmed and de-duplicated. Reject input
   over a sane limit (for example 1000 lines).
3. Resolve names to IDs: the name cache first, then ESI `/universe/ids/` in
   bulk for misses. Refresh corp and alliance through
   `/characters/affiliation/` if older than about an hour.
4. Query attacker rows for those character IDs in the window, joined to
   `killmails`. Also query recent activity for their corps and alliances.
5. Score, build the verdict, store the scan in the user's current session,
   and broadcast to that session's open pages.

Target: about 1 second end to end for 100 pilots with warm caches.

### Sessions and group intel channels

- Each user has a personal session. Their desktop app and paste box feed
  their **current** session: personal by default, or a channel they have
  joined.
- Channels are separate from personal sessions (my call):
  - **Share** creates a new channel (`intel_sessions` row with
    `shared = true`), starting with the cards from the owner's personal
    session, and moves the owner into it.
  - The owner's personal session stays theirs and private.
  - Share is offered only from your personal session.
  - A user owns at most one channel at a time.
- The channel's link is built from `share_token`. Only signed-in users with
  `can_lookup` can open it.
- Opening the link joins the channel: you see it live, and your scans now go
  to it. The page always shows which session you are in. **Leave** returns
  you to your personal session.
- **Anyone in a channel can push scans to it.**
- The channel shows **one card per system**: the latest scan for each system
  it has heard from, newest first. Each card is labelled "scanned by
  <user/character> · <system> · <age>" and has its own verdict and rows.
  Scans with no system go on an "unknown system" card.
- A system's card fades out after about 15 minutes without a new scan (my
  call; configurable).
- Each viewer sees scores with their own filters and time window. The
  verdict is computed per viewer.
- The owner can see who is in the channel and end it, which moves everyone
  (the owner included) back to their personal sessions and invalidates the
  link. If the owner leaves without ending it, the channel keeps running for
  the others until the owner ends it or the owner's access is removed.
- Removing a user's access removes them from all channels.

### Live re-scoring (owner's call: cards update on their own)

A card on screen must change without a new scan when a pilot on it gets a
new kill. Example: Bob is on the Tama card, kills a Retriever one jump away 30
seconds after the scan, and the card turns Danger by itself.

- The hub keeps an in-memory index of what is on screen. For each live card
  (session + system) it records the character, corporation and alliance IDs
  on it, and which open pages (each with its own user, filters and window)
  are watching.
- When the ingester commits a killmail (live, or a `sequence_updated`
  refresh), it hands the hub the attacker character, corp and alliance IDs.
  The hub finds the affected cards and re-scores them for each watching
  viewer.
- Re-scoring is debounced per card (for example at most once every 2
  seconds) so a big fight doesn't cause a flood. Only cards whose verdict or
  rows changed are pushed.
- When a re-score raises the verdict (for example Caution → Danger), the row
  that changed is highlighted, the tab title updates, and the alert sound
  plays if enabled, as for a new scan.
- Enrichment upgrades go through the same path.
- Cards that have faded out (15 minutes without a scan) drop out of the
  index. Archive backfill does not trigger re-scoring; it is old data.

### Desktop endpoint (contract for eve-maj-preview)

The address is shown on the user's profile page so it can be pasted into
eve-maj-preview. It is never built into the app.

```
POST /api/v1/scans
Authorization: Bearer <token>
Content-Type: application/json

{
  "text": "<raw clipboard text>",          // required; server parses names
  "system": "Tama",                         // optional; name or ID
  "character": "Scanner Name",              // optional; which of your characters copied it
  "client": "eve-maj-preview/1.2.0"         // optional
}
```

Responses:

- `200 {"delivered": true,  "url": "...", "session": "..."}`: at least one of
  this user's pages for that session is open and was updated. The app does
  not open a browser.
- `200 {"delivered": false, "url": "...", "session": "..."}`: no page is
  open. The app opens `url`.
- `401`: token missing, invalid or revoked. The app shows a tray
  notification.
- `403`: the user has lost access.
- `413` / `422`: input too large or no names found.
- `429`: per-token rate limit (for example 1 scan per second, burst of 5),
  with `Retry-After`.

Tokens:
- Created on the profile page and shown in full once.
- Stored as a hash.
- Named, with "last used" shown.
- Revocable by the user, and by an admin from the admin panel.
- All of a user's tokens die when the user is removed.

### Auth and access (MemeIndex pattern)

- Discord OAuth login, signed session cookies, and `session_version`, so
  permission changes and removals take effect on the next request.
- Super-admins come from `.env` (`*_SUPER_ADMIN_USER_IDS`) and can never be
  locked out.
- **Admins add users by Discord user ID** in the admin panel, ticking "can
  look up" (and optionally "can manage users") at the same time. The user has
  access on their first sign-in.
- A signed-in Discord user who has not been added sees an "access needed"
  page that shows their Discord user ID with a copy button, so they can send
  it to an admin. There is no request queue.
- Removing a user puts them on `app_user_readd_required`, kills their tokens
  and channel memberships, and invalidates their sessions.

### Pages

1. **Main (scan) screen**:
   ```
   ┌──────────────────────────────────────────────────────────────┐
   │ Session: Personal ▾   [Share]            Window: 90d ▾  ⚙    │
   ├──────────────────────────────────────────────────────────────┤
   │ TAMA (0.3 lowsec) · scanned by you · 12s ago                 │
   │ ██ DANGER: 2 likely hunters                                  │
   │   Bob Hunter: solo kills on 4 Retrievers, last 2d, 1 jump    │
   │   Cloaky Carl: stealth bomber kills, 8 in last 7d            │
   ├──────────────────────────────────────────────────────────────┤
   │ Pilot         Corp / Alliance        Kills Ganks Last  Threat│
   │ Bob Hunter    Hunters Inc / ...        23     0   2d   HIGH  │
   │ ...                                                          │
   ├──────────────────────────────────────────────────────────────┤
   │ [ paste local here ]                                         │
   └──────────────────────────────────────────────────────────────┘
   ```
   - In a channel with several systems, each system is its own card,
     newest first.
   - Pilot, corp and alliance names link to zKillboard.
   - The tab title shows the worst verdict (for example `⚠ 2 HIGH · Tama`).
   - An optional sound plays on a new Danger verdict.
   - A manual system picker covers pastes without a system.
2. **Profile**: desktop endpoint URL with copy button, tokens (create, name,
   last used, revoke), and personal filter defaults.
3. **Admin** (`can_manage_users`):
   - **Users:** add by Discord ID, permission toggles, last active, remove,
     and each user's tokens with revoke.
   - **Channels:** active channels, with the ability to end any of them.
   - **Data health:** live feed lag (now minus the newest ingested killmail
     time), checkpoint, open gaps, backfill progress by day, approximate-label
     match rate, enrichment queue, and a ban/pause flag with its reason.

The visual design is the builder's call, but it should read at a glance
on a second monitor. The current Pages UI is a reference, not a constraint.

### Deployment

- Compose services: `postgres` (17, named volume), `app` (GHCR image,
  healthcheck on `/healthz`), and `cloudflared` (in the `tunnel` profile,
  `CLOUDFLARE_TUNNEL_TOKEN` from `.env`).
- There is an optional LAN listener, as in MemeIndex.
- `.env.example` documents:
  - the Discord client ID, secret and redirect URL,
  - the session secret,
  - super-admin IDs,
  - the public base URL (used for share links and the endpoint shown on the
    profile page),
  - the database URL,
  - the R2Z2 and zKill User-Agent (project URL),
  - backfill days (default 365) and retention days,
  - ingest enable/disable switches.
- Disk: roughly 10–20GB for a year with indexes (an estimate; the builder
  should measure after backfilling a month and record the real figure in
  the README).
- The first start runs backfill in the background. The site works
  immediately, with the admin page showing progress, and the verdict
  mentions incomplete coverage until the window is covered.

### Testing

- Ingester: the zKillboard-listed cases, with mocked HTTP:
  - starting without a checkpoint,
  - resuming from a checkpoint,
  - a 404 waits at least 6s and retries,
  - backoff on repeated 404s,
  - the pointer is checked at most once every few minutes,
  - a 403 stops ingestion,
  - upserts and `sequence_updated` refreshes,
  - gap detection past 24h.
- Backfill: restartable, idempotent, unpublished days retried, no downgrade
  of live labels.
- Scoring: table-driven tests for each signal and for the
  highsec / low-null-WH / unknown-system weighting.
- Auth and tokens: add by ID, removal and re-add, token revoke, a removed
  user's tokens fail, and share links refuse users without access.
- Sessions: multi-system cards, fade-out, ending a channel, and scans routed
  to the current session.

## Left to the builder

- Exact scoring weights and verdict thresholds, within the Threat model and
  its explanation requirement.
- The `ganked` and `padding` approximations for archive kills, validated
  against live data.
- Static data source (ESI or EVE Ref SDE) and refresh cadence.
- Backfill order, and whether to backfill newest-first so the default 90-day
  window fills soonest.
- Visual design of the pages.
- Package layout, reusing MemeIndex's auth, user store, schema-apply and
  config code where practical.

## Follow-on project: eve-maj-preview integration

This is a separate, smaller design, done after the server against the
contract above, in the owner's fork `Coop25/eve-maj-preview` (Zig, Windows).
Agreed behavior:

- New settings: threat server endpoint URL, token, and a "watch clipboard"
  toggle.
- With watching on, listen for clipboard changes. If the text contains the
  name of any currently logged-in EVE character (the app already tracks each
  client's `character_name`), treat it as local and send it to the endpoint,
  with the current system and that character.
- Skip identical text sent within a short time.
- If `delivered` is false, open the returned URL. Show a tray notification
  on success and on a `401`.
- The existing aDashboard upload hotkey is unchanged. A manual "send to threat
  server" hotkey would be a natural extra.

## Open items for the owner

- The home machine's OS, RAM and free disk. The compose stack itself is
  OS-agnostic. This only changes the plan if disk is tight or Docker runs on
  Windows (slow bind-mount I/O): use named volumes for Postgres either way.
- The public hostname for the Cloudflare Tunnel.
