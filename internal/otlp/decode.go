package otlp

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"strings"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// Encoding is the wire format of an OTLP/HTTP request.
type Encoding int

const (
	EncodingProtobuf Encoding = iota
	EncodingJSON
)

// ContentType returns the MIME type for responses in this encoding.
func (e Encoding) ContentType() string {
	if e == EncodingJSON {
		return "application/json"
	}
	return "application/x-protobuf"
}

var (
	ErrUnsupportedMediaType = errors.New("content type must be application/x-protobuf or application/json")
	ErrUnsupportedEncoding  = errors.New("content encoding must be gzip or identity")
	ErrTooLarge             = errors.New("payload exceeds the tenant's max_payload_bytes")
)

// EncodingFor parses a Content-Type header.
func EncodingFor(contentType string) (Encoding, error) {
	mt, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return 0, ErrUnsupportedMediaType
	}
	switch mt {
	case "application/x-protobuf", "application/protobuf":
		return EncodingProtobuf, nil
	case "application/json":
		return EncodingJSON, nil
	default:
		return 0, ErrUnsupportedMediaType
	}
}

// ReadBody reads a possibly gzip-compressed body, failing with ErrTooLarge
// when either the compressed or the decompressed size exceeds limit, so a
// small gzip bomb cannot expand without bound.
func ReadBody(r io.Reader, contentEncoding string, limit int64) ([]byte, error) {
	raw, err := readLimited(r, limit)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(contentEncoding)) {
	case "", "identity":
		return raw, nil
	case "gzip":
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("gzip: %w", err)
		}
		defer func() { _ = zr.Close() }()
		return readLimited(zr, limit)
	default:
		return nil, ErrUnsupportedEncoding
	}
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, ErrTooLarge
	}
	return b, nil
}

var jsonOpts = protojson.UnmarshalOptions{DiscardUnknown: true}

// UnmarshalTraces decodes an ExportTraceServiceRequest.
func UnmarshalTraces(b []byte, enc Encoding) (*coltracepb.ExportTraceServiceRequest, error) {
	req := &coltracepb.ExportTraceServiceRequest{}
	if enc == EncodingProtobuf {
		return req, proto.Unmarshal(b, req)
	}
	fixed, err := hexIDsToBase64(b, "resourceSpans", "scopeSpans", "spans")
	if err != nil {
		return nil, err
	}
	return req, jsonOpts.Unmarshal(fixed, req)
}

// UnmarshalLogs decodes an ExportLogsServiceRequest.
func UnmarshalLogs(b []byte, enc Encoding) (*collogspb.ExportLogsServiceRequest, error) {
	req := &collogspb.ExportLogsServiceRequest{}
	if enc == EncodingProtobuf {
		return req, proto.Unmarshal(b, req)
	}
	fixed, err := hexIDsToBase64(b, "resourceLogs", "scopeLogs", "logRecords")
	if err != nil {
		return nil, err
	}
	return req, jsonOpts.Unmarshal(fixed, req)
}

// Marshal encodes a response message in the request's encoding.
func Marshal(m proto.Message, enc Encoding) ([]byte, error) {
	if enc == EncodingJSON {
		return protojson.Marshal(m)
	}
	return proto.Marshal(m)
}

// idFields are the OTLP/JSON fields that hold hex IDs. The OTLP spec encodes
// them as hex, but protojson expects base64 for bytes fields.
var idFields = []string{"traceId", "spanId", "parentSpanId", "trace_id", "span_id", "parent_span_id"}

// hexIDsToBase64 rewrites hex trace and span IDs (in items and in span
// links) to base64 so protojson can decode them.
func hexIDsToBase64(b []byte, outer, scope, items string) ([]byte, error) {
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber() // keep 64-bit integers exact
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	for _, res := range list(field(doc, outer, snake(outer))) {
		for _, sc := range list(field(asMap(res), scope, snake(scope))) {
			for _, it := range list(field(asMap(sc), items, snake(items))) {
				m := asMap(it)
				convertIDs(m)
				for _, link := range list(m["links"]) {
					convertIDs(asMap(link))
				}
			}
		}
	}
	return json.Marshal(doc)
}

func convertIDs(m map[string]any) {
	for _, f := range idFields {
		s, ok := m[f].(string)
		if !ok || s == "" {
			continue
		}
		if raw, err := hex.DecodeString(s); err == nil {
			m[f] = base64.StdEncoding.EncodeToString(raw)
		}
		// Not hex: leave it, protojson will reject or accept it as base64.
	}
}

func field(m map[string]any, names ...string) any {
	for _, n := range names {
		if v, ok := m[n]; ok {
			return v
		}
	}
	return nil
}

func list(v any) []any {
	l, _ := v.([]any)
	return l
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	if m == nil {
		return map[string]any{}
	}
	return m
}

// snake converts lowerCamelCase to snake_case (protojson accepts both).
func snake(s string) string {
	var b strings.Builder
	for i, r := range s {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('_')
			}
			b.WriteRune(r + ('a' - 'A'))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
