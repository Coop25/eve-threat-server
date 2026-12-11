# EVE Threat Server Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A self-hosted, Discord-gated web app that ingests a year of zKillboard killmails, keeps them current from zKill's live feed, and gives a live "how safe is this system from gankers and hunters" verdict for pasted or desktop-sent local.

**Architecture:** One Go binary (web + API + SSE hub + R2Z2 live ingester + archive backfill + label enrichment) with Postgres 17, run by docker compose alongside an optional `cloudflared` tunnel. Per-kill rows are stored, and scores are computed on demand by a pure `threat` package. Auth, users and deployment follow the owner's MemeIndex project (`F:/GitHub/MemeIndex`).

**Tech Stack:** Go 1.27.4, `github.com/jackc/pgx/v5` v5.12.0, `github.com/kelseyhightower/envconfig` v1.4.0, Postgres 17, plain browser JS (type-checked with `tsc --checkJs` and tested with Node `.cjs` tests, as in MemeIndex), Docker, GitHub Actions, GHCR.

**Spec:** `docs/superpowers/specs/2026-12-11-eve-threat-server-design.md`. Read it before starting any task; this plan argues from it.

## Global Constraints

- Repo: `github.com/Coop25/eve-threat-server`, **public**, default branch `master`, SemVer tags starting at `v0.1.0`. Before 1.0, breaking changes bump MINOR.
- Go module path: `github.com/Coop25/eve-threat-server`. Go `1.27.4` (matches MemeIndex).
- All env vars use the prefix `ETS_` (envconfig). Integration tests read `ETS_TEST_DATABASE_URL` and skip when it is unset.
- Outbound User-Agent for zKill, R2Z2, ESI and EVE Ref: `eve-threat-server/<version> (+https://github.com/Coop25/eve-threat-server)`. Never include an email.
- R2Z2: stay under 15 req/s per IP. The app's shared R2Z2 limiter defaults to **4 req/s** (`ETS_R2Z2_RPS`).
  - On 404, wait **≥6s** and retry the same sequence.
  - Back off further on repeated 404s; never exceed 11 a minute.
  - Read the sequence pointer at most once per **5 minutes**.
  - Honor `Retry-After` on 429. On `403`, stop all R2Z2 and zKill traffic and flag it as banned.
- zKill query API (enrichment only): at most **1 request per 2s** (`ETS_ZKILL_API_INTERVAL`). Read the JSON `error` field even on 200.
- ESI: respect `X-ESI-Error-Limit-Remain` (pause when it drops below 10). Use the bulk endpoints.
- Never downgrade labels: `labels_source` ranks `live` = `enriched` > `archive`. An `archive` write never changes a `live` or `enriched` row's labels.
- Retention: keep **365 days** of kills (`ETS_RETENTION_DAYS`) plus a **7-day margin**. Backfill **365 days** (`ETS_BACKFILL_DAYS`).
- Time windows: `7d`, `30d`, `90d`, `1y`. Default `90d`.
- Channel card fade-out: **15 minutes** (`ETS_CARD_TTL`). Live re-score debounce: **2s** per card.
- Desktop token rate limit: **1 scan/s, burst 5**. Scan input limit: **1000 lines** (and 64 KiB).
- Static data: EVE Ref reference data `https://data.everef.net/reference-data/reference-data-latest.tar.xz`. Names are objects keyed by language, so use `name.en`. Systems carry `security_status` and `stargates_to_system_ids`.
- Wormhole systems: IDs `31000000`–`31999999`.
- Highsec means security_status rounded to one decimal place is ≥ 0.5 (true value ≥ 0.45). Lowsec is 0.1–0.4. Nullsec is ≤ 0.0 outside wormholes.
- CONCORD corporation ID: `1000125`.
- Missing or unresolved data is never shown as safe. An open ingest gap or incomplete backfill inside the window must appear on the verdict.
- Frontend: no build step, plain JS files served from `static/`. Files start with `// @ts-check`. CI runs `npx --yes -p typescript@5.9.3 tsc -p tsconfig.json` and `node --test scripts/*.test.cjs`.

## Review Focus

1. **Messy clipboard text.** Expect CRLF, trailing spaces, blank lines, tabs, duplicate names in different case, and names with `'`, `-` or `.`. These parse to clean, de-duplicated names, and garbage lines are dropped, not sent to ESI. → test in Task 10.
2. **ESI down or names that don't resolve.** Those pilots show as unresolved, the verdict level is `unknown` if *every* pilot is unresolved, and no error 500s the scan. → test in Task 10.
3. **Coverage holes.** An open ingest gap or an unfinished backfill day inside the window puts a coverage warning on the verdict, and a pilot with 0 kills is not called quiet without it. → test in Task 9.
4. **A big fight streaming kills for pilots on screen.** At most one re-score per card per 2s, and no event when nothing changed. → test in Task 13.
5. **Removed user or revoked token mid-use.** The desktop endpoint returns 401 on the very next request (no token cache), and an open SSE stream for a removed user is closed. → tests in Tasks 11 and 14.

---

## File Structure

```
main.go                         wiring: config, db, services, HTTP, background workers, graceful stop
internal/config/config.go       Config struct (envconfig, prefix ETS_)
internal/dbschema/              copied from MemeIndex (embed + Apply); sql/NNN_*.sql
internal/store/                 all Postgres access; one file per area
  store.go                      Store{pool}, New, Close, test helper NewTestStore
  killmails.go                  UpsertKillmails, AttackerKillsSince, EntityKillsSince, DeleteKillsBefore
  ingest.go                     ingest_state, ingest_gaps, backfill_days
  static.go                     systems, ship_types, neighbours
  names.go                      characters/entities cache
  users.go                      app_users, readd_required (ported from MemeIndex user_store.go)
  tokens.go                     api_tokens
  sessions.go                   intel_sessions, session_memberships, scans, user_settings
internal/killmail/              domain types + normalization + archive label computation
internal/zkill/                 HTTP client, limiter, R2Z2 + query API calls
internal/esi/                   ESI client (ids, affiliation, names)
internal/staticdata/            EVE Ref loader, ship classifier, jump distance
internal/ingest/                live.go, backfill.go, retention.go, enrich.go
internal/threat/                pure scoring: types.go, pilot.go, verdict.go, explain.go
internal/scan/                  parse.go, service.go (Card building)
internal/live/                  hub.go (SSE subscriptions, on-screen index, re-score)
internal/web/                   server.go (routes), auth*.go (ported), handlers_*.go, sse.go
static/                         index.html app.js profile.html profile.js admin.html admin.js access-needed.html styles.css
scripts/*.test.cjs              frontend tests
Dockerfile docker-compose.yml .env.example Taskfile.yml tsconfig.json README.md
.github/workflows/ci.yml docker-publish.yml
```

---

### Task 1: Repo scaffold, config, schema runner, health endpoint, CI

**Files:**
- Create: `go.mod`, `main.go`, `internal/config/config.go`, `internal/config/config_test.go`, `internal/dbschema/schema.go` (copy MemeIndex `internal/dbschema/schema.go` and `timeout.go`, change package import paths), `internal/dbschema/sql/001_init.sql` (empty placeholder comment), `internal/store/store.go`, `internal/store/store_test.go`, `internal/web/server.go`, `internal/web/server_test.go`, `Dockerfile`, `docker-compose.yml`, `.env.example`, `Taskfile.yml`, `tsconfig.json`, `.github/workflows/ci.yml`, `.gitignore`, `README.md`

**Interfaces:**
- Produces:
  - `config.Load() (Config, error)`. `Config` fields:
    - `Addr string` (default `:8080`)
    - `LocalAddr string`
    - `PublicBaseURL string`
    - `DatabaseURL string` (required)
    - `DiscordClientID`, `DiscordClientSecret`, `DiscordRedirectURL string`
    - `SessionSecret string` (required, ≥32 bytes)
    - `SuperAdminUserIDs []string`
    - `CookieSecure bool`
    - `R2Z2RPS float64` (4)
    - `ZkillAPIInterval time.Duration` (2s)
    - `BackfillDays int` (365)
    - `RetentionDays int` (365)
    - `CardTTL time.Duration` (15m)
    - `IngestLive`, `IngestBackfill`, `Enrichment bool` (all true)
    - `StaticDataURL string` (EVE Ref URL above)
  - `store.New(ctx, url string) (*Store, error)`, `(*Store).Close()`
  - `store.NewTestStore(t *testing.T) *Store`: creates a fresh schema `ets_test_<random>` on `ETS_TEST_DATABASE_URL`, sets `search_path`, applies all migrations, and drops the schema in `t.Cleanup`. It skips when the env var is unset.
  - `store.Migrate(ctx) error` applies every `internal/dbschema/sql/*.sql` in name order.
  - `web.NewServer(deps Deps) *Server` with `ServeHTTP`. `GET /healthz` returns `200 {"ok":true}` when the DB pings and `503` otherwise.

- [ ] **Step 1: Create the GitHub repo and local clone.** `gh repo create Coop25/eve-threat-server --public --clone`, ensure the branch is `master` (`git branch -M master`), and move the existing `docs/` folder into it. Commit `docs: add design and plan`, then push.
- [ ] **Step 2: Write failing tests.**
  - `TestLoadDefaults`: with `ETS_DATABASE_URL` and `ETS_SESSION_SECRET` (32 chars) set, it asserts `Addr == ":8080"`, `R2Z2RPS == 4`, `BackfillDays == 365` and `CardTTL == 15*time.Minute`.
  - `TestLoadRequiresDatabaseURL`: errors when the URL is unset.
  - `TestLoadRejectsShortSecret`.
  - `TestHealthz`: uses a test store and asserts status 200 and body `{"ok":true}`.
  - `TestMigrateIdempotent`: runs `Migrate` twice with no error.
- [ ] **Step 3: Run** `go test ./...`. Expected: FAIL (packages missing).
- [ ] **Step 4: Implement** config, the dbschema copy, store, the `/healthz` server, and `main.go`. `main.go` loads config, migrates, and serves until SIGINT/SIGTERM with a 30s graceful shutdown. Dockerfile, compose, CI and Taskfile:
  - **Dockerfile:** MemeIndex's two-stage shape, without ffmpeg or yt-dlp. Build with `-ldflags "-X main.version=${APP_VERSION}"`.
  - **Compose:** `postgres` (17, named volume `postgres_data`, healthcheck) and `app` (image `ghcr.io/coop25/eve-threat-server:latest`, healthcheck `/healthz`, ports `${ETS_HOST_PORT:-8080}:8080`). `cloudflared` goes under profile `tunnel` with `CLOUDFLARE_TUNNEL_TOKEN`, and an optional LAN port is mapped as in MemeIndex.
  - **CI:** MemeIndex `ci.yml` jobs `go` (with a postgres:17 service and `ETS_TEST_DATABASE_URL`), `lint` (gofmt and vet), and `frontend` (tsc and node tests).
  - **Taskfile:** `run`, `dev-db-up`, `dev-db-down`, `test`, `docker-dev-up`.
- [ ] **Step 5: Run** `go test ./...` with the dev DB up (`task dev-db-up`). Expected: PASS. Also `docker compose config` exits 0.
- [ ] **Step 6: Commit** `feat: scaffold app, config, schema runner and health check` and push. CI is green.

### Task 2: Killmail storage

**Files:**
- Create: `internal/dbschema/sql/002_killmails.sql`, `internal/killmail/types.go`, `internal/store/killmails.go`, `internal/store/killmails_test.go`

**Interfaces:**
- Produces (`internal/killmail/types.go`):
  ```go
  type LabelSource string // "live" | "enriched" | "archive"
  type Victim struct { CharacterID, CorporationID, AllianceID int64; ShipTypeID int32 }
  type Attacker struct { CharacterID, CorporationID, AllianceID int64; ShipTypeID int32; FinalBlow bool }
  type Killmail struct {
      ID int64; Hash string; Time time.Time; SystemID int32
      Victim Victim; AttackerCount int // all attackers incl. NPC
      Labels []string; NPC, Solo, Awox bool; TotalValue float64
      LabelSource LabelSource
      Attackers []Attacker // player attackers only (CharacterID != 0)
  }
  ```
- Produces (`store`):
  - `(*Store).UpsertKillmails(ctx, kms []killmail.Killmail) (changed []int64, err error)`: inserts or updates and returns the IDs whose stored row changed. It enforces the never-downgrade rule in SQL (`ON CONFLICT ... DO UPDATE ... WHERE NOT (EXCLUDED.labels_source='archive' AND killmails.labels_source IN ('live','enriched'))`) and replaces attacker rows for updated killmails in the same transaction.
  - `(*Store).AttackerKillsSince(ctx, characterIDs []int64, since time.Time) ([]AttackerKill, error)`. `AttackerKill` is `{CharacterID int64; Killmail killmail.Killmail; ShipTypeID int32}`: the attacker's own ship plus the joined killmail (without its attackers slice).
  - `(*Store).EntityKillsSince(ctx, corpIDs, allianceIDs []int64, since time.Time) ([]EntityKill, error)`. `EntityKill` is `{CorporationID, AllianceID int64; Killmail killmail.Killmail}`, with one row per killmail per entity.
  - `(*Store).DeleteKillsBefore(ctx, t time.Time) (int64, error)`
- Schema:
  - `killmails`: columns per the spec, `labels text[]`, and an index on `killmail_time`.
  - `killmail_attackers`: denormalized `killmail_time`, with indexes `(character_id, killmail_time DESC)`, `(corporation_id, killmail_time DESC)` and `(alliance_id, killmail_time DESC)`. The FK cascades from `killmails`.

- [ ] **Step 1: Write failing tests** (integration, using `NewTestStore`):
  - `TestUpsertInsertsAndQueries`: insert one killmail with two player attackers. `AttackerKillsSince([a1], t-1h)` returns 1 row with the right ship type and labels.
  - `TestUpsertArchiveDoesNotDowngradeLive`: insert a live row with labels `{"ganked"}`, then upsert the same ID as archive with labels `{}`. Stored labels are still `{"ganked"}` and `changed` is empty.
  - `TestUpsertEnrichedUpgradesArchive`: an archive row followed by an enriched row updates the labels, and `changed == [id]`.
  - `TestUpsertReplacesAttackers`: re-upserting with a different attacker set leaves only the new set.
  - `TestDeleteKillsBefore`: removes old rows and their attacker rows.
  - `TestEntityKillsSince`: one killmail with two attackers from the same corp returns one row for that corp.
- [ ] **Step 2: Run** `go test ./internal/store/ -run Killmail -v`. Expected: FAIL.
- [ ] **Step 3: Implement** the schema and store methods. Use `pgx.Batch`/`CopyFrom` for attackers. The upsert takes up to 1000 killmails per call.
- [ ] **Step 4: Run** the tests. Expected: PASS.
- [ ] **Step 5: Commit** `feat: killmail storage with no-downgrade upserts`

### Task 3: Static data (EVE Ref), ship classes and jump distance

**Files:**
- Create: `internal/dbschema/sql/003_static.sql`, `internal/staticdata/loader.go`, `internal/staticdata/classes.go`, `internal/staticdata/jumps.go`, `internal/staticdata/*_test.go`, `internal/staticdata/testdata/reference-mini.tar.xz` (a tiny generated fixture: 4 systems, 3 groups, 4 types), `internal/store/static.go`

**Interfaces:**
- Produces:
  - `staticdata.Load(ctx, httpClient *http.Client, url string, st *store.Store) error`: downloads the tar.xz, stream-reads `solar_systems.json`, `types.json`, `groups.json` and `categories.json` (use `github.com/ulikunitz/xz`), and replaces the `systems`, `system_neighbours` and `ship_types` tables in one transaction. It skips work if `meta.json`'s build number matches the stored one.
  - `staticdata.Snapshot` holds the in-memory lookup loaded from the DB at startup and after each load:
    - `SystemSecurity(id int32) (float64, bool)`
    - `SystemName(id int32) string`
    - `SystemByName(name string) (int32, bool)` (case-insensitive)
    - `ShipGroup(typeID int32) (int32, bool)`
    - `ShipCategory(typeID int32) (int32, bool)`
    - `JumpsWithin(from int32, max int) map[int32]int`: BFS over `system_neighbours`, returning a system → jumps map including `from` at 0.
  - `staticdata.NewSnapshot(ctx, st *store.Store) (*Snapshot, error)`
  - Class sets in `classes.go`, all group IDs verified against EVE Ref on 2026-12-11. Each has a func `IsX(groupID int32) bool`:
    - `PvETargetGroups` = {463 Mining Barge, 543 Exhumer, 28 Hauler, 513 Freighter, 1202 Blockade Runner, 380 Deep Space Transport, 1283 Expedition Frigate}
    - `HunterHullGroups` = {830 Covert Ops, 834 Stealth Bomber, 833 Force Recon Ship, 963 Strategic Cruiser, 894 Heavy Interdiction Cruiser, 541 Interdictor}
    - `GankHullTypes` = {16240 Catalyst, 4308 Talos, 4310 Tornado} plus group 1201 Attack Battlecruiser
    - `PaddingVictimGroups` = {31 Shuttle, 237 Corvette}
    - `StructureCategory = 65`, `DeployableCategory = 22`
  - `staticdata.SecurityClass(sec float64, systemID int32) threat.Space`. `threat.Space` is defined in Task 9; define it here in `internal/threat/types.go` as a minimal stub (`Highsec`, `Lowsec`, `Nullsec`, `Wormhole`, `UnknownSpace`) and extend it in Task 9.
- [ ] **Step 1: Write failing tests:**
  - `TestLoadFixture`: loading the fixture into a test store gives `SystemSecurity(30000001)` of about `0.858` and `ShipGroup(17480) == 463`.
  - `TestLoadSkipsSameBuild`: a second load with the same `meta.json` makes no table writes.
  - `TestJumpsWithin`: on the fixture chain A–B–C–D, `JumpsWithin(A,2)` returns `{A:0,B:1,C:2}`.
  - `TestSecurityClass`: these cases:

    | Input | Class |
    |---|---|
    | 0.45 | Highsec |
    | 0.44 | Lowsec |
    | 0.05 | Lowsec |
    | 0.04 | Nullsec |
    | -0.3 | Nullsec |
    | ID 31000001 | Wormhole |
  - `TestClassMembership`: `IsPvETarget(463)`, `IsHunterHull(834)`, `IsGankHull(16240, 420)` (type wins) and `IsGankHull(0, 1201)` are all true. `IsHunterHull(27)` is false.
- [ ] **Step 2: Run** `go test ./internal/staticdata/ -v`. Expected: FAIL.
- [ ] **Step 3: Implement.** Generate the fixture with a small Go test helper (`go test -run TestWriteFixture -update`) rather than by hand.
- [ ] **Step 4: Run** the tests. Expected: PASS. Then, as a one-off check, run `go run ./cmd/staticcheck` (a tiny temporary main, not committed) against the live URL and confirm the group names print as listed above.
- [ ] **Step 5: Commit** `feat: static data loader, ship classes and jump distance`

### Task 4: Killmail normalization and archive labels

**Files:**
- Create: `internal/killmail/normalize.go`, `internal/killmail/labels.go`, `internal/killmail/normalize_test.go`, `internal/killmail/labels_test.go`, `internal/killmail/testdata/live_envelope.json` (the R2Z2 item captured 2026-12-11, killmail 140485350), `internal/killmail/testdata/archive_day_small.json`

**Interfaces:**
- Consumes: `Killmail` (Task 2).
- Produces:
  - `type Static interface { SystemSecurity(int32) (float64, bool); ShipGroup(int32) (int32, bool); ShipCategory(int32) (int32, bool) }` (satisfied by `*staticdata.Snapshot`)
  - `FromLive(esi, zkb json.RawMessage) (Killmail, error)`: takes labels, npc, solo, awox and totalValue from `zkb`. `LabelSource` is `live`. Attackers keep players only, and `AttackerCount` counts all of them.
  - `FromArchive(esi json.RawMessage, s Static) (Killmail, error)`: `LabelSource` is `archive`, and labels are computed by `ArchiveLabels`.
  - `ArchiveLabels(km Killmail, rawAttackerCorps []int64, s Static) []string`. It computes:
    - `loc:highsec|lowsec|nullsec|w-space` from security,
    - `cat:<victim category>`,
    - `solo` when exactly 1 player attacker and no NPCs,
    - `#:1`, `#:2+`, `#:5+`, `#:10+`, `#:25+`, `#:50+` and `#:100+`, using zKill's buckets from the attacker count,
    - `npc` when there are no player attackers,
    - `padding` when the victim group is in `PaddingVictimGroups` (initial rule; validated in Task 15).
  - `MarkArchiveGanks(day []Killmail, concordKills map[int64]bool)`: adds `ganked` to a highsec kill when at least one of its player attackers was itself killed within 10 minutes by a killmail whose attackers include CONCORD corp `1000125`. `concordKills` is keyed by `victim character ID`, with times handled inside the function. The day loader builds it.
- [ ] **Step 1: Write failing tests:**
  - `TestFromLiveFixture`: `ID == 140485350`, labels include `"loc:nullsec"` and `"pvp"`, `AttackerCount == 107`, `LabelSource == "live"`, and every attacker has a non-zero `CharacterID`.
  - `TestFromArchiveLocAndCat`: the `Static` fake gives system sec 0.9 and victim category 6, so labels contain `"loc:highsec"` and `"cat:6"`.
  - `TestArchiveSoloAndGangBuckets`: these cases:

    | Attackers | Labels |
    |---|---|
    | 1 player | `solo`, `#:1` |
    | 3 players | `#:2+` |
    | 120 | `#:100+` |
  - `TestArchivePadding`: victim group 31 gives `padding`.
  - `TestMarkArchiveGanks`: a highsec kill at T by pilot X, plus a CONCORD kill of X at T+2m, gives `ganked`. At T+15m, or in lowsec, it doesn't.
- [ ] **Step 2: Run.** Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run.** Expected: PASS.
- [ ] **Step 5: Commit** `feat: normalize live and archive killmails with computed labels`

### Task 5: zKill / R2Z2 HTTP client

**Files:**
- Create: `internal/zkill/client.go`, `internal/zkill/r2z2.go`, `internal/zkill/api.go`, `internal/zkill/client_test.go`

**Interfaces:**
- Produces:
  - `NewClient(opts Options) *Client`. `Options` is `{BaseR2Z2, BaseAPI string; UserAgent string; R2Z2RPS float64; APIInterval time.Duration; HTTP *http.Client; Now func() time.Time; Sleep func(context.Context, time.Duration) error}`.
  - Errors: `ErrNotFound`, `ErrBanned` (any 403), and `*RetryAfterError{Wait time.Duration}` (429, with `Retry-After` honored).
  - `type Envelope struct { KillmailID int64; Hash string; ESI, ZKB json.RawMessage; SequenceID int64; SequenceUpdated *int64 }` (JSON tags `killmail_id`, `hash`, `esi`, `zkb`, `sequence_id`, `sequence_updated`)
  - `(*Client).SequencePointer(ctx) (int64, error)`: errors locally if called again within 5 minutes.
  - `(*Client).Sequence(ctx, seq int64) (Envelope, error)`
  - `(*Client).DayTotals(ctx) (map[string]int, error)`
  - `(*Client).RawDay(ctx, day time.Time, fn func(id int64, esi json.RawMessage) error) error`: streams `/history/raw/YYYYMMDD.json` with `json.Decoder` token by token; it never loads the whole file.
  - `(*Client).CharacterMonth(ctx, characterID int64, year, month, page int) ([]APIKill, error)`, where `APIKill` is `{KillmailID int64; ZKB json.RawMessage}`. It uses the query API URL `/api/kills/characterID/{id}/year/{y}/month/{m}/page/{p}/` and is paced by `APIInterval`. A JSON body with an `error` field returns an error.
  - Once `ErrBanned` has been returned, every later call returns `ErrBanned` without sending a request. `(*Client).Banned() (bool, string)` reports it.
- [ ] **Step 1: Write failing tests** (with `httptest`):
  - `TestUserAgentSent`
  - `TestLimiterSpacing`: 5 calls at 4 rps take ≥1s on the fake clock.
  - `TestSequence404IsErrNotFound`
  - `TestRetryAfterParsed`
  - `Test403BansClient`: the next call makes no HTTP request.
  - `TestPointerAtMostEvery5Min`
  - `TestRawDayStreams`: a 3-entry map calls `fn` 3 times in file order.
  - `TestCharacterMonthJSONError`: a 200 response with `{"error":"x"}` returns an error.
- [ ] **Step 2: Run.** Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run.** Expected: PASS.
- [ ] **Step 5: Commit** `feat: zKill and R2Z2 client with shared limiter and ban stop`

### Task 6: Live ingester

**Files:**
- Create: `internal/dbschema/sql/004_ingest.sql`, `internal/store/ingest.go`, `internal/ingest/live.go`, `internal/ingest/live_test.go`

**Interfaces:**
- Consumes: `zkill.Client` methods, `killmail.FromLive`, `store.UpsertKillmails`.
- Produces:
  - Store:
    - `GetCheckpoint(ctx) (seq int64, lastSuccess time.Time, ok bool, err error)`
    - `SaveCheckpoint(ctx, seq int64, at time.Time) error`
    - `RecordGap(ctx, from, to time.Time) error`
    - `OpenGaps(ctx) ([]Gap, error)`
    - `QueueBackfillDays(ctx, days []time.Time) error`
    - `SetIngestError(ctx, msg string, banned bool) error`
    - `IngestStatus(ctx) (IngestStatus, error)`
    - `UpsertKillmails` and `SaveCheckpoint` for one item run in **one transaction** via `(*Store).CommitLive(ctx, km killmail.Killmail, nextSeq int64) (changed bool, err error)`.
  - `type Source interface { SequencePointer(ctx) (int64, error); Sequence(ctx, int64) (zkill.Envelope, error) }`
  - `NewLive(src Source, st LiveStore, onKill func(killmail.Killmail), clock Clock) *Live`. `LiveStore` is the store subset above. `Clock` is `{Now func() time.Time; Sleep func(ctx, d) error}`.
  - `(*Live).Run(ctx) error` loops until ctx is done or the source is banned. Behavior:
    1. With no checkpoint, start from `SequencePointer`.
    2. On 200, normalize, `CommitLive(km, seq+1)`, and call `onKill(km)` only if the commit reports a change.
    3. On `ErrNotFound`, wait 6s and retry the same sequence. After 3 consecutive 404s, wait 12s, then 24s, capped at 60s. If the checkpoint's last success is older than 24h *and* 5 404s in a row occurred, record a gap from last success to now, queue those UTC days for backfill, take a fresh pointer, and continue.
    4. If `SequenceUpdated` is set, push it onto an in-memory refresh queue processed between forward items, at most one refresh per 5 forward items. A refresh 404 is dropped.
    5. On `ErrBanned`, `SetIngestError(..., banned=true)` and return.
    6. On a `RetryAfterError`, sleep for its wait.
    7. Invalid JSON or a normalize error never advances the checkpoint: log it and retry with backoff.
- [ ] **Step 1: Write failing tests** with a fake source, a fake clock and a test store:
  - `TestStartsFromPointerWithoutCheckpoint`
  - `TestResumesFromCheckpoint`
  - `TestAdvancesExactlyOnce`
  - `Test404WaitsAtLeast6sSameSeq`: asserts the slept durations and the same seq requested again.
  - `TestRepeated404Backoff`
  - `TestGapRecordedAfter24h`: an open gap exists, and both UTC days are queued.
  - `TestSequenceUpdatedRefreshes`: the refreshed envelope is upserted.
  - `TestBannedStops`: `Run` returns, and status shows banned.
  - `TestOnKillOnlyWhenChanged`
- [ ] **Step 2: Run.** Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run.** Expected: PASS.
- [ ] **Step 5: Commit** `feat: R2Z2 live ingester with checkpoint, gaps and refreshes`

### Task 7: Archive backfill and retention

**Files:**
- Create: `internal/ingest/backfill.go`, `internal/ingest/retention.go`, `internal/ingest/backfill_test.go`, `internal/ingest/retention_test.go`; add backfill-day methods to `internal/store/ingest.go`

**Interfaces:**
- Produces:
  - Store:
    - `EnsureBackfillRange(ctx, from, to time.Time) error`: inserts missing days as `pending`.
    - `NextBackfillDay(ctx) (time.Time, bool, error)`: newest pending first, plus `unavailable` days whose last attempt is older than 6h.
    - `MarkBackfillDay(ctx, day time.Time, status string, count int) error`
    - `BackfillProgress(ctx) (done, total int, err error)`
    - `CoverageHoles(ctx, since time.Time) ([]Hole, error)`: open gaps plus not-done days on or after `since`.
  - `NewBackfill(c DaySource, st BackfillStore, s killmail.Static, clock Clock) *Backfill`. `DaySource` is `{DayTotals; RawDay}`.
  - `(*Backfill).Run(ctx) error`. Behavior:
    1. On start, ensure the range today−`BackfillDays` … yesterday.
    2. Loop over `NextBackfillDay`. A day missing from `DayTotals`, or a 404, is marked `unavailable`.
    3. Otherwise stream `RawDay` and normalize each killmail with `FromArchive`. Collect `concordKills` (victim character → kill time for kills with a CONCORD attacker), then call `MarkArchiveGanks` and upsert in batches of 1000.
    4. Mark the day `done` with its count.
    5. Memory stays bounded, holding at most one day of normalized kills (about 15k).
  - `RunRetention(ctx, st, retentionDays int, now time.Time) (deleted int64, err error)`: deletes kills before `now − retentionDays − 7d`. `main` runs it daily.
- [ ] **Step 1: Write failing tests:**
  - `TestBackfillNewestFirst`
  - `TestBackfillUnavailableDayRetriedLater`
  - `TestBackfillIdempotent`: running the same day twice gives the same row count.
  - `TestBackfillDoesNotDowngradeLive`
  - `TestBackfillMarksGanks`: the fixture day has a gank plus its CONCORD kill.
  - `TestCoverageHolesIncludesPendingAndGaps`
  - `TestRetentionDeletesOld`
- [ ] **Step 2: Run.** Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run.** Expected: PASS.
- [ ] **Step 5: Commit** `feat: archive backfill from R2Z2 daily files and retention`

### Task 8: ESI client and name cache

**Files:**
- Create: `internal/esi/client.go`, `internal/esi/client_test.go`, `internal/dbschema/sql/005_names.sql`, `internal/store/names.go`, `internal/store/names_test.go`

**Interfaces:**
- Produces:
  - `esi.NewClient(base, userAgent string, httpClient *http.Client) *Client`
  - `(*Client).ResolveNames(ctx, names []string) (map[string]int64, error)`: `POST /universe/ids/` in chunks of 500, keyed by the lowercased name.
  - `(*Client).Affiliations(ctx, ids []int64) (map[int64]Affiliation, error)`: chunks of 1000. `Affiliation` is `{CorporationID, AllianceID int64}`.
  - `(*Client).Names(ctx, ids []int64) (map[int64]string, error)`: chunks of 1000.
  - All three honor the error-limit header.
  - Store:
    - `CachedCharacters(ctx, lowerNames []string) (map[string]Character, error)`
    - `SaveCharacters(ctx, []Character) error`
    - `SaveEntityNames(ctx, map[int64]string) error`
    - `EntityNames(ctx, ids []int64) (map[int64]string, error)`
    - `Character` is `{ID int64; Name string; CorporationID, AllianceID int64; AffiliationCheckedAt time.Time}`
  - `type Resolver struct` with `Resolve(ctx, names []string) (found []Character, unresolved []string, err error)`. It uses the cache first, resolves misses through ESI, and refreshes affiliations older than 1h. If ESI fails, it returns what the cache had, with the rest marked unresolved, and `err == nil`; the failure is logged. It also fills entity names for corps and alliances.
- [ ] **Step 1: Write failing tests:**
  - `TestResolveNamesChunks`: 1200 names make 3 requests.
  - `TestResolverUsesCache`: a second call makes no ESI request.
  - `TestResolverRefreshesStaleAffiliation`
  - `TestResolverESIDownReturnsUnresolved`: the httptest server returns 502, giving `unresolved == names` and no error.
  - `TestErrorLimitPauses`: `X-ESI-Error-Limit-Remain: 5` with reset 3 makes the next call sleep about 3s on the fake clock.
- [ ] **Step 2: Run.** Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run.** Expected: PASS.
- [ ] **Step 5: Commit** `feat: ESI client and character/entity name cache`

### Task 9: Threat scoring (pure)

**Files:**
- Create/extend: `internal/threat/types.go`, `internal/threat/pilot.go`, `internal/threat/verdict.go`, `internal/threat/explain.go`, `internal/threat/threat_test.go`

**Interfaces:**
- Produces:
  ```go
  type Space int // UnknownSpace, Highsec, Lowsec, Nullsec, Wormhole
  type Settings struct {
      Window time.Duration; SpaceFilter string // "all","highsec","lowsec","nullsec","wormhole"
      IncludeStructures, IncludeDeployables, IncludePadding bool
      HighThreatKills, HighThreatGanks int // defaults 3 and 1
  }
  func DefaultSettings() Settings // Window 90d, "all", all includes true, 3, 1
  type KillFact struct {
      Time time.Time; JumpsAway int // -1 = unknown
      Space Space; Labels []string; AttackerCount int
      AttackerShipType, AttackerShipGroup, VictimShipGroup, VictimCategory int32
  }
  type PilotInput struct { CharacterID int64; Name string; CorporationID, AllianceID int64; Resolved bool; Kills []KillFact }
  type Context struct { Now time.Time; Space Space; CoverageHoles bool; EntityRecent map[int64]EntityActivity }
  type EntityActivity struct { Kills, Ganks int; Capped bool }
  type Level string // "unknown","low","caution","high"
  type PilotScore struct {
      CharacterID int64; Name string; Resolved bool
      Kills, Ganks int; LastKill *time.Time
      Hunter, Ganker bool; Score int /*0-100*/; Level Level
      Reasons []string // plain language, most important first, max 3
  }
  type VerdictLevel string // "unknown","quiet","caution","danger"
  type Verdict struct { Level VerdictLevel; Headline string; Driving []int64; Reasons []string; CoverageWarning string }
  type Result struct { Pilots []PilotScore; Verdict Verdict; Groups []GroupSignal }
  type GroupSignal struct { Label string; MemberIDs []int64 } // "2x corp X", "possible fleet: N together"
  func Evaluate(pilots []PilotInput, ctx Context, s Settings) Result
  ```
- Rules (exact weights are the builder's call, but these must hold and be tested):
  - **Filtering.** Only kills inside `s.Window` count. Space filter, structure (category 65), deployable (22) and padding exclusions work as in the old app.
  - **Ganks** are kills labelled `ganked`. **Ganker** means `Ganks ≥ s.HighThreatGanks` (and >0), or ≥2 kills in gank hulls in highsec.
  - **Hunter** means ≥ `s.HighThreatKills` kills that are solo or small gang (labels `solo`, `#:1`, `#:2+`, `#:5+`) against PvE target groups, or made in hunter hulls.
  - **Weighting.** Kills with `#:50+` or `#:100+` contribute at most 10% of a small-gang kill's weight. Kills in the last 48h and kills with `JumpsAway` 0–5 weigh more.
  - **Space profile:**
    - `Highsec`: the verdict is driven by Ganker pilots and gank signals.
    - `Lowsec`, `Nullsec`, `Wormhole`: driven by Hunter pilots.
    - `UnknownSpace`: evaluate as both Highsec and Nullsec and keep the worse verdict.
  - **Verdict levels:**
    - `danger` if any pilot is `high` under the profile.
    - `caution` if any is `caution`.
    - `quiet` otherwise.
    - `unknown` if no pilot is resolved.
  - **Headline:** "Danger: N likely hunters" or "Danger: gankers in local", "Caution: …", or "Looks quiet".
  - **Coverage:** with `ctx.CoverageHoles`, the verdict has `CoverageWarning` "History incomplete for this window. Kills may be missing", and `quiet` becomes `caution`.
  - **Groups:** ≥2 pilots in the same corp, or ≥3 in the same alliance, make a `GroupSignal`, and their combined activity raises each member's score.
  - **Reasons** read like "solo kills on 4 Mining Barges in the last 2 days, 1 jump away".
- [ ] **Step 1: Write failing table tests** in `threat_test.go`:
  - `TestFleetKillsBarelyCount`: 200 kills all `#:100+` in nullsec scores Level `low`, not Hunter.
  - `TestSoloPvEHunterIsDanger`: 4 solo kills on group 463 in the last 2 days, `JumpsAway` 1, nullsec, gives Hunter, Level high, verdict `danger`, and `Reasons[0]` contains "Mining Barge".
  - `TestHunterHullCounts`: 3 kills in group 834 gives Hunter.
  - `TestHighsecGanker`: 1 `ganked` kill in highsec with the default threshold gives `danger` with headline "gankers".
  - `TestHighsecHunterWithoutGanksIsLessSevere`: the same pilot as `TestSoloPvEHunterIsDanger` in highsec gives a verdict lower than or equal to `caution`.
  - `TestUnknownSpaceTakesWorse`: the gank pilot with `UnknownSpace` gives `danger`.
  - `TestWindowExcludesOldKills`: a kill 100d old with a 90d window doesn't count.
  - `TestFiltersStructuresDeployablesPadding`
  - `TestAllUnresolvedIsUnknown`
  - `TestCoverageHolesBlockQuiet`: no kills plus `CoverageHoles` gives `caution` with the warning set.
  - `TestGroupSignals`: 2 in the same corp give one signal.
- [ ] **Step 2: Run** `go test ./internal/threat/ -v`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run.** Expected: PASS.
- [ ] **Step 5: Commit** `feat: threat scoring with hunter/ganker signals and security profiles`

### Task 10: Scan parsing and card building

**Files:**
- Create: `internal/scan/parse.go`, `internal/scan/service.go`, `internal/scan/parse_test.go`, `internal/scan/service_test.go`

**Interfaces:**
- Consumes: `esi.Resolver` (Task 8), `store.AttackerKillsSince` / `EntityKillsSince` (Task 2), `store.CoverageHoles` (Task 7), `staticdata.Snapshot` (Task 3), `threat.Evaluate` (Task 9).
- Produces:
  - `ParseNames(text string) ([]string, error)`:
    - Splits on `\r?\n` and trims spaces and tabs.
    - Drops empty lines and lines that aren't valid EVE names (regex `^[A-Za-z0-9][A-Za-z0-9 '\-.]{1,35}$`).
    - De-duplicates case-insensitively, keeping the first spelling.
    - Returns `ErrTooLarge` over 1000 lines or 64 KiB, and `ErrNoNames` when nothing is left.
  - `type Service struct` built by `NewService(r *esi.Resolver, st *store.Store, snap *staticdata.Snapshot, now func() time.Time)`
  - `(*Service).Card(ctx, names []string, systemID int32 /*0=unknown*/, s threat.Settings) (Card, error)`
  - ```go
    type Card struct {
        SystemID int32; SystemName string; Security float64; Space threat.Space
        Result threat.Result; Rows []Row; Unresolved []string
        Watch Watch // IDs on this card, for live re-scoring
        Hash string  // sha256 of verdict+rows, to detect changes
    }
    type Row struct {
        threat.PilotScore
        CorpName, AllianceName string
        ZkillURL, CorpZkillURL, AllianceZkillURL string
    }
    type Watch struct { Characters, Corporations, Alliances []int64 }
    ```
  - `KillFact.JumpsAway` comes from `snap.JumpsWithin(systemID, 5)`. Outside 5 jumps, or with an unknown system, it's -1.
  - Corp and alliance `EntityRecent` is computed over the last 7 days, as the old app did.
- [ ] **Step 1: Write failing tests:**
  - `TestParseNamesMessyClipboard`: the input `"Bob Hunter \r\n\r\nbob hunter\n\tO'Neil-X.\n<script>\n"` gives `["Bob Hunter","O'Neil-X."]`.
  - `TestParseTooLarge`
  - `TestParseNoNames`
  - `TestCardEndToEnd`: with a test store, a fixture killmail and a fake resolver, the card has 1 row, the Watch contains the pilot's corp, and the zKill URL is `https://zkillboard.com/character/<id>/`.
  - `TestCardUnresolvedWhenESIDown`: no error, all names in `Unresolved`, verdict `unknown`.
  - `TestCardHashStable`: the same inputs give the same `Hash`, and a new kill changes it.
- [ ] **Step 2: Run.** Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run.** Expected: PASS. Also add the benchmark `BenchmarkCard100Pilots` (100 pilots with 20 kills each in the test store) and record its result in the commit message. The target is under 300ms of DB and scoring time.
- [ ] **Step 5: Commit** `feat: scan parsing and card building`

### Task 11: Auth, users and admin user management (port from MemeIndex)

**Files:**
- Create: `internal/dbschema/sql/006_users.sql`, `internal/store/users.go`, `internal/web/auth.go`, `internal/web/auth_handlers.go`, `internal/web/access.go`, `internal/web/handlers_admin_users.go`, `internal/web/*_test.go`, `static/access-needed.html`
- Port from MemeIndex:
  - `internal/client/auth.go`: OAuth state, signed cookies, `session_version` and the session cache.
  - `internal/client/auth_handlers.go`
  - `internal/client/user_store.go`: `CreateUser`, delete with re-add-required, and `session_version` bumps.
  - `dbschema/sql/003`, `005` and `013`, merged into `006_users.sql` with permissions `can_lookup` and `can_manage_users` only.

  Drop anonymous, LAN-trust, audiobook and media-specific parts.

**Interfaces:**
- Produces:
  - `web.Session` is `{UserID, Username, AvatarURL string; CanLookup, CanManageUsers, IsSuperAdmin bool}`, found with `SessionFrom(ctx) (Session, bool)`.
  - Middleware:
    - `requirePage(next)`: redirects to `/auth/login`, or to `/access-needed` when the user can't look up.
    - `requireAPI(perm, next)`: 401 or 403 as JSON.
  - Store:
    - `AddUser(ctx, userID string, canLookup, canManage bool) (User, error)` (clears re-add-required)
    - `UpdateUserPermissions(ctx, userID string, canLookup, canManage bool) error` (bumps `session_version`)
    - `RemoveUser(ctx, userID string) error`: marks re-add-required, bumps the version and deletes the user's tokens and memberships. Those tables arrive in Tasks 12 and 14; add the deletes there through a `store.OnUserRemoved` hook list.
    - `ListUsers(ctx) ([]User, error)`
    - `TouchUser(ctx, discord DiscordUser) (User, bool, error)`: a login for an unknown user does **not** grant anything.
  - Super-admins from `ETS_SUPER_ADMIN_USER_IDS` always have both permissions.
  - Admin API:
    - `GET /api/admin/users`
    - `POST /api/admin/users {user_id, can_lookup, can_manage_users}`: `user_id` must be a 17–20 digit snowflake.
    - `PATCH /api/admin/users/{id}`
    - `DELETE /api/admin/users/{id}`
  - `GET /access-needed` shows the signed-in user's Discord ID with a copy button.
  - `GET /api/me` returns `{user, permissions}`.
- [ ] **Step 1: Write failing tests** (use a fake Discord token and user endpoints via httptest):
  - `TestLoginUnknownUserGetsAccessNeeded`
  - `TestAdminAddsUserByIDThenLoginHasAccess`
  - `TestAddUserRejectsNonSnowflake`
  - `TestRemovedUserCannotSelfReturn`
  - `TestPermissionChangeTakesEffectNextRequest`
  - `TestSuperAdminFromEnv`
  - `TestNonAdminGets403OnAdminAPI`
- [ ] **Step 2: Run.** Expected: FAIL.
- [ ] **Step 3: Implement** the port.
- [ ] **Step 4: Run.** Expected: PASS.
- [ ] **Step 5: Commit** `feat: Discord auth, admin-added users and permissions`

### Task 12: Sessions, channels, scans and settings storage

**Files:**
- Create: `internal/dbschema/sql/007_sessions.sql`, `internal/store/sessions.go`, `internal/store/sessions_test.go`

**Interfaces:**
- Produces (store):
  - `PersonalSession(ctx, userID string) (Session, error)` (creates on first call)
  - `CurrentSession(ctx, userID string) (Session, error)` (the membership row, or else the personal session)
  - `ShareFromPersonal(ctx, userID string) (Session, error)`:
    - Errors with `ErrAlreadyOwnsChannel` if the user owns an open channel, and with `ErrNotInPersonal` if their current session isn't their personal one.
    - Otherwise it creates a shared session with a 32-byte random URL-safe `share_token`.
    - It copies the latest scan per system from the personal session from the last `CardTTL` and moves the owner in.
  - `JoinByToken(ctx, userID, token string) (Session, error)` (`ErrNotFound` for unknown or ended)
  - `Leave(ctx, userID string) error` (back to personal)
  - `EndChannel(ctx, sessionID string) (members []string, err error)` (sets `ended_at` and deletes memberships)
  - `ChannelMembers(ctx, sessionID string) ([]string, error)`
  - `OpenChannels(ctx) ([]Session, error)`
  - `AddScan(ctx, Scan) (Scan, error)`
  - `LatestScansBySystem(ctx, sessionID string, since time.Time) ([]Scan, error)`: one row per `solar_system_id` (0 = unknown system), newest first.
  - `GetSettings(ctx, userID string) (threat.Settings, error)` (defaults when missing)
  - `SaveSettings(ctx, userID string, s threat.Settings) error`
  - `PruneScans(ctx, before time.Time) error`
  - Types:
    - `Session` is `{ID, OwnerUserID string; Shared bool; ShareToken string; CreatedAt time.Time; EndedAt *time.Time}`
    - `Scan` is `{ID int64; SessionID, SubmittedBy, ScannerCharacter string; SystemID int32; PilotNames []string; Source string; CreatedAt time.Time}`
  - Register the hook `OnUserRemoved` (from Task 11) to delete memberships. If the user owns a channel, end it.
- [ ] **Step 1: Write failing tests:**
  - `TestPersonalCreatedOnce`
  - `TestShareCopiesCardsAndMovesOwner`
  - `TestShareOnlyFromPersonal`
  - `TestOneOwnedChannel`
  - `TestJoinAndLeave`
  - `TestEndChannelReturnsEveryone`
  - `TestLatestScansBySystem`: 3 scans in 2 systems give 2 rows, each the newer one.
  - `TestSettingsDefaults`
  - `TestRemovedOwnerEndsChannel`
  - `TestOwnerLeaveKeepsChannelRunning`: the owner leaves, the other members are still in it, and the channel is not ended.
- [ ] **Step 2: Run.** Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run.** Expected: PASS.
- [ ] **Step 5: Commit** `feat: personal sessions, shared channels, scans and settings`

### Task 13: Live hub, SSE and live re-scoring

**Files:**
- Create: `internal/live/hub.go`, `internal/live/hub_test.go`, `internal/web/sse.go`, `internal/web/handlers_scan.go`, `internal/web/handlers_sessions.go`, `internal/web/handlers_scan_test.go`

**Interfaces:**
- Consumes: `scan.Service.Card` (Task 10), store sessions (Task 12), `killmail.Killmail` (Task 2).
- Produces:
  - `type CardSource interface { Card(ctx, names []string, systemID int32, s threat.Settings) (scan.Card, error) }`
  - `NewHub(src CardSource, debounce, cardTTL time.Duration, clock Clock) *Hub`. `live.Clock` has the same shape as `ingest.Clock` (`{Now func() time.Time; Sleep func(ctx, d) error}`). Define it locally rather than importing `ingest`.
  - `(*Hub).Subscribe(sessionID string, v Viewer, initial []store.Scan) *Subscription`
    - `Viewer` is `{UserID string; Settings threat.Settings}`.
    - `Subscription` has `Events() <-chan Event` and `Close()`.
    - `Event` is `{Type string /*"card","card_expired","session_changed"*/; SystemID int32; Card *scan.Card; Raised bool}`.
  - `(*Hub).HasUserPage(sessionID, userID string) bool`
  - `(*Hub).PublishScan(ctx, sc store.Scan)`: scores it for each subscriber of the session, sends a `card`, and replaces that `(session, system)` in the index.
  - `(*Hub).KillCommitted(km killmail.Killmail)`: matches attacker character, corp and alliance IDs against every indexed card's `Watch`. It schedules a re-score of each match, at most once per `debounce` per card, and sends `card` only when `Hash` changed. `Raised` is true when the verdict level went up.
  - `(*Hub).CharactersEnriched(ids []int64)`: same path as `KillCommitted`.
  - `(*Hub).SessionChanged(userIDs []string)`: sends `session_changed` to those users' subscriptions and closes them, so the client reconnects to its new current session.
  - `(*Hub).CloseUser(userID string)`
  - Cards older than `cardTTL` since their scan send `card_expired` and leave the index (checked every 30s).
  - HTTP:
    - `GET /api/stream`: SSE for the caller's current session. It loads the latest scans per system since `now − CardTTL`, sends them as initial `card` events, and pings every 25s.
    - `POST /api/scans {text, system}`: the paste box. It stores the scan in the current session, then `PublishScan`, and returns `{session}`. `system` is a name or ID resolved via `snap.SystemByName`.
    - `GET /api/sessions/current` returns `{session, is_owner, members}`.
    - `POST /api/sessions/share` returns `{share_url}`, where `share_url = PublicBaseURL + "/s/" + token`.
    - `GET /s/{token}`: page route. It joins, then redirects to `/`.
    - `POST /api/sessions/leave`
    - `POST /api/sessions/{id}/end`: the owner or a `can_manage_users` admin. It calls `SessionChanged(members)`.
    - `GET /api/systems?q=`: autocomplete, max 10.
  - Wiring in `main.go`: the live ingester's `onKill` calls `hub.KillCommitted`. A removed user (Task 11 hook) calls `hub.CloseUser`.
- [ ] **Step 1: Write failing tests** with a fake `CardSource` and fake clock:
  - `TestPublishScanReachesAllSubscribers`
  - `TestTwoSystemsTwoCards`
  - `TestKillForWatchedPilotRescores`
  - `TestKillForUnwatchedPilotIgnored`
  - `TestDebounceOnePerWindow`: 50 kills in 1s give 1 re-score.
  - `TestNoEventWhenHashUnchanged`
  - `TestRaisedFlagOnWorseVerdict`
  - `TestCardExpiresAfterTTL`
  - `TestSessionChangedClosesStream`
  - `TestEndChannelMovesMembersHome` (HTTP)
  - `TestStreamSendsInitialCards` (HTTP, reading the SSE body)
- [ ] **Step 2: Run.** Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run.** Expected: PASS.
- [ ] **Step 5: Commit** `feat: live hub with SSE, channel cards and live re-scoring`

### Task 14: Desktop tokens and endpoint

**Files:**
- Create: `internal/dbschema/sql/008_tokens.sql`, `internal/store/tokens.go`, `internal/web/handlers_tokens.go`, `internal/web/handlers_desktop.go`, `internal/web/handlers_desktop_test.go`

**Interfaces:**
- Produces:
  - Store:
    - `CreateToken(ctx, userID, name string) (plain string, tok Token, err error)`: the plain token is `ets_` plus 32 random bytes as base64url, and only its SHA-256 is stored.
    - `ListTokens(ctx, userID string) ([]Token, error)`
    - `RevokeToken(ctx, tokenID, actorUserID string, actorIsAdmin bool) error` (owner or admin only)
    - `UserForToken(ctx, plain string) (userID string, tokenID string, err error)`: **no cache**. It looks up the hash, rejects revoked tokens and users who lack `can_lookup`, and updates `last_used_at` at most once a minute.
  - Register `OnUserRemoved` to revoke all the user's tokens.
  - HTTP:
    - `GET /api/tokens`
    - `POST /api/tokens {name}` returns `{token, id, name}` (the only time the plain token appears).
    - `DELETE /api/tokens/{id}`
    - `GET /api/admin/users/{id}/tokens`
    - `DELETE /api/admin/tokens/{id}`
    - `GET /api/me/endpoint` returns `{url: PublicBaseURL + "/api/v1/scans"}`.
  - `POST /api/v1/scans` follows the spec's contract exactly:
    - **Body:** `{text, system?, character?, client?}`. Auth is `Authorization: Bearer <token>`.
    - **Limits:** a per-token token bucket of 1/s with burst 5 returns `429` with `Retry-After`.
    - **Flow:** `ParseNames` (413 or 422 on failure), then `AddScan` to the user's **current** session with `source "desktop"`, then `PublishScan`.
    - **Response:** `200 {"delivered": hub.HasUserPage(session, user), "url": PublicBaseURL + "/", "session": id}`.
    - **Auth failures:** `401` for an invalid or revoked token, and `403` when the user has lost access.
- [ ] **Step 1: Write failing tests:**
  - `TestTokenShownOnceStoredHashed`
  - `TestDesktopScanDeliveredWhenPageOpen`: subscribe first, then POST, giving `delivered:true` and the subscriber getting a card.
  - `TestDesktopScanNotDeliveredWithoutPage`
  - `TestRevokedTokenRejectedImmediately`: revoke, and the next request is 401.
  - `TestRemovedUserTokenRejected`
  - `TestRateLimit429`
  - `TestDesktopScanGoesToJoinedChannel`
  - `TestMessyTextAccepted`
  - `TestNoNames422`
- [ ] **Step 2: Run.** Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run.** Expected: PASS.
- [ ] **Step 5: Commit** `feat: revocable desktop tokens and scan endpoint`

### Task 15: Label enrichment and approximation report

**Files:**
- Create: `internal/ingest/enrich.go`, `internal/ingest/enrich_test.go`; add to `internal/store/killmails.go`

**Interfaces:**
- Produces:
  - Store:
    - `ArchiveMonthsForCharacters(ctx, ids []int64, since time.Time) (map[int64][]YearMonth, error)`
    - `ApplyEnrichedLabels(ctx, items []EnrichedLabels) (changedCharacterIDs []int64, err error)`: updates only rows with `labels_source='archive'`. `EnrichedLabels` is `{KillmailID int64; Labels []string; NPC, Solo, Awox bool; TotalValue float64}`.
    - `LabelMatchRate(ctx, since time.Time) (ganked, padding float64, n int, err error)`: compares `ArchiveLabels` and `MarkArchiveGanks` with live labels on live rows by recomputing from stored columns. This is an estimate.
  - `NewEnricher(c *zkill.Client, st EnrichStore, onEnriched func([]int64)) *Enricher`
    - `(*Enricher).Queue(characterIDs []int64)`: de-duplicated, with a queue cap of 2000.
    - `(*Enricher).Run(ctx)`: for each queued character and archive month, page `CharacterMonth` (stopping at a page under 200), apply labels, then `onEnriched`. It stops when the client is banned.
  - Wiring: the scan handlers (Tasks 13 and 14) call `enricher.Queue(card.Watch.Characters)` after building a card. `onEnriched` calls `hub.CharactersEnriched`.
- [ ] **Step 1: Write failing tests:**
  - `TestEnrichUpgradesArchiveOnly`
  - `TestEnrichSkipsLive`
  - `TestEnrichQueueDedup`
  - `TestEnrichStopsWhenBanned`
  - `TestEnrichNotifiesHub`
- [ ] **Step 2: Run.** Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run.** Expected: PASS.
- [ ] **Step 5: Commit** `feat: lazy zKill label enrichment for scanned pilots`

### Task 16: Main scan screen (frontend)

**Files:**
- Create: `static/index.html`, `static/app.js`, `static/styles.css`, `tsconfig.json` (if not done), `scripts/app-source.cjs` (loads `static/*.js` into a VM with DOM stubs, as MemeIndex does), `scripts/app.test.cjs`

**Interfaces:**
- Consumes:
  - `GET /api/me`, `GET /api/stream` (SSE event types from Task 13), `POST /api/scans`
  - `GET /api/systems`
  - `GET|PUT /api/me/settings`. Add `handlers_settings.go`, which reads and writes `store.GetSettings`/`SaveSettings` as JSON `{window:"90d", space_filter, include_structures, include_deployables, include_padding, high_threat_kills, high_threat_ganks, alert_sound}`.
  - `GET /api/sessions/current`, `POST /api/sessions/share|leave`, `POST /api/sessions/{id}/end`
- Produces (pure functions in `app.js`, tested by node):
  - `renderCard(card) -> string` (HTML)
  - `tabTitle(cards) -> string`: the worst verdict, for example `"⚠ 2 HIGH · Tama"`, or `"Quiet · Tama"`.
  - `sortCards(cards) -> cards`: newest first.
  - `shouldAlert(event, settings) -> boolean`: true for a new `danger` card or `Raised` going up to danger, when `alert_sound` is on.
- Layout follows the spec's sketch:
  - A session bar with Share, Leave and End.
  - A window select (7d/30d/90d/1y) and the filters.
  - One card per system: header "SYSTEM (sec class) · scanned by X · age", verdict banner with the driving pilots and reasons, then rows (pilot, corp/alliance, kills, ganks, last kill, threat) linking to zKill.
  - Coverage warning text when present.
  - A paste box and system picker at the bottom.
  - Rows whose card was `Raised` flash briefly.
  - EventSource reconnects automatically, and on `session_changed` it refetches `/api/sessions/current`.
- [ ] **Step 1: Write failing node tests:**
  - `renderCard escapes pilot names (<script>)`
  - `renderCard shows coverage warning`
  - `renderCard links pilot/corp/alliance to zkill`
  - `tabTitle picks worst verdict across cards`
  - `shouldAlert only on new or raised danger with sound on`
  - `sortCards newest first`
- [ ] **Step 2: Run** `node --test scripts/*.test.cjs`. Expected: FAIL.
- [ ] **Step 3: Implement** the page, `app.js` and styles. It must be readable at a glance on a second monitor (large verdict banner, high-contrast levels), and work at 1280px and at 800px wide.
- [ ] **Step 4: Run** the node tests and `npx --yes -p typescript@5.9.3 tsc -p tsconfig.json`. Expected: PASS. Then, as a manual check, `task docker-dev-up`, sign in with the dev super-admin, paste the 4 sample pilots (`EvoK3R`, `Queen Shiro`, `uff ae`, `Zanarkand`) with system `Tama`, and see a card with a verdict.
- [ ] **Step 5: Commit** `feat: main scan screen with live cards`

### Task 17: Profile and admin pages, data health

**Files:**
- Create: `static/profile.html`, `static/profile.js`, `static/admin.html`, `static/admin.js`, `internal/web/handlers_admin_health.go`, `internal/web/handlers_admin_channels.go`, `internal/web/handlers_admin_health_test.go`, `scripts/admin.test.cjs`

**Interfaces:**
- Consumes:
  - The token APIs (Task 14) and the admin user APIs (Task 11)
  - `store.OpenChannels` / `EndChannel` (Task 12)
  - `store.IngestStatus`, `BackfillProgress`, `OpenGaps`, `LabelMatchRate`
  - `zkill.Client.Banned()`
- Produces:
  - `GET /api/admin/health` returns `{live:{checkpoint, last_kill_time, lag_seconds, error, banned, ban_reason}, backfill:{done,total}, gaps:[{from,to}], labels:{ganked_match, padding_match, sample}, enrichment:{queued}}`.
  - `GET /api/admin/channels`
  - `POST /api/admin/channels/{id}/end`
  - **Profile page:**
    - The endpoint URL with a copy button (`/api/me/endpoint`).
    - Token create, with a name field. The plain token shows once with a copy button and a "you won't see this again" note.
    - A token list with last used and revoke.
    - Filter defaults.
  - **Admin page:**
    - An "add user by Discord ID" form with permission checkboxes.
    - A users table with permissions, last active, tokens (revoke) and remove.
    - A channels table with end.
    - A data health panel.
- [ ] **Step 1: Write failing tests:**
  - `TestAdminHealthShape`
  - `TestAdminHealthShowsBan`
  - `TestAdminEndAnyChannel`
  - Node: `admin add-user form rejects non-numeric id`, `profile shows plain token once then hides it`.
- [ ] **Step 2: Run.** Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** Go and node tests plus `tsc`. Expected: PASS.
- [ ] **Step 5: Commit** `feat: profile tokens page and admin panel with data health`

### Task 18: Wire everything, publish image, docs, first release

**Files:**
- Modify: `main.go`, `docker-compose.yml`, `.env.example`, `README.md`
- Create: `.github/workflows/docker-publish.yml` (from MemeIndex, image `ghcr.io/coop25/eve-threat-server`, tags on `v*` and `latest` on master), `internal/app/app_test.go` (smoke test)

**Interfaces:**
- Consumes: everything above.
- [ ] **Step 1: Write failing smoke test** `TestAppStartsAndServes`:
  - Starts the full app against the test DB with a fake R2Z2 and ESI (httptest).
  - Static data comes from the Task 3 fixture.
  - Feeds one live envelope, then asserts that `/healthz` is 200 and the killmail was stored.
  - Asserts that an authenticated test user's `POST /api/scans` for that kill's attacker returns a card with Kills == 1.
- [ ] **Step 2: Run.** Expected: FAIL.
- [ ] **Step 3: Implement the wiring in `main.go`:**
  - Load static data at startup, then every 24h.
  - Start the live ingester, backfill, the daily retention job, the enricher and hourly scan pruning, each guarded by its `ETS_*` switch, with `errgroup` and graceful shutdown.
  - Hook `onKill` into `hub.KillCommitted`.
  - Hook the user-removed hooks into the token, membership and hub cleanup.
  - Serve a second listener on `ETS_LOCAL_ADDR` when set, as MemeIndex does: cookies without `Secure` and the OAuth redirect built from the request host, for that listener only.
  - Make `.env.example` document every `ETS_*` variable plus `POSTGRES_*` and `CLOUDFLARE_TUNNEL_TOKEN`.
  - Have the README cover:
    - setup (the Discord app and its redirect URL),
    - Cloudflare Tunnel,
    - first-start backfill time,
    - how to add users,
    - desktop endpoint setup,
    - a placeholder for the measured disk usage.
- [ ] **Step 4: Run** `go test ./...`, the node tests and `tsc`. Expected: PASS. Then `docker compose up -d` locally with a real `.env`:
  - Confirm live kills arrive: admin health `lag_seconds` < 120.
  - Let backfill run for one day, then record the DB size (`SELECT pg_database_size(current_database())`) in the README, extrapolated to 365 days.
- [ ] **Step 5: Commit** `feat: wire services, publish image, document setup`, push, open a PR, then merge after CI and review. Tag `v0.1.0` (`v0.1.0 (minor): first release`), confirm the GHCR image publishes, and report the image tag.

---

## Follow-on (separate plan)

The eve-maj-preview changes (clipboard watcher, endpoint and token settings, sending to `POST /api/v1/scans`) get their own spec and plan after this server ships, as the design says.
