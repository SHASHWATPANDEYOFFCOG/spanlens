// Package presample derives the rows that feed RED metrics and the service
// map. They are computed from every span before tail sampling, because
// sampling keeps all error traces: metrics computed from sampled spans would
// overstate error rates.
package presample

import (
	"time"

	"spanlens/internal/otlp"
)

// EntrySpan is one row of the entry_spans table.
type EntrySpan struct {
	TenantID    string
	Timestamp   time.Time
	ServiceName string
	SpanName    string
	DurationNs  uint64
	IsError     uint8
}

// Edge is one row of the edges_raw table: a call from one service to another.
type Edge struct {
	TenantID      string
	Timestamp     time.Time
	ParentService string
	ChildService  string
	IsError       uint8
	DurationNs    uint64
}

func b2u(b bool) uint8 {
	if b {
		return 1
	}
	return 0
}

// Entries returns one row per entry span (server or consumer kind, or a
// root span): where a request enters a service.
func Entries(spans []otlp.SpanRow) []EntrySpan {
	var out []EntrySpan
	for i := range spans {
		s := &spans[i]
		if !s.IsEntry() {
			continue
		}
		out = append(out, EntrySpan{
			TenantID: s.TenantID, Timestamp: s.Timestamp, ServiceName: s.ServiceName,
			SpanName: s.SpanName, DurationNs: s.DurationNs, IsError: b2u(s.IsError()),
		})
	}
	return out
}

// Edges returns one row for every span whose parent, found in the same
// trace, belongs to a different service. The child's duration and status
// describe the call. Spans whose parent is not in the slice produce nothing.
func Edges(trace []otlp.SpanRow) []Edge {
	if len(trace) < 2 {
		return nil
	}
	service := make(map[string]string, len(trace))
	for i := range trace {
		service[trace[i].SpanID] = trace[i].ServiceName
	}
	var out []Edge
	for i := range trace {
		s := &trace[i]
		if s.ParentSpanID == "" {
			continue
		}
		parent, ok := service[s.ParentSpanID]
		if !ok || parent == s.ServiceName {
			continue
		}
		out = append(out, Edge{
			TenantID: s.TenantID, Timestamp: s.Timestamp, ParentService: parent, ChildService: s.ServiceName,
			IsError: b2u(s.IsError()), DurationNs: s.DurationNs,
		})
	}
	return out
}
