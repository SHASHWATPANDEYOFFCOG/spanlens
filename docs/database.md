# Database

Two stores with different jobs: ClickHouse for telemetry (large, append-only,
expires by TTL) and PostgreSQL for the control plane (small, relational,
backed up). Migrations for both live in `db/` and run with goose as one-off
containers before the services start.

## ClickHouse

Every table starts its `ORDER BY` with `tenant_id`, so a tenant's queries read
only that tenant's ranges of the primary index. Telemetry tables are
partitioned by day, which lets time filters skip whole partitions and lets TTL
drop old data cheaply.

| Table | Engine | ORDER BY | Partition | TTL |
| --- | --- | --- | --- | --- |
| `spans` | MergeTree | tenant, service, span name, second, trace ID | day | `retention_days` per row |
| `logs` | MergeTree | tenant, service, second | day | `retention_days` per row |
| `trace_index` | AggregatingMergeTree | tenant, trace ID | none | 30 days |
| `entry_spans` | MergeTree | tenant, service, timestamp | none | 2 days |
| `red_1m` | AggregatingMergeTree | tenant, service, span name, minute | day | 30 days |
| `edges_raw` | MergeTree | tenant, parent, child, timestamp | none | 2 days |
| `service_edges_1m` | AggregatingMergeTree | tenant, parent, child, minute | day | 30 days |

### spans and logs

The sort key matches the two most common questions: "what is this service
doing" (tenant, service, operation, time) and "show me this trace". Trace-ID
lookups cannot use the sort key, so they go through `trace_index` first (see
below), and `spans` carries a bloom filter on `trace_id` to skip granules that
cannot contain the trace.

Other skip indexes on `spans`: bloom filters on attribute keys and values (for
`attr.<key>=<value>` search) and a min/max index on `duration_ns` (for duration
filters). `logs` has a bloom filter on `trace_id` and a token bloom filter on
`lower(body)` for word search.

Attributes are `Map(LowCardinality(String), String)`. Span events are a
`Nested` column. Timestamps are `DateTime64(9)` with Delta + ZSTD.

`retention_days` is copied into each row from the tenant's retention policy at
write time, and TTL reads it. Changing retention therefore affects data
written afterwards; rows already stored keep the retention they were written
with.

`sample_weight` is 1 / keep probability, so counts over sampled spans can be
scaled back up when needed.

### Derived tables

Materialized views run on every block inserted into their source table:

- `trace_index_mv`: `spans` to `trace_index`, the earliest start and latest
  end per trace. A trace lookup reads this first (a point lookup on the sort
  key), then reads `spans` with a time filter that prunes every partition
  outside the trace's range.
- `red_1m_mv`: `entry_spans` to `red_1m`, calls, errors and t-digest
  quantiles per service, operation and minute.
- `service_edges_1m_mv`: `edges_raw` to `service_edges_1m`, calls, errors and
  latency per caller/callee pair and minute.

`entry_spans` and `edges_raw` are written from every span before tail
sampling, so these aggregates describe all traffic, not just the kept traces.

### Trace search

Search runs as two queries. The first scans `spans` with the filters and
returns up to `limit` trace IDs, newest first. The second loads summaries
(root service and operation, start, duration, span count, whether any span
failed, services involved) for only those IDs. This keeps
the expensive grouping to a small set of traces.

### Idempotent inserts

The processor tags each insert with `insert_deduplication_token`, a hash of
the batch's row identities. Tables written by the processor, and the
materialized-view targets, have `non_replicated_deduplication_window = 1000`,
and inserts set `deduplicate_blocks_in_dependent_materialized_views = 1`. A
batch replayed after a crash between insert and offset commit is skipped,
including in the views. The integration test in
`internal/chstore/insert_integration_test.go` retries every insert and checks
each table.

### Checking pruning

To see which partitions and granules a query reads, run it with `EXPLAIN
indexes = 1` in `clickhouse-client`, for example:

```sql
EXPLAIN indexes = 1
SELECT count() FROM spans
WHERE tenant_id = '<tenant>' AND trace_id = '<trace id>'
  AND timestamp BETWEEN '<start>' AND '<end>';
```

The output lists, for each index (MinMax, Partition, PrimaryKey, Skip), how
many parts and granules were selected out of the total.

## PostgreSQL

| Table | Holds |
| --- | --- |
| `tenants`, `users`, `memberships` | Workspaces, accounts, and each user's role in each workspace |
| `refresh_tokens` | SHA-256 of each refresh token, with a family ID so reuse revokes the whole session |
| `api_keys` | SHA-256 of each key, its kind (ingest or query) and public prefix |
| `quotas`, `retention_policies`, `sampling_policies` | Per-tenant settings read by ingest and the processor |
| `alert_rules`, `alert_states` | Rules (webhook secret encrypted with AES-256-GCM) and each rule's current state |
| `alert_events`, `notification_deliveries` | State-change history and the durable webhook delivery queue |
| `audit_log` | Who changed keys and settings, and when |

IDs are `uuidv7()` (built into PostgreSQL 18), which keeps B-tree inserts
ordered. Queries are written in SQL under `db/postgres/queries` and compiled to
Go with sqlc.

Backups: nightly `pg_dump` (see [deploy.md](deploy.md)). ClickHouse data is
treated as disposable and expires by TTL; it is not backed up.
