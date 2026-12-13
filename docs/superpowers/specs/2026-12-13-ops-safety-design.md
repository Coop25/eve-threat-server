# Ops and safety: backups, metrics, alerts, staticcheck, scan benchmark

Date: 2026-12-13
Status: approved ("do it", 2026-12-13); first of five improvement pieces

## Intent

A year of killmails takes days to rebuild from zKillboard's archives and
loads zKillboard while it happens, and a zKill ban cuts off live data for
everyone. Today neither a lost database nor a ban is noticed unless someone
opens the admin page. This piece makes the data recoverable, makes the
server's health graphable, pushes the failures the design calls anti-goals
(ban, silent gaps) to Discord, and adds checks that catch code and
performance regressions before they ship.

## Goals

1. **Backups**: a nightly `pg_dump` of the database, keeping the last 7.
2. **Metrics**: a Prometheus `/metrics` endpoint that is never reachable
   through Cloudflare Tunnel.
3. **Alerts**: an optional Discord webhook for a zKill ban, a stalled live
   feed and a newly recorded ingest gap, with a recovery message when they
   clear.
4. **Lint**: `staticcheck` in CI, with the existing findings fixed.
5. **Benchmark**: a scan benchmark against seeded Postgres for the design's
   "about one second for 100 capsuleers, warm caches" target, run in CI with
   a generous failure threshold.

## Non-goals

- Off-site backup upload (S3 and so on). The dump folder can be any host
  path, so the owner can point it at a synced or network folder.
- Automatic restore. The README documents the restore command.
- Grafana dashboards or a bundled Prometheus.
- Alerts for anything other than the three conditions above.

## Anti-goals

- Metrics or backups reachable from the internet.
- The webhook URL in logs, errors or the admin page (it is a secret).
- A half-written dump replacing a good one, or rotation deleting the last
  good dump after a failed run.
- A flaky CI job: the benchmark gate must only fail on a real regression.

## Approaches (my calls; the owner handed over the how)

**Backups.**
- *Chosen:* a `backup` sidecar in the compose stack using the same
  `postgres:17` image, running a small shell loop: wait until
  `ETS_BACKUP_HOUR` (UTC, default 3), `pg_dump -Fc` to a temp file, rename
  into place, delete all but the newest `ETS_BACKUP_KEEP` (default 7).
  Matching client and server versions, no app code, works when the app is
  down.
- *Rejected:* dumping from the Go app (needs `pg_dump` in the app image and
  ties backups to the app being healthy); volume snapshots (host- and
  tool-specific, unsafe on a live database).

**Metrics.**
- *Chosen:* a separate optional listener, `ETS_METRICS_ADDR` (blank = off,
  e.g. `:9090`), serving only `GET /metrics`. Prometheus in the same compose
  network or on the LAN scrapes it; the tunnel only points at `app:8080`,
  so it can never reach it. Hand-written text exposition in a small
  `internal/metrics` package (counters, gauges, one histogram), no new
  dependency.
- *Rejected:* `/metrics` on the LAN listener (that listener needs Discord
  redirect setup the owner may not want just for metrics); an admin-auth
  route (Prometheus cannot do Discord login); `prometheus/client_golang`
  (a heavy dependency tree for a dozen series).

**Alerts.**
- *Chosen:* an `alerts` worker that every minute reads the state the admin
  page already shows (zKill ban, ingest status, open gaps) and posts to
  `ETS_ALERT_WEBHOOK_URL` on a transition (ok → bad, bad → ok). One
  message per condition per transition; state is in memory, so a restart
  while still bad sends the alert once more (acceptable, and arguably
  useful).
- *Rejected:* hooking each failure site (spreads alert code through the
  ingesters and misses stalls, which are an absence of events).

**Benchmark gate.**
- *Chosen:* `BenchmarkCard100` plus `TestCardLatencyBudget` in
  `internal/scan`, both skipped without `ETS_TEST_DATABASE_URL`. They seed
  a year of synthetic killmails with SQL `generate_series` (fast), 100
  resolved capsuleers with a realistic spread of kills, then score a 100
  name card with every name cached and an ESI resolver that fails the test
  if called. The test fails when the median of 5 warm runs exceeds 2 s
  (twice the target, to absorb slow CI runners); the benchmark reports the
  number for humans (`task bench`).
- *Rejected:* a benchmark with no gate (catches nothing); comparing against
  a stored baseline (noisy on shared runners).

## Design

### Backups (compose + README)

- Service `backup`, image `postgres:17`, `restart: unless-stopped`,
  `depends_on: postgres (healthy)`, same network, env `PGHOST=postgres`,
  `PGUSER`, `PGPASSWORD`, `PGDATABASE` from the existing `POSTGRES_*`
  variables, `ETS_BACKUP_HOUR`, `ETS_BACKUP_KEEP`.
- Volume `${ETS_BACKUP_DIR:-ets-backups}:/backups`. Left blank it uses the
  named volume `eve-threat-server-backups` (declared like the db volume);
  set to a host path it bind-mounts that folder.
- Files: `ets-YYYYMMDD-HHMMSS.dump`. Written as `.dump.partial`, renamed
  only when `pg_dump` exits 0. Rotation runs only after a success and only
  counts completed `.dump` files. A failed run logs and leaves old dumps.
- The script lives inline in the compose file (`entrypoint: ["sh","-c",…]`)
  so Arcane/Portainer users can paste one file; validated with
  `ETS_BACKUP_HOUR` 0–23 and `ETS_BACKUP_KEEP` ≥ 1, else exit with a clear
  message.
- `ETS_BACKUP_ON_START=true` (default false) also dumps once at start, for
  testing the setup.
- README: what it does, where files go, sizing note, and restore:
  `pg_restore --clean --if-exists -d …` with the app stopped.

### Metrics (`internal/metrics`, `ETS_METRICS_ADDR`)

Registry of named series with HELP/TYPE lines; counters and gauges with a
fixed label set, a histogram with fixed buckets; gauges that need the DB are
callback gauges computed on scrape with a 5 s timeout (a failed callback is
skipped and counted in `ets_metrics_scrape_errors_total`).

Series:

| Name | Type | Labels | Source |
|---|---|---|---|
| `ets_build_info` | gauge | version | constant 1 |
| `ets_ingest_lag_seconds` | gauge | | now − newest kill time |
| `ets_ingest_last_success_timestamp_seconds` | gauge | | ingest status |
| `ets_ingest_open_gaps` | gauge | | open coverage holes in 365 d |
| `ets_backfill_days` | gauge | status | backfill status counts |
| `ets_enrichment_queue` | gauge | | enricher queue length |
| `ets_zkill_banned` | gauge | | zkill client |
| `ets_zkill_requests_total` | counter | kind (r2z2/api), code (2xx/404/429/403/5xx/error) | zkill client |
| `ets_esi_requests_total` | counter | code (2xx/4xx/5xx/error) | esi client |
| `ets_esi_error_limit_remain` | gauge | | esi client's last header |
| `ets_scan_duration_seconds` | histogram | | scan service card(), full cards only |
| `ets_live_streams` | gauge | | hub open streams |
| `ets_alerts_sent_total` | counter | condition | alerts worker |

The zkill, esi, scan and hub packages get a small optional hook (an
interface or func field) rather than importing `metrics`, keeping
dependencies one-way; `app` wires them.

### Alerts (`internal/alerts`, `ETS_ALERT_WEBHOOK_URL`)

- Conditions, checked every minute:
  - **banned**: zkill client `Banned()` or stored ingest ban flag.
  - **stalled**: live ingest on and last success older than
    `ETS_ALERT_STALL` (default 15m). Not checked until the first
    checkpoint exists.
  - **gap**: the set of open ingest gaps (by ID) gained an entry. Each new
    gap alerts once; "all gaps resolved" sends one recovery.
- Message: plain Discord webhook JSON `{"content": …, "username":
  "eve-threat-server"}`, text such as "zKillboard returned 403: all zKill
  traffic is stopped (reason). Check the admin page." and "Live feed is
  current again."; includes `ETS_PUBLIC_BASE_URL` + `/admin` when set.
- Sending: 10 s timeout, one retry after 5 s, honours 429 `retry_after`,
  never logs the URL (errors are logged as "alert webhook: HTTP 404").
- Validation: when set, the URL must be `https://` (startup error
  otherwise).

### Lint

CI lint job gains `go run honnef.co/go/tools/cmd/staticcheck@<pinned>
./...`. Fix whatever it reports in the current code (or, for a finding that
is a deliberate choice, a `//lint:ignore` with the reason). `task lint`
runs gofmt, vet and staticcheck locally.

### Benchmark

As in Approaches. Seed in one transaction: ~300k killmails over 365 days
across ~2k systems, ~1.2M attacker rows; 100 scanned capsuleers with 0–500
kills each (skewed: most few, a handful hundreds), names and affiliations
cached. Seeding is shared through a helper in a `_test.go` file and skipped
when the seed marker table already exists, so local reruns are fast. CI runs
`go test -run TestCardLatencyBudget ./internal/scan` in the existing Go job
(already has Postgres).

## Config summary (all optional)

| Variable | Default | Meaning |
|---|---|---|
| `ETS_BACKUP_DIR` | named volume | host folder for dumps |
| `ETS_BACKUP_HOUR` | 3 | UTC hour of the nightly dump |
| `ETS_BACKUP_KEEP` | 7 | dumps kept |
| `ETS_BACKUP_ON_START` | false | also dump at container start |
| `ETS_METRICS_ADDR` | blank (off) | metrics listener, e.g. `:9090` |
| `ETS_ALERT_WEBHOOK_URL` | blank (off) | Discord webhook for alerts |
| `ETS_ALERT_STALL` | 15m | live feed silence that counts as stalled |

All are additions: nothing existing changes, so this is a minor release.

## Left to the builder

Exact histogram buckets, message wording within the spirit above, the seed
data's distribution details, the pinned staticcheck version.
