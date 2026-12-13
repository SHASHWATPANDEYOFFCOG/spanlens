// Package quota enforces per-tenant ingest rates with Redis token buckets.
//
// Each ingest replica leases tokens from the tenant's bucket in blocks and
// spends them locally, so the hot path calls Redis about once per block
// instead of once per request. The cost: the cluster-wide limit can be
// exceeded by at most one unspent block per replica (block = min(1000,
// rate/5)), and leased tokens expire after LeaseTTL so idle replicas cannot
// hoard them.
package quota

import (
	"context"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
)

// Signal is what is being counted.
type Signal string

const (
	Spans Signal = "spans"
	Logs  Signal = "logs"
)

// Decision is the result of Allow.
type Decision struct {
	Allowed    bool
	RetryAfter time.Duration
}

// leaseScript refills the bucket from Redis's own clock (so replica clock
// skew does not matter), grants up to ARGV[3] tokens and returns the grant.
// KEYS[1] bucket; ARGV[1] rate per second; ARGV[2] capacity; ARGV[3] wanted.
var leaseScript = redis.NewScript(`
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
local rate = tonumber(ARGV[1])
local cap = tonumber(ARGV[2])
local want = tonumber(ARGV[3])
local b = redis.call('HMGET', KEYS[1], 'tokens', 'ts')
local tokens = tonumber(b[1])
local ts = tonumber(b[2])
if tokens == nil then tokens = cap; ts = now end
if now > ts then tokens = math.min(cap, tokens + (now - ts) * rate / 1000) end
local grant = math.min(want, math.floor(tokens))
if grant < 0 then grant = 0 end
tokens = tokens - grant
redis.call('HSET', KEYS[1], 'tokens', tostring(tokens), 'ts', tostring(now))
redis.call('PEXPIRE', KEYS[1], 60000)
return grant
`)

// Limiter is a per-replica token leaser. It is safe for concurrent use.
type Limiter struct {
	rdb      redis.Scripter
	log      *slog.Logger
	LeaseTTL time.Duration
	now      func() time.Time

	mu      sync.Mutex
	buckets map[string]*local

	rejections *prometheus.CounterVec
	redisErrs  prometheus.Counter
}

type local struct {
	mu       sync.Mutex
	tokens   int
	leasedAt time.Time
}

// NewLimiter registers spanlens_quota_rejections_total and
// spanlens_quota_redis_errors_total on reg (which may be nil in tests).
func NewLimiter(rdb redis.Scripter, log *slog.Logger, reg prometheus.Registerer) *Limiter {
	l := &Limiter{
		rdb: rdb, log: log, LeaseTTL: time.Second, now: time.Now, buckets: map[string]*local{},
		rejections: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "spanlens_quota_rejections_total", Help: "Ingest requests rejected by tenant quota.",
		}, []string{"signal"}),
		redisErrs: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "spanlens_quota_redis_errors_total", Help: "Quota checks that failed open because Redis was unavailable.",
		}),
	}
	if reg != nil {
		reg.MustRegister(l.rejections, l.redisErrs)
	}
	return l
}

// BlockSize is how many tokens one lease asks for.
func BlockSize(rate int) int {
	return max(1, min(1000, rate/5))
}

// Allow spends n tokens of the tenant's bucket for signal, whose rate is
// ratePerSec (bucket capacity is one second of rate). A request larger than
// the capacity costs the whole capacity, so it can still succeed. If Redis
// is unreachable the request is allowed (fail open) and counted: losing
// telemetry is worse than briefly exceeding a quota.
func (l *Limiter) Allow(ctx context.Context, tenantID string, signal Signal, ratePerSec, n int) Decision {
	if n <= 0 {
		return Decision{Allowed: true}
	}
	ratePerSec = max(1, ratePerSec)
	cost := min(n, ratePerSec)
	key := "sl:quota:" + tenantID + ":" + string(signal)

	l.mu.Lock()
	b, ok := l.buckets[key]
	if !ok {
		b = &local{}
		l.buckets[key] = b
	}
	l.mu.Unlock()

	b.mu.Lock()
	defer b.mu.Unlock()
	now := l.now()
	if now.Sub(b.leasedAt) > l.LeaseTTL {
		b.tokens = 0 // stale lease: give nothing back, just stop using it
	}
	if b.tokens < cost {
		want := max(BlockSize(ratePerSec), cost-b.tokens)
		granted, err := leaseScript.Run(ctx, l.rdb, []string{key}, ratePerSec, ratePerSec, want).Int()
		if err != nil {
			l.redisErrs.Inc()
			l.log.WarnContext(ctx, "quota check failed open", slog.String("signal", string(signal)), slog.Any("err", err))
			return Decision{Allowed: true}
		}
		b.tokens += granted
		b.leasedAt = now
	}
	if b.tokens >= cost {
		b.tokens -= cost
		return Decision{Allowed: true}
	}
	l.rejections.WithLabelValues(string(signal)).Inc()
	missing := cost - b.tokens
	wait := time.Duration(math.Ceil(float64(missing)/float64(ratePerSec)*1000)) * time.Millisecond
	return Decision{Allowed: false, RetryAfter: max(wait, time.Second)}
}
