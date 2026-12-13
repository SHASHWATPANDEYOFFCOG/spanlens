// k6 script that drives the demo shop like a stream of shoppers: browse the
// catalogue, then sometimes check out. It produces real traces through all
// three services; nothing here fabricates telemetry.
//
//   k6 run demo/traffic/shop.js
//
// Environment:
//   SHOP_URL       frontend-api base URL (default http://localhost:9001)
//   RATE           iterations per second (default 5)
//   DURATION       how long to run (default 1m; use e.g. 24h for a live demo)
//   CHECKOUT_RATIO share of visits that check out, 0..1 (default 0.6)
//
// Fault flags are set on the services themselves (FAULT_* variables), so a
// running traffic script picks them up when a service restarts.
import http from "k6/http";
import { check } from "k6";

const BASE = __ENV.SHOP_URL || "http://localhost:9001";
const CHECKOUT_RATIO = Number(__ENV.CHECKOUT_RATIO || 0.6);

export const options = {
  scenarios: {
    shoppers: {
      executor: "constant-arrival-rate",
      rate: Number(__ENV.RATE || 5),
      timeUnit: "1s",
      duration: __ENV.DURATION || "1m",
      preAllocatedVUs: 10,
      maxVUs: 50,
    },
  },
  // Injected faults make some requests fail on purpose, so the run only
  // fails if the shop is unreachable, not on error status codes.
  thresholds: { checks: ["rate>0.5"] },
};

export default function () {
  const list = http.get(`${BASE}/api/products`, { tags: { name: "products" } });
  check(list, { "products 200": (r) => r.status === 200 });
  if (list.status !== 200 || Math.random() >= CHECKOUT_RATIO) return;

  const products = list.json("products");
  const count = 1 + Math.floor(Math.random() * 3);
  const items = [];
  for (let i = 0; i < count; i++) {
    const p = products[Math.floor(Math.random() * products.length)];
    items.push({ sku: p.sku, qty: 1 + Math.floor(Math.random() * 3) });
  }
  const res = http.post(`${BASE}/api/checkout`, JSON.stringify({ user_id: `u${Math.floor(Math.random() * 500)}`, items }), {
    headers: { "Content-Type": "application/json" },
    tags: { name: "checkout" },
  });
  check(res, { "checkout answered": (r) => r.status > 0 });
}
