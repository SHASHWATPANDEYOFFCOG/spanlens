# Spanlens

Spanlens is a backend for OpenTelemetry traces and logs. Point any OTLP
exporter at it. It keeps the traces that matter (errors, slow requests and a
sample of the rest) in ClickHouse, and gives you a web app to search and
inspect them.

## What works

- **Ingest:** OTLP over gRPC (4317) and HTTP (4318) for traces and logs.
  Requests are authenticated with ingest keys and limited by per-workspace
  rate quotas.
- **Tail sampling:** every trace with an error, every trace with a slow
  entry span, and a configurable share of the rest.
- **Traces:** search by service, operation, duration, status and up to five
  attributes, with a latency scatter plot. The waterfall is virtualized and
  shows clock-skew adjustments and the critical path.
- **Logs:** search, histogram, live tail, and the logs for a trace.
- **Services:** request rate, errors and latency per service and operation,
  plus a service map.
- **Alerts:** rules on error rate, p95 latency and matching log count, with
  signed webhooks and a state history.
- **Workspaces:** accounts, roles, ingest and query API keys, and retention,
  sampling and quota settings. Changes are recorded in an audit log.
- **Operations:** Prometheus metrics from every service, a Grafana dashboard,
  runbooks, and PostgreSQL backups with a restore check.

The demo shop in [demo/](demo/) is a small Node.js, Go and Python app with
fault flags. It exists only to produce realistic traffic, and everything it
sends is demo data.

## Architecture

```mermaid
flowchart LR
  SDK[OTel SDKs / Collector] -->|OTLP gRPC 4317, HTTP 4318| I[ingest]
  I -->|spans.v1, logs.v1 keyed by trace ID| R[(Redpanda)]
  R --> P[processor: tail sampling, batch insert]
  P --> C[(ClickHouse)]
  W[web: Next.js] --> A[api]
  A --> C
  A --> PG[(PostgreSQL)]
  I --> RD[(Redis)]
```

More detail in [docs/architecture.md](docs/architecture.md).

## Quick start

You need Docker with Compose v2.

```sh
cp .env.example .env    # set JWT_SIGNING_KEY (openssl rand -base64 48) and the passwords
make up                 # stores, migrations, api, ingest, processor, web, Prometheus, Grafana
make demo               # optional: demo shop, Collector and k6 traffic
```

- Web app: http://localhost:3000. Sign up, then create an ingest key under
  Settings > API keys.
- Grafana: http://localhost:3001 (user `admin`, password
  `GRAFANA_ADMIN_PASSWORD` from `.env`).
- Prometheus: http://localhost:9090.

To send data from your own app, set
`OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318` and
`OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer sl_ingest_..."`.

For hot reload while working on the web app, run
`cd apps/web && npm ci && npm run dev` instead of using the container.

## Docs

- [Architecture](docs/architecture.md)
- [Database schema and queries](docs/database.md)
- [Security](docs/security.md)
- [Deploying to a VM](docs/deploy.md)
- [Scaling](docs/scaling.md)
- Runbooks: [consumer lag](docs/runbooks/consumer-lag.md),
  [ClickHouse disk](docs/runbooks/clickhouse-disk.md),
  [too many parts](docs/runbooks/too-many-parts.md),
  [sampler memory](docs/runbooks/sampler-memory.md)
- [HTTP API (OpenAPI)](docs/api/openapi.yaml)

## Development

```sh
make lint test            # golangci-lint, go test -race
make test-integration     # testcontainers, or SPANLENS_TEST_DATABASE_URL for an existing server
make web-check            # eslint, tsc, vitest, next build
make demo-check
make bench                # Go micro-benchmarks, output in bench/results/
make loadgen RATE=100     # telemetrygen against a running stack (needs SPANLENS_INGEST_KEY)
```

CI runs the checks above. It then starts the full stack in Compose, sends
demo traffic, and checks that every span arrives in ClickHouse exactly once.

## Benchmarks

[docs/benchmarks/frontend.md](docs/benchmarks/frontend.md) has scroll
measurements for a 5,000-span waterfall, with the command and the
conditions.

There are no published ingest or query benchmarks yet. The `bench` workflow
in GitHub Actions runs them on demand.

## Versions

Go 1.27.5 · Next.js 16.5.1 · React 19.3.1 · Tailwind CSS 4.3.3 · PostgreSQL 18.7 ·
ClickHouse 26.9.54.4 · Redpanda 26.3.2 · Redis 8.6.10 · OpenTelemetry Collector Contrib 0.167.0

## Security notes

- Passwords are hashed with argon2id. Access tokens are 15-minute JWTs held
  in memory. Refresh tokens rotate on every use and are sent as an HttpOnly,
  SameSite=Strict cookie. Reusing a rotated token revokes the whole session.
- API keys are shown once, at creation, and stored as SHA-256 hashes. Ingest
  keys cannot call the query API.
- Logs never include request headers, bodies, passwords, tokens or keys.

More in [docs/security.md](docs/security.md).

## Limitations

- Single node: Spanlens runs on one VM with Docker Compose. See
  [docs/scaling.md](docs/scaling.md) for the plan beyond that.
- Sign-up is open to anyone who can reach the app. There are no invitations,
  password reset or MFA yet.
- There is no public deployment yet. [docs/deploy.md](docs/deploy.md)
  describes how to run one.
