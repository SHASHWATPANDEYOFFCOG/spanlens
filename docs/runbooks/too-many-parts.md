# Too many parts

**Signal:** processor logs show inserts failing with `TOO_MANY_PARTS` (or
"Too many parts ... Merges are processing significantly slower than inserts"),
"max parts in a partition" on the dashboard climbs into the hundreds, and
insert retries rise.

Every insert creates a part; background merges combine them. ClickHouse
slows and then rejects inserts when one partition has too many unmerged parts.
The usual cause is inserts that are too small or too frequent.

## Check

```sh
dc() { docker compose -f deploy/compose/docker-compose.yml -f deploy/compose/docker-compose.prod.yml --env-file .env "$@"; }
ch() { dc exec -T clickhouse clickhouse-client --user spanlens --password "$(grep ^CLICKHOUSE_PASSWORD= .env | cut -d= -f2)" -d spanlens -q "$1"; }

# Active parts per partition, worst first
ch "SELECT table, partition, count() AS parts FROM system.parts
    WHERE active AND database = 'spanlens' GROUP BY table, partition ORDER BY parts DESC LIMIT 10"

# Merges running now
ch "SELECT table, round(progress, 2) AS progress, num_parts, formatReadableSize(total_size_bytes_compressed) AS size
    FROM system.merges"

# Insert sizes: how many rows each recent insert carried
ch "SELECT table, count() AS inserts, round(avg(rows)) AS avg_rows FROM system.part_log
    WHERE event_type = 'NewPart' AND event_time > now() - INTERVAL 10 MINUTE GROUP BY table"
```

`system.part_log` exists only if part logging is enabled; the dashboard's
"Insert latency" and `spanlens_writer_batch_rows` histogram show the same
thing from the writer's side.

## Fix

**Batches are small.** The writer flushes at `WRITER_BATCH_ROWS` (50,000) or
after `WRITER_FLUSH_MS` (1 s), whichever comes first. At low traffic the timer
wins, which is fine. Many processor replicas at moderate traffic each flush
small batches every second: raise `WRITER_FLUSH_MS` (for example to 5000) so
batches get bigger, at the cost of a few seconds of freshness.

**Merges cannot keep up because ClickHouse is short of CPU or I/O.** Check the
VM's load and disk latency. Heavy queries compete with merges; the query
limits (`QUERY_MAX_EXECUTION_SECONDS`, `QUERY_MAX_ROWS_TO_READ`) bound how much
one query can take.

**Recovering.** Inserts are retried with backoff and offsets are committed
only after success, so nothing is lost while parts are merged down. Lag
drains on its own once the part count falls. Do not run `OPTIMIZE ... FINAL`
on large tables during the incident; it adds load.
