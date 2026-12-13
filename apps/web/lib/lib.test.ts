import { describe, expect, it } from "vitest";
import type { Span } from "./api-types";
import { formatCount, formatDuration, formatPercent, formatRate, severityLevel } from "./format";
import { SSEParser } from "./sse";
import { parseRange, rangeQuery, resolveRange, stepFor, writeRange } from "./time-range";
import { barGeometry, buildRows, niceTicks, visibleRows } from "./waterfall";

describe("formatDuration", () => {
  it.each([
    [0, "0ms"],
    [0.0004, "1µs"],
    [0.82, "820µs"],
    [1.5, "1.5ms"],
    [12.44, "12.4ms"],
    [250, "250ms"],
    [1843.2, "1.84s"],
    [12_000, "12s"],
    [125_000, "2m 05s"],
    [3_660_000, "1h 01m"],
    [-1, "–"],
    [Number.NaN, "–"],
  ])("%s ms → %s", (ms, want) => expect(formatDuration(ms)).toBe(want));
});

describe("number formats", () => {
  it("percent", () => {
    expect(formatPercent(0)).toBe("0%");
    expect(formatPercent(0.00005)).toBe("<0.01%");
    expect(formatPercent(0.0004)).toBe("0.04%");
    expect(formatPercent(0.123)).toBe("12.3%");
    expect(formatPercent(1)).toBe("100%");
  });
  it("count and rate", () => {
    expect(formatCount(9999)).toBe("9,999");
    expect(formatCount(12_345)).toBe("12.3K");
    expect(formatRate(0)).toBe("0/s");
    expect(formatRate(0.005)).toBe("0.3/min");
    expect(formatRate(2.5)).toBe("2.5/s");
    expect(formatRate(1234)).toBe("1,234/s");
  });
  it("severity levels from number, then text", () => {
    expect(severityLevel(17)).toBe("error");
    expect(severityLevel(9)).toBe("info");
    expect(severityLevel(0, "WARNING")).toBe("warn");
    expect(severityLevel(0, "")).toBe("info");
  });
});

describe("time range", () => {
  const params = (q: string) => new URLSearchParams(q);
  it("defaults to the last hour", () => {
    expect(parseRange(params(""))).toEqual({ kind: "relative", key: "1h" });
    expect(parseRange(params("range=nope"))).toEqual({ kind: "relative", key: "1h" });
  });
  it("accepts absolute ranges within 7 days, rejects inverted ones", () => {
    const s = "2026-12-14T10:00:00.000Z";
    const e = "2026-12-14T11:00:00.000Z";
    expect(parseRange(params(`start=${s}&end=${e}`))).toEqual({ kind: "absolute", start: Date.parse(s), end: Date.parse(e) });
    expect(parseRange(params(`start=${e}&end=${s}`)).kind).toBe("relative");
    expect(parseRange(params(`start=2026-11-01T00:00:00Z&end=${e}`)).kind).toBe("relative");
  });
  it("resolves relative ranges against the anchor", () => {
    const r = resolveRange({ kind: "relative", key: "15m" }, 1_000_000_000);
    expect(r.end.getTime() - r.start.getTime()).toBe(15 * 60_000);
    expect(r.end.getTime()).toBe(1_000_000_000);
  });
  it("round-trips through the URL and keeps other parameters", () => {
    const out = writeRange(params("service=checkout&range=6h"), { kind: "relative", key: "1h" });
    expect(out.toString()).toBe("service=checkout");
    const abs = writeRange(out, { kind: "absolute", start: 0, end: 60_000 });
    expect(parseRange(abs)).toEqual({ kind: "absolute", start: 0, end: 60_000 });
    expect(rangeQuery(params("range=24h&service=x"))).toBe("?range=24h");
  });
  it("picks a chart step of at least one minute", () => {
    expect(stepFor(new Date(0), new Date(3_600_000))).toBe(60);
    expect(stepFor(new Date(0), new Date(7 * 86_400_000))).toBe(7200);
  });
});

describe("SSE parser", () => {
  it("joins chunks, skips heartbeat comments and handles CRLF", () => {
    const p = new SSEParser();
    expect(p.push("event: log\ndata: {\"a\"")).toEqual([]);
    expect(p.push(":1}\n\n: ping\n\n")).toEqual([{ event: "log", data: '{"a":1}' }]);
    expect(p.push("data: x\r\ndata: y\r\n\r\n")).toEqual([{ event: "message", data: "x\ny" }]);
  });
});

function span(id: string, depth: number, offset = 0, dur = 10): Span {
  return {
    span_id: id,
    service_name: "s",
    span_name: id,
    span_kind: "server",
    status_code: "unset",
    start: "2026-12-14T00:00:00Z",
    duration_ms: dur,
    offset_ms: offset,
    depth,
    resource_attributes: null,
    attributes: null,
    events: null,
  };
}

describe("waterfall maths", () => {
  // root ─┬─ a ── a1
  //       └─ b
  const spans = [span("root", 0), span("a", 1), span("a1", 2), span("b", 1)];
  const rows = buildRows(spans);

  it("finds parents and children from depth-first order", () => {
    expect(rows.map((r) => r.parentIndex)).toEqual([-1, 0, 1, 0]);
    expect(rows.map((r) => r.hasChildren)).toEqual([true, true, false, false]);
  });
  it("collapsing hides only descendants", () => {
    expect(visibleRows(rows, new Set(["a"])).map((r) => r.span.span_id)).toEqual(["root", "a", "b"]);
    expect(visibleRows(rows, new Set(["root"])).map((r) => r.span.span_id)).toEqual(["root"]);
    expect(visibleRows(rows, new Set()).length).toBe(4);
  });
  it("keeps bars inside the track with a minimum width", () => {
    expect(barGeometry(0, 50, 100)).toEqual({ left: 0, width: 50 });
    expect(barGeometry(100, 0, 100)).toEqual({ left: 99.8, width: 0.2 });
    expect(barGeometry(10, 0.001, 100).width).toBe(0.2);
    expect(barGeometry(0, 5, 0)).toEqual({ left: 0, width: 100 });
  });
  it("produces nice ticks", () => {
    expect(niceTicks(1000)).toEqual([0, 200, 400, 600, 800, 1000]);
    expect(niceTicks(1843)).toEqual([0, 500, 1000, 1500]);
  });
  it("lays out 5,000 spans quickly", () => {
    const big = Array.from({ length: 5000 }, (_, i) => span(`s${i}`, i === 0 ? 0 : 1 + (i % 4)));
    const t0 = performance.now();
    const r = buildRows(big);
    visibleRows(r, new Set(["s1", "s100"]));
    expect(performance.now() - t0).toBeLessThan(50);
  });
});
