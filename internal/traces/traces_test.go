package traces

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"spanlens/internal/otlp"
)

var t0 = time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

func at(msOff float64) time.Time { return t0.Add(time.Duration(msOff * float64(time.Millisecond))) }

func span(id, parent, svc string, startMs, endMs float64) otlp.SpanRow {
	return otlp.SpanRow{
		TraceID: "trace", SpanID: id, ParentSpanID: parent, ServiceName: svc, SpanName: "op-" + id,
		Timestamp: at(startMs), DurationNs: uint64((endMs - startMs) * float64(time.Millisecond)),
		StatusCode: otlp.StatusUnset, SampleWeight: 1,
	}
}

func byID(t Trace) map[string]Span {
	m := map[string]Span{}
	for _, s := range t.Spans {
		m[s.SpanID] = s
	}
	return m
}

func ids(t Trace) string {
	out := make([]string, len(t.Spans))
	for i, s := range t.Spans {
		out[i] = s.SpanID
	}
	return strings.Join(out, ",")
}

func near(a, b float64) bool { return a-b < 1e-6 && b-a < 1e-6 }

func TestSequentialChildrenAllOnCriticalPath(t *testing.T) {
	tr := Assemble("trace", []otlp.SpanRow{
		span("b", "root", "svc", 50, 90),
		span("root", "", "svc", 0, 100),
		span("a", "root", "svc", 10, 40),
	})
	if got := ids(tr); got != "root,a,b" {
		t.Fatalf("order %s", got)
	}
	if got := strings.Join(tr.CriticalPath, ","); got != "root,b,a" {
		t.Fatalf("critical path %s", got)
	}
	s := byID(tr)
	// root's own time on the path: 90-100, 40-50 and 0-10.
	if !near(s["root"].SelfTimeMs, 30) || !near(s["a"].SelfTimeMs, 30) || !near(s["b"].SelfTimeMs, 40) {
		t.Fatalf("self times root %v a %v b %v", s["root"].SelfTimeMs, s["a"].SelfTimeMs, s["b"].SelfTimeMs)
	}
	if s["a"].Depth != 1 || s["root"].Depth != 0 || !near(s["b"].OffsetMs, 50) || !near(tr.DurationMs, 100) {
		t.Fatalf("%+v", s)
	}
}

func TestParallelChildOffCriticalPath(t *testing.T) {
	tr := Assemble("trace", []otlp.SpanRow{
		span("root", "", "svc", 0, 100),
		span("long", "root", "svc", 10, 80),
		span("short", "root", "svc", 20, 60), // fully hidden behind "long"
	})
	if got := strings.Join(tr.CriticalPath, ","); got != "root,long" {
		t.Fatalf("critical path %s", got)
	}
	s := byID(tr)
	if s["short"].OnCriticalPath || s["short"].SelfTimeMs != 0 {
		t.Fatal("parallel child marked critical")
	}
	if !near(s["root"].SelfTimeMs, 30) {
		t.Fatalf("root self %v", s["root"].SelfTimeMs)
	}
}

func TestOverlappingChildrenAreClampedToTheCursor(t *testing.T) {
	// second starts before first ends: the path takes second (ends last),
	// then first, clamped to second's start.
	tr := Assemble("trace", []otlp.SpanRow{
		span("root", "", "svc", 0, 100),
		span("first", "root", "svc", 10, 60),
		span("second", "root", "svc", 50, 95),
	})
	if got := strings.Join(tr.CriticalPath, ","); got != "root,second,first" {
		t.Fatalf("critical path %s", got)
	}
	s := byID(tr)
	if !near(s["first"].SelfTimeMs, 40) || !near(s["second"].SelfTimeMs, 45) || !near(s["root"].SelfTimeMs, 15) {
		t.Fatalf("self first %v second %v root %v", s["first"].SelfTimeMs, s["second"].SelfTimeMs, s["root"].SelfTimeMs)
	}
}

func TestAsyncChildOutlivingParent(t *testing.T) {
	tr := Assemble("trace", []otlp.SpanRow{
		span("root", "", "api", 0, 100),
		span("job", "root", "worker", 50, 150),
	})
	if !near(tr.DurationMs, 150) {
		t.Fatalf("duration %v", tr.DurationMs)
	}
	if got := strings.Join(tr.CriticalPath, ","); got != "root,job" {
		t.Fatalf("critical path %s", got)
	}
	s := byID(tr)
	if !near(s["root"].SelfTimeMs, 50) || !near(s["job"].SelfTimeMs, 50) {
		t.Fatalf("self root %v job %v", s["root"].SelfTimeMs, s["job"].SelfTimeMs)
	}
}

func TestClockSkewShiftsOtherServiceSubtree(t *testing.T) {
	tr := Assemble("trace", []otlp.SpanRow{
		span("root", "", "frontend", 100, 200),
		span("remote", "root", "checkout", 90, 150), // checkout's clock is ~10 ms behind
		span("db", "remote", "checkout", 95, 120),
		span("local", "root", "frontend", 99.5, 110), // within 1 ms tolerance: left alone
		span("same", "root", "frontend", 80, 120),    // same service: real, not skew
	})
	s := byID(tr)
	if !near(s["remote"].SkewAdjustedMs, 10) || !s["remote"].Start.Equal(at(100)) {
		t.Fatalf("remote %+v", s["remote"])
	}
	if !near(s["db"].SkewAdjustedMs, 10) || !s["db"].Start.Equal(at(105)) || !near(s["db"].DurationMs, 25) {
		t.Fatalf("db subtree not shifted with its parent: %+v", s["db"])
	}
	if s["local"].SkewAdjustedMs != 0 || s["same"].SkewAdjustedMs != 0 {
		t.Fatal("span shifted without cross-service skew")
	}
	if len(tr.Warnings) != 1 || !strings.Contains(tr.Warnings[0], "1 spans started before their parent") {
		t.Fatalf("warnings %v", tr.Warnings)
	}
	if !tr.Start.Equal(at(80)) {
		t.Fatalf("start %v", tr.Start)
	}
}

func TestOrphansDuplicatesAndCycles(t *testing.T) {
	rows := []otlp.SpanRow{
		span("root", "", "svc", 0, 100),
		span("lost", "missing", "svc", 10, 20),
		span("root", "", "svc", 0, 100), // replayed insert
		span("x", "y", "svc", 30, 40),
		span("y", "x", "svc", 35, 45),
	}
	tr := Assemble("trace", rows)
	if len(tr.Spans) != 4 {
		t.Fatalf("spans %s", ids(tr))
	}
	s := byID(tr)
	if !s["lost"].Orphan || s["lost"].Depth != 0 || !s["x"].Orphan || !s["y"].Orphan {
		t.Fatalf("%+v", s)
	}
	if s["root"].Orphan {
		t.Fatal("root flagged as orphan")
	}
	joined := strings.Join(tr.Warnings, " | ")
	for _, want := range []string{"1 duplicate span rows", "1 spans reference a parent", "cycle"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("warnings %q missing %q", joined, want)
		}
	}
}

func TestSummaryFieldsAndJSON(t *testing.T) {
	failed := span("pay", "root", "checkout", 10, 30)
	failed.StatusCode = otlp.StatusError
	failed.SampleWeight = 1
	root := span("root", "", "frontend", 0, 50)
	root.SampleWeight = 10
	tr := Assemble("abc", []otlp.SpanRow{root, failed})
	if !tr.Error || tr.SampleWeight != 10 || strings.Join(tr.Services, ",") != "checkout,frontend" {
		t.Fatalf("%+v", tr)
	}
	b, err := json.Marshal(tr)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"trace_id":"abc"`, `"critical_path":["root","pay"]`, `"attributes":{}`, `"events":[]`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("json missing %s: %s", want, b)
		}
	}
}

func TestEmpty(t *testing.T) {
	tr := Assemble("none", nil)
	if tr.Spans == nil || tr.CriticalPath == nil || len(tr.Spans) != 0 {
		t.Fatalf("%+v", tr)
	}
}

func TestDeepChainDoesNotBlowTheStack(t *testing.T) {
	const n = 20000
	rows := make([]otlp.SpanRow, n)
	parent := ""
	for i := range rows {
		id := string(rune('a'+i%26)) + strings.Repeat("x", i/26%3) + time.Duration(i).String()
		rows[i] = span(id, parent, "svc", float64(i)*0.001, 100)
		parent = id
	}
	tr := Assemble("deep", rows)
	if len(tr.Spans) != n || len(tr.CriticalPath) != n {
		t.Fatalf("spans %d path %d", len(tr.Spans), len(tr.CriticalPath))
	}
}

func BenchmarkAssemble5000(b *testing.B) {
	rows := make([]otlp.SpanRow, 5000)
	rows[0] = span("s0", "", "svc", 0, 10000)
	for i := 1; i < len(rows); i++ {
		parent := rows[(i-1)/4].SpanID // 4-ary tree
		rows[i] = span("s"+time.Duration(i).String(), parent, []string{"a", "b", "c"}[i%3], float64(i), float64(i)+50)
	}
	b.ReportAllocs()
	for b.Loop() {
		Assemble("bench", rows)
	}
}
