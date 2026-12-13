// Package kafkax sets up franz-go clients for Redpanda and defines the
// record format shared by ingest (producer) and processor (consumer).
//
// A record's value is an OTLP TracesData or LogsData message (see
// otlp.SplitTraces). Its key is the hex trace ID, so Kafka's default
// murmur2 partitioner puts every span of a trace on the same partition and
// therefore in the same processor's tail sampler. Headers carry the tenant
// and the retention to copy into each row, so the processor needs no
// control-plane lookups.
package kafkax

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"spanlens/internal/otlp"
)

const (
	TopicSpans = "spans.v1"
	TopicLogs  = "logs.v1"

	HeaderTenant    = "sl-tenant"
	HeaderRetention = "sl-retention-days"
)

// ProducerOptions are the settings ingest uses: acknowledged by all in-sync
// replicas, idempotent (franz-go's default), compressed, and bounded so a
// broker outage fails requests within DeliveryTimeout instead of piling up.
func ProducerOptions(brokers []string, deliveryTimeout time.Duration) []kgo.Opt {
	return []kgo.Opt{
		kgo.SeedBrokers(brokers...),
		kgo.RequiredAcks(kgo.AllISRAcks()),
		kgo.ProducerBatchCompression(kgo.ZstdCompression(), kgo.Lz4Compression(), kgo.NoCompression()),
		kgo.ProducerLinger(5 * time.Millisecond),
		kgo.RecordDeliveryTimeout(deliveryTimeout),
		kgo.ProducerBatchMaxBytes(4 << 20),
		kgo.MaxBufferedBytes(256 << 20),
		kgo.ClientID("spanlens-ingest"),
	}
}

// Producer writes ingest batches.
type Producer struct {
	cl *kgo.Client
}

// NewProducer wraps a client created with ProducerOptions.
func NewProducer(cl *kgo.Client) *Producer { return &Producer{cl: cl} }

// Produce writes every batch and returns only when all are acknowledged.
// Ingest replies success only after this returns nil, so it never
// acknowledges data it did not persist.
func (p *Producer) Produce(ctx context.Context, topic, tenantID string, retentionDays uint16, batches []otlp.Batch) error {
	if len(batches) == 0 {
		return nil
	}
	recs := make([]*kgo.Record, len(batches))
	ret := []byte(strconv.Itoa(int(retentionDays)))
	for i, b := range batches {
		r := &kgo.Record{Topic: topic, Value: b.Value, Headers: []kgo.RecordHeader{
			{Key: HeaderTenant, Value: []byte(tenantID)},
			{Key: HeaderRetention, Value: ret},
		}}
		if b.Key != "" {
			r.Key = []byte(b.Key)
		}
		recs[i] = r
	}
	if err := p.cl.ProduceSync(ctx, recs...).FirstErr(); err != nil {
		return fmt.Errorf("produce to %s: %w", topic, err)
	}
	return nil
}

// Ping checks that a broker is reachable (used by /readyz).
func (p *Producer) Ping(ctx context.Context) error { return p.cl.Ping(ctx) }

// ConsumerOptions are the processor's settings: a consumer group with
// manual commits (offsets are committed only after rows are inserted) and
// cooperative rebalancing so unaffected partitions keep flowing.
func ConsumerOptions(brokers []string, group string, topics ...string) []kgo.Opt {
	return []kgo.Opt{
		kgo.SeedBrokers(brokers...),
		kgo.ConsumerGroup(group),
		kgo.ConsumeTopics(topics...),
		kgo.DisableAutoCommit(),
		kgo.Balancers(kgo.CooperativeStickyBalancer()),
		kgo.FetchMaxBytes(32 << 20),
		kgo.FetchMaxWait(250 * time.Millisecond),
		kgo.ClientID("spanlens-processor"),
	}
}

// RecordMeta is the tenant information carried in a record's headers.
type RecordMeta struct {
	TenantID      string
	RetentionDays uint16
}

var ErrMissingHeaders = errors.New("record has no tenant header")

// Meta reads the tenant headers written by Produce.
func Meta(r *kgo.Record) (RecordMeta, error) {
	var m RecordMeta
	for _, h := range r.Headers {
		switch h.Key {
		case HeaderTenant:
			m.TenantID = string(h.Value)
		case HeaderRetention:
			n, err := strconv.ParseUint(string(h.Value), 10, 16)
			if err != nil {
				return m, fmt.Errorf("bad %s header: %w", HeaderRetention, err)
			}
			m.RetentionDays = uint16(n)
		}
	}
	if m.TenantID == "" {
		return m, ErrMissingHeaders
	}
	if m.RetentionDays == 0 {
		m.RetentionDays = 7
	}
	return m, nil
}
