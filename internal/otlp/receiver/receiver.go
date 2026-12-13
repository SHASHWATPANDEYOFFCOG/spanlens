// Package receiver implements the OTLP/HTTP and OTLP/gRPC endpoints that
// ingest exposes: authenticate the ingest key, enforce the tenant's payload
// limit and quota, validate and redact, then produce to Redpanda.
package receiver

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"

	"spanlens/internal/kafkax"
	"spanlens/internal/otlp"
	"spanlens/internal/quota"
	"spanlens/internal/tenancy"
)

// Resolver authenticates an Authorization value.
type Resolver interface {
	Resolve(ctx context.Context, header string) (tenancy.IngestTenant, error)
}

// Limiter enforces per-tenant rates.
type Limiter interface {
	Allow(ctx context.Context, tenantID string, signal quota.Signal, ratePerSec, n int) quota.Decision
}

// Producer persists batches.
type Producer interface {
	Produce(ctx context.Context, topic, tenantID string, retentionDays uint16, batches []otlp.Batch) error
}

// Core holds what both protocols share.
type Core struct {
	resolver Resolver
	limiter  Limiter
	producer Producer
	redactor *otlp.Redactor
	log      *slog.Logger

	items    *prometheus.CounterVec
	duration *prometheus.HistogramVec
}

// NewCore registers spanlens_ingest_spans_total{signal,result} and
// spanlens_ingest_request_duration_seconds{protocol,signal,outcome}. There is
// deliberately no tenant label: tenant counts are unbounded.
func NewCore(res Resolver, lim Limiter, prod Producer, red *otlp.Redactor, log *slog.Logger, reg prometheus.Registerer) *Core {
	c := &Core{
		resolver: res, limiter: lim, producer: prod, redactor: red, log: log,
		items: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "spanlens_ingest_spans_total",
			Help: "Spans and log records received, by signal and result (accepted, invalid, quota, unavailable).",
		}, []string{"signal", "result"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "spanlens_ingest_request_duration_seconds",
			Help:    "OTLP export request latency.",
			Buckets: []float64{.001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
		}, []string{"protocol", "signal", "outcome"}),
	}
	if reg != nil {
		reg.MustRegister(c.items, c.duration)
	}
	return c
}

// failure is a rejected export, mapped to an HTTP status or gRPC code.
type failure struct {
	kind       failKind
	msg        string
	retryAfter time.Duration
}

type failKind int

const (
	failUnauthenticated failKind = iota + 1
	failTooLarge
	failInvalid
	failQuota
	failUnavailable
)

func (f *failure) Error() string { return f.msg }

func (f *failure) outcome() string {
	switch f.kind {
	case failUnauthenticated:
		return "unauthenticated"
	case failTooLarge:
		return "too_large"
	case failInvalid:
		return "invalid"
	case failQuota:
		return "quota"
	default:
		return "unavailable"
	}
}

func (c *Core) authenticate(ctx context.Context, header string) (tenancy.IngestTenant, *failure) {
	t, err := c.resolver.Resolve(ctx, header)
	if errors.Is(err, tenancy.ErrBadIngestKey) {
		return t, &failure{kind: failUnauthenticated, msg: "missing or invalid ingest key; send Authorization: Bearer sl_ingest_..."}
	}
	if err != nil {
		c.log.ErrorContext(ctx, "resolve ingest key", slog.Any("err", err))
		return t, &failure{kind: failUnavailable, msg: "authentication backend unavailable, retry later", retryAfter: time.Second}
	}
	return t, nil
}

// result is a successful export.
type result struct {
	rejected   int
	firstError string
}

func (c *Core) exportTraces(ctx context.Context, t tenancy.IngestTenant, req *coltracepb.ExportTraceServiceRequest) (result, *failure) {
	split, err := otlp.SplitTraces(req.GetResourceSpans(), c.redactor)
	if err != nil {
		return result{}, &failure{kind: failInvalid, msg: err.Error()}
	}
	return c.produce(ctx, t, "spans", quota.Spans, t.SpansPerSec, kafkax.TopicSpans, t.TracesDays, split)
}

func (c *Core) exportLogs(ctx context.Context, t tenancy.IngestTenant, req *collogspb.ExportLogsServiceRequest) (result, *failure) {
	split, err := otlp.SplitLogs(req.GetResourceLogs(), c.redactor)
	if err != nil {
		return result{}, &failure{kind: failInvalid, msg: err.Error()}
	}
	return c.produce(ctx, t, "logs", quota.Logs, t.LogsPerSec, kafkax.TopicLogs, t.LogsDays, split)
}

func (c *Core) produce(ctx context.Context, t tenancy.IngestTenant, signal string, qs quota.Signal, rate int, topic string, retention uint16, split otlp.SplitResult) (result, *failure) {
	if split.Rejected > 0 {
		c.items.WithLabelValues(signal, "invalid").Add(float64(split.Rejected))
	}
	res := result{rejected: split.Rejected, firstError: split.FirstError}
	if split.Accepted == 0 {
		return res, nil
	}
	if d := c.limiter.Allow(ctx, t.ID, qs, rate, split.Accepted); !d.Allowed {
		c.items.WithLabelValues(signal, "quota").Add(float64(split.Accepted))
		return result{}, &failure{kind: failQuota, msg: "tenant " + signal + " quota exceeded", retryAfter: d.RetryAfter}
	}
	if err := c.producer.Produce(ctx, topic, t.ID, retention, split.Batches); err != nil {
		c.items.WithLabelValues(signal, "unavailable").Add(float64(split.Accepted))
		c.log.ErrorContext(ctx, "produce failed", slog.String("signal", signal), slog.Any("err", err))
		return result{}, &failure{kind: failUnavailable, msg: "storage buffer unavailable, retry later", retryAfter: time.Second}
	}
	c.items.WithLabelValues(signal, "accepted").Add(float64(split.Accepted))
	return res, nil
}
