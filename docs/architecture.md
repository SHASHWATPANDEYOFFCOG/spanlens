# Architecture

Spanlens accepts OpenTelemetry traces and logs over standard OTLP, keeps the
traces worth keeping, stores everything in ClickHouse and serves a query API
and web app on top.

## Data path

```mermaid
flowchart LR
  SDK[OTel SDKs / Collector] -->|OTLP gRPC 4317, HTTP 4318| I[ingest]
  I -->|key, quota| R[(Redis)]
  I -->|spans.v1, logs.v1<br/>keyed by trace ID| RP[(Redpanda)]
  RP --> P[processor<br/>tail sampler + batch writer]
  P --> C[(ClickHouse)]
  P -. sampling policy .-> PG[(PostgreSQL)]
  W[web: Next.js] --> A[api]
  A --> C
  A --> PG
  A -->|webhooks| H[receivers]
```

**ingest** authenticates the ingest key (cached for 30 s), checks the payload
size and the tenant's rate quota, validates and redacts attributes, and
produces to Redpanda. The record key is the trace ID, so every span of a trace
lands on the same partition. A request is acknowledged only after Redpanda has
the data; if Redpanda is down, ingest answers 503 and OTLP exporters retry.

**Quotas** are Redis token buckets. Each ingest replica leases tokens in blocks
and spends them locally, so Redis sees about one call per block, not one per
request. Over-quota requests get 429 with `Retry-After` (gRPC
`RESOURCE_EXHAUSTED`).

**processor** is a Kafka consumer group. Each member owns some partitions and
therefore whole traces. For every span it first derives the rows behind RED
metrics and the service map (`entry_spans`, `edges_raw`), then buffers the
span in the tail sampler. After the decision wait (10 s by default) the
sampler keeps the trace if it has an error, if an entry span was slower than
its service's threshold, or if a hash of the trace ID falls under the base
rate. Kept spans and all logs go to the batch writer.

The writer inserts in large batches (50,000 rows or 1 s) and commits Kafka
offsets only after the rows are stored. A crash therefore replays records
instead of losing them, and each insert carries a deduplication token derived
from its rows so a replayed batch is not stored twice. When the writer falls
behind, the processor pauses fetching instead of growing memory.

**ClickHouse** holds spans, logs and the derived tables. Materialized views
maintain per-minute RED aggregates (`red_1m`), service edges
(`service_edges_1m`) and a per-trace time index (`trace_index`). See
[database.md](database.md).

**api** serves the web app: auth, API keys, telemetry queries, live log tail
(server-sent events), alert rules and settings. Every ClickHouse query is
scoped to the caller's tenant and runs with execution-time and rows-read
limits. The api also runs the alert evaluator. One instance holds a
PostgreSQL advisory lock and evaluates every rule every 30 s. State changes go
into a durable delivery queue and are POSTed to webhooks signed with Standard
Webhooks headers, retried with backoff (30 s up to 2 h, six attempts).

**PostgreSQL** is the control plane: tenants, users, memberships, refresh
tokens, API keys, quotas, retention and sampling policies, alert rules and
their history, and an audit log.

## Why metrics come from unsampled data

Tail sampling keeps every error trace but only a fraction of healthy ones. RED
metrics computed from stored spans would therefore overstate error rates.
`entry_spans` and `edges_raw` are written before sampling, from every span, so
the Services page, service map and error-rate alerts reflect all traffic.

## Delivery guarantees

- Ingest to Redpanda: acknowledged only after the produce succeeds.
- Redpanda to ClickHouse: at least once, with deduplicated inserts, so in
  practice each row is stored once (checked in CI by comparing what the demo
  shop sent with what ClickHouse stored).
- Spans that arrive after their trace was decided follow the earlier decision
  (an LRU of recent decisions), so traces are kept or dropped whole.

## Deployment

One VM with Docker Compose. Caddy terminates TLS for every public hostname.

```mermaid
flowchart LR
  EXT[Apps and the demo shop] -->|OTLP over HTTPS| CD[Caddy]
  U[Browser] --> CD
  CD -->|app.| WEB[web]
  CD -->|api.| API[api]
  CD -->|ingest.| IN[ingest]
  CD -->|grafana., basic auth| GF[Grafana]
  IN --> RP[(Redpanda)]
  RP --> PR[processor x2]
  PR --> CH[(ClickHouse)]
  API --> CH
  API --> PG[(PostgreSQL)]
  IN --> R[(Redis)]
  PM[Prometheus] -->|scrape| IN & PR & API & CH & RP
  GF --> PM
```

Spanlens does not send its own telemetry into itself. It exposes Prometheus
metrics, and the Grafana dashboard in `deploy/observability` shows ingest vs
written rate, end-to-end freshness, consumer lag, sampler keep ratio and
memory, insert latency, ClickHouse parts and disk, and query latency.

Setup and operations: [deploy.md](deploy.md). Growth beyond one node:
[scaling.md](scaling.md).
