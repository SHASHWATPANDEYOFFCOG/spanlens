package processor

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kfake"
	"github.com/twmb/franz-go/pkg/kgo"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"

	"spanlens/internal/kafkax"
	"spanlens/internal/otlp"
	"spanlens/internal/pgstore"
	"spanlens/internal/presample"
	"spanlens/internal/sampler"
	"spanlens/internal/writer"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

// recStore records inserted rows; fail makes every insert fail.
type recStore struct {
	mu      sync.Mutex
	fail    bool
	spans   map[string]int // trace id -> spans stored
	weights map[string]float32
	entries int
	edges   []presample.Edge
	logs    int
}

func newRecStore() *recStore {
	return &recStore{spans: map[string]int{}, weights: map[string]float32{}}
}

var errDown = errors.New("clickhouse down")

func (s *recStore) InsertSpans(_ context.Context, rows []otlp.SpanRow, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		return errDown
	}
	for _, r := range rows {
		s.spans[r.TraceID]++
		s.weights[r.TraceID] = r.SampleWeight
	}
	return nil
}

func (s *recStore) InsertLogs(_ context.Context, rows []otlp.LogRow, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		return errDown
	}
	s.logs += len(rows)
	return nil
}

func (s *recStore) InsertEntrySpans(_ context.Context, rows []presample.EntrySpan, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		return errDown
	}
	s.entries += len(rows)
	return nil
}

func (s *recStore) InsertEdges(_ context.Context, rows []presample.Edge, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		return errDown
	}
	s.edges = append(s.edges, rows...)
	return nil
}

func (s *recStore) setFail(v bool) { s.mu.Lock(); s.fail = v; s.mu.Unlock() }

func (s *recStore) snapshot() (spans map[string]int, entries, edges, logs int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := make(map[string]int, len(s.spans))
	for k, v := range s.spans {
		m[k] = v
	}
	return m, s.entries, len(s.edges), s.logs
}

const tenant = "7f3c1a52-3c38-4bb5-9a43-0e5c6d1a0001"

func id(n byte, size int) []byte {
	b := make([]byte, size)
	b[size-1] = n
	b[0] = 0x0a
	return b
}

// trace builds a two-service trace: frontend (server, root) -> checkout
// (server, child). errored marks the child as failed.
func trace(n byte, errored bool) []*tracepb.ResourceSpans {
	start := uint64(time.Now().Add(-time.Second).UnixNano())
	res := func(svc string) *resourcepb.Resource {
		return &resourcepb.Resource{Attributes: []*commonpb.KeyValue{{Key: "service.name", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: svc}}}}}
	}
	child := &tracepb.Span{TraceId: id(n, 16), SpanId: id(2, 8), ParentSpanId: id(1, 8), Name: "POST /pay", Kind: tracepb.Span_SPAN_KIND_SERVER, StartTimeUnixNano: start + 1000, EndTimeUnixNano: start + 5000}
	if errored {
		child.Status = &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR}
	}
	return []*tracepb.ResourceSpans{
		{Resource: res("frontend"), ScopeSpans: []*tracepb.ScopeSpans{{Spans: []*tracepb.Span{{TraceId: id(n, 16), SpanId: id(1, 8), Name: "GET /checkout", Kind: tracepb.Span_SPAN_KIND_SERVER, StartTimeUnixNano: start, EndTimeUnixNano: start + 10000}}}}},
		{Resource: res("checkout"), ScopeSpans: []*tracepb.ScopeSpans{{Spans: []*tracepb.Span{child}}}},
	}
}

type env struct {
	cluster *kfake.Cluster
	prod    *kafkax.Producer
	store   *recStore
}

func newEnv(t *testing.T) *env {
	t.Helper()
	cluster, err := kfake.NewCluster(kfake.NumBrokers(1), kfake.SeedTopics(3, kafkax.TopicSpans, kafkax.TopicLogs))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cluster.Close)
	pc, err := kgo.NewClient(kafkax.ProducerOptions(cluster.ListenAddrs(), 5*time.Second)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pc.Close)
	return &env{cluster: cluster, prod: kafkax.NewProducer(pc), store: newRecStore()}
}

func (e *env) produceTrace(t *testing.T, n byte, errored bool) {
	t.Helper()
	res, err := otlp.SplitTraces(trace(n, errored), nil)
	if err != nil || res.Rejected > 0 {
		t.Fatalf("split: %v %+v", err, res)
	}
	if err := e.prod.Produce(t.Context(), kafkax.TopicSpans, tenant, 7, res.Batches); err != nil {
		t.Fatal(err)
	}
}

func (e *env) produceLog(t *testing.T) {
	t.Helper()
	res, err := otlp.SplitLogs([]*logspb.ResourceLogs{{ScopeLogs: []*logspb.ScopeLogs{{LogRecords: []*logspb.LogRecord{{
		TimeUnixNano: uint64(time.Now().UnixNano()),
		Body:         &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "payment declined"}},
	}}}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.prod.Produce(t.Context(), kafkax.TopicLogs, tenant, 7, res.Batches); err != nil {
		t.Fatal(err)
	}
}

func (e *env) start(t *testing.T, reg prometheus.Registerer, rate float64) (stop func() error) {
	t.Helper()
	pol := func(string) sampler.Policy { return sampler.Policy{BaseRate: rate, DecisionWait: time.Second} }
	p, err := New(Config{
		Brokers:        e.cluster.ListenAddrs(),
		Group:          "spanlens-processor",
		Writer:         writer.Config{BatchRows: 1000, FlushInterval: 50 * time.Millisecond, MinBackoff: 5 * time.Millisecond, MaxBackoff: 20 * time.Millisecond},
		MaxBufferRows:  10000,
		CommitInterval: 50 * time.Millisecond,
		ShutdownWait:   5 * time.Second,
	}, e.store, pol, discard, reg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()
	return func() error { cancel(); return <-done }
}

// committed returns the group's committed offsets summed per topic.
func (e *env) committed(t *testing.T) map[string]int64 {
	t.Helper()
	cl, err := kgo.NewClient(kgo.SeedBrokers(e.cluster.ListenAddrs()...))
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	offs, err := kadm.NewClient(cl).FetchOffsets(context.Background(), "spanlens-processor")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	offs.Each(func(o kadm.OffsetResponse) {
		if o.Err == nil {
			out[o.Topic] += o.At
		}
	})
	return out
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestErrorsKeptOthersSampledPreSamplingRowsForAll(t *testing.T) {
	e := newEnv(t)
	reg := prometheus.NewRegistry()
	stop := e.start(t, reg, 0) // base rate 0: only errors are kept
	e.produceTrace(t, 1, true)
	e.produceTrace(t, 2, false)
	e.produceLog(t)

	errTrace, okTrace := hex.EncodeToString(id(1, 16)), hex.EncodeToString(id(2, 16))
	eventually(t, "decisions", func() bool {
		_, _, edges, _ := e.store.snapshot()
		return edges == 2
	})
	// Two records per trace (one per service), one log record.
	eventually(t, "commit of every record", func() bool {
		c := e.committed(t)
		return c[kafkax.TopicSpans] == 4 && c[kafkax.TopicLogs] == 1
	})
	spans, entries, _, logs := e.store.snapshot()
	if spans[errTrace] != 2 || spans[okTrace] != 0 {
		t.Fatalf("spans stored %v", spans)
	}
	if entries != 4 || logs != 1 {
		t.Fatalf("entries %d logs %d (entry spans must count all traffic)", entries, logs)
	}
	if got := decisions(t, reg, "error"); got != 1 {
		t.Fatalf("error decisions %v", got)
	}
	if got := decisions(t, reg, "dropped"); got != 1 {
		t.Fatalf("dropped decisions %v", got)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// decisions reads spanlens_sampler_decisions_total{reason}.
func decisions(t *testing.T, reg *prometheus.Registry, reason string) float64 {
	t.Helper()
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() != "spanlens_sampler_decisions_total" {
			continue
		}
		for _, m := range mf.GetMetric() {
			if m.GetLabel()[0].GetValue() == reason {
				return m.GetCounter().GetValue()
			}
		}
	}
	return 0
}

func TestNothingCommittedWhileStoreIsDown(t *testing.T) {
	e := newEnv(t)
	e.store.setFail(true)
	stop := e.start(t, nil, 1)
	e.produceLog(t)
	e.produceTrace(t, 3, false)
	time.Sleep(2500 * time.Millisecond) // past the 1 s decision wait, many failed inserts
	if c := e.committed(t); c[kafkax.TopicLogs] != 0 || c[kafkax.TopicSpans] != 0 {
		t.Fatalf("committed %v while nothing was stored", c)
	}
	e.store.setFail(false)
	eventually(t, "commit after recovery", func() bool {
		c := e.committed(t)
		return c[kafkax.TopicLogs] == 1 && c[kafkax.TopicSpans] == 2
	})
	spans, _, _, logs := e.store.snapshot()
	if spans[hex.EncodeToString(id(3, 16))] != 2 || logs != 1 {
		t.Fatalf("spans %v logs %d", spans, logs)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func TestShutdownDecidesFlushesAndCommits(t *testing.T) {
	e := newEnv(t)
	// A long decision wait: only shutdown can decide this trace.
	pol := func(string) sampler.Policy { return sampler.Policy{BaseRate: 1, DecisionWait: time.Hour} }
	p, err := New(Config{
		Brokers: e.cluster.ListenAddrs(), Group: "spanlens-processor",
		Writer:        writer.Config{FlushInterval: 50 * time.Millisecond},
		MaxBufferRows: 10000, CommitInterval: 50 * time.Millisecond,
	}, e.store, pol, discard, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()
	e.produceTrace(t, 4, false)
	eventually(t, "entry spans written", func() bool { _, entries, _, _ := e.store.snapshot(); return entries == 2 })
	if c := e.committed(t); c[kafkax.TopicSpans] != 0 {
		t.Fatalf("committed %v while the trace was still buffered", c)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	spans, _, edges, _ := e.store.snapshot()
	if spans[hex.EncodeToString(id(4, 16))] != 2 || edges != 1 {
		t.Fatalf("spans %v edges %d", spans, edges)
	}
	if c := e.committed(t); c[kafkax.TopicSpans] != 2 {
		t.Fatalf("committed %v after shutdown", c)
	}
}

func TestPolicyFromRow(t *testing.T) {
	slow, _ := json.Marshal(map[string]any{"checkout": 800, "*": 2000, "bad": -1})
	pol := PolicyFromRow(pgstore.ListSamplingPoliciesRow{TenantID: uuid.New(), SlowThresholdMs: slow, BaseRate: 1.5, DecisionWaitMs: 0}, 10*time.Second)
	if pol.BaseRate != 1 || pol.DecisionWait != 10*time.Second {
		t.Fatalf("%+v", pol)
	}
	if pol.Slow["checkout"] != 800*time.Millisecond || pol.Slow["*"] != 2*time.Second {
		t.Fatalf("slow %v", pol.Slow)
	}
	if _, ok := pol.Slow["bad"]; ok {
		t.Fatal("negative threshold accepted")
	}
}

type lister struct {
	rows []pgstore.ListSamplingPoliciesRow
	err  error
}

func (l *lister) ListSamplingPolicies(context.Context) ([]pgstore.ListSamplingPoliciesRow, error) {
	return l.rows, l.err
}

func TestPoliciesFallbackAndRefresh(t *testing.T) {
	tid := uuid.New()
	l := &lister{rows: []pgstore.ListSamplingPoliciesRow{{TenantID: tid, SlowThresholdMs: []byte(`{}`), BaseRate: 0.5, DecisionWaitMs: 2000}}}
	p := NewPolicies(l, 10*time.Second, discard)
	if got := p.Get(tid.String()); got.BaseRate != DefaultBaseRate {
		t.Fatalf("before load %+v", got)
	}
	if err := p.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := p.Get(tid.String()); got.BaseRate != 0.5 || got.DecisionWait != 2*time.Second {
		t.Fatalf("after load %+v", got)
	}
	l.err = errors.New("db down")
	if err := p.Load(t.Context()); err == nil {
		t.Fatal("want error")
	}
	if got := p.Get(tid.String()); got.BaseRate != 0.5 {
		t.Fatal("failed refresh must keep previous policies")
	}
	if got := p.Get("other"); got.DecisionWait != 10*time.Second {
		t.Fatalf("fallback %+v", got)
	}
}

func TestRebalanceDecidesAndCommitsRevokedPartitionsWithoutDuplicates(t *testing.T) {
	e := newEnv(t)
	pol := func(string) sampler.Policy { return sampler.Policy{BaseRate: 1, DecisionWait: time.Hour} }
	run := func() func() error {
		p, err := New(Config{
			Brokers: e.cluster.ListenAddrs(), Group: "spanlens-processor",
			Writer:        writer.Config{FlushInterval: 50 * time.Millisecond},
			MaxBufferRows: 10000, CommitInterval: 50 * time.Millisecond,
		}, e.store, pol, discard, nil)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- p.Run(ctx) }()
		return func() error { cancel(); return <-done }
	}

	stopA := run()
	const traces = 12
	for n := byte(1); n <= traces; n++ {
		e.produceTrace(t, n, false)
	}
	eventually(t, "A buffered every trace", func() bool { _, entries, _, _ := e.store.snapshot(); return entries == 2*traces })
	if spans, _, _, _ := e.store.snapshot(); len(spans) != 0 {
		t.Fatalf("decided before any trigger: %v", spans)
	}

	stopB := run() // joining forces A to give up some of the 3 partitions
	eventually(t, "revoked partitions decided, stored and committed", func() bool {
		spans, _, _, _ := e.store.snapshot()
		return len(spans) > 0 && e.committed(t)[kafkax.TopicSpans] > 0
	})
	if err := stopB(); err != nil {
		t.Fatal(err)
	}
	if err := stopA(); err != nil {
		t.Fatal(err)
	}
	spans, _, _, _ := e.store.snapshot()
	for n := byte(1); n <= traces; n++ {
		if got := spans[hex.EncodeToString(id(n, 16))]; got != 2 {
			t.Fatalf("trace %d stored %d spans, want exactly 2 (all: %v)", n, got, spans)
		}
	}
	if c := e.committed(t); c[kafkax.TopicSpans] != 2*traces {
		t.Fatalf("committed %v", c)
	}
}
