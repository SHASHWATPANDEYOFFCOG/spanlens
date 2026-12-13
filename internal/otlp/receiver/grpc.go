package receiver

import (
	"context"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	_ "google.golang.org/grpc/encoding/gzip" // OTLP exporters send gzip by default; grpc-go caps the decompressed size at MaxRecvMsgSize
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"spanlens/internal/tenancy"
)

// MaxGRPCMessageBytes is the hard cap for any gRPC export. Each tenant's
// smaller max_payload_bytes is enforced after decoding.
const MaxGRPCMessageBytes = 64 << 20

// RegisterGRPC adds the OTLP trace and logs services to s.
func (c *Core) RegisterGRPC(s *grpc.Server) {
	coltracepb.RegisterTraceServiceServer(s, traceService{c: c})
	collogspb.RegisterLogsServiceServer(s, logsService{c: c})
}

type traceService struct {
	c *Core
	coltracepb.UnimplementedTraceServiceServer
}

func (s traceService) Export(ctx context.Context, req *coltracepb.ExportTraceServiceRequest) (*coltracepb.ExportTraceServiceResponse, error) {
	start := time.Now()
	t, f := s.c.grpcAuth(ctx, req)
	var res result
	if f == nil {
		res, f = s.c.exportTraces(ctx, t, req)
	}
	s.c.observeGRPC("spans", start, f)
	if f != nil {
		return nil, grpcError(f)
	}
	resp := &coltracepb.ExportTraceServiceResponse{}
	if res.rejected > 0 {
		resp.PartialSuccess = &coltracepb.ExportTracePartialSuccess{RejectedSpans: int64(res.rejected), ErrorMessage: res.firstError}
	}
	return resp, nil
}

type logsService struct {
	c *Core
	collogspb.UnimplementedLogsServiceServer
}

func (s logsService) Export(ctx context.Context, req *collogspb.ExportLogsServiceRequest) (*collogspb.ExportLogsServiceResponse, error) {
	start := time.Now()
	t, f := s.c.grpcAuth(ctx, req)
	var res result
	if f == nil {
		res, f = s.c.exportLogs(ctx, t, req)
	}
	s.c.observeGRPC("logs", start, f)
	if f != nil {
		return nil, grpcError(f)
	}
	resp := &collogspb.ExportLogsServiceResponse{}
	if res.rejected > 0 {
		resp.PartialSuccess = &collogspb.ExportLogsPartialSuccess{RejectedLogRecords: int64(res.rejected), ErrorMessage: res.firstError}
	}
	return resp, nil
}

func (c *Core) grpcAuth(ctx context.Context, req proto.Message) (tenancy.IngestTenant, *failure) {
	md, _ := metadata.FromIncomingContext(ctx)
	var header string
	if v := md.Get("authorization"); len(v) > 0 {
		header = v[0]
	}
	t, f := c.authenticate(ctx, header)
	if f != nil {
		return t, f
	}
	if int64(proto.Size(req)) > t.MaxPayloadBytes {
		return t, &failure{kind: failTooLarge, msg: "payload exceeds the tenant's max_payload_bytes; send smaller batches"}
	}
	return t, nil
}

func (c *Core) observeGRPC(signal string, start time.Time, f *failure) {
	outcome := "ok"
	if f != nil {
		outcome = f.outcome()
	}
	c.duration.WithLabelValues("grpc", signal, outcome).Observe(time.Since(start).Seconds())
}

// grpcError maps a failure to a status. RESOURCE_EXHAUSTED from a quota
// carries RetryInfo, which OTel exporters treat as retryable with that delay.
func grpcError(f *failure) error {
	_, code := httpCode(f.kind)
	st := status.New(code, f.msg)
	if f.retryAfter > 0 && (f.kind == failQuota || f.kind == failUnavailable) {
		if withInfo, err := st.WithDetails(&errdetails.RetryInfo{RetryDelay: durationpb.New(f.retryAfter)}); err == nil {
			st = withInfo
		}
	}
	return st.Err()
}

// grpcCodeFor is exported for tests.
func grpcCodeFor(err error) codes.Code { return status.Code(err) }
