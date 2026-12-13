package tenancy

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"spanlens/internal/auth"
	"spanlens/internal/pgstore"
)

func TestIngestKeyResolver(t *testing.T) {
	ingest, err := auth.GenerateAPIKey(auth.KeyIngest)
	if err != nil {
		t.Fatal(err)
	}
	query, _ := auth.GenerateAPIKey(auth.KeyQuery)
	tenantID := uuid.New()
	calls := 0
	var dbErr error
	revoked := false
	lookup := func(_ context.Context, prefix string) (pgstore.GetIngestKeyRow, error) {
		calls++
		if dbErr != nil {
			return pgstore.GetIngestKeyRow{}, dbErr
		}
		if prefix != ingest.Prefix {
			return pgstore.GetIngestKeyRow{}, pgx.ErrNoRows
		}
		row := pgstore.GetIngestKeyRow{ID: uuid.New(), TenantID: tenantID, Kind: "ingest", KeyHash: ingest.Hash,
			SpansPerSec: 5000, LogsPerSec: 4000, MaxPayloadBytes: 4 << 20, TracesDays: 7, LogsDays: 3}
		if revoked {
			now := time.Now()
			row.RevokedAt = &now
		}
		return row, nil
	}
	r := NewIngestKeyResolver(lookup)
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	r.now = func() time.Time { return now }
	ctx := context.Background()

	got, err := r.Resolve(ctx, "Bearer "+ingest.Plaintext)
	if err != nil || got.ID != tenantID.String() || got.SpansPerSec != 5000 || got.LogsDays != 3 || got.MaxPayloadBytes != 4<<20 {
		t.Fatalf("resolve: %+v %v", got, err)
	}
	if _, err := r.Resolve(ctx, "bearer "+ingest.Plaintext); err != nil || calls != 1 {
		t.Fatalf("cached lookup: calls=%d err=%v", calls, err)
	}

	// A wrong secret with the right prefix: change the last character to one
	// it is not (a fixed "0" would equal the real key whenever it ends in 0).
	last := ingest.Plaintext[len(ingest.Plaintext)-1:]
	wrongLast := "0"
	if last == "0" {
		wrongLast = "1"
	}
	tampered := ingest.Plaintext[:len(ingest.Plaintext)-1] + wrongLast
	for _, h := range []string{"", "Basic x", "Bearer " + query.Plaintext, "Bearer sl_ingest_zz", "Bearer " + tampered} {
		if _, err := r.Resolve(ctx, h); !errors.Is(err, ErrBadIngestKey) {
			t.Errorf("%q: err = %v", h, err)
		}
	}

	// Revocation takes effect once the positive entry expires.
	revoked = true
	if _, err := r.Resolve(ctx, "Bearer "+ingest.Plaintext); err != nil {
		t.Fatal("cache should still hold the key")
	}
	now = now.Add(31 * time.Second)
	if _, err := r.Resolve(ctx, "Bearer "+ingest.Plaintext); !errors.Is(err, ErrBadIngestKey) {
		t.Fatalf("revoked key accepted after TTL: %v", err)
	}

	// Database errors are returned and not cached.
	revoked = false
	now = now.Add(10 * time.Second)
	dbErr = errors.New("connection refused")
	before := calls
	if _, err := r.Resolve(ctx, "Bearer "+ingest.Plaintext); err == nil || errors.Is(err, ErrBadIngestKey) {
		t.Fatalf("db error: %v", err)
	}
	dbErr = nil
	if _, err := r.Resolve(ctx, "Bearer "+ingest.Plaintext); err != nil || calls != before+2 {
		t.Fatalf("after db recovers: calls=%d err=%v", calls-before, err)
	}
}
