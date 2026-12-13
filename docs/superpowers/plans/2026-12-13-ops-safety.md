# Ops and Safety Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Nightly database backups, a Prometheus metrics listener, Discord alerts for ban/stall/gap, staticcheck in CI, and a gated scan latency test.

**Architecture:** Backups are a compose sidecar (no app code). Metrics are a tiny hand-written registry in `internal/metrics`, fed by optional hooks on the zkill, esi, scan and live packages and by DB callback gauges wired in `internal/app`, served on its own listener. Alerts are a polling watcher in `internal/alerts` that posts transitions to a Discord webhook.

**Tech Stack:** Go 1.27, pgx v5, Postgres 17, Docker Compose, GitHub Actions.

**Spec:** `docs/superpowers/specs/2026-12-13-ops-safety-design.md`

## Global Constraints

- No new Go module dependencies (staticcheck runs via `go run …@version` in CI/Taskfile only).
- New settings, all optional: `ETS_BACKUP_DIR` (named volume), `ETS_BACKUP_HOUR`=3 (UTC), `ETS_BACKUP_KEEP`=7, `ETS_BACKUP_ON_START`=false, `ETS_METRICS_ADDR` (blank = off), `ETS_ALERT_WEBHOOK_URL` (blank = off, must be https), `ETS_ALERT_STALL`=15m.
- The webhook URL never appears in logs, errors, or API output.
- Metrics are never served on the public or LAN listener.
- Every new setting is documented in `.env.example`, `docker-compose.yml` and the README.
- UI and message wording says "capsuleer", never "pilot".
- Packages zkill, esi, scan, live must not import `internal/metrics`; they expose hooks, `app` wires them.

## Review Focus

1. Backup run fails mid-dump (DB down, disk full) → partial file is removed, no rotation, older dumps intact. (Task 6 script test.)
2. Alert watcher's state source errors (DB down) → no alert flapping, no recovery message sent; the tick is skipped. (Task 5 test `TestSourceErrorSendsNothing`.)
3. Webhook returns 429 or 5xx → one retry honouring `retry_after`, then give up without logging the URL. (Task 5 test `TestDiscordRetryAndRedaction`.)
4. A stored ban at startup (ingest never starts) → banned alert fires, stalled alert does not also fire. (Task 5 test `TestBannedSuppressesStall`.)
5. A DB callback gauge times out → the scrape still returns every other series and counts the error. (Task 2 test `TestGaugeFuncErrorSkipped`.)

---

### Task 1: staticcheck in CI

**Files:**
- Modify: `.github/workflows/ci.yml` (lint job), `Taskfile.yml`
- Modify: any Go file staticcheck flags

- [ ] **Step 1:** Run `go run honnef.co/go/tools/cmd/staticcheck@2026.1 ./...` (use the newest release that supports go 1.27; pin that exact version everywhere below). Record findings.
- [ ] **Step 2:** Fix each finding. For a deliberate choice, add `//lint:ignore <check> <reason>` on that line instead.
- [ ] **Step 3:** Run staticcheck again. Expected: no output, exit 0. Run `go test ./...` and `go vet ./...`: pass.
- [ ] **Step 4:** Add a CI step after Vet in the `lint` job: `run: go run honnef.co/go/tools/cmd/staticcheck@<pinned> ./...`. Add `task lint` running `gofmt -l .` (fail on output), `go vet ./...`, and the same staticcheck command.
- [ ] **Step 5:** Commit `ci: run staticcheck; fix its findings`.

### Task 2: `internal/metrics` registry

**Files:**
- Create: `internal/metrics/metrics.go`, `internal/metrics/metrics_test.go`

**Interfaces:**
- Produces:
  - `func NewRegistry() *Registry`
  - `func (r *Registry) Counter(name, help string, labels ...string) *Counter`; `func (c *Counter) Inc(values ...string)`; `func (c *Counter) Add(v float64, values ...string)`
  - `func (r *Registry) Gauge(name, help string, labels ...string) *Gauge`; `func (g *Gauge) Set(v float64, values ...string)`
  - `type Sample struct { Values []string; Value float64 }`
  - `func (r *Registry) GaugeFunc(name, help string, labels []string, fn func(ctx context.Context) ([]Sample, error))`
  - `func (r *Registry) Histogram(name, help string, buckets []float64) *Histogram`; `func (h *Histogram) Observe(v float64)`
  - `func (r *Registry) Handler() http.Handler`
  - `var DefaultDurationBuckets = []float64{0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10}`

Rules: Prometheus text format 0.0.4 (`Content-Type: text/plain; version=0.0.4; charset=utf-8`); series sorted by name, label sets sorted by their joined values; label values escaped (`\\`, `\"`, `\n`); wrong number of label values panics (programmer error); duplicate name panics. Handler: GET/HEAD only (405 otherwise); GaugeFuncs run with a 5 s timeout; a failing GaugeFunc emits no samples and increments the built-in counter `ets_metrics_scrape_errors_total{metric="<name>"}`. All types safe for concurrent use.

- [ ] **Step 1: Write the failing tests**

```go
func TestExposition(t *testing.T) {
	r := NewRegistry()
	c := r.Counter("ets_x_total", "X things.", "code")
	c.Inc("2xx"); c.Inc("2xx"); c.Inc("404")
	g := r.Gauge("ets_y", "Y.")
	g.Set(1.5)
	h := r.Histogram("ets_d_seconds", "D.", []float64{0.5, 1})
	h.Observe(0.2); h.Observe(0.7); h.Observe(3)
	body := scrape(t, r) // GET via httptest, returns body; asserts 200 and content type
	for _, want := range []string{
		"# HELP ets_x_total X things.\n# TYPE ets_x_total counter\n",
		`ets_x_total{code="2xx"} 2` + "\n",
		`ets_x_total{code="404"} 1` + "\n",
		"# TYPE ets_y gauge\nets_y 1.5\n",
		`ets_d_seconds_bucket{le="0.5"} 1` + "\n",
		`ets_d_seconds_bucket{le="1"} 2` + "\n",
		`ets_d_seconds_bucket{le="+Inf"} 3` + "\n",
		"ets_d_seconds_sum 3.9\n",
		"ets_d_seconds_count 3\n",
	} { if !strings.Contains(body, want) { t.Errorf("missing %q in\n%s", want, body) } }
	if strings.Index(body, "ets_d_seconds") > strings.Index(body, "ets_x_total") { t.Error("series not sorted by name") }
}
func TestLabelEscaping(t *testing.T) // value `a"b\c` + "\n" renders as `a\"b\\c\n`
func TestGaugeFuncErrorSkipped(t *testing.T) // one GaugeFunc errors, another returns {Values:["done"],Value:3} with label "status": body has `ets_ok{status="done"} 3`, has no `ets_bad`, has `ets_metrics_scrape_errors_total{metric="ets_bad"} 1`
func TestGaugeFuncTimeout(t *testing.T) // fn blocks on <-ctx.Done() and returns ctx.Err(): scrape returns within 6 s with the error counted
func TestHandlerRejectsPost(t *testing.T) // POST -> 405
func TestWrongLabelCountPanics(t *testing.T)
```

- [ ] **Step 2:** `go test ./internal/metrics/` → FAIL (undefined).
- [ ] **Step 3:** Implement in `internal/metrics/metrics.go`. Format floats with `strconv.FormatFloat(v, 'g', -1, 64)`, `+Inf` for the last bucket.
- [ ] **Step 4:** `go test -race ./internal/metrics/` → PASS.
- [ ] **Step 5:** Commit `feat(metrics): minimal Prometheus registry`.

### Task 3: Hooks in zkill, esi, scan, live

**Files:**
- Modify: `internal/zkill/client.go`, `internal/zkill/client_test.go`
- Modify: `internal/esi/client.go`, `internal/esi/client_test.go`
- Modify: `internal/scan/service.go`, `internal/scan/service_test.go`
- Modify: `internal/live/hub.go`, `internal/live/hub_test.go`

**Interfaces:**
- Produces:
  - `zkill.Options.Observe func(kind, outcome string)`; kind is `"r2z2"` or `"api"`; outcome is one of `"2xx"`, `"404"`, `"429"`, `"403"`, `"5xx"`, `"other"`, `"error"` (transport error, timeout or stall). Called once per HTTP attempt in `do`; nil is allowed. `get` passes the kind (`s == &c.api` → `"api"`).
  - `esi.Client.Observe func(outcome string)` (exported field, outcome `"2xx"`, `"4xx"`, `"5xx"`, `"error"`), and `func (c *Client) ErrorLimitRemain() (remain int, ok bool)`: the last `X-ESI-Error-Limit-Remain` seen; ok false before any.
  - `func (s *Service) SetOnCardScored(f func(d time.Duration))`: called from `card()` (full cards only, not `QuickCard`) with the total time, after a successful build.
  - `func (h *Hub) Streams() int`: open subscriptions across all sessions.

- [ ] **Step 1: Write failing tests**
  - `TestObserveOutcomes` (zkill): httptest server answering 200, 404, 429, 500 on four paths, then a closed server for `error`; drive through the existing public fetch functions; assert the recorded `(kind,outcome)` list in order, kinds `r2z2` for R2Z2 calls and `api` for a query-API call.
  - `TestObserveAndErrorLimit` (esi): server sets `X-ESI-Error-Limit-Remain: 87` and returns 200 then 502; assert outcomes `["2xx","5xx"]` and `ErrorLimitRemain() == (87, true)`; a fresh client returns `(0, false)`.
  - `TestOnCardScoredCalledForFullCardOnly` (scan, DB): `Card` triggers it once with d > 0; `QuickCard` does not.
  - `TestStreamsCount` (live): subscribe two pages in two sessions → 2; close one → 1.
- [ ] **Step 2:** Run `go test ./internal/zkill/ ./internal/esi/ ./internal/scan/ ./internal/live/` → the new tests fail to compile.
- [ ] **Step 3:** Implement. ESI stores remain under its existing mutex.
- [ ] **Step 4:** Same command → PASS (scan test skips without `ETS_TEST_DATABASE_URL`; CI runs it).
- [ ] **Step 5:** Commit `feat: observation hooks for metrics`.

### Task 4: Metrics listener and wiring

**Files:**
- Modify: `internal/config/config.go`, `internal/config/config_test.go`
- Create: `internal/app/metrics.go`
- Modify: `internal/app/app.go`, `internal/app/app_test.go`
- Modify: `.env.example`, `docker-compose.yml`, `README.md`

**Interfaces:**
- Consumes: Task 2 registry; Task 3 hooks.
- Produces: `config.Config.MetricsAddr string` (`envconfig:"METRICS_ADDR"`); `app.Options.MetricsListener net.Listener` (enables the listener even when `MetricsAddr` is blank, for tests); `func newMetrics(version string, st *store.Store, zc *zkill.Client, ec *esi.Client, cards *scan.Service, hub *live.Hub, enr *ingest.Enricher) (*metrics.Registry, *metrics.Counter)` in `internal/app/metrics.go`, returning the registry and the `ets_alerts_sent_total{condition}` counter for Task 5.

Series exactly as in the spec table. DB gauges are GaugeFuncs: lag and last success from `NewestKillTime` / `IngestStatus`; open gaps = `len(CoverageHolesAt(now-365d, now))`; backfill days from `BackfillStatusCounts` (one sample per status); enrichment queue from `enr.QueueLen()` (0 when enr is nil). `ets_zkill_banned` is 1 when `zc.Banned()` or the stored ban flag. `ets_esi_error_limit_remain` is omitted until ok.

The listener is a plain `http.Server` serving `reg.Handler()` at `/metrics` only (404 elsewhere), started with the others and shut down with them; it never goes through `web.NewServer` or `MarkLocal`.

- [ ] **Step 1: Write failing tests**
  - Config: `ETS_METRICS_ADDR=:9090` loads; blank is allowed.
  - `TestMetricsListener` in `app_test.go` (DB, modelled on `TestAppStartsAndServes`): start with `MetricsListener`; GET `/metrics` → 200 and body contains `ets_build_info{version="test"} 1`, `ets_zkill_banned 0`, `ets_live_streams 0`; GET `/` on the metrics listener → 404; GET `/metrics` on the public listener → not 200 with a metrics body (404 or the app's own response).
- [ ] **Step 2:** `go test ./internal/config/ ./internal/app/` → FAIL.
- [ ] **Step 3:** Implement; wire hooks (`zkill.Options.Observe`, `esiClient.Observe`, `cards.SetOnCardScored`) in `Run`. The ESI client is currently built inline: hoist it to a variable.
- [ ] **Step 4:** Same command → PASS; `go test ./...` → PASS.
- [ ] **Step 5:** Docs: `.env.example` (new "Monitoring" section), compose `app` env `ETS_METRICS_ADDR: ${ETS_METRICS_ADDR:-}`, README "Metrics" section with a Prometheus scrape example (`app:9090` from inside the compose network; publish the port only on the LAN) and the series table.
- [ ] **Step 6:** Commit `feat(metrics): /metrics on its own listener`.

### Task 5: Discord alerts

**Files:**
- Create: `internal/alerts/alerts.go`, `internal/alerts/discord.go`, `internal/alerts/alerts_test.go`, `internal/alerts/discord_test.go`
- Modify: `internal/config/config.go`, `internal/config/config_test.go`, `internal/app/app.go`
- Modify: `.env.example`, `docker-compose.yml`, `README.md`

**Interfaces:**
- Consumes: Task 4's `*metrics.Counter` for `ets_alerts_sent_total`.
- Produces:
  - `type Gap struct { ID int64; Start, End time.Time }`
  - `type State struct { Banned bool; BanReason string; LiveOn bool; HasCheckpoint bool; LastSuccess time.Time; Gaps []Gap }`
  - `type Notifier interface { Notify(ctx context.Context, text string) error }`
  - `func NewWatcher(src func(context.Context) (State, error), n Notifier, o Options) *Watcher` with `type Options struct { Stall time.Duration; AdminURL string; Now func() time.Time; OnSent func(condition string) }`
  - `func (w *Watcher) Check(ctx context.Context) error` (one tick; `app` runs it with `w.every("alerts", time.Minute, …)`)
  - `func NewDiscord(url string, client *http.Client) *Discord`; `(*Discord).Notify`
  - `config.Config.AlertWebhookURL string` (`ALERT_WEBHOOK_URL`), `AlertStall time.Duration` (`ALERT_STALL`, default `15m`, must be > 0)

Watcher rules (conditions `banned`, `stalled`, `gap`):
- banned = `State.Banned`. Sends "zKillboard refused this server (HTTP 403): all zKillboard traffic is stopped. <reason>" on false→true, "zKillboard traffic is running again." on true→false.
- stalled = `LiveOn && HasCheckpoint && !Banned && now-LastSuccess > Stall`. "The live killmail feed has had no success for <dur rounded to minutes>. Scans may miss recent kills." / "The live killmail feed is current again."
- gap: each gap ID not seen before sends "Ingest gap recorded: <start> to <end> UTC. It will be backfilled from the daily archives." When the set goes from non-empty to empty: "All ingest gaps are backfilled."
- Initial state is all-ok with no gaps seen, so a restart while bad re-alerts once.
- Every message ends with `\n<AdminURL>` when AdminURL is set (`ETS_PUBLIC_BASE_URL` trimmed + `/admin`).
- A src error: log, send nothing, keep previous state. A Notify error: log; the transition still counts as handled (no resend every minute). `OnSent` is called per successful send.

Discord rules: POST JSON `{"content": text, "username": "eve-threat-server", "allowed_mentions": {"parse": []}}`; content truncated to 2000 runes; 10 s timeout per attempt; on 429 wait `retry_after` seconds from the JSON body (fallback `Retry-After` header, then 5 s, capped at 60 s) and retry once; on 5xx or transport error retry once after 5 s; errors read `alert webhook: HTTP <code>` or `alert webhook: request failed` and never include the URL (unwrap `*url.Error` to drop it). A `Sleep func(ctx, d) error` field lets tests skip waits.

- [ ] **Step 1: Write failing tests** (fake notifier records texts; fake clock)
  - `TestBannedTransitions`: ok → banned → banned → ok sends exactly two messages, the first containing the reason, the second "running again".
  - `TestStallAfterThreshold`: LastSuccess 14m ago → nothing; 16m → one "no success for 16m"; recovers → one "current again".
  - `TestStallNeedsCheckpointAndLiveOn`: LiveOn false or HasCheckpoint false with old LastSuccess → nothing.
  - `TestBannedSuppressesStall`: Banned with stale LastSuccess → only the banned message.
  - `TestGapEachOnceThenAllClear`: gaps {1} → one; {1,2} → one more (for 2); {} → "All ingest gaps are backfilled."; {} again → nothing.
  - `TestSourceErrorSendsNothing`: bad state, then src error, then same bad state → one message total; ok, src error → no recovery message.
  - `TestAdminURLAppended`.
  - `TestDiscordPayload`: httptest asserts method POST, JSON fields above, content of 2500 runes is cut to 2000.
  - `TestDiscordRetryAndRedaction`: 429 `{"retry_after":1.5}` then 204 → nil, two requests, slept 1.5 s; 500 twice → error whose text does not contain the server URL; closed server → error without the URL.
  - Config: https URL ok; `http://…` → error mentioning `ETS_ALERT_WEBHOOK_URL`; `ETS_ALERT_STALL=0` → error.
- [ ] **Step 2:** `go test ./internal/alerts/ ./internal/config/` → FAIL.
- [ ] **Step 3:** Implement. In `app.Run`, when `AlertWebhookURL` is set, build the source from `st.IngestStatus`, `zc.Banned()`, `cfg.IngestLive`, `st.OpenGaps`, and start the worker; log "alerts: Discord webhook on" (no URL).
- [ ] **Step 4:** `go test -race ./...` → PASS.
- [ ] **Step 5:** Docs: `.env.example`, compose env passthrough for both settings, README "Alerts" section (how to make a Discord channel webhook, what is sent).
- [ ] **Step 6:** Commit `feat(alerts): Discord webhook for ban, stalled feed and ingest gaps`.

### Task 6: Backup sidecar

**Files:**
- Modify: `docker-compose.yml`, `.env.example`, `README.md`
- Create: `scripts/backup.test.sh` (runs the compose script with a fake `pg_dump`)

The script is inline in compose (`entrypoint: ["sh", "-c", "<script>"]`, `$$` for shell `$`). Behaviour:
- Validate `ETS_BACKUP_HOUR` is an integer 0–23 and `ETS_BACKUP_KEEP` an integer ≥ 1, else print `backup: ETS_BACKUP_HOUR must be 0-23` (or KEEP message) and exit 1.
- `run_backup`: `f=/backups/ets-$(date -u +%Y%m%d-%H%M%S).dump`; `pg_dump -Fc -f "$f.partial"`; on success `mv "$f.partial" "$f"`, then delete all but the newest KEEP `ets-*.dump` (sorted by name); on failure `rm -f "$f.partial"`, log `backup: pg_dump failed`, keep everything.
- Also delete stale `*.partial` at start.
- If `ETS_BACKUP_ON_START=true`, run once immediately.
- Loop: compute seconds until the next `HH:00:00` UTC (if now is past it today, tomorrow), sleep, run.
- Service: image `postgres:17`, `restart: unless-stopped`, `depends_on: postgres: condition: service_healthy`, `networks: [ets]`, env `PGHOST: postgres`, `PGUSER/PGPASSWORD/PGDATABASE` from the `POSTGRES_*` defaults, the three `ETS_BACKUP_*` settings, `volumes: - ${ETS_BACKUP_DIR:-ets-backups}:/backups`; top-level `volumes: ets-backups: name: eve-threat-server-backups`.

- [ ] **Step 1: Write `scripts/backup.test.sh`**: extracts the script with `docker compose config --format json | node -e` if docker is available, else parses `docker-compose.yml` with a small node YAML-free extraction (the entrypoint's third element, `$$` → `$`); runs it with a temp `/backups` replacement (`BACKUP_DIR` env override defaulting to `/backups`), `ETS_BACKUP_ON_START=true`, a fake `pg_dump` on `PATH`, and `sleep` stubbed to exit the loop. Cases: (a) success → one `.dump`, no `.partial`; (b) 9 existing dumps, KEEP=7 → 7 left, oldest removed; (c) fake `pg_dump` writes then exits 1 → no new `.dump`, no `.partial`, previous 7 untouched; (d) `ETS_BACKUP_HOUR=24` → exit 1 with the message.
- [ ] **Step 2:** `sh scripts/backup.test.sh` → FAIL (no backup service).
- [ ] **Step 3:** Add the service, script and volume.
- [ ] **Step 4:** `sh scripts/backup.test.sh` → all cases PASS; `docker compose config -q` (if docker is available) → exit 0.
- [ ] **Step 5:** Docs: `.env.example` "Backups" section; README "Backups" with where files go, size note (a compressed dump is a fraction of the database volume; check `docker system df -v`), and restore: stop `app`, `docker compose exec -T postgres pg_restore --clean --if-exists -U ets -d ets < ets-….dump`, start `app`. Add the test script to CI's frontend job (`sh scripts/backup.test.sh`).
- [ ] **Step 6:** Commit `feat(compose): nightly pg_dump backups`.

### Task 7: Scan latency gate

**Files:**
- Create: `internal/scan/seed_test.go`
- Modify: `internal/scan/service_test.go` (replace `BenchmarkCard100Pilots`), `.github/workflows/ci.yml`, `Taskfile.yml`

**Interfaces:**
- Produces (test-only): `func seedYear(tb testing.TB, st *store.Store) (names []string, chars map[string]store.Character)`.

Seed with SQL `generate_series` in one transaction, after `newEnv` plus ~2,000 extra systems (`ReplaceStatic` with the existing types): 300,000 killmails spread uniformly over the 365 days before `testNow`, random systems, `labels_source='live'`, 4 attackers each (1.2M attacker rows) drawn from 20,000 background character IDs; then the 100 scanned capsuleers (IDs 2000–2099, `Capsuleer NN`) get extra attacker rows on existing killmails: capsuleer i gets `floor(500 * (i/99)^3)` kills (most few, a handful hundreds). `ANALYZE` after seeding. `chars` maps lower-case names to `store.Character` with corps and alliances as the current benchmark does.

- [ ] **Step 1:** Write `TestCardLatencyBudget`: `seedYear`; `NewService(fakeResolver{chars}, …)`; one warm-up `Card`; 5 timed runs of `Card(ctx, names, sysJita, threat.DefaultSettings())`; fail if the median exceeds 2 s, logging all 5 durations. Skip when `testing.Short()`. Rewrite `BenchmarkCard100Pilots` to use `seedYear`.
- [ ] **Step 2:** Run against a real DB: `ETS_TEST_DATABASE_URL=… go test -run TestCardLatencyBudget -v ./internal/scan/`. Expected: PASS with medians logged. If it fails, that is a real finding: stop and report it rather than raising the threshold.
- [ ] **Step 3:** CI: the existing `go test -race ./...` already runs it; confirm the Go job's time stays reasonable (seed under ~30 s). Add `task bench`: `go test -run '^$' -bench BenchmarkCard100Pilots -benchtime 10x ./internal/scan/` with the test DB env.
- [ ] **Step 4:** Commit `test(scan): latency gate on a year of seeded killmails`.

### Task 8: Release notes check

- [ ] Run `go test -race ./...`, `node --test scripts/*.test.cjs`, `sh scripts/backup.test.sh`, `task lint` equivalent commands. All pass.
- [ ] README table of settings is complete against `config.Config` and compose.
