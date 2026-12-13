// Package alerts evaluates threshold rules over telemetry, moves each rule
// through an ok → pending → firing state machine, and notifies a webhook on
// every transition with a Standard Webhooks signature.
package alerts

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

// Kind is what a rule measures.
type Kind string

// Rule kinds.
const (
	KindErrorRate     Kind = "error_rate"      // errors / calls of entry spans, 0-1
	KindP95Latency    Kind = "p95_latency"     // p95 duration of entry spans, ms
	KindLogMatchCount Kind = "log_match_count" // log lines containing every word of LogQuery
)

// Valid reports whether k is a known kind.
func (k Kind) Valid() bool {
	return k == KindErrorRate || k == KindP95Latency || k == KindLogMatchCount
}

// Comparator compares the measured value with the threshold.
type Comparator string

// Comparators.
const (
	GT  Comparator = "gt"
	GTE Comparator = "gte"
	LT  Comparator = "lt"
	LTE Comparator = "lte"
)

// Valid reports whether c is a known comparator.
func (c Comparator) Valid() bool { return c == GT || c == GTE || c == LT || c == LTE }

// Breached reports whether value crosses threshold under c.
func (c Comparator) Breached(value, threshold float64) bool {
	switch c {
	case GT:
		return value > threshold
	case GTE:
		return value >= threshold
	case LT:
		return value < threshold
	case LTE:
		return value <= threshold
	}
	return false
}

// Severity is carried in notifications; it does not change evaluation.
type Severity string

// Severities.
const (
	SeverityInfo     Severity = "info"
	SeverityWarning  Severity = "warning"
	SeverityCritical Severity = "critical"
)

// Valid reports whether s is a known severity.
func (s Severity) Valid() bool {
	return s == SeverityInfo || s == SeverityWarning || s == SeverityCritical
}

// Limits on rule timing. The evaluator runs every 30 s and red_1m has
// one-minute resolution, so windows shorter than a minute measure nothing.
const (
	MinWindow = time.Minute
	MaxWindow = 24 * time.Hour
	MaxFor    = 24 * time.Hour
)

// Spec is a rule's definition: everything a user sets except the webhook
// secret.
type Spec struct {
	Name       string     `json:"name"`
	Kind       Kind       `json:"kind"`
	Service    string     `json:"service"`
	SpanName   string     `json:"span_name"`
	LogQuery   string     `json:"log_query"`
	Comparator Comparator `json:"comparator"`
	Threshold  float64    `json:"threshold"`
	WindowS    int        `json:"window_s"`
	ForS       int        `json:"for_s"`
	Severity   Severity   `json:"severity"`
	WebhookURL string     `json:"webhook_url"`
	Enabled    bool       `json:"enabled"`
}

// FieldError names an invalid field.
type FieldError struct {
	Field   string
	Message string
}

// Normalize trims text fields in place.
func (s *Spec) Normalize() {
	s.Name = strings.TrimSpace(s.Name)
	s.Service = strings.TrimSpace(s.Service)
	s.SpanName = strings.TrimSpace(s.SpanName)
	s.LogQuery = strings.TrimSpace(s.LogQuery)
	s.WebhookURL = strings.TrimSpace(s.WebhookURL)
}

// Validate checks everything that does not need the network. The webhook
// URL's address is checked separately (CheckWebhookURL).
func (s Spec) Validate() []FieldError {
	var errs []FieldError
	add := func(f, m string) { errs = append(errs, FieldError{f, m}) }
	if n := utf8.RuneCountInString(s.Name); n < 1 || n > 100 {
		add("name", "must be 1 to 100 characters")
	}
	if !s.Kind.Valid() {
		add("kind", "must be error_rate, p95_latency or log_match_count")
	}
	if s.Kind != KindLogMatchCount && s.Service == "" {
		add("service", "is required for this kind")
	}
	if utf8.RuneCountInString(s.Service) > 256 {
		add("service", "must be at most 256 characters")
	}
	if utf8.RuneCountInString(s.SpanName) > 256 {
		add("span_name", "must be at most 256 characters")
	}
	if s.Kind == KindLogMatchCount && s.SpanName != "" {
		add("span_name", "does not apply to log rules")
	}
	switch {
	case s.Kind == KindLogMatchCount && s.LogQuery == "":
		add("log_query", "is required for log rules")
	case s.Kind != KindLogMatchCount && s.LogQuery != "":
		add("log_query", "only applies to log rules")
	case utf8.RuneCountInString(s.LogQuery) > 200:
		add("log_query", "must be at most 200 characters")
	}
	if !s.Comparator.Valid() {
		add("comparator", "must be gt, gte, lt or lte")
	}
	if math.IsNaN(s.Threshold) || math.IsInf(s.Threshold, 0) || s.Threshold < 0 {
		add("threshold", "must be a number of 0 or more")
	} else if s.Kind == KindErrorRate && s.Threshold > 1 {
		add("threshold", "is a fraction for error rate: 0.05 means 5%")
	}
	if w := time.Duration(s.WindowS) * time.Second; w < MinWindow || w > MaxWindow {
		add("window_s", fmt.Sprintf("must be between %d and %d seconds", int(MinWindow.Seconds()), int(MaxWindow.Seconds())))
	}
	if f := time.Duration(s.ForS) * time.Second; f < 0 || f > MaxFor {
		add("for_s", fmt.Sprintf("must be between 0 and %d seconds", int(MaxFor.Seconds())))
	}
	if !s.Severity.Valid() {
		add("severity", "must be info, warning or critical")
	}
	if n := len(s.WebhookURL); n < 1 || n > 2048 {
		add("webhook_url", "must be 1 to 2048 characters")
	}
	return errs
}

// Window is the rule's measurement window.
func (s Spec) Window() time.Duration { return time.Duration(s.WindowS) * time.Second }

// For is how long a breach must last before the rule fires.
func (s Spec) For() time.Duration { return time.Duration(s.ForS) * time.Second }

// Unit names the threshold's unit, for messages.
func (k Kind) Unit() string {
	switch k {
	case KindErrorRate:
		return "fraction"
	case KindP95Latency:
		return "ms"
	default:
		return "lines"
	}
}
