# ClickHouse disk is filling up

**Signal:** "free disk" on the "ClickHouse parts and disk" panel trends toward
zero, or `df -h` on the VM shows the Docker volume above 80%. When the disk
fills, inserts fail and consumer lag grows.

## Check

```sh
dc() { docker compose -f deploy/compose/docker-compose.yml -f deploy/compose/docker-compose.prod.yml --env-file .env "$@"; }
ch() { dc exec -T clickhouse clickhouse-client --user spanlens --password "$(grep ^CLICKHOUSE_PASSWORD= .env | cut -d= -f2)" -d spanlens -q "$1"; }

ch "SELECT name, formatReadableSize(free_space) AS free, formatReadableSize(total_space) AS total FROM system.disks"

# Size by table
ch "SELECT table, formatReadableSize(sum(bytes_on_disk)) AS size, sum(rows) AS rows
    FROM system.parts WHERE active AND database = 'spanlens' GROUP BY table ORDER BY sum(bytes_on_disk) DESC"

# Which tenants use the most span storage over the last day
ch "SELECT tenant_id, count() AS spans FROM spans WHERE timestamp > now() - INTERVAL 1 DAY
    GROUP BY tenant_id ORDER BY spans DESC LIMIT 10"

# Oldest data still present (TTL should have removed anything past retention)
ch "SELECT min(timestamp) FROM spans"
```

## Fix

**One tenant sends far more than others.** Lower its quota (Settings > Quotas
as the workspace owner) or its retention (Settings > Retention). Retention
applies to data written after the change.

**Data older than retention is still there.** TTL deletes during merges, so
expired rows can linger for a while. To apply TTL now:

```sh
ch "ALTER TABLE spans MATERIALIZE TTL"
ch "ALTER TABLE logs MATERIALIZE TTL"
```

This rewrites parts and costs I/O; run it outside busy hours.

**Space is needed right away.** Whole days can be dropped instantly. This
deletes data for every tenant and cannot be undone:

```sh
ch "SELECT DISTINCT partition FROM system.parts WHERE table = 'spans' AND active ORDER BY partition"
ch "ALTER TABLE spans DROP PARTITION '2026-01-01'"
```

**The disk is simply too small for the traffic.** Grow the volume, or lower
the sampling base rate (Settings > Sampling): healthy traces are most of the
volume, and errors and slow traces are kept regardless.

Telemetry is not backed up (see deploy.md), so dropping old partitions loses
nothing that could be restored.
