// Loaded with `node --require ./instrumentation.cjs server.cjs`, so the SDK
// patches node:http before the server requires it. The service is CommonJS
// on purpose: instrumentation-http hooks require(), and an ES module import
// of node:http would bypass it (no HTTP spans, no trace propagation). Exporter settings come
// from the standard OTEL_* variables (OTEL_EXPORTER_OTLP_ENDPOINT,
// OTEL_EXPORTER_OTLP_HEADERS, OTEL_SERVICE_NAME).
const { HttpInstrumentation } = require("@opentelemetry/instrumentation-http");
const { OTLPTraceExporter } = require("@opentelemetry/exporter-trace-otlp-proto");
const { resourceFromAttributes } = require("@opentelemetry/resources");
const { NodeSDK } = require("@opentelemetry/sdk-node");

// Spanlens stores traces and logs, not metrics. Without these the SDK would
// try to export metrics and logs to the same endpoint.
process.env.OTEL_METRICS_EXPORTER ??= "none";
process.env.OTEL_LOGS_EXPORTER ??= "none";

const sdk = new NodeSDK({
  resource: resourceFromAttributes({
    "service.version": "0.1.0",
    "deployment.environment.name": process.env.DEMO_ENVIRONMENT ?? "demo",
  }),
  traceExporter: new OTLPTraceExporter(),
  instrumentations: [
    new HttpInstrumentation({
      ignoreIncomingRequestHook: (req) => req.url === "/healthz",
    }),
  ],
});
sdk.start();

for (const signal of ["SIGINT", "SIGTERM"]) {
  process.once(signal, () => {
    sdk.shutdown().finally(() => process.exit(0));
  });
}
