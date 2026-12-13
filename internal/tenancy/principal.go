// Package tenancy decides who is calling and which tenant they act for.
//
// The tenant ID always comes from a verified credential (an access token or
// a query API key), never from a URL or request body. Every handler that
// reads tenant data takes the tenant from the Principal in the context.
package tenancy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"spanlens/internal/auth"
	"spanlens/internal/httpx"
	"spanlens/internal/pgstore"
)

// PrincipalKind says how the caller authenticated.
type PrincipalKind string

const (
	KindUser     PrincipalKind = "user"      // dashboard session (access token)
	KindQueryKey PrincipalKind = "query_key" // programmatic read access
)

// Principal is the authenticated caller.
type Principal struct {
	Kind     PrincipalKind
	TenantID uuid.UUID
	Role     auth.Role
	UserID   uuid.UUID // set for KindUser
	KeyID    uuid.UUID // set for KindQueryKey
}

type ctxKey struct{}

// WithPrincipal stores p in ctx.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

// From returns the principal stored by Authenticate.
func From(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(ctxKey{}).(Principal)
	return p, ok
}

// KeyStore is what key authentication needs from the database.
type KeyStore interface {
	GetAPIKeyByPrefix(ctx context.Context, prefix string) (pgstore.ApiKey, error)
	TouchAPIKey(ctx context.Context, id uuid.UUID) error
}

// Authenticator verifies bearer credentials.
type Authenticator struct {
	tokens *auth.TokenIssuer
	keys   KeyStore
	log    *slog.Logger
}

// NewAuthenticator builds an Authenticator.
func NewAuthenticator(tokens *auth.TokenIssuer, keys KeyStore, log *slog.Logger) *Authenticator {
	return &Authenticator{tokens: tokens, keys: keys, log: log}
}

var errIngestKey = errors.New("ingest keys can only send telemetry; use a query key or log in to read data")

// Authenticate resolves the Authorization header into a Principal.
func (a *Authenticator) Authenticate(ctx context.Context, header string) (Principal, error) {
	raw, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || raw == "" {
		return Principal{}, auth.ErrInvalidToken
	}
	if strings.HasPrefix(raw, "sl_") {
		return a.authenticateKey(ctx, raw)
	}
	c, err := a.tokens.Verify(raw)
	if err != nil {
		return Principal{}, err
	}
	uid, _ := c.UserID() // Verify already checked it parses
	return Principal{Kind: KindUser, TenantID: c.TenantID, Role: c.Role, UserID: uid}, nil
}

func (a *Authenticator) authenticateKey(ctx context.Context, raw string) (Principal, error) {
	parsed, err := auth.ParseAPIKey(raw)
	if err != nil {
		return Principal{}, auth.ErrInvalidToken
	}
	if parsed.Kind == auth.KeyIngest {
		return Principal{}, errIngestKey
	}
	k, err := a.keys.GetAPIKeyByPrefix(ctx, parsed.Prefix)
	if pgstore.IsNotFound(err) {
		return Principal{}, auth.ErrInvalidToken
	}
	if err != nil {
		return Principal{}, fmt.Errorf("load api key: %w", err)
	}
	if k.RevokedAt != nil || k.Kind != string(auth.KeyQuery) || !auth.APIKeyMatches(raw, k.KeyHash) {
		return Principal{}, auth.ErrInvalidToken
	}
	// Best-effort usage stamp; it must not slow or fail the request.
	go func(id uuid.UUID) {
		tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if err := a.keys.TouchAPIKey(tctx, id); err != nil {
			a.log.Warn("touch api key", slog.String("key_id", id.String()), slog.Any("err", err))
		}
	}(k.ID)
	return Principal{Kind: KindQueryKey, TenantID: k.TenantID, Role: auth.RoleViewer, KeyID: k.ID}, nil
}

// Require returns middleware that authenticates the request and checks the
// caller has at least role min.
func (a *Authenticator) Require(min auth.Role) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, err := a.Authenticate(r.Context(), r.Header.Get("Authorization"))
			switch {
			case errors.Is(err, errIngestKey):
				httpx.WriteProblem(w, r, httpx.Forbidden(err.Error()))
				return
			case errors.Is(err, auth.ErrInvalidToken):
				w.Header().Set("WWW-Authenticate", `Bearer realm="spanlens"`)
				httpx.WriteProblem(w, r, httpx.Unauthorized(err.Error()))
				return
			case err != nil:
				a.log.ErrorContext(r.Context(), "authenticate", slog.String("request_id", httpx.RequestIDFrom(r.Context())), slog.Any("err", err))
				httpx.WriteProblem(w, r, httpx.Internal())
				return
			}
			if !p.Role.AtLeast(min) {
				httpx.WriteProblem(w, r, httpx.Forbidden(fmt.Sprintf("this action needs the %s role or higher", min)))
				return
			}
			next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), p)))
		})
	}
}

// RequireUser rejects API-key callers. Credential management is only allowed
// from a logged-in session, so a leaked query key cannot mint new keys.
func RequireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p, ok := From(r.Context()); !ok || p.Kind != KindUser {
			httpx.WriteProblem(w, r, httpx.Forbidden("this action requires a logged-in user, not an API key"))
			return
		}
		next.ServeHTTP(w, r)
	})
}
