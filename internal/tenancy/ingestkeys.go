package tenancy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"spanlens/internal/auth"
	"spanlens/internal/pgstore"
)

// ErrBadIngestKey means the credential is missing, malformed, unknown,
// revoked, the wrong kind or wrong. Callers return 401 without saying which.
var ErrBadIngestKey = errors.New("invalid ingest key")

// IngestTenant is what ingest needs to accept data for one key.
type IngestTenant struct {
	ID              string
	KeyID           uuid.UUID
	SpansPerSec     int
	LogsPerSec      int
	MaxPayloadBytes int64
	TracesDays      uint16
	LogsDays        uint16
}

// IngestKeyCacheTTL is how long ingest caches a key's tenant, quota and
// retention; a settings change reaches ingest within this time.
const IngestKeyCacheTTL = 30 * time.Second

// IngestKeyLookup loads a key and its tenant's limits by prefix.
type IngestKeyLookup func(ctx context.Context, prefix string) (pgstore.GetIngestKeyRow, error)

// IngestKeyResolver authenticates ingest keys with an in-memory cache so
// the hot path does not query PostgreSQL per request. A revoked key or a
// changed quota takes effect within PositiveTTL.
type IngestKeyResolver struct {
	lookup      IngestKeyLookup
	PositiveTTL time.Duration
	NegativeTTL time.Duration
	now         func() time.Time

	mu    sync.Mutex
	cache map[string]keyEntry // keyed by the full key's SHA-256, never the plaintext
}

type keyEntry struct {
	tenant  IngestTenant
	ok      bool
	expires time.Time
}

const maxCachedKeys = 10_000

// NewIngestKeyResolver caches valid keys for 30 s and invalid ones for 5 s.
func NewIngestKeyResolver(lookup IngestKeyLookup) *IngestKeyResolver {
	return &IngestKeyResolver{lookup: lookup, PositiveTTL: IngestKeyCacheTTL, NegativeTTL: 5 * time.Second, now: time.Now, cache: map[string]keyEntry{}}
}

// Resolve authenticates an Authorization header value ("Bearer sl_ingest_...").
func (r *IngestKeyResolver) Resolve(ctx context.Context, header string) (IngestTenant, error) {
	raw, ok := strings.CutPrefix(strings.TrimSpace(header), "Bearer ")
	if !ok {
		// gRPC metadata and some exporters lowercase the scheme.
		raw, ok = strings.CutPrefix(strings.TrimSpace(header), "bearer ")
	}
	if !ok {
		return IngestTenant{}, ErrBadIngestKey
	}
	parsed, err := auth.ParseAPIKey(strings.TrimSpace(raw))
	if err != nil || parsed.Kind != auth.KeyIngest {
		return IngestTenant{}, ErrBadIngestKey
	}
	cacheKey := string(auth.HashAPIKey(raw))
	now := r.now()

	r.mu.Lock()
	e, hit := r.cache[cacheKey]
	r.mu.Unlock()
	if hit && now.Before(e.expires) {
		if !e.ok {
			return IngestTenant{}, ErrBadIngestKey
		}
		return e.tenant, nil
	}

	t, err := r.load(ctx, raw, parsed.Prefix)
	if err != nil && !errors.Is(err, ErrBadIngestKey) {
		return IngestTenant{}, err // database trouble: do not cache
	}
	entry := keyEntry{tenant: t, ok: err == nil, expires: now.Add(r.PositiveTTL)}
	if err != nil {
		entry.expires = now.Add(r.NegativeTTL)
	}
	r.mu.Lock()
	if len(r.cache) >= maxCachedKeys {
		for k, v := range r.cache { // drop expired entries, then anything, to stay bounded
			if !now.Before(v.expires) || len(r.cache) >= maxCachedKeys {
				delete(r.cache, k)
			}
			if len(r.cache) < maxCachedKeys/2 {
				break
			}
		}
	}
	r.cache[cacheKey] = entry
	r.mu.Unlock()
	return t, err
}

func (r *IngestKeyResolver) load(ctx context.Context, raw, prefix string) (IngestTenant, error) {
	row, err := r.lookup(ctx, prefix)
	if pgstore.IsNotFound(err) {
		return IngestTenant{}, ErrBadIngestKey
	}
	if err != nil {
		return IngestTenant{}, fmt.Errorf("load ingest key: %w", err)
	}
	if row.RevokedAt != nil || row.Kind != string(auth.KeyIngest) || !auth.APIKeyMatches(raw, row.KeyHash) {
		return IngestTenant{}, ErrBadIngestKey
	}
	return IngestTenant{
		ID:              row.TenantID.String(),
		KeyID:           row.ID,
		SpansPerSec:     int(row.SpansPerSec),
		LogsPerSec:      int(row.LogsPerSec),
		MaxPayloadBytes: int64(row.MaxPayloadBytes),
		TracesDays:      uint16(row.TracesDays), //nolint:gosec // G115: CHECK constraint keeps 1..365
		LogsDays:        uint16(row.LogsDays),   //nolint:gosec // G115: CHECK constraint keeps 1..365
	}, nil
}
