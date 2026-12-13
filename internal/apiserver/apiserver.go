// Package apiserver assembles the api binary's HTTP handler, so main and the
// integration tests build exactly the same router.
package apiserver

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"spanlens/internal/auth"
	"spanlens/internal/config"
	"spanlens/internal/httpx"
	"spanlens/internal/pgstore"
	"spanlens/internal/query"
	"spanlens/internal/telemetry"
	"spanlens/internal/tenancy"
)

// Server is the assembled API.
type Server struct {
	Handler http.Handler
	Health  *httpx.Health
}

// Telemetry is the read side of ClickHouse the API needs.
type Telemetry interface {
	query.Store
	Ping(ctx context.Context) error
}

// New wires services and routes.
func New(cfg config.API, store *pgstore.Store, tel Telemetry, log *slog.Logger, reg *prometheus.Registry, argon auth.Argon2Params) (*Server, error) {
	tokens, err := auth.NewTokenIssuer(cfg.JWTSigningKey, cfg.AccessTokenTTL)
	if err != nil {
		return nil, err
	}
	accounts, err := auth.NewService(store, tokens, cfg.RefreshTokenTTL, argon)
	if err != nil {
		return nil, err
	}
	authn := tenancy.NewAuthenticator(tokens, store, log)
	health := httpx.NewHealth(
		httpx.ReadyCheck{Name: "postgres", Check: store.Ping},
		httpx.ReadyCheck{Name: "clickhouse", Check: tel.Ping},
	)

	mux := http.NewServeMux()
	health.Register(mux)
	mux.Handle("GET /metrics", telemetry.MetricsHandler(reg))
	auth.NewHandlers(accounts, log, cfg.SecureCookies, cfg.AllowedOrigins).Register(mux)
	tenancy.NewKeyHandlers(store, authn, log).Register(mux)
	query.New(tel, query.Config{DefaultRange: cfg.QueryDefaultRange, MaxRange: cfg.QueryMaxRange}, authn, log).Register(mux)

	handler := httpx.Chain(mux,
		httpx.RequestID,
		httpx.Recover(log),
		httpx.AccessLog(log, httpx.NewHTTPMetrics(reg), mux),
		httpx.SecurityHeaders,
		httpx.CORS(cfg.AllowedOrigins),
		withTimeout(cfg.DBQueryTimeout, cfg.QueryMaxExecution+5*time.Second),
	)
	return &Server{Handler: handler, Health: health}, nil
}

// queryPrefixes are routes backed by ClickHouse, which enforces its own
// max_execution_time; their deadline sits a little above it so the server
// reports the limit (422) instead of the client seeing a cut connection.
var queryPrefixes = []string{
	"/api/v1/traces", "/api/v1/logs", "/api/v1/services", "/api/v1/metrics",
	"/api/v1/service-map", "/api/v1/onboarding",
}

// withTimeout bounds every request's context, so a stuck database call
// cannot hold a request (and a pool connection) forever. The live tail is
// a long-lived stream with its own lifetime limit.
func withTimeout(control, queries time.Duration) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/logs/tail" {
				next.ServeHTTP(w, r)
				return
			}
			d := control
			for _, p := range queryPrefixes {
				if strings.HasPrefix(r.URL.Path, p) {
					d = queries
					break
				}
			}
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
