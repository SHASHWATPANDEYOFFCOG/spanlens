// Command api serves the Spanlens query and control-plane API.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"spanlens/internal/apiserver"
	"spanlens/internal/auth"
	"spanlens/internal/chstore"
	"spanlens/internal/config"
	"spanlens/internal/httpx"
	"spanlens/internal/pgstore"
	"spanlens/internal/telemetry"
)

func main() {
	if err := run(); err != nil {
		slog.Error("api exited with error", slog.Any("err", err))
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.LoadAPI()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	log := telemetry.NewLogger(os.Stdout, "api", cfg.LogLevel)
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	store, err := pgstore.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer store.Close()

	ch, err := chstore.Open(ctx, cfg.ClickHouseDSN)
	if err != nil {
		return err
	}
	defer func() { _ = ch.Close() }()
	reader := chstore.NewReader(ch, chstore.Limits{
		MaxExecution:  cfg.QueryMaxExecution,
		MaxRowsToRead: cfg.QueryMaxRowsToRead,
	})

	srv, err := apiserver.New(cfg, store, struct {
		*chstore.Reader
		*chstore.Store
	}{reader, ch}, log, telemetry.NewRegistry(), auth.DefaultArgon2)
	if err != nil {
		return err
	}

	go cleanupRefreshTokens(ctx, store, log)
	go srv.Evaluator.Run(ctx)
	go func() {
		<-ctx.Done()
		srv.Health.SetDraining()
	}()

	if err := httpx.Serve(ctx, httpx.NewServer(cfg.HTTPAddr, srv.Handler, log), cfg.ShutdownTimeout, log); err != nil {
		return err
	}
	log.Info("api stopped cleanly")
	return nil
}

// cleanupRefreshTokens deletes long-expired refresh tokens once an hour so
// the table does not grow without bound.
func cleanupRefreshTokens(ctx context.Context, store *pgstore.Store, log *slog.Logger) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			qctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			n, err := store.DeleteExpiredRefreshTokens(qctx)
			cancel()
			if err != nil {
				log.Warn("delete expired refresh tokens", slog.Any("err", err))
				continue
			}
			log.Debug("deleted expired refresh tokens", slog.Int64("rows", n))
		}
	}
}
