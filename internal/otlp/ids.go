package otlp

import (
	"encoding/hex"
	"errors"
)

var (
	ErrBadTraceID = errors.New("trace_id must be 16 bytes and not all zero")
	ErrBadSpanID  = errors.New("span_id must be 8 bytes and not all zero")
)

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// TraceIDHex validates a trace ID and returns it as lowercase hex.
func TraceIDHex(b []byte) (string, error) {
	if len(b) != 16 || allZero(b) {
		return "", ErrBadTraceID
	}
	return hex.EncodeToString(b), nil
}

// SpanIDHex validates a span ID and returns it as lowercase hex.
func SpanIDHex(b []byte) (string, error) {
	if len(b) != 8 || allZero(b) {
		return "", ErrBadSpanID
	}
	return hex.EncodeToString(b), nil
}

// OptionalSpanIDHex returns "" for an absent or all-zero ID (a root span's
// parent, or a log without a span), and validates anything else.
func OptionalSpanIDHex(b []byte) (string, error) {
	if len(b) == 0 || allZero(b) {
		return "", nil
	}
	return SpanIDHex(b)
}

// OptionalTraceIDHex is OptionalSpanIDHex for trace IDs.
func OptionalTraceIDHex(b []byte) (string, error) {
	if len(b) == 0 || allZero(b) {
		return "", nil
	}
	return TraceIDHex(b)
}

// ValidHexID reports whether s is a lowercase hex ID of n bytes.
func ValidHexID(s string, n int) bool {
	if len(s) != 2*n {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return s != zeroHex[:2*n]
}

const zeroHex = "00000000000000000000000000000000"
