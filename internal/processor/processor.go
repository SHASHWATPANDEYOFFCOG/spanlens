// Package processor consumes the spans and logs topics, tail-samples traces
// and writes rows to ClickHouse through the batch writer, committing Kafka
// offsets only for records whose rows are stored (or deliberately dropped).
//
// Kafka primer: a consumer group shares a topic's partitions among its
// members; each partition is read by exactly one member at a time. The group
// stores a "committed offset" per partition, the position a member resumes
// from after a restart or rebalance. Committing late (after the insert)
// means a crash replays some records instead of losing them: at-least-once.
package processor

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"

	"spanlens/internal/kafkax"
	"spanlens/internal/offsets"
	"spanlens/internal/otlp"
	"spanlens/internal/presample"
	"spanlens/internal/sampler"
	"spanlens/internal/writer"
)

// Config tunes the processor.
type Config struct {
	Brokers        []string
	Group          string
	Sampler        sampler.Config
	Writer         writer.Config
	MaxBufferRows  int           // pause fetching above this many queued rows
	CommitInterval time.Duration // default 1 s
	PollRecords    int           // records handled per loop iteration (default 10,000)
	ShutdownWait   time.Duration // max time to flush on SIGTERM or revoke (default 30 s)
}

// Processor is one consumer group member.
type Processor struct {
	cfg    Config
	cl     *kgo.Client
	w      *writer.Writer
	s      *sampler.Sampler
	tr     *offsets.Tracker
	log    *slog.Logger
	now    func() time.Time
	topics []string

	mu     sync.Mutex // guards s; rebalance callbacks also take it
	paused bool

	records   *prometheus.CounterVec
	decisions *prometheus.CounterVec
	forced    prometheus.Counter
	dropped   prometheus.Counter
	buffered  prometheus.Gauge
	lag       *prometheus.GaugeVec
	commits   *prometheus.CounterVec
	pausedG   prometheus.Gauge
}

// New creates the processor and its Kafka client. extra options (tests)
// are appended to the consumer options.
func New(cfg Config, store writer.Store, policy func(string) sampler.Policy, log *slog.Logger, reg prometheus.Registerer, extra ...kgo.Opt) (*Processor, error) {
	if cfg.CommitInterval <= 0 {
		cfg.CommitInterval = time.Second
	}
	if cfg.PollRecords <= 0 {
		cfg.PollRecords = 10000
	}
	if cfg.ShutdownWait <= 0 {
		cfg.ShutdownWait = 30 * time.Second
	}
	if reg == nil {
		reg = prometheus.NewRegistry()
	}
	p := &Processor{
		cfg:    cfg,
		w:      writer.New(store, cfg.Writer, log, reg),
		s:      sampler.New(cfg.Sampler, policy),
		tr:     offsets.New(),
		log:    log,
		now:    time.Now,
		topics: []string{kafkax.TopicSpans, kafkax.TopicLogs},
		records: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "spanlens_processor_records_total",
			Help: "Kafka records consumed, by topic and result (ok, bad_header, bad_payload).",
		}, []string{"topic", "result"}),
		decisions: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "spanlens_sampler_decisions_total",
			Help: "Trace sampling decisions by reason (error, slow, probabilistic, dropped, forced).",
		}, []string{"reason"}),
		forced: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "spanlens_sampler_forced_decisions_total",
			Help: "Decisions taken early because the trace or buffer hit a memory limit.",
		}),
		dropped: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "spanlens_sampler_spans_dropped_total",
			Help: "Spans discarded: of dropped traces, late spans of dropped traces, or over the per-trace cap.",
		}),
		buffered: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "spanlens_sampler_traces_buffered",
			Help: "Traces waiting for a sampling decision.",
		}),
		lag: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "spanlens_processor_consumer_lag",
			Help: "Records between the last fetched offset and the partition high watermark.",
		}, []string{"topic", "partition"}),
		commits: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "spanlens_processor_commits_total",
			Help: "Offset commits by result.",
		}, []string{"result"}),
		pausedG: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "spanlens_processor_fetch_paused",
			Help: "1 while fetching is paused because the writer buffer is full.",
		}),
	}
	reg.MustRegister(p.records, p.decisions, p.forced, p.dropped, p.buffered, p.lag, p.commits, p.pausedG)

	opts := kafkax.ConsumerOptions(cfg.Brokers, cfg.Group, p.topics...)
	opts = append(opts,
		kgo.BlockRebalanceOnPoll(),
		kgo.OnPartitionsRevoked(p.onRevoked),
		kgo.OnPartitionsLost(p.onLost),
	)
	opts = append(opts, extra...)
	cl, err := kgo.NewClient(opts...)
	if err != nil {
		return nil, err
	}
	p.cl = cl
	return p, nil
}

// Ping checks the Kafka connection (readiness).
func (p *Processor) Ping(ctx context.Context) error { return p.cl.Ping(ctx) }

// Run consumes until ctx ends, then decides every buffered trace, flushes,
// commits and leaves the group.
func (p *Processor) Run(ctx context.Context) error {
	wctx, wcancel := context.WithCancel(context.Background())
	defer wcancel() // the writer outlives ctx so shutdown can still flush
	go p.w.Run(wctx)

	lastCommit := p.now()
	for ctx.Err() == nil {
		p.backpressure()
		pctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
		fs := p.cl.PollRecords(pctx, p.cfg.PollRecords)
		cancel()
		if fs.IsClientClosed() {
			break
		}
		fs.EachError(func(topic string, part int32, err error) {
			if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
				p.log.Warn("fetch error", "topic", topic, "partition", part, "err", err)
			}
		})

		// Between PollRecords and AllowRebalance no rebalance callback can
		// run (BlockRebalanceOnPoll), so the commit below can never cover a
		// partition this member no longer owns.
		p.mu.Lock()
		now := p.now()
		fs.EachPartition(func(fp kgo.FetchTopicPartition) {
			for _, r := range fp.Records {
				p.handle(now, r)
			}
			if n := len(fp.Records); n > 0 {
				lag := fp.HighWatermark - (fp.Records[n-1].Offset + 1)
				p.lag.WithLabelValues(fp.Topic, strconv.Itoa(int(fp.Partition))).Set(float64(max(lag, 0)))
			}
		})
		p.apply(p.s.Tick(now))
		p.buffered.Set(float64(p.s.Stats().BufferedTraces))
		p.mu.Unlock()

		if now.Sub(lastCommit) >= p.cfg.CommitInterval {
			p.commit(ctx)
			lastCommit = now
		}
		p.cl.AllowRebalance()
	}
	return p.shutdown()
}

// handle turns one record into writer rows or sampler input.
func (p *Processor) handle(now time.Time, r *kgo.Record) {
	ref := p.tr.Track(r.Topic, r.Partition, r.Offset, r.LeaderEpoch)
	defer ref.Release() // the creator's hold; writer and sampler hold their own

	meta, err := kafkax.Meta(r)
	if err != nil {
		p.records.WithLabelValues(r.Topic, "bad_header").Inc()
		return
	}
	rc := otlp.RowContext{TenantID: meta.TenantID, RetentionDays: meta.RetentionDays}
	switch r.Topic {
	case kafkax.TopicSpans:
		data, err := otlp.DecodeTraces(r.Value)
		if err != nil {
			p.records.WithLabelValues(r.Topic, "bad_payload").Inc()
			return
		}
		rows, _ := otlp.SpanRows(data, rc) // validated at ingest
		res := p.s.Add(now, sampler.PartitionID{Topic: r.Topic, Partition: r.Partition}, rows, ref)
		if res.Held {
			ref.Hold() // released when the trace's decision is applied
		}
		// Entry spans feed RED metrics for all traffic, before sampling.
		p.w.Add(writer.Batch{Spans: res.Write, Entries: presample.Entries(rows)}, ref)
		p.dropped.Add(float64(res.Dropped))
		p.apply(res.Forced)
	case kafkax.TopicLogs:
		data, err := otlp.DecodeLogs(r.Value)
		if err != nil {
			p.records.WithLabelValues(r.Topic, "bad_payload").Inc()
			return
		}
		rows, _ := otlp.LogRows(data, rc)
		p.w.Add(writer.Batch{Logs: rows}, ref)
	default:
		p.records.WithLabelValues(r.Topic, "bad_topic").Inc()
		return
	}
	p.records.WithLabelValues(r.Topic, "ok").Inc()
}

// refs ties several sampler refs to one writer batch.
type refs []sampler.Ref

func (rs refs) Hold() {
	for _, r := range rs {
		r.Hold()
	}
}

func (rs refs) Release() {
	for _, r := range rs {
		r.Release()
	}
}

// apply hands decided traces to the writer. Edges count all traffic, so they
// are written for dropped traces too.
func (p *Processor) apply(ds []sampler.Decision) {
	for _, d := range ds {
		reason := string(d.Reason)
		if d.Forced {
			reason = "forced"
			p.forced.Inc()
		}
		p.decisions.WithLabelValues(reason).Inc()
		b := writer.Batch{Edges: d.Edges}
		if d.Keep {
			b.Spans = d.Spans
		}
		p.w.Add(b, refs(d.Refs))
		refs(d.Refs).Release() // the sampler's holds
	}
}

func (p *Processor) backpressure() {
	n := p.w.Buffered()
	switch {
	case !p.paused && n >= p.cfg.MaxBufferRows:
		p.cl.PauseFetchTopics(p.topics...)
		p.paused = true
		p.pausedG.Set(1)
		p.log.Warn("writer buffer full; pausing fetches", "rows", n)
	case p.paused && n < p.cfg.MaxBufferRows/2:
		p.cl.ResumeFetchTopics(p.topics...)
		p.paused = false
		p.pausedG.Set(0)
		p.log.Info("writer buffer drained; resuming fetches", "rows", n)
	}
}

// commit stores the offsets of every record that is fully done.
func (p *Processor) commit(ctx context.Context) {
	offs := p.tr.Committable()
	if len(offs) == 0 {
		return
	}
	p.cl.CommitOffsetsSync(ctx, offs, func(_ *kgo.Client, _ *kmsg.OffsetCommitRequest, resp *kmsg.OffsetCommitResponse, err error) {
		if err == nil && resp != nil {
			// Request-level success can still carry per-partition errors.
		partitions:
			for _, t := range resp.Topics {
				for _, pt := range t.Partitions {
					if err = kerr.ErrorForCode(pt.ErrorCode); err != nil {
						break partitions
					}
				}
			}
		}
		if err != nil {
			p.commits.WithLabelValues("error").Inc()
			if ctx.Err() == nil {
				p.log.Warn("offset commit failed; records after the last commit will be re-read", "err", err)
			}
			return
		}
		p.commits.WithLabelValues("ok").Inc()
	})
}

// onRevoked: decide every buffered trace from the revoked partitions, flush
// them, commit, and only then let the partitions go (ADR-003).
func (p *Processor) onRevoked(ctx context.Context, cl *kgo.Client, revoked map[string][]int32) {
	p.release(ctx, revoked, true)
}

// onLost: the partitions already belong to someone else, so committing is
// pointless; flush what is decided and forget them (the new owner re-reads).
func (p *Processor) onLost(ctx context.Context, cl *kgo.Client, lost map[string][]int32) {
	p.release(ctx, lost, false)
}

func (p *Processor) release(ctx context.Context, parts map[string][]int32, commit bool) {
	p.mu.Lock()
	now := p.now()
	for topic, ps := range parts {
		for _, part := range ps {
			p.apply(p.s.DecidePartition(now, sampler.PartitionID{Topic: topic, Partition: part}))
		}
	}
	p.mu.Unlock()

	fctx, cancel := context.WithTimeout(ctx, p.cfg.ShutdownWait)
	defer cancel()
	if err := p.w.Flush(fctx); err != nil {
		p.log.Error("flush on partition revoke did not finish; the next owner re-reads uncommitted records", "err", err)
	} else if commit {
		p.commit(fctx)
	}
	for topic, ps := range parts {
		for _, part := range ps {
			p.tr.Forget(topic, part)
			p.lag.DeleteLabelValues(topic, strconv.Itoa(int(part)))
		}
	}
}

func (p *Processor) shutdown() error {
	p.mu.Lock()
	p.apply(p.s.DecideAll(p.now()))
	p.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), p.cfg.ShutdownWait)
	defer cancel()
	err := p.w.Flush(ctx)
	if err == nil {
		p.commit(ctx)
	} else {
		p.log.Error("final flush did not finish; uncommitted records will be re-read", "err", err)
	}
	p.cl.Close() // leaves the group; revoke callbacks find nothing left
	return err
}
