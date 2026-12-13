# Repository audit

Recorded 2026-12-14 on branch `phase-0-1` at commit `f59f3a5`. It covers every tracked directory. "Verified" means a command ran on this machine and its output is in `docs/PROGRESS.md`. "Compiles only" means the code builds and passes vet and lint, but no test has exercised it against the real system.

## Backend (Go module `spanlens`, three binaries)

| Area | Path | Status | Evidence / gap |
| --- | --- | --- | --- |
| Config | `internal/config` | Implemented and tested | Unit tests |
| Auth (argon2id, JWT, refresh rotation, CSRF) | `internal/auth`, `internal/apiserver` | Implemented and tested | Unit tests, plus PostgreSQL integration tests run against native PostgreSQL 18 |
| Tenancy, API keys | `internal/tenancy`, `db/postgres` | Implemented and tested | Unit and integration tests |
| Problem responses | `internal/httpx` | Implemented and tested | Unit tests |
| OTLP decode, flatten, validate | `internal/otlp` | Implemented and tested | Unit tests and golden files from real Node, Python and Go SDK payloads |
| OTLP receivers (HTTP 4318, gRPC 4317, gzip) | `internal/otlp/receiver` | Implemented and tested | Unit tests and a local end-to-end run with the demo shop (946 and 513 spans reconciled) |
| Quotas (Redis token leasing) | `internal/quota` | Implemented and tested | Unit tests on miniredis; never run against a real Redis |
| Kafka producer/consumer setup | `internal/kafkax` | Implemented | Exercised through kfake; never run against Redpanda |
| Tail sampler, timing wheel, LRU | `internal/sampler` | Implemented and tested | Unit tests |
| Pre-sampling rows | `internal/presample` | Implemented and tested | Unit tests |
| Batch writer, dedup tokens | `internal/writer` | Implemented and tested | Unit tests, 96.9% coverage |
| Processor consumer loop | `internal/processor` | Implemented and tested | kfake tests: rebalance, store-down, shutdown |
| ClickHouse inserts | `internal/chstore/chstore.go` | Compiles only | Integration test written (`integration` tag), not run here: no ClickHouse on Windows |
| ClickHouse reads | `internal/chstore/queries.go` | Compiles only | Integration test written, not run here |
| Trace assembly, skew, critical path | `internal/traces` | Implemented and tested | Unit tests, 96.9% coverage; benchmark at 5,000 spans |
| Query handlers, SSE tail | `internal/query` | Implemented and tested | Unit tests against a fake store, 88.1% coverage |
| Alerts (evaluator, state machine, webhooks) | `internal/alerts` | **Missing** | Phase 6 |
| Settings endpoints (retention, sampling, quotas) | — | **Missing** | Defined in `docs/api/openapi.yaml`, not served |
| Alert rule and event endpoints | — | **Missing** | Defined in OpenAPI, not served |

## Data stores

| Path | Status |
| --- | --- |
| `db/postgres/migrations/00001_control_plane.sql` | Applied twice to native PostgreSQL 18 (verified) |
| `db/clickhouse/migrations/00001_telemetry.sql`, `00002_insert_dedup.sql` | Not applied anywhere yet; CI's `migrations` job does that |
| PostgreSQL tables for alert rules, states, events, deliveries and saved queries | **Missing** (Phase 6 migration) |

## Frontend (`apps/web`)

| Item | Status |
| --- | --- |
| Next.js 16.5.1, React 19.3.1, Tailwind 4.3.3, shadcn primitives (Button, Input, Label) | Implemented |
| Design tokens (`app/tokens.css`, `lib/tokens.ts`, drift test) | Implemented and tested |
| API client with in-memory token and refresh | Implemented and tested |
| Auth pages, session provider | Implemented and tested |
| API keys page | Implemented and tested |
| App shell | Partial: header only, no navigation, no time range |
| Shared states (loading, empty, error) | Implemented |
| Onboarding, Services, Service detail, Traces, Trace view, Logs, Map, Alerts, Settings (retention, sampling, quotas) | **Missing** |
| TanStack Table/Virtual, uPlot, elkjs | Not installed (being added now; all are named in the spec's stack) |
| Playwright + axe | Not set up |
| `public/*.svg` (Next scaffold images) | Unused, can be removed |
| `components/ui/*` import `cn` directly | Inconsistent with `lib/utils`; harmless |

## Infrastructure and delivery

| Item | Status |
| --- | --- |
| `deploy/compose/docker-compose.yml` | Backend and demo shop; **no `web` service and no web image** |
| `deploy/docker/go.Dockerfile`, `migrate.Dockerfile` | Present; never built here (no Docker) |
| Caddy production compose, Prometheus/Grafana | **Missing** (Phase 4 and Phase 7) |
| `.github/workflows/ci.yml` | Written; never run (no GitHub remote yet) |
| `release.yml`, `bench.yml` | **Missing** |
| Demo shop (`demo/*`) | Runs locally and exports through the Collector (verified) |
| `bench/`, `docs/benchmarks/` | **Missing** (Phase 7) |
| ADRs | **None written.** The developer writes the phase ADRs. Two deviations need a "Proposed" ADR: the content-derived dedup token, and test fakes (kfake, miniredis). |

## Not possible on this machine

There is no Docker, ClickHouse, Redpanda or Redis, and RAM is 5.8 GB. These items therefore cannot be verified here:

- the ClickHouse SQL;
- the compose stack;
- the chaos tests;
- the benchmarks;
- a public deployment.

They run in CI, or on a 4 vCPU / 8 GB Linux VM.
