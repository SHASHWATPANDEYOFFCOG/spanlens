package chstore

import (
	"context"
	"fmt"
	"time"
)

// AlertQuery is what the alert evaluator measures over one window.
type AlertQuery struct {
	TenantID   string
	Kind       string // error_rate, p95_latency, log_match_count
	Service    string // required except for log_match_count, where empty means all
	SpanName   string // optional, span kinds only
	LogTokens  []string
	Start, End time.Time
}

// AlertValue measures q. ok is false when the window had no traffic (no
// entry spans), so error rate and p95 are undefined; a log count is always
// defined.
//
// Error rate and p95 read red_1m, which counts every entry span before
// sampling. Computing them from sampled spans would overstate the error
// rate, because sampling keeps every error trace.
func (r *Reader) AlertValue(ctx context.Context, q AlertQuery) (value float64, ok bool, err error) {
	switch q.Kind {
	case "error_rate", "p95_latency":
		p := params{"tenant": q.TenantID, "service": q.Service, "start": ns(q.Start), "end": ns(q.End)}
		op := ""
		if q.SpanName != "" {
			p["op"] = q.SpanName
			op = " AND span_name = {op:String}"
		}
		sql := `SELECT toUInt64(sum(calls)), toUInt64(sum(errors)), ` + quantiles + `
		        FROM red_1m WHERE tenant_id = {tenant:String} AND service_name = {service:String}` + op + `
		          AND minute >= toStartOfMinute(` + tp("start") + `) AND minute <= ` + tp("end")
		var calls, errs uint64
		var qs []float64
		if err := r.s.conn.QueryRow(r.ctx(ctx, p), sql).Scan(&calls, &errs, &qs); err != nil {
			return 0, false, MapError(err)
		}
		if calls == 0 {
			return 0, false, nil
		}
		if q.Kind == "error_rate" {
			return float64(errs) / float64(calls), true, nil
		}
		if len(qs) != 3 {
			return 0, false, nil
		}
		return qs[1], true, nil

	case "log_match_count":
		p := params{}
		where := logWhere(LogQuery{TenantID: q.TenantID, Service: q.Service, Tokens: q.LogTokens, Start: q.Start, End: q.End}, p)
		var n uint64
		if err := r.s.conn.QueryRow(r.ctx(ctx, p), `SELECT count() FROM logs WHERE `+where).Scan(&n); err != nil {
			return 0, false, MapError(err)
		}
		return float64(n), true, nil
	}
	return 0, false, fmt.Errorf("unknown alert kind %q", q.Kind)
}

// AlertExamples returns up to 3 recent trace IDs that show the condition:
// error traces for error rate, traces slower than minMs for latency, and
// traces of matching log lines for log rules. Examples come from sampled
// data, which keeps every error trace and every slow one above the
// sampling threshold, so they exist whenever the condition is real.
func (r *Reader) AlertExamples(ctx context.Context, q AlertQuery, minMs float64) ([]string, error) {
	var sql string
	p := params{"tenant": q.TenantID, "start": ns(q.Start), "end": ns(q.End)}
	switch q.Kind {
	case "error_rate", "p95_latency":
		p["service"] = q.Service
		where := `tenant_id = {tenant:String} AND service_name = {service:String}
		          AND timestamp >= ` + tp("start") + ` AND timestamp <= ` + tp("end")
		if q.SpanName != "" {
			p["op"] = q.SpanName
			where += " AND span_name = {op:String}"
		}
		if q.Kind == "error_rate" {
			where += " AND status_code = 'error'"
		} else {
			p["min_ns"] = fmt.Sprint(uint64(minMs * 1e6))
			where += " AND duration_ns >= {min_ns:UInt64}"
		}
		sql = `SELECT trace_id FROM spans WHERE ` + where + ` GROUP BY trace_id ORDER BY max(timestamp) DESC LIMIT 3`
	case "log_match_count":
		where := logWhere(LogQuery{TenantID: q.TenantID, Service: q.Service, Tokens: q.LogTokens, Start: q.Start, End: q.End}, p)
		sql = `SELECT trace_id FROM logs WHERE ` + where + ` AND trace_id != '' GROUP BY trace_id ORDER BY max(timestamp) DESC LIMIT 3`
	default:
		return nil, fmt.Errorf("unknown alert kind %q", q.Kind)
	}
	rows, err := r.s.conn.Query(r.ctx(ctx, p), sql)
	if err != nil {
		return nil, MapError(err)
	}
	defer func() { _ = rows.Close() }()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, MapError(rows.Err())
}
