// Package offsets decides which Kafka offsets are safe to commit.
//
// A record is done when everything derived from it has been inserted into
// ClickHouse or deliberately dropped by the sampler. A partition's
// committable offset is the first record that is not done yet, so a crash
// can only cause re-processing, never loss: offsets are committed only
// after the insert.
//
// Each record gets a Ref with a hold count. The creator holds it while
// processing; the sampler and the writer take their own holds; when the
// count reaches zero the record is done.
package offsets

import (
	"sync"

	"github.com/twmb/franz-go/pkg/kgo"
)

// TP is a topic partition.
type TP struct {
	Topic     string
	Partition int32
}

type rec struct {
	offset int64
	epoch  int32
	done   bool
}

type part struct {
	recs      []*rec // in offset order; done records at the head are trimmed
	committed int64  // last offset returned by Committable (next to read), -1 if none
}

// Tracker is safe for concurrent use.
type Tracker struct {
	mu    sync.Mutex
	parts map[TP]*part
}

// New creates an empty tracker.
func New() *Tracker { return &Tracker{parts: map[TP]*part{}} }

// Ref counts the outstanding work for one record.
type Ref struct {
	t     *Tracker
	tp    TP
	r     *rec
	holds int
}

// Track registers a consumed record (records of one partition must be
// tracked in offset order) and returns a Ref with one hold for the caller.
func (t *Tracker) Track(topic string, partition int32, offset int64, epoch int32) *Ref {
	t.mu.Lock()
	defer t.mu.Unlock()
	tp := TP{topic, partition}
	p, ok := t.parts[tp]
	if !ok {
		p = &part{committed: -1}
		t.parts[tp] = p
	}
	r := &rec{offset: offset, epoch: epoch}
	p.recs = append(p.recs, r)
	return &Ref{t: t, tp: tp, r: r, holds: 1}
}

// Hold adds one hold.
func (r *Ref) Hold() {
	r.t.mu.Lock()
	r.holds++
	r.t.mu.Unlock()
}

// Release drops one hold; at zero the record is done.
func (r *Ref) Release() {
	r.t.mu.Lock()
	defer r.t.mu.Unlock()
	r.holds--
	if r.holds == 0 {
		r.r.done = true
	} else if r.holds < 0 {
		panic("offsets: Ref released more times than held")
	}
}

// Committable returns, for each partition whose safe offset moved since the
// last call, the offset to commit (the next record to read after a restart).
func (t *Tracker) Committable() map[string]map[int32]kgo.EpochOffset {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out map[string]map[int32]kgo.EpochOffset
	for tp, p := range t.parts {
		i := 0
		var last *rec
		for i < len(p.recs) && p.recs[i].done {
			last = p.recs[i]
			i++
		}
		if last == nil {
			continue
		}
		clear(p.recs[:i])
		p.recs = p.recs[i:]
		next := last.offset + 1
		if next == p.committed {
			continue
		}
		p.committed = next
		if out == nil {
			out = map[string]map[int32]kgo.EpochOffset{}
		}
		if out[tp.Topic] == nil {
			out[tp.Topic] = map[int32]kgo.EpochOffset{}
		}
		out[tp.Topic][tp.Partition] = kgo.EpochOffset{Epoch: last.epoch, Offset: next}
	}
	return out
}

// Pending reports how many tracked records are not yet done.
func (t *Tracker) Pending() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for _, p := range t.parts {
		for _, r := range p.recs {
			if !r.done {
				n++
			}
		}
	}
	return n
}

// Forget drops a revoked partition's state. Call it after committing what
// was committable: the new owner resumes from the committed offset.
func (t *Tracker) Forget(topic string, partition int32) {
	t.mu.Lock()
	delete(t.parts, TP{topic, partition})
	t.mu.Unlock()
}
