# 02 · Spanlens — OpenTelemetry observability backend (build prompt)

Dec 12, 2026

## How to use this prompt

This doc is a build prompt for an AI coding agent; everything from **Role, mission and rules** to the end is the prompt. Plan for 8 weeks at 25-30 hours a week; this is the hardest of the five because it uses two data systems you have not used before.

1. Download this doc as Markdown and save it as `docs/PROMPT.md` in an empty Git repo named `spanlens`.
2. Send your agent: *Read docs/PROMPT.md in full. Create docs/PROGRESS.md from the 8-week plan. Start Phase 0. Stop at every phase gate and show me the evidence.*
3. At each gate, rerun the tests yourself, read every diff, and write the ADR for that phase in your own words.
4. Learn these first (about 1 week): the Tour of Go; OpenTelemetry concepts (trace, span, resource, OTLP); ClickHouse MergeTree, ORDER BY keys and materialized views; Kafka topics, partitions and consumer groups.

## Role, mission and rules

You are a staff software engineer pairing with a final-year B.Tech CS student ("the developer") to build **Spanlens**, an OpenTelemetry-native backend for traces and logs, from an empty repo to a deployed, load-tested, documented system. The developer knows C++, Python, JavaScript/TypeScript, MERN, Next.js, FastAPI, PostgreSQL, MongoDB and Redis. Go, ClickHouse and Kafka-style streaming are new to them, so explain each the first time you use it.

The finished repo must prove that the developer can design a high-volume write path, model data for analytics, operate a streaming pipeline, and defend every decision in an SDE-1 interview.

### Non-negotiable rules

1. Follow this document. If a requirement is wrong or contradicts another, stop and propose the change as an ADR in `docs/adr/` before deviating.
2. Work phase by phase from the 8-week plan. At each gate run lint, unit tests, integration tests and the build; paste the real output into `docs/PROGRESS.md`; then stop for review.
3. Never claim a test passed, a build succeeded or a benchmark result unless you ran it in this session and show the output.
4. Never invent metrics, users, customers or traffic. Benchmarks live in `docs/benchmarks/` with hardware, versions, the exact command and raw output.
5. In the README, label every feature **Implemented and tested**, **Implemented** or **Designed only**.
6. Add no technology outside the stack section without an ADR that justifies it.
7. No fake data in the UI. Telemetry shown in demos comes from the bundled instrumented demo services or `telemetrygen`, and the UI says so.
8. Stay compatible with OTLP. Do not invent a custom ingest format; use the official OTLP protobuf definitions.
9. Ask before destructive actions: dropping tables, changing ClickHouse ORDER BY keys on existing data, force-pushing.
10. Small commits using Conventional Commits; every behaviour change ships with tests. One Go module with three binaries; no extra services without an ADR.

### Engineering standards

- Layering: transport (OTLP, HTTP), then services, then stores. Interfaces where consumed.
- Every network call has a timeout and takes a `context.Context`; every binary drains and exits cleanly on SIGTERM.
- Bounded memory everywhere: every buffer, queue and map has a size limit and a documented behaviour when full.
- Structured JSON logs via `log/slog`; Spanlens exports its own metrics to Prometheus, never into itself, to avoid feedback loops.
- Errors as RFC 9457 `application/problem+json`. Versioned migrations for both PostgreSQL and ClickHouse.

### UI and design standards

- Design language: an **investigation tool**. Data-dense, keyboard-first, dark theme by default with an equal light theme. It should feel like a precise instrument, not a template dashboard.
- One tokens file for colour, type scale, 4 px spacing, radii, shadows, motion and z-index. A colour-blind-safe categorical palette for services, used consistently across waterfall, map and charts.
- Typography: one UI sans-serif plus one monospace for trace IDs, attributes, durations and log lines. Tabular numerals everywhere numbers align.
- Lucide icons only. No emoji.
- Every view has loading, empty, error and success states. Empty states teach: show the OTLP endpoint and the exact environment variables to send data.
- Motion only for state change (expand, select, live-tail arrival), 120-200 ms, off under `prefers-reduced-motion`. No 3D, parallax or glassmorphism.
- Accessibility: keyboard navigation through the waterfall and tables, visible focus, WCAG AA contrast, text alternatives for charts (summary line plus data table toggle).
- Responsive: built for 1280 px and wider; on tablet and mobile, trace view switches to a stacked span list and search remains fully usable.

## Product brief

Spanlens receives traces and logs from any OpenTelemetry-instrumented service, keeps the interesting ones through tail-based sampling, stores them cheaply in ClickHouse, and lets engineers search traces, read waterfalls, jump from a slow span to its logs, see service health, and get alerted when error rates or latency cross a threshold.

### Problem

Microservice teams cannot debug what they cannot see. Storing every span is expensive; head sampling (deciding at the start of a request) throws away the rare error traces that matter most. Logs, traces and metrics live in separate tools, so engineers correlate timestamps by hand. OpenTelemetry standardised collection, but the backend still has to ingest bursts without dropping data, store billions of rows compactly, and answer queries in seconds.

### Users

| User | Needs |
| --- | --- |
| Application developer | Find the slow or failing trace for an endpoint; see which span caused it; read its logs |
| On-call engineer | Service health at a glance (rate, errors, duration); alerts with links to example traces |
| Platform team | One OTLP endpoint, per-team API keys, quotas and retention controls |

### Real-world scenario

A checkout service's p95 latency jumps after a deploy. An alert fires on `checkout` p95 above 800 ms for 5 minutes and links to slow example traces. The engineer opens one, sees the waterfall's critical path runs through a new `inventory.reserve` call with a missing index, clicks the span, and reads the correlated log lines carrying the same trace ID.

### Scope

| In v1 | Out of v1 (documented as future) |
| --- | --- |
| OTLP/HTTP and OTLP/gRPC ingest for traces and logs | OTLP metrics ingest (stretch, week 8) |
| Per-tenant API keys, quotas, retention | Session replay, profiling |
| Redpanda buffer partitioned by trace ID | Multi-node ClickHouse cluster (designed only) |
| Tail-based sampling (errors, slow, probabilistic) | Anomaly detection with ML |
| ClickHouse storage with TTL, compression, skip indexes | Custom dashboard builder |
| Trace search, trace view with critical path, log search, live tail | SSO / SAML |
| RED metrics via materialized views, service map |  |
| Threshold alerts with state machine and signed webhook notifications |  |

### Hiring signal

Spanlens maps to Datadog (metrics, logs and traces at high scale is its business), Cloudflare and Microsoft (reliability and observability work), and Google and NVIDIA infra teams. It proves you can build a write-heavy pipeline, model columnar data, and reason about sampling and backpressure.

### Success criteria (measure these, never assume them)

- Sustained spans per second ingested with stable consumer lag on a stated machine, recorded in `docs/benchmarks/`.
- Trace-by-ID query p95 and trace search p95 over 1-hour and 24-hour windows at a stated data volume.
- Compression ratio of stored spans (raw OTLP bytes vs bytes on disk) from ClickHouse system tables.
- Every trace containing an error span survives sampling (integration test with a known error rate).

## Tech stack (mandatory)

Go services move OTLP data through Redpanda into ClickHouse; PostgreSQL holds only the control plane. Use the latest stable version of each tool on the day you start and record versions in the README. The full stack needs roughly 4 vCPU and 8 GB RAM to run comfortably.

| Layer | Choice | Why | Rejected alternative |
| --- | --- | --- | --- |
| Services | Go 1.26+, three binaries: `ingest`, `processor`, `api` | High-throughput protobuf handling, goroutines for parallel consumers, low memory per connection | Python: too slow for this ingest path; Node: weaker for CPU-bound protobuf decoding |
| Ingest protocol | Official OTLP protobufs (`go.opentelemetry.io/proto/otlp`), gRPC on 4317, HTTP on 4318 | Any OpenTelemetry SDK or Collector can send data with zero custom code | A custom JSON format |
| Buffer | Redpanda (Kafka API) with the `franz-go` client; topic partitioned by trace ID | Absorbs bursts, decouples ingest from storage, enables replay, and puts all spans of a trace on one consumer for tail sampling | Writing straight to ClickHouse: many small inserts create too many parts. NATS JetStream: fine, but the Kafka API is more hiring-relevant |
| Telemetry store | ClickHouse (latest stable), `clickhouse-go/v2` native batch inserts | Columnar compression, fast aggregations, TTL, materialized views; used by observability vendors | Elasticsearch/OpenSearch: higher storage cost for traces. PostgreSQL: row storage does not scale to billions of spans cheaply |
| Control plane | PostgreSQL 18+ with `pgx/v5`, `sqlc`, `goose` | Users, keys, alert rules and state need transactions and constraints | Storing config in ClickHouse: no transactions |
| Quotas and query cache | Redis 8 | Per-tenant token buckets at ingest; short-TTL cache for dashboard panels | In-process counters: break with more than one ingest replica |
| Frontend | Next.js 16, React 19, TypeScript, Tailwind CSS v4, shadcn/ui, TanStack Query, Table and Virtual, uPlot, elkjs, Lucide | Virtualized waterfall and log lists; uPlot renders tens of thousands of points smoothly; elkjs gives stable layered service-map layouts | Recharts for time series: slow at high point counts. d3-force for the map: unstable layouts |
| Demo and load data | `telemetrygen` from OpenTelemetry Collector Contrib, plus a 3-service demo shop (Node.js API, Go checkout, Python FastAPI inventory) instrumented with OTel SDKs and fault-injection flags | Realistic multi-language traces and controllable failures | Hand-written fake spans |
| Self-observability | Prometheus, Grafana | Spanlens must not depend on itself to diagnose itself | Sending its own telemetry into Spanlens |
| Testing | `go test -race`, testcontainers-go modules for ClickHouse, Redpanda and PostgreSQL, golden-file tests for OTLP-to-row mapping, Playwright + axe, k6 for the query API | Real systems; golden files catch schema regressions | Mocks for storage |
| Delivery | Distroless images, Docker Compose, Caddy (automatic TLS), GitHub Actions, GHCR | One VM deployment | Kubernetes for the MVP |

### Deliberately not used

Elasticsearch, Cassandra, a separate metrics TSDB, Kubernetes in the MVP, and any service beyond the three binaries. Write ADR-001 on why a buffer sits between ingest and ClickHouse, and ADR-002 on the ClickHouse ORDER BY key choice.

## Architecture

Telemetry flows one way: `ingest` authenticates and validates OTLP, writes to Redpanda keyed by trace ID, and `processor` consumers run tail sampling and batch-insert into ClickHouse, where materialized views maintain RED metrics and the service map. `api` serves queries, the control plane and the alert evaluator. Produce these diagrams in `docs/architecture.md`.

### High-level

```mermaid
flowchart LR
  S[Apps with OTel SDKs] -->|OTLP gRPC 4317 / HTTP 4318| I[ingest x N]
  COL[OTel Collector] -->|OTLP| I
  I -->|key check, quota| R[(Redis)]
  I -->|spans.v1 keyed by trace_id| RP[(Redpanda)]
  I -->|logs.v1| RP
  RP --> PR[processor consumer group]
  PR -->|tail sampling, batch insert| CH[(ClickHouse)]
  CH -->|materialized views| AGG[RED 1m + service edges]
  UI[Next.js app] -->|REST + JWT| API[api]
  API --> CH
  API --> PG[(PostgreSQL)]
  API -->|panel cache| R
  API -->|alert evaluator, leader lock| PG
  API -->|signed alert webhooks| HOOK[Receivers]
```

### Ingest and sampling flow

```mermaid
sequenceDiagram
  participant SDK as OTel SDK
  participant I as ingest
  participant K as Redpanda
  participant P as processor
  participant CH as ClickHouse
  SDK->>I: Export(ResourceSpans)
  I->>I: auth key, check quota, validate, split by trace_id
  I->>K: produce records (key = trace_id), acks=all
  I-->>SDK: success (or 429 / RESOURCE_EXHAUSTED with retry hint)
  K->>P: fetch batch from owned partitions
  P->>P: buffer spans per trace, wait for decision window
  P->>P: keep if error, slow, or sampled by hash(trace_id)
  P->>CH: batch insert kept spans (size or time threshold)
  P->>K: commit offsets only after insert succeeds
```

### Components

| Component | Responsibility | Scales by | State |
| --- | --- | --- | --- |
| `ingest` | OTLP receivers, API key auth, per-tenant quotas, payload limits, validation, produce to Redpanda | Stateless replicas | None |
| `processor` | Consume, tail-sample, enrich (tenant, sampling weight), batch insert, commit offsets | Consumer group members, up to the partition count | Bounded in-memory trace buffer, rebuilt from Kafka after restart |
| `api` | Query API, auth and keys, alert rules, alert evaluator under a PostgreSQL advisory lock, notification delivery | Stateless replicas; evaluator is a singleton | None |
| Redpanda | Durable buffer, replay, trace-affinity partitioning | Partitions and brokers | Topic data with retention |
| ClickHouse | Spans, logs, aggregates; TTL per tenant | Vertical first; shards and replicas later | Telemetry |
| PostgreSQL | Tenants, users, keys, alert rules and state, saved queries | Vertical | Control plane |
| Redis | Quotas, query cache | Single node; loss is tolerable | Rebuildable |

### Key decisions to record as ADRs

1. A buffer between ingest and storage (ADR-001).
2. ClickHouse ORDER BY and partition keys (ADR-002).
3. Tail sampling in the processor, made possible by partitioning on trace ID (ADR-003).
4. Offsets committed only after a successful insert: at-least-once into ClickHouse, with duplicate handling explained (ADR-004).

## Database schema

ClickHouse holds telemetry in five tables: sampled `spans` and `logs`, a `trace_index` for fast lookup by trace ID, and two pre-sampling raw tables (`entry_spans`, `edges_raw`) that feed RED metrics and the service map through materialized views. PostgreSQL holds the control plane. Computing RED metrics before sampling is deliberate: tail sampling keeps every error trace, so metrics computed from sampled spans would overstate error rates.

### ClickHouse DDL

```sql
CREATE TABLE spans (
  tenant_id           LowCardinality(String),
  timestamp           DateTime64(9) CODEC(Delta, ZSTD(1)),
  trace_id            String CODEC(ZSTD(1)),
  span_id             String CODEC(ZSTD(1)),
  parent_span_id      String CODEC(ZSTD(1)),
  service_name        LowCardinality(String),
  span_name           LowCardinality(String),
  span_kind           LowCardinality(String),
  duration_ns         UInt64 CODEC(T64, ZSTD(1)),
  status_code         LowCardinality(String),
  status_message      String CODEC(ZSTD(1)),
  resource_attributes Map(LowCardinality(String), String) CODEC(ZSTD(1)),
  span_attributes     Map(LowCardinality(String), String) CODEC(ZSTD(1)),
  events Nested (ts DateTime64(9), name LowCardinality(String),
                 attributes Map(LowCardinality(String), String)),
  sample_weight       Float32 DEFAULT 1,     -- 1 / keep probability
  retention_days      UInt16,
  INDEX idx_trace  trace_id TYPE bloom_filter(0.001) GRANULARITY 1,
  INDEX idx_akeys  mapKeys(span_attributes) TYPE bloom_filter(0.01) GRANULARITY 1,
  INDEX idx_avals  mapValues(span_attributes) TYPE bloom_filter(0.01) GRANULARITY 1,
  INDEX idx_dur    duration_ns TYPE minmax GRANULARITY 1
) ENGINE = MergeTree
PARTITION BY toDate(timestamp)
ORDER BY (tenant_id, service_name, span_name, toUnixTimestamp(timestamp), trace_id)
TTL toDateTime(timestamp) + toIntervalDay(retention_days);

CREATE TABLE trace_index (
  tenant_id LowCardinality(String), trace_id String,
  start SimpleAggregateFunction(min, DateTime64(9)),
  end   SimpleAggregateFunction(max, DateTime64(9))
) ENGINE = AggregatingMergeTree ORDER BY (tenant_id, trace_id)
TTL toDateTime(end) + INTERVAL 30 DAY;
CREATE MATERIALIZED VIEW trace_index_mv TO trace_index AS
SELECT tenant_id, trace_id, min(timestamp) AS start,
       max(timestamp + toIntervalNanosecond(duration_ns)) AS end
FROM spans GROUP BY tenant_id, trace_id;

CREATE TABLE logs (
  tenant_id LowCardinality(String),
  timestamp DateTime64(9) CODEC(Delta, ZSTD(1)),
  trace_id String CODEC(ZSTD(1)), span_id String CODEC(ZSTD(1)),
  severity_text LowCardinality(String), severity_number UInt8,
  service_name LowCardinality(String),
  body String CODEC(ZSTD(1)),
  resource_attributes Map(LowCardinality(String), String) CODEC(ZSTD(1)),
  log_attributes      Map(LowCardinality(String), String) CODEC(ZSTD(1)),
  retention_days UInt16,
  INDEX idx_trace trace_id TYPE bloom_filter(0.001) GRANULARITY 1,
  INDEX idx_body  lower(body) TYPE tokenbf_v1(32768, 3, 0) GRANULARITY 1
) ENGINE = MergeTree PARTITION BY toDate(timestamp)
ORDER BY (tenant_id, service_name, toUnixTimestamp(timestamp))
TTL toDateTime(timestamp) + toIntervalDay(retention_days);

-- Written by the processor for EVERY entry span (server/consumer kind or root), before sampling
CREATE TABLE entry_spans (tenant_id LowCardinality(String), timestamp DateTime64(9),
  service_name LowCardinality(String), span_name LowCardinality(String),
  duration_ns UInt64, is_error UInt8
) ENGINE = MergeTree ORDER BY (tenant_id, service_name, timestamp)
TTL toDateTime(timestamp) + INTERVAL 2 DAY;

CREATE TABLE red_1m (
  tenant_id LowCardinality(String), service_name LowCardinality(String),
  span_name LowCardinality(String), minute DateTime,
  calls  SimpleAggregateFunction(sum, UInt64),
  errors SimpleAggregateFunction(sum, UInt64),
  dur    AggregateFunction(quantilesTDigest(0.5, 0.95, 0.99), UInt64)
) ENGINE = AggregatingMergeTree PARTITION BY toDate(minute)
ORDER BY (tenant_id, service_name, span_name, minute)
TTL minute + INTERVAL 30 DAY;
CREATE MATERIALIZED VIEW red_1m_mv TO red_1m AS
SELECT tenant_id, service_name, span_name, toStartOfMinute(timestamp) AS minute,
       count() AS calls, sum(is_error) AS errors,
       quantilesTDigestState(0.5, 0.95, 0.99)(duration_ns) AS dur
FROM entry_spans GROUP BY tenant_id, service_name, span_name, minute;
```

`edges_raw` (tenant\_id, timestamp, parent\_service, child\_service, is\_error, duration\_ns) and `service_edges_1m` (AggregatingMergeTree: calls, errors, p95 per edge per minute) follow the same pattern; the processor emits one edge row whenever a span's parent belongs to a different service within the buffered trace.

### PostgreSQL control plane

```mermaid
erDiagram
  TENANTS ||--o{ MEMBERSHIPS : has
  USERS ||--o{ MEMBERSHIPS : has
  TENANTS ||--o{ API_KEYS : issues
  TENANTS ||--|| QUOTAS : limits
  TENANTS ||--|| RETENTION_POLICIES : keeps
  TENANTS ||--|| SAMPLING_POLICIES : samples
  TENANTS ||--o{ ALERT_RULES : defines
  ALERT_RULES ||--|| ALERT_STATES : current
  ALERT_RULES ||--o{ ALERT_EVENTS : history
  ALERT_EVENTS ||--o{ NOTIFICATION_DELIVERIES : sends
  TENANTS ||--o{ SAVED_QUERIES : saves
```

| Table | Key columns |
| --- | --- |
| `api_keys` | `kind` (`ingest` or `query`), `prefix` unique, `key_hash`, `revoked_at` |
| `quotas` | `spans_per_sec`, `logs_per_sec`, `max_payload_bytes` |
| `retention_policies` | `traces_days`, `logs_days` (copied into `retention_days` at insert) |
| `sampling_policies` | `keep_errors` (always true in v1), `slow_threshold_ms` per service (jsonb), `base_rate` (0-1), `decision_wait_ms` |
| `alert_rules` | `kind` (`error_rate`, `p95_latency`, `log_match_count`), `service`, `span_name`, `comparator`, `threshold`, `window_s`, `for_s`, `severity`, `webhook_url`, `secret_ciphertext`, `enabled` |
| `alert_states` | `rule_id` PK, `state` (`ok`, `pending`, `firing`), `since`, `last_value`, `last_evaluated_at` |
| `alert_events` | `rule_id`, `from_state`, `to_state`, `value`, `example_trace_ids`, `at` |

Tenants, users, memberships, refresh tokens and audit log follow the shared auth pattern. Save `EXPLAIN indexes = 1` output for the trace-by-ID and trace-search queries in `docs/database.md` to show partition pruning and skip-index use.

## API contract

Spanlens exposes two surfaces: standard OTLP ingest endpoints that any OpenTelemetry SDK or Collector can target, and a versioned JSON query and control API for the web app. Write the query API in `docs/api/openapi.yaml` before implementing it.

### Ingest (OTLP)

| Protocol | Endpoint | Auth |
| --- | --- | --- |
| OTLP/gRPC | `:4317` `opentelemetry.proto.collector.trace.v1.TraceService/Export`, `...logs.v1.LogsService/Export` | Metadata `authorization: Bearer sl_ingest_<prefix>_<secret>` |
| OTLP/HTTP | `POST :4318/v1/traces`, `POST :4318/v1/logs` (protobuf or JSON, gzip accepted) | Header `Authorization: Bearer ...` |

Behaviour: reject payloads over the tenant's `max_payload_bytes` (`413` / `RESOURCE_EXHAUSTED`); on quota exhaustion return HTTP `429` with `Retry-After` or gRPC `RESOURCE_EXHAUSTED` with retry info, which OpenTelemetry exporters honour; return partial-success counts per the OTLP spec when some spans are invalid. A user's app is configured with only standard variables:

```bash
OTEL_EXPORTER_OTLP_ENDPOINT=https://ingest.spanlens.example.com
OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer sl_ingest_7c1e_..."
OTEL_SERVICE_NAME=checkout
```

### Query and control API (`/api/v1`)

| Method | Path | Purpose | Role |
| --- | --- | --- | --- |
| POST | `/auth/signup`, `/auth/login`, `/auth/refresh`, `/auth/logout` | Auth | Public / cookie |
| GET | `/services?start=&end=` | Services seen in range with RED summary | viewer |
| GET | `/services/{service}/operations?start=&end=` | Span names for a service | viewer |
| GET | `/traces?service=&operation=&min_duration_ms=&max_duration_ms=&status=&attr.<key>=<value>&start=&end=&limit=&cursor=` | Trace search; returns root span summary, duration, span count, error flag | viewer |
| GET | `/traces/{trace_id}` | Full trace: spans, computed tree, critical path span IDs, clock-skew warnings | viewer |
| GET | `/traces/{trace_id}/logs` | Logs carrying this trace ID | viewer |
| GET | `/logs?q=&service=&severity_gte=&trace_id=&start=&end=&cursor=` | Log search (token match on body, attribute filters) | viewer |
| GET | `/logs/tail?service=&q=` | Live tail over Server-Sent Events, rate-limited | viewer |
| GET | `/metrics/red?service=&operation=&start=&end=&step=60` | Rate, error rate and p50/p95/p99 series | viewer |
| GET | `/service-map?start=&end=` | Nodes and edges with calls, errors, p95 | viewer |
| GET, POST, PATCH, DELETE | `/alert-rules`, `/alert-rules/{id}` | Manage alert rules | developer |
| POST | `/alert-rules/{id}/test` | Evaluate now and preview the notification | developer |
| GET | `/alert-events?rule_id=&cursor=` | Alert state transitions | viewer |
| GET, PUT | `/settings/retention`, `/settings/sampling`, `/settings/quotas` | Tenant settings (quotas read-only for non-owners) | admin |
| GET, POST, DELETE | `/api-keys`, `/api-keys/{id}` | Ingest and query keys | admin |
| GET | `/healthz`, `/readyz`, `/metrics` | Health and Prometheus | Public / internal |

### Example: trace search response

```json
{
  "traces": [
    {"trace_id": "4bf92f3577b34da6a3ce929d0e0e4736", "root_service": "frontend-api",
     "root_operation": "POST /checkout", "start": "2026-12-12T06:01:22.104Z",
     "duration_ms": 1843.2, "span_count": 37, "error": true,
     "services": ["frontend-api", "checkout", "inventory"], "sample_weight": 1.0}
  ],
  "next_cursor": "eyJ0cyI6..."
}
```

### Query safety rules

- Every query requires a time range; the API caps it (default 24 h, max 7 days) and always filters by `tenant_id` first.
- Never interpolate user input into SQL. Use ClickHouse query parameters (`{name:Type}`) for every value; attribute keys are validated against `^[A-Za-z0-9_.\-]{1,128}$`.
- Set `max_execution_time`, `max_rows_to_read` and `max_result_rows` per query so one heavy search cannot starve the cluster; return `422` with a hint to narrow the range when limits trip.
- Errors use RFC 9457; pagination uses opaque cursors encoding `(timestamp, trace_id)`.

## Core algorithms and signature features

Five features carry the engineering story: trace-affine partitioning, a memory-bounded tail sampler, a backpressured batch writer with deduplicated retries, a two-phase trace query with critical-path analysis, and an alert state machine. Pure logic (sampler, critical path, OTLP mapping, alert transitions) must be unit-tested without any database.

### 1. OTLP flattening and trace-affine partitioning

Walk `ResourceSpans` to `ScopeSpans` to `Span`. Flatten `AnyValue` attributes into `map[string]string`: nested key-value lists become dotted keys, arrays become JSON strings, bytes become base64. Encode trace and span IDs as lowercase hex; reject all-zero IDs. Produce each span as one record keyed by its trace ID, so Kafka's partitioner sends every span of a trace to the same partition and therefore to the same processor. Logs are keyed by trace ID when present, otherwise round-robin.

### 2. Tail-based sampler

```text
buffers:   map[traceID] -> {spans, firstSeen, hasError, maxEntryDurationByService}
deadlines: timing wheel (1 s slots) of traceIDs due for a decision at firstSeen + decision_wait
decided:   LRU map[traceID] -> keep|drop  (TTL 5 min) so late spans follow the earlier decision

on span:   if decided[trace] exists -> follow it
           else append to buffer; update hasError and durations; schedule deadline on first span
on tick:   for each due trace: keep = hasError
                               || entry duration > slow_threshold(service)
                               || hash64(traceID) % 10000 < base_rate * 10000
           weight = 1 for error or slow keeps, 1 / base_rate for probabilistic keeps
           emit kept spans to writer; record decision; free buffer
```

- **Deterministic probability:** hashing the trace ID (not a random number) means any processor, or an upstream collector using the same rule, makes the same choice.
- **Memory bounds:** cap traces in buffer (default 200,000) and spans per trace (default 5,000). On overflow, force an early decision on the oldest traces and count `sampler_forced_decisions_total`.
- **Rebalancing:** when Kafka revokes a partition, decide immediately for all buffered traces from that partition, flush, and only then commit offsets.
- **Pre-sampling outputs:** before deciding, emit one `entry_spans` row per entry span and one `edges_raw` row per cross-service parent-child pair, so RED metrics and the service map count all traffic.

### 3. Batch writer with backpressure and deduplicated retries

Buffer rows per table; flush at 50,000 rows or 1 s, whichever comes first, as one native batch insert. Commit Kafka offsets only after every table in that batch is inserted. If the buffer exceeds its limit, pause fetching (`PauseFetchPartitions` in franz-go) until it drains: slow storage slows consumption instead of exhausting memory, and Redpanda absorbs the backlog. Retries use exponential backoff and an `insert_deduplication_token` derived from `(topic, partition, first offset, last offset, table)`, with `non_replicated_deduplication_window` enabled on the tables, so a batch re-sent after a crash is not stored twice. Verify this with a test that kills the processor between insert and commit.

### 4. Ingest quotas without a Redis call per request

Each ingest replica leases tokens in blocks (for example 1,000 spans) from the tenant's Redis token bucket and spends them locally, refilling when half are used. Ingest hot-path latency stays low, and the global limit can only be exceeded by at most one block per replica, which you state explicitly.

### 5. Trace assembly, clock skew and critical path

Build the span tree from `parent_span_id`; attach orphans (missing parents) to a synthetic root and flag them. If a child starts before its parent beyond a 1 ms tolerance and the spans come from different services, shift the child's subtree to start inside the parent and mark the adjustment in the UI.

Critical path: start at the root's end time; repeatedly pick the child that finishes last before the current cursor, add the gap between that child's end and the cursor as the parent's self time on the path, recurse into the child, then move the cursor to the child's start. Sort children by end time once, giving O(n log n). Highlight the resulting spans in the waterfall.

### 6. Two-phase trace search

Phase 1 finds candidate trace IDs: `SELECT trace_id, max(timestamp) ... FROM spans WHERE tenant_id = {t} AND service_name = {s} AND span_name = {op} AND timestamp BETWEEN ... AND duration_ns >= ... GROUP BY trace_id ORDER BY max(timestamp) DESC LIMIT {n}`. The ORDER BY key prefix `(tenant_id, service_name, span_name, time)` makes this a range scan; bloom-filter skip indexes handle attribute filters. Phase 2 loads summaries for only those IDs using `trace_index` for time bounds, which turns trace-by-ID from a full scan into a partition-pruned, bloom-filtered read.

### 7. RED metrics and service map

`quantilesTDigestMerge(0.5, 0.95, 0.99)(dur)` over `red_1m`, re-bucketed to the requested step. Error rate is `errors / calls`. The service map merges `service_edges_1m` over the range and is laid out client-side with elkjs.

### 8. Alert evaluator

One `api` instance holds `pg_try_advisory_lock(hashtext('spanlens-alerts'))` and evaluates every 30 s. Per rule: compute the value over `window_s`; transitions are `ok` to `pending` on breach, `pending` to `firing` after the breach persists for `for_s`, `firing` to `ok` after it clears for one full window (hysteresis prevents flapping). Each transition writes an `alert_events` row with up to 3 example trace IDs and sends a Standard Webhooks-signed notification with retries.

### DSA concepts you must be able to explain

Consistent hashing for partition affinity; hash maps with LRU eviction; timing wheels; t-digest quantile sketches; bloom filters and why they give false positives but never false negatives; tree construction and longest-path traversal; producer-consumer backpressure; columnar storage and sort keys.

## Reliability, security and observability

The pipeline must degrade predictably: under overload it sheds load at ingest with retryable errors rather than losing accepted data, and every accepted batch reaches ClickHouse at least once. Each failure below needs a defined behaviour and, where marked, a test.

### Failure handling

| Failure | Behaviour | Test |
| --- | --- | --- |
| Burst above quota | Ingest returns `429` / `RESOURCE_EXHAUSTED`; OTel exporters retry with backoff | k6 or telemetrygen burst; assert no accepted data lost |
| Redpanda unavailable | Ingest fails produce and returns `503` (retryable); never acknowledges data it did not persist | Stop the broker during ingest |
| ClickHouse slow or down | Writer retries with backoff; consumers pause fetching; lag grows in Redpanda; nothing committed until inserted | Stop ClickHouse for 2 minutes, restart, assert row counts match produced counts minus sampled-out traces |
| Processor crash between insert and commit | Batch re-consumed; deduplication token prevents duplicate rows | Integration: kill at a failpoint, compare counts |
| Consumer rebalance | Buffered traces from revoked partitions are decided and flushed before commit | Integration: add a second processor mid-run |
| Trace larger than limits | Early decision; excess spans counted and dropped with a metric | Unit |
| Heavy query | ClickHouse limits (`max_execution_time`, `max_rows_to_read`) return `422`; other queries unaffected | Integration |
| Alert evaluator node dies | Another `api` instance acquires the advisory lock on its next tick | Integration |
| Deploy | SIGTERM: ingest stops accepting and drains; processor finishes current batch, commits, leaves group | Integration |

### Security

| Threat | Control |
| --- | --- |
| Cross-tenant data access | `tenant_id` derived from the API key or JWT only; first filter in every query; tests attempt cross-tenant reads |
| SQL injection through search filters | ClickHouse query parameters for every value; validated attribute keys; no string-built SQL |
| Secrets inside telemetry | Ingest-time attribute redaction rules (default: drop `authorization`, `cookie`, `password` keys; mask card-like digit runs in log bodies); documented as best effort |
| Ingest key leakage | Separate ingest and query keys; ingest keys cannot read; hashed at rest; revocable |
| Resource exhaustion | Payload size limits, per-tenant quotas, bounded buffers, query limits |
| Alert webhook SSRF | Same private-IP and scheme checks as Hookline-style delivery; signed notifications |
| Dashboard auth | argon2id, short JWT, rotating refresh cookie, CSRF protection, strict CSP |
| Supply chain | `govulncheck`, `npm audit`, Trivy, gitleaks in CI; non-root distroless images |

Write `docs/security.md` as a STRIDE table with known gaps listed honestly.

### Observability of Spanlens itself

- **Metrics:** `spanlens_ingest_spans_total{tenant,result}`, `spanlens_ingest_request_duration_seconds`, `spanlens_quota_rejections_total`, consumer lag per partition (from franz-go), `spanlens_sampler_traces_buffered`, `spanlens_sampler_decisions_total{reason=error|slow|probabilistic|dropped|forced}`, `spanlens_writer_batch_rows`, `spanlens_writer_insert_duration_seconds`, `spanlens_writer_retries_total`, `spanlens_query_duration_seconds{endpoint}`, `spanlens_alert_evaluations_total`. Keep tenant labels bounded.
- **Dashboards:** a committed Grafana dashboard showing ingest rate vs written rate, end-to-end freshness (now minus newest stored timestamp), consumer lag, sampler keep ratio and memory, and query latency.
- **Logs:** JSON via `slog`; never log telemetry payloads.
- **SLOs to define and measure (not claim):** freshness p95 (span received to queryable) at a stated ingest rate; trace-by-ID p95. Runbooks in `docs/runbooks/` for growing consumer lag, ClickHouse disk usage, too-many-parts errors, and sampler memory pressure.

## Frontend and UI specification

The app is built around one investigation loop: notice a problem (service health or alert), find an example (trace search), explain it (waterfall, critical path, logs). Every screen links forward in that loop. Build it in `apps/web` with the App Router; the global time range lives in the URL so any view can be shared.

### Routes

| Route | Purpose | Key content |
| --- | --- | --- |
| `/onboarding` | First data | OTLP endpoint, generated ingest key, copy-paste env vars for Node, Python, Go and the Collector, and a live "waiting for first span" indicator |
| `/services` | Health overview | Table per service: request rate, error rate, p50/p95/p99 with sparklines (uPlot), sorted by error rate; click opens service detail |
| `/services/[name]` | Service detail | RED charts with a shared crosshair, operations table, top slow and failing example traces, upstream and downstream services |
| `/traces` | Search | Filter bar (service, operation, duration range, status, attribute chips `key=value`), a duration-vs-time scatter plot of results (click a point to open the trace, brush to filter), results table |
| `/traces/[traceId]` | Trace view | Header (root, duration, span count, services, errors, skew warnings); waterfall: virtualized rows, collapsible tree, service colour bars on a shared time axis, critical-path toggle, minimap for long traces; span drawer with attributes (searchable), events, resource, and a Logs tab |
| `/logs` | Log search | Query box with token search and filters, severity histogram over time, virtualized log list in monospace, expandable rows with attributes, "open trace" link, live tail toggle (SSE) with pause-on-scroll |
| `/map` | Service map | Layered graph (elkjs), edges weighted by calls and coloured by error rate, click a node to filter, an accessible list view alternative |
| `/alerts` | Alerting | Rules table with current state, rule editor with live preview chart of the metric and threshold line, state history timeline per rule |
| `/settings/*` | Admin | API keys (ingest vs query), retention, sampling (with an explanation of what is kept), quotas, members |

### Design tokens (starting point)

```ts
export const tokens = {
  font: { sans: 'Inter, system-ui, sans-serif', mono: 'JetBrains Mono, ui-monospace, monospace' },
  size: { xs: 11, sm: 12, base: 13, md: 15, lg: 18, xl: 22 },   // data-dense
  space: [0, 2, 4, 8, 12, 16, 24, 32],
  radius: { sm: 3, md: 6 },
  motion: { fast: 100, base: 160, easing: 'cubic-bezier(0.2, 0, 0, 1)' },
  severity: { trace: 'zinc', debug: 'slate', info: 'sky', warn: 'amber', error: 'red', fatal: 'fuchsia' },
  services: 'Okabe-Ito based, 8 colour-blind-safe hues, assigned by stable hash of service name',
} as const;
```

Dark theme first (operators work at night), equal-quality light theme, both from CSS variables in Tailwind v4 `@theme`.

### Components to build once and reuse

`TimeRangePicker` (relative and absolute, URL-synced), `TimeSeriesChart` (uPlot wrapper with crosshair sync and accessible summary), `Waterfall` (virtualized, keyboard navigable: arrow keys move between spans, Enter opens drawer, Left/Right collapse and expand), `SpanDrawer`, `AttributeTable` (search, copy key or value, "filter by this"), `LogLine`, `ServiceBadge`, `DurationText` (auto units, tabular numerals), `ScatterPlot`, `FilterChips`, `EmptyState` with setup hints, `ErrorState` with request ID.

### Quality rules

- Waterfall renders a 5,000-span trace without jank: measure frame time and record it.
- Motion only for expand and collapse, drawer open, and live-tail arrivals; respects `prefers-reduced-motion`.
- Loading, empty, error and success states for every view; Playwright screenshots at 1440, 1024 and 390 px; axe on every route.
- Lighthouse scores for Services and Trace view recorded in `docs/benchmarks/frontend.md` (target 90+ for accessibility).

## Repository structure

One monorepo: a Go module with three binaries, ClickHouse and PostgreSQL migrations, the Next.js app, the demo shop that generates realistic telemetry, and everything needed to run, test, deploy and explain the system.

```text
spanlens/
├── README.md                  # pitch, demo GIF, architecture, quick start, feature status, benchmarks, limitations
├── Makefile                   # up, down, migrate, test, test-integration, lint, demo, loadgen, bench
├── .env.example
├── go.mod
├── cmd/
│   ├── ingest/main.go
│   ├── processor/main.go
│   └── api/main.go
├── internal/
│   ├── config/  telemetry/  httpx/  auth/  tenancy/
│   ├── otlp/                  # receivers (gRPC + HTTP), decode, flatten, validate
│   ├── quota/                 # Redis token buckets with local token leasing
│   ├── kafkax/                # franz-go producer and consumer setup
│   ├── sampler/               # tail sampler, timing wheel, decision LRU (pure, unit-tested)
│   ├── presample/             # entry_spans and edges_raw emitters
│   ├── writer/                # batching, dedup tokens, backpressure
│   ├── chstore/               # ClickHouse queries (parameterized)
│   ├── pgstore/               # sqlc-generated control-plane code
│   ├── traces/                # tree assembly, skew adjustment, critical path (pure)
│   ├── query/                 # search, logs, RED, service map handlers
│   └── alerts/                # evaluator, state machine, notifier
├── db/
│   ├── clickhouse/migrations/
│   ├── postgres/migrations/  postgres/queries/  sqlc.yaml
├── apps/web/                  # Next.js 16 app
│   ├── app/  components/  lib/  lib/tokens.ts
│   └── e2e/
├── demo/
│   ├── frontend-api/          # Node.js + OTel SDK
│   ├── checkout/              # Go + OTel SDK
│   ├── inventory/             # Python FastAPI + OTel SDK
│   └── traffic/               # k6 script driving the shop; fault flags via env
├── deploy/
│   ├── compose/               # docker-compose.yml (full stack + demo), prod overrides, Caddyfile
│   ├── docker/
│   ├── observability/         # prometheus.yml, grafana dashboards for Spanlens itself
│   └── k8s/                   # optional
├── bench/
│   ├── telemetrygen/          # scripts for ingest load at fixed rates
│   └── k6/                    # query API load
├── testdata/otlp/             # golden OTLP payloads and expected rows
├── docs/
│   ├── PROMPT.md  PROGRESS.md  architecture.md  database.md  security.md  scaling.md
│   ├── api/openapi.yaml
│   ├── adr/  benchmarks/  runbooks/
└── .github/workflows/ci.yml  release.yml  bench.yml (manual)
```

ADR template: Context, Decision, Alternatives considered, Consequences, Status. Aim for 8-10 ADRs by week 8.

## Testing, benchmarks and CI/CD

Tests prove that accepted data is stored at least once and sampled correctly; benchmarks produce the only numbers allowed on the resume. Target at least 80% line coverage on `otlp`, `sampler`, `writer`, `traces` and `alerts`, and report the real figure.

### Test plan

| Layer | Tool | Must cover |
| --- | --- | --- |
| Unit | `go test -race` | Attribute flattening (nested, arrays, bytes); ID validation; sampler policies and deterministic hashing; buffer limits and forced decisions; late spans following decisions; critical path on hand-built trees (sequential, parallel, nested, orphan); skew adjustment; alert state machine table tests |
| Golden files | `testdata/otlp/*.pb` to expected rows | Exact row output for real SDK payloads from Node, Python and Go |
| Integration | testcontainers-go (Redpanda, ClickHouse, PostgreSQL, Redis) | End-to-end ingest to query; quota rejection; error traces always kept at a 1% base rate; crash between insert and commit produces no duplicates; consumer rebalance flushes; TTL by retention; cross-tenant isolation; query limits return `422` |
| Chaos | Compose scripts | Stop ClickHouse 2 min under load; stop Redpanda; kill processor; assert produced vs stored counts reconcile (accounting for sampled-out traces using decision counters) |
| Frontend | Vitest + Testing Library | Duration formatting, waterfall layout maths (pure), filter URL encoding |
| End-to-end | Playwright + axe | Onboarding shows first span from the demo shop; search, open trace, open logs; create alert and see it fire with the demo shop's fault flag on |

### Benchmarks (record hardware, versions, commands and raw output)

| Benchmark | Method | Report |
| --- | --- | --- |
| Sustained ingest | `telemetrygen traces` at increasing fixed rates for 10 minutes each | Highest rate with stable consumer lag; CPU and memory per component |
| Freshness | Timestamp in span attribute vs time it becomes queryable | p50/p95 at two ingest rates |
| Storage efficiency | ClickHouse `system.parts` compressed vs uncompressed bytes, and bytes per span | Compression ratio per column group; effect of codecs and LowCardinality (measure with and without) |
| Query latency | k6 on trace-by-ID, search (1 h, 24 h), RED, logs search, with a stated row count loaded | p50/p95 per query; `EXPLAIN indexes = 1` showing granules skipped |
| Sampler | Go benchmark with 100,000 concurrent traces | Spans/s processed, memory per buffered trace |

Write a short interpretation: what the bottleneck was and what you changed (batch size, ORDER BY key, codecs, partition count). One honest before-and-after story beats a single impressive number.

### CI pipeline (`.github/workflows/ci.yml`)

```yaml
on: [push, pull_request]
jobs:
  go:          # golangci-lint, go vet, govulncheck, go test -race ./... (unit + golden)
  integration: # testcontainers with Redpanda, ClickHouse, PostgreSQL, Redis
  migrations:  # apply ClickHouse and PostgreSQL migrations to empty databases, then re-run (idempotent check)
  web:         # eslint, tsc --noEmit, vitest, next build
  e2e:         # compose up full stack + demo shop, playwright, upload report
  security:    # gitleaks, trivy fs + images
  images:      # on main: build and push ingest, processor, api, web to GHCR
```

`release.yml` deploys tagged images to the VM after running migrations as a one-off container. `bench.yml` is manual and uploads results as artifacts. Branch protection requires `go`, `integration`, `web` and `e2e`.

## Deployment and scaling path

Ship to one Linux VM with about 4 vCPU and 8 GB RAM running Docker Compose behind Caddy, with the demo shop generating live traffic so the deployed app always has real data to explore. Everything beyond one node is a documented design.

### Deployment

```mermaid
flowchart LR
  DEMO[demo shop: 3 services + traffic] -->|OTLP| CD[Caddy: TLS]
  EXT[External apps] -->|OTLP over HTTPS| CD
  CD -->|ingest.example.com| IN[ingest]
  CD -->|app.example.com| WEB[web]
  CD -->|api.example.com| API[api]
  IN --> RP[(Redpanda, single node)]
  IN --> R[(Redis)]
  RP --> PR[processor x2]
  PR --> CH[(ClickHouse, volume)]
  API --> CH
  API --> PG[(PostgreSQL)]
  IN --> PM[Prometheus]
  PR --> PM
  API --> PM
  PM --> GF[Grafana, basic auth]
```

Script and document in `docs/deploy.md`: VM provisioning and hardening (SSH keys, firewall for 22, 80, 443 plus 4317 if exposing gRPC), Docker install, secrets in `.env` from a secrets store, run both migration sets as one-off containers, `docker compose up -d`, verify `/readyz`, ClickHouse memory limits set explicitly, nightly PostgreSQL `pg_dump` with a tested restore. Telemetry data is treated as disposable (TTL) and not backed up; document that choice. Set the demo shop's retention to 3 days to control disk use.

### Key environment variables

| Variable | Purpose |
| --- | --- |
| `CLICKHOUSE_DSN`, `KAFKA_BROKERS`, `DATABASE_URL`, `REDIS_URL` | Connections |
| `SPANS_TOPIC_PARTITIONS` | Processor parallelism ceiling (default 12) |
| `SAMPLER_DECISION_WAIT_MS`, `SAMPLER_MAX_TRACES`, `SAMPLER_MAX_SPANS_PER_TRACE` | Sampler bounds |
| `WRITER_BATCH_ROWS`, `WRITER_FLUSH_MS`, `WRITER_MAX_BUFFER_ROWS` | Batching and backpressure |
| `QUERY_MAX_RANGE_HOURS`, `QUERY_MAX_EXECUTION_SECONDS` | Query safety |
| `JWT_SIGNING_KEY`, `MASTER_ENCRYPTION_KEY` | Auth and alert webhook secrets |

### From 100 to 1 million users

| Stage | Load assumption (state it as an assumption) | Changes | Status |
| --- | --- | --- | --- |
| 100 users | Thousands of spans per second | One VM, single-node Redpanda and ClickHouse, 2 processors | Implemented |
| 100,000 users | Hundreds of thousands of spans per second | 3-node Redpanda with replication factor 3; ClickHouse cluster with `ReplicatedMergeTree` and ClickHouse Keeper, sharded by `tenant_id`; ingest behind a load balancer; processors scaled to partition count; head sampling at the SDK or Collector for the noisiest tenants | Designed |
| 1 million users | Millions of spans per second | Tiered storage (hot local disk, cold object storage via ClickHouse storage policies); per-region ingest with regional clusters; per-tenant shard placement; query cost accounting and concurrency limits per tenant; separate log and trace clusters | Designed only |

Write `docs/scaling.md` covering the first bottleneck you observed in benchmarks (likely ClickHouse merge pressure or processor CPU for protobuf decoding), how you detected it, and what you would change next.

## 8-week build plan

A deployed MVP that ingests real OTLP data and shows searchable traces exists by the end of week 4, before sampling, metrics or alerting. Do not start a phase until the previous gate's evidence is in `docs/PROGRESS.md`.

| Week | Objective | Backend | Frontend | Learn | Tests | Gate (evidence required) |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | Phase 0-1: foundations | Repo, Compose (Redpanda, ClickHouse, PostgreSQL, Redis), migrations for both stores, config, auth, tenants, API keys (ingest and query) | Next.js scaffold, tokens, auth pages | OTLP data model, ClickHouse MergeTree, Kafka basics | Unit: auth; migrations apply cleanly twice | CI green; demo shop runs and exports to a local Collector |
| 2 | Phase 2: ingest path | OTLP HTTP and gRPC receivers, flattening, validation, key auth, produce to Redpanda keyed by trace ID; processor v0 writes all spans (no sampling) in batches; offsets after insert | Onboarding page with env vars and first-span indicator | Protobuf in Go, franz-go, clickhouse-go batches | Golden-file OTLP tests; integration ingest to ClickHouse | Demo shop traces stored; row counts match produced counts |
| 3 | Phase 3: query basics | Trace-by-ID via `trace_index`, tree assembly, skew handling, critical path; trace search phase 1 and 2; logs ingest and search | Trace search page, waterfall v1, span drawer | ClickHouse query parameters, skip indexes, EXPLAIN | Unit: critical path, skew; integration: search filters, cross-tenant | Find a slow trace from the demo shop and explain it in the UI |
| 4 | Phase 4: MVP deploy | Quotas (Redis with token leasing), payload limits, query limits | Logs page, trace-to-logs link, states for all views | Caddy, Compose prod, GitHub Actions deploy | Playwright: onboarding to trace view; axe | Public HTTPS deployment with live demo traffic; demo video draft |
| 5 | Phase 5: tail sampling | Sampler with timing wheel, decision LRU, limits, deterministic hash, sample weights; rebalance flush; pre-sampling `entry_spans` and `edges_raw` | Sampling settings page with explanation | Tail sampling trade-offs, consumer group rebalancing | Unit: policies, limits; integration: errors always kept, rebalance | Error traces kept at 1% base rate (test); keep ratio visible on Grafana |
| 6 | Phase 6: metrics and alerts | RED and edge materialized views, service map endpoint, alert evaluator with advisory lock, state machine, signed notifications | Services and service detail pages, service map, alerts pages | t-digest, AggregatingMergeTree, alert hysteresis | Unit: alert state table; integration: alert fires with demo fault flag | Alert fires and resolves on the deployed instance; ADRs 1-4 written |
| 7 | Phase 7: reliability and performance | Dedup tokens for retried inserts, backpressure pause, chaos scripts, codec and ORDER BY experiments | Waterfall virtualization for 5,000 spans, minimap, keyboard navigation, live tail | telemetrygen, ClickHouse system tables, pprof | Crash-between-insert-and-commit test; chaos scripts; k6 query suite | `docs/benchmarks/` with ingest, freshness, compression and query results plus one before-and-after optimization |
| 8 | Phase 8: polish and proof | Runbooks, scaling doc, security doc, optional k8s manifests | Final visual and responsive review, accessible chart summaries | Writing ADRs and READMEs | Full CI green | README complete, 2-minute demo video, tagged v1.0.0 |

Stretch, only after the week 8 gate: OTLP metrics ingest, saved queries and dashboards, exemplars linking metrics to traces.

## Definition of done, resume, interviews and demo

Spanlens is finished when a stranger can point any OpenTelemetry SDK at the deployed endpoint, see their traces within seconds, and verify every performance claim from committed benchmarks.

### Definition of done

- [ ] `make up` starts the full stack plus demo shop; unit, golden and integration tests pass; CI green on `main`.
- [ ] Public HTTPS deployment with live demo traffic and a read-only demo login.
- [ ] Error traces always survive sampling (test); crash-between-insert-and-commit produces no duplicates (test).
- [ ] Alert fires and resolves on the deployed instance using the demo shop's fault flag.
- [ ] Grafana dashboard for Spanlens itself committed.
- [ ] `docs/benchmarks/` with ingest, freshness, compression and query results, hardware and commands, plus one before-and-after optimization.
- [ ] 8 or more ADRs, `database.md` with EXPLAIN output, `security.md`, `scaling.md`, runbooks, known limitations.
- [ ] README: problem, demo GIF, architecture, quick start, feature status table, benchmarks summary, limitations, roadmap; 2-minute demo video.

### Resume bullets (fill brackets only with measured numbers)

- Built Spanlens, an OpenTelemetry-native trace and log backend in Go (OTLP gRPC/HTTP ingest, Redpanda buffer, ClickHouse storage) sustaining \[N\] spans/s with stable consumer lag on a \[vCPU/RAM\] VM.
- Implemented memory-bounded tail-based sampling with trace-affine Kafka partitioning, keeping 100% of error traces while storing \[X\]% of total spans; computed RED metrics before sampling to avoid biased error rates.
- Designed ClickHouse schemas with codecs, LowCardinality and skip indexes achieving \[R\]x compression; reduced trace-by-ID p95 from \[A\] to \[B\] ms with a materialized trace index.
- Made ingestion crash-safe with offset-after-insert commits, deduplication tokens and consumer backpressure, verified by fault-injection tests.
- Shipped a Next.js investigation UI with a virtualized waterfall and critical-path analysis, plus threshold alerting with a hysteresis state machine and signed webhooks.

### Questions an interviewer will ask

1. Why put Kafka (Redpanda) between ingest and ClickHouse? What happens without it?
2. How does partitioning by trace ID make tail sampling possible? What happens during a rebalance?
3. Head vs tail sampling: trade-offs in cost, memory and correctness.
4. Why compute RED metrics before sampling? What would go wrong otherwise?
5. Explain your ClickHouse ORDER BY key. Which queries does it serve well and badly?
6. How do bloom-filter skip indexes work, and why can't they give false negatives?
7. Your processor crashes after inserting but before committing offsets. What happens?
8. How do you protect the cluster from one tenant's expensive query?
9. How does your critical-path algorithm work, and what is its complexity?
10. How would you scale to 100x the ingest rate? What breaks first?
11. How do t-digests approximate percentiles, and why can't you average p95s?

### Likely objections and how the project answers them

| Objection | Answer with evidence |
| --- | --- |
| "You just glued Kafka and ClickHouse together." | Show the sampler, pre-sampling metrics, dedup tokens and backpressure tests |
| "Why not use Jaeger or ClickStack?" | You studied them; this project is about understanding the write path, sampling and schema trade-offs, documented in ADRs |
| "Numbers look made up." | Point to `docs/benchmarks/` with commands, hardware and raw output, rerunnable via `make bench` |

### Demo strategy (2 minutes)

1. **0:00-0:15** Problem and architecture.
2. **0:15-0:40** Copy env vars from onboarding into a fresh app; first span appears live.
3. **0:40-1:15** Turn on the demo shop's slow-inventory flag; the Services page shows p95 rising; the alert fires.
4. **1:15-1:45** Open an example trace from the alert; critical-path highlight points at `inventory.reserve`; open its logs.
5. **1:45-2:00** Grafana for Spanlens itself and the benchmarks table.

Pin the repo, put the live URL and video at the top of the README, and keep a read-only demo login there for recruiters.
