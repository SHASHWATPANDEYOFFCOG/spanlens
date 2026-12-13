package query

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"spanlens/internal/auth"
	"spanlens/internal/chstore"
	"spanlens/internal/otlp"
	"spanlens/internal/pgstore"
	"spanlens/internal/tenancy"
)

var (
	discard = slog.New(slog.NewTextHandler(io.Discard, nil))
	now     = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	tenantA = uuid.MustParse("11111111-1111-4111-8111-111111111111")
	traceID = "0af7651916cd43dd8448eb211c80319c"
)

// fakeStore records what handlers ask for and returns canned results.
type fakeStore struct {
	mu        sync.Mutex
	err       error
	tq        chstore.TraceQuery
	lq        chstore.LogQuery
	tenant    string
	summaries []chstore.TraceSummary
	more      bool
	rows      []otlp.SpanRow
	logs      []chstore.LogRecord
	tailCalls int
	step      time.Duration
}

func (f *fakeStore) SearchTraces(_ context.Context, q chstore.TraceQuery) ([]chstore.TraceSummary, bool, error) {
	f.tq, f.tenant = q, q.TenantID
	return f.summaries, f.more, f.err
}
func (f *fakeStore) GetTrace(_ context.Context, tenant, id string) ([]otlp.SpanRow, bool, error) {
	f.tenant = tenant
	if f.err != nil {
		return nil, false, f.err
	}
	return f.rows, false, nil
}
func (f *fakeStore) TraceBounds(_ context.Context, tenant, id string) (time.Time, time.Time, bool, error) {
	return now.Add(-time.Minute), now, len(f.rows) > 0, f.err
}
func (f *fakeStore) SearchLogs(_ context.Context, q chstore.LogQuery) ([]chstore.LogRecord, bool, error) {
	f.lq = q
	return f.logs, f.more, f.err
}
func (f *fakeStore) LogHistogram(_ context.Context, q chstore.LogQuery, step time.Duration) ([]chstore.HistogramBucket, error) {
	f.lq, f.step = q, step
	return []chstore.HistogramBucket{}, f.err
}
func (f *fakeStore) LogsSince(_ context.Context, q chstore.LogQuery, after time.Time, limit int) ([]chstore.LogRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tailCalls++
	if f.tailCalls > 1 {
		return nil, nil
	}
	out := f.logs
	if len(out) > limit {
		out = out[:limit]
	}
	return out, f.err
}
func (f *fakeStore) Services(_ context.Context, tenant string, s, e time.Time) ([]chstore.ServiceSummary, error) {
	f.tenant = tenant
	return []chstore.ServiceSummary{{ServiceName: "checkout", Calls: 10}}, f.err
}
func (f *fakeStore) Operations(_ context.Context, tenant, svc string, s, e time.Time) ([]chstore.ServiceSummary, error) {
	return []chstore.ServiceSummary{{ServiceName: "POST /checkout", Calls: 3}}, f.err
}
func (f *fakeStore) RED(_ context.Context, tenant, svc, op string, s, e time.Time, step time.Duration) ([]chstore.REDPoint, error) {
	f.step = step
	return []chstore.REDPoint{}, f.err
}
func (f *fakeStore) ServiceMap(_ context.Context, tenant string, s, e time.Time) ([]chstore.Node, []chstore.Edge, error) {
	return []chstore.Node{}, []chstore.Edge{}, f.err
}
func (f *fakeStore) OnboardingStatus(_ context.Context, tenant string, n time.Time) (chstore.Onboarding, error) {
	f.tenant = tenant
	return chstore.Onboarding{Received: true, Services: []string{"checkout"}}, f.err
}

type noKeys struct{}

func (noKeys) GetAPIKeyByPrefix(context.Context, string) (pgstore.ApiKey, error) {
	return pgstore.ApiKey{}, errors.New("no keys in this test")
}
func (noKeys) TouchAPIKey(context.Context, uuid.UUID) error { return nil }

type env struct {
	srv   *httptest.Server
	store *fakeStore
	token string
	h     *Handlers
}

func newEnv(t *testing.T, tail TailConfig) *env {
	t.Helper()
	tokens, err := auth.NewTokenIssuer([]byte(strings.Repeat("k", 32)), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := tokens.Issue(uuid.New(), tenantA, auth.RoleViewer)
	if err != nil {
		t.Fatal(err)
	}
	st := &fakeStore{}
	h := New(st, Config{Tail: tail}, tenancy.NewAuthenticator(tokens, noKeys{}, discard), discard)
	h.now = func() time.Time { return now }
	mux := http.NewServeMux()
	h.Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &env{srv: srv, store: st, token: tok, h: h}
}

func (e *env) get(t *testing.T, path string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+e.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp.StatusCode, body
}

func TestRequiresAuthentication(t *testing.T) {
	e := newEnv(t, TailConfig{})
	resp, err := http.Get(e.srv.URL + "/api/v1/traces")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestTraceSearchParamsAndTenantScope(t *testing.T) {
	e := newEnv(t, TailConfig{})
	e.store.summaries = []chstore.TraceSummary{{TraceID: traceID, LastSeen: now.Add(-time.Minute), Services: []string{"checkout"}}}
	e.store.more = true
	q := url.Values{
		"service": {"checkout"}, "operation": {"POST /checkout"}, "min_duration_ms": {"250.5"},
		"status": {"error"}, "attr.http.route": {"/cart"}, "limit": {"20"},
		"start": {"2026-12-13T10:00:00Z"}, "end": {"2026-12-13T11:00:00Z"},
	}
	code, body := e.get(t, "/api/v1/traces?"+q.Encode())
	if code != 200 {
		t.Fatalf("status %d %v", code, body)
	}
	tq := e.store.tq
	if tq.TenantID != tenantA.String() || tq.Service != "checkout" || tq.Operation != "POST /checkout" || tq.Status != "error" || tq.Limit != 20 {
		t.Fatalf("query %+v", tq)
	}
	if tq.MinDuration != 250500*time.Microsecond || len(tq.Attrs) != 1 || tq.Attrs[0] != (chstore.AttrFilter{Key: "http.route", Value: "/cart"}) {
		t.Fatalf("query %+v", tq)
	}
	if !tq.Start.Equal(time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)) || tq.End.Sub(tq.Start) != time.Hour {
		t.Fatalf("range %v %v", tq.Start, tq.End)
	}
	next, _ := body["next_cursor"].(string)
	if next == "" {
		t.Fatal("no next_cursor although more results exist")
	}
	// The cursor round-trips into the next query.
	code, _ = e.get(t, "/api/v1/traces?cursor="+url.QueryEscape(next))
	if code != 200 || e.store.tq.AfterTraceID != traceID || !e.store.tq.AfterTime.Equal(now.Add(-time.Minute)) {
		t.Fatalf("cursor not applied: %d %+v", code, e.store.tq)
	}
}

func TestDefaultRangeIsLast24Hours(t *testing.T) {
	e := newEnv(t, TailConfig{})
	if code, _ := e.get(t, "/api/v1/traces"); code != 200 {
		t.Fatal(code)
	}
	if !e.store.tq.End.Equal(now) || e.store.tq.End.Sub(e.store.tq.Start) != 24*time.Hour || e.store.tq.Limit != 50 {
		t.Fatalf("%+v", e.store.tq)
	}
}

func TestValidationErrors(t *testing.T) {
	e := newEnv(t, TailConfig{})
	cases := map[string]string{
		"/api/v1/traces?start=2026-12-01T00:00:00Z&end=2026-12-13T00:00:00Z": "start",
		"/api/v1/traces?start=yesterday":                                     "start",
		"/api/v1/traces?end=2026-12-13T10:00:00Z&start=2026-12-13T11:00:00Z": "end",
		"/api/v1/traces?attr.bad%20key=x":                                    "attr.bad key",
		"/api/v1/traces?status=broken":                                       "status",
		"/api/v1/traces?limit=5000":                                          "limit",
		"/api/v1/traces?min_duration_ms=10&max_duration_ms=5":                "max_duration_ms",
		"/api/v1/traces?cursor=not-a-cursor":                                 "cursor",
		"/api/v1/traces/NOT-HEX":                                             "trace_id",
		"/api/v1/logs?trace_id=xyz":                                          "trace_id",
		"/api/v1/metrics/red":                                                "service",
	}
	for path, field := range cases {
		code, body := e.get(t, path)
		if code != http.StatusBadRequest {
			t.Errorf("%s: status %d", path, code)
			continue
		}
		errs, _ := body["errors"].([]any)
		found := false
		for _, fe := range errs {
			if fe.(map[string]any)["field"] == field {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: no error for field %q: %v", path, field, body)
		}
	}
	too := url.Values{}
	for i := range 6 {
		too.Set(fmt.Sprintf("attr.k%d", i), "v")
	}
	if code, _ := e.get(t, "/api/v1/traces?"+too.Encode()); code != http.StatusBadRequest {
		t.Fatalf("6 attribute filters: %d", code)
	}
}

func TestStorageErrorsMapToProblems(t *testing.T) {
	e := newEnv(t, TailConfig{})
	cases := []struct {
		err    error
		status int
		typ    string
	}{
		{fmt.Errorf("%w: TOO_MANY_ROWS", chstore.ErrQueryLimit), 422, "/problems/query-limit"},
		{context.DeadlineExceeded, 422, "/problems/query-limit"},
		{fmt.Errorf("%w: dial", chstore.ErrUnavailable), 503, "/problems/unavailable"},
		{chstore.ErrNotFound, 404, "/problems/not-found"},
		{errors.New("scan: type mismatch"), 500, "/problems/internal"},
	}
	for _, c := range cases {
		e.store.err = c.err
		code, body := e.get(t, "/api/v1/traces/"+traceID)
		if code != c.status || body["type"] != c.typ {
			t.Errorf("%v: %d %v", c.err, code, body)
		}
	}
}

func TestTraceViewIsAssembled(t *testing.T) {
	e := newEnv(t, TailConfig{})
	e.store.rows = []otlp.SpanRow{
		{TraceID: traceID, SpanID: "a", ServiceName: "frontend", SpanName: "GET /", Timestamp: now, DurationNs: uint64(100 * time.Millisecond)},
		{TraceID: traceID, SpanID: "b", ParentSpanID: "a", ServiceName: "checkout", SpanName: "POST", Timestamp: now.Add(10 * time.Millisecond), DurationNs: uint64(50 * time.Millisecond)},
	}
	code, body := e.get(t, "/api/v1/traces/"+strings.ToUpper(traceID))
	if code != 200 || e.store.tenant != tenantA.String() {
		t.Fatalf("%d %v", code, body)
	}
	if cp, _ := body["critical_path"].([]any); len(cp) != 2 || body["duration_ms"].(float64) != 100 {
		t.Fatalf("%v", body)
	}
}

func TestTraceLogsFallBackToDefaultWindowForSampledOutTraces(t *testing.T) {
	e := newEnv(t, TailConfig{})
	e.store.logs = []chstore.LogRecord{{Body: "second", Timestamp: now}, {Body: "first", Timestamp: now.Add(-time.Second)}}
	code, body := e.get(t, "/api/v1/traces/"+traceID+"/logs")
	if code != 200 {
		t.Fatal(code)
	}
	if e.store.lq.TraceID != traceID || e.store.lq.End.Sub(e.store.lq.Start) < 24*time.Hour {
		t.Fatalf("%+v", e.store.lq)
	}
	logs := body["logs"].([]any)
	if logs[0].(map[string]any)["body"] != "first" {
		t.Fatal("trace logs must be oldest first")
	}
}

func TestLogSearchTokensAndCursor(t *testing.T) {
	e := newEnv(t, TailConfig{})
	e.store.logs = []chstore.LogRecord{{Body: "x", Timestamp: now, Hash: 42}}
	e.store.more = true
	code, body := e.get(t, "/api/v1/logs?q="+url.QueryEscape("Payment DECLINED, card=declined!")+"&severity_gte=17&service=checkout")
	if code != 200 {
		t.Fatal(code, body)
	}
	if got := strings.Join(e.store.lq.Tokens, " "); got != "payment declined card" {
		t.Fatalf("tokens %q", got)
	}
	if e.store.lq.SeverityGTE != 17 || e.store.lq.Service != "checkout" || e.store.lq.Limit != 100 {
		t.Fatalf("%+v", e.store.lq)
	}
	next := body["next_cursor"].(string)
	if code, _ := e.get(t, "/api/v1/logs?cursor="+next); code != 200 || e.store.lq.AfterHash != 42 || !e.store.lq.AfterTime.Equal(now) {
		t.Fatalf("cursor: %d %+v", code, e.store.lq)
	}
}

func TestStep(t *testing.T) {
	s := now.Add(-7 * 24 * time.Hour)
	if got := Step(s, now, time.Minute, 500); got != 21*time.Minute {
		t.Fatalf("7d/500 points: %v", got)
	}
	if got := Step(now.Add(-time.Hour), now, 30*time.Second, 500); got != time.Minute {
		t.Fatalf("minimum is one minute: %v", got)
	}
	if got := Step(now.Add(-time.Hour), now, 5*time.Minute, 500); got != 5*time.Minute {
		t.Fatalf("requested step kept: %v", got)
	}
}

func TestOtherEndpoints(t *testing.T) {
	e := newEnv(t, TailConfig{})
	for _, p := range []string{"/api/v1/services", "/api/v1/services/checkout/operations", "/api/v1/service-map",
		"/api/v1/metrics/red?service=checkout", "/api/v1/logs/histogram", "/api/v1/onboarding/status"} {
		if code, body := e.get(t, p); code != 200 {
			t.Errorf("%s: %d %v", p, code, body)
		}
	}
	if e.store.tenant != tenantA.String() {
		t.Fatal("tenant not taken from the token")
	}
	_, body := e.get(t, "/api/v1/services/checkout/operations")
	if ops := body["operations"].([]any); ops[0].(map[string]any)["span_name"] != "POST /checkout" {
		t.Fatalf("%v", body)
	}
}

func TestTailStreamsCapsRateAndAllowsOneStream(t *testing.T) {
	e := newEnv(t, TailConfig{Poll: 20 * time.Millisecond, MaxPerSecond: 100, MaxDuration: 300 * time.Millisecond, Heartbeat: time.Hour})
	for i := range 5 {
		e.store.logs = append(e.store.logs, chstore.LogRecord{Body: fmt.Sprint("line ", i), Timestamp: now.Add(time.Duration(i) * time.Second)})
	}
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/api/v1/logs/tail?service=checkout", nil)
	req.Header.Set("Authorization", "Bearer "+e.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}

	// A second stream for the same user is refused while the first is open.
	if code, body := e.get(t, "/api/v1/logs/tail"); code != http.StatusTooManyRequests {
		t.Fatalf("second stream: %d %v", code, body)
	}

	events := map[string]int{}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if ev, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
			events[ev]++
		}
	}
	// 100/s over a 20 ms poll is a budget of 2 logs: 2 sent, then a skip.
	if events["log"] != 2 || events["dropped"] != 1 || events["end"] != 1 {
		t.Fatalf("events %v", events)
	}
	// After the stream ends the user may open a new one.
	e.store.mu.Lock()
	e.store.tailCalls = 0
	e.store.mu.Unlock()
	req2, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/api/v1/logs/tail", nil)
	req2.Header.Set("Authorization", "Bearer "+e.token)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != 200 {
		t.Fatalf("stream after close: %d", resp2.StatusCode)
	}
}

func TestTokens(t *testing.T) {
	if got := strings.Join(Tokens("  Ünïcode café, ERROR-42 error "), "|"); got != "ünïcode|café|error|42" {
		t.Fatalf("%q", got)
	}
	if len(Tokens(strings.Repeat("a", 65))) != 0 {
		t.Fatal("over-long token kept")
	}
}
