-- Makes retried inserts idempotent.
--
-- The processor tags every insert with insert_deduplication_token (a hash of
-- the batch's row identities). On replicated tables ClickHouse always
-- remembers recent block hashes; on plain MergeTree it remembers none unless
-- non_replicated_deduplication_window > 0. With a window of 1000, re-sending
-- one of the last 1000 inserted blocks (for example after a network timeout
-- where the first attempt actually succeeded) is silently skipped. A block
-- skipped this way is also not pushed to the materialized views, so
-- red_1m and service_edges_1m are not double counted.
--
-- MODIFY SETTING only changes table metadata: no data is rewritten.

-- +goose Up
ALTER TABLE spans MODIFY SETTING non_replicated_deduplication_window = 1000;
ALTER TABLE logs MODIFY SETTING non_replicated_deduplication_window = 1000;
ALTER TABLE entry_spans MODIFY SETTING non_replicated_deduplication_window = 1000;
ALTER TABLE edges_raw MODIFY SETTING non_replicated_deduplication_window = 1000;

-- +goose Down
ALTER TABLE edges_raw RESET SETTING non_replicated_deduplication_window;
ALTER TABLE entry_spans RESET SETTING non_replicated_deduplication_window;
ALTER TABLE logs RESET SETTING non_replicated_deduplication_window;
ALTER TABLE spans RESET SETTING non_replicated_deduplication_window;
