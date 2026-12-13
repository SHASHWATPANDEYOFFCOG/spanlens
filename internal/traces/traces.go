// Package traces turns a trace's stored spans into what the waterfall
// shows: a tree in depth-first order, clock-skew adjustments and the
// critical path. It is pure: no I/O, no clocks, fully unit-tested.
package traces

import (
	"fmt"
	"sort"
	"time"

	"spanlens/internal/otlp"
)

// SkewTolerance is how far a child may start before its parent before the
// difference is treated as clock skew between hosts rather than real.
const SkewTolerance = time.Millisecond

// Event is a span event as the API returns it.
type Event struct {
	Time       time.Time         `json:"time"`
	Name       string            `json:"name"`
	Attributes map[string]string `json:"attributes"`
}

// Span is one row of the waterfall.
type Span struct {
	SpanID             string            `json:"span_id"`
	ParentSpanID       string            `json:"parent_span_id,omitempty"`
	ServiceName        string            `json:"service_name"`
	SpanName           string            `json:"span_name"`
	SpanKind           string            `json:"span_kind"`
	StatusCode         string            `json:"status_code"`
	StatusMessage      string            `json:"status_message,omitempty"`
	Start              time.Time         `json:"start"`
	DurationMs         float64           `json:"duration_ms"`
	OffsetMs           float64           `json:"offset_ms"`
	Depth              int               `json:"depth"`
	Orphan             bool              `json:"orphan,omitempty"`
	SkewAdjustedMs     float64           `json:"skew_adjusted_ms,omitempty"`
	SelfTimeMs         float64           `json:"self_time_ms,omitempty"`
	OnCriticalPath     bool              `json:"on_critical_path,omitempty"`
	ResourceAttributes map[string]string `json:"resource_attributes"`
	Attributes         map[string]string `json:"attributes"`
	Events             []Event           `json:"events"`
}

// Trace is the assembled trace.
type Trace struct {
	TraceID      string    `json:"trace_id"`
	Start        time.Time `json:"start"`
	DurationMs   float64   `json:"duration_ms"`
	Services     []string  `json:"services"`
	Error        bool      `json:"error"`
	SampleWeight float32   `json:"sample_weight"`
	Spans        []Span    `json:"spans"`
	CriticalPath []string  `json:"critical_path"`
	Warnings     []string  `json:"warnings"`
	Truncated    bool      `json:"truncated,omitempty"`
}

type node struct {
	row      *otlp.SpanRow
	start    time.Time // display start (after skew shifts)
	end      time.Time
	shift    time.Duration
	children []*node
	orphan   bool
	depth    int
	self     time.Duration
	critical bool
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// Assemble builds the trace view. Duplicate span IDs (possible after a
// replayed insert, see docs/adr) are dropped, keeping the first row.
func Assemble(traceID string, rows []otlp.SpanRow) Trace {
	t := Trace{TraceID: traceID, Spans: []Span{}, CriticalPath: []string{}, Warnings: []string{}}
	if len(rows) == 0 {
		return t
	}

	byID := make(map[string]*node, len(rows))
	nodes := make([]*node, 0, len(rows))
	dupes := 0
	for i := range rows {
		r := &rows[i]
		if _, seen := byID[r.SpanID]; seen {
			dupes++
			continue
		}
		n := &node{row: r, start: r.Timestamp, end: r.End()}
		byID[r.SpanID] = n
		nodes = append(nodes, n)
	}
	if dupes > 0 {
		t.Warnings = append(t.Warnings, fmt.Sprintf("%d duplicate span rows ignored", dupes))
	}

	var top []*node
	orphans := 0
	for _, n := range nodes {
		p := n.row.ParentSpanID
		switch parent, ok := byID[p]; {
		case p == "":
			top = append(top, n)
		case ok && parent != n:
			parent.children = append(parent.children, n)
		default:
			n.orphan = true
			orphans++
			top = append(top, n)
		}
	}
	if orphans > 0 {
		t.Warnings = append(t.Warnings, fmt.Sprintf("%d spans reference a parent that was not received; shown under the trace root", orphans))
	}
	// A cycle (a -> b -> a) leaves spans unreachable from any root. Attach
	// them as orphans so nothing disappears.
	reach := 0
	var mark func(n *node, seen map[*node]bool)
	mark = func(n *node, seen map[*node]bool) {
		if seen[n] {
			return
		}
		seen[n] = true
		reach++
		for _, c := range n.children {
			mark(c, seen)
		}
	}
	seen := make(map[*node]bool, len(nodes))
	for _, n := range top {
		mark(n, seen)
	}
	if reach < len(nodes) {
		for _, n := range nodes {
			if !seen[n] {
				n.orphan = true
				n.children = nil
				top = append(top, n)
			}
		}
		t.Warnings = append(t.Warnings, "span parent links form a cycle; affected spans are shown under the trace root")
	}

	sortByStart(top)
	skewed := 0
	for _, n := range top {
		skewed += adjust(n, 0, 0)
	}
	if skewed > 0 {
		t.Warnings = append(t.Warnings, fmt.Sprintf("%d spans started before their parent by more than %s (clock skew between hosts); their subtrees were shifted to start inside the parent", skewed, SkewTolerance))
	}

	start, end := top[0].start, top[0].end
	for _, n := range nodes {
		if n.start.Before(start) {
			start = n.start
		}
		if n.end.After(end) {
			end = n.end
		}
	}
	t.Start, t.DurationMs = start, ms(end.Sub(start))

	// The synthetic root spans the whole trace and holds every top-level
	// span, so traces with orphans or several roots still get one path.
	root := &node{start: start, end: end, children: top}
	var path []*node
	critical(root, end, &path)
	for _, n := range path {
		if n.row != nil {
			t.CriticalPath = append(t.CriticalPath, n.row.SpanID)
		}
	}

	services := map[string]bool{}
	var emit func(n *node)
	emit = func(n *node) {
		r := n.row
		services[r.ServiceName] = true
		if r.IsError() {
			t.Error = true
		}
		if t.SampleWeight == 0 || r.SampleWeight > t.SampleWeight {
			t.SampleWeight = r.SampleWeight
		}
		s := Span{
			SpanID: r.SpanID, ParentSpanID: r.ParentSpanID, ServiceName: r.ServiceName,
			SpanName: r.SpanName, SpanKind: r.SpanKind, StatusCode: r.StatusCode,
			StatusMessage: r.StatusMessage, Start: n.start, DurationMs: ms(n.end.Sub(n.start)),
			OffsetMs: ms(n.start.Sub(start)), Depth: n.depth, Orphan: n.orphan,
			SkewAdjustedMs: ms(n.shift), OnCriticalPath: n.critical,
			ResourceAttributes: nonNil(r.ResourceAttributes), Attributes: nonNil(r.SpanAttributes),
			Events: make([]Event, 0, len(r.Events)),
		}
		if n.critical {
			s.SelfTimeMs = ms(n.self)
		}
		for _, e := range r.Events {
			s.Events = append(s.Events, Event{Time: e.Time.Add(n.shift), Name: e.Name, Attributes: nonNil(e.Attributes)})
		}
		t.Spans = append(t.Spans, s)
		for _, c := range n.children {
			emit(c)
		}
	}
	for _, n := range top {
		emit(n)
	}
	for s := range services {
		t.Services = append(t.Services, s)
	}
	sort.Strings(t.Services)
	return t
}

func nonNil(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func sortByStart(ns []*node) {
	sort.SliceStable(ns, func(i, j int) bool {
		if !ns[i].start.Equal(ns[j].start) {
			return ns[i].start.Before(ns[j].start)
		}
		return ns[i].row.SpanID < ns[j].row.SpanID
	})
}

// adjust sets depths and applies inherited and new skew shifts top-down.
// It returns how many spans got a new shift (subtree roots only).
func adjust(n *node, depth int, inherited time.Duration) int {
	n.depth = depth
	n.shift = inherited
	n.start = n.start.Add(inherited)
	n.end = n.end.Add(inherited)
	count := 0
	for _, c := range n.children {
		shift := inherited
		lead := n.start.Sub(c.start.Add(inherited))
		if lead > SkewTolerance && c.row.ServiceName != n.row.ServiceName {
			shift += lead
			count++
		}
		count += adjust(c, depth+1, shift)
	}
	sortByStart(n.children)
	return count
}

// critical walks backwards from cursor: it repeatedly takes the child that
// finishes last before the cursor, charges the gap after it to n as self
// time, recurses into it and moves the cursor to the child's start.
// Children are sorted by end time once, so the walk is O(n log n) overall.
func critical(n *node, cursor time.Time, path *[]*node) {
	n.critical = true
	*path = append(*path, n)
	kids := make([]*node, len(n.children))
	copy(kids, n.children)
	sort.SliceStable(kids, func(i, j int) bool { return kids[i].end.After(kids[j].end) })

	for _, c := range kids {
		if !c.start.Before(cursor) {
			continue // starts after the part of n still to explain
		}
		end := c.end
		if end.After(cursor) {
			end = cursor // overlaps a later critical child (or outlives n)
		}
		n.self += cursor.Sub(end)
		critical(c, end, path)
		cursor = c.start
		if !cursor.After(n.start) {
			break
		}
	}
	if cursor.After(n.start) {
		n.self += cursor.Sub(n.start)
	}
}
