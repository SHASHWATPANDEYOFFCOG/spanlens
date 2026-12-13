package otlp

import (
	"encoding/hex"

	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

// Batch is one Kafka record's worth of telemetry: every valid span (or log)
// of one trace from one resource and scope, as an OTLP TracesData (or
// LogsData) message. Key is the hex trace ID, so the partitioner sends a
// whole trace to one partition and therefore to one processor; it is empty
// for logs without a trace ID (spread round-robin).
type Batch struct {
	Key   string
	Value []byte
	Items int
}

// SplitResult reports what SplitTraces or SplitLogs accepted.
type SplitResult struct {
	Batches  []Batch
	Accepted int
	Rejected int
	// FirstError describes one rejected item for the OTLP partial-success message.
	FirstError string
}

// SplitTraces validates and redacts spans in place, drops invalid ones and
// groups the rest by (resource, scope, trace ID).
func SplitTraces(data []*tracepb.ResourceSpans, r *Redactor) (SplitResult, error) {
	var out SplitResult
	for _, rs := range data {
		redactResource(rs.GetResource(), r)
		for _, ss := range rs.GetScopeSpans() {
			groups := map[string][]*tracepb.Span{}
			var order []string
			for _, s := range ss.GetSpans() {
				if err := ValidateSpan(s); err != nil {
					out.Rejected++
					if out.FirstError == "" {
						out.FirstError = err.Error()
					}
					continue
				}
				redactSpan(s, r)
				key := hex.EncodeToString(s.GetTraceId())
				if _, ok := groups[key]; !ok {
					order = append(order, key)
				}
				groups[key] = append(groups[key], s)
				out.Accepted++
			}
			for _, key := range order {
				msg := &tracepb.TracesData{ResourceSpans: []*tracepb.ResourceSpans{{
					Resource:  rs.GetResource(),
					SchemaUrl: rs.GetSchemaUrl(),
					ScopeSpans: []*tracepb.ScopeSpans{{
						Scope: ss.GetScope(), SchemaUrl: ss.GetSchemaUrl(), Spans: groups[key],
					}},
				}}}
				b, err := proto.Marshal(msg)
				if err != nil {
					return SplitResult{}, err
				}
				out.Batches = append(out.Batches, Batch{Key: key, Value: b, Items: len(groups[key])})
			}
		}
	}
	return out, nil
}

// SplitLogs is SplitTraces for logs. Log bodies are masked here, so card
// numbers never reach Redpanda.
func SplitLogs(data []*logspb.ResourceLogs, r *Redactor) (SplitResult, error) {
	var out SplitResult
	for _, rl := range data {
		redactResource(rl.GetResource(), r)
		for _, sl := range rl.GetScopeLogs() {
			groups := map[string][]*logspb.LogRecord{}
			var order []string
			for _, l := range sl.GetLogRecords() {
				if err := ValidateLog(l); err != nil {
					out.Rejected++
					if out.FirstError == "" {
						out.FirstError = err.Error()
					}
					continue
				}
				l.Attributes = redactKVList(l.GetAttributes(), r)
				maskLogBody(l, r)
				key, _ := OptionalTraceIDHex(l.GetTraceId())
				if _, ok := groups[key]; !ok {
					order = append(order, key)
				}
				groups[key] = append(groups[key], l)
				out.Accepted++
			}
			for _, key := range order {
				msg := &logspb.LogsData{ResourceLogs: []*logspb.ResourceLogs{{
					Resource:  rl.GetResource(),
					SchemaUrl: rl.GetSchemaUrl(),
					ScopeLogs: []*logspb.ScopeLogs{{
						Scope: sl.GetScope(), SchemaUrl: sl.GetSchemaUrl(), LogRecords: groups[key],
					}},
				}}}
				b, err := proto.Marshal(msg)
				if err != nil {
					return SplitResult{}, err
				}
				out.Batches = append(out.Batches, Batch{Key: key, Value: b, Items: len(groups[key])})
			}
		}
	}
	return out, nil
}

// DecodeTraces parses a record produced by SplitTraces.
func DecodeTraces(b []byte) ([]*tracepb.ResourceSpans, error) {
	var msg tracepb.TracesData
	if err := proto.Unmarshal(b, &msg); err != nil {
		return nil, err
	}
	return msg.GetResourceSpans(), nil
}

// DecodeLogs parses a record produced by SplitLogs.
func DecodeLogs(b []byte) ([]*logspb.ResourceLogs, error) {
	var msg logspb.LogsData
	if err := proto.Unmarshal(b, &msg); err != nil {
		return nil, err
	}
	return msg.GetResourceLogs(), nil
}
