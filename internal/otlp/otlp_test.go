package otlp

import (
	"bytes"
	"compress/gzip"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
)

func str(k, v string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}}}
}

func kv(k string, v *commonpb.AnyValue) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: v}
}

func TestFlattenAttributes(t *testing.T) {
	arr := &commonpb.AnyValue{Value: &commonpb.AnyValue_ArrayValue{ArrayValue: &commonpb.ArrayValue{Values: []*commonpb.AnyValue{
		{Value: &commonpb.AnyValue_StringValue{StringValue: "a"}},
		{Value: &commonpb.AnyValue_IntValue{IntValue: 2}},
		{Value: &commonpb.AnyValue_BoolValue{BoolValue: true}},
	}}}}
	nested := &commonpb.AnyValue{Value: &commonpb.AnyValue_KvlistValue{KvlistValue: &commonpb.KeyValueList{Values: []*commonpb.KeyValue{
		str("method", "GET"),
		kv("retry", &commonpb.AnyValue{Value: &commonpb.AnyValue_KvlistValue{KvlistValue: &commonpb.KeyValueList{Values: []*commonpb.KeyValue{
			kv("count", &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: 3}}),
		}}}}),
	}}}}
	got := FlattenAttributes([]*commonpb.KeyValue{
		str("s", "x"),
		kv("i", &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: -42}}),
		kv("d", &commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: 0.25}}),
		kv("inf", &commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: math.Inf(1)}}),
		kv("b", &commonpb.AnyValue{Value: &commonpb.AnyValue_BoolValue{BoolValue: false}}),
		kv("bytes", &commonpb.AnyValue{Value: &commonpb.AnyValue_BytesValue{BytesValue: []byte{0xde, 0xad, 0xbe, 0xef}}}),
		kv("arr", arr),
		kv("http", nested),
		kv("empty", &commonpb.AnyValue{}),
		kv("nil", nil),
		{Key: ""},
	}, nil)
	want := map[string]string{
		"s": "x", "i": "-42", "d": "0.25", "inf": "+Inf", "b": "false", "bytes": "3q2+7w==",
		"arr": `["a",2,true]`, "http.method": "GET", "http.retry.count": "3", "empty": "", "nil": "",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d keys %v, want %d", len(got), got, len(want))
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestFlattenNestedArrayOfMaps(t *testing.T) {
	v := &commonpb.AnyValue{Value: &commonpb.AnyValue_ArrayValue{ArrayValue: &commonpb.ArrayValue{Values: []*commonpb.AnyValue{
		{Value: &commonpb.AnyValue_KvlistValue{KvlistValue: &commonpb.KeyValueList{Values: []*commonpb.KeyValue{str("k", "v")}}}},
		{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: math.NaN()}},
	}}}}
	if got := AnyValueString(v); got != `[{"k":"v"},"NaN"]` {
		t.Fatalf("got %s", got)
	}
}

func TestTruncateKeepsUTF8(t *testing.T) {
	long := strings.Repeat("é", MaxAttrValueBytes) // 2 bytes each
	got := FlattenAttributes([]*commonpb.KeyValue{str("k", long)}, nil)["k"]
	if len(got) > MaxAttrValueBytes || !strings.HasSuffix(got, TruncatedSuffix) {
		t.Fatalf("len %d, suffix ok %v", len(got), strings.HasSuffix(got, TruncatedSuffix))
	}
	if !strings.HasPrefix(got, "éé") || strings.ContainsRune(got, '�') {
		t.Fatal("truncation split a rune")
	}
}

func TestRedactorKeys(t *testing.T) {
	r := DefaultRedactor()
	for _, k := range []string{"Authorization", "http.request.header.authorization", "db.password", "user_password", "http.response.header.set-cookie", "cookie", "csrf_token", "client_secret", "x-api_key"} {
		if !r.DropKey(k) {
			t.Errorf("DropKey(%q) = false", k)
		}
	}
	for _, k := range []string{"http.method", "password_reset.sent", "llm.usage.total_tokens", "author", "token_count"} {
		if r.DropKey(k) {
			t.Errorf("DropKey(%q) = true", k)
		}
	}
	got := FlattenAttributes([]*commonpb.KeyValue{
		str("http.request.header.authorization", "Bearer x"),
		kv("db", &commonpb.AnyValue{Value: &commonpb.AnyValue_KvlistValue{KvlistValue: &commonpb.KeyValueList{Values: []*commonpb.KeyValue{
			str("password", "hunter2"), str("system", "postgresql"),
		}}}}),
	}, r)
	if len(got) != 1 || got["db.system"] != "postgresql" {
		t.Fatalf("got %v", got)
	}
}

func TestMaskBody(t *testing.T) {
	r := DefaultRedactor()
	cases := map[string]string{
		"card 4111 1111 1111 1111 declined": "card **** **** **** 1111 declined",
		"pan=4111-1111-1111-1111":           "pan=****-****-****-1111",
		"order 1234567890 ok":               "order 1234567890 ok", // 10 digits: not a card
		"ts 1734000000000000000":            "ts ***************0000",
	}
	for in, want := range cases {
		if got := r.MaskBody(in); got != want {
			t.Errorf("MaskBody(%q) = %q, want %q", in, got, want)
		}
	}
	if got := NewRedactor(nil, false).MaskBody("4111111111111111"); got != "4111111111111111" {
		t.Errorf("masking disabled still masked: %q", got)
	}
}

func TestIDs(t *testing.T) {
	tid := bytes.Repeat([]byte{0xab}, 16)
	if s, err := TraceIDHex(tid); err != nil || s != strings.Repeat("ab", 16) {
		t.Fatalf("TraceIDHex = %q, %v", s, err)
	}
	for _, bad := range [][]byte{nil, make([]byte, 16), make([]byte, 15), bytes.Repeat([]byte{1}, 17)} {
		if _, err := TraceIDHex(bad); !errors.Is(err, ErrBadTraceID) {
			t.Errorf("TraceIDHex(%x) err = %v", bad, err)
		}
	}
	if _, err := SpanIDHex(make([]byte, 8)); !errors.Is(err, ErrBadSpanID) {
		t.Error("all-zero span ID accepted")
	}
	if s, err := OptionalSpanIDHex(make([]byte, 8)); s != "" || err != nil {
		t.Errorf("zero parent = %q, %v", s, err)
	}
	if _, err := OptionalSpanIDHex([]byte{1, 2, 3}); err == nil {
		t.Error("short parent accepted")
	}
	if !ValidHexID(strings.Repeat("0a", 16), 16) || ValidHexID(strings.Repeat("0A", 16), 16) || ValidHexID(strings.Repeat("0", 32), 16) || ValidHexID("abc", 16) {
		t.Error("ValidHexID wrong")
	}
}

var (
	traceA = bytes.Repeat([]byte{0x0a}, 16)
	traceB = bytes.Repeat([]byte{0x0b}, 16)
	t0     = uint64(time.Date(2026, 12, 12, 6, 1, 22, 104_000_000, time.UTC).UnixNano())
)

func span(trace []byte, id, parent byte, name string, kind tracepb.Span_SpanKind) *tracepb.Span {
	s := &tracepb.Span{
		TraceId: trace, SpanId: bytes.Repeat([]byte{id}, 8), Name: name, Kind: kind,
		StartTimeUnixNano: t0, EndTimeUnixNano: t0 + 1_500_000,
		Attributes: []*commonpb.KeyValue{str("http.route", "/checkout"), str("http.request.header.authorization", "Bearer secret")},
	}
	if parent != 0 {
		s.ParentSpanId = bytes.Repeat([]byte{parent}, 8)
	}
	return s
}

func resourceSpans(spans ...*tracepb.Span) []*tracepb.ResourceSpans {
	return []*tracepb.ResourceSpans{{
		Resource:   &resourcepb.Resource{Attributes: []*commonpb.KeyValue{str("service.name", "checkout"), str("db.password", "x")}},
		ScopeSpans: []*tracepb.ScopeSpans{{Scope: &commonpb.InstrumentationScope{Name: "otelhttp", Version: "0.73.0"}, Spans: spans}},
	}}
}

func TestSpanRows(t *testing.T) {
	root := span(traceA, 1, 0, "POST /checkout", tracepb.Span_SPAN_KIND_SERVER)
	root.Status = &tracepb.Status{Code: tracepb.Status_STATUS_CODE_ERROR, Message: "payment failed"}
	root.Events = []*tracepb.Span_Event{{TimeUnixNano: t0 + 10, Name: "exception", Attributes: []*commonpb.KeyValue{str("exception.message", "boom")}}}
	child := span(traceA, 2, 1, "payment.charge", tracepb.Span_SPAN_KIND_CLIENT)
	bad := span(traceA, 0, 1, "bad", tracepb.Span_SPAN_KIND_INTERNAL) // all-zero span ID

	rows, invalid := SpanRows(resourceSpans(root, child, bad), RowContext{TenantID: "t1", RetentionDays: 7, Redactor: DefaultRedactor()})
	if invalid != 1 || len(rows) != 2 {
		t.Fatalf("rows %d invalid %d", len(rows), invalid)
	}
	r := rows[0]
	if r.TenantID != "t1" || r.RetentionDays != 7 || r.SampleWeight != 1 || r.ServiceName != "checkout" ||
		r.TraceID != strings.Repeat("0a", 16) || r.SpanID != strings.Repeat("01", 8) || r.ParentSpanID != "" ||
		r.SpanKind != KindServer || r.DurationNs != 1_500_000 || r.StatusCode != StatusError || r.StatusMessage != "payment failed" ||
		!r.Timestamp.Equal(time.Unix(0, int64(t0))) || !r.IsError() || !r.IsEntry() {
		t.Fatalf("root row wrong: %+v", r)
	}
	if _, ok := r.SpanAttributes["http.request.header.authorization"]; ok {
		t.Error("authorization header not redacted")
	}
	if _, ok := r.ResourceAttributes["db.password"]; ok {
		t.Error("resource password not redacted")
	}
	if r.SpanAttributes["otel.scope.name"] != "otelhttp" || r.SpanAttributes["otel.scope.version"] != "0.73.0" {
		t.Errorf("scope not recorded: %v", r.SpanAttributes)
	}
	if len(r.Events) != 1 || r.Events[0].Name != "exception" || r.Events[0].Attributes["exception.message"] != "boom" {
		t.Errorf("events: %+v", r.Events)
	}
	if c := rows[1]; c.ParentSpanID != strings.Repeat("01", 8) || c.SpanKind != KindClient || c.IsEntry() || c.StatusCode != StatusUnset {
		t.Errorf("child row wrong: %+v", c)
	}
}

func TestValidateSpan(t *testing.T) {
	cases := map[string]func(*tracepb.Span){
		"no start":   func(s *tracepb.Span) { s.StartTimeUnixNano = 0 },
		"end<start":  func(s *tracepb.Span) { s.EndTimeUnixNano = s.StartTimeUnixNano - 1 },
		"no name":    func(s *tracepb.Span) { s.Name = "  " },
		"bad trace":  func(s *tracepb.Span) { s.TraceId = make([]byte, 16) },
		"bad parent": func(s *tracepb.Span) { s.ParentSpanId = []byte{1} },
		"short span": func(s *tracepb.Span) { s.SpanId = []byte{1, 2} },
	}
	for name, mutate := range cases {
		s := span(traceA, 1, 0, "op", tracepb.Span_SPAN_KIND_SERVER)
		mutate(s)
		if ValidateSpan(s) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := ValidateSpan(span(traceA, 1, 0, "op", 0)); err != nil {
		t.Errorf("valid span rejected: %v", err)
	}
}

func TestSplitTracesGroupsByTraceAndRedacts(t *testing.T) {
	spans := []*tracepb.Span{
		span(traceA, 1, 0, "a1", 0), span(traceB, 2, 0, "b1", 0), span(traceA, 3, 1, "a2", 0),
		span(make([]byte, 16), 4, 0, "invalid", 0),
	}
	res, err := SplitTraces(resourceSpans(spans...), DefaultRedactor())
	if err != nil {
		t.Fatal(err)
	}
	if res.Accepted != 3 || res.Rejected != 1 || res.FirstError == "" || len(res.Batches) != 2 {
		t.Fatalf("result %+v", res)
	}
	if res.Batches[0].Key != strings.Repeat("0a", 16) || res.Batches[0].Items != 2 || res.Batches[1].Key != strings.Repeat("0b", 16) {
		t.Fatalf("batches %+v", res.Batches)
	}
	back, err := DecodeTraces(res.Batches[0].Value)
	if err != nil {
		t.Fatal(err)
	}
	rows, invalid := SpanRows(back, RowContext{TenantID: "t"})
	if invalid != 0 || len(rows) != 2 || rows[0].SpanName != "a1" || rows[1].SpanName != "a2" {
		t.Fatalf("decoded rows %+v", rows)
	}
	// Redaction happened before the record was built, so the secret never reaches Kafka.
	if bytes.Contains(res.Batches[0].Value, []byte("Bearer secret")) || bytes.Contains(res.Batches[0].Value, []byte("db.password")) {
		t.Fatal("secret present in produced record")
	}
}

func TestSplitAndRowLogs(t *testing.T) {
	logs := []*logspb.ResourceLogs{{
		Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{str("service.name", "inventory")}},
		ScopeLogs: []*logspb.ScopeLogs{{LogRecords: []*logspb.LogRecord{
			{TimeUnixNano: t0, SeverityNumber: logspb.SeverityNumber_SEVERITY_NUMBER_ERROR, TraceId: traceA, SpanId: bytes.Repeat([]byte{1}, 8),
				Body:       &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "card 4111111111111111 declined"}},
				Attributes: []*commonpb.KeyValue{str("cookie", "sid=1"), str("order", "42")}},
			{ObservedTimeUnixNano: t0 + 5, SeverityText: "info", Body: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "no trace"}}},
			{TraceId: []byte{1, 2}, Body: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "bad id"}}},
		}}},
	}}
	res, err := SplitLogs(logs, DefaultRedactor())
	if err != nil {
		t.Fatal(err)
	}
	if res.Accepted != 2 || res.Rejected != 1 || len(res.Batches) != 2 || res.Batches[1].Key != "" {
		t.Fatalf("result %+v", res)
	}
	var rows []LogRow
	for _, b := range res.Batches {
		d, err := DecodeLogs(b.Value)
		if err != nil {
			t.Fatal(err)
		}
		r, _ := LogRows(d, RowContext{TenantID: "t", RetentionDays: 3})
		rows = append(rows, r...)
	}
	if rows[0].Body != "card ************1111 declined" || rows[0].SeverityText != "ERROR" || rows[0].SeverityNumber != 17 ||
		rows[0].TraceID != strings.Repeat("0a", 16) || rows[0].LogAttributes["order"] != "42" || rows[0].ServiceName != "inventory" {
		t.Fatalf("row 0 %+v", rows[0])
	}
	if _, ok := rows[0].LogAttributes["cookie"]; ok {
		t.Error("cookie not redacted")
	}
	if rows[1].TraceID != "" || rows[1].SeverityText != "info" || !rows[1].Timestamp.Equal(time.Unix(0, int64(t0+5))) {
		t.Fatalf("row 1 %+v", rows[1])
	}
}

func TestUnmarshalJSONWithHexIDs(t *testing.T) {
	body := `{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"web"}}]},
	  "scopeSpans":[{"spans":[{"traceId":"5b8efff798038103d269b633813fc60c","spanId":"eee19b7ec3c1b174",
	  "parentSpanId":"eee19b7ec3c1b173","name":"GET /","kind":2,"startTimeUnixNano":"1544712660000000000",
	  "endTimeUnixNano":"1544712661000000000","links":[{"traceId":"5b8efff798038103d269b633813fc60d","spanId":"eee19b7ec3c1b175"}]}]}]}]}`
	req, err := UnmarshalTraces([]byte(body), EncodingJSON)
	if err != nil {
		t.Fatal(err)
	}
	rows, invalid := SpanRows(req.GetResourceSpans(), RowContext{})
	if invalid != 0 || len(rows) != 1 {
		t.Fatalf("rows %d invalid %d", len(rows), invalid)
	}
	r := rows[0]
	if r.TraceID != "5b8efff798038103d269b633813fc60c" || r.SpanID != "eee19b7ec3c1b174" || r.ParentSpanID != "eee19b7ec3c1b173" ||
		r.DurationNs != 1_000_000_000 || r.SpanKind != KindServer || r.ServiceName != "web" {
		t.Fatalf("row %+v", r)
	}
	if got := req.GetResourceSpans()[0].GetScopeSpans()[0].GetSpans()[0].GetLinks()[0].GetSpanId(); len(got) != 8 {
		t.Fatalf("link span id not decoded: %x", got)
	}

	logBody := `{"resource_logs":[{"scope_logs":[{"log_records":[{"trace_id":"5b8efff798038103d269b633813fc60c","body":{"stringValue":"hi"}}]}]}]}`
	lreq, err := UnmarshalLogs([]byte(logBody), EncodingJSON)
	if err != nil {
		t.Fatal(err)
	}
	lrows, _ := LogRows(lreq.GetResourceLogs(), RowContext{})
	if len(lrows) != 1 || lrows[0].TraceID != "5b8efff798038103d269b633813fc60c" || lrows[0].ServiceName != UnknownService {
		t.Fatalf("log rows %+v", lrows)
	}
	if _, err := UnmarshalTraces([]byte(`{not json`), EncodingJSON); err == nil {
		t.Error("invalid JSON accepted")
	}
}

func TestReadBodyLimitsAndGzip(t *testing.T) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(bytes.Repeat([]byte("a"), 10_000))
	_ = zw.Close()

	if b, err := ReadBody(bytes.NewReader(buf.Bytes()), "gzip", 20_000); err != nil || len(b) != 10_000 {
		t.Fatalf("gzip read: %d %v", len(b), err)
	}
	// Compressed size is under the limit, decompressed size is not: a gzip bomb.
	if _, err := ReadBody(bytes.NewReader(buf.Bytes()), "gzip", 5_000); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("bomb not rejected: %v", err)
	}
	if _, err := ReadBody(strings.NewReader("abcdef"), "", 5); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("plain over limit: %v", err)
	}
	if _, err := ReadBody(strings.NewReader("x"), "br", 5); !errors.Is(err, ErrUnsupportedEncoding) {
		t.Fatalf("br: %v", err)
	}
	if _, err := ReadBody(strings.NewReader("not gzip"), "gzip", 50); err == nil {
		t.Fatal("corrupt gzip accepted")
	}
}

func TestEncodingFor(t *testing.T) {
	for ct, want := range map[string]Encoding{"application/x-protobuf": EncodingProtobuf, "application/json; charset=utf-8": EncodingJSON, "application/protobuf": EncodingProtobuf} {
		if got, err := EncodingFor(ct); err != nil || got != want {
			t.Errorf("%s: %v %v", ct, got, err)
		}
	}
	for _, ct := range []string{"", "text/plain", "application/grpc"} {
		if _, err := EncodingFor(ct); err == nil {
			t.Errorf("%q accepted", ct)
		}
	}
}
