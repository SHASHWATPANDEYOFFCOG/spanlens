# Demo shop

Three small services, each instrumented with its language's OpenTelemetry SDK, that generate real multi-language traces for Spanlens. Nothing here fabricates spans: every span comes from a real request handled by real code.

```
k6 (traffic/shop.js)
  └─▶ frontend-api   Node.js 24, :9001   GET /api/products, POST /api/checkout
        └─▶ checkout   Go, :9002          POST /checkout  (+ simulated payment.charge span)
              └─▶ inventory  Python FastAPI, :9003  POST /reserve
```

All three export OTLP/HTTP (protobuf) and are configured only through the standard variables: `OTEL_SERVICE_NAME`, `OTEL_EXPORTER_OTLP_ENDPOINT` and, once Spanlens ingest exists (phase 2), `OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer sl_ingest_..."`.

## Fault flags

Set these on the service, then restart it.

| Variable | Service | Effect |
|---|---|---|
| `FAULT_INVENTORY_LATENCY_MS` | inventory | Extra latency on every reservation, recorded as an `inventory.slow_path` span (the "slow inventory" flag) |
| `FAULT_INVENTORY_ERROR_RATE` | inventory | 0..1 share of reservations that fail with 503 |
| `FAULT_PAYMENT_ERROR_RATE` | checkout | 0..1 share of payments that fail; `payment.charge` and the checkout span get error status |
| `FAULT_PAYMENT_LATENCY_MS` | checkout | Extra latency on every payment |
| `FAULT_FRONTEND_ERROR_RATE` | frontend-api | 0..1 share of checkouts that fail with 500 before calling checkout |

Invalid values stop the service at start-up with a message naming the variable.

## Run with Docker Compose

```sh
make demo        # collector, three services, k6 at DEMO_RATE (default 2/s) for DEMO_DURATION (default 24h)
make demo-down
```

Fault flags pass through from `.env` or the shell, for example `FAULT_INVENTORY_LATENCY_MS=400 make demo`.

## Run without Docker

This is how the week 1 gate was checked on Windows (see docs/PROGRESS.md). Each command runs in its own terminal from the repository root.

```sh
# 1. Collector (otelcol-contrib 0.167.0): OTLP on 127.0.0.1:4317/4318,
#    spans written to demo/collector/out/traces.jsonl
otelcol-contrib --config demo/collector/config.yaml

# 2. inventory
cd demo/inventory && python -m venv .venv && .venv/Scripts/pip install -r requirements.txt   # once
OTEL_SERVICE_NAME=inventory OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4318 \
  .venv/Scripts/python -m uvicorn app:app --host 127.0.0.1 --port 9003

# 3. checkout
cd demo/checkout
OTEL_SERVICE_NAME=checkout OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4318 \
  INVENTORY_URL=http://127.0.0.1:9003 go run .

# 4. frontend-api
cd demo/frontend-api && npm ci   # once
OTEL_SERVICE_NAME=frontend-api OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4318 \
  CHECKOUT_URL=http://127.0.0.1:9002 npm start

# 5. traffic
RATE=5 DURATION=20s k6 run demo/traffic/shop.js
```

## Notes

- frontend-api is CommonJS on purpose. `@opentelemetry/instrumentation-http` patches `node:http` through `require` hooks; with an ES module `import` the server produced no HTTP spans and no trace propagation. This was found by running the demo, not by inspection.
- The inventory service skips FastAPI's per-message ASGI `http send` and `http receive` sub-spans and `/healthz`; checkout and frontend-api also skip health checks.
- Span names use route patterns (`POST /checkout`), never raw paths, so names stay low-cardinality.
