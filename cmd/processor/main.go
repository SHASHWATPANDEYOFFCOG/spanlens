// Command processor consumes spans and logs from Redpanda, tail-samples
// traces and batch-inserts rows into ClickHouse, committing offsets only
// after the rows are stored. Health, readiness and metrics are served on
// HTTP_ADDR (8082).
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"

	"spanlens/internal/chstore"
	"spanlens/internal/config"
	"spanlens/internal/httpx"
	"spanlens/internal/pgstore"
	"spanlens/internal/processor"
	"spanlens/internal/sampler"
	"spanlens/internal/telemetry"
	"spanlens/internal/writer"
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

	pg, err := pgstore.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pg.Close()

	ch, err := chstore.Open(ctx, cfg.ClickHouseDSN)
	if err != nil {
		return err
	}
	defer func() { _ = ch.Close() }()

	policies := processor.NewPolicies(pg, cfg.SamplerDecisionWait, log)
	lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err = policies.Load(lctx)
	cancel()
	if err != nil {
		// The fallback policy is the schema default (errors always kept, 10 %
		// of the rest), so starting is safe; the next refresh retries.
		log.Warn("initial sampling policy load failed; using defaults until the next refresh", slog.Any("err", err))
	}

	reg := telemetry.NewRegistry()
	proc, err := processor.New(processor.Config{
		Brokers:       cfg.KafkaBrokers,
		Group:         cfg.ConsumerGroup,
		Sampler:       sampler.Config{MaxTraces: cfg.SamplerMaxTraces, MaxSpansPerTrace: cfg.SamplerMaxSpansPerTrace},
		Writer:        writer.Config{BatchRows: cfg.WriterBatchRows, FlushInterval: cfg.WriterFlush},
		MaxBufferRows: cfg.WriterMaxBufferRows,
		ShutdownWait:  cfg.ShutdownTimeout,
	}, ch, policies.Get, log, reg)
	if err != nil {
		return err
	}

	health := httpx.NewHealth(
		httpx.ReadyCheck{Name: "kafka", Check: proc.Ping},
		httpx.ReadyCheck{Name: "clickhouse", Check: ch.Ping},
	)
	mux := http.NewServeMux()
	health.Register(mux)
	mux.Handle("GET /metrics", telemetry.MetricsHandler(reg))
	srv := httpx.NewServer(cfg.HTTPAddr, httpx.Chain(mux, httpx.RequestID, httpx.Recover(log)), log)

	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		<-gctx.Done()
		health.SetDraining()
		return nil
	})
	g.Go(func() error { policies.Run(gctx, cfg.PolicyRefresh); return nil })
	g.Go(func() error { return httpx.Serve(gctx, srv, cfg.ShutdownTimeout, log) })
	g.Go(func() error { return proc.Run(gctx) })
	if err := g.Wait(); err != nil {
		return err
	}
	log.Info("processor stopped cleanly")
	return nil
}
