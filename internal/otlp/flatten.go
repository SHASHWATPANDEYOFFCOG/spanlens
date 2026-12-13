// Package otlp decodes, validates, redacts and flattens OpenTelemetry
// protocol (OTLP) data into Spanlens rows. It has no I/O and no database
// dependencies, so every rule here is unit-tested.
package otlp

import (
	"encoding/base64"
	"encoding/json"
	"strconv"
	"unicode/utf8"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
)

// MaxAttrValueBytes caps one flattened attribute value. Longer values are
// cut at a UTF-8 boundary and end with TruncatedSuffix.
const (
	MaxAttrValueBytes = 16 << 10
	TruncatedSuffix   = "…[truncated]"
	maxNestingDepth   = 8
)

// FlattenAttributes turns OTLP key-values into a flat string map:
// nested key-value lists become dotted keys, arrays become JSON, bytes
// become base64 and numbers use their shortest decimal form. Keys removed by
// redaction are skipped. A later duplicate key overwrites an earlier one.
func FlattenAttributes(kvs []*commonpb.KeyValue, r *Redactor) map[string]string {
	out := make(map[string]string, len(kvs))
	flattenInto(out, "", kvs, r, 0)
	return out
}

func flattenInto(out map[string]string, prefix string, kvs []*commonpb.KeyValue, r *Redactor, depth int) {
	for _, kv := range kvs {
		if kv == nil || kv.Key == "" {
			continue
		}
		key := kv.Key
		if prefix != "" {
			key = prefix + "." + kv.Key
		}
		if r.DropKey(key) {
			continue
		}
		if kl := kv.GetValue().GetKvlistValue(); kl != nil && depth < maxNestingDepth {
			flattenInto(out, key, kl.Values, r, depth+1)
			continue
		}
		out[key] = truncate(AnyValueString(kv.GetValue()))
	}
}

// AnyValueString renders an AnyValue as a string: strings as-is, scalars in
// decimal, bytes as base64, arrays and key-value lists as JSON.
func AnyValueString(v *commonpb.AnyValue) string {
	switch x := v.GetValue().(type) {
	case *commonpb.AnyValue_StringValue:
		return x.StringValue
	case *commonpb.AnyValue_BoolValue:
		return strconv.FormatBool(x.BoolValue)
	case *commonpb.AnyValue_IntValue:
		return strconv.FormatInt(x.IntValue, 10)
	case *commonpb.AnyValue_DoubleValue:
		return strconv.FormatFloat(x.DoubleValue, 'g', -1, 64)
	case *commonpb.AnyValue_BytesValue:
		return base64.StdEncoding.EncodeToString(x.BytesValue)
	case *commonpb.AnyValue_ArrayValue, *commonpb.AnyValue_KvlistValue:
		b, err := json.Marshal(anyToJSON(v, 0))
		if err != nil {
			return ""
		}
		return string(b)
	default:
		return ""
	}
}

// anyToJSON converts an AnyValue into a value encoding/json can marshal.
func anyToJSON(v *commonpb.AnyValue, depth int) any {
	if depth > maxNestingDepth {
		return nil
	}
	switch x := v.GetValue().(type) {
	case *commonpb.AnyValue_StringValue:
		return x.StringValue
	case *commonpb.AnyValue_BoolValue:
		return x.BoolValue
	case *commonpb.AnyValue_IntValue:
		return x.IntValue
	case *commonpb.AnyValue_DoubleValue:
		return jsonFloat(x.DoubleValue)
	case *commonpb.AnyValue_BytesValue:
		return base64.StdEncoding.EncodeToString(x.BytesValue)
	case *commonpb.AnyValue_ArrayValue:
		arr := make([]any, 0, len(x.ArrayValue.GetValues()))
		for _, e := range x.ArrayValue.GetValues() {
			arr = append(arr, anyToJSON(e, depth+1))
		}
		return arr
	case *commonpb.AnyValue_KvlistValue:
		m := make(map[string]any, len(x.KvlistValue.GetValues()))
		for _, kv := range x.KvlistValue.GetValues() {
			m[kv.Key] = anyToJSON(kv.GetValue(), depth+1)
		}
		return m
	default:
		return nil
	}
}

// jsonFloat keeps NaN and infinities representable: encoding/json rejects them.
func jsonFloat(f float64) any {
	if f != f || f > 1.7976931348623157e308 || f < -1.7976931348623157e308 {
		return strconv.FormatFloat(f, 'g', -1, 64)
	}
	return f
}

func truncate(s string) string {
	if len(s) <= MaxAttrValueBytes {
		return s
	}
	cut := MaxAttrValueBytes - len(TruncatedSuffix)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + TruncatedSuffix
}
