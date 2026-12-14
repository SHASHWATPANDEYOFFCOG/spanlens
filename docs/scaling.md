# Scaling

Spanlens currently runs on one VM with Docker Compose. This page covers what
to watch on that setup and the planned order of changes as traffic grows.

Nothing here has been load tested. The ingest benchmark workflow
(`.github/workflows/bench.yml`) exists but has not produced published
results. Until it has, the limits below are design expectations, not
measurements.

## What to watch

The Grafana dashboard ("Spanlens") shows all of these.

| Signal | Metric | Why it matters |
| --- | --- | --- |
| Consumer lag | `spanlens_processor_consumer_lag` | The processor cannot keep up. See [the consumer lag runbook](runbooks/consumer-lag.md). |
| Data freshness | `spanlens_writer_newest_row_timestamp_seconds` | How far behind ClickHouse is, as users see it. |
| Buffered traces | `spanlens_sampler_traces_buffered` | Processor memory. See [the sampler memory runbook](runbooks/sampler-memory.md). |
| Insert latency and retries | `spanlens_writer_insert_duration_seconds`, `spanlens_writer_retries_total` | ClickHouse is struggling with writes. |
| Ingest 503s | `spanlens_ingest_spans_total{result="unavailable"}` | Redpanda is unreachable or full. |
| Query latency | `spanlens_http_request_duration_seconds` | Searches are slowing down. |
| Disk | ClickHouse and Redpanda volumes | See [the ClickHouse disk runbook](runbooks/clickhouse-disk.md). |

## Order of changes

Each step is taken when the signal above it says so, not in advance.

1. **More processor replicas.** Partitions limit the parallelism, so
   `spans.v1` and `logs.v1` need at least as many partitions as replicas.
   Raising the partition count moves traces between partitions, so do it
   during a quiet period. Each replica holds its own sampler buffer.
2. **A bigger VM.** ClickHouse uses whatever memory and cores it gets.
   Moving to a larger machine is cheaper than running a cluster.
3. **ClickHouse on its own host.** Keeps query load and merges away from
   ingest and the processor.
4. **Several ingest replicas behind the load balancer.** Ingest is stateless.
   Quota tokens are leased from Redis in blocks, so more replicas add little
   Redis load.
5. **A Redpanda cluster of three nodes**, with replication factor 3 on the
   topics. Needed for durability before it is needed for throughput.
6. **Replicated ClickHouse** (ReplicatedMergeTree with ClickHouse Keeper),
   then sharding by tenant and trace ID. This changes table engines and needs
   a data migration; it is the largest step on this list.

## Rough stages

These are design assumptions, not tested capacity.

| Stage | Setup | Changes from the previous stage |
| --- | --- | --- |
| Small team, demo | One VM, Compose, one processor | None |
| Several teams | One larger VM, two to four processors, more partitions | Steps 1 and 2 |
| Many tenants | ClickHouse on its own host, several ingest replicas | Steps 3 and 4 |
| Large scale | Redpanda cluster, replicated and sharded ClickHouse, Kubernetes or similar | Steps 5 and 6 |

The control plane (PostgreSQL) holds only accounts, keys, settings and alert
rules. It is not expected to limit growth before the telemetry path does.
