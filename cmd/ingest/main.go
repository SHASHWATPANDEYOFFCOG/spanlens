// Command ingest receives OTLP traces and logs over HTTP (4318) and gRPC
// (4317), authenticates the ingest key, enforces quotas, redacts sensitive
// attributes and produces the data to Redpanda keyed by trace ID. Health,
// readiness and metrics are served on HTTP_ADDR (8081).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/twmb/franz-go/pkg/kgo"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"

	"spanlens/internal/config"
	"spanlens/internal/httpx"
	"spanlens/internal/kafkax"
	"spanlens/internal/otlp"
	"spanlens/internal/otlp/receiver"
	"spanlens/internal/pgstore"
	"spanlens/internal/quota"
	"spanlens/internal/telemetry"
	"spanlens/internal/tenancy"
)

func main() {
	if err := run(); err != nil {
		slog.Error("ingest exited with error", slog.Any("err", err))
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.LoadIngest()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	log := telemetry.NewLogger(os.Stdout, "ingest", cfg.LogLevel)
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	store, err := pgstore.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer store.Close()

	ropts, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		return errors.New("REDIS_URL is not a valid redis:// URL") // the parse error can echo the password
	}
	rdb := redis.NewClient(ropts)
	defer func() { _ = rdb.Close() }()

	kcl, err := kgo.NewClient(kafkax.ProducerOptions(cfg.KafkaBrokers, cfg.ProduceTimeout)...)
	if err != nil {
		return fmt.Errorf("kafka client: %w", err)
	}
	prod := kafkax.NewProducer(kcl)

	keys := cfg.RedactKeys
	if len(keys) == 0 {
		keys = otlp.DefaultSensitiveKeys
	}
	red := otlp.NewRedactor(keys, cfg.MaskCardNumbers)

	reg := telemetry.NewRegistry()
	core := receiver.NewCore(
		tenancy.NewIngestKeyResolver(store.GetIngestKey),
		quota.NewLimiter(rdb, log, reg),
		prod, red, log, reg,
	)

	otlpMux := http.NewServeMux()
	core.Register(otlpMux)
	otlpSrv := httpx.NewServer(cfg.OTLPHTTPAddr, httpx.Chain(otlpMux, httpx.Recover(log)), log)

	grpcSrv := grpc.NewServer(
		grpc.MaxRecvMsgSize(receiver.MaxGRPCMessageBytes),
		// Recycle connections so load spreads to new replicas after a scale-out.
		grpc.KeepaliveParams(keepalive.ServerParameters{MaxConnectionAge: 5 * time.Minute, MaxConnectionAgeGrace: 30 * time.Second}),
	)
	core.RegisterGRPC(grpcSrv)

	health := httpx.NewHealth(
		httpx.ReadyCheck{Name: "postgres", Check: store.Ping},
		httpx.ReadyCheck{Name: "redis", Check: func(ctx context.Context) error { return rdb.Ping(ctx).Err() }},
		httpx.ReadyCheck{Name: "kafka", Check: prod.Ping},
	)
	adminMux := http.NewServeMux()
	health.Register(adminMux)
	adminMux.Handle("GET /metrics", telemetry.MetricsHandler(reg))
	adminSrv := httpx.NewServer(cfg.HTTPAddr, httpx.Chain(adminMux, httpx.Recover(log)), log)

	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		<-gctx.Done()
		health.SetDraining() // load balancers stop routing here first
		return nil
	})
	g.Go(func() error { return httpx.Serve(gctx, otlpSrv, cfg.ShutdownTimeout, log) })
	g.Go(func() error { return httpx.Serve(gctx, adminSrv, cfg.ShutdownTimeout, log) })
	g.Go(func() error { return serveGRPC(gctx, grpcSrv, cfg.OTLPGRPCAddr, cfg.ShutdownTimeout, log) })
	err = g.Wait()

	// Requests have drained (each one waited for its produce), so this only
	// covers stragglers; then leave cleanly.
	fctx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if ferr := kcl.Flush(fctx); ferr != nil {
		log.Warn("kafka flush on shutdown", slog.Any("err", ferr))
	}
	kcl.Close()
	if err != nil {
		return err
	}
	log.Info("ingest stopped cleanly")
	return nil
}

// serveGRPC runs s until ctx ends, then drains in-flight RPCs for up to
// drain before closing the remaining connections.
func serveGRPC(ctx context.Context, s *grpc.Server, addr string, drain time.Duration, log *slog.Logger) error {
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", addr, err)
	}
	log.Info("grpc server listening", slog.String("addr", ln.Addr().String()))
	errCh := make(chan error, 1)
	go func() { errCh <- s.Serve(ln) }()
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	done := make(chan struct{})
	go func() { s.GracefulStop(); close(done) }()
	select {
	case <-done:
	case <-time.After(drain):
		s.Stop()
	}
	return nil
}
