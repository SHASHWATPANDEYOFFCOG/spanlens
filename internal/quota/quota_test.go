package quota

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/redis/go-redis/v9"
)

// miniredis runs Lua with real Redis semantics in-process; the testcontainers
// Redis integration test covers the real server.
func setup(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return mr, rdb
}

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestAllowWithinAndAboveRate(t *testing.T) {
	mr, rdb := setup(t)
	start := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	mr.SetTime(start)
	l := NewLimiter(rdb, discard, prometheus.NewRegistry())
	l.now = func() time.Time { return start }
	ctx := context.Background()

	// rate 100/s: capacity 100. Ten requests of 10 fit, the eleventh does not.
	for i := range 10 {
		if d := l.Allow(ctx, "t1", Spans, 100, 10); !d.Allowed {
			t.Fatalf("request %d rejected", i)
		}
	}
	d := l.Allow(ctx, "t1", Spans, 100, 10)
	if d.Allowed || d.RetryAfter < time.Second {
		t.Fatalf("over-rate request: %+v", d)
	}
	if got := testutil.ToFloat64(l.rejections.WithLabelValues("spans")); got != 1 {
		t.Fatalf("rejections = %v", got)
	}

	// Half a second later 50 tokens have refilled.
	mr.SetTime(start.Add(500 * time.Millisecond))
	l.now = func() time.Time { return start.Add(500 * time.Millisecond) }
	if d := l.Allow(ctx, "t1", Spans, 100, 40); !d.Allowed {
		t.Fatalf("after refill: %+v", d)
	}
	// Signals and tenants have separate buckets.
	if d := l.Allow(ctx, "t1", Logs, 100, 100); !d.Allowed {
		t.Fatal("logs bucket shared with spans")
	}
	if d := l.Allow(ctx, "t2", Spans, 100, 100); !d.Allowed {
		t.Fatal("tenants share a bucket")
	}
}

func TestTwoReplicasShareTheBucket(t *testing.T) {
	mr, rdb := setup(t)
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	mr.SetTime(now)
	a := NewLimiter(rdb, discard, nil)
	b := NewLimiter(rdb, discard, nil)
	a.now = func() time.Time { return now }
	b.now = a.now
	ctx := context.Background()

	// Time is frozen, so nothing refills: 200 rounds drain every lease.
	allowed := 0
	for range 200 {
		for _, l := range []*Limiter{a, b} {
			if l.Allow(ctx, "t", Spans, 1000, 10).Allowed {
				allowed += 10
			}
		}
	}
	// Capacity is 1000 tokens; leasing may not hand out more than that in total.
	if allowed != 1000 {
		t.Fatalf("allowed %d spans across replicas, want exactly the 1000-token capacity", allowed)
	}
}

func TestLargeRequestCostsAtMostCapacity(t *testing.T) {
	mr, rdb := setup(t)
	mr.SetTime(time.Now())
	l := NewLimiter(rdb, discard, nil)
	if !l.Allow(context.Background(), "t", Spans, 100, 5000).Allowed {
		t.Fatal("request larger than capacity can never succeed")
	}
	if l.Allow(context.Background(), "t", Spans, 100, 1).Allowed {
		t.Fatal("bucket should be empty after a capacity-sized request")
	}
}

func TestStaleLeaseIsDropped(t *testing.T) {
	mr, rdb := setup(t)
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	mr.SetTime(now)
	l := NewLimiter(rdb, discard, nil)
	l.now = func() time.Time { return now }
	ctx := context.Background()
	l.Allow(ctx, "t", Spans, 1000, 1) // leases a block of 200, spends 1
	if got := l.buckets["sl:quota:t:spans"].tokens; got != 199 {
		t.Fatalf("local tokens = %d, want 199", got)
	}
	l.now = func() time.Time { return now.Add(2 * time.Second) }
	mr.SetTime(now.Add(2 * time.Second))
	l.Allow(ctx, "t", Spans, 1000, 1)
	if got := l.buckets["sl:quota:t:spans"].tokens; got != 199 {
		t.Fatalf("after stale lease local tokens = %d, want a fresh 200-1", got)
	}
}

func TestFailOpenWhenRedisDown(t *testing.T) {
	mr, rdb := setup(t)
	mr.Close()
	reg := prometheus.NewRegistry()
	l := NewLimiter(rdb, discard, reg)
	if !l.Allow(context.Background(), "t", Spans, 10, 5).Allowed {
		t.Fatal("did not fail open")
	}
	if got := testutil.ToFloat64(l.redisErrs); got != 1 {
		t.Fatalf("redis errors = %v", got)
	}
}

func TestBlockSize(t *testing.T) {
	for rate, want := range map[int]int{1: 1, 4: 1, 100: 20, 5000: 1000, 100000: 1000} {
		if got := BlockSize(rate); got != want {
			t.Errorf("BlockSize(%d) = %d, want %d", rate, got, want)
		}
	}
}
