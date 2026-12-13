// Command processor will consume spans and logs from Redpanda, tail-sample
// them and batch-insert them into ClickHouse. In phase 1 it only serves
// health and metrics; the consumer is phase 2 work (see docs/PROGRESS.md).
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"spanlens/internal/config"
	"spanlens/internal/httpx"
	"spanlens/internal/telemetry"
)

func main() {
	if err := run(); err != nil {
		slog.Error("processor exited with error", slog.Any("err", err))
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.LoadProcessor()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	log := telemetry.NewLogger(os.Stdout, "processor", cfg.LogLevel)
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	reg := telemetry.NewRegistry()
	health := httpx.NewHealth()
	mux := http.NewServeMux()
	health.Register(mux)
	mux.Handle("GET /metrics", telemetry.MetricsHandler(reg))

	go func() {
		<-ctx.Done()
		health.SetDraining()
	}()

	srv := httpx.NewServer(cfg.HTTPAddr, httpx.Chain(mux, httpx.RequestID, httpx.Recover(log)), log)
	if err := httpx.Serve(ctx, srv, cfg.ShutdownTimeout, log); err != nil {
		return err
	}
	log.Info("processor stopped cleanly")
	return nil
}
