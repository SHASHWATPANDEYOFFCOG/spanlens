package otlp

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
)

// UnknownService is used when a resource has no service.name.
const UnknownService = "unknown_service"

// SpanRow is one row of the ClickHouse spans table.
type SpanRow struct {
	TenantID           string            `json:"tenant_id"`
	Timestamp          time.Time         `json:"timestamp"`
	TraceID            string            `json:"trace_id"`
	SpanID             string            `json:"span_id"`
	ParentSpanID       string            `json:"parent_span_id"`
	ServiceName        string            `json:"service_name"`
	SpanName           string            `json:"span_name"`
	SpanKind           string            `json:"span_kind"`
	DurationNs         uint64            `json:"duration_ns"`
	StatusCode         string            `json:"status_code"`
	StatusMessage      string            `json:"status_message"`
	ResourceAttributes map[string]string `json:"resource_attributes"`
	SpanAttributes     map[string]string `json:"span_attributes"`
	Events             []SpanEvent       `json:"events"`
	SampleWeight       float32           `json:"sample_weight"`
	RetentionDays      uint16            `json:"retention_days"`
}

// SpanEvent is one entry of the spans.events Nested column.
type SpanEvent struct {
	Time       time.Time         `json:"ts"`
	Name       string            `json:"name"`
	Attributes map[string]string `json:"attributes"`
}

// End returns the span's end time. Durations beyond ~292 years (which no
// valid span has) are clamped instead of wrapping negative.
func (s *SpanRow) End() time.Time {
	d := s.DurationNs
	if d > math.MaxInt64 {
		d = math.MaxInt64
	}
	return s.Timestamp.Add(time.Duration(d)) //nolint:gosec // G115: clamped above
}

// IsError reports whether the span has error status.
func (s *SpanRow) IsError() bool { return s.StatusCode == StatusError }

// IsEntry reports whether the span is where a request enters a service:
// server or consumer kind, or a root span.
func (s *SpanRow) IsEntry() bool {
	return s.SpanKind == KindServer || s.SpanKind == KindConsumer || s.ParentSpanID == ""
}

// LogRow is one row of the ClickHouse logs table.
type LogRow struct {
	TenantID           string            `json:"tenant_id"`
	Timestamp          time.Time         `json:"timestamp"`
	TraceID            string            `json:"trace_id"`
	SpanID             string            `json:"span_id"`
	SeverityText       string            `json:"severity_text"`
	SeverityNumber     uint8             `json:"severity_number"`
	ServiceName        string            `json:"service_name"`
	Body               string            `json:"body"`
	ResourceAttributes map[string]string `json:"resource_attributes"`
	LogAttributes      map[string]string `json:"log_attributes"`
	RetentionDays      uint16            `json:"retention_days"`
}

// Span kinds and status codes as stored.
const (
	KindUnspecified = "unspecified"
	KindInternal    = "internal"
	KindServer      = "server"
	KindClient      = "client"
	KindProducer    = "producer"
	KindConsumer    = "consumer"

	StatusUnset = "unset"
	StatusOK    = "ok"
	StatusError = "error"
)

func spanKind(k tracepb.Span_SpanKind) string {
	switch k {
	case tracepb.Span_SPAN_KIND_INTERNAL:
		return KindInternal
	case tracepb.Span_SPAN_KIND_SERVER:
		return KindServer
	case tracepb.Span_SPAN_KIND_CLIENT:
		return KindClient
	case tracepb.Span_SPAN_KIND_PRODUCER:
		return KindProducer
	case tracepb.Span_SPAN_KIND_CONSUMER:
		return KindConsumer
	default:
		return KindUnspecified
	}
}

func statusCode(c tracepb.Status_StatusCode) string {
	switch c {
	case tracepb.Status_STATUS_CODE_OK:
		return StatusOK
	case tracepb.Status_STATUS_CODE_ERROR:
		return StatusError
	default:
		return StatusUnset
	}
}

// ServiceName returns the resource's service.name, or UnknownService.
func ServiceName(res *resourcepb.Resource) string {
	for _, kv := range res.GetAttributes() {
		if kv.GetKey() == "service.name" {
			if s := AnyValueString(kv.GetValue()); s != "" {
				return s
			}
		}
	}
	return UnknownService
}

// Validation errors for a single span or log record.
var (
	ErrNoStartTime    = errors.New("start_time_unix_nano is required")
	ErrEndBeforeStart = errors.New("end_time_unix_nano is before start_time_unix_nano")
	ErrNoName         = errors.New("span name is required")
)

// ValidateSpan checks the fields Spanlens needs. It is used at ingest to
// reject bad spans with a partial-success count, and again in the processor.
func ValidateSpan(s *tracepb.Span) error {
	if _, err := TraceIDHex(s.GetTraceId()); err != nil {
		return err
	}
	if _, err := SpanIDHex(s.GetSpanId()); err != nil {
		return err
	}
	if _, err := OptionalSpanIDHex(s.GetParentSpanId()); err != nil {
		return fmt.Errorf("parent_span_id: %w", err)
	}
	if s.GetStartTimeUnixNano() == 0 {
		return ErrNoStartTime
	}
	if s.GetEndTimeUnixNano() < s.GetStartTimeUnixNano() {
		return ErrEndBeforeStart
	}
	if strings.TrimSpace(s.GetName()) == "" {
		return ErrNoName
	}
	return nil
}

// ValidateLog checks a log record's IDs.
func ValidateLog(l *logspb.LogRecord) error {
	if _, err := OptionalTraceIDHex(l.GetTraceId()); err != nil {
		return err
	}
	if _, err := OptionalSpanIDHex(l.GetSpanId()); err != nil {
		return err
	}
	return nil
}

// RowContext carries the per-tenant values copied into every row.
type RowContext struct {
	TenantID      string
	RetentionDays uint16
	Redactor      *Redactor
}

// SpanRows flattens every valid span in data into rows. Invalid spans are
// skipped and counted.
func SpanRows(data []*tracepb.ResourceSpans, rc RowContext) (rows []SpanRow, invalid int) {
	for _, rs := range data {
		res := FlattenAttributes(rs.GetResource().GetAttributes(), rc.Redactor)
		svc := ServiceName(rs.GetResource())
		for _, ss := range rs.GetScopeSpans() {
			for _, s := range ss.GetSpans() {
				row, err := spanRow(s, svc, res, rc)
				if err != nil {
					invalid++
					continue
				}
				addScope(row.SpanAttributes, ss.GetScope())
				rows = append(rows, row)
			}
		}
	}
	return rows, invalid
}

func spanRow(s *tracepb.Span, svc string, res map[string]string, rc RowContext) (SpanRow, error) {
	if err := ValidateSpan(s); err != nil {
		return SpanRow{}, err
	}
	traceID, _ := TraceIDHex(s.GetTraceId())
	spanID, _ := SpanIDHex(s.GetSpanId())
	parent, _ := OptionalSpanIDHex(s.GetParentSpanId())
	row := SpanRow{
		TenantID:           rc.TenantID,
		Timestamp:          unixNano(s.GetStartTimeUnixNano()),
		TraceID:            traceID,
		SpanID:             spanID,
		ParentSpanID:       parent,
		ServiceName:        svc,
		SpanName:           truncate(s.GetName()),
		SpanKind:           spanKind(s.GetKind()),
		DurationNs:         s.GetEndTimeUnixNano() - s.GetStartTimeUnixNano(),
		StatusCode:         statusCode(s.GetStatus().GetCode()),
		StatusMessage:      truncate(s.GetStatus().GetMessage()),
		ResourceAttributes: res,
		SpanAttributes:     FlattenAttributes(s.GetAttributes(), rc.Redactor),
		SampleWeight:       1,
		RetentionDays:      rc.RetentionDays,
	}
	for _, e := range s.GetEvents() {
		row.Events = append(row.Events, SpanEvent{
			Time:       unixNano(e.GetTimeUnixNano()),
			Name:       truncate(e.GetName()),
			Attributes: FlattenAttributes(e.GetAttributes(), rc.Redactor),
		})
	}
	return row, nil
}

// addScope records the instrumentation scope, which the spans table has no
// column for, as otel.scope.* attributes (as the OTel data model suggests).
func addScope(attrs map[string]string, scope *commonpb.InstrumentationScope) {
	if scope.GetName() != "" {
		attrs["otel.scope.name"] = scope.GetName()
	}
	if scope.GetVersion() != "" {
		attrs["otel.scope.version"] = scope.GetVersion()
	}
}

// LogRows flattens every valid log record into rows.
func LogRows(data []*logspb.ResourceLogs, rc RowContext) (rows []LogRow, invalid int) {
	for _, rl := range data {
		res := FlattenAttributes(rl.GetResource().GetAttributes(), rc.Redactor)
		svc := ServiceName(rl.GetResource())
		for _, sl := range rl.GetScopeLogs() {
			for _, l := range sl.GetLogRecords() {
				if err := ValidateLog(l); err != nil {
					invalid++
					continue
				}
				traceID, _ := OptionalTraceIDHex(l.GetTraceId())
				spanID, _ := OptionalSpanIDHex(l.GetSpanId())
				ts := l.GetTimeUnixNano()
				if ts == 0 {
					ts = l.GetObservedTimeUnixNano()
				}
				attrs := FlattenAttributes(l.GetAttributes(), rc.Redactor)
				addScope(attrs, sl.GetScope())
				sev := l.GetSeverityNumber()
				rows = append(rows, LogRow{
					TenantID:           rc.TenantID,
					Timestamp:          unixNano(ts),
					TraceID:            traceID,
					SpanID:             spanID,
					SeverityText:       severityText(l.GetSeverityText(), sev),
					SeverityNumber:     uint8(sev), //nolint:gosec // G115: OTLP severity numbers are 0-24
					ServiceName:        svc,
					Body:               truncate(rc.Redactor.MaskBody(AnyValueString(l.GetBody()))),
					ResourceAttributes: res,
					LogAttributes:      attrs,
					RetentionDays:      rc.RetentionDays,
				})
			}
		}
	}
	return rows, invalid
}

// severityText keeps the sender's text, or derives it from the number
// (OTel severity ranges: 1-4 TRACE, 5-8 DEBUG, 9-12 INFO, 13-16 WARN,
// 17-20 ERROR, 21-24 FATAL).
func severityText(text string, n logspb.SeverityNumber) string {
	if text != "" {
		return truncate(text)
	}
	switch {
	case n == 0:
		return ""
	case n <= 4:
		return "TRACE"
	case n <= 8:
		return "DEBUG"
	case n <= 12:
		return "INFO"
	case n <= 16:
		return "WARN"
	case n <= 20:
		return "ERROR"
	default:
		return "FATAL"
	}
}

func unixNano(ns uint64) time.Time {
	return time.Unix(0, int64(ns)).UTC() //nolint:gosec // G115: OTLP nanos fit int64 until year 2262
}
