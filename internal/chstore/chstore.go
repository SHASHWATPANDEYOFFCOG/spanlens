// Package chstore is Spanlens' ClickHouse access layer: batched inserts for
// the processor and parameterised, resource-limited reads for the API.
//
// ClickHouse primer for inserts: every INSERT creates at least one new
// immutable "part" on disk, and background merges combine parts later. Many
// small inserts therefore mean many parts and eventually "too many parts"
// errors, which is why the processor batches tens of thousands of rows per
// insert instead of inserting per record.
package chstore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"spanlens/internal/otlp"
	"spanlens/internal/presample"
)

// Store wraps a native-protocol ClickHouse connection pool.
type Store struct {
	conn driver.Conn
}

// Open connects using a DSN such as
// clickhouse://user:pass@host:9000/spanlens?dial_timeout=5s and pings the
// server once so a bad DSN fails at start-up rather than on the first insert.
func Open(ctx context.Context, dsn string) (*Store, error) {
	opts, err := clickhouse.ParseDSN(dsn)
	if err != nil {
		// ParseDSN errors can echo the DSN, which holds the password.
		return nil, errors.New("chstore: CLICKHOUSE_DSN is not a valid clickhouse:// URL")
	}
	if opts.Compression == nil {
		opts.Compression = &clickhouse.Compression{Method: clickhouse.CompressionLZ4}
	}
	if opts.DialTimeout == 0 {
		opts.DialTimeout = 5 * time.Second
	}
	conn, err := clickhouse.Open(opts)
	if err != nil {
		return nil, fmt.Errorf("chstore: open: %w", err)
	}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := conn.Ping(pctx); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("chstore: ping: %w", err)
	}
	return &Store{conn: conn}, nil
}

// Ping reports whether ClickHouse answers; used by /readyz.
func (s *Store) Ping(ctx context.Context) error { return s.conn.Ping(ctx) }

// Close releases the pool.
func (s *Store) Close() error { return s.conn.Close() }

// Column lists are explicit so a later additive migration cannot shift
// values into the wrong columns. Nested columns are flattened by ClickHouse
// into parallel arrays named events.ts, events.name and events.attributes.
var (
	SpanColumns = []string{
		"tenant_id", "timestamp", "trace_id", "span_id", "parent_span_id",
		"service_name", "span_name", "span_kind", "duration_ns", "status_code",
		"status_message", "resource_attributes", "span_attributes",
		"`events.ts`", "`events.name`", "`events.attributes`",
		"sample_weight", "retention_days",
	}
	LogColumns = []string{
		"tenant_id", "timestamp", "trace_id", "span_id", "severity_text",
		"severity_number", "service_name", "body", "resource_attributes",
		"log_attributes", "retention_days",
	}
	EntryColumns = []string{"tenant_id", "timestamp", "service_name", "span_name", "duration_ns", "is_error"}
	EdgeColumns  = []string{"tenant_id", "timestamp", "parent_service", "child_service", "is_error", "duration_ns"}
)

func nonNil(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

// SpanValues returns one spans row in SpanColumns order.
func SpanValues(r *otlp.SpanRow) []any {
	ts := make([]time.Time, len(r.Events))
	names := make([]string, len(r.Events))
	attrs := make([]map[string]string, len(r.Events))
	for i, e := range r.Events {
		ts[i], names[i], attrs[i] = e.Time, e.Name, nonNil(e.Attributes)
	}
	return []any{
		r.TenantID, r.Timestamp, r.TraceID, r.SpanID, r.ParentSpanID,
		r.ServiceName, r.SpanName, r.SpanKind, r.DurationNs, r.StatusCode,
		r.StatusMessage, nonNil(r.ResourceAttributes), nonNil(r.SpanAttributes),
		ts, names, attrs,
		r.SampleWeight, r.RetentionDays,
	}
}

// LogValues returns one logs row in LogColumns order.
func LogValues(r *otlp.LogRow) []any {
	return []any{
		r.TenantID, r.Timestamp, r.TraceID, r.SpanID, r.SeverityText,
		r.SeverityNumber, r.ServiceName, r.Body, nonNil(r.ResourceAttributes),
		nonNil(r.LogAttributes), r.RetentionDays,
	}
}

// EntryValues returns one entry_spans row in EntryColumns order.
func EntryValues(r *presample.EntrySpan) []any {
	return []any{r.TenantID, r.Timestamp, r.ServiceName, r.SpanName, r.DurationNs, r.IsError}
}

// EdgeValues returns one edges_raw row in EdgeColumns order.
func EdgeValues(r *presample.Edge) []any {
	return []any{r.TenantID, r.Timestamp, r.ParentService, r.ChildService, r.IsError, r.DurationNs}
}

// InsertStatement builds the INSERT prefix the driver completes with a
// native-format data block.
func InsertStatement(table string, cols []string) string {
	return "INSERT INTO " + table + " (" + strings.Join(cols, ", ") + ")"
}

// insert sends n rows as one block. insert_deduplication_token makes a
// retried insert of the same batch a no-op on the server (the tables need
// non_replicated_deduplication_window > 0, set by migrations 00002 and
// 00003). deduplicate_blocks_in_dependent_materialized_views extends that
// check to the blocks the materialized views write, so a retry does not
// double count red_1m or service_edges_1m.
func (s *Store) insert(ctx context.Context, table string, cols []string, n int, row func(int) []any, token string) error {
	if n == 0 {
		return nil
	}
	ctx = clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{
		"insert_deduplication_token":                         token,
		"deduplicate_blocks_in_dependent_materialized_views": 1,
	}))
	b, err := s.conn.PrepareBatch(ctx, InsertStatement(table, cols))
	if err != nil {
		return fmt.Errorf("chstore: prepare %s: %w", table, err)
	}
	for i := 0; i < n; i++ {
		if err := b.Append(row(i)...); err != nil {
			_ = b.Abort()
			return fmt.Errorf("chstore: append %s: %w", table, err)
		}
	}
	if err := b.Send(); err != nil {
		return fmt.Errorf("chstore: send %s: %w", table, err)
	}
	return nil
}

// InsertSpans writes sampled spans.
func (s *Store) InsertSpans(ctx context.Context, rows []otlp.SpanRow, token string) error {
	return s.insert(ctx, "spans", SpanColumns, len(rows), func(i int) []any { return SpanValues(&rows[i]) }, token)
}

// InsertLogs writes logs.
func (s *Store) InsertLogs(ctx context.Context, rows []otlp.LogRow, token string) error {
	return s.insert(ctx, "logs", LogColumns, len(rows), func(i int) []any { return LogValues(&rows[i]) }, token)
}

// InsertEntrySpans writes pre-sampling entry spans for RED metrics.
func (s *Store) InsertEntrySpans(ctx context.Context, rows []presample.EntrySpan, token string) error {
	return s.insert(ctx, "entry_spans", EntryColumns, len(rows), func(i int) []any { return EntryValues(&rows[i]) }, token)
}

// InsertEdges writes pre-sampling cross-service edges for the service map.
func (s *Store) InsertEdges(ctx context.Context, rows []presample.Edge, token string) error {
	return s.insert(ctx, "edges_raw", EdgeColumns, len(rows), func(i int) []any { return EdgeValues(&rows[i]) }, token)
}
