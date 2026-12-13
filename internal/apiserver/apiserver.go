// Package apiserver assembles the api binary's HTTP handler, so main and the
// integration tests build exactly the same router.
package apiserver

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"spanlens/internal/auth"
	"spanlens/internal/config"
	"spanlens/internal/httpx"
	"spanlens/internal/pgstore"
	"spanlens/internal/telemetry"
	"spanlens/internal/tenancy"
)

// Server is the assembled API.
type Server struct {
	Handler http.Handler
	Health  *httpx.Health
}

// New wires services and routes.
func New(cfg config.API, store *pgstore.Store, log *slog.Logger, reg *prometheus.Registry, argon auth.Argon2Params) (*Server, error) {
	tokens, err := auth.NewTokenIssuer(cfg.JWTSigningKey, cfg.AccessTokenTTL)
	if err != nil {
		return nil, err
	}
	accounts, err := auth.NewService(store, tokens, cfg.RefreshTokenTTL, argon)
	if err != nil {
		return nil, err
	}
	authn := tenancy.NewAuthenticator(tokens, store, log)
	health := httpx.NewHealth(httpx.ReadyCheck{Name: "postgres", Check: store.Ping})

	mux := http.NewServeMux()
	health.Register(mux)
	mux.Handle("GET /metrics", telemetry.MetricsHandler(reg))
	auth.NewHandlers(accounts, log, cfg.SecureCookies, cfg.AllowedOrigins).Register(mux)
	tenancy.NewKeyHandlers(store, authn, log).Register(mux)

	handler := httpx.Chain(mux,
		httpx.RequestID,
		httpx.Recover(log),
		httpx.AccessLog(log, httpx.NewHTTPMetrics(reg), mux),
		httpx.SecurityHeaders,
		httpx.CORS(cfg.AllowedOrigins),
		withTimeout(cfg.DBQueryTimeout),
	)
	return &Server{Handler: handler, Health: health}, nil
}

// withTimeout bounds every request's context, so a stuck database call
// cannot hold a request (and a pool connection) forever.
func withTimeout(d time.Duration) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
