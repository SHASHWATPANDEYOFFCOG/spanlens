# Spanlens

An OpenTelemetry-native backend for traces and logs: standard OTLP ingest, Redpanda, ClickHouse, tail sampling, and a fast investigation UI.

> **Status: week 1 of 8 (foundations).** There is no ingest path or trace UI yet. The table below shows what exists and how it was verified; [docs/PROGRESS.md](docs/PROGRESS.md) has the command output.

## Feature status

| Area | Status |
| --- | --- |
| Accounts: sign up, sign in, rotating refresh cookie, logout | Built, tested (unit, integration, API smoke test) |
| Workspaces, roles, ingest and query API keys | Built, tested (unit, integration) |
| PostgreSQL control-plane schema | Built, migrations verified (apply twice, reset, apply) |
| ClickHouse telemetry schema | Written from the spec; first applied by CI |
| Web app: sign in, sign up, API keys | Built; component tests and production build pass |
| Demo shop (Node.js, Go, Python) with fault flags | Built; verified exporting to a local Collector |
| Docker Compose stack | Written; first started by CI |
| OTLP ingest, processor, tail sampling | Not started (weeks 2 and 5) |
| Trace search, waterfall, logs | Not started (week 3) |
| Services, service map, alerts | Not started (week 6) |

## Architecture

```mermaid
flowchart LR
  SDK[OTel SDKs / Collector] -->|OTLP gRPC 4317, HTTP 4318| I[ingest]
  I -->|spans.v1, logs.v1 keyed by trace ID| R[(Redpanda)]
  R --> P[processor: tail sampling, batch insert]
  P --> C[(ClickHouse)]
  W[Next.js app] --> A[api]
  A --> C
  A --> PG[(PostgreSQL control plane)]
  A --> RD[(Redis)]
```

The full design, including the reasons behind each choice, is in [docs/PROMPT.md](docs/PROMPT.md).

## Versions

Go 1.27.5 · Next.js 16.5.1 · React 19.3.1 · Tailwind CSS 4.3.3 · PostgreSQL 18.7 · ClickHouse 26.9.54.4 · Redpanda 26.3.2 · Redis 8.6.10 · OpenTelemetry Collector Contrib 0.167.0

## Quick start

Requires Docker with Compose v2.

```sh
cp .env.example .env          # set JWT_SIGNING_KEY (openssl rand -base64 48) and the passwords
make up                       # stores, migrations, api, ingest, processor
make demo                     # demo shop + Collector + k6 traffic
cd apps/web && npm ci && npm run dev   # http://localhost:3000
```

Without Docker, the API runs against any PostgreSQL 18:

```sh
goose -dir db/postgres/migrations postgres "$DATABASE_URL" up
DATABASE_URL=... JWT_SIGNING_KEY=... SECURE_COOKIES=false ALLOWED_ORIGINS=http://localhost:3000 go run ./cmd/api
```

The demo shop can also run without Docker; see [demo/README.md](demo/README.md).

## Development

```sh
make lint test               # golangci-lint, go test -race
make test-integration        # testcontainers, or SPANLENS_TEST_DATABASE_URL for an existing server
make web-check               # eslint, tsc, vitest, next build
make demo-check
```

## Security notes

- Passwords: argon2id (19 MiB, t=2). Access tokens: 15-minute HS256 JWTs held in memory only. Refresh tokens: opaque, rotated on every use, stored as SHA-256, sent as an HttpOnly SameSite=Strict cookie scoped to `/api/v1/auth`. Reusing a rotated token revokes the whole session family.
- API keys are shown once at creation and stored as SHA-256. Ingest keys cannot call the query API.
- Logs never include headers, bodies, passwords, tokens or keys.

## Limitations

Single node by design until week 8; the scaling path is documented in the spec. Benchmarks will be published in `docs/benchmarks/` in week 7, and none are claimed before then.
