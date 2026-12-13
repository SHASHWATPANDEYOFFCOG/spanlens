/**
 * The global time range lives in the URL so any view can be shared:
 * `?range=1h` for a relative range, or `?start=<iso>&end=<iso>` for an
 * absolute one. Relative ranges resolve against an anchor time (page load or
 * the last refresh) so a view's queries all agree on the same window.
 */

export const RELATIVE_RANGES = [
  { key: "15m", label: "Last 15 minutes", ms: 15 * 60_000 },
  { key: "1h", label: "Last 1 hour", ms: 3_600_000 },
  { key: "6h", label: "Last 6 hours", ms: 6 * 3_600_000 },
  { key: "24h", label: "Last 24 hours", ms: 24 * 3_600_000 },
  { key: "7d", label: "Last 7 days", ms: 7 * 24 * 3_600_000 },
] as const;

export type RelativeKey = (typeof RELATIVE_RANGES)[number]["key"];
export const DEFAULT_RANGE: RelativeKey = "1h";
/** The API rejects ranges longer than this (QUERY_MAX_RANGE_HOURS default). */
export const MAX_RANGE_MS = 7 * 24 * 3_600_000;

export type RangeSpec = { kind: "relative"; key: RelativeKey } | { kind: "absolute"; start: number; end: number };

export interface ResolvedRange {
  start: Date;
  end: Date;
  label: string;
  spec: RangeSpec;
}

interface ParamReader {
  get(name: string): string | null;
}

/** Reads the range from URL parameters; anything invalid falls back to the default. */
export function parseRange(params: ParamReader): RangeSpec {
  const start = Date.parse(params.get("start") ?? "");
  const end = Date.parse(params.get("end") ?? "");
  if (Number.isFinite(start) && Number.isFinite(end) && start < end && end - start <= MAX_RANGE_MS) {
    return { kind: "absolute", start, end };
  }
  const key = params.get("range");
  const rel = RELATIVE_RANGES.find((r) => r.key === key);
  return { kind: "relative", key: rel?.key ?? DEFAULT_RANGE };
}

export function resolveRange(spec: RangeSpec, anchor: number): ResolvedRange {
  if (spec.kind === "absolute") {
    return { start: new Date(spec.start), end: new Date(spec.end), label: "Custom range", spec };
  }
  const rel = RELATIVE_RANGES.find((r) => r.key === spec.key) ?? RELATIVE_RANGES[1];
  return { start: new Date(anchor - rel.ms), end: new Date(anchor), label: rel.label, spec };
}

/** Writes a range into URL parameters, removing the other form. */
export function writeRange(params: URLSearchParams, spec: RangeSpec): URLSearchParams {
  const next = new URLSearchParams(params);
  next.delete("range");
  next.delete("start");
  next.delete("end");
  if (spec.kind === "absolute") {
    next.set("start", new Date(spec.start).toISOString());
    next.set("end", new Date(spec.end).toISOString());
  } else if (spec.key !== DEFAULT_RANGE) {
    next.set("range", spec.key);
  }
  return next;
}

/** The range part of a URL, to carry the range when linking to another view. */
export function rangeQuery(params: ParamReader): string {
  const out = new URLSearchParams();
  for (const k of ["range", "start", "end"]) {
    const v = params.get(k);
    if (v) out.set(k, v);
  }
  const s = out.toString();
  return s ? `?${s}` : "";
}

/** Chart step in seconds for a range: about 120 points, at least 60 s (the red_1m grain). */
export function stepFor(start: Date, end: Date, points = 120): number {
  const raw = (end.getTime() - start.getTime()) / 1000 / points;
  const steps = [60, 120, 300, 600, 900, 1800, 3600, 7200, 21600, 43200, 86400];
  return steps.find((s) => s >= raw) ?? 86400;
}
