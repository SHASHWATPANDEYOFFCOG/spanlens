//go:build integration

package chstore

import (
	"context"
	"testing"
	"time"

	"spanlens/internal/otlp"
	"spanlens/internal/presample"
	"spanlens/internal/testutil"
)

func TestInsertRoundTripAndDedupToken(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, testutil.NewClickHouse(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	now := time.Now().UTC().Truncate(time.Microsecond)
	spans := []otlp.SpanRow{{
		TenantID: "t1", Timestamp: now, TraceID: "0af7651916cd43dd8448eb211c80319c",
		SpanID: "b7ad6b7169203331", ServiceName: "checkout", SpanName: "GET /cart",
		SpanKind: otlp.KindServer, DurationNs: 1500, StatusCode: otlp.StatusError,
		SpanAttributes: map[string]string{"http.route": "/cart"},
		Events:         []otlp.SpanEvent{{Time: now, Name: "exception", Attributes: map[string]string{"exception.type": "E"}}},
		SampleWeight:   1, RetentionDays: 7,
	}}
	tok := "spans:test-token"
	for i := 0; i < 2; i++ { // second insert simulates a retry after a lost ack
		if err := s.InsertSpans(ctx, spans, tok); err != nil {
			t.Fatal(err)
		}
	}
	// Every other table is retried too: the materialized views behind
	// red_1m, service_edges_1m and trace_index must not count a retry twice.
	for i := 0; i < 2; i++ {
		if err := s.InsertLogs(ctx, []otlp.LogRow{{TenantID: "t1", Timestamp: now, Body: "hi", RetentionDays: 7}}, "logs:x"); err != nil {
			t.Fatal(err)
		}
		if err := s.InsertEntrySpans(ctx, []presample.EntrySpan{{TenantID: "t1", Timestamp: now, ServiceName: "checkout", SpanName: "GET /cart", DurationNs: 1500, IsError: 1}}, "entry:x"); err != nil {
			t.Fatal(err)
		}
		if err := s.InsertEdges(ctx, []presample.Edge{{TenantID: "t1", Timestamp: now, ParentService: "frontend", ChildService: "checkout", DurationNs: 1500}}, "edges:x"); err != nil {
			t.Fatal(err)
		}
	}

	count := func(q string) uint64 {
		var n uint64
		if err := s.conn.QueryRow(context.Background(), q).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	if n := count("SELECT count() FROM spans"); n != 1 {
		t.Fatalf("retried insert was not deduplicated: %d span rows", n)
	}
	if n := count("SELECT count() FROM spans WHERE events.name[1] = 'exception' AND span_attributes['http.route'] = '/cart'"); n != 1 {
		t.Fatal("nested events or attributes did not round-trip")
	}
	if n := count("SELECT sum(calls) FROM red_1m"); n != 1 {
		t.Fatalf("red_1m calls %d", n)
	}
	if n := count("SELECT sum(calls) FROM service_edges_1m"); n != 1 {
		t.Fatalf("service_edges_1m calls %d", n)
	}
	if n := count("SELECT count() FROM trace_index"); n != 1 {
		t.Fatalf("trace_index rows %d", n)
	}
	if n := count("SELECT count() FROM logs"); n != 1 {
		t.Fatalf("logs %d", n)
	}
}
