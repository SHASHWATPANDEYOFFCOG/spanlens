package chstore

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"syscall"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

	"spanlens/internal/otlp"
)

// ClickHouse primer for reads: values are never spliced into SQL. Queries
// name typed placeholders such as {tenant:String} and the values travel
// separately (server-side parameters), so user input cannot change the
// statement. Every read also carries resource limits; when one trips the
// server aborts the query with an exception code mapped to ErrQueryLimit.

// ErrQueryLimit means the query hit max_execution_time, max_rows_to_read,
// max_result_rows or the memory limit. The API turns it into 422.
var ErrQueryLimit = errors.New("query exceeded a resource limit")

// ErrNotFound means nothing matched (for example an unknown trace ID).
var ErrNotFound = errors.New("not found")

// ErrUnavailable means ClickHouse could not be reached.
var ErrUnavailable = errors.New("clickhouse unavailable")

// Limits are applied to every read query.
type Limits struct {
	MaxExecution  time.Duration
	MaxRowsToRead int
	MaxResultRows int
}

// Reader runs tenant-scoped queries with limits.
type Reader struct {
	s   *Store
	lim Limits
}

// NewReader wraps s for API reads.
func NewReader(s *Store, lim Limits) *Reader {
	if lim.MaxExecution <= 0 {
		lim.MaxExecution = 10 * time.Second
	}
	if lim.MaxRowsToRead <= 0 {
		lim.MaxRowsToRead = 500_000_000
	}
	if lim.MaxResultRows <= 0 {
		lim.MaxResultRows = 100_000
	}
	return &Reader{s: s, lim: lim}
}

// limitCodes are ClickHouse exception codes for tripped limits:
// TOO_MANY_ROWS 158, TIMEOUT_EXCEEDED 159, MEMORY_LIMIT_EXCEEDED 241,
// TOO_MANY_BYTES 307, TOO_MANY_ROWS_OR_BYTES 396.
var limitCodes = map[int32]bool{158: true, 159: true, 241: true, 307: true, 396: true}

// MapError converts a driver error into ErrQueryLimit or ErrUnavailable
// where it applies; other errors (bugs) pass through.
func MapError(err error) error {
	if err == nil {
		return nil
	}
	var ex *clickhouse.Exception
	if errors.As(err, &ex) {
		if limitCodes[ex.Code] {
			return fmt.Errorf("%w: %s", ErrQueryLimit, ex.Name)
		}
		return err
	}
	var netErr net.Error
	if errors.As(err, &netErr) || errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, driver.ErrBadConn) {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return err
}

type params map[string]string

func (r *Reader) ctx(ctx context.Context, p params) context.Context {
	cp := clickhouse.Parameters{}
	for k, v := range p {
		cp[k] = v
	}
	return clickhouse.Context(ctx,
		clickhouse.WithParameters(cp),
		clickhouse.WithSettings(clickhouse.Settings{
			"max_execution_time":   int(r.lim.MaxExecution.Seconds()),
			"max_rows_to_read":     r.lim.MaxRowsToRead,
			"max_result_rows":      r.lim.MaxResultRows,
			"result_overflow_mode": "throw",
			"read_overflow_mode":   "throw",
			"readonly":             2, // reads only, but settings may still be passed
		}),
	)
}

// Time parameters are sent as decimal nanoseconds and converted in SQL with
// fromUnixTimestamp64Nano, which avoids any time-zone interpretation.
func ns(t time.Time) string { return fmt.Sprint(t.UnixNano()) }

const tsParam = "fromUnixTimestamp64Nano(toInt64({%s:String}))"

func tp(name string) string { return fmt.Sprintf(tsParam, name) }

// ---------- traces ----------

// AttrFilter matches span_attributes[Key] = Value.
type AttrFilter struct{ Key, Value string }

// TraceQuery is a validated trace search.
type TraceQuery struct {
	TenantID     string
	Start, End   time.Time
	Service      string
	Operation    string
	MinDuration  time.Duration
	MaxDuration  time.Duration
	Status       string // "", error, ok, unset
	Attrs        []AttrFilter
	Limit        int
	AfterTime    time.Time // cursor: strictly older than (AfterTime, AfterID)
	AfterTraceID string
}

// TraceSummary is one search hit.
type TraceSummary struct {
	TraceID       string    `json:"trace_id"`
	RootService   string    `json:"root_service"`
	RootOperation string    `json:"root_operation"`
	Start         time.Time `json:"start"`
	DurationMs    float64   `json:"duration_ms"`
	SpanCount     uint64    `json:"span_count"`
	Error         bool      `json:"error"`
	Services      []string  `json:"services"`
	SampleWeight  float64   `json:"sample_weight"`
	// LastSeen orders results and builds the cursor.
	LastSeen time.Time `json:"-"`
}

// SearchTraces runs the two-phase search: candidate IDs by a range scan on
// the sort key, then summaries for just those IDs. It returns at most
// q.Limit summaries and whether more exist.
func (r *Reader) SearchTraces(ctx context.Context, q TraceQuery) ([]TraceSummary, bool, error) {
	p := params{"tenant": q.TenantID, "start": ns(q.Start), "end": ns(q.End), "limit": fmt.Sprint(q.Limit + 1)}
	var where []string
	add := func(cond string) { where = append(where, cond) }
	add("tenant_id = {tenant:String}")
	add("timestamp >= " + tp("start") + " AND timestamp <= " + tp("end"))
	if q.Service != "" {
		p["service"] = q.Service
		add("service_name = {service:String}")
	}
	if q.Operation != "" {
		p["operation"] = q.Operation
		add("span_name = {operation:String}")
	}
	if q.MinDuration > 0 {
		p["min_ns"] = fmt.Sprint(q.MinDuration.Nanoseconds())
		add("duration_ns >= {min_ns:UInt64}")
	}
	if q.MaxDuration > 0 {
		p["max_ns"] = fmt.Sprint(q.MaxDuration.Nanoseconds())
		add("duration_ns <= {max_ns:UInt64}")
	}
	if q.Status != "" {
		p["status"] = q.Status
		add("status_code = {status:String}")
	}
	for i, a := range q.Attrs {
		k, v := fmt.Sprintf("ak%d", i), fmt.Sprintf("av%d", i)
		p[k], p[v] = a.Key, a.Value
		add(fmt.Sprintf("span_attributes[{%s:String}] = {%s:String}", k, v))
	}
	having := ""
	if !q.AfterTime.IsZero() {
		p["cur_ts"], p["cur_id"] = ns(q.AfterTime), q.AfterTraceID
		having = "HAVING (last_seen, trace_id) < (" + tp("cur_ts") + ", {cur_id:String})"
	}
	idQuery := `SELECT trace_id, max(timestamp) AS last_seen FROM spans WHERE ` + strings.Join(where, " AND ") +
		` GROUP BY trace_id ` + having + ` ORDER BY last_seen DESC, trace_id DESC LIMIT {limit:UInt32}`

	cctx := r.ctx(ctx, p)
	rows, err := r.s.conn.Query(cctx, idQuery)
	if err != nil {
		return nil, false, MapError(err)
	}
	var ids []string
	last := map[string]time.Time{}
	for rows.Next() {
		var id string
		var ts time.Time
		if err := rows.Scan(&id, &ts); err != nil {
			_ = rows.Close()
			return nil, false, err
		}
		ids = append(ids, id)
		last[id] = ts
	}
	if err := rows.Err(); err != nil {
		return nil, false, MapError(err)
	}
	_ = rows.Close()
	more := len(ids) > q.Limit
	if more {
		ids = ids[:q.Limit]
	}
	if len(ids) == 0 {
		return []TraceSummary{}, false, nil
	}
	sums, err := r.summaries(ctx, q.TenantID, ids)
	if err != nil {
		return nil, false, err
	}
	out := make([]TraceSummary, 0, len(ids))
	for _, id := range ids { // keep the order of the ID query
		if s, ok := sums[id]; ok {
			s.LastSeen = last[id]
			out = append(out, s)
		}
	}
	return out, more, nil
}

// bounds reads the time range of traces from trace_index, which is ordered
// by (tenant_id, trace_id): a point lookup instead of a scan.
func (r *Reader) bounds(ctx context.Context, tenant string, ids []string) (lo, hi time.Time, found bool, err error) {
	q := `SELECT count(), min(start), max(end) FROM trace_index
	      WHERE tenant_id = {tenant:String} AND trace_id IN {ids:Array(String)}`
	p := params{"tenant": tenant, "ids": arrayParam(ids)}
	var n uint64
	if err := r.s.conn.QueryRow(r.ctx(ctx, p), q).Scan(&n, &lo, &hi); err != nil {
		return lo, hi, false, MapError(err)
	}
	return lo, hi, n > 0, nil
}

// arrayParam renders a string array as a ClickHouse literal for an
// Array(String) parameter; values are escaped, never interpreted as SQL.
func arrayParam(vals []string) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, v := range vals {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('\'')
		b.WriteString(strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v))
		b.WriteByte('\'')
	}
	b.WriteByte(']')
	return b.String()
}

func (r *Reader) summaries(ctx context.Context, tenant string, ids []string) (map[string]TraceSummary, error) {
	lo, hi, found, err := r.bounds(ctx, tenant, ids)
	if err != nil {
		return nil, err
	}
	if !found {
		return map[string]TraceSummary{}, nil
	}
	q := `SELECT trace_id,
	        min(timestamp) AS start,
	        max(timestamp + toIntervalNanosecond(duration_ns)) AS finish,
	        toUInt64(count()) AS spans,
	        toUInt8(max(status_code = 'error')) AS err,
	        arraySort(groupUniqArray(toString(service_name))) AS services,
	        toString(argMinIf(service_name, timestamp, parent_span_id = '')) AS root_service,
	        toString(argMinIf(span_name, timestamp, parent_span_id = '')) AS root_op,
	        toFloat64(max(sample_weight)) AS weight
	      FROM spans
	      WHERE tenant_id = {tenant:String} AND trace_id IN {ids:Array(String)}
	        AND timestamp >= ` + tp("lo") + ` AND timestamp <= ` + tp("hi") + `
	      GROUP BY trace_id`
	p := params{"tenant": tenant, "ids": arrayParam(ids), "lo": ns(lo), "hi": ns(hi)}
	rows, err := r.s.conn.Query(r.ctx(ctx, p), q)
	if err != nil {
		return nil, MapError(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]TraceSummary{}
	for rows.Next() {
		var s TraceSummary
		var finish time.Time
		var errFlag uint8
		if err := rows.Scan(&s.TraceID, &s.Start, &finish, &s.SpanCount, &errFlag, &s.Services, &s.RootService, &s.RootOperation, &s.SampleWeight); err != nil {
			return nil, err
		}
		s.Error = errFlag == 1
		s.DurationMs = float64(finish.Sub(s.Start)) / float64(time.Millisecond)
		out[s.TraceID] = s
	}
	return out, MapError(rows.Err())
}

// MaxTraceSpans caps one trace view.
const MaxTraceSpans = 10000

var spanSelect = `SELECT toString(tenant_id), timestamp, trace_id, span_id, parent_span_id,
	toString(service_name), toString(span_name), toString(span_kind), duration_ns,
	toString(status_code), status_message,
	CAST(resource_attributes, 'Map(String, String)'), CAST(span_attributes, 'Map(String, String)'),
	` + "`events.ts`, arrayMap(x -> toString(x), `events.name`), CAST(`events.attributes`, 'Array(Map(String, String))')," + `
	sample_weight, retention_days FROM spans`

// GetTrace returns every stored span of a trace (at most MaxTraceSpans, by
// start time) and whether it was truncated.
func (r *Reader) GetTrace(ctx context.Context, tenant, traceID string) ([]otlp.SpanRow, bool, error) {
	lo, hi, found, err := r.bounds(ctx, tenant, []string{traceID})
	if err != nil {
		return nil, false, err
	}
	if !found {
		return nil, false, ErrNotFound
	}
	q := spanSelect + ` WHERE tenant_id = {tenant:String} AND trace_id = {trace:String}
	      AND timestamp >= ` + tp("lo") + ` AND timestamp <= ` + tp("hi") + `
	      ORDER BY timestamp LIMIT {limit:UInt32}`
	p := params{"tenant": tenant, "trace": traceID, "lo": ns(lo), "hi": ns(hi), "limit": fmt.Sprint(MaxTraceSpans + 1)}
	rows, err := r.s.conn.Query(r.ctx(ctx, p), q)
	if err != nil {
		return nil, false, MapError(err)
	}
	defer func() { _ = rows.Close() }()
	var out []otlp.SpanRow
	for rows.Next() {
		var s otlp.SpanRow
		var ets []time.Time
		var enames []string
		var eattrs []map[string]string
		if err := rows.Scan(&s.TenantID, &s.Timestamp, &s.TraceID, &s.SpanID, &s.ParentSpanID,
			&s.ServiceName, &s.SpanName, &s.SpanKind, &s.DurationNs, &s.StatusCode, &s.StatusMessage,
			&s.ResourceAttributes, &s.SpanAttributes, &ets, &enames, &eattrs, &s.SampleWeight, &s.RetentionDays); err != nil {
			return nil, false, err
		}
		for i := range ets {
			e := otlp.SpanEvent{Time: ets[i]}
			if i < len(enames) {
				e.Name = enames[i]
			}
			if i < len(eattrs) {
				e.Attributes = eattrs[i]
			}
			s.Events = append(s.Events, e)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, false, MapError(err)
	}
	if len(out) == 0 {
		return nil, false, ErrNotFound
	}
	truncated := len(out) > MaxTraceSpans
	if truncated {
		out = out[:MaxTraceSpans]
	}
	return out, truncated, nil
}

// TraceBounds exposes a trace's time range (for its logs).
func (r *Reader) TraceBounds(ctx context.Context, tenant, traceID string) (time.Time, time.Time, bool, error) {
	return r.bounds(ctx, tenant, []string{traceID})
}

// ---------- logs ----------

// LogQuery is a validated log search.
type LogQuery struct {
	TenantID    string
	Start, End  time.Time
	Tokens      []string // lower-case, alphanumeric only
	Service     string
	SeverityGTE uint8
	TraceID     string
	Limit       int
	AfterTime   time.Time
	AfterHash   uint64
}

// LogRecord is one log line as the API returns it.
type LogRecord struct {
	Timestamp          time.Time         `json:"timestamp"`
	TraceID            string            `json:"trace_id,omitempty"`
	SpanID             string            `json:"span_id,omitempty"`
	SeverityText       string            `json:"severity_text"`
	SeverityNumber     uint8             `json:"severity_number"`
	ServiceName        string            `json:"service_name"`
	Body               string            `json:"body"`
	ResourceAttributes map[string]string `json:"resource_attributes"`
	Attributes         map[string]string `json:"attributes"`
	// Hash breaks timestamp ties for the cursor.
	Hash uint64 `json:"-"`
}

func logWhere(q LogQuery, p params) string {
	where := []string{"tenant_id = {tenant:String}", "timestamp >= " + tp("start") + " AND timestamp <= " + tp("end")}
	p["tenant"], p["start"], p["end"] = q.TenantID, ns(q.Start), ns(q.End)
	if q.Service != "" {
		p["service"] = q.Service
		where = append(where, "service_name = {service:String}")
	}
	if q.SeverityGTE > 0 {
		p["sev"] = fmt.Sprint(q.SeverityGTE)
		where = append(where, "severity_number >= {sev:UInt8}")
	}
	if q.TraceID != "" {
		p["trace"] = q.TraceID
		where = append(where, "trace_id = {trace:String}")
	}
	// hasToken on lower(body) can use the tokenbf_v1 skip index.
	for i, t := range q.Tokens {
		k := fmt.Sprintf("tok%d", i)
		p[k] = t
		where = append(where, fmt.Sprintf("hasToken(lower(body), {%s:String})", k))
	}
	return strings.Join(where, " AND ")
}

const logHash = "cityHash64(service_name, span_id, body)"

// SearchLogs returns logs newest first, at most q.Limit, and whether more exist.
func (r *Reader) SearchLogs(ctx context.Context, q LogQuery) ([]LogRecord, bool, error) {
	p := params{"limit": fmt.Sprint(q.Limit + 1)}
	where := logWhere(q, p)
	if !q.AfterTime.IsZero() {
		p["cur_ts"], p["cur_h"] = ns(q.AfterTime), fmt.Sprint(q.AfterHash)
		where += " AND (timestamp, " + logHash + ") < (" + tp("cur_ts") + ", {cur_h:UInt64})"
	}
	sql := `SELECT timestamp, trace_id, span_id, toString(severity_text), severity_number, toString(service_name), body,
	          CAST(resource_attributes, 'Map(String, String)'), CAST(log_attributes, 'Map(String, String)'), ` + logHash + ` AS h
	        FROM logs WHERE ` + where + ` ORDER BY timestamp DESC, h DESC LIMIT {limit:UInt32}`
	rows, err := r.s.conn.Query(r.ctx(ctx, p), sql)
	if err != nil {
		return nil, false, MapError(err)
	}
	defer func() { _ = rows.Close() }()
	out := []LogRecord{}
	for rows.Next() {
		var l LogRecord
		if err := rows.Scan(&l.Timestamp, &l.TraceID, &l.SpanID, &l.SeverityText, &l.SeverityNumber, &l.ServiceName,
			&l.Body, &l.ResourceAttributes, &l.Attributes, &l.Hash); err != nil {
			return nil, false, err
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, false, MapError(err)
	}
	more := len(out) > q.Limit
	if more {
		out = out[:q.Limit]
	}
	return out, more, nil
}

// HistogramBucket counts logs per severity in one step.
type HistogramBucket struct {
	Time   time.Time         `json:"time"`
	Counts map[string]uint64 `json:"counts"`
}

// LogHistogram counts matching logs per step and severity.
func (r *Reader) LogHistogram(ctx context.Context, q LogQuery, step time.Duration) ([]HistogramBucket, error) {
	p := params{"step": fmt.Sprint(int(step.Seconds()))}
	where := logWhere(q, p)
	sql := `SELECT toStartOfInterval(timestamp, toIntervalSecond({step:UInt32})) AS t, toString(severity_text), toUInt64(count())
	        FROM logs WHERE ` + where + ` GROUP BY t, severity_text ORDER BY t`
	rows, err := r.s.conn.Query(r.ctx(ctx, p), sql)
	if err != nil {
		return nil, MapError(err)
	}
	defer func() { _ = rows.Close() }()
	out := []HistogramBucket{}
	for rows.Next() {
		var t time.Time
		var sev string
		var n uint64
		if err := rows.Scan(&t, &sev, &n); err != nil {
			return nil, err
		}
		if len(out) == 0 || !out[len(out)-1].Time.Equal(t) {
			out = append(out, HistogramBucket{Time: t, Counts: map[string]uint64{}})
		}
		out[len(out)-1].Counts[sev] += n
	}
	return out, MapError(rows.Err())
}

// LogsSince returns logs stored after `after` (live tail), oldest first.
func (r *Reader) LogsSince(ctx context.Context, q LogQuery, after time.Time, limit int) ([]LogRecord, error) {
	q.Start, q.End = after, time.Now().Add(time.Minute)
	p := params{"limit": fmt.Sprint(limit)}
	where := logWhere(q, p) + " AND timestamp > " + tp("start")
	sql := `SELECT timestamp, trace_id, span_id, toString(severity_text), severity_number, toString(service_name), body,
	          CAST(resource_attributes, 'Map(String, String)'), CAST(log_attributes, 'Map(String, String)'), ` + logHash + `
	        FROM logs WHERE ` + where + ` ORDER BY timestamp LIMIT {limit:UInt32}`
	rows, err := r.s.conn.Query(r.ctx(ctx, p), sql)
	if err != nil {
		return nil, MapError(err)
	}
	defer func() { _ = rows.Close() }()
	out := []LogRecord{}
	for rows.Next() {
		var l LogRecord
		if err := rows.Scan(&l.Timestamp, &l.TraceID, &l.SpanID, &l.SeverityText, &l.SeverityNumber, &l.ServiceName,
			&l.Body, &l.ResourceAttributes, &l.Attributes, &l.Hash); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, MapError(rows.Err())
}

// ---------- RED metrics and the service map ----------

// ServiceSummary is RED over a range for one service (pre-sampling data).
type ServiceSummary struct {
	ServiceName string  `json:"service_name"`
	Calls       uint64  `json:"calls"`
	Errors      uint64  `json:"errors"`
	ErrorRate   float64 `json:"error_rate"`
	RatePerSec  float64 `json:"rate_per_sec"`
	P50Ms       float64 `json:"p50_ms"`
	P95Ms       float64 `json:"p95_ms"`
	P99Ms       float64 `json:"p99_ms"`
}

// quantiles converts t-digest results (nanoseconds) to milliseconds.
const quantiles = "arrayMap(x -> toFloat64(x) / 1e6, quantilesTDigestMerge(0.5, 0.95, 0.99)(dur))"

// Services summarises red_1m per service.
func (r *Reader) Services(ctx context.Context, tenant string, start, end time.Time) ([]ServiceSummary, error) {
	sql := `SELECT toString(service_name), toUInt64(sum(calls)), toUInt64(sum(errors)), ` + quantiles + `
	        FROM red_1m WHERE tenant_id = {tenant:String}
	          AND minute >= toStartOfMinute(` + tp("start") + `) AND minute <= ` + tp("end") + `
	        GROUP BY service_name ORDER BY service_name`
	return r.redSummaries(ctx, sql, params{"tenant": tenant, "start": ns(start), "end": ns(end)}, end.Sub(start))
}

// Operations summarises red_1m per entry span name of one service.
func (r *Reader) Operations(ctx context.Context, tenant, service string, start, end time.Time) ([]ServiceSummary, error) {
	sql := `SELECT toString(span_name), toUInt64(sum(calls)), toUInt64(sum(errors)), ` + quantiles + `
	        FROM red_1m WHERE tenant_id = {tenant:String} AND service_name = {service:String}
	          AND minute >= toStartOfMinute(` + tp("start") + `) AND minute <= ` + tp("end") + `
	        GROUP BY span_name ORDER BY sum(calls) DESC LIMIT 500`
	return r.redSummaries(ctx, sql, params{"tenant": tenant, "service": service, "start": ns(start), "end": ns(end)}, end.Sub(start))
}

func (r *Reader) redSummaries(ctx context.Context, sql string, p params, span time.Duration) ([]ServiceSummary, error) {
	rows, err := r.s.conn.Query(r.ctx(ctx, p), sql)
	if err != nil {
		return nil, MapError(err)
	}
	defer func() { _ = rows.Close() }()
	out := []ServiceSummary{}
	for rows.Next() {
		var s ServiceSummary
		var q []float64
		if err := rows.Scan(&s.ServiceName, &s.Calls, &s.Errors, &q); err != nil {
			return nil, err
		}
		fill(&s, q, span)
		out = append(out, s)
	}
	return out, MapError(rows.Err())
}

func fill(s *ServiceSummary, q []float64, span time.Duration) {
	if s.Calls > 0 {
		s.ErrorRate = float64(s.Errors) / float64(s.Calls)
	}
	if span > 0 {
		s.RatePerSec = float64(s.Calls) / span.Seconds()
	}
	if len(q) == 3 {
		s.P50Ms, s.P95Ms, s.P99Ms = q[0], q[1], q[2]
	}
}

// REDPoint is one step of a RED series.
type REDPoint struct {
	Time       time.Time `json:"time"`
	RatePerSec float64   `json:"rate_per_sec"`
	ErrorRate  float64   `json:"error_rate"`
	P50Ms      float64   `json:"p50_ms"`
	P95Ms      float64   `json:"p95_ms"`
	P99Ms      float64   `json:"p99_ms"`
	Calls      uint64    `json:"calls"`
}

// RED returns a series for a service, optionally one operation. step must
// be a whole number of minutes (red_1m's resolution).
func (r *Reader) RED(ctx context.Context, tenant, service, operation string, start, end time.Time, step time.Duration) ([]REDPoint, error) {
	p := params{"tenant": tenant, "service": service, "start": ns(start), "end": ns(end), "step": fmt.Sprint(int(step.Seconds()))}
	op := ""
	if operation != "" {
		p["op"] = operation
		op = " AND span_name = {op:String}"
	}
	sql := `SELECT toStartOfInterval(minute, toIntervalSecond({step:UInt32})) AS t,
	          toUInt64(sum(calls)), toUInt64(sum(errors)), ` + quantiles + `
	        FROM red_1m WHERE tenant_id = {tenant:String} AND service_name = {service:String}` + op + `
	          AND minute >= toStartOfMinute(` + tp("start") + `) AND minute <= ` + tp("end") + `
	        GROUP BY t ORDER BY t`
	rows, err := r.s.conn.Query(r.ctx(ctx, p), sql)
	if err != nil {
		return nil, MapError(err)
	}
	defer func() { _ = rows.Close() }()
	out := []REDPoint{}
	for rows.Next() {
		var pt REDPoint
		var errs uint64
		var q []float64
		if err := rows.Scan(&pt.Time, &pt.Calls, &errs, &q); err != nil {
			return nil, err
		}
		s := ServiceSummary{Calls: pt.Calls, Errors: errs}
		fill(&s, q, step)
		pt.RatePerSec, pt.ErrorRate, pt.P50Ms, pt.P95Ms, pt.P99Ms = s.RatePerSec, s.ErrorRate, s.P50Ms, s.P95Ms, s.P99Ms
		out = append(out, pt)
	}
	return out, MapError(rows.Err())
}

// Edge is one caller-callee pair on the service map.
type Edge struct {
	ParentService string  `json:"parent_service"`
	ChildService  string  `json:"child_service"`
	Calls         uint64  `json:"calls"`
	Errors        uint64  `json:"errors"`
	ErrorRate     float64 `json:"error_rate"`
	P95Ms         float64 `json:"p95_ms"`
}

// Node is one service on the map.
type Node struct {
	ServiceName string  `json:"service_name"`
	Calls       uint64  `json:"calls"`
	ErrorRate   float64 `json:"error_rate"`
	P95Ms       float64 `json:"p95_ms"`
}

// ServiceMap merges service_edges_1m over the range; nodes come from
// red_1m plus any service that only appears on an edge.
func (r *Reader) ServiceMap(ctx context.Context, tenant string, start, end time.Time) ([]Node, []Edge, error) {
	sql := `SELECT toString(parent_service), toString(child_service), toUInt64(sum(calls)), toUInt64(sum(errors)),
	          toFloat64(quantileTDigestMerge(0.95)(dur)) / 1e6
	        FROM service_edges_1m WHERE tenant_id = {tenant:String}
	          AND minute >= toStartOfMinute(` + tp("start") + `) AND minute <= ` + tp("end") + `
	        GROUP BY parent_service, child_service ORDER BY parent_service, child_service LIMIT 5000`
	rows, err := r.s.conn.Query(r.ctx(ctx, params{"tenant": tenant, "start": ns(start), "end": ns(end)}), sql)
	if err != nil {
		return nil, nil, MapError(err)
	}
	edges := []Edge{}
	for rows.Next() {
		var e Edge
		if err := rows.Scan(&e.ParentService, &e.ChildService, &e.Calls, &e.Errors, &e.P95Ms); err != nil {
			_ = rows.Close()
			return nil, nil, err
		}
		if e.Calls > 0 {
			e.ErrorRate = float64(e.Errors) / float64(e.Calls)
		}
		edges = append(edges, e)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, nil, MapError(err)
	}
	_ = rows.Close()

	svcs, err := r.Services(ctx, tenant, start, end)
	if err != nil {
		return nil, nil, err
	}
	nodes := []Node{}
	seen := map[string]bool{}
	for _, s := range svcs {
		seen[s.ServiceName] = true
		nodes = append(nodes, Node{ServiceName: s.ServiceName, Calls: s.Calls, ErrorRate: s.ErrorRate, P95Ms: s.P95Ms})
	}
	for _, e := range edges {
		for _, name := range []string{e.ParentService, e.ChildService} {
			if !seen[name] {
				seen[name] = true
				nodes = append(nodes, Node{ServiceName: name})
			}
		}
	}
	return nodes, edges, nil
}

// ---------- onboarding ----------

// Onboarding says whether a tenant's telemetry has arrived.
type Onboarding struct {
	Received      bool       `json:"received"`
	LastSpanAt    *time.Time `json:"last_span_at,omitempty"`
	SpansLastHour uint64     `json:"spans_last_hour"`
	Services      []string   `json:"services"`
}

// OnboardingStatus checks the last 24 hours. entry_spans is consulted too,
// because it holds every entry span even when sampling dropped the trace.
func (r *Reader) OnboardingStatus(ctx context.Context, tenant string, now time.Time) (Onboarding, error) {
	p := params{"tenant": tenant, "day": ns(now.Add(-24 * time.Hour)), "hour": ns(now.Add(-time.Hour))}
	sql := `SELECT toUInt64(sum(n)), max(last), toUInt64(sum(h)), arraySort(arrayDistinct(arrayFlatten(groupArray(svcs)))) FROM (
	          SELECT count() AS n, max(timestamp) AS last, countIf(timestamp >= ` + tp("hour") + `) AS h,
	                 groupUniqArray(20)(toString(service_name)) AS svcs
	          FROM spans WHERE tenant_id = {tenant:String} AND timestamp >= ` + tp("day") + `
	          UNION ALL
	          SELECT count(), max(timestamp), 0, groupUniqArray(20)(toString(service_name))
	          FROM entry_spans WHERE tenant_id = {tenant:String} AND timestamp >= ` + tp("day") + `
	          UNION ALL
	          SELECT count(), max(timestamp), 0, groupUniqArray(20)(toString(service_name))
	          FROM logs WHERE tenant_id = {tenant:String} AND timestamp >= ` + tp("day") + `)`
	var o Onboarding
	var n uint64
	var last time.Time
	if err := r.s.conn.QueryRow(r.ctx(ctx, p), sql).Scan(&n, &last, &o.SpansLastHour, &o.Services); err != nil {
		return o, MapError(err)
	}
	o.Received = n > 0
	if o.Received {
		o.LastSpanAt = &last
	}
	if o.Services == nil {
		o.Services = []string{}
	}
	return o, nil
}
