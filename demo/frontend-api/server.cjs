// Demo shop frontend API (Node.js). Serves the product catalogue and places
// orders through the Go checkout service. It exists to produce realistic,
// multi-language traces for Spanlens.
//
// Fault flags (environment variables, read at start-up):
//   FAULT_FRONTEND_ERROR_RATE   0..1 share of requests that fail with HTTP 500
const http = require("node:http");
const { SpanStatusCode, trace } = require("@opentelemetry/api");

const PORT = Number(process.env.PORT ?? 9001);
const CHECKOUT_URL = new URL(process.env.CHECKOUT_URL ?? "http://localhost:9002");
const tracer = trace.getTracer("spanlens.demo.frontend-api");

function rate(name) {
  const raw = process.env[name];
  if (!raw) return 0;
  const v = Number(raw);
  if (!(v >= 0 && v <= 1)) throw new Error(`${name} must be between 0 and 1, got ${JSON.stringify(raw)}`);
  return v;
}
const ERROR_RATE = rate("FAULT_FRONTEND_ERROR_RATE");

const products = [
  { sku: "lens-35mm", name: "35 mm prime lens" },
  { sku: "lens-85mm", name: "85 mm portrait lens" },
  { sku: "tripod-cf", name: "Carbon tripod" },
  { sku: "filter-nd8", name: "ND8 filter" },
  { sku: "strap-leather", name: "Leather strap" },
];

function send(res, status, body) {
  res.writeHead(status, { "Content-Type": "application/json" });
  res.end(JSON.stringify(body));
}

async function readJSON(req, limit = 64 * 1024) {
  let size = 0;
  const chunks = [];
  for await (const chunk of req) {
    size += chunk.length;
    if (size > limit) throw Object.assign(new Error("body too large"), { status: 413 });
    chunks.push(chunk);
  }
  try {
    return JSON.parse(Buffer.concat(chunks).toString("utf8"));
  } catch {
    throw Object.assign(new Error("invalid JSON"), { status: 400 });
  }
}

// Uses node:http (not fetch) so the HTTP instrumentation creates the client
// span and injects the traceparent header.
function postJSON(url, body) {
  return new Promise((resolve, reject) => {
    const data = JSON.stringify(body);
    const req = http.request(
      url,
      { method: "POST", headers: { "Content-Type": "application/json", "Content-Length": Buffer.byteLength(data) }, timeout: 10_000 },
      (res) => {
        const chunks = [];
        res.on("data", (c) => chunks.push(c));
        res.on("end", () => resolve({ status: res.statusCode ?? 0, body: Buffer.concat(chunks).toString("utf8") }));
      },
    );
    req.on("timeout", () => req.destroy(new Error("checkout timed out")));
    req.on("error", reject);
    req.end(data);
  });
}

function nameSpan(req, route) {
  const span = trace.getActiveSpan();
  span?.updateName(`${req.method} ${route}`);
  span?.setAttribute("http.route", route);
  return span;
}

async function handle(req, res) {
  const path = new URL(req.url ?? "/", "http://x").pathname;

  if (req.method === "GET" && path === "/healthz") return send(res, 200, { status: "ok" });

  if (req.method === "GET" && path === "/api/products") {
    nameSpan(req, "/api/products");
    return send(res, 200, { products });
  }

  if (req.method === "POST" && path === "/api/checkout") {
    const span = nameSpan(req, "/api/checkout");
    if (Math.random() < ERROR_RATE) {
      span?.setStatus({ code: SpanStatusCode.ERROR, message: "injected frontend failure" });
      return send(res, 500, { error: "injected failure" });
    }
    const order = await readJSON(req);
    const items = await tracer.startActiveSpan("cart.validate", (s) => {
      try {
        const valid = Array.isArray(order.items)
          ? order.items.filter((i) => products.some((p) => p.sku === i?.sku) && Number.isInteger(i.qty) && i.qty > 0 && i.qty <= 10)
          : [];
        s.setAttribute("app.cart.items", valid.length);
        return valid;
      } finally {
        s.end();
      }
    });
    if (items.length === 0) return send(res, 400, { error: "cart is empty or invalid" });

    const result = await postJSON(new URL("/checkout", CHECKOUT_URL), { user_id: String(order.user_id ?? "anonymous"), items });
    if (result.status >= 400) {
      span?.setStatus({ code: SpanStatusCode.ERROR, message: `checkout returned ${result.status}` });
      return send(res, result.status === 409 ? 409 : 502, { error: "checkout failed" });
    }
    return send(res, 200, JSON.parse(result.body));
  }

  return send(res, 404, { error: "not found" });
}

const server = http.createServer((req, res) => {
  handle(req, res).catch((err) => {
    const span = trace.getActiveSpan();
    span?.recordException(err);
    span?.setStatus({ code: SpanStatusCode.ERROR, message: err.message });
    if (!res.headersSent) send(res, err.status ?? 500, { error: err.status ? err.message : "internal error" });
    if (!err.status) console.error("request failed:", err.message);
  });
});

server.listen(PORT, () => console.log(`frontend-api listening on :${PORT}`));
