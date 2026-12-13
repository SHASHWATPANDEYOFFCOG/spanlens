/**
 * TEST FIXTURES ONLY. These responses stand in for the Spanlens API in
 * Playwright runs on machines without ClickHouse, so every page can be
 * rendered, screenshotted and checked with axe. They are never bundled into
 * the app and are not telemetry from any real system. Shapes follow
 * docs/api/openapi.yaml.
 */
import type { Page, Route } from "@playwright/test";

const API = "http://localhost:8080";
const NOW = Date.parse("2026-12-14T12:00:00.000Z");
const iso = (ms: number) => new Date(ms).toISOString();

// Deterministic pseudo-random numbers so screenshots are stable.
function rng(seed: number) {
  let s = seed >>> 0;
  return () => {
    s = (Math.imul(s, 1664525) + 1013904223) >>> 0;
    return s / 2 ** 32;
  };
}

export const session = {
  access_token: "fixture-token",
  token_type: "Bearer",
  expires_at: iso(NOW + 15 * 60_000),
  user: { id: "u1", email: "dev@example.com" },
  tenant: { id: "t1", name: "Fixture workspace", slug: "fixture" },
  role: "owner",
};

const services = [
  { service_name: "checkout", calls: 41210, errors: 1030, error_rate: 0.025, rate_per_sec: 11.45, p50_ms: 84, p95_ms: 912, p99_ms: 1840 },
  { service_name: "frontend-api", calls: 52344, errors: 420, error_rate: 0.008, rate_per_sec: 14.54, p50_ms: 120, p95_ms: 1003, p99_ms: 2101 },
  { service_name: "inventory", calls: 39876, errors: 12, error_rate: 0.0003, rate_per_sec: 11.08, p50_ms: 22, p95_ms: 640, p99_ms: 811 },
];

function red(url: URL) {
  const start = Date.parse(url.searchParams.get("start") ?? iso(NOW - 3_600_000));
  const end = Date.parse(url.searchParams.get("end") ?? iso(NOW));
  const step = Number(url.searchParams.get("step") ?? 60);
  const r = rng(start / 1000 + (url.searchParams.get("service") ?? "").length);
  const points = [];
  for (let t = Math.ceil(start / 1000 / step) * step; t * 1000 <= end; t += step) {
    const base = 10 + 4 * Math.sin(t / 900);
    const slow = t * 1000 > end - 20 * 60_000 ? 2.2 : 1;
    points.push({
      time: iso(t * 1000),
      rate_per_sec: base + r() * 2,
      error_rate: Math.max(0, 0.01 + (r() - 0.5) * 0.02),
      p50_ms: 80 + r() * 20,
      p95_ms: (400 + r() * 150) * slow,
      p99_ms: (700 + r() * 300) * slow,
      calls: Math.round((base + r() * 2) * step),
    });
  }
  return { step_seconds: step, points };
}

function traceSummaries() {
  const r = rng(7);
  return Array.from({ length: 60 }, (_, i) => {
    const err = i % 9 === 0;
    const dur = err ? 1500 + r() * 900 : 60 + r() * r() * 1400;
    return {
      trace_id: (i + 1).toString(16).padStart(32, "a"),
      root_service: "frontend-api",
      root_operation: i % 3 === 0 ? "POST /checkout" : i % 3 === 1 ? "GET /products" : "GET /cart",
      start: iso(NOW - 55 * 60_000 + i * 55_000),
      duration_ms: dur,
      span_count: 6 + (i % 7) * 3,
      error: err,
      services: i % 3 === 0 ? ["frontend-api", "checkout", "inventory"] : ["frontend-api", "inventory"],
      sample_weight: err ? 1 : 10,
    };
  }).reverse();
}

/** Applies the same filters and cursor paging as GET /traces, so pages that
 * ask for "errors only" or "slower than p95" get what the API would return. */
function searchTraces(url: URL) {
  const q = url.searchParams;
  const service = q.get("service") ?? "";
  const status = q.get("status") ?? "";
  const min = Number(q.get("min_duration_ms") ?? "") || 0;
  const max = Number(q.get("max_duration_ms") ?? "") || Infinity;
  const limit = Number(q.get("limit") ?? 100) || 100;
  const offset = Number(q.get("cursor") ?? 0) || 0;
  const rows = traceSummaries().filter(
    (t) =>
      (!service || t.services.includes(service)) &&
      (status !== "error" || t.error) &&
      (status !== "ok" || !t.error) &&
      t.duration_ms >= min &&
      t.duration_ms <= max,
  );
  const page = rows.slice(offset, offset + limit);
  return { traces: page, ...(offset + limit < rows.length ? { next_cursor: String(offset + limit) } : {}) };
}

function span(id: string, parent: string | undefined, depth: number, service: string, name: string, offset: number, dur: number, extra: Record<string, unknown> = {}) {
  return {
    span_id: id,
    parent_span_id: parent,
    service_name: service,
    span_name: name,
    span_kind: depth === 0 ? "server" : "client",
    status_code: "unset",
    start: iso(NOW - 600_000 + offset),
    duration_ms: dur,
    offset_ms: offset,
    depth,
    resource_attributes: { "service.name": service, "telemetry.sdk.language": service === "checkout" ? "go" : service === "inventory" ? "python" : "nodejs" },
    attributes: { "http.request.method": "POST", "http.route": name.split(" ")[1] ?? name, "app.user_id": "u-1842" },
    events: null,
    ...extra,
  };
}

/** A checkout trace whose critical path runs through a slow inventory.reserve call. */
export function trace(size = 0) {
  const spans = [
    span("1000000000000001", undefined, 0, "frontend-api", "POST /checkout", 0, 1843.2, { on_critical_path: true, self_time_ms: 41 }),
    span("1000000000000002", "1000000000000001", 1, "frontend-api", "GET session", 3, 12),
    span("1000000000000003", "1000000000000001", 1, "checkout", "POST /pay", 20, 1780, { on_critical_path: true, self_time_ms: 120 }),
    span("1000000000000004", "1000000000000003", 2, "checkout", "SELECT orders", 30, 18),
    span("1000000000000005", "1000000000000003", 2, "inventory", "inventory.reserve", 60, 1612, {
      on_critical_path: true,
      self_time_ms: 1544,
      status_code: "error",
      status_message: "timeout waiting for row lock",
      events: [{ time: iso(NOW - 600_000 + 1600), name: "exception", attributes: { "exception.type": "LockTimeout", "exception.message": "row lock wait exceeded 1500ms" } }],
    }),
    span("1000000000000006", "1000000000000005", 3, "inventory", "SELECT stock FOR UPDATE", 70, 1540, { on_critical_path: true, self_time_ms: 1540 }),
    span("1000000000000007", "1000000000000003", 2, "checkout", "publish order.created", 1690, 22),
  ];
  for (let i = 0; i < size; i++) spans.push(span(`2${String(i).padStart(15, "0")}`, "1000000000000001", 1 + (i % 4), i % 2 ? "checkout" : "inventory", `cache.get item-${i}`, 5 + ((i * 7) % 1700), 3 + (i % 40)));
  return {
    trace_id: "4bf92f3577b34da6a3ce929d0e0e4736",
    start: iso(NOW - 600_000),
    duration_ms: 1843.2,
    services: ["frontend-api", "checkout", "inventory"],
    error: true,
    sample_weight: 1,
    spans,
    critical_path: ["1000000000000001", "1000000000000003", "1000000000000005", "1000000000000006"],
    warnings: ["inventory's clock is 3 ms behind checkout's; 1 span was shifted to start inside its parent."],
  };
}

function logs(n = 80) {
  const sev = [
    ["INFO", 9],
    ["INFO", 9],
    ["WARN", 13],
    ["ERROR", 17],
    ["DEBUG", 5],
  ] as const;
  return Array.from({ length: n }, (_, i) => {
    const [text, num] = sev[i % sev.length];
    return {
      timestamp: iso(NOW - i * 37_000),
      trace_id: i % 2 ? "4bf92f3577b34da6a3ce929d0e0e4736" : undefined,
      span_id: i % 2 ? "1000000000000005" : undefined,
      severity_text: text,
      severity_number: num,
      service_name: services[i % 3].service_name,
      body: num >= 17 ? `reserve failed for order ${4200 + i}: row lock wait exceeded 1500ms` : `handled request ${i} in ${20 + (i % 9) * 11}ms`,
      resource_attributes: { "service.name": services[i % 3].service_name },
      attributes: { "code.function": "reserve", "order.id": String(4200 + i) },
    };
  });
}

function histogram() {
  const buckets = [];
  for (let i = 59; i >= 0; i--) {
    buckets.push({ time: iso(NOW - i * 60_000), counts: { INFO: 40 + ((i * 13) % 25), WARN: (i * 7) % 6, ERROR: i < 15 ? 4 + (i % 5) : i % 2, DEBUG: 8 } });
  }
  return { step_seconds: 60, buckets };
}

const map = {
  nodes: services.map((s) => ({ service_name: s.service_name, calls: s.calls, error_rate: s.error_rate, p95_ms: s.p95_ms })),
  edges: [
    { parent_service: "frontend-api", child_service: "checkout", calls: 20111, errors: 503, error_rate: 0.025, p95_ms: 950 },
    { parent_service: "frontend-api", child_service: "inventory", calls: 30210, errors: 9, error_rate: 0.0003, p95_ms: 120 },
    { parent_service: "checkout", child_service: "inventory", calls: 20044, errors: 980, error_rate: 0.049, p95_ms: 1610 },
  ],
};

const ruleState = (state: string, sinceAgo: number, value: number | null) => ({ state, since: iso(NOW - sinceAgo), last_value: value, last_evaluated_at: iso(NOW - 12_000) });

const alertRules = [
  {
    id: "r1",
    name: "Checkout p95 latency",
    kind: "p95_latency",
    service: "checkout",
    span_name: "",
    log_query: "",
    comparator: "gt",
    threshold: 800,
    window_s: 300,
    for_s: 300,
    severity: "critical",
    webhook_url: "https://hooks.example.com/…",
    enabled: true,
    created_by: "u1",
    created_at: iso(NOW - 7 * 86_400_000),
    updated_at: iso(NOW - 2 * 86_400_000),
    state: ruleState("firing", 1_260_000, 912),
  },
  {
    id: "r2",
    name: "Payments error rate",
    kind: "error_rate",
    service: "checkout",
    span_name: "POST /pay",
    log_query: "",
    comparator: "gt",
    threshold: 0.02,
    window_s: 300,
    for_s: 120,
    severity: "warning",
    webhook_url: "https://hooks.example.com/…",
    enabled: true,
    created_by: "u1",
    created_at: iso(NOW - 6 * 86_400_000),
    updated_at: iso(NOW - 6 * 86_400_000),
    state: ruleState("pending", 60_000, 0.049),
  },
  {
    id: "r3",
    name: "Inventory timeouts in logs",
    kind: "log_match_count",
    service: "inventory",
    span_name: "",
    log_query: "timeout",
    comparator: "gte",
    threshold: 10,
    window_s: 600,
    for_s: 0,
    severity: "info",
    webhook_url: "https://hooks.example.com/…",
    enabled: false,
    created_by: "u1",
    created_at: iso(NOW - 3 * 86_400_000),
    updated_at: iso(NOW - 86_400_000),
    state: ruleState("ok", 3 * 86_400_000, 2),
  },
];

const delivery = (id: string, status: string, attempts: number, code: number | null, error: string | null, at: number) => ({
  id,
  status,
  attempts,
  last_status_code: code,
  last_error: error,
  delivered_at: status === "delivered" ? iso(at + 400) : null,
});

const alertEvents = [
  { id: "e3", rule_id: "r2", rule_name: "Payments error rate", from_state: "ok", to_state: "pending", value: 0.049, example_trace_ids: [], at: iso(NOW - 60_000), deliveries: [] },
  {
    id: "e2",
    rule_id: "r1",
    rule_name: "Checkout p95 latency",
    from_state: "pending",
    to_state: "firing",
    value: 912,
    example_trace_ids: ["4bf92f3577b34da6a3ce929d0e0e4736", "0af7651916cd43dd8448eb211c80319c"],
    at: iso(NOW - 1_260_000),
    deliveries: [delivery("d2", "pending", 2, 503, "receiver answered 503", NOW - 1_260_000)],
  },
  {
    id: "e1",
    rule_id: "r1",
    rule_name: "Checkout p95 latency",
    from_state: "firing",
    to_state: "ok",
    value: 410,
    example_trace_ids: [],
    at: iso(NOW - 86_400_000),
    deliveries: [delivery("d1", "delivered", 1, 204, null, NOW - 86_400_000)],
  },
];

const settingsFixtures = {
  retention: { traces_days: 7, logs_days: 14, updated_at: iso(NOW - 10 * 86_400_000) },
  sampling: { keep_errors: true, slow_threshold_ms: { checkout: 1500, "frontend-api": 2000 }, base_rate: 0.1, decision_wait_ms: 10_000, updated_at: iso(NOW - 4 * 86_400_000), applies_within_s: 30 },
  quotas: { spans_per_sec: 5000, logs_per_sec: 5000, max_payload_bytes: 4 * 1024 * 1024, updated_at: iso(NOW - 10 * 86_400_000), editable: true, applies_within_s: 30 },
};

const members = [
  { user_id: "u1", email: "dev@example.com", role: "owner", joined_at: iso(NOW - 10 * 86_400_000) },
  { user_id: "u2", email: "oncall@example.com", role: "developer", joined_at: iso(NOW - 8 * 86_400_000) },
  { user_id: "u3", email: "reader@example.com", role: "viewer", joined_at: iso(NOW - 2 * 86_400_000) },
];

export type Mode = "data" | "empty" | "error";

/** Serves fixture responses for every API call the app makes. */
export async function mockApi(page: Page, mode: Mode = "data", opts: { traceSize?: number } = {}) {
  await page.route(`${API}/api/v1/**`, async (route: Route) => {
    const url = new URL(route.request().url());
    const path = url.pathname.replace("/api/v1", "");
    const json = (body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body), headers: { "Access-Control-Allow-Origin": "http://localhost:3100", "Access-Control-Allow-Credentials": "true" } });

    if (route.request().method() === "OPTIONS") {
      return route.fulfill({
        status: 204,
        headers: {
          "Access-Control-Allow-Origin": "http://localhost:3100",
          "Access-Control-Allow-Credentials": "true",
          "Access-Control-Allow-Headers": "Authorization, Content-Type, Accept",
          "Access-Control-Allow-Methods": "GET, POST, PUT, PATCH, DELETE",
        },
      });
    }
    if (path === "/auth/refresh") return json(session);
    if (mode === "error" && !path.startsWith("/auth")) {
      return route.fulfill({
        status: 503,
        contentType: "application/problem+json",
        body: JSON.stringify({ type: "/problems/unavailable", title: "Storage unavailable", status: 503, detail: "ClickHouse did not answer.", request_id: "req-fixture-1" }),
        headers: { "Access-Control-Allow-Origin": "http://localhost:3100", "Access-Control-Allow-Credentials": "true" },
      });
    }
    const empty = mode === "empty";
    if (path === "/onboarding/status") return json(empty ? { received: false, spans_last_hour: 0, services: [] } : { received: true, last_span_at: iso(NOW - 4000), spans_last_hour: 41_230, services: services.map((s) => s.service_name) });
    if (path === "/services") return json({ services: empty ? [] : services });
    if (/^\/services\/[^/]+\/operations$/.test(path))
      return json({
        operations: empty
          ? []
          : [
              { span_name: "POST /pay", calls: 20044, errors: 980, error_rate: 0.049, rate_per_sec: 5.6, p50_ms: 140, p95_ms: 1610, p99_ms: 1900 },
              { span_name: "GET /orders", calls: 21166, errors: 50, error_rate: 0.0024, rate_per_sec: 5.9, p50_ms: 31, p95_ms: 88, p99_ms: 140 },
            ],
      });
    if (path === "/metrics/red") return json(empty ? { step_seconds: 60, points: [] } : red(url));
    if (path === "/service-map") return json(empty ? { nodes: [], edges: [] } : map);
    if (path === "/traces") return json(empty ? { traces: [] } : searchTraces(url));
    if (/^\/traces\/[0-9a-f]{32}\/logs$/.test(path)) return json({ logs: empty ? [] : logs(6), truncated: false });
    if (/^\/traces\/[0-9a-f]{32}$/.test(path)) return empty ? json({ type: "/problems/not-found", title: "Not found", status: 404 }, 404) : json(trace(opts.traceSize));
    if (path === "/logs/histogram") return json(empty ? { step_seconds: 60, buckets: [] } : histogram());
    if (path === "/logs") return json({ logs: empty ? [] : logs() });
    if (path === "/logs/tail") {
      const body = logs(3)
        .map((l) => `event: log\ndata: ${JSON.stringify({ ...l, timestamp: iso(Date.now()) })}\n\n`)
        .join("");
      return route.fulfill({ status: 200, contentType: "text/event-stream", body, headers: { "Access-Control-Allow-Origin": "http://localhost:3100", "Access-Control-Allow-Credentials": "true" } });
    }
    if (path === "/api-keys")
      return json({
        api_keys: empty
          ? []
          : [{ id: "k1", name: "demo-shop", kind: "ingest", prefix: "7c1e0a2b", created_by: "u1", created_at: iso(NOW - 86_400_000), last_used_at: iso(NOW - 5000), revoked_at: null }],
      });
    const method = route.request().method();
    if (path === "/alert-rules" && method === "POST") {
      const spec = route.request().postDataJSON() as Record<string, unknown>;
      const rule = { ...alertRules[0], ...spec, id: "r4", webhook_url: "https://hooks.example.com/…", state: ruleState("ok", 0, null) };
      // A made-up, obviously fake value so the "shown once" panel can render.
      return json({ alert_rule: rule, secret: `whsec_${"fixture".repeat(6)}` }, 201);
    }
    if (path === "/alert-rules") return json({ alert_rules: empty ? [] : alertRules });
    if (/^\/alert-rules\/[^/]+\/test$/.test(path)) {
      const send = url.searchParams.get("send") === "true";
      return json({ value: 912, breached: true, notification: {}, ...(send ? { delivery: { ok: true, status_code: 204 } } : {}) });
    }
    if (path === "/alert-events") {
      const rule = url.searchParams.get("rule_id");
      return json({ alert_events: empty ? [] : alertEvents.filter((e) => !rule || e.rule_id === rule) });
    }
    if (path === "/settings/retention" || path === "/settings/sampling" || path === "/settings/quotas") {
      const current = settingsFixtures[path.slice("/settings/".length) as keyof typeof settingsFixtures];
      if (method === "PUT") return json({ ...current, ...(route.request().postDataJSON() as object), updated_at: iso(NOW) });
      return json(current);
    }
    if (path === "/members") return json({ members });
    return json({ type: "about:blank", title: "Not mocked", status: 404, detail: path }, 404);
  });
}

export const FIXTURE_NOW = NOW;
