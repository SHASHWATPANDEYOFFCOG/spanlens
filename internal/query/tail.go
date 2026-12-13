package query

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"spanlens/internal/chstore"
	"spanlens/internal/httpx"
	"spanlens/internal/tenancy"
)

// TailConfig bounds live tail streams.
type TailConfig struct {
	Poll         time.Duration // how often ClickHouse is polled (2 s)
	MaxPerSecond int           // logs sent per second before skipping ahead (200)
	MaxDuration  time.Duration // a stream closes after this (15 min)
	Heartbeat    time.Duration // comment line that keeps proxies from closing an idle stream (15 s)
}

func (c TailConfig) withDefaults() TailConfig {
	if c.Poll <= 0 {
		c.Poll = 2 * time.Second
	}
	if c.MaxPerSecond <= 0 {
		c.MaxPerSecond = 200
	}
	if c.MaxDuration <= 0 {
		c.MaxDuration = 15 * time.Minute
	}
	if c.Heartbeat <= 0 {
		c.Heartbeat = 15 * time.Second
	}
	return c
}

// tailLimiter allows one open stream per caller on this API instance.
type tailLimiter struct {
	mu   sync.Mutex
	open map[string]bool
}

func newTailLimiter() *tailLimiter { return &tailLimiter{open: map[string]bool{}} }

func (l *tailLimiter) acquire(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open[key] {
		return false
	}
	l.open[key] = true
	return true
}

func (l *tailLimiter) release(key string) {
	l.mu.Lock()
	delete(l.open, key)
	l.mu.Unlock()
}

// tail streams new logs as Server-Sent Events. It follows log timestamps:
// a log that arrives late with a timestamp older than the newest one shown
// is found by search, not by the tail.
func (h *Handlers) tail(w http.ResponseWriter, r *http.Request) error {
	p := newParams(r)
	q := chstore.LogQuery{TenantID: tenantOf(r), Service: p.str("service", 256), Tokens: Tokens(p.str("q", 200))}
	if len(q.Tokens) > 8 {
		p.fail("q", "use at most 8 words")
	}
	if err := p.done(); err != nil {
		return err
	}
	pr, _ := tenancy.From(r.Context())
	key := pr.TenantID.String() + "/" + pr.UserID.String() + "/" + pr.KeyID.String()
	if !h.tails.acquire(key) {
		return &httpx.Problem{Type: "/problems/too-many-streams", Title: "Too many live tails", Status: http.StatusTooManyRequests,
			Detail: "Close your other live tail (another tab?) before opening a new one."}
	}
	defer h.tails.release(key)

	rc := http.NewResponseController(w)
	// The server's WriteTimeout would cut the stream; this request lives
	// until MaxDuration or the client leaves.
	_ = rc.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	send := func(event string, v any) bool {
		b, _ := json.Marshal(v)
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil || rc.Flush() != nil {
		return nil
	}

	cfg := h.cfg.Tail
	budget := max(1, int(float64(cfg.MaxPerSecond)*cfg.Poll.Seconds()))
	after := h.now()
	poll := time.NewTicker(cfg.Poll)
	defer poll.Stop()
	beat := time.NewTicker(cfg.Heartbeat)
	defer beat.Stop()
	deadline := time.NewTimer(cfg.MaxDuration)
	defer deadline.Stop()

	for {
		select {
		case <-r.Context().Done():
			return nil
		case <-deadline.C:
			send("end", map[string]string{"reason": "max_duration"})
			return nil
		case <-beat.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil || rc.Flush() != nil {
				return nil
			}
		case <-poll.C:
			logs, err := h.store.LogsSince(r.Context(), q, after, budget+1)
			if err != nil {
				if r.Context().Err() != nil {
					return nil
				}
				h.log.WarnContext(r.Context(), "live tail poll failed", "err", err)
				if !send("error", map[string]string{"message": "Live tail paused: storage did not answer. Retrying."}) {
					return nil
				}
				continue
			}
			skipped := len(logs) > budget
			if skipped {
				logs = logs[:budget]
			}
			for i := range logs {
				if !send("log", logs[i]) {
					return nil
				}
				after = logs[i].Timestamp
			}
			if skipped {
				// Too fast to follow: jump to now and say so.
				now := h.now()
				if !send("dropped", map[string]any{"skipped_until": now, "max_per_second": cfg.MaxPerSecond}) {
					return nil
				}
				after = now
			}
		}
	}
}
