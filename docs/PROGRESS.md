# Spanlens progress

Source of truth: [PROMPT.md](PROMPT.md). Work goes phase by phase; each gate needs real command output pasted below before the next phase starts.

Status markers: `[ ]` not started, `[~]` in progress, `[x]` done and verified (evidence below), `[!]` blocked, `[?]` needs your review.

Progress is counted from `[x]` items only.

## Environment (recorded 2026-12-13)

| Item | Value |
| --- | --- |
| Machine | Windows 11, 12 logical CPUs, 5.8 GB RAM |
| Go | 1.27.5 (`~/sdk/go1.27.5`) |
| Node / npm | 24.14.0 / 11.4.2 |
| Python | 3.14.3 |
| Tools | golangci-lint 2.16.0, goose 3.30.2, sqlc 1.31.1, govulncheck 1.11.0, gitleaks 8.30.1, k6 2.4.0 |
| PostgreSQL (native, local) | 18.7 |
| Docker / WSL2 | **Not installed** |

What this machine can and cannot verify:

- **Locally:** Go build, lint, unit and golden tests; PostgreSQL migrations against the native 18.7 server; the Next.js build; the demo shop exporting to a local OpenTelemetry Collector.
- **Not locally:** anything needing ClickHouse, Redpanda or Redis (`docker compose`, ClickHouse migrations), the testcontainers path of the integration tests (they run locally against the native PostgreSQL through `SPANLENS_TEST_DATABASE_URL`), and `go test -race` (needs a 64-bit C compiler; only 32-bit MinGW is installed). These have no native Windows builds, and the full stack needs about 8 GB of RAM. They run in GitHub Actions or on a 4 vCPU / 8 GB VM. Gates that depend on them stay `[!]` until that output exists.

## Pinned versions (latest stable on 2026-12-13)

| Component | Version |
| --- | --- |
| ClickHouse | `clickhouse/clickhouse-server:26.9.54.4` |
| Redpanda | `redpandadata/redpanda:v26.3.2` |
| PostgreSQL | `postgres:18.7-alpine` |
| Redis | `redis:8.6.10-alpine` |
| OpenTelemetry Collector Contrib | 0.167.0 |
| Caddy | `caddy:2.11.9-alpine` |
| Next.js / React / Tailwind CSS | 16.5.1 / 19.3.1 / 4.3.3 |
| Demo shop OTel SDKs | Go otel 1.48.0 + otelhttp 0.73.0; Node sdk-node 0.302.0; Python opentelemetry-sdk 1.46.1 |

## Summary

| Phase | Week | Status | Verified |
| --- | --- | --- | --- |
| 0-1 Foundations | 1 | At gate: waiting on CI (needs a GitHub remote) | 15 of 21 items verified |
| 2 Ingest path | 2 | Built; ClickHouse half of the gate waits on CI | 6 of 10 items verified |
| 3 Query basics | 3 | Not started | 0 |
| 4 MVP deploy | 4 | Not started | 0 |
| 5 Tail sampling | 5 | Sampler, rebalance flush and pre-sampling rows built early (the processor needed them) | 3 of 6 items verified |
| 6 Metrics and alerts | 6 | Not started | 0 |
| 7 Reliability and performance | 7 | Not started | 0 |
| 8 Polish and proof | 8 | Not started | 0 |

---

## Phase 0-1: Foundations (week 1)

Backend
- [x] Repo layout, one Go module, three binaries (`ingest`, `processor`, `api`) with env config, slog JSON logs, `/healthz`, `/readyz`, `/metrics`
- [?] Clean SIGTERM shutdown: implemented (readiness flips to draining, then `http.Server.Shutdown` with a timeout) but not exercised; Windows has no SIGTERM. Check in the compose job or on the VM.
- [!] Docker Compose: Redpanda, ClickHouse, PostgreSQL, Redis, migrators, three services, demo profile. YAML parses; never started (no Docker here). The CI `compose` job starts it.
- [x] PostgreSQL migrations (goose): tenants, users, memberships, refresh tokens, API keys, quotas, retention, sampling, audit log
- [!] ClickHouse migrations (goose): spans, trace_index, logs, entry_spans, red_1m, edges_raw, service_edges_1m. Written from the spec DDL, never applied. The CI `migrations` job applies them.
- [x] sqlc-generated control-plane store (pgx/v5)
- [x] Auth: signup, login, refresh (rotating HttpOnly cookie, reuse detection), logout; argon2id; 15-minute HS256 JWT; Origin check on cookie endpoints
- [x] Tenants and roles; API keys (ingest and query): create (secret shown once), list, revoke, SHA-256 at rest; ingest keys refused on the API
- [x] RFC 9457 problem+json errors with request IDs

Frontend
- [x] Next.js 16 scaffold in `apps/web` (Cache Components, Tailwind 4, shadcn/ui on Radix)
- [x] Design tokens in one file (`app/tokens.css`, mirrored and drift-tested in `lib/tokens.ts`); dark default and light theme; WCAG contrast checked
- [x] Auth pages (sign up, sign in) with per-field API errors; API keys page with loading, empty (teaches OTLP env vars), error (with request ID) and success states. Covered by component tests and the production build; not yet clicked through in a browser.

Demo
- [x] Demo shop: Node.js `frontend-api`, Go `checkout`, Python `inventory`, OTel SDKs, five fault flags, k6 traffic script
- [x] Local OpenTelemetry Collector config that receives the demo shop's telemetry, plus `demo/collector/check_traces.py`

Tests
- [x] Unit: auth (password hashing, JWT, API key format and hashing, refresh rotation), config, httpx (incl. route-label regression test); web: api client, tokens, auth form, API keys page
- [x] Integration (PostgreSQL): auth service and HTTP API, tenant isolation, key lifecycle
- [x] PostgreSQL migrations apply cleanly twice, reset, and apply again
- [!] ClickHouse migrations apply twice: CI only

CI
- [?] `.github/workflows/ci.yml`: go (lint, vet, `-race`, govulncheck), integration (testcontainers), migrations (PostgreSQL and ClickHouse services), web, compose (stack up, API smoke, demo export check), demo, security (gitleaks, trivy). Actions pinned to commit SHAs. Written and YAML-valid; never run.

Gate (evidence required)
- [!] CI green: needs a GitHub remote. Nothing has been pushed.
- [x] Demo shop runs and exports to a local Collector (evidence below)

## Phase 2: Ingest path (week 2)
- [x] OTLP/HTTP (protobuf and JSON, gzip) and OTLP/gRPC (gzip) receivers; flattening, validation, redaction, ingest-key auth with cache, partial success, 413/429/503 with Retry-After, gRPC RetryInfo
- [x] Produce to Kafka keyed by trace ID, one record per (resource, scope, trace), tenant and retention in headers. Verified against kfake (franz-go's in-process Kafka) and through the real `ingest` binary; not yet against Redpanda.
- [x] Redis token-bucket quotas with local leasing (tested against miniredis; not yet against Redis)
- [x] Processor: decode, tail-sample, batch-write, commit offsets only after insert; pause fetching when the writer buffer is full; decide, flush and commit on rebalance and on shutdown. Unit-tested with kfake and a recording store (rebalance test included).
- [!] ClickHouse writer and dedup migration 00002: unit-tested with a fake store; the insert round-trip and dedup-token test (`internal/chstore/insert_integration_test.go`) runs only in CI.
- [ ] Onboarding page with env vars and first-span indicator
- [x] Golden-file tests from real Go, Python and Node SDK payloads (`internal/otlp/testdata/golden`)
- [!] Integration test ingest to ClickHouse: the CI compose job checks it end to end (below)
- [x] Demo shop to Collector to `ingest` binary: every span the shop sent reached the topic (evidence below)
- [!] Gate: demo shop traces stored; row counts match produced counts. Written as the CI compose step "Phase 2 gate"; needs a GitHub remote.

## Phase 3: Query basics (week 3)
- [ ] Trace-by-ID via trace_index; tree assembly, skew handling, critical path
- [ ] Trace search (two-phase); logs ingest and search
- [ ] Trace search page, waterfall v1, span drawer
- [ ] Unit: critical path, skew. Integration: search filters, cross-tenant
- [ ] Gate: find a slow demo-shop trace and explain it in the UI

## Phase 4: MVP deploy (week 4)
- [ ] Quotas (Redis, token leasing), payload limits, query limits
- [ ] Logs page, trace-to-logs link, loading/empty/error/success states everywhere
- [ ] Playwright onboarding to trace view; axe
- [ ] Gate: public HTTPS deployment with live demo traffic; demo video draft

## Phase 5: Tail sampling (week 5)
- [x] Sampler: timing wheel, decision LRU with TTL, trace and span limits with forced decisions, deterministic hash, sample weights (97.6 % coverage, benchmark below)
- [x] Rebalance flush; pre-sampling entry_spans and edges_raw (processor tests)
- [ ] Sampling settings page
- [x] Unit: policies, limits; processor test: error traces kept at base rate 0, others dropped
- [!] Integration with Redpanda and ClickHouse: errors always kept at a 1 % base rate
- [ ] Gate: error traces kept at 1% base rate (test); keep ratio on Grafana

## Phase 6: Metrics and alerts (week 6)
- [ ] RED and edge materialized views; service map endpoint
- [ ] Alert evaluator (advisory lock), state machine, signed notifications
- [ ] Services, service detail, service map and alerts pages
- [ ] Unit: alert state table. Integration: alert fires with demo fault flag
- [ ] Gate: alert fires and resolves on the deployed instance; ADRs 1-4 written

## Phase 7: Reliability and performance (week 7)
- [ ] Dedup tokens, backpressure pause, chaos scripts, codec and ORDER BY experiments
- [ ] Waterfall virtualization (5,000 spans), minimap, keyboard navigation, live tail
- [ ] Crash-between-insert-and-commit test; chaos scripts; k6 query suite
- [ ] Gate: docs/benchmarks/ with ingest, freshness, compression, query results and one before-and-after optimization

## Phase 8: Polish and proof (week 8)
- [ ] Runbooks, scaling doc, security doc
- [ ] Final visual and responsive review; accessible chart summaries
- [ ] Full CI green
- [ ] Gate: README complete, 2-minute demo video, tagged v1.0.0

## Deferred (from the upgrade prompt, after the week 8 gate, each needs an ADR)
Trace Comparison Studio, Sampling Decision Inspector, Telemetry Pipeline Explorer, Query Performance Inspector, Incident Timeline, Failure Simulation Studio, optional 3D Infrastructure Explorer (conflicts with the spec's "no 3D" rule).

---

## Gate evidence

### Phase 0-1, recorded 2026-12-13 on the Windows machine above

All commands were run this session from `C:\dev\spanlens`. Output is trimmed to the result lines; nothing below is paraphrased.

**Go: format, build, vet, lint, unit tests**

```
$ gofmt -l ./cmd ./internal
(no output)
$ go build ./... && go vet ./... && go vet -tags integration ./...
ok
$ golangci-lint run ./...
0 issues.
$ go test -count=1 ./...
ok   spanlens/internal/auth     2.695s
ok   spanlens/internal/config   0.952s
ok   spanlens/internal/httpx    2.859s
```

`-race` was not run locally (no 64-bit C compiler); CI runs it.

**Go: integration tests against native PostgreSQL 18.7**

```
$ SPANLENS_TEST_DATABASE_URL=postgres://postgres@127.0.0.1:55432/postgres?sslmode=disable go test -count=1 -tags integration ./...
ok   spanlens/internal/apiserver  12.950s
ok   spanlens/internal/auth       16.315s
ok   spanlens/internal/config      1.120s
ok   spanlens/internal/httpx       3.335s
```

**Route-label regression test fails without the fix** (the AccessLog `route` label was `unmatched` for every request, because middleware passes cloned requests to the mux)

```
$ go test -run TestAccessLogLabels ./internal/httpx/      # with the mux resolver removed
httpx_test.go:206: route samples = map[unmatched:3], want 2 for the pattern and 1 unmatched
FAIL
$ go test -run TestAccessLogLabels ./internal/httpx/      # with the fix
ok   spanlens/internal/httpx  2.925s
```

**PostgreSQL migrations: twice, reset, again**

```
$ goose up
OK   00001_control_plane.sql (95.4ms)
goose: successfully migrated database to version: 1
$ goose up
goose: no migrations to run. current version: 1
$ goose reset
OK   00001_control_plane.sql (123.12ms)
$ goose up
OK   00001_control_plane.sql (148.45ms)
goose: successfully migrated database to version: 1
tables: api_keys, audit_log, goose_db_version, memberships, quotas, refresh_tokens, retention_policies, sampling_policies, tenants, users
```

**API smoke test: real `api` binary on 127.0.0.1:18080, Origin http://localhost:3000**

```
readyz: 200
CORS preflight: 204, Access-Control-Allow-Origin: http://localhost:3000, Allow-Credentials: true
signup: 201, Set-Cookie: sl_refresh=<redacted>; Path=/api/v1/auth; Max-Age=2591999; HttpOnly; SameSite=Strict
refresh from Origin https://evil.example: 403
refresh: new access token (404 chars)
create ingest key: kind ingest, prefix 3e3f5cb2, secret length 67
list keys: [('smoke', 'ingest', key_hash present: False)]
bad signup: 422 problem+json with request_id and errors[{field: email}]
server log: 0 matches for keys, passwords, JWTs or refresh cookies
```

**Web app (apps/web)**

```
$ npm run lint        -> eslint: no problems
$ npm run typecheck   -> next typegen && tsc --noEmit: no errors
$ npm test            -> Test Files 4 passed (4), Tests 22 passed (22)
$ npm run build       -> Compiled successfully; routes: / (redirect), /login, /signup, /settings/api-keys
```

**Demo shop exports to a local Collector** (otelcol-contrib 0.167.0, archive SHA-256 matched the release's `.sha256` file; the sigstore signature was not checked because cosign is not installed)

Fault flags on: `FAULT_PAYMENT_ERROR_RATE=0.2`, `FAULT_INVENTORY_LATENCY_MS=150`.

```
$ RATE=5 DURATION=20s k6 run demo/traffic/shop.js
checks_succeeded...: 100.00% 152 out of 152
http_reqs..........: 152   7.49/s
iterations.........: 101   4.98/s

$ python demo/collector/check_traces.py demo/collector/out/traces.jsonl
spans: 607 {'inventory': 200, 'checkout': 153, 'frontend-api': 254}
traces: 152, crossing all three services: 51
error spans: {('checkout', 'POST /checkout'): 10, ('checkout', 'payment.charge'): 10, ('frontend-api', 'POST'): 10, ('frontend-api', 'POST /api/checkout'): 10}
  checkout      POST                         51
  checkout      POST /checkout               51
  checkout      payment.charge               51
  frontend-api  GET /api/products            101
  frontend-api  POST                         51
  frontend-api  POST /api/checkout           51
  frontend-api  cart.validate                51
  inventory     POST /reserve                51
  inventory     inventory.reserve_item       98
  inventory     inventory.slow_path          51
inventory.slow_path ms: min 150.8 max 169.9
PASS
```

152 traces = 101 catalogue views + 51 checkouts; all 51 checkouts carry one trace ID through Node, Go and Python. The first run showed 0 cross-service traces: `instrumentation-http` does not patch `node:http` for an ES module import, so frontend-api was switched to CommonJS (see demo/README.md).

**Dependency and secret scans**

```
$ govulncheck ./...                       -> No vulnerabilities found.
$ (demo/checkout) govulncheck ./...       -> GO-2026-7051 in golang.org/x/net v0.63.0 (reachable); upgraded to v0.64.0 -> No vulnerabilities found.
$ npm audit (apps/web, demo/frontend-api) -> found 0 vulnerabilities
$ pip-audit -r demo/inventory/requirements.txt -> No known vulnerabilities found
```

```
$ gitleaks git --staged --redact .     # all 113 files before the first commit
WRN leaks found: 2     -> a fake key in api-keys.test.tsx and the CI-only ClickHouse password in a curl line
(test line marked gitleaks:allow; the curl now reads the password from the job env)
INF no leaks found
```

**Not verified this session**

- CI has never run (no remote). Until it does: `-race`, the testcontainers path, ClickHouse migrations, `docker compose` (stack and demo profile), Docker image builds and trivy are unverified.
- Graceful SIGTERM shutdown (not exercised on Windows).
- The web app in a real browser against the API (covered by component tests, the build and the curl smoke test only).

### Phase 2, recorded 2026-12-13 on the same machine

Unit tests (`go test -count=1 ./...`), lint (`golangci-lint run ./...`: `0 issues.`):

```
ok  	spanlens/internal/chstore	0.560s
ok  	spanlens/internal/offsets	0.685s
ok  	spanlens/internal/otlp	0.501s
ok  	spanlens/internal/otlp/receiver	0.581s
ok  	spanlens/internal/presample	0.234s
ok  	spanlens/internal/processor	4.875s
ok  	spanlens/internal/quota	0.819s
ok  	spanlens/internal/sampler	0.160s
ok  	spanlens/internal/tenancy	1.195s
ok  	spanlens/internal/writer	0.353s
```

Coverage: otlp 88.7 %, receiver 88.5 %, quota 97.3 %, sampler 97.6 %, presample 100 %, offsets 98.2 %, writer 96.9 %, processor 79.8 %, chstore 30.8 % (the insert path needs ClickHouse). The processor tests ran three times in a row (`-count=3`) without a failure.

Sampler benchmark, 100,000 traces x 10 spans per iteration, AMD Ryzen 5 5500U:

```
BenchmarkSampler-12   3   523817367 ns/op   1909071 spans/s   461391082 B/op   1111129 allocs/op
```

End to end through the real `ingest` binary. Stand-ins, because this machine has no Docker: kfake for Kafka and miniredis for Redis, in a throwaway harness outside the repo. PostgreSQL 18.7 is native. The tenant and ingest key were created through the real API (`POST /api/v1/auth/signup` 201, `POST /api/v1/api-keys` 201). Demo shop (k6 at 5 req/s for 30 s, `FAULT_PAYMENT_ERROR_RATE=0.2`) to otelcol-contrib 0.167.0 to ingest over OTLP/HTTP:

```
topic:      {"records":{"spans.v1":680},"spans_by_service":{"checkout":264,"frontend-api":415,"inventory":267},"traces":239}
collector:  spans: 946  traces: 239, crossing all three services: 88  (PASS)
ingest:     spanlens_ingest_spans_total{result="accepted",signal="spans"} 946
```

The same over OTLP/gRPC (k6 15 s). The first attempt failed with `grpc: Decompressor is not installed for grpc-encoding "gzip"`, which is fixed in `aac1512` with a regression test. After the fix:

```
collector file: {'checkout': 147, 'inventory': 143, 'frontend-api': 223}  513 spans
topic delta:    checkout 411-264=147, frontend-api 638-415=223, inventory 410-267=143
ingest:         spanlens_ingest_spans_total{result="accepted",signal="spans"} 513, 11 gRPC requests, all outcome="ok"
```

Golden payloads: resource attributes that named the capture machine (host name and ID, OS user, paths) were replaced with neutral values before commit, and the files were grepped for the originals. Spans are as the SDKs sent them.

Not verified here: the processor binary (needs ClickHouse), Redpanda and Redis themselves, SIGTERM drain (the CI compose job checks it), `-race`.
