package alerts

import (
	"math"
	"testing"
)

func validSpec() Spec {
	return Spec{
		Name: "checkout p95", Kind: KindP95Latency, Service: "checkout", Comparator: GT, Threshold: 800,
		WindowS: 300, ForS: 300, Severity: SeverityWarning, WebhookURL: "https://hooks.example.com/x", Enabled: true,
	}
}

func fields(errs []FieldError) map[string]bool {
	m := map[string]bool{}
	for _, e := range errs {
		m[e.Field] = true
	}
	return m
}

func TestSpecValidate(t *testing.T) {
	if errs := validSpec().Validate(); len(errs) != 0 {
		t.Fatalf("valid spec rejected: %v", errs)
	}
	cases := []struct {
		name  string
		edit  func(*Spec)
		field string
	}{
		{"empty name", func(s *Spec) { s.Name = "" }, "name"},
		{"unknown kind", func(s *Spec) { s.Kind = "cpu" }, "kind"},
		{"span rule without service", func(s *Spec) { s.Service = "" }, "service"},
		{"bad comparator", func(s *Spec) { s.Comparator = "eq" }, "comparator"},
		{"negative threshold", func(s *Spec) { s.Threshold = -1 }, "threshold"},
		{"NaN threshold", func(s *Spec) { s.Threshold = math.NaN() }, "threshold"},
		{"error rate as a percentage", func(s *Spec) { s.Kind = KindErrorRate; s.Threshold = 5 }, "threshold"},
		{"window under a minute", func(s *Spec) { s.WindowS = 30 }, "window_s"},
		{"window over a day", func(s *Spec) { s.WindowS = 86401 }, "window_s"},
		{"negative for", func(s *Spec) { s.ForS = -1 }, "for_s"},
		{"bad severity", func(s *Spec) { s.Severity = "page" }, "severity"},
		{"no webhook", func(s *Spec) { s.WebhookURL = "" }, "webhook_url"},
		{"log rule without query", func(s *Spec) { s.Kind = KindLogMatchCount; s.Threshold = 10 }, "log_query"},
		{"log query on a span rule", func(s *Spec) { s.LogQuery = "timeout" }, "log_query"},
		{"span name on a log rule", func(s *Spec) { s.Kind = KindLogMatchCount; s.LogQuery = "x"; s.SpanName = "GET /" }, "span_name"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := validSpec()
			c.edit(&s)
			if !fields(s.Validate())[c.field] {
				t.Fatalf("no error on %s: %v", c.field, s.Validate())
			}
		})
	}
	logRule := validSpec()
	logRule.Kind, logRule.Service, logRule.LogQuery, logRule.Threshold = KindLogMatchCount, "", "payment declined", 10
	if errs := logRule.Validate(); len(errs) != 0 {
		t.Fatalf("log rule across all services rejected: %v", errs)
	}
}

func TestComparator(t *testing.T) {
	cases := []struct {
		c    Comparator
		v    float64
		want bool
	}{
		{GT, 801, true}, {GT, 800, false}, {GTE, 800, true}, {LT, 799, true}, {LT, 800, false}, {LTE, 800, true}, {"eq", 800, false},
	}
	for _, c := range cases {
		if got := c.c.Breached(c.v, 800); got != c.want {
			t.Errorf("%s %v vs 800 = %v, want %v", c.c, c.v, got, c.want)
		}
	}
}
