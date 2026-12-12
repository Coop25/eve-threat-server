# eve-threat-server

Self-hosted EVE Online local threat assessment: a year of zKillboard killmails kept current from the live feed, a live safety verdict for local, Discord-gated access.

Design: [docs/superpowers/specs/2026-12-11-eve-threat-server-design.md](docs/superpowers/specs/2026-12-11-eve-threat-server-design.md)
Plan: [docs/superpowers/plans/2026-12-11-eve-threat-server.md](docs/superpowers/plans/2026-12-11-eve-threat-server.md)

## Development

Requirements: Go 1.27.4, Docker, [Task](https://taskfile.dev), Node 22.

```sh
cp .env.example .env     # fill in ETS_SESSION_SECRET (>= 32 bytes) at least
task dev-db-up           # Postgres 17 on 127.0.0.1:55432
task run                 # run the app
task test                # go test ./... + node tests, against the dev DB
```

Integration tests read `ETS_TEST_DATABASE_URL` and skip when it is unset. Each
test creates and drops its own `ets_test_<random>` schema, so any scratch
database works, for example
`ETS_TEST_DATABASE_URL=postgres://ets:ets@localhost:55432/ets?sslmode=disable`.

Frontend checks (no build step; `static/*.js` files start with `// @ts-check`):

```sh
node --test scripts/*.test.cjs
npx --yes -p typescript@5.9.3 tsc -p tsconfig.json
```

## Deployment

`docker compose up -d` starts Postgres and the app (`ghcr.io/coop25/eve-threat-server`);
`docker compose --profile tunnel up -d` adds Cloudflare Tunnel (set
`CLOUDFLARE_TUNNEL_TOKEN`). See `.env.example` for every setting. Health check:
`GET /healthz`.

Login rate limiting is per client IP. Behind the tunnel every request arrives from cloudflared, so compose pins cloudflared to `172.28.0.2` on its own network and sets `ETS_TRUSTED_PROXIES` to that address and `ETS_CLIENT_IP_HEADER` to `CF-Connecting-IP`. The header is trusted only from the listed proxies; from anyone else it is ignored, so a client cannot choose its own bucket. Without this, all users would share one bucket and one noisy client could block everyone's login.
