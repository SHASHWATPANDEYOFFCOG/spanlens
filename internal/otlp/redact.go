package otlp

import (
	"regexp"
	"strings"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
)

// DefaultSensitiveKeys are attribute names dropped at ingest by default.
// A key matches when its last dotted segment, lowercased, equals one of
// these or ends with "_"+name or "-"+name (so "http.request.header.authorization",
// "db.password" and "user_password" all match).
var DefaultSensitiveKeys = []string{"authorization", "cookie", "set-cookie", "password", "passwd", "secret", "api_key", "apikey", "token"}

// Redactor removes secrets from telemetry before it is stored. It is best
// effort: it cannot recognise every secret, so docs/security.md lists the gaps.
type Redactor struct {
	keys     []string
	maskPANs bool
}

// NewRedactor drops the given attribute keys and, if maskPANs is set, masks
// card-like digit runs in log bodies.
func NewRedactor(keys []string, maskPANs bool) *Redactor {
	lk := make([]string, 0, len(keys))
	for _, k := range keys {
		if k = strings.ToLower(strings.TrimSpace(k)); k != "" {
			lk = append(lk, k)
		}
	}
	return &Redactor{keys: lk, maskPANs: maskPANs}
}

// DefaultRedactor applies DefaultSensitiveKeys and masks card numbers.
func DefaultRedactor() *Redactor { return NewRedactor(DefaultSensitiveKeys, true) }

// DropKey reports whether the attribute key should be removed.
func (r *Redactor) DropKey(key string) bool {
	if r == nil || len(r.keys) == 0 {
		return false
	}
	last := strings.ToLower(key)
	if i := strings.LastIndexByte(last, '.'); i >= 0 {
		last = last[i+1:]
	}
	for _, k := range r.keys {
		if last == k || strings.HasSuffix(last, "_"+k) || strings.HasSuffix(last, "-"+k) {
			return true
		}
	}
	return false
}

// 13 to 19 digits, optionally separated by single spaces or dashes: the
// shape of a payment card number.
var panRe = regexp.MustCompile(`\b(?:\d[ -]?){12,18}\d\b`)

// MaskBody masks card-like digit runs, keeping the last four digits.
func (r *Redactor) MaskBody(s string) string {
	if r == nil || !r.maskPANs || len(s) < 13 {
		return s
	}
	return panRe.ReplaceAllStringFunc(s, func(m string) string {
		digits := 0
		for i := 0; i < len(m); i++ {
			if m[i] >= '0' && m[i] <= '9' {
				digits++
			}
		}
		if digits < 13 || digits > 19 {
			return m
		}
		b := []byte(m)
		seen := 0
		for i := range b {
			if b[i] >= '0' && b[i] <= '9' {
				seen++
				if seen <= digits-4 {
					b[i] = '*'
				}
			}
		}
		return string(b)
	})
}

// redactKVList returns kvs without sensitive keys, recursing into nested
// key-value lists. It reuses the backing array.
func redactKVList(kvs []*commonpb.KeyValue, r *Redactor) []*commonpb.KeyValue {
	return redactKVListPrefix(kvs, "", r)
}

func redactKVListPrefix(kvs []*commonpb.KeyValue, prefix string, r *Redactor) []*commonpb.KeyValue {
	if r == nil || len(kvs) == 0 {
		return kvs
	}
	out := kvs[:0]
	for _, kv := range kvs {
		key := kv.GetKey()
		if prefix != "" {
			key = prefix + "." + key
		}
		if r.DropKey(key) {
			continue
		}
		if kl := kv.GetValue().GetKvlistValue(); kl != nil {
			kl.Values = redactKVListPrefix(kl.Values, key, r)
		}
		out = append(out, kv)
	}
	clear(kvs[len(out):])
	return out
}

func redactResource(res *resourcepb.Resource, r *Redactor) {
	if res != nil {
		res.Attributes = redactKVList(res.Attributes, r)
	}
}

func redactSpan(s *tracepb.Span, r *Redactor) {
	s.Attributes = redactKVList(s.Attributes, r)
	for _, e := range s.Events {
		e.Attributes = redactKVList(e.Attributes, r)
	}
	for _, l := range s.Links {
		l.Attributes = redactKVList(l.Attributes, r)
	}
}

func maskLogBody(l *logspb.LogRecord, r *Redactor) {
	if sv, ok := l.GetBody().GetValue().(*commonpb.AnyValue_StringValue); ok {
		sv.StringValue = r.MaskBody(sv.StringValue)
	}
}
