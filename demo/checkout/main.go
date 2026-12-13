// Command checkout is the demo shop's Go checkout service. It reserves stock
// in the inventory service, then charges a simulated payment provider.
//
// It exists to produce realistic, multi-language traces for Spanlens. The
// OpenTelemetry SDK is configured only through the standard OTEL_* variables
// (OTEL_EXPORTER_OTLP_ENDPOINT, OTEL_EXPORTER_OTLP_HEADERS, OTEL_SERVICE_NAME).
//
// Fault flags (environment variables, read at start-up):
//
//	FAULT_PAYMENT_ERROR_RATE   0..1 share of payments that fail (HTTP 502)
//	FAULT_PAYMENT_LATENCY_MS   extra latency added to every payment
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"
)

type faults struct {
	paymentErrorRate float64
	paymentLatency   time.Duration
}

type server struct {
	inventoryURL string
	client       *http.Client
	tracer       trace.Tracer
	faults       faults
	log          *slog.Logger
}

type item struct {
	SKU string `json:"sku"`
	Qty int    `json:"qty"`
}

type checkoutRequest struct {
	UserID string `json:"user_id"`
	Items  []item `json:"items"`
}

var errPaymentDeclined = errors.New("payment provider returned 502")

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("checkout stopped", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	shutdown, err := setupTracing(ctx)
	if err != nil {
		return err
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdown(c); err != nil {
			log.Error("flush traces", "err", err)
		}
	}()

	f, err := loadFaults()
	if err != nil {
		return err
	}
	s := &server{
		inventoryURL: env("INVENTORY_URL", "http://localhost:9003"),
		client:       &http.Client{Transport: otelhttp.NewTransport(http.DefaultTransport), Timeout: 10 * time.Second},
		tracer:       otel.Tracer("spanlens/demo/checkout"),
		faults:       f,
		log:          log,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /checkout", s.checkout)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })

	srv := &http.Server{
		Addr: ":" + env("PORT", "9002"),
		Handler: otelhttp.NewHandler(mux, "checkout",
			// Name spans by route pattern ("POST /checkout"), never the raw
			// path, so names stay low-cardinality.
			otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
				if _, pattern := mux.Handler(r); pattern != "" {
					return pattern
				}
				return r.Method + " unmatched"
			}),
			otelhttp.WithFilter(func(r *http.Request) bool { return r.URL.Path != "/healthz" })),
		ReadHeaderTimeout: 5 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("checkout listening", "addr", srv.Addr, "payment_error_rate", f.paymentErrorRate, "payment_latency", f.paymentLatency.String())

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(c)
}

func setupTracing(ctx context.Context) (func(context.Context) error, error) {
	exp, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("otlp exporter: %w", err)
	}
	res, err := resource.Merge(resource.Default(), resource.NewWithAttributes(semconv.SchemaURL,
		semconv.ServiceVersion("0.1.0"),
		attribute.String("deployment.environment.name", env("DEMO_ENVIRONMENT", "demo")),
	))
	if err != nil {
		return nil, fmt.Errorf("resource: %w", err)
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exp), sdktrace.WithResource(res))
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	return tp.Shutdown, nil
}

func (s *server) checkout(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	span := trace.SpanFromContext(ctx)

	var req checkoutRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil || len(req.Items) == 0 {
		http.Error(w, `{"error":"invalid order"}`, http.StatusBadRequest)
		return
	}
	span.SetAttributes(attribute.String("app.user_id", req.UserID), attribute.Int("app.order.items", len(req.Items)))

	if err := s.reserve(ctx, req.Items); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "reserve stock failed")
		s.log.WarnContext(ctx, "reserve failed", "err", err, "trace_id", span.SpanContext().TraceID().String())
		http.Error(w, `{"error":"out of stock or inventory unavailable"}`, http.StatusConflict)
		return
	}

	total := 0.0
	for _, it := range req.Items {
		total += float64(it.Qty) * price(it.SKU)
	}
	if err := s.charge(ctx, total); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "payment failed")
		s.log.ErrorContext(ctx, "payment failed", "err", err, "trace_id", span.SpanContext().TraceID().String())
		http.Error(w, `{"error":"payment failed"}`, http.StatusBadGateway)
		return
	}

	orderID := fmt.Sprintf("ord_%016x", rand.Uint64()) //nolint:gosec // G404: demo order IDs, not secrets
	span.SetAttributes(attribute.String("app.order.id", orderID), attribute.Float64("app.order.total", total))
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"order_id": orderID, "total": total})
}

func (s *server) reserve(ctx context.Context, items []item) error {
	body, err := json.Marshal(map[string]any{"items": items})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.inventoryURL+"/reserve", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	_, _ = io.Copy(io.Discard, res.Body)
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("inventory returned %d", res.StatusCode)
	}
	return nil
}

// charge simulates a call to an external payment provider.
func (s *server) charge(ctx context.Context, amount float64) error {
	ctx, span := s.tracer.Start(ctx, "payment.charge", trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("peer.service", "payment-provider"), attribute.Float64("app.payment.amount", amount)))
	defer span.End()

	delay := time.Duration(20+rand.IntN(60))*time.Millisecond + s.faults.paymentLatency //nolint:gosec // G404: simulated latency
	select {
	case <-time.After(delay):
	case <-ctx.Done():
		span.SetStatus(codes.Error, "cancelled")
		return ctx.Err()
	}
	if rand.Float64() < s.faults.paymentErrorRate { //nolint:gosec // G404: simulated failure rate
		span.RecordError(errPaymentDeclined)
		span.SetStatus(codes.Error, errPaymentDeclined.Error())
		return errPaymentDeclined
	}
	return nil
}

func price(sku string) float64 {
	var h uint32 = 2166136261
	for i := 0; i < len(sku); i++ {
		h = (h ^ uint32(sku[i])) * 16777619
	}
	return float64(5 + h%95)
}

func loadFaults() (faults, error) {
	var f faults
	if v := os.Getenv("FAULT_PAYMENT_ERROR_RATE"); v != "" {
		r, err := strconv.ParseFloat(v, 64)
		if err != nil || r < 0 || r > 1 {
			return f, fmt.Errorf("FAULT_PAYMENT_ERROR_RATE must be between 0 and 1, got %q", v)
		}
		f.paymentErrorRate = r
	}
	if v := os.Getenv("FAULT_PAYMENT_LATENCY_MS"); v != "" {
		ms, err := strconv.Atoi(v)
		if err != nil || ms < 0 {
			return f, fmt.Errorf("FAULT_PAYMENT_LATENCY_MS must be a non-negative integer, got %q", v)
		}
		f.paymentLatency = time.Duration(ms) * time.Millisecond
	}
	return f, nil
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
