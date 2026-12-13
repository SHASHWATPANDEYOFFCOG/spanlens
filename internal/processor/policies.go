package processor

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"sync/atomic"
	"time"

	"spanlens/internal/pgstore"
	"spanlens/internal/sampler"
)

// PolicyLister reads every tenant's sampling policy (pgstore.Queries).
type PolicyLister interface {
	ListSamplingPolicies(ctx context.Context) ([]pgstore.ListSamplingPoliciesRow, error)
}

// Policies caches sampling policies in memory and swaps the whole map on
// refresh, so the sampler's hot path reads it without locks.
type Policies struct {
	lister PolicyLister
	def    sampler.Policy
	log    *slog.Logger
	cur    atomic.Pointer[map[string]sampler.Policy]
}

// DefaultBaseRate matches the column default in sampling_policies.
const DefaultBaseRate = 0.1

// NewPolicies returns a cache whose fallback (for tenants without a row, for
// example in the seconds after signup) is the schema default.
func NewPolicies(lister PolicyLister, decisionWait time.Duration, log *slog.Logger) *Policies {
	p := &Policies{lister: lister, log: log, def: sampler.Policy{BaseRate: DefaultBaseRate, DecisionWait: decisionWait}}
	empty := map[string]sampler.Policy{}
	p.cur.Store(&empty)
	return p
}

// Get returns a tenant's policy.
func (p *Policies) Get(tenant string) sampler.Policy {
	if pol, ok := (*p.cur.Load())[tenant]; ok {
		return pol
	}
	return p.def
}

// Load reads all policies once. On error the previous map stays in use.
func (p *Policies) Load(ctx context.Context) error {
	rows, err := p.lister.ListSamplingPolicies(ctx)
	if err != nil {
		return err
	}
	m := make(map[string]sampler.Policy, len(rows))
	for _, r := range rows {
		m[r.TenantID.String()] = PolicyFromRow(r, p.def.DecisionWait)
	}
	p.cur.Store(&m)
	return nil
}

// Run refreshes every interval until ctx ends.
func (p *Policies) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := p.Load(ctx); err != nil && ctx.Err() == nil {
				p.log.Warn("sampling policy refresh failed; keeping previous policies", "err", err)
			}
		}
	}
}

// PolicyFromRow converts a row. slow_threshold_ms is a JSON object of
// service name to milliseconds ("*" applies to every other service);
// entries that are not positive numbers are ignored rather than failing the
// whole tenant.
func PolicyFromRow(r pgstore.ListSamplingPoliciesRow, fallbackWait time.Duration) sampler.Policy {
	pol := sampler.Policy{
		BaseRate:     math.Min(1, math.Max(0, r.BaseRate)),
		DecisionWait: time.Duration(r.DecisionWaitMs) * time.Millisecond,
	}
	if pol.DecisionWait <= 0 {
		pol.DecisionWait = fallbackWait
	}
	var raw map[string]float64
	if json.Unmarshal(r.SlowThresholdMs, &raw) == nil && len(raw) > 0 {
		pol.Slow = make(map[string]time.Duration, len(raw))
		for svc, ms := range raw {
			if ms > 0 && ms < 24*3600*1000 {
				pol.Slow[svc] = time.Duration(ms * float64(time.Millisecond))
			}
		}
	}
	return pol
}
