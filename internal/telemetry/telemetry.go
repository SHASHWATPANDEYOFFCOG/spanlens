// Package telemetry sets up Spanlens' own logs and metrics.
//
// Spanlens never sends its own telemetry into itself: logs go to stdout as
// JSON (collected by the container runtime) and metrics are scraped by
// Prometheus. That avoids a feedback loop where an ingest problem hides the
// signals needed to diagnose it.
package telemetry

import (
	"io"
	"log/slog"
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// NewLogger returns a JSON slog logger tagged with the binary's name.
func NewLogger(w io.Writer, service string, level slog.Level) *slog.Logger {
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level})
	return slog.New(h).With(slog.String("service", service))
}

// NewRegistry returns a Prometheus registry with Go runtime and process
// collectors. Each binary registers its own metrics on it; a private registry
// (instead of the global default) keeps tests independent.
func NewRegistry() *prometheus.Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	return reg
}

// MetricsHandler exposes a registry in the Prometheus text format.
func MetricsHandler(reg *prometheus.Registry) http.Handler {
	return promhttp.HandlerFor(reg, promhttp.HandlerOpts{Registry: reg})
}
