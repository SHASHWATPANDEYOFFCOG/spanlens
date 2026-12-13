package tenancy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"spanlens/internal/auth"
	"spanlens/internal/httpx"
	"spanlens/internal/pgstore"
)

// KeysStore is what API key management needs from the database.
type KeysStore interface {
	InTx(ctx context.Context, fn func(q pgstore.Querier) error) error
	ListAPIKeys(ctx context.Context, tenantID uuid.UUID) ([]pgstore.ListAPIKeysRow, error)
}

// KeyHandlers serves /api/v1/api-keys. All routes need the admin role and a
// user session.
type KeyHandlers struct {
	store KeysStore
	authn *Authenticator
	log   *slog.Logger
}

// NewKeyHandlers builds the API key handlers.
func NewKeyHandlers(store KeysStore, authn *Authenticator, log *slog.Logger) *KeyHandlers {
	return &KeyHandlers{store: store, authn: authn, log: log}
}

// Register adds the API key routes to mux.
func (h *KeyHandlers) Register(mux *http.ServeMux) {
	guard := func(fn httpx.HandlerFunc) http.Handler {
		return httpx.Chain(httpx.Handle(h.log, fn), h.authn.Require(auth.RoleAdmin), RequireUser)
	}
	mux.Handle("GET /api/v1/api-keys", guard(h.list))
	mux.Handle("POST /api/v1/api-keys", guard(h.create))
	mux.Handle("DELETE /api/v1/api-keys/{id}", guard(h.revoke))
}

// KeyBody is an API key as the API returns it. The secret is never included.
type KeyBody struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Kind       string     `json:"kind"`
	Prefix     string     `json:"prefix"`
	CreatedBy  *string    `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
}

func keyBody(id uuid.UUID, name, kind, prefix string, createdBy *uuid.UUID, createdAt time.Time, lastUsed, revoked *time.Time) KeyBody {
	b := KeyBody{ID: id.String(), Name: name, Kind: kind, Prefix: prefix, CreatedAt: createdAt, LastUsedAt: lastUsed, RevokedAt: revoked}
	if createdBy != nil {
		s := createdBy.String()
		b.CreatedBy = &s
	}
	return b
}

func (h *KeyHandlers) list(w http.ResponseWriter, r *http.Request) error {
	p, _ := From(r.Context())
	rows, err := h.store.ListAPIKeys(r.Context(), p.TenantID)
	if err != nil {
		return fmt.Errorf("list api keys: %w", err)
	}
	out := make([]KeyBody, 0, len(rows))
	for _, k := range rows {
		out = append(out, keyBody(k.ID, k.Name, k.Kind, k.Prefix, k.CreatedBy, k.CreatedAt, k.LastUsedAt, k.RevokedAt))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"api_keys": out})
	return nil
}

type createKeyRequest struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

type createKeyResponse struct {
	APIKey KeyBody `json:"api_key"`
	// Secret is the full key. It is returned once, here, and never again.
	Secret string `json:"secret"`
}

func (h *KeyHandlers) create(w http.ResponseWriter, r *http.Request) error {
	p, _ := From(r.Context())
	var req createKeyRequest
	if prob := httpx.DecodeJSON(w, r, &req); prob != nil {
		return prob
	}
	var errs []httpx.FieldError
	name := strings.TrimSpace(req.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 100 {
		errs = append(errs, httpx.FieldError{Field: "name", Message: "must be 1 to 100 characters"})
	}
	kind := auth.KeyKind(req.Kind)
	if !kind.Valid() {
		errs = append(errs, httpx.FieldError{Field: "kind", Message: "must be ingest or query"})
	}
	if len(errs) > 0 {
		return httpx.Validation(errs...)
	}

	resp, err := h.createKey(r.Context(), p, name, kind)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, resp)
	return nil
}

var errPrefixCollision = errors.New("api key prefix collision")

// createKey inserts a new key. The prefix has 32 random bits, so a collision
// with an existing key is possible but rare; a collision aborts the
// transaction, so each retry runs in a fresh one.
func (h *KeyHandlers) createKey(ctx context.Context, p Principal, name string, kind auth.KeyKind) (createKeyResponse, error) {
	const attempts = 4
	for i := 0; i < attempts; i++ {
		var resp createKeyResponse
		err := h.store.InTx(ctx, func(q pgstore.Querier) error {
			gen, err := auth.GenerateAPIKey(kind)
			if err != nil {
				return err
			}
			row, err := q.CreateAPIKey(ctx, pgstore.CreateAPIKeyParams{
				TenantID: p.TenantID, Name: name, Kind: string(kind), Prefix: gen.Prefix, KeyHash: gen.Hash, CreatedBy: &p.UserID,
			})
			if pgstore.IsUniqueViolation(err, "api_keys_prefix_key") {
				return errPrefixCollision
			}
			if err != nil {
				return fmt.Errorf("create api key: %w", err)
			}
			resp = createKeyResponse{
				APIKey: keyBody(row.ID, row.Name, row.Kind, row.Prefix, row.CreatedBy, row.CreatedAt, row.LastUsedAt, row.RevokedAt),
				Secret: gen.Plaintext,
			}
			target := row.ID.String()
			return auth.Audit(ctx, q, &p.TenantID, &p.UserID, "api_key.create", &target, map[string]any{"kind": row.Kind, "prefix": row.Prefix})
		})
		if errors.Is(err, errPrefixCollision) {
			continue
		}
		return resp, err
	}
	return createKeyResponse{}, fmt.Errorf("create api key: %d prefix collisions in a row", attempts)
}

func (h *KeyHandlers) revoke(w http.ResponseWriter, r *http.Request) error {
	p, _ := From(r.Context())
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		return httpx.NotFound("no such API key")
	}
	err = h.store.InTx(r.Context(), func(q pgstore.Querier) error {
		row, err := q.RevokeAPIKey(r.Context(), pgstore.RevokeAPIKeyParams{ID: id, TenantID: p.TenantID})
		if pgstore.IsNotFound(err) {
			// Another tenant's key, an unknown ID and an already-revoked key all
			// look the same, so IDs cannot be probed across tenants.
			return httpx.NotFound("no such active API key")
		}
		if err != nil {
			return fmt.Errorf("revoke api key: %w", err)
		}
		target := row.ID.String()
		return auth.Audit(r.Context(), q, &p.TenantID, &p.UserID, "api_key.revoke", &target, map[string]any{"kind": row.Kind, "prefix": row.Prefix})
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
