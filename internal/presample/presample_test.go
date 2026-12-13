package presample

import (
	"testing"
	"time"

	"spanlens/internal/otlp"
)

func sp(id, parent, svc, kind, status string) otlp.SpanRow {
	return otlp.SpanRow{TenantID: "t", TraceID: "x", SpanID: id, ParentSpanID: parent, ServiceName: svc, SpanKind: kind, StatusCode: status, DurationNs: 7, Timestamp: time.Unix(1, 0)}
}

func TestEntriesAndEdges(t *testing.T) {
	spans := []otlp.SpanRow{
		sp("a", "", "web", otlp.KindClient, ""),        // root: entry
		sp("b", "a", "api", otlp.KindServer, "error"),  // server: entry, edge web->api
		sp("c", "b", "api", otlp.KindInternal, ""),     // same service: no edge
		sp("d", "c", "worker", otlp.KindConsumer, ""),  // consumer: entry, edge api->worker
		sp("e", "zz", "worker", otlp.KindInternal, ""), // parent missing: no edge
	}
	e := Entries(spans)
	if len(e) != 3 || e[1].IsError != 1 || e[0].ServiceName != "web" || e[2].ServiceName != "worker" {
		t.Fatalf("entries %+v", e)
	}
	edges := Edges(spans)
	if len(edges) != 2 || edges[0].ParentService != "web" || edges[0].ChildService != "api" || edges[0].IsError != 1 ||
		edges[1].ParentService != "api" || edges[1].ChildService != "worker" || edges[1].DurationNs != 7 {
		t.Fatalf("edges %+v", edges)
	}
	if Edges(spans[:1]) != nil {
		t.Fatal("single span produced edges")
	}
}
