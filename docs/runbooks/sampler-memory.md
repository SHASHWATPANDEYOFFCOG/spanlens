# Sampler memory pressure

**Signal:** on the "Sampler memory pressure" panel, "forced decisions/s" or
"spans dropped/s" is above zero, "traces buffered" sits near
`SAMPLER_MAX_TRACES`, or a processor is restarted with `OOMKilled`.

The tail sampler holds every span of a trace in memory until the decision
wait has passed. Two limits keep that bounded:

- `SAMPLER_MAX_TRACES` (200,000): when the buffer is full, the oldest trace
  is decided early (a forced decision) to make room.
- `SAMPLER_MAX_SPANS_PER_TRACE` (5,000): spans beyond this for one trace are
  dropped and the trace is decided early.

Forced decisions follow the normal rules on whatever spans have arrived, so a
trace can be judged before its error span arrives. A few are harmless; a
steady rate means the buffer is too small for the traffic.

## Check

```sh
dc() { docker compose -f deploy/compose/docker-compose.yml -f deploy/compose/docker-compose.prod.yml --env-file .env "$@"; }
curl -s http://localhost:8082/metrics | grep -E '^spanlens_sampler_'   # local stack; in production use Grafana
docker stats --no-stream $(dc ps -q processor)
```

Buffered traces times the average spans per trace times roughly 1 KiB per
span gives a rough memory estimate. Compare it with the container's
`mem_limit` (768 MiB).

## Fix

**Traffic grew.** Either add processor replicas (each one buffers only the
traces of its partitions) or raise `SAMPLER_MAX_TRACES` together with the
processor's `mem_limit`.

**Decision wait is longer than needed.** Buffered traces grow linearly with
`SAMPLER_DECISION_WAIT_MS` (Settings > Sampling, "Decision wait"). Most traces
finish within a few seconds; the wait only needs to cover your slowest
normal requests plus exporter batching.

**One huge trace.** Spans dropped per trace point to a runaway trace (a loop
creating spans, a batch job traced as one request). If it was kept, it is
among the largest recent traces:

```sh
ch() { dc exec -T clickhouse clickhouse-client --user spanlens --password "$(grep ^CLICKHOUSE_PASSWORD= .env | cut -d= -f2)" -d spanlens -q "$1"; }
ch "SELECT tenant_id, service_name, trace_id, count() AS spans FROM spans
    WHERE timestamp > now() - INTERVAL 1 HOUR GROUP BY tenant_id, service_name, trace_id
    ORDER BY spans DESC LIMIT 5"
```

Fix the instrumentation, or lower `SAMPLER_MAX_SPANS_PER_TRACE`.

**OOMKilled.** Lower `SAMPLER_MAX_TRACES` until the processor fits in its
memory limit, then scale out. Offsets are committed only after rows are
stored, so a killed processor replays its uncommitted records on restart.
