package receiver

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"spanlens/internal/otlp"
	"spanlens/internal/tenancy"
)

// Register adds POST /v1/traces and POST /v1/logs (OTLP/HTTP).
func (c *Core) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/traces", c.httpTraces)
	mux.HandleFunc("POST /v1/logs", c.httpLogs)
}

func (c *Core) httpTraces(w http.ResponseWriter, r *http.Request) {
	c.serveHTTP(w, r, "spans", func(t tenancy.IngestTenant, body []byte, enc otlp.Encoding) (proto.Message, *failure) {
		req, err := otlp.UnmarshalTraces(body, enc)
		if err != nil {
			return nil, &failure{kind: failInvalid, msg: "cannot decode ExportTraceServiceRequest: " + err.Error()}
		}
		res, f := c.exportTraces(r.Context(), t, req)
		if f != nil {
			return nil, f
		}
		resp := &coltracepb.ExportTraceServiceResponse{}
		if res.rejected > 0 {
			resp.PartialSuccess = &coltracepb.ExportTracePartialSuccess{RejectedSpans: int64(res.rejected), ErrorMessage: res.firstError}
		}
		return resp, nil
	})
}

func (c *Core) httpLogs(w http.ResponseWriter, r *http.Request) {
	c.serveHTTP(w, r, "logs", func(t tenancy.IngestTenant, body []byte, enc otlp.Encoding) (proto.Message, *failure) {
		req, err := otlp.UnmarshalLogs(body, enc)
		if err != nil {
			return nil, &failure{kind: failInvalid, msg: "cannot decode ExportLogsServiceRequest: " + err.Error()}
		}
		res, f := c.exportLogs(r.Context(), t, req)
		if f != nil {
			return nil, f
		}
		resp := &collogspb.ExportLogsServiceResponse{}
		if res.rejected > 0 {
			resp.PartialSuccess = &collogspb.ExportLogsPartialSuccess{RejectedLogRecords: int64(res.rejected), ErrorMessage: res.firstError}
		}
		return resp, nil
	})
}

type httpExport func(t tenancy.IngestTenant, body []byte, enc otlp.Encoding) (proto.Message, *failure)

func (c *Core) serveHTTP(w http.ResponseWriter, r *http.Request, signal string, export httpExport) {
	start := time.Now()
	outcome := "ok"
	defer func() {
		c.duration.WithLabelValues("http", signal, outcome).Observe(time.Since(start).Seconds())
	}()

	enc, err := otlp.EncodingFor(r.Header.Get("Content-Type"))
	if err != nil {
		outcome = "invalid"
		writeStatus(w, otlp.EncodingProtobuf, http.StatusUnsupportedMediaType, codes.InvalidArgument, err.Error(), 0)
		return
	}
	t, f := c.authenticate(r.Context(), r.Header.Get("Authorization"))
	if f == nil {
		var body []byte
		body, err = otlp.ReadBody(r.Body, r.Header.Get("Content-Encoding"), t.MaxPayloadBytes)
		switch {
		case errors.Is(err, otlp.ErrTooLarge):
			f = &failure{kind: failTooLarge, msg: "payload exceeds " + strconv.FormatInt(t.MaxPayloadBytes, 10) + " bytes; send smaller batches"}
		case err != nil:
			f = &failure{kind: failInvalid, msg: err.Error()}
		default:
			var resp proto.Message
			resp, f = export(t, body, enc)
			if f == nil {
				b, merr := otlp.Marshal(resp, enc)
				if merr != nil {
					outcome = "error"
					http.Error(w, "encode response", http.StatusInternalServerError)
					return
				}
				w.Header().Set("Content-Type", enc.ContentType())
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(b) //nolint:gosec // G705: protobuf/JSON body with explicit Content-Type, not HTML
				return
			}
		}
	}
	outcome = f.outcome()
	code, grpcCode := httpCode(f.kind)
	writeStatus(w, enc, code, grpcCode, f.msg, f.retryAfter)
}

func httpCode(k failKind) (int, codes.Code) {
	switch k {
	case failUnauthenticated:
		return http.StatusUnauthorized, codes.Unauthenticated
	case failTooLarge:
		return http.StatusRequestEntityTooLarge, codes.ResourceExhausted
	case failInvalid:
		return http.StatusBadRequest, codes.InvalidArgument
	case failQuota:
		return http.StatusTooManyRequests, codes.ResourceExhausted
	default:
		return http.StatusServiceUnavailable, codes.Unavailable
	}
}

// writeStatus sends a google.rpc.Status body, as the OTLP/HTTP spec asks.
// 429 and 503 carry Retry-After, which OTel exporters honour.
func writeStatus(w http.ResponseWriter, enc otlp.Encoding, httpStatus int, code codes.Code, msg string, retryAfter time.Duration) {
	if retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(retryAfter.Seconds()))))
	}
	b, err := otlp.Marshal(&status.Status{Code: int32(code), Message: msg}, enc) //nolint:gosec // G115: gRPC codes are 0-16
	if err != nil {
		http.Error(w, msg, httpStatus)
		return
	}
	w.Header().Set("Content-Type", enc.ContentType())
	w.WriteHeader(httpStatus)
	_, _ = w.Write(b) //nolint:gosec // G705: protobuf/JSON body with explicit Content-Type, not HTML
}
