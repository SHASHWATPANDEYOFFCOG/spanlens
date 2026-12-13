package sampler

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	"spanlens/internal/otlp"
)

type ref struct{ released int }

func (r *ref) Hold()    {}
func (r *ref) Release() { r.released++ }

var t0 = time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

func tid(n int) string { return fmt.Sprintf("%032x", n) }

func sp(tenant, trace, id, parent, svc string, kind string, dur time.Duration, status string) otlp.SpanRow {
	return otlp.SpanRow{TenantID: tenant, TraceID: trace, SpanID: id, ParentSpanID: parent, ServiceName: svc,
		SpanName: "op", SpanKind: kind, DurationNs: uint64(dur), StatusCode: status, Timestamp: t0, SampleWeight: 1}
}

func fixedPolicy(p Policy) func(string) Policy { return func(string) Policy { return p } }

var pol = Policy{BaseRate: 0, DecisionWait: 10 * time.Second, Slow: map[string]time.Duration{"checkout": 800 * time.Millisecond}}

var part = PartitionID{Topic: "spans.v1", Partition: 3}

func TestErrorAndSlowTracesAreKept(t *testing.T) {
	s := New(Config{}, fixedPolicy(pol))
	r1, r2, r3 := &ref{}, &ref{}, &ref{}
	s.Add(t0, part, []otlp.SpanRow{sp("t", tid(1), "a", "", "frontend", otlp.KindServer, time.Millisecond, otlp.StatusUnset),
		sp("t", tid(1), "b", "a", "checkout", otlp.KindClient, time.Millisecond, otlp.StatusError)}, r1)
	s.Add(t0, part, []otlp.SpanRow{sp("t", tid(2), "c", "", "checkout", otlp.KindServer, 900*time.Millisecond, otlp.StatusOK)}, r2)
	s.Add(t0, part, []otlp.SpanRow{sp("t", tid(3), "d", "", "checkout", otlp.KindServer, 100*time.Millisecond, otlp.StatusOK)}, r3)

	if got := s.Tick(t0.Add(9 * time.Second)); len(got) != 0 {
		t.Fatalf("decided before the wait: %d", len(got))
	}
	got := s.Tick(t0.Add(10 * time.Second))
	if len(got) != 3 {
		t.Fatalf("decisions = %d", len(got))
	}
	byTrace := map[string]Decision{}
	for _, d := range got {
		byTrace[d.TraceID] = d
	}
	if d := byTrace[tid(1)]; !d.Keep || d.Reason != ReasonError || len(d.Spans) != 2 || d.Weight != 1 || len(d.Refs) != 1 {
		t.Errorf("error trace: %+v", d)
	}
	if e := byTrace[tid(1)].Edges; len(e) != 1 || e[0].ParentService != "frontend" || e[0].ChildService != "checkout" || e[0].IsError != 1 {
		t.Errorf("edges: %+v", e)
	}
	if d := byTrace[tid(2)]; !d.Keep || d.Reason != ReasonSlow {
		t.Errorf("slow trace: %+v", d)
	}
	if d := byTrace[tid(3)]; d.Keep || d.Reason != ReasonDropped || d.Spans != nil || len(d.Refs) != 1 {
		t.Errorf("ordinary trace at base rate 0: %+v", d)
	}
	if st := s.Stats(); st.BufferedTraces != 0 || st.BufferedSpans != 0 || st.Decided != 3 {
		t.Errorf("stats %+v", st)
	}
}

func TestDefaultSlowThreshold(t *testing.T) {
	p := pol
	p.Slow = map[string]time.Duration{"*": 50 * time.Millisecond}
	s := New(Config{}, fixedPolicy(p))
	s.Add(t0, part, []otlp.SpanRow{sp("t", tid(1), "a", "", "any", otlp.KindServer, 60*time.Millisecond, "")}, &ref{})
	// A slow non-entry span does not count.
	s.Add(t0, part, []otlp.SpanRow{sp("t", tid(2), "b", "x", "any", otlp.KindClient, time.Second, "")}, &ref{})
	got := map[string]Reason{}
	for _, d := range s.Tick(t0.Add(time.Minute)) {
		got[d.TraceID] = d.Reason
	}
	if got[tid(1)] != ReasonSlow || got[tid(2)] != ReasonDropped {
		t.Fatalf("got %v", got)
	}
}

func TestProbabilisticKeepIsDeterministicAndWeighted(t *testing.T) {
	p := pol
	p.BaseRate = 0.25
	kept := 0
	const n = 40_000
	for i := range n {
		var b [16]byte
		_, _ = rand.Read(b[:])
		id := hex.EncodeToString(b[:])
		k := Keep(id, 0.25)
		if k != Keep(id, 0.25) {
			t.Fatal("not deterministic")
		}
		if k {
			kept++
		}
		_ = i
	}
	if ratio := float64(kept) / n; ratio < 0.23 || ratio > 0.27 {
		t.Fatalf("keep ratio %.3f, want about 0.25", ratio)
	}
	if !Keep(tid(1), 1) || Keep(tid(1), 0) || Keep("short", 0.5) {
		t.Fatal("edge rates wrong")
	}

	// Find a trace the hash keeps and check its weight is 1 / rate.
	var id string
	for i := 1; id == ""; i++ {
		if Keep(tid(i), 0.25) {
			id = tid(i)
		}
	}
	s := New(Config{}, fixedPolicy(p))
	s.Add(t0, part, []otlp.SpanRow{sp("t", id, "a", "", "svc", otlp.KindServer, time.Millisecond, "")}, &ref{})
	d := s.Tick(t0.Add(time.Minute))[0]
	if !d.Keep || d.Reason != ReasonProbabilistic || d.Weight != 4 || d.Spans[0].SampleWeight != 4 {
		t.Fatalf("decision %+v", d)
	}
}

func TestLateSpansFollowTheDecision(t *testing.T) {
	s := New(Config{DecidedTTL: time.Minute}, fixedPolicy(pol))
	s.Add(t0, part, []otlp.SpanRow{sp("t", tid(1), "a", "", "svc", otlp.KindServer, 1, otlp.StatusError)}, &ref{})
	s.Add(t0, part, []otlp.SpanRow{sp("t", tid(2), "b", "", "svc", otlp.KindServer, 1, "")}, &ref{})
	s.Tick(t0.Add(10 * time.Second))

	late := s.Add(t0.Add(20*time.Second), part, []otlp.SpanRow{sp("t", tid(1), "c", "a", "svc", otlp.KindInternal, 1, "")}, &ref{})
	if late.Held || len(late.Write) != 1 || late.Write[0].SampleWeight != 1 {
		t.Fatalf("late span of kept trace: %+v", late)
	}
	late = s.Add(t0.Add(20*time.Second), part, []otlp.SpanRow{sp("t", tid(2), "d", "b", "svc", otlp.KindInternal, 1, "")}, &ref{})
	if late.Held || len(late.Write) != 0 || late.Dropped != 1 {
		t.Fatalf("late span of dropped trace: %+v", late)
	}
	// After the TTL the decision is forgotten and a new buffer starts.
	late = s.Add(t0.Add(2*time.Minute), part, []otlp.SpanRow{sp("t", tid(2), "e", "b", "svc", otlp.KindInternal, 1, "")}, &ref{})
	if !late.Held {
		t.Fatalf("after TTL: %+v", late)
	}
	// Tenants are separate even with the same trace ID.
	other := s.Add(t0.Add(2*time.Minute), part, []otlp.SpanRow{sp("other", tid(1), "a", "", "svc", otlp.KindServer, 1, "")}, &ref{})
	if !other.Held {
		t.Fatal("another tenant's trace followed this tenant's decision")
	}
}

func TestTraceLargerThanLimitIsDecidedEarlyAndExcessDropped(t *testing.T) {
	s := New(Config{MaxSpansPerTrace: 3}, fixedPolicy(pol))
	res := s.Add(t0, part, []otlp.SpanRow{
		sp("t", tid(1), "a", "", "svc", otlp.KindServer, 1, otlp.StatusError),
		sp("t", tid(1), "b", "a", "svc", otlp.KindInternal, 1, ""),
		sp("t", tid(1), "c", "a", "svc", otlp.KindInternal, 1, ""),
		sp("t", tid(1), "d", "a", "svc", otlp.KindInternal, 1, ""),
	}, &ref{})
	if !res.Held || res.Dropped != 1 || len(res.Forced) != 1 || !res.Forced[0].Forced || len(res.Forced[0].Spans) != 3 {
		t.Fatalf("result %+v", res)
	}
	late := s.Add(t0, part, []otlp.SpanRow{sp("t", tid(1), "e", "a", "svc", otlp.KindInternal, 1, "")}, &ref{})
	if late.Dropped != 1 || len(late.Write) != 0 {
		t.Fatalf("span beyond the cap after the decision: %+v", late)
	}
}

func TestMaxTracesForcesOldestFirst(t *testing.T) {
	s := New(Config{MaxTraces: 2}, fixedPolicy(pol))
	s.Add(t0, part, []otlp.SpanRow{sp("t", tid(1), "a", "", "svc", otlp.KindServer, 1, "")}, &ref{})
	s.Add(t0.Add(time.Second), part, []otlp.SpanRow{sp("t", tid(2), "b", "", "svc", otlp.KindServer, 1, "")}, &ref{})
	res := s.Add(t0.Add(2*time.Second), part, []otlp.SpanRow{sp("t", tid(3), "c", "", "svc", otlp.KindServer, 1, "")}, &ref{})
	if len(res.Forced) != 1 || res.Forced[0].TraceID != tid(1) || !res.Forced[0].Forced {
		t.Fatalf("forced %+v", res.Forced)
	}
	if st := s.Stats(); st.BufferedTraces != 2 {
		t.Fatalf("stats %+v", st)
	}
	// The forced trace's wheel slot fires later and must not decide it twice.
	got := s.Tick(t0.Add(time.Minute))
	if len(got) != 2 {
		t.Fatalf("tick decisions %d", len(got))
	}
}

func TestDecidePartitionAndAll(t *testing.T) {
	s := New(Config{}, fixedPolicy(pol))
	other := PartitionID{Topic: "spans.v1", Partition: 4}
	s.Add(t0, part, []otlp.SpanRow{sp("t", tid(1), "a", "", "svc", otlp.KindServer, 1, otlp.StatusError)}, &ref{})
	s.Add(t0, other, []otlp.SpanRow{sp("t", tid(2), "b", "", "svc", otlp.KindServer, 1, "")}, &ref{})
	got := s.DecidePartition(t0, part)
	if len(got) != 1 || got[0].TraceID != tid(1) || !got[0].Keep {
		t.Fatalf("partition decisions %+v", got)
	}
	all := s.DecideAll(t0)
	if len(all) != 1 || all[0].TraceID != tid(2) || s.Stats().BufferedTraces != 0 {
		t.Fatalf("all %+v", all)
	}
	if len(s.Tick(t0.Add(time.Hour))) != 0 {
		t.Fatal("decided traces decided again by tick")
	}
}

func TestDecidedLRUIsBounded(t *testing.T) {
	s := New(Config{MaxDecided: 2}, fixedPolicy(pol))
	for i := 1; i <= 3; i++ {
		s.Add(t0, part, []otlp.SpanRow{sp("t", tid(i), "a", "", "svc", otlp.KindServer, 1, "")}, &ref{})
	}
	s.DecideAll(t0)
	if s.Stats().Decided != 2 {
		t.Fatalf("decided %d", s.Stats().Decided)
	}
}

// BenchmarkSampler buffers 100,000 concurrent traces of 10 spans each, then
// decides them, reporting spans/s and bytes per buffered trace.
func BenchmarkSampler(b *testing.B) {
	const traces, perTrace = 100_000, 10
	rows := make([][]otlp.SpanRow, traces)
	for i := range rows {
		id := tid(i + 1)
		rows[i] = make([]otlp.SpanRow, perTrace)
		for j := range perTrace {
			rows[i][j] = sp("t", id, fmt.Sprintf("%016x", j+1), "", "svc", otlp.KindServer, time.Millisecond, "")
		}
	}
	p := pol
	p.BaseRate = 0.1
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		s := New(Config{MaxTraces: traces * 2}, fixedPolicy(p))
		r := &ref{}
		for i := range rows {
			s.Add(t0, part, rows[i], r)
		}
		s.Tick(t0.Add(time.Minute))
	}
	b.ReportMetric(float64(traces*perTrace*b.N)/b.Elapsed().Seconds(), "spans/s")
}
