"""Demo shop inventory service (Python, FastAPI).

Reserves stock for the checkout service. It exists to produce realistic,
multi-language traces for Spanlens. The OpenTelemetry SDK is configured only
through the standard OTEL_* variables (OTEL_EXPORTER_OTLP_ENDPOINT,
OTEL_EXPORTER_OTLP_HEADERS, OTEL_SERVICE_NAME).

Fault flags (environment variables, read at start-up):

    FAULT_INVENTORY_LATENCY_MS   extra latency on every reservation (the "slow inventory" flag)
    FAULT_INVENTORY_ERROR_RATE   0..1 share of reservations that fail with HTTP 503
"""

import asyncio
import logging
import os
import random
from contextlib import asynccontextmanager

from fastapi import FastAPI, HTTPException
from opentelemetry import trace
from opentelemetry.exporter.otlp.proto.http.trace_exporter import OTLPSpanExporter
from opentelemetry.instrumentation.fastapi import FastAPIInstrumentor
from opentelemetry.sdk.resources import Resource
from opentelemetry.sdk.trace import TracerProvider
from opentelemetry.sdk.trace.export import BatchSpanProcessor
from opentelemetry.trace import Status, StatusCode
from pydantic import BaseModel, Field

log = logging.getLogger("inventory")
logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(name)s %(message)s")


def _float_env(key: str, lo: float, hi: float) -> float:
    raw = os.environ.get(key, "")
    if raw == "":
        return 0.0
    value = float(raw)
    if not lo <= value <= hi:
        raise ValueError(f"{key} must be between {lo} and {hi}, got {raw!r}")
    return value


LATENCY_S = _float_env("FAULT_INVENTORY_LATENCY_MS", 0, 60_000) / 1000
ERROR_RATE = _float_env("FAULT_INVENTORY_ERROR_RATE", 0, 1)
INITIAL_STOCK = 1000
RESTOCK_BELOW = 50

provider = TracerProvider(
    resource=Resource.create({"service.version": "0.1.0", "deployment.environment.name": os.environ.get("DEMO_ENVIRONMENT", "demo")})
)
provider.add_span_processor(BatchSpanProcessor(OTLPSpanExporter()))
trace.set_tracer_provider(provider)
tracer = trace.get_tracer("spanlens.demo.inventory")


@asynccontextmanager
async def lifespan(_: FastAPI):
    yield
    provider.shutdown()  # flush buffered spans on exit


app = FastAPI(title="demo inventory", lifespan=lifespan)
# Skip health checks and the per-message ASGI "http send/receive" sub-spans.
FastAPIInstrumentor.instrument_app(app, tracer_provider=provider, excluded_urls="healthz", exclude_spans=["receive", "send"])

stock: dict[str, int] = {}
lock = asyncio.Lock()


class Item(BaseModel):
    sku: str = Field(min_length=1, max_length=64)
    qty: int = Field(ge=1, le=100)


class ReserveRequest(BaseModel):
    items: list[Item] = Field(min_length=1, max_length=50)


@app.get("/healthz")
def healthz() -> str:
    return "ok"


@app.get("/stock/{sku}")
async def get_stock(sku: str) -> dict:
    return {"sku": sku, "available": stock.get(sku, INITIAL_STOCK)}


@app.post("/reserve")
async def reserve(req: ReserveRequest) -> dict:
    span = trace.get_current_span()
    span.set_attribute("app.reserve.items", len(req.items))

    if LATENCY_S:
        with tracer.start_as_current_span("inventory.slow_path") as slow:
            slow.set_attribute("app.fault.latency_ms", int(LATENCY_S * 1000))
            await asyncio.sleep(LATENCY_S)

    if random.random() < ERROR_RATE:
        span.set_status(Status(StatusCode.ERROR, "injected inventory failure"))
        log.error("injected inventory failure trace_id=%032x", span.get_span_context().trace_id)
        raise HTTPException(status_code=503, detail="inventory temporarily unavailable")

    async with lock:
        for item in req.items:
            with tracer.start_as_current_span("inventory.reserve_item") as child:
                child.set_attribute("app.sku", item.sku)
                child.set_attribute("app.qty", item.qty)
                # Simulated storage round trip.
                await asyncio.sleep(random.uniform(0.003, 0.015))
                available = stock.get(item.sku, INITIAL_STOCK)
                if available < item.qty:
                    child.set_status(Status(StatusCode.ERROR, "insufficient stock"))
                    raise HTTPException(status_code=409, detail=f"insufficient stock for {item.sku}")
                available -= item.qty
                if available < RESTOCK_BELOW:
                    available = INITIAL_STOCK
                    child.add_event("restocked", {"app.sku": item.sku})
                stock[item.sku] = available
    return {"reserved": len(req.items)}
