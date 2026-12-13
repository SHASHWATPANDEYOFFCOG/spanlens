package receiver

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
	"github.com/twmb/franz-go/pkg/kfake"
	"github.com/twmb/franz-go/pkg/kgo"
	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	grpcstatus "google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"

	"spanlens/internal/kafkax"
	"spanlens/internal/otlp"
	"spanlens/internal/quota"
	"spanlens/internal/tenancy"
)

const goodKey = "Bearer sl_ingest_0a0b0c0d_" + "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934c" // gitleaks:allow (test fixture)

type fakeResolver struct{ tenant tenancy.IngestTenant }

func (f fakeResolver) Resolve(_ context.Context, h string) (tenancy.IngestTenant, error) {
	if h != goodKey && h != strings.ToLower(goodKey[:6])+goodKey[6:] {
		return tenancy.IngestTenant{}, tenancy.ErrBadIngestKey
	}
	return f.tenant, nil
}

type failingProducer struct{}

func (failingProducer) Produce(context.Context, string, string, uint16, []otlp.Batch) error {
	return errors.New("broker down")
}

type env struct {
	core    *Core
	cluster *kfake.Cluster
	http    *httptest.Server
	grpc    *grpc.ClientConn
}

func newEnv(t *testing.T, tenant tenancy.IngestTenant, prod Producer) *env {
	t.Helper()
	cluster, err := kfake.NewCluster(kfake.NumBrokers(1), kfake.SeedTopics(3, kafkax.TopicSpans, kafkax.TopicLogs))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cluster.Close)
	if prod == nil {
		cl, err := kgo.NewClient(kafkax.ProducerOptions(cluster.ListenAddrs(), 5*time.Second)...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(cl.Close)
		prod = kafkax.NewProducer(cl)
	}
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	core := NewCore(fakeResolver{tenant}, quota.NewLimiter(rdb, log, nil), prod, otlp.DefaultRedactor(), log, prometheus.NewRegistry())

	mux := http.NewServeMux()
	core.Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	lis := bufconn.Listen(1 << 20)
	gs := grpc.NewServer(grpc.MaxRecvMsgSize(MaxGRPCMessageBytes))
	core.RegisterGRPC(gs)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return &env{core: core, cluster: cluster, http: srv, grpc: conn}
}

var defaultTenant = tenancy.IngestTenant{ID: "tenant-1", SpansPerSec: 1000, LogsPerSec: 1000, MaxPayloadBytes: 1 << 20, TracesDays: 7, LogsDays: 3}

func traceReq(traces ...byte) *coltracepb.ExportTraceServiceRequest {
	var spans []*tracepb.Span
	for i, tb := range traces {
		spans = append(spans, &tracepb.Span{
			TraceId: bytes.Repeat([]byte{tb}, 16), SpanId: bytes.Repeat([]byte{byte(i + 1)}, 8), Name: "GET /",
			StartTimeUnixNano: 1_000, EndTimeUnixNano: 2_000,
			Attributes: []*commonpb.KeyValue{{Key: "http.request.header.authorization", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "Bearer leaked"}}}},
		})
	}
	return &coltracepb.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{{
		Resource:   &resourcepb.Resource{Attributes: []*commonpb.KeyValue{{Key: "service.name", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "checkout"}}}}},
		ScopeSpans: []*tracepb.ScopeSpans{{Spans: spans}},
	}}}
}

// reply is an HTTP response already read and closed.
type reply struct {
	StatusCode int
	Header     http.Header
	Body       []byte
}

func (e *env) post(t *testing.T, path, contentType, auth string, body []byte, gz bool) reply {
	t.Helper()
	if gz {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, _ = zw.Write(body)
		_ = zw.Close()
		body = buf.Bytes()
	}
	req, _ := http.NewRequest(http.MethodPost, e.http.URL+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	if gz {
		req.Header.Set("Content-Encoding", "gzip")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return reply{StatusCode: resp.StatusCode, Header: resp.Header, Body: raw}
}

func (e *env) consumeAll(t *testing.T, topic string, n int) []*kgo.Record {
	t.Helper()
	cl, err := kgo.NewClient(kgo.SeedBrokers(e.cluster.ListenAddrs()...), kgo.ConsumeTopics(topic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var recs []*kgo.Record
	for len(recs) < n {
		f := cl.PollFetches(ctx)
		if ctx.Err() != nil {
			t.Fatalf("got %d records, want %d", len(recs), n)
		}
		recs = append(recs, f.Records()...)
	}
	return recs
}

func TestHTTPTracesProtobufWithPartialSuccess(t *testing.T) {
	e := newEnv(t, defaultTenant, nil)
	req := traceReq(0x0a, 0x0b, 0x0a)
	req.ResourceSpans[0].ScopeSpans[0].Spans = append(req.ResourceSpans[0].ScopeSpans[0].Spans, &tracepb.Span{TraceId: make([]byte, 16), SpanId: []byte{1}, Name: "bad"})
	body, _ := proto.Marshal(req)

	resp := e.post(t, "/v1/traces", "application/x-protobuf", goodKey, body, true)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/x-protobuf" {
		t.Fatalf("status %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	raw := resp.Body
	var out coltracepb.ExportTraceServiceResponse
	if err := proto.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.GetPartialSuccess().GetRejectedSpans() != 1 || out.GetPartialSuccess().GetErrorMessage() == "" {
		t.Fatalf("partial success %+v", out.GetPartialSuccess())
	}

	recs := e.consumeAll(t, kafkax.TopicSpans, 2) // two traces -> two records
	keys := map[string]int{}
	partitionOf := map[string]int32{}
	for _, r := range recs {
		meta, err := kafkax.Meta(r)
		if err != nil || meta.TenantID != "tenant-1" || meta.RetentionDays != 7 {
			t.Fatalf("meta %+v %v", meta, err)
		}
		if bytes.Contains(r.Value, []byte("Bearer leaked")) {
			t.Fatal("authorization header reached Kafka")
		}
		rs, _ := otlp.DecodeTraces(r.Value)
		keys[string(r.Key)] = len(rs[0].ScopeSpans[0].Spans)
		partitionOf[string(r.Key)] = r.Partition
	}
	if keys[strings.Repeat("0a", 16)] != 2 || keys[strings.Repeat("0b", 16)] != 1 {
		t.Fatalf("records by trace key: %v", keys)
	}
}

func TestHTTPJSONLogs(t *testing.T) {
	e := newEnv(t, defaultTenant, nil)
	body := `{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"inventory"}}]},
	  "scopeLogs":[{"logRecords":[{"traceId":"5b8efff798038103d269b633813fc60c","severityNumber":17,"body":{"stringValue":"card 4111 1111 1111 1111 declined"}}]}]}]}`
	resp := e.post(t, "/v1/logs", "application/json", goodKey, []byte(body), false)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("status %d", resp.StatusCode)
	}
	recs := e.consumeAll(t, kafkax.TopicLogs, 1)
	rows, _ := otlp.LogRows(mustDecodeLogs(t, recs[0].Value), otlp.RowContext{})
	if string(recs[0].Key) != "5b8efff798038103d269b633813fc60c" || rows[0].Body != "card **** **** **** 1111 declined" {
		t.Fatalf("key %s body %q", recs[0].Key, rows[0].Body)
	}
	if meta, _ := kafkax.Meta(recs[0]); meta.RetentionDays != 3 {
		t.Fatalf("logs retention %d", meta.RetentionDays)
	}
}

func mustDecodeLogs(t *testing.T, b []byte) []*logspb.ResourceLogs {
	t.Helper()
	d, err := otlp.DecodeLogs(b)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func decodeStatus(t *testing.T, resp reply) *status.Status {
	t.Helper()
	raw := resp.Body
	var st status.Status
	if err := proto.Unmarshal(raw, &st); err != nil {
		t.Fatalf("body is not a google.rpc.Status: %v", err)
	}
	return &st
}

func TestHTTPFailures(t *testing.T) {
	body, _ := proto.Marshal(traceReq(0x0a))

	t.Run("no key", func(t *testing.T) {
		e := newEnv(t, defaultTenant, nil)
		resp := e.post(t, "/v1/traces", "application/x-protobuf", "", body, false)
		if resp.StatusCode != http.StatusUnauthorized || decodeStatus(t, resp).Code != int32(codes.Unauthenticated) {
			t.Fatalf("status %d", resp.StatusCode)
		}
	})
	t.Run("wrong content type", func(t *testing.T) {
		e := newEnv(t, defaultTenant, nil)
		if resp := e.post(t, "/v1/traces", "text/plain", goodKey, body, false); resp.StatusCode != http.StatusUnsupportedMediaType {
			t.Fatalf("status %d", resp.StatusCode)
		}
	})
	t.Run("garbage", func(t *testing.T) {
		e := newEnv(t, defaultTenant, nil)
		if resp := e.post(t, "/v1/traces", "application/x-protobuf", goodKey, []byte{0xff, 0xff, 0xff}, false); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status %d", resp.StatusCode)
		}
	})
	t.Run("too large", func(t *testing.T) {
		small := defaultTenant
		small.MaxPayloadBytes = 16
		e := newEnv(t, small, nil)
		resp := e.post(t, "/v1/traces", "application/x-protobuf", goodKey, body, false)
		if resp.StatusCode != http.StatusRequestEntityTooLarge || decodeStatus(t, resp).Code != int32(codes.ResourceExhausted) {
			t.Fatalf("status %d", resp.StatusCode)
		}
	})
	t.Run("quota", func(t *testing.T) {
		tiny := defaultTenant
		tiny.SpansPerSec = 1
		e := newEnv(t, tiny, nil)
		if resp := e.post(t, "/v1/traces", "application/x-protobuf", goodKey, body, false); resp.StatusCode != http.StatusOK {
			t.Fatalf("first request %d", resp.StatusCode)
		}
		resp := e.post(t, "/v1/traces", "application/x-protobuf", goodKey, body, false)
		if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
			t.Fatalf("status %d retry-after %q", resp.StatusCode, resp.Header.Get("Retry-After"))
		}
	})
	t.Run("broker down", func(t *testing.T) {
		e := newEnv(t, defaultTenant, failingProducer{})
		resp := e.post(t, "/v1/traces", "application/x-protobuf", goodKey, body, false)
		if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") != "1" {
			t.Fatalf("status %d", resp.StatusCode)
		}
	})
}

func TestGRPC(t *testing.T) {
	e := newEnv(t, defaultTenant, nil)
	traces := coltracepb.NewTraceServiceClient(e.grpc)
	authed := metadata.AppendToOutgoingContext(context.Background(), "authorization", strings.ToLower(goodKey[:6])+goodKey[6:])

	resp, err := traces.Export(authed, traceReq(0x0c))
	if err != nil || resp.GetPartialSuccess() != nil {
		t.Fatalf("export: %v %v", resp, err)
	}
	if recs := e.consumeAll(t, kafkax.TopicSpans, 1); string(recs[0].Key) != strings.Repeat("0c", 16) {
		t.Fatalf("key %s", recs[0].Key)
	}

	if _, err := traces.Export(context.Background(), traceReq(0x0c)); grpcCodeFor(err) != codes.Unauthenticated {
		t.Fatalf("no key: %v", err)
	}

	logs := collogspb.NewLogsServiceClient(e.grpc)
	if _, err := logs.Export(authed, &collogspb.ExportLogsServiceRequest{ResourceLogs: []*logspb.ResourceLogs{{ScopeLogs: []*logspb.ScopeLogs{{LogRecords: []*logspb.LogRecord{{Body: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "x"}}}}}}}}}); err != nil {
		t.Fatalf("logs export: %v", err)
	}
}

func TestGRPCQuotaCarriesRetryInfo(t *testing.T) {
	tiny := defaultTenant
	tiny.SpansPerSec = 1
	e := newEnv(t, tiny, nil)
	traces := coltracepb.NewTraceServiceClient(e.grpc)
	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", goodKey)
	if _, err := traces.Export(ctx, traceReq(0x0d)); err != nil {
		t.Fatal(err)
	}
	_, err := traces.Export(ctx, traceReq(0x0d))
	st, _ := grpcstatus.FromError(err)
	if st.Code() != codes.ResourceExhausted {
		t.Fatalf("code %v", st.Code())
	}
	var found bool
	for _, d := range st.Details() {
		if ri, ok := d.(*errdetails.RetryInfo); ok && ri.GetRetryDelay().AsDuration() >= time.Second {
			found = true
		}
	}
	if !found {
		t.Fatal("RESOURCE_EXHAUSTED without RetryInfo")
	}
}

func TestGRPCTooLarge(t *testing.T) {
	small := defaultTenant
	small.MaxPayloadBytes = 16
	e := newEnv(t, small, nil)
	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", goodKey)
	_, err := coltracepb.NewTraceServiceClient(e.grpc).Export(ctx, traceReq(0x0a))
	if grpcCodeFor(err) != codes.ResourceExhausted {
		t.Fatalf("code %v", grpcCodeFor(err))
	}
}

// The Collector's OTLP/gRPC exporter and many SDKs send gzip by default.
// The test names the codec as a string instead of importing grpc's gzip
// package, so it passes only if the receiver package itself registers it.
func TestGRPCAcceptsGzip(t *testing.T) {
	e := newEnv(t, defaultTenant, nil)
	traces := coltracepb.NewTraceServiceClient(e.grpc)
	authed := metadata.AppendToOutgoingContext(context.Background(), "authorization", goodKey)
	if _, err := traces.Export(authed, traceReq(0x0d), grpc.UseCompressor("gzip")); err != nil {
		t.Fatalf("gzip export: %v", err)
	}
}
