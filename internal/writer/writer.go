// Package writer batches rows for ClickHouse and inserts them with retries.
//
// Rows accumulate in one batch per flush; a batch is flushed when it reaches
// BatchRows or FlushInterval passes, as one insert per table. A record's
// holds (see package offsets) are released only after every table in the
// batch has been inserted, so offsets are committed only after the insert.
//
// Inserts are retried with exponential backoff until they succeed or the
// writer is closed: nothing is committed in the meantime, so a slow or down
// ClickHouse makes the processor fall behind in Redpanda instead of losing
// data. The caller watches Buffered() and pauses fetching above its limit.
//
// Each insert carries an insert_deduplication_token derived from the table
// and the rows' identities, so a retry of a batch whose first attempt did
// reach ClickHouse is not stored twice.
package writer

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"spanlens/internal/otlp"
	"spanlens/internal/presample"
)

// Store inserts rows. Implementations must be safe to call again with the
// same token after a failure.
type Store interface {
	InsertSpans(ctx context.Context, rows []otlp.SpanRow, token string) error
	InsertLogs(ctx context.Context, rows []otlp.LogRow, token string) error
	InsertEntrySpans(ctx context.Context, rows []presample.EntrySpan, token string) error
	InsertEdges(ctx context.Context, rows []presample.Edge, token string) error
}

// Ref is a hold on a Kafka record (see offsets.Ref).
type Ref interface {
	Hold()
	Release()
}

// Batch is a set of rows from the same records.
type Batch struct {
	Spans   []otlp.SpanRow
	Logs    []otlp.LogRow
	Entries []presample.EntrySpan
	Edges   []presample.Edge
}

// Rows counts all rows.
func (b *Batch) Rows() int { return len(b.Spans) + len(b.Logs) + len(b.Entries) + len(b.Edges) }

func (b *Batch) add(o Batch) {
	b.Spans = append(b.Spans, o.Spans...)
	b.Logs = append(b.Logs, o.Logs...)
	b.Entries = append(b.Entries, o.Entries...)
	b.Edges = append(b.Edges, o.Edges...)
}

// Config controls batching and retries.
type Config struct {
	BatchRows     int           // flush at this many rows (default 50,000)
	FlushInterval time.Duration // or after this long (default 1 s)
	MinBackoff    time.Duration // first retry delay (default 200 ms)
	MaxBackoff    time.Duration // retry delay cap (default 30 s)
}

// Writer is safe for concurrent use. Run must be running for batches to flush.
type Writer struct {
	store Store
	cfg   Config
	log   *slog.Logger
	now   func() time.Time

	mu        sync.Mutex
	cur       Batch
	refs      []Ref
	started   time.Time // when cur received its first rows
	inFlight  int       // rows being inserted
	flushReq  chan struct{}
	flushDone []chan struct{}

	batchRows *prometheus.HistogramVec
	duration  *prometheus.HistogramVec
	retries   *prometheus.CounterVec
	buffered  prometheus.GaugeFunc
	newest    *prometheus.GaugeVec
	// newestSet mirrors newest's values. Only the Run goroutine (through
	// flushOnce and insert) touches it, so it needs no lock.
	newestSet map[string]float64
}

// New creates a writer. reg may be nil.
func New(store Store, cfg Config, log *slog.Logger, reg prometheus.Registerer) *Writer {
	if cfg.BatchRows <= 0 {
		cfg.BatchRows = 50_000
	}
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = time.Second
	}
	if cfg.MinBackoff <= 0 {
		cfg.MinBackoff = 200 * time.Millisecond
	}
	if cfg.MaxBackoff <= 0 {
		cfg.MaxBackoff = 30 * time.Second
	}
	w := &Writer{
		store: store, cfg: cfg, log: log, now: time.Now, flushReq: make(chan struct{}, 1), newestSet: map[string]float64{},
		batchRows: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "spanlens_writer_batch_rows", Help: "Rows per ClickHouse insert, by table.",
			Buckets: prometheus.ExponentialBuckets(10, 4, 9),
		}, []string{"table"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "spanlens_writer_insert_duration_seconds", Help: "ClickHouse insert latency, by table.",
			Buckets: prometheus.DefBuckets,
		}, []string{"table"}),
		retries: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "spanlens_writer_retries_total", Help: "Failed ClickHouse inserts that were retried, by table.",
		}, []string{"table"}),
		// time() minus this is end-to-end freshness: how far behind real time
		// the newest queryable row is. Capped at now so a client with a fast
		// clock cannot make freshness look negative.
		newest: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "spanlens_writer_newest_row_timestamp_seconds",
			Help: "Event time (Unix seconds) of the newest span or log row this writer has stored, capped at the current time.",
		}, []string{"table"}),
	}
	w.buffered = prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "spanlens_writer_buffered_rows", Help: "Rows waiting for or in a ClickHouse insert.",
	}, func() float64 { return float64(w.Buffered()) })
	if reg != nil {
		reg.MustRegister(w.batchRows, w.duration, w.retries, w.buffered, w.newest)
	}
	return w
}

// Add queues rows. If ref is not nil, it is held until the rows are stored.
// Pass a ref even for an empty batch to tie the record to the next flush.
func (w *Writer) Add(b Batch, ref Ref) {
	if ref != nil {
		ref.Hold()
	}
	w.mu.Lock()
	if w.cur.Rows() == 0 && len(w.refs) == 0 {
		w.started = w.now()
	}
	w.cur.add(b)
	if ref != nil {
		w.refs = append(w.refs, ref)
	}
	full := w.cur.Rows() >= w.cfg.BatchRows
	w.mu.Unlock()
	if full {
		w.kick()
	}
}

func (w *Writer) kick() {
	select {
	case w.flushReq <- struct{}{}:
	default:
	}
}

// Buffered counts rows queued plus rows being inserted.
func (w *Writer) Buffered() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cur.Rows() + w.inFlight
}

// Flush asks Run to flush now and waits until everything queued before the
// call is stored (or ctx ends). Used on rebalance and shutdown.
func (w *Writer) Flush(ctx context.Context) error {
	done := make(chan struct{})
	w.mu.Lock()
	w.flushDone = append(w.flushDone, done)
	w.mu.Unlock()
	w.kick()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Run flushes batches until ctx ends. Pending rows are not flushed on exit:
// call Flush first; anything left unflushed was never committed, so it is
// re-consumed after a restart.
func (w *Writer) Run(ctx context.Context) {
	tick := time.NewTicker(min(w.cfg.FlushInterval/4, 250*time.Millisecond) + time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-w.flushReq:
		}
		w.flushOnce(ctx)
	}
}

func (w *Writer) flushOnce(ctx context.Context) {
	w.mu.Lock()
	due := w.cur.Rows() >= w.cfg.BatchRows || len(w.flushDone) > 0 ||
		((w.cur.Rows() > 0 || len(w.refs) > 0) && w.now().Sub(w.started) >= w.cfg.FlushInterval)
	if !due {
		w.mu.Unlock()
		return
	}
	batch, refs, waiters := w.cur, w.refs, w.flushDone
	w.cur, w.refs, w.flushDone = Batch{}, nil, nil
	w.inFlight = batch.Rows()
	w.mu.Unlock()

	err := w.insert(ctx, batch)

	w.mu.Lock()
	w.inFlight = 0
	if err != nil {
		// Only ctx cancellation stops insert. Put everything back so a
		// later Flush (or nothing, at shutdown) decides what happens.
		batch.add(w.cur)
		w.cur = batch
		w.refs = append(refs, w.refs...)
		w.flushDone = append(waiters, w.flushDone...)
		w.mu.Unlock()
		return
	}
	w.mu.Unlock()
	for _, r := range refs {
		r.Release()
	}
	for _, d := range waiters {
		close(d)
	}
}

func (w *Writer) insert(ctx context.Context, b Batch) error {
	type job struct {
		table  string
		n      int
		do     func(ctx context.Context, token string) error
		token  string
		newest time.Time // zero for tables that do not feed the freshness gauge
	}
	var jobs []job
	if len(b.Spans) > 0 {
		var newest time.Time
		for i := range b.Spans {
			if b.Spans[i].Timestamp.After(newest) {
				newest = b.Spans[i].Timestamp
			}
		}
		jobs = append(jobs, job{"spans", len(b.Spans), func(c context.Context, tok string) error { return w.store.InsertSpans(c, b.Spans, tok) }, SpanToken(b.Spans), newest})
	}
	if len(b.Logs) > 0 {
		var newest time.Time
		for i := range b.Logs {
			if b.Logs[i].Timestamp.After(newest) {
				newest = b.Logs[i].Timestamp
			}
		}
		jobs = append(jobs, job{"logs", len(b.Logs), func(c context.Context, tok string) error { return w.store.InsertLogs(c, b.Logs, tok) }, LogToken(b.Logs), newest})
	}
	if len(b.Entries) > 0 {
		jobs = append(jobs, job{"entry_spans", len(b.Entries), func(c context.Context, tok string) error { return w.store.InsertEntrySpans(c, b.Entries, tok) }, EntryToken(b.Entries), time.Time{}})
	}
	if len(b.Edges) > 0 {
		jobs = append(jobs, job{"edges_raw", len(b.Edges), func(c context.Context, tok string) error { return w.store.InsertEdges(c, b.Edges, tok) }, EdgeToken(b.Edges), time.Time{}})
	}
	for _, j := range jobs {
		backoff := w.cfg.MinBackoff
		for attempt := 1; ; attempt++ {
			start := w.now()
			err := j.do(ctx, j.token)
			if err == nil {
				w.duration.WithLabelValues(j.table).Observe(w.now().Sub(start).Seconds())
				w.batchRows.WithLabelValues(j.table).Observe(float64(j.n))
				w.recordNewest(j.table, j.newest)
				break
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			w.retries.WithLabelValues(j.table).Inc()
			w.log.WarnContext(ctx, "insert failed, retrying", slog.String("table", j.table), slog.Int("rows", j.n),
				slog.Int("attempt", attempt), slog.Duration("backoff", backoff), slog.Any("err", err))
			jitter := time.Duration(rand.Int64N(int64(backoff)/5 + 1)) //nolint:gosec // G404: jitter, not security
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(backoff + jitter):
			}
			backoff = min(backoff*2, w.cfg.MaxBackoff)
		}
	}
	return nil
}

// recordNewest raises the freshness gauge for table to t, never past now and
// never backwards (an old batch retried late must not make data look stale).
func (w *Writer) recordNewest(table string, t time.Time) {
	if t.IsZero() {
		return
	}
	if now := w.now(); t.After(now) {
		t = now
	}
	if v := float64(t.UnixNano()) / 1e9; v > w.newestSet[table] {
		w.newestSet[table] = v
		w.newest.WithLabelValues(table).Set(v)
	}
}

// Tokens: table name plus a SHA-256 over the rows' identities in order. The
// same batch always gets the same token; ClickHouse drops a block whose
// token it has seen within non_replicated_deduplication_window inserts.

func token(table string, write func(h func(...string))) string {
	sum := sha256.New()
	write(func(parts ...string) {
		for _, p := range parts {
			var n [4]byte
			binary.BigEndian.PutUint32(n[:], uint32(len(p))) //nolint:gosec // G115: lengths fit
			sum.Write(n[:])
			sum.Write([]byte(p))
		}
	})
	return table + ":" + hex.EncodeToString(sum.Sum(nil))
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// SpanToken identifies a spans batch.
func SpanToken(rows []otlp.SpanRow) string {
	return token("spans", func(h func(...string)) {
		for i := range rows {
			h(rows[i].TenantID, rows[i].TraceID, rows[i].SpanID)
		}
	})
}

// LogToken identifies a logs batch.
func LogToken(rows []otlp.LogRow) string {
	return token("logs", func(h func(...string)) {
		for i := range rows {
			r := &rows[i]
			h(r.TenantID, ts(r.Timestamp), r.TraceID, r.SpanID, r.ServiceName, r.Body)
		}
	})
}

// EntryToken identifies an entry_spans batch.
func EntryToken(rows []presample.EntrySpan) string {
	return token("entry_spans", func(h func(...string)) {
		for i := range rows {
			r := &rows[i]
			h(r.TenantID, ts(r.Timestamp), r.ServiceName, r.SpanName)
		}
	})
}

// EdgeToken identifies an edges_raw batch.
func EdgeToken(rows []presample.Edge) string {
	return token("edges_raw", func(h func(...string)) {
		for i := range rows {
			r := &rows[i]
			h(r.TenantID, ts(r.Timestamp), r.ParentService, r.ChildService)
		}
	})
}
