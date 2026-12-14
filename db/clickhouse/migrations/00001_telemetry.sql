-- Telemetry schema: spans, logs, and the tables and views derived from them.
--
-- ClickHouse primer: a MergeTree table stores rows sorted by its ORDER BY key
-- in immutable "parts" that are merged in the background. The sort key is
-- also the primary index, so queries that filter on a prefix of it
-- (tenant_id, then service_name, ...) read only the matching ranges.
-- PARTITION BY splits data into per-day directories so whole days can be
-- skipped by time filters and dropped cheaply by TTL.
--
-- The `start` and `end` columns are quoted because END is a SQL keyword.
-- Deduplication settings for retried inserts are set by 00002 as a separate,
-- non-destructive migration (ALTER TABLE ... MODIFY SETTING).

-- +goose Up
CREATE TABLE IF NOT EXISTS spans (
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
    events Nested (
        ts         DateTime64(9),
        name       LowCardinality(String),
        attributes Map(LowCardinality(String), String)
    ),
    sample_weight       Float32 DEFAULT 1, -- 1 / keep probability
    retention_days      UInt16,
    INDEX idx_trace trace_id TYPE bloom_filter(0.001) GRANULARITY 1,
    INDEX idx_akeys mapKeys(span_attributes) TYPE bloom_filter(0.01) GRANULARITY 1,
    INDEX idx_avals mapValues(span_attributes) TYPE bloom_filter(0.01) GRANULARITY 1,
    INDEX idx_dur   duration_ns TYPE minmax GRANULARITY 1
) ENGINE = MergeTree
PARTITION BY toDate(timestamp)
ORDER BY (tenant_id, service_name, span_name, toUnixTimestamp(timestamp), trace_id)
TTL toDateTime(timestamp) + toIntervalDay(retention_days);

-- One row per trace: earliest start and latest end. Lets trace-by-ID read
-- only the partitions that hold the trace.
CREATE TABLE IF NOT EXISTS trace_index (
    tenant_id LowCardinality(String),
    trace_id  String,
    `start`   SimpleAggregateFunction(min, DateTime64(9)),
    `end`     SimpleAggregateFunction(max, DateTime64(9))
) ENGINE = AggregatingMergeTree
ORDER BY (tenant_id, trace_id)
TTL toDateTime(`end`) + INTERVAL 30 DAY;

-- A materialized view runs on every block inserted into `spans` and writes
-- its result into trace_index; AggregatingMergeTree folds rows with the same
-- key together during background merges.
CREATE MATERIALIZED VIEW IF NOT EXISTS trace_index_mv TO trace_index AS
SELECT
    tenant_id,
    trace_id,
    min(timestamp) AS `start`,
    max(timestamp + toIntervalNanosecond(duration_ns)) AS `end`
FROM spans
GROUP BY tenant_id, trace_id;

CREATE TABLE IF NOT EXISTS logs (
    tenant_id           LowCardinality(String),
    timestamp           DateTime64(9) CODEC(Delta, ZSTD(1)),
    trace_id            String CODEC(ZSTD(1)),
    span_id             String CODEC(ZSTD(1)),
    severity_text       LowCardinality(String),
    severity_number     UInt8,
    service_name        LowCardinality(String),
    body                String CODEC(ZSTD(1)),
    resource_attributes Map(LowCardinality(String), String) CODEC(ZSTD(1)),
    log_attributes      Map(LowCardinality(String), String) CODEC(ZSTD(1)),
    retention_days      UInt16,
    INDEX idx_trace trace_id TYPE bloom_filter(0.001) GRANULARITY 1,
    INDEX idx_body  lower(body) TYPE tokenbf_v1(32768, 3, 0) GRANULARITY 1
) ENGINE = MergeTree
PARTITION BY toDate(timestamp)
ORDER BY (tenant_id, service_name, toUnixTimestamp(timestamp))
TTL toDateTime(timestamp) + toIntervalDay(retention_days);

-- Written by the processor for EVERY entry span (server/consumer kind or
-- root), before sampling, so RED metrics count all traffic.
CREATE TABLE IF NOT EXISTS entry_spans (
    tenant_id    LowCardinality(String),
    timestamp    DateTime64(9),
    service_name LowCardinality(String),
    span_name    LowCardinality(String),
    duration_ns  UInt64,
    is_error     UInt8
) ENGINE = MergeTree
ORDER BY (tenant_id, service_name, timestamp)
TTL toDateTime(timestamp) + INTERVAL 2 DAY;

CREATE TABLE IF NOT EXISTS red_1m (
    tenant_id    LowCardinality(String),
    service_name LowCardinality(String),
    span_name    LowCardinality(String),
    minute       DateTime,
    calls        SimpleAggregateFunction(sum, UInt64),
    errors       SimpleAggregateFunction(sum, UInt64),
    dur          AggregateFunction(quantilesTDigest(0.5, 0.95, 0.99), UInt64)
) ENGINE = AggregatingMergeTree
PARTITION BY toDate(minute)
ORDER BY (tenant_id, service_name, span_name, minute)
TTL minute + INTERVAL 30 DAY;

CREATE MATERIALIZED VIEW IF NOT EXISTS red_1m_mv TO red_1m AS
SELECT
    tenant_id,
    service_name,
    span_name,
    toStartOfMinute(timestamp) AS minute,
    count() AS calls,
    sum(is_error) AS errors,
    quantilesTDigestState(0.5, 0.95, 0.99)(duration_ns) AS dur
FROM entry_spans
GROUP BY tenant_id, service_name, span_name, minute;

-- One row per cross-service parent/child span pair, before sampling.
CREATE TABLE IF NOT EXISTS edges_raw (
    tenant_id      LowCardinality(String),
    timestamp      DateTime64(9),
    parent_service LowCardinality(String),
    child_service  LowCardinality(String),
    is_error       UInt8,
    duration_ns    UInt64
) ENGINE = MergeTree
ORDER BY (tenant_id, parent_service, child_service, timestamp)
TTL toDateTime(timestamp) + INTERVAL 2 DAY;

CREATE TABLE IF NOT EXISTS service_edges_1m (
    tenant_id      LowCardinality(String),
    parent_service LowCardinality(String),
    child_service  LowCardinality(String),
    minute         DateTime,
    calls          SimpleAggregateFunction(sum, UInt64),
    errors         SimpleAggregateFunction(sum, UInt64),
    dur            AggregateFunction(quantileTDigest(0.95), UInt64)
) ENGINE = AggregatingMergeTree
PARTITION BY toDate(minute)
ORDER BY (tenant_id, parent_service, child_service, minute)
TTL minute + INTERVAL 30 DAY;

CREATE MATERIALIZED VIEW IF NOT EXISTS service_edges_1m_mv TO service_edges_1m AS
SELECT
    tenant_id,
    parent_service,
    child_service,
    toStartOfMinute(timestamp) AS minute,
    count() AS calls,
    sum(is_error) AS errors,
    quantileTDigestState(0.95)(duration_ns) AS dur
FROM edges_raw
GROUP BY tenant_id, parent_service, child_service, minute;

-- +goose Down
DROP VIEW IF EXISTS service_edges_1m_mv;
DROP TABLE IF EXISTS service_edges_1m;
DROP TABLE IF EXISTS edges_raw;
DROP VIEW IF EXISTS red_1m_mv;
DROP TABLE IF EXISTS red_1m;
DROP TABLE IF EXISTS entry_spans;
DROP TABLE IF EXISTS logs;
DROP VIEW IF EXISTS trace_index_mv;
DROP TABLE IF EXISTS trace_index;
DROP TABLE IF EXISTS spans;
