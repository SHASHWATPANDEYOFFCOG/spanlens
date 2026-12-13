// Package sampler is Spanlens's tail-based sampler. It buffers the spans of
// each trace until a decision deadline, then keeps the whole trace if it
// has an error, if an entry span was slower than its service's threshold, or
// if a deterministic hash of the trace ID falls under the base rate.
//
// It is pure (no I/O, no goroutines, injected clock) so every rule is
// unit-tested. The caller serialises access.
//
// Data structures:
//   - buffers: map from trace key to the trace's buffered spans.
//   - wheel: a timing wheel of 1-second slots holding trace keys due for a
//     decision at firstSeen + decision wait. Ticking pops every slot up to
//     now, so scheduling and expiry are O(1) per trace.
//   - order: insertion order of buffered traces, so a forced decision under
//     memory pressure takes the oldest trace first.
//   - decided: an LRU of recent decisions (TTL), so spans that arrive after
//     a decision follow it instead of starting a new, partial trace.
package sampler

import (
	"container/list"
	"encoding/binary"
	"encoding/hex"
	"time"

	"spanlens/internal/otlp"
	"spanlens/internal/presample"
)

// Policy is one tenant's sampling policy.
type Policy struct {
	BaseRate     float64                  // 0..1 share of ordinary traces kept
	Slow         map[string]time.Duration // per-service entry-span threshold; key "*" is the default
	DecisionWait time.Duration
}

// Config bounds memory.
type Config struct {
	MaxTraces        int           // traces buffered at once (default 200,000)
	MaxSpansPerTrace int           // spans kept per trace (default 5,000)
	DecidedTTL       time.Duration // how long late spans follow a decision (default 5 min)
	MaxDecided       int           // decisions remembered (default 1,000,000)
}

// Reason explains a decision. Forced is recorded separately because a
// forced decision still keeps or drops for one of the other reasons.
type Reason string

const (
	ReasonError         Reason = "error"
	ReasonSlow          Reason = "slow"
	ReasonProbabilistic Reason = "probabilistic"
	ReasonDropped       Reason = "dropped"
)

// Ref is held while a record's spans are buffered (see offsets.Ref). Hold
// lets the caller pass the same refs on to the writer.
type Ref interface {
	Hold()
	Release()
}

// PartitionID identifies where a trace's records came from, so a revoked
// partition's traces can be decided and flushed before offsets move.
type PartitionID struct {
	Topic     string
	Partition int32
}

// Decision is the outcome for one trace.
type Decision struct {
	TenantID string
	TraceID  string
	Keep     bool
	Reason   Reason
	Forced   bool
	Weight   float32
	// Spans to write (nil when dropped), with SampleWeight already set.
	Spans []otlp.SpanRow
	// Edges are computed from all buffered spans, kept or not.
	Edges []presample.Edge
	// Refs held by the buffer; the caller releases them once Spans are
	// handed to the writer (which holds them itself until they are stored).
	Refs []Ref
}

// AddResult tells the caller what happened to one record's spans.
type AddResult struct {
	// Held: the sampler buffered the spans and holds ref until the decision.
	Held bool
	// Write: spans of an already-kept trace, to write now.
	Write []otlp.SpanRow
	// Dropped spans: of an already-dropped trace, or beyond MaxSpansPerTrace.
	Dropped int
	// Decisions forced by memory limits while adding.
	Forced []Decision
}

type traceKey struct {
	tenant string
	trace  string
}

type buffer struct {
	key       traceKey
	part      PartitionID
	spans     []otlp.SpanRow
	refs      []Ref
	firstSeen time.Time
	hasError  bool
	slow      bool
	elem      *list.Element // in order
	slot      int64
}

type decided struct {
	keep   bool
	weight float32
	spans  int
	exp    time.Time
	elem   *list.Element
}

// Stats are exported as metrics by the caller.
type Stats struct {
	BufferedTraces int
	BufferedSpans  int
	Decided        int
}

// Sampler is not safe for concurrent use.
type Sampler struct {
	cfg    Config
	policy func(tenant string) Policy

	buffers  map[traceKey]*buffer
	order    *list.List // of *buffer, oldest first
	wheel    map[int64][]traceKey
	lastTick int64
	spans    int

	decided      map[traceKey]*decided
	decidedOrder *list.List // of traceKey, oldest first
}

// New creates a sampler. policy must return quickly (it is called per trace).
func New(cfg Config, policy func(tenant string) Policy) *Sampler {
	if cfg.MaxTraces <= 0 {
		cfg.MaxTraces = 200_000
	}
	if cfg.MaxSpansPerTrace <= 0 {
		cfg.MaxSpansPerTrace = 5_000
	}
	if cfg.DecidedTTL <= 0 {
		cfg.DecidedTTL = 5 * time.Minute
	}
	if cfg.MaxDecided <= 0 {
		cfg.MaxDecided = 1_000_000
	}
	return &Sampler{
		cfg: cfg, policy: policy,
		buffers: map[traceKey]*buffer{}, order: list.New(), wheel: map[int64][]traceKey{},
		decided: map[traceKey]*decided{}, decidedOrder: list.New(),
	}
}

// Stats reports current buffer sizes.
func (s *Sampler) Stats() Stats {
	return Stats{BufferedTraces: len(s.buffers), BufferedSpans: s.spans, Decided: len(s.decided)}
}

// Add offers the spans of one Kafka record. All spans in one call share a
// tenant and trace ID (ingest groups them that way).
func (s *Sampler) Add(now time.Time, part PartitionID, spans []otlp.SpanRow, ref Ref) AddResult {
	if len(spans) == 0 {
		return AddResult{}
	}
	key := traceKey{tenant: spans[0].TenantID, trace: spans[0].TraceID}
	s.expireDecided(now)

	if d, ok := s.decided[key]; ok {
		room := max(0, s.cfg.MaxSpansPerTrace-d.spans)
		take := min(room, len(spans))
		d.spans += take
		res := AddResult{Dropped: len(spans) - take}
		if !d.keep {
			res.Dropped = len(spans)
			return res
		}
		res.Write = withWeight(spans[:take], d.weight)
		return res
	}

	b, ok := s.buffers[key]
	if !ok {
		pol := s.policy(key.tenant)
		b = &buffer{key: key, part: part, firstSeen: now}
		b.slot = now.Add(pol.DecisionWait).Unix()
		if b.slot <= s.lastTick {
			b.slot = s.lastTick + 1
		}
		s.wheel[b.slot] = append(s.wheel[b.slot], key)
		b.elem = s.order.PushBack(b)
		s.buffers[key] = b
	}
	room := s.cfg.MaxSpansPerTrace - len(b.spans)
	take := min(room, len(spans))
	res := AddResult{Dropped: len(spans) - take}
	if take > 0 {
		pol := s.policy(key.tenant)
		for i := range spans[:take] {
			sp := &spans[i]
			if sp.IsError() {
				b.hasError = true
			}
			if sp.IsEntry() && isSlow(pol, sp) {
				b.slow = true
			}
		}
		b.spans = append(b.spans, spans[:take]...)
		b.refs = append(b.refs, ref)
		s.spans += take
		res.Held = true
	}
	if len(b.spans) >= s.cfg.MaxSpansPerTrace {
		// Trace too large: decide now; later spans follow the decision and
		// anything over the cap is dropped and counted.
		res.Forced = append(res.Forced, s.decide(b, true, now))
	}
	for len(s.buffers) > s.cfg.MaxTraces {
		oldest := s.order.Front().Value.(*buffer) //nolint:forcetypeassert // only *buffer is stored
		res.Forced = append(res.Forced, s.decide(oldest, true, now))
	}
	return res
}

func isSlow(p Policy, sp *otlp.SpanRow) bool {
	th, ok := p.Slow[sp.ServiceName]
	if !ok {
		th, ok = p.Slow["*"]
	}
	return ok && th > 0 && time.Duration(sp.DurationNs) > th //nolint:gosec // G115: durations under 292 years
}

// Tick decides every trace whose deadline is at or before now.
func (s *Sampler) Tick(now time.Time) []Decision {
	s.expireDecided(now)
	var out []Decision
	cur := now.Unix()
	if s.lastTick == 0 {
		s.lastTick = cur - 1
		for slot := range s.wheel {
			s.lastTick = min(s.lastTick, slot-1)
		}
	}
	for slot := s.lastTick + 1; slot <= cur; slot++ {
		for _, key := range s.wheel[slot] {
			if b, ok := s.buffers[key]; ok && b.slot == slot {
				out = append(out, s.decide(b, false, now))
			}
		}
		delete(s.wheel, slot)
	}
	s.lastTick = cur
	return out
}

// DecidePartition decides every buffered trace from a revoked partition.
func (s *Sampler) DecidePartition(now time.Time, p PartitionID) []Decision {
	var out []Decision
	for e := s.order.Front(); e != nil; {
		next := e.Next()
		if b := e.Value.(*buffer); b.part == p { //nolint:forcetypeassert // only *buffer is stored
			out = append(out, s.decide(b, true, now))
		}
		e = next
	}
	return out
}

// DecideAll decides everything (shutdown).
func (s *Sampler) DecideAll(now time.Time) []Decision {
	var out []Decision
	for s.order.Len() > 0 {
		out = append(out, s.decide(s.order.Front().Value.(*buffer), true, now)) //nolint:forcetypeassert // only *buffer is stored
	}
	return out
}

func (s *Sampler) decide(b *buffer, forced bool, now time.Time) Decision {
	pol := s.policy(b.key.tenant)
	d := Decision{TenantID: b.key.tenant, TraceID: b.key.trace, Forced: forced, Refs: b.refs, Edges: presample.Edges(b.spans)}
	switch {
	case b.hasError:
		d.Keep, d.Reason, d.Weight = true, ReasonError, 1
	case b.slow:
		d.Keep, d.Reason, d.Weight = true, ReasonSlow, 1
	case Keep(b.key.trace, pol.BaseRate):
		d.Keep, d.Reason, d.Weight = true, ReasonProbabilistic, float32(1/pol.BaseRate)
	default:
		d.Reason = ReasonDropped
	}
	if d.Keep {
		d.Spans = withWeight(b.spans, d.Weight)
	}

	s.spans -= len(b.spans)
	s.order.Remove(b.elem)
	delete(s.buffers, b.key)
	// The wheel entry is left in place; Tick skips keys that are gone.

	s.remember(b.key, d.Keep, d.Weight, len(b.spans), now)
	return d
}

func (s *Sampler) remember(key traceKey, keep bool, weight float32, spans int, now time.Time) {
	e := &decided{keep: keep, weight: weight, spans: spans, exp: now.Add(s.cfg.DecidedTTL)}
	e.elem = s.decidedOrder.PushBack(key)
	s.decided[key] = e
	for len(s.decided) > s.cfg.MaxDecided {
		s.forgetOldestDecision()
	}
}

func (s *Sampler) forgetOldestDecision() {
	front := s.decidedOrder.Front()
	key := front.Value.(traceKey) //nolint:forcetypeassert // only traceKey is stored
	s.decidedOrder.Remove(front)
	delete(s.decided, key)
}

func (s *Sampler) expireDecided(now time.Time) {
	for s.decidedOrder.Len() > 0 {
		key := s.decidedOrder.Front().Value.(traceKey) //nolint:forcetypeassert // only traceKey is stored
		if now.Before(s.decided[key].exp) {
			return
		}
		s.forgetOldestDecision()
	}
}

func withWeight(spans []otlp.SpanRow, w float32) []otlp.SpanRow {
	out := make([]otlp.SpanRow, len(spans))
	copy(out, spans)
	for i := range out {
		out[i].SampleWeight = w
	}
	return out
}

// Keep is the deterministic probabilistic rule: the low 8 bytes of a W3C
// trace ID are random, so (as uint64) mod 10,000 is uniform. Every
// processor, and any upstream collector using the same rule, makes the
// same choice for a given trace.
func Keep(traceIDHex string, rate float64) bool {
	if rate >= 1 {
		return true
	}
	if rate <= 0 || len(traceIDHex) != 32 {
		return false
	}
	raw, err := hex.DecodeString(traceIDHex[16:])
	if err != nil {
		return false
	}
	return binary.BigEndian.Uint64(raw)%10_000 < uint64(rate*10_000)
}
