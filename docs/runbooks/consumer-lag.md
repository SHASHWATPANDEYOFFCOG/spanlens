# Consumer lag keeps growing

**Signal:** "Consumer lag" on the Grafana dashboard rises for more than a few
minutes, and "End-to-end freshness" grows with it. New traces show up late or
not at all.

Lag is the number of records in Redpanda that the processors have not fetched
yet. Some lag during bursts is normal; lag that only goes up means the
processors are slower than ingest.

## Check

```sh
dc() { docker compose -f deploy/compose/docker-compose.yml -f deploy/compose/docker-compose.prod.yml --env-file .env "$@"; }
dc exec redpanda rpk group describe spanlens-processor   # lag per partition, members
dc ps processor                                           # all replicas running?
dc logs --tail=200 processor | grep -iE 'error|retry|rebalance'
```

On the dashboard, look at "Insert retries and buffered rows":

- **fetch paused = 1**: the writer is full and the processor stopped fetching
  on purpose (backpressure). The bottleneck is ClickHouse; go to "ClickHouse is
  slow" below.
- **retries rising**: inserts are failing. The processor logs say why
  (connection refused, too many parts, memory limit).
- **neither, CPU near one core per processor**: the processors are CPU-bound
  (protobuf decoding and sampling).

## Fix

**ClickHouse is slow or failing.** Check `dc logs clickhouse` and the "too many
parts" and "disk" runbooks. Inserts that fail are retried with backoff and
offsets are only committed after success, so no data is lost while you fix
it; lag drains once inserts succeed again.

**Processors are CPU-bound.** Add replicas, up to the partition count of
`spans.v1` (12 by default; more replicas than partitions sit idle):

```sh
dc up -d --scale processor=3
```

Each replica holds its own sampler buffer, so check the VM has the memory
(`mem_limit` 768 MiB each).

**One partition lags, the others do not.** One trace ID (or a few) produces a
huge share of spans. `SAMPLER_MAX_SPANS_PER_TRACE` caps what is buffered per
trace. Traces that hit the cap and were kept show up as the largest traces in
ClickHouse:

```sh
ch() { dc exec -T clickhouse clickhouse-client --user spanlens --password "$(grep ^CLICKHOUSE_PASSWORD= .env | cut -d= -f2)" -d spanlens -q "$1"; }
ch "SELECT tenant_id, service_name, trace_id, count() AS spans FROM spans
    WHERE timestamp > now() - INTERVAL 1 HOUR GROUP BY tenant_id, service_name, trace_id
    ORDER BY spans DESC LIMIT 5"
```

Fix the instrumentation that produces them.

**A processor keeps restarting.** Look for out-of-memory kills
(`docker inspect` shows `OOMKilled`); see the sampler memory runbook.

## After

Lag should fall steadily. Freshness returns to roughly the decision wait
(`SAMPLER_DECISION_WAIT_MS`, 10 s by default) plus the flush interval.
