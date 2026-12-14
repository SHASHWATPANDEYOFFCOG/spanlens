package writer

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"spanlens/internal/otlp"
	"spanlens/internal/presample"
)

type fakeStore struct {
	mu       sync.Mutex
	failures map[string]int // table -> remaining failures
	tokens   map[string][]string
	rows     map[string]int
	inserted chan string
}

func newStore() *fakeStore {
	return &fakeStore{failures: map[string]int{}, tokens: map[string][]string{}, rows: map[string]int{}, inserted: make(chan string, 100)}
}

func (f *fakeStore) do(table string, n int, tok string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokens[table] = append(f.tokens[table], tok)
	if f.failures[table] > 0 {
		f.failures[table]--
		return errors.New("clickhouse: connection refused")
	}
	f.rows[table] += n
	f.inserted <- table
	return nil
}

func (f *fakeStore) InsertSpans(_ context.Context, r []otlp.SpanRow, t string) error {
	return f.do("spans", len(r), t)
}
func (f *fakeStore) InsertLogs(_ context.Context, r []otlp.LogRow, t string) error {
	return f.do("logs", len(r), t)
}
func (f *fakeStore) InsertEntrySpans(_ context.Context, r []presample.EntrySpan, t string) error {
	return f.do("entry_spans", len(r), t)
}
func (f *fakeStore) InsertEdges(_ context.Context, r []presample.Edge, t string) error {
	return f.do("edges_raw", len(r), t)
}

type ref struct {
	mu    sync.Mutex
	holds int
	done  chan struct{}
}

func newRef() *ref   { return &ref{holds: 1, done: make(chan struct{})} }
func (r *ref) Hold() { r.mu.Lock(); r.holds++; r.mu.Unlock() }
func (r *ref) Release() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.holds--
	if r.holds == 0 {
		close(r.done)
	}
}

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

func spans(n int) []otlp.SpanRow {
	out := make([]otlp.SpanRow, n)
	for i := range out {
		out[i] = otlp.SpanRow{TenantID: "t", TraceID: "trace", SpanID: string(rune('a' + i))}
	}
	return out
}

func start(t *testing.T, w *Writer) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go w.Run(ctx)
}

func TestReleasesRefsOnlyAfterEveryTableIsStored(t *testing.T) {
	st := newStore()
	st.failures["logs"] = 2 // spans succeed, logs fail twice
	reg := prometheus.NewRegistry()
	w := New(st, Config{BatchRows: 1000, FlushInterval: 20 * time.Millisecond, MinBackoff: time.Millisecond, MaxBackoff: 5 * time.Millisecond}, discard, reg)
	start(t, w)

	r := newRef()
	w.Add(Batch{Spans: spans(3), Logs: []otlp.LogRow{{TenantID: "t", Body: "x"}}}, r)
	r.Release() // the creator's hold

	select {
	case <-r.done:
	case <-time.After(5 * time.Second):
		t.Fatal("ref never released")
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.rows["spans"] != 3 || st.rows["logs"] != 1 {
		t.Fatalf("rows %v", st.rows)
	}
	if len(st.tokens["logs"]) != 3 || st.tokens["logs"][0] != st.tokens["logs"][2] {
		t.Fatalf("retries must reuse the dedup token: %v", st.tokens["logs"])
	}
	if got := testutil.ToFloat64(w.retries.WithLabelValues("logs")); got != 2 {
		t.Fatalf("retries metric %v", got)
	}
}

func TestRefHeldWhileStoreIsDown(t *testing.T) {
	st := newStore()
	st.failures["spans"] = 1 << 30
	w := New(st, Config{FlushInterval: 5 * time.Millisecond, MinBackoff: time.Millisecond, MaxBackoff: 2 * time.Millisecond}, discard, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()

	r := newRef()
	w.Add(Batch{Spans: spans(2)}, r)
	r.Release()
	time.Sleep(50 * time.Millisecond)
	select {
	case <-r.done:
		t.Fatal("ref released although nothing was stored")
	default:
	}
	if got := w.Buffered(); got != 2 {
		t.Fatalf("buffered %d", got)
	}
	cancel()
	<-done
	// Shutdown leaves the rows queued (never committed, so re-consumed later).
	if got := w.Buffered(); got != 2 {
		t.Fatalf("buffered after shutdown %d", got)
	}
}

func TestFlushWaitsAndBatchRowsTriggersEarly(t *testing.T) {
	st := newStore()
	w := New(st, Config{BatchRows: 5, FlushInterval: time.Hour}, discard, nil)
	start(t, w)

	w.Add(Batch{Spans: spans(5)}, nil) // reaches BatchRows: flushes without waiting an hour
	select {
	case <-st.inserted:
	case <-time.After(5 * time.Second):
		t.Fatal("full batch not flushed")
	}
	r := newRef()
	w.Add(Batch{Entries: []presample.EntrySpan{{TenantID: "t"}}, Edges: []presample.Edge{{TenantID: "t"}}}, r)
	r.Release()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := w.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-r.done:
	default:
		t.Fatal("Flush returned before the ref was released")
	}
	if w.Buffered() != 0 {
		t.Fatal("rows left after flush")
	}
}

func TestEmptyBatchWithRefIsReleasedOnNextFlush(t *testing.T) {
	w := New(newStore(), Config{FlushInterval: 5 * time.Millisecond}, discard, nil)
	start(t, w)
	r := newRef()
	w.Add(Batch{}, r) // e.g. a record whose spans were all dropped by the sampler
	r.Release()
	select {
	case <-r.done:
	case <-time.After(5 * time.Second):
		t.Fatal("ref for an empty batch never released")
	}
}

func TestTokensAreStableAndDistinct(t *testing.T) {
	a := SpanToken(spans(3))
	if a != SpanToken(spans(3)) {
		t.Fatal("token not stable")
	}
	if a == SpanToken(spans(2)) {
		t.Fatal("different batches share a token")
	}
	// Length prefixes prevent ("ab","c") colliding with ("a","bc").
	x := SpanToken([]otlp.SpanRow{{TenantID: "ab", TraceID: "c"}})
	y := SpanToken([]otlp.SpanRow{{TenantID: "a", TraceID: "bc"}})
	if x == y {
		t.Fatal("token collision")
	}
	if LogToken(nil)[:5] != "logs:" || EntryToken(nil)[:12] != "entry_spans:" || EdgeToken(nil)[:10] != "edges_raw:" {
		t.Fatal("token prefixes")
	}
}

func TestNewestRowTimestampGauge(t *testing.T) {
	st := newStore()
	w := New(st, Config{BatchRows: 1000, FlushInterval: time.Hour}, discard, prometheus.NewRegistry())
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return now }
	start(t, w)
	flush := func(b Batch) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		w.Add(b, nil)
		if err := w.Flush(ctx); err != nil {
			t.Fatal(err)
		}
	}
	gauge := func(table string) float64 { return testutil.ToFloat64(w.newest.WithLabelValues(table)) }

	rows := spans(3)
	rows[0].Timestamp = now.Add(-30 * time.Second)
	rows[1].Timestamp = now.Add(-10 * time.Second) // the newest
	rows[2].Timestamp = now.Add(-20 * time.Second)
	flush(Batch{Spans: rows, Logs: []otlp.LogRow{{TenantID: "t", Timestamp: now.Add(-5 * time.Second)}}})
	if got, want := gauge("spans"), float64(now.Add(-10*time.Second).Unix()); got != want {
		t.Fatalf("spans newest = %v, want %v", got, want)
	}
	if got, want := gauge("logs"), float64(now.Add(-5*time.Second).Unix()); got != want {
		t.Fatalf("logs newest = %v, want %v", got, want)
	}

	// An older batch (a late retry) does not move it backwards...
	old := spans(1)
	old[0].Timestamp = now.Add(-time.Hour)
	flush(Batch{Spans: old})
	if got := gauge("spans"); got != float64(now.Add(-10*time.Second).Unix()) {
		t.Fatalf("gauge moved backwards to %v", got)
	}
	// ...and a client clock in the future is capped at now.
	future := spans(1)
	future[0].SpanID = "z"
	future[0].Timestamp = now.Add(time.Hour)
	flush(Batch{Spans: future})
	if got := gauge("spans"); got != float64(now.Unix()) {
		t.Fatalf("future timestamp not capped: %v", got)
	}
}
