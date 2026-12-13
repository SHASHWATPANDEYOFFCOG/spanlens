//go:build integration

package chstore

import (
	"errors"
	"testing"
	"time"

	"spanlens/internal/otlp"
	"spanlens/internal/presample"
	"spanlens/internal/testutil"
)

const (
	tA = "tenant-a"
	tB = "tenant-b"
)

func seed(t *testing.T) (*Store, *Reader, time.Time) {
	t.Helper()
	ctx := t.Context()
	s, err := Open(ctx, testutil.NewClickHouse(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	base := time.Now().UTC().Add(-30 * time.Minute).Truncate(time.Millisecond)

	mk := func(tenant, trace, id, parent, svc, name string, off, dur time.Duration, status string, attrs map[string]string) otlp.SpanRow {
		return otlp.SpanRow{TenantID: tenant, Timestamp: base.Add(off), TraceID: trace, SpanID: id, ParentSpanID: parent,
			ServiceName: svc, SpanName: name, SpanKind: otlp.KindServer, DurationNs: uint64(dur), StatusCode: status,
			SpanAttributes: attrs, SampleWeight: 1, RetentionDays: 7}
	}
	slow := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa1"
	fast := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa2"
	other := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb1"
	spans := []otlp.SpanRow{
		mk(tA, slow, "1000000000000001", "", "frontend", "POST /checkout", 0, 1900*time.Millisecond, otlp.StatusUnset, map[string]string{"http.route": "/checkout"}),
		mk(tA, slow, "1000000000000002", "1000000000000001", "checkout", "POST /pay", 100*time.Millisecond, 1700*time.Millisecond, otlp.StatusError, map[string]string{"app.user_id": "u7"}),
		mk(tA, fast, "2000000000000001", "", "frontend", "GET /products", time.Minute, 20*time.Millisecond, otlp.StatusUnset, nil),
		mk(tB, other, "3000000000000001", "", "frontend", "POST /checkout", 0, 5*time.Second, otlp.StatusError, nil),
	}
	if err := s.InsertSpans(ctx, spans, "spans:seed"); err != nil {
		t.Fatal(err)
	}
	logs := []otlp.LogRow{
		{TenantID: tA, Timestamp: base.Add(150 * time.Millisecond), TraceID: slow, ServiceName: "checkout", SeverityText: "ERROR", SeverityNumber: 17, Body: "Payment declined for order 42", RetentionDays: 7},
		{TenantID: tA, Timestamp: base.Add(time.Minute), ServiceName: "frontend", SeverityText: "INFO", SeverityNumber: 9, Body: "listing products", RetentionDays: 7},
		{TenantID: tB, Timestamp: base, ServiceName: "frontend", SeverityText: "ERROR", SeverityNumber: 17, Body: "payment declined elsewhere", RetentionDays: 7},
	}
	if err := s.InsertLogs(ctx, logs, "logs:seed"); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertEntrySpans(ctx, presample.Entries(spans), "entry:seed"); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertEdges(ctx, presample.Edges(spans[:2]), "edges:seed"); err != nil {
		t.Fatal(err)
	}
	return s, NewReader(s, Limits{}), base
}

func TestQueriesAgainstClickHouse(t *testing.T) {
	_, r, base := seed(t)
	ctx := t.Context()
	start, end := base.Add(-time.Hour), time.Now().UTC().Add(time.Minute)
	slow := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa1"

	t.Run("search filters and two-phase summary", func(t *testing.T) {
		res, more, err := r.SearchTraces(ctx, TraceQuery{TenantID: tA, Start: start, End: end, Limit: 10,
			Service: "checkout", Status: otlp.StatusError, MinDuration: time.Second, Attrs: []AttrFilter{{"app.user_id", "u7"}}})
		if err != nil || more || len(res) != 1 {
			t.Fatalf("%v %v %+v", err, more, res)
		}
		s := res[0]
		if s.TraceID != slow || s.RootService != "frontend" || s.RootOperation != "POST /checkout" || !s.Error || s.SpanCount != 2 {
			t.Fatalf("%+v", s)
		}
		if s.DurationMs < 1899 || s.DurationMs > 1901 || len(s.Services) != 2 {
			t.Fatalf("%+v", s)
		}
	})

	t.Run("pagination", func(t *testing.T) {
		page1, more, err := r.SearchTraces(ctx, TraceQuery{TenantID: tA, Start: start, End: end, Limit: 1})
		if err != nil || !more || len(page1) != 1 {
			t.Fatalf("%v %v %d", err, more, len(page1))
		}
		page2, more, err := r.SearchTraces(ctx, TraceQuery{TenantID: tA, Start: start, End: end, Limit: 1, AfterTime: page1[0].LastSeen, AfterTraceID: page1[0].TraceID})
		if err != nil || more || len(page2) != 1 || page2[0].TraceID == page1[0].TraceID {
			t.Fatalf("%v %v %+v", err, more, page2)
		}
	})

	t.Run("cross-tenant isolation", func(t *testing.T) {
		res, _, err := r.SearchTraces(ctx, TraceQuery{TenantID: tA, Start: start, End: end, Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range res {
			if s.TraceID == "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb1" {
				t.Fatal("tenant A sees tenant B's trace")
			}
		}
		if _, _, err := r.GetTrace(ctx, tA, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb1"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("tenant A read tenant B's trace by ID: %v", err)
		}
		logs, _, err := r.SearchLogs(ctx, LogQuery{TenantID: tA, Start: start, End: end, Tokens: []string{"elsewhere"}, Limit: 10})
		if err != nil || len(logs) != 0 {
			t.Fatalf("tenant A sees tenant B's logs: %v %v", err, logs)
		}
	})

	t.Run("trace by id", func(t *testing.T) {
		rows, truncated, err := r.GetTrace(ctx, tA, slow)
		if err != nil || truncated || len(rows) != 2 || rows[0].SpanID != "1000000000000001" {
			t.Fatalf("%v %v %+v", err, truncated, rows)
		}
		if rows[1].SpanAttributes["app.user_id"] != "u7" || rows[1].StatusCode != otlp.StatusError {
			t.Fatalf("%+v", rows[1])
		}
	})

	t.Run("log tokens, severity and histogram", func(t *testing.T) {
		q := LogQuery{TenantID: tA, Start: start, End: end, Tokens: []string{"payment", "declined"}, SeverityGTE: 17, Limit: 10}
		logs, _, err := r.SearchLogs(ctx, q)
		if err != nil || len(logs) != 1 || logs[0].TraceID != slow {
			t.Fatalf("%v %+v", err, logs)
		}
		h, err := r.LogHistogram(ctx, LogQuery{TenantID: tA, Start: start, End: end}, time.Minute)
		if err != nil || len(h) == 0 {
			t.Fatalf("%v %+v", err, h)
		}
	})

	t.Run("red and service map", func(t *testing.T) {
		svcs, err := r.Services(ctx, tA, start, end)
		if err != nil || len(svcs) != 2 {
			t.Fatalf("%v %+v", err, svcs)
		}
		pts, err := r.RED(ctx, tA, "checkout", "", start, end, time.Minute)
		if err != nil || len(pts) == 0 || pts[0].ErrorRate != 1 {
			t.Fatalf("%v %+v", err, pts)
		}
		nodes, edges, err := r.ServiceMap(ctx, tA, start, end)
		if err != nil || len(edges) != 1 || edges[0].ParentService != "frontend" || len(nodes) != 2 {
			t.Fatalf("%v %+v %+v", err, nodes, edges)
		}
		o, err := r.OnboardingStatus(ctx, tA, time.Now())
		if err != nil || !o.Received || len(o.Services) != 2 {
			t.Fatalf("%v %+v", err, o)
		}
	})

	t.Run("limits map to ErrQueryLimit", func(t *testing.T) {
		tiny := NewReader(r.s, Limits{MaxRowsToRead: 1})
		_, _, err := tiny.SearchTraces(ctx, TraceQuery{TenantID: tA, Start: start, End: end, Limit: 10})
		if !errors.Is(err, ErrQueryLimit) {
			t.Fatalf("want ErrQueryLimit, got %v", err)
		}
	})
}
