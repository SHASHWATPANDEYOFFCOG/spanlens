-- Makes retried inserts idempotent in the materialized-view targets too.
--
-- 00002 gave the source tables a deduplication window, but the first CI run
-- with ClickHouse 26.9 showed that a retried block skipped in `spans` was
-- still pushed through trace_index_mv: trace_index received a second row.
-- The writer now sets deduplicate_blocks_in_dependent_materialized_views = 1
-- on every insert, which makes ClickHouse check each view's block against
-- the view target's own deduplication window. These tables need one for that
-- check to remember anything, so red_1m and service_edges_1m are not double
-- counted after a retry and trace_index gets no duplicate rows.
--
-- MODIFY SETTING only changes table metadata: no data is rewritten.

-- +goose Up
ALTER TABLE trace_index MODIFY SETTING non_replicated_deduplication_window = 1000;
ALTER TABLE red_1m MODIFY SETTING non_replicated_deduplication_window = 1000;
ALTER TABLE service_edges_1m MODIFY SETTING non_replicated_deduplication_window = 1000;

-- +goose Down
ALTER TABLE service_edges_1m RESET SETTING non_replicated_deduplication_window;
ALTER TABLE red_1m RESET SETTING non_replicated_deduplication_window;
ALTER TABLE trace_index RESET SETTING non_replicated_deduplication_window;
