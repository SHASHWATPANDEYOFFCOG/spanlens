// Package query serves the read side of the API: trace search and trace
// view, logs (including live tail), RED metrics, the service map and the
// onboarding status. Handlers validate parameters, scope every query to the
// caller's tenant and translate storage errors into RFC 9457 problems.
package query

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"spanlens/internal/auth"
	"spanlens/internal/chstore"
	"spanlens/internal/httpx"
	"spanlens/internal/otlp"
	"spanlens/internal/tenancy"
	"spanlens/internal/traces"
)

// Store is the subset of chstore.Reader the handlers use.
type Store interface {
	SearchTraces(ctx context.Context, q chstore.TraceQuery) ([]chstore.TraceSummary, bool, error)
	GetTrace(ctx context.Context, tenant, traceID string) ([]otlp.SpanRow, bool, error)
	TraceBounds(ctx context.Context, tenant, traceID string) (time.Time, time.Time, bool, error)
	SearchLogs(ctx context.Context, q chstore.LogQuery) ([]chstore.LogRecord, bool, error)
	LogHistogram(ctx context.Context, q chstore.LogQuery, step time.Duration) ([]chstore.HistogramBucket, error)
	LogsSince(ctx context.Context, q chstore.LogQuery, after time.Time, limit int) ([]chstore.LogRecord, error)
	Services(ctx context.Context, tenant string, start, end time.Time) ([]chstore.ServiceSummary, error)
	Operations(ctx context.Context, tenant, service string, start, end time.Time) ([]chstore.ServiceSummary, error)
	RED(ctx context.Context, tenant, service, operation string, start, end time.Time, step time.Duration) ([]chstore.REDPoint, error)
	ServiceMap(ctx context.Context, tenant string, start, end time.Time) ([]chstore.Node, []chstore.Edge, error)
	OnboardingStatus(ctx context.Context, tenant string, now time.Time) (chstore.Onboarding, error)
}

// Config bounds what callers may ask for.
type Config struct {
	DefaultRange time.Duration // used when start and end are both missing (24 h)
	MaxRange     time.Duration // longest allowed range (7 days)
	Tail         TailConfig
}

// Handlers serves /api/v1 read endpoints.
type Handlers struct {
	store Store
	cfg   Config
	authn *tenancy.Authenticator
	log   *slog.Logger
	now   func() time.Time
	tails *tailLimiter
}

// New returns the handlers.
func New(store Store, cfg Config, authn *tenancy.Authenticator, log *slog.Logger) *Handlers {
	if cfg.DefaultRange <= 0 {
		cfg.DefaultRange = 24 * time.Hour
	}
	if cfg.MaxRange <= 0 {
		cfg.MaxRange = 7 * 24 * time.Hour
	}
	cfg.Tail = cfg.Tail.withDefaults()
	return &Handlers{store: store, cfg: cfg, authn: authn, log: log, now: time.Now, tails: newTailLimiter()}
}

// Register adds the routes. Everything here needs at least the viewer role;
// query API keys are accepted.
func (h *Handlers) Register(mux *http.ServeMux) {
	route := func(pattern string, fn httpx.HandlerFunc) {
		mux.Handle(pattern, httpx.Chain(httpx.Handle(h.log, fn), h.authn.Require(auth.RoleViewer)))
	}
	route("GET /api/v1/onboarding/status", h.onboarding)
	route("GET /api/v1/services", h.services)
	route("GET /api/v1/services/{service}/operations", h.operations)
	route("GET /api/v1/traces", h.searchTraces)
	route("GET /api/v1/traces/{trace_id}", h.getTrace)
	route("GET /api/v1/traces/{trace_id}/logs", h.traceLogs)
	route("GET /api/v1/logs", h.searchLogs)
	route("GET /api/v1/logs/histogram", h.logHistogram)
	route("GET /api/v1/logs/tail", h.tail)
	route("GET /api/v1/metrics/red", h.red)
	route("GET /api/v1/service-map", h.serviceMap)
}

func tenantOf(r *http.Request) string {
	p, _ := tenancy.From(r.Context())
	return p.TenantID.String()
}

// storageErr maps storage errors to problems.
func storageErr(err error) error {
	switch {
	case errors.Is(err, chstore.ErrQueryLimit), errors.Is(err, context.DeadlineExceeded):
		return httpx.QueryLimit("The query hit a resource limit. Narrow the time range or add filters (service, operation, duration).")
	case errors.Is(err, chstore.ErrUnavailable):
		return httpx.Unavailable("Telemetry storage is unreachable. Try again shortly.")
	case errors.Is(err, chstore.ErrNotFound):
		return httpx.NotFound("No trace with this ID in your tenant within its retention period.")
	}
	return err
}

// ---------- parameter parsing ----------

type params struct {
	q    map[string][]string
	errs []httpx.FieldError
}

func newParams(r *http.Request) *params { return &params{q: r.URL.Query()} }

func (p *params) fail(field, msg string) {
	p.errs = append(p.errs, httpx.FieldError{Field: field, Message: msg})
}

func (p *params) str(name string, max int) string {
	v := strings.TrimSpace(firstOf(p.q[name]))
	if len(v) > max {
		p.fail(name, fmt.Sprintf("must be at most %d characters", max))
		return ""
	}
	return v
}

func firstOf(v []string) string {
	if len(v) == 0 {
		return ""
	}
	return v[0]
}

func (p *params) num(name string, def, lo, hi float64) float64 {
	raw := firstOf(p.q[name])
	if raw == "" {
		return def
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || f < lo || f > hi {
		p.fail(name, fmt.Sprintf("must be a number between %g and %g", lo, hi))
		return def
	}
	return f
}

func (p *params) timeRange(now time.Time, def, maxRange time.Duration) (time.Time, time.Time) {
	parse := func(name string) (time.Time, bool) {
		raw := firstOf(p.q[name])
		if raw == "" {
			return time.Time{}, false
		}
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			p.fail(name, "must be an RFC 3339 timestamp, for example 2026-12-13T10:00:00Z")
			return time.Time{}, false
		}
		return t, true
	}
	start, hasStart := parse("start")
	end, hasEnd := parse("end")
	switch {
	case !hasEnd:
		end = now
		if hasStart && start.After(end) {
			end = start.Add(def)
		}
	}
	if !hasStart {
		start = end.Add(-def)
	}
	if !end.After(start) {
		p.fail("end", "must be after start")
	}
	if end.Sub(start) > maxRange {
		p.fail("start", fmt.Sprintf("the time range may span at most %s", humanDuration(maxRange)))
	}
	return start.UTC(), end.UTC()
}

func humanDuration(d time.Duration) string {
	if d%(24*time.Hour) == 0 {
		return fmt.Sprintf("%d days", int(d/(24*time.Hour)))
	}
	return fmt.Sprintf("%d hours", int(d/time.Hour))
}

func (p *params) done() error {
	if len(p.errs) > 0 {
		return httpx.BadParams(p.errs...)
	}
	return nil
}

var (
	traceIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)
	attrKeyRe = regexp.MustCompile(`^[A-Za-z0-9_.\-]{1,128}$`)
)

// MaxAttrFilters bounds attribute filters per search.
const MaxAttrFilters = 5

func (p *params) attrs() []chstore.AttrFilter {
	var out []chstore.AttrFilter
	for k, vs := range p.q {
		key, ok := strings.CutPrefix(k, "attr.")
		if !ok {
			continue
		}
		if !attrKeyRe.MatchString(key) {
			p.fail(k, "attribute keys may only contain letters, digits, '_', '.', '-' (at most 128)")
			continue
		}
		v := firstOf(vs)
		if len(v) > 1024 {
			p.fail(k, "attribute values may be at most 1024 characters")
			continue
		}
		out = append(out, chstore.AttrFilter{Key: key, Value: v})
	}
	if len(out) > MaxAttrFilters {
		p.fail("attr", fmt.Sprintf("at most %d attribute filters", MaxAttrFilters))
	}
	return out
}

// Tokens splits a log query into lower-case alphanumeric tokens, the unit
// hasToken and the tokenbf_v1 index work on.
func Tokens(q string) []string {
	seen := map[string]bool{}
	var out []string
	for _, f := range strings.FieldsFunc(strings.ToLower(q), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len(f) > 64 || seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	return out
}

// ---------- cursors ----------

type cursor struct {
	T  int64  `json:"t"`
	ID string `json:"id,omitempty"`
	H  uint64 `json:"h,omitempty"`
}

func encodeCursor(c cursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (p *params) cursor() (cursor, bool) {
	raw := firstOf(p.q["cursor"])
	if raw == "" {
		return cursor{}, false
	}
	var c cursor
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || json.Unmarshal(b, &c) != nil || c.T <= 0 || (c.ID != "" && !traceIDRe.MatchString(c.ID)) {
		p.fail("cursor", "is not a cursor returned by this API")
		return cursor{}, false
	}
	return c, true
}

// ---------- handlers ----------

func (h *Handlers) onboarding(w http.ResponseWriter, r *http.Request) error {
	o, err := h.store.OnboardingStatus(r.Context(), tenantOf(r), h.now())
	if err != nil {
		return storageErr(err)
	}
	httpx.WriteJSON(w, http.StatusOK, o)
	return nil
}

func (h *Handlers) services(w http.ResponseWriter, r *http.Request) error {
	p := newParams(r)
	start, end := p.timeRange(h.now(), h.cfg.DefaultRange, h.cfg.MaxRange)
	if err := p.done(); err != nil {
		return err
	}
	s, err := h.store.Services(r.Context(), tenantOf(r), start, end)
	if err != nil {
		return storageErr(err)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"services": s})
	return nil
}

func (h *Handlers) operations(w http.ResponseWriter, r *http.Request) error {
	p := newParams(r)
	start, end := p.timeRange(h.now(), h.cfg.DefaultRange, h.cfg.MaxRange)
	svc := r.PathValue("service")
	if svc == "" || len(svc) > 256 {
		p.fail("service", "is required (at most 256 characters)")
	}
	if err := p.done(); err != nil {
		return err
	}
	ops, err := h.store.Operations(r.Context(), tenantOf(r), svc, start, end)
	if err != nil {
		return storageErr(err)
	}
	out := make([]map[string]any, 0, len(ops))
	for _, o := range ops {
		out = append(out, map[string]any{"span_name": o.ServiceName, "calls": o.Calls, "errors": o.Errors, "error_rate": o.ErrorRate, "p95_ms": o.P95Ms, "p50_ms": o.P50Ms, "p99_ms": o.P99Ms, "rate_per_sec": o.RatePerSec})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"operations": out})
	return nil
}

func (h *Handlers) searchTraces(w http.ResponseWriter, r *http.Request) error {
	p := newParams(r)
	start, end := p.timeRange(h.now(), h.cfg.DefaultRange, h.cfg.MaxRange)
	q := chstore.TraceQuery{
		TenantID: tenantOf(r), Start: start, End: end,
		Service:   p.str("service", 256),
		Operation: p.str("operation", 512),
		Attrs:     p.attrs(),
		Limit:     int(p.num("limit", 50, 1, 200)),
	}
	q.MinDuration = time.Duration(p.num("min_duration_ms", 0, 0, 1e9) * float64(time.Millisecond))
	q.MaxDuration = time.Duration(p.num("max_duration_ms", 0, 0, 1e9) * float64(time.Millisecond))
	if q.MaxDuration > 0 && q.MaxDuration < q.MinDuration {
		p.fail("max_duration_ms", "must not be below min_duration_ms")
	}
	switch st := p.str("status", 16); st {
	case "", otlp.StatusError, otlp.StatusOK, otlp.StatusUnset:
		q.Status = st
	default:
		p.fail("status", "must be error, ok or unset")
	}
	if c, ok := p.cursor(); ok {
		if c.ID == "" {
			p.fail("cursor", "is not a trace search cursor")
		}
		q.AfterTime, q.AfterTraceID = time.Unix(0, c.T).UTC(), c.ID
	}
	if err := p.done(); err != nil {
		return err
	}
	res, more, err := h.store.SearchTraces(r.Context(), q)
	if err != nil {
		return storageErr(err)
	}
	body := map[string]any{"traces": res}
	if more && len(res) > 0 {
		last := res[len(res)-1]
		body["next_cursor"] = encodeCursor(cursor{T: last.LastSeen.UnixNano(), ID: last.TraceID})
	}
	httpx.WriteJSON(w, http.StatusOK, body)
	return nil
}

func (h *Handlers) traceID(r *http.Request) (string, error) {
	id := strings.ToLower(r.PathValue("trace_id"))
	if !traceIDRe.MatchString(id) {
		return "", httpx.BadParams(httpx.FieldError{Field: "trace_id", Message: "must be 32 lowercase hex characters"})
	}
	return id, nil
}

func (h *Handlers) getTrace(w http.ResponseWriter, r *http.Request) error {
	id, err := h.traceID(r)
	if err != nil {
		return err
	}
	rows, truncated, err := h.store.GetTrace(r.Context(), tenantOf(r), id)
	if err != nil {
		return storageErr(err)
	}
	t := traces.Assemble(id, rows)
	if truncated {
		t.Truncated = true
		t.Warnings = append(t.Warnings, fmt.Sprintf("this trace has more than %d spans; only the first %d by start time are shown", chstore.MaxTraceSpans, chstore.MaxTraceSpans))
	}
	httpx.WriteJSON(w, http.StatusOK, t)
	return nil
}

func (h *Handlers) traceLogs(w http.ResponseWriter, r *http.Request) error {
	id, err := h.traceID(r)
	if err != nil {
		return err
	}
	tenant := tenantOf(r)
	lo, hi, found, err := h.store.TraceBounds(r.Context(), tenant, id)
	if err != nil {
		return storageErr(err)
	}
	if !found {
		// The trace may have been sampled out while its logs were kept:
		// search the default window instead of failing.
		hi = h.now()
		lo = hi.Add(-h.cfg.DefaultRange)
	}
	// Logs are often written just before or after the spans' edges.
	q := chstore.LogQuery{TenantID: tenant, TraceID: id, Start: lo.Add(-5 * time.Minute), End: hi.Add(5 * time.Minute), Limit: 1000}
	logs, more, err := h.store.SearchLogs(r.Context(), q)
	if err != nil {
		return storageErr(err)
	}
	// Oldest first reads naturally next to a waterfall.
	for i, j := 0, len(logs)-1; i < j; i, j = i+1, j-1 {
		logs[i], logs[j] = logs[j], logs[i]
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"logs": logs, "truncated": more})
	return nil
}

func (h *Handlers) logQuery(r *http.Request, p *params) chstore.LogQuery {
	start, end := p.timeRange(h.now(), h.cfg.DefaultRange, h.cfg.MaxRange)
	q := chstore.LogQuery{
		TenantID: tenantOf(r), Start: start, End: end,
		Service:     p.str("service", 256),
		Tokens:      Tokens(p.str("q", 200)),
		SeverityGTE: uint8(p.num("severity_gte", 0, 0, 24)),
		Limit:       int(p.num("limit", 100, 1, 500)),
	}
	if len(q.Tokens) > 8 {
		p.fail("q", "use at most 8 words")
	}
	if tid := strings.ToLower(p.str("trace_id", 64)); tid != "" {
		if !traceIDRe.MatchString(tid) {
			p.fail("trace_id", "must be 32 lowercase hex characters")
		}
		q.TraceID = tid
	}
	return q
}

func (h *Handlers) searchLogs(w http.ResponseWriter, r *http.Request) error {
	p := newParams(r)
	q := h.logQuery(r, p)
	if c, ok := p.cursor(); ok {
		q.AfterTime, q.AfterHash = time.Unix(0, c.T).UTC(), c.H
	}
	if err := p.done(); err != nil {
		return err
	}
	logs, more, err := h.store.SearchLogs(r.Context(), q)
	if err != nil {
		return storageErr(err)
	}
	body := map[string]any{"logs": logs}
	if more && len(logs) > 0 {
		last := logs[len(logs)-1]
		body["next_cursor"] = encodeCursor(cursor{T: last.Timestamp.UnixNano(), H: last.Hash})
	}
	httpx.WriteJSON(w, http.StatusOK, body)
	return nil
}

// Step picks a bucket size that keeps a series at or under maxPoints,
// rounded up to whole minutes (the resolution of the rollup tables).
func Step(start, end time.Time, requested time.Duration, maxPoints int) time.Duration {
	step := max(requested, time.Minute)
	if need := end.Sub(start) / time.Duration(maxPoints); need > step {
		step = need
	}
	return ((step + time.Minute - 1) / time.Minute) * time.Minute
}

func (h *Handlers) logHistogram(w http.ResponseWriter, r *http.Request) error {
	p := newParams(r)
	q := h.logQuery(r, p)
	if err := p.done(); err != nil {
		return err
	}
	step := Step(q.Start, q.End, time.Minute, 120)
	b, err := h.store.LogHistogram(r.Context(), q, step)
	if err != nil {
		return storageErr(err)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"step_seconds": int(step.Seconds()), "buckets": b})
	return nil
}

func (h *Handlers) red(w http.ResponseWriter, r *http.Request) error {
	p := newParams(r)
	start, end := p.timeRange(h.now(), h.cfg.DefaultRange, h.cfg.MaxRange)
	svc := p.str("service", 256)
	if svc == "" {
		p.fail("service", "is required")
	}
	op := p.str("operation", 512)
	req := time.Duration(p.num("step", 60, 60, 86400)) * time.Second
	if err := p.done(); err != nil {
		return err
	}
	step := Step(start, end, req, 500)
	pts, err := h.store.RED(r.Context(), tenantOf(r), svc, op, start, end, step)
	if err != nil {
		return storageErr(err)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"step_seconds": int(step.Seconds()), "points": pts})
	return nil
}

func (h *Handlers) serviceMap(w http.ResponseWriter, r *http.Request) error {
	p := newParams(r)
	start, end := p.timeRange(h.now(), h.cfg.DefaultRange, h.cfg.MaxRange)
	if err := p.done(); err != nil {
		return err
	}
	nodes, edges, err := h.store.ServiceMap(r.Context(), tenantOf(r), start, end)
	if err != nil {
		return storageErr(err)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"nodes": nodes, "edges": edges})
	return nil
}
