# eve-threat-server

Self-hosted EVE Online local threat assessment: a year of zKillboard killmails kept current from the live feed, a live safety verdict for local, Discord-gated access.

Design: [docs/superpowers/specs/2026-12-11-eve-threat-server-design.md](docs/superpowers/specs/2026-12-11-eve-threat-server-design.md)
Plan: [docs/superpowers/plans/2026-12-11-eve-threat-server.md](docs/superpowers/plans/2026-12-11-eve-threat-server.md)

## Running it

The app ships as a Docker image, `ghcr.io/coop25/eve-threat-server` (`latest`
follows `master`; each release also has its own `vX.Y.Z` tag). The compose
file runs it with Postgres 17 and, optionally, Cloudflare Tunnel. It pins the
compose project name to `eve-threat-server` and names its database volume
`eve-threat-server-db` explicitly, so neither collides with another stack's
`postgres` service or volume on the same host (for example in Arcane or
Portainer), even if the tool passes its own project name. Still deploy it as
its own project in such tools.

```sh
cp .env.example .env    # then fill it in (see below)
docker compose up -d    # Postgres + app + Cloudflare Tunnel
```

The stack publishes **no host ports**: cloudflared reaches the app inside the
stack at `http://app:8080`, so it never clashes with other stacks using 8080 on
the same machine. For direct access without the tunnel (local testing, or the
LAN listener below), add the optional ports file:

```sh
docker compose -f docker-compose.yml -f docker-compose.ports.yml up -d
# app on http://localhost:${ETS_HOST_PORT:-8080}
```

In a UI such as Arcane or Portainer, paste the `ports:` lines from
`docker-compose.ports.yml` into the `app` service instead, with host ports that
are free on that machine.

`.env.example` documents every setting. At minimum set `ETS_SESSION_SECRET`
(`openssl rand -hex 32`), `POSTGRES_PASSWORD`, `ETS_PUBLIC_BASE_URL`, the
Discord settings below and your own Discord user ID in
`ETS_SUPER_ADMIN_USER_IDS`. Health check: `GET /healthz`.

### 1. Discord application

Login is Discord OAuth (scope `identify` only).

1. Create an application at <https://discord.com/developers/applications>.
2. Under **OAuth2**, copy the client ID and client secret into
   `ETS_DISCORD_CLIENT_ID` and `ETS_DISCORD_CLIENT_SECRET`.
3. Add the redirect `<ETS_PUBLIC_BASE_URL>/auth/callback`, for example
   `https://threat.example.com/auth/callback`. That is the default redirect;
   set `ETS_DISCORD_REDIRECT_URL` only if it must be something else, and then
   register exactly that value.
4. If you use the LAN listener (below), also register
   `http://<lan-ip>:8081/auth/callback` for each address you browse to.

Behind HTTPS (the tunnel) set `ETS_COOKIE_SECURE=true`.

### EVE Online application (optional)

EVE Online login (SSO) is a second way in, next to Discord. It asks for no
scopes: it only learns which capsuleer signed in.

1. Create an application at <https://developers.eveonline.com> with the
   connection type **Authentication Only**.
2. Copy the client ID and secret into `ETS_EVE_CLIENT_ID` and
   `ETS_EVE_CLIENT_SECRET`.
3. Add the callback `<ETS_PUBLIC_BASE_URL>/auth/eve/callback`. That is the
   default; set `ETS_EVE_REDIRECT_URL` only if it must be something else, and
   then register exactly that value.
4. EVE accepts plain `http` callbacks only for `localhost`, so the LAN
   listener (below) offers EVE login only when opened as
   `http://localhost:8081`, and then only with a second EVE application whose
   callback is `http://localhost:8081/auth/eve/callback`. Opened by any other
   address it offers Discord alone.

With both Discord and EVE configured, `/auth/login` shows a choice of the two;
with only one, it goes straight to it. EVE capsuleers are identified as
`eve:<characterID>` and are added by an admin like Discord users: a capsuleer
who signs in before being added sees their `eve:<characterID>` on the
access-needed page to send to an admin.

### 2. Cloudflare Tunnel

1. In Cloudflare Zero Trust, **Networks → Tunnels**, create a tunnel
   (cloudflared, remotely managed) and copy its token into
   `CLOUDFLARE_TUNNEL_TOKEN`.
2. Add a public hostname (e.g. `threat.example.com`) whose service is
   **`http://app:8080`**: cloudflared runs inside the compose network and
   reaches the app by its service name.
3. Start with `docker compose up -d`. cloudflared always starts with the
   stack and waits for the app's health check. Without a valid
   `CLOUDFLARE_TUNNEL_TOKEN` it keeps restarting; if you don't use the tunnel
   at all, start the stack with `--scale cloudflared=0`.

Login is rate limited per client IP. Behind the tunnel every request arrives
from cloudflared, so `ETS_TRUSTED_PROXIES` defaults to
`127.0.0.0/8,::1/128,cloudflared`: loopback plus the compose `cloudflared`
service, which is found by name (hostname entries are looked up again every
30 s, so a recreated container is picked up) and needs no fixed address or
subnet. `ETS_CLIENT_IP_HEADER` left blank means `CF-Connecting-IP`. The header
is believed only from the listed proxies, so a client cannot choose its own
bucket. Entries may be CIDR ranges, single addresses or hostnames; an invalid
entry stops startup. Never list a range that direct visitors connect from,
such as your LAN or the Docker gateway.

### LAN listener (optional)

`ETS_LOCAL_ADDR=:8081` adds a second listener for direct access from your
own network. Publish it with `docker-compose.ports.yml` (host port
`ETS_LOCAL_HOST_PORT`, default 8081). Only on that listener are cookies sent without `Secure`, is the Discord
redirect built from the address you browsed to, and are proxy headers
ignored. EVE login appears there only when you browse to it as `localhost`
(see above). It speaks plain HTTP: never port-forward it or put it behind a
proxy.

### 3. First start: backfill

On first start the app:

- loads EVE Ref static data (systems, ship types)
  and reloads it daily. Until the first load succeeds, scans cannot name
  systems and backfill waits; the log says so and it retries every 5 minutes.
- follows the R2Z2 live feed from the current sequence.
- backfills the last `ETS_BACKFILL_DAYS` (365) days from the R2Z2 daily
  archives in the background, one day file at a time at no more than
  `ETS_R2Z2_RPS` requests per second. One day of archive took under 2 minutes
  at the default 4 requests per second, so a full year should take on the order
  of hours (about 12 hours at most, likely less; bandwidth and disk matter); the
  admin page's data health panel shows progress by day. After that it re-checks
  hourly for new days.
- keeps the corporations and alliances of capsuleers it has seen in scans
  fresh, in waves: after a random 5 to 20 minutes
  (`ETS_AFFILIATION_WAIT_MIN`, `ETS_AFFILIATION_WAIT_MAX`), if any
  capsuleer's data is over 6 hours old (`ETS_AFFILIATION_REFRESH_AFTER`), one
  ESI call checks the 1000 (`ETS_AFFILIATION_BATCH`) checked longest ago: the
  overdue ones first, then the next oldest to fill the call. Data under an
  hour old (from a scan, a killmail or a wave) is never asked for again, and
  no wave runs at startup. Scans use the cached corporations and alliances as
  they are and call ESI only for new names, so this refresh is what keeps
  known capsuleers' affiliations current. The defaults check about 4,800 capsuleers an hour: up to about
  29,000 go round every 6 hours, 50,000 in about 10 hours.
  `ETS_AFFILIATION_REFRESH=false` turns it off.

The site works immediately. Until the window is covered, verdicts say that
coverage is incomplete rather than calling a system safe. Days after the live
feed first started count as covered by it; earlier days need the backfill.
The live feed itself counts as current only while it keeps reaching the head
of the feed: if it falls more than 10 minutes behind (catching up after a
restart, R2Z2 errors, a ban) or `ETS_INGEST_LIVE=false`, verdicts warn too.

Kills older than `ETS_RETENTION_DAYS` plus 7 days are deleted daily, and
submitted scans after 24 hours.

### 4. Adding users

Nobody gets in without being added (super-admins from
`ETS_SUPER_ADMIN_USER_IDS` always have access).

1. The new user signs in with Discord or EVE Online. They land on the
   **access needed** page, which shows their Discord user ID, or
   `eve:<characterID>` for an EVE capsuleer.
2. They send you that ID (or you copy it in Discord with developer mode on:
   right-click the user, **Copy User ID**).
3. On the **Admin** page, under **Add a user**, enter the ID with **Can look
   up** (and **Can manage users** for other admins).
4. They sign in again and have access.

Removing a user signs them out everywhere, revokes their tokens, ends
channels they own and closes their open pages; they must be added again to
return.

#### Linked logins

A user with access can tie their Discord account and any number of EVE
characters to one account from **Profile → Linked logins**: **Link Discord**
or **Link EVE character** runs that provider's sign-in, and the login is
added to the account they are signed in to. After that, signing in with any
of the account's logins opens the same account, with the same permissions,
settings, blue and watch list, intel and tokens. Linking uses the
redirect URLs already registered with Discord and EVE; there is nothing new
to set up.

If the login being linked already has its own account here, that account is
merged in: permissions are combined, the current account's settings are kept
(the other's are used if it had none), lists, tokens, linked logins and
personal intel move across, and an open channel moves too unless the
current account already owns one (then it is ended). A login an admin
removed cannot be linked; add it again first. Admins see each account's
linked logins on the **Admin** page and can unlink them there.
`ETS_SUPER_ADMIN_USER_IDS` may name any login of an account.

### 5. Desktop endpoint (eve-maj-preview)

Each user sets up their own desktop app:

1. Open **Profile**. Copy the **Desktop app endpoint**
   (`<ETS_PUBLIC_BASE_URL>/api/v1/scans`).
2. Under **Tokens**, create a token, give it a name (e.g. the machine), and copy it; it is shown
   only once. If the form asks what the token can do, leave **Send scans**
   ticked. For a token another tool reads kills with, see
   [Kill activity for other tools](#kill-activity-for-other-tools).
3. Paste both into eve-maj-preview's threat server settings.

Writing your own client? The full contract, with every response code, the
limits and curl, PowerShell and Python examples, is in
[docs/desktop-api.md](docs/desktop-api.md).

The endpoint takes `POST /api/v1/scans` with `Authorization: Bearer <token>`
and `{"text": "...", "system": "Tama"}` (`system` is optional: a name or a
solar system ID); the card appears on that user's open page. A `200` answers
`{"delivered": bool, "url": "...", "session": "...", "system_resolved": bool}`:
`delivered` says whether one of the user's pages was open, and
`system_resolved` is `false` when a `system` was sent but not recognised. The
scan is still accepted then, scored as an unknown system (both ways, the worse
verdict wins). A `422` means no capsuleer names were found (or the body is not
valid JSON). Tokens are limited to 1 scan per second (burst 5) and can be
revoked on the profile page or by an admin.

### Kill activity for other tools

Another tool, such as a wormhole chain mapper, can read the last 7 days of kills
by system. Give its developer, or their AI agent,
[docs/activity-api.md](docs/activity-api.md): it is all they need.

1. On the **Admin** page, switch on **Kill activity** for the user who will own
   the token. They need **Look up** too. Kill activity is off for everyone until
   you switch it on; super-admins always have it.
2. That user opens **Profile → Tokens**, enters a name, **unticks Send scans**,
   ticks **Read kill activity** and creates the token.
3. They give the tool the token and the **Kill activity endpoint** address from
   the same page.

- **One token serves a whole group.** Everyone who uses the tool sees this kill
  data, also people you never added here. Revoking the token cuts them all off.
- **Switching the permission off only pauses reading.** Switching it on again, or
  merging the account into one that has it, brings the tokens back. To end it for
  good, revoke the token or remove the user.
- **Privacy:** this app does not log or store which systems were asked for. Extra
  logging you add to Postgres or a proxy could.

**The first start after updating** builds an index before the site answers. On a
test database of 4.6 million generated kills it took about 30 seconds and 138 MB
of disk. Your hardware and database will differ. The health check's
`start_period` in `docker-compose.yml` is now 10 minutes to allow for it; if you
keep your own copy of that file, change it there too. If the tunnel did not
start, run `docker compose up -d` again.

- **Don't update during the nightly [backup](#backups)** (03:00 UTC unless you
  changed it). The update waits until the dump has finished, and the site is down
  all that time.
- **If the index build fails**, for example because the disk is full, the app
  restarts and tries again. Free some space, or go back: the previous version
  still starts on this database.

**Speed:** measured on a Postgres limited to 2 CPUs and 4 GB, with 4.6 million
generated kills. An answer for the 200 busiest systems, about 40,000 kills, took
0.8 seconds, also with two at once, and 0.9 to 1.0 right after Postgres
restarted. With two such reads running all the time, looking up the kills of 200
capsuleers took 0.75 seconds instead of 0.5. With nothing cached, as after the
host restarts, an answer needs 9 to 10 seconds. That is over the 4-second limit,
so the first requests get a `503` that tells the tool to try again. In the test
the third try worked.

**Rolling back:** versions before this feature refuse tokens made without Send
scans. They ignore what a token may do, so a token with both permissions can
still send scans there, but they have no kill activity to read.

### Blues and watchlist

Mark friendlies **blue** so they never raise a verdict, and **watch** known threats so they always stand out. Entries can be capsuleers, corporations or alliances, each with an optional note (up to 200 characters).

- **Server list:** edited on the Admin page (needs *Can manage users*). It applies to everyone.
- **Personal list:** edited on your Profile page and seen only by you. It adds to the server list; for the same entity the server entry wins.
- **On a card:** each row has a `⋯` menu to mark the capsuleer, their corp or their alliance blue or watched. User managers can choose *Everyone* to edit the server list from there.
- **Blue:** still scored, so their kills show, but Low with a BLUE badge, left out of the "possible fleet" signal, and never driving the verdict or alerts. Blue wins over watched, so an alt in a blue alliance stays quiet. The exception: your personal blue never hides someone the server list watches.
- **Watched:** raised to at least the entry's level, **High** (the default) or **Caution**. A High watch drives the Danger verdict and the alerts even with a clean killboard.
- **When a list changes:** every affected open page reconnects and rescores at once.

### Kills in a system you have open

When a capsuleer is killed in a system on your board, its tile flashes and a
corner alert names the kill, even if nobody on the card was involved. The alert
sound plays and a desktop notification shows if you have those on. The kill is
listed on the card, and its killers get a **killed here** tag. If they came after
your scan they are added to the table and scored like anyone else. Kills are
announced once and only when at most 15 minutes old. zKillboard usually has a
kill within seconds, but some arrive later. If every attacker is blue to you, the
kill is listed without flash or sound.

### CONCORD losses

A **CONCORD ×N** tag counts the ships a capsuleer lost to CONCORD in your
window. It shows gankers whose targets got away, who have no kills to show for
it. The kill breakdown lists each loss with what they killed just before, or "no
kill found". The tag is a hint: it does not change the threat level.

### War mode

The Map and Kills pages have a **War mode** button for following one war or
big fight. Pick the main system and how many jumps around it to include; that
fills a list you can add systems to or remove them from. Changing the main
system or the jumps fills the list again. While it is on:

- **Kills:** the totals, charts, hot systems, list and sound cover only the
  war systems. Your sort and filters still apply on top.
- **Map:** the Live map moves to the war systems, outlines them and dims the
  rest. Heat, pings and popups come only from them, and every kill there pops
  up unless popups are off. History is unchanged.

A war covers up to 20 known-space systems (the kill feed has no wormhole
kills). It is saved in your browser and shared by both pages; nobody else sees
it. Totals are still today's, so they start again at 00:00 EVE time.

### Kiosk mode, tablets and phones

The Scan, Map and Kills pages have a **Kiosk** button (or add `?kiosk` to the
address, e.g. `/map?kiosk`). Kiosk mode shows that one page full screen,
without the account controls and with larger text, for a tablet beside your
monitor. On Scan it hides the whole sidebar: the tablet shows the live
systems of your channel, and the other capsuleers in it fill them in with
their own scans. A button in the bottom-left corner leaves kiosk mode.

- The page keeps the screen awake where the browser allows it. That needs
  HTTPS (the tunnel). If it can't, it says so once: set Auto-Lock to Never.
- If the sign-in expires, the page says so instead of going quietly stale.
  Tap it to sign in again; you come back to the same kiosk page.
- On an iPad, open the kiosk page in Safari, then Share → **Add to Home Screen**:
  the icon opens straight into kiosk mode, full screen. If signing in from
  there finishes in Safari, open the Home Screen icon again afterwards.

The site also works with touch: a tap shows what hovering shows, and the
Map has +/− buttons. On phones, a tab bar along the bottom replaces the top
links and the intel comes first: on Scan the verdict and the capsuleers lead,
with low threats hidden until you ask for them. Tap the channel name for
members and invites, **+ Scan** to paste local, and **Filters** on Map and Kills
for the rest of the controls.

### Data health

The **Data health** panel on the **Admin** page shows the live feed lag (now minus the newest stored
kill; it should stay under a couple of minutes), the checkpoint, open gaps,
backfill progress, the approximate-label match rate, the enrichment queue and
whether zKillboard traffic is stopped.

If zKillboard ever answers HTTP 403 the app stops all R2Z2 and zKillboard
traffic and records the ban, and it will not restart live ingest, backfill or
enrichment while the ban is recorded. Find out why first (see zKillboard's API
rules), then clear it with
`UPDATE ingest_state SET banned = false, ban_reason = NULL;` and restart the
app.

### Backups

The `backup` service dumps the database every night at `ETS_BACKUP_HOUR`
(UTC, default 3) with `pg_dump -Fc` and keeps the newest `ETS_BACKUP_KEEP`
(default 7) as `ets-YYYYMMDD-HHMMSS.dump`. Each dump is written to a `.partial`
file and renamed only once complete, and older dumps are rotated out only
after a success: a failed run logs `backup: pg_dump failed` and leaves them
alone. A dump that runs longer than `ETS_BACKUP_TIMEOUT` (default `2h`; a
number with `s`, `m`, `h` or `d`) is stopped and logged as timed out, so a
hung dump cannot stop the nightly runs. Only dumps named like the ones it
writes are rotated: a file you add yourself, such as `ets-pre-upgrade.dump`,
is kept and takes no slot. Stopping the stack stops a dump in progress at
once and removes its partial file.

Dumps go to the Docker volume `eve-threat-server-backups` unless
`ETS_BACKUP_DIR` names a host folder. A volume on the same disk protects
against a damaged database or a mistaken `DROP`, not a dead disk: for that,
point `ETS_BACKUP_DIR` at another disk or a synced folder. A compressed dump
is a fraction of the database's size (see Disk usage below); check with
`docker compose exec backup ls -lh /backups`. Set `ETS_BACKUP_ON_START=true`
once to test the setup without waiting for the night.

Rebuilding a year of history from zKillboard takes days and loads their
servers, so restoring a dump is much the better path. The `backup` service
already has the database login and the dumps, so restore through it (list
them first with `docker compose exec backup ls /backups`):

```sh
docker compose stop app
docker compose run --rm --no-deps --entrypoint pg_restore backup \
  --clean --if-exists -d "${POSTGRES_DB:-ets}" /backups/ets-20261213-030000.dump
docker compose start app
```

The app picks up from the dump's live checkpoint; if that is more than a day
old, it records the gap and backfills it from the daily archives.

### Alerts

Set `ETS_ALERT_WEBHOOK_URL` to a Discord channel webhook (channel settings →
Integrations → Webhooks → New Webhook → Copy Webhook URL) and the app posts
there, once each time a condition starts and once when it clears:

- **zKillboard ban**: zKillboard answered HTTP 403 and all zKill traffic is
  stopped (see Data health above for what to do).
- **Stalled live feed**: the live feed has made no progress (no new kill
  stored, and not caught up to the feed's head) for `ETS_ALERT_STALL`
  (default 15 minutes). A quiet feed during EVE downtime still counts as
  caught up. Not sent while banned, before the feed has ever run, or for
  time the app itself was down: silence is counted from its start at the
  earliest.
- **Ingest gap**: a stretch the live feed missed was recorded; another message
  says when all gaps are backfilled.

The state is checked every minute and kept in memory, so a restart while
something is still wrong sends that alert again. Messages end with a link to
the admin page when `ETS_PUBLIC_BASE_URL` is set. The webhook URL is a secret
(anyone with it can post to the channel); the app never logs it.

### Metrics

Set `ETS_METRICS_ADDR=:9090` to serve Prometheus metrics at `/metrics` on a
listener of their own. It is never the public or LAN listener, so the tunnel
cannot reach it. A Prometheus container on the same compose network scrapes it
by service name:

```yaml
scrape_configs:
  - job_name: eve-threat-server
    static_configs:
      - targets: ["app:9090"]
```

To scrape from elsewhere on your LAN, publish the port on the `app` service
(`"9090:9090"`); never forward it to the internet.

| Series | What it tells you |
|---|---|
| `ets_build_info{version}` | running version |
| `ets_ingest_lag_seconds` | now minus the newest stored kill |
| `ets_ingest_last_success_timestamp_seconds` | last good live feed fetch |
| `ets_ingest_open_gaps` | coverage holes in the last year (the admin page's list) |
| `ets_backfill_days{status}` | archive days by status |
| `ets_enrichment_queue` | capsuleers waiting for exact zKill labels |
| `ets_zkill_banned` | 1 while zKillboard traffic is stopped by a 403 |
| `ets_zkill_requests_total{kind,code}` | R2Z2 and query API requests by outcome (`2xx`, `403`, `404`, `429`, `5xx`, `other`, `error`) |
| `ets_esi_requests_total{code}` | ESI requests by outcome |
| `ets_esi_error_limit_remain` | ESI's remaining error budget |
| `ets_scan_duration_seconds` | full card time, name lookup included |
| `ets_live_streams` | open pages |
| `ets_alerts_sent_total{condition}` | Discord alerts sent |
| `ets_metrics_scrape_errors_total{metric}` | gauges that failed to read |

Worth alerting on: `ets_zkill_banned == 1`, `ets_ingest_lag_seconds` above
900, and `rate(ets_zkill_requests_total{code="404"}[1m]) * 60 > 8` (zKillboard
may ban past about 11 a minute).

### Disk usage

Measured against the real zKillboard feed (2026-12-11/12): one full archive day
(12,624 killmails, 51,413 attacker rows) plus about 7 minutes of live data used
about 13 MB of killmail data (`killmail_attackers` ~9.9 MB and `killmails`
~3.1 MB, both with indexes), so about 13 MB per day. Static reference data is a
fixed ~8 MB on top (the whole database was 27 MB).

Extrapolated, a 365-day window comes to about 4.7 GB. That sample day was quiet,
so plan for 10 GB or more. To check your own database, run
`SELECT pg_database_size(current_database())`.

## Development

Requirements: Go 1.27.4, Docker, [Task](https://taskfile.dev), Node 22.

```sh
cp .env.example .env     # fill in ETS_SESSION_SECRET (>= 32 bytes) at least
task dev-db-up           # Postgres 17 on 127.0.0.1:55432
task run                 # run the app
task test                # go test ./... + node tests, against the dev DB
task docker-dev-up       # build the image locally and run it with compose
```

Integration tests read `ETS_TEST_DATABASE_URL` and skip when it is unset. Each
test creates and drops its own `ets_test_<random>` schema, so any scratch
database works, for example
`ETS_TEST_DATABASE_URL=postgres://ets:ets@localhost:55432/ets?sslmode=disable`.
`internal/app` has an end-to-end smoke test that runs the whole app against
fake R2Z2, zKillboard, ESI and EVE Ref servers.

Frontend checks (no build step; `static/*.js` files start with `// @ts-check`):

```sh
node --test scripts/*.test.cjs
npx --yes -p typescript@5.9.3 tsc -p tsconfig.json
```

To look at the pages without Discord login or a database, run
`node scripts/preview.cjs` and open http://localhost:5180 (`/`, `/profile`,
`/admin` with fixture data).

Releases: pushing a `vX.Y.Z` tag publishes that image version; every push to
`master` publishes `latest` (`.github/workflows/docker-publish.yml`).
