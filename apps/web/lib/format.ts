/** Display formatting shared by every view. Pure functions, unit-tested. */

/** A duration in milliseconds with an automatic unit: 820µs, 12.4ms, 1.84s, 2m 05s. */
export function formatDuration(ms: number): string {
  if (!Number.isFinite(ms) || ms < 0) return "–";
  if (ms === 0) return "0ms";
  if (ms < 1) return `${Math.max(1, Math.round(ms * 1000))}µs`;
  if (ms < 10) return `${trim(ms.toFixed(2))}ms`;
  if (ms < 1000) return `${trim(ms.toFixed(ms < 100 ? 1 : 0))}ms`;
  const s = ms / 1000;
  if (s < 60) return `${trim(s.toFixed(s < 10 ? 2 : 1))}s`;
  const m = Math.floor(s / 60);
  const rest = Math.round(s - m * 60);
  if (m < 60) return `${m}m ${String(rest).padStart(2, "0")}s`;
  const h = Math.floor(m / 60);
  return `${h}h ${String(m - h * 60).padStart(2, "0")}m`;
}

function trim(s: string): string {
  return s.includes(".") ? s.replace(/\.?0+$/, "") : s;
}

/** A 0-1 ratio as a percentage: 0 → "0%", 0.0004 → "0.04%", 0.123 → "12.3%". */
export function formatPercent(ratio: number): string {
  if (!Number.isFinite(ratio)) return "–";
  const p = ratio * 100;
  if (p === 0) return "0%";
  if (p < 0.01) return "<0.01%";
  if (p < 1) return `${trim(p.toFixed(2))}%`;
  if (p < 100) return `${trim(p.toFixed(1))}%`;
  return "100%";
}

const compact = new Intl.NumberFormat("en", { notation: "compact", maximumFractionDigits: 1 });
const plain = new Intl.NumberFormat("en");

/** A count: exact below 10,000, compact above (12.3K). */
export function formatCount(n: number): string {
  if (!Number.isFinite(n)) return "–";
  return Math.abs(n) < 10_000 ? plain.format(n) : compact.format(n);
}

/** A request rate per second. */
export function formatRate(perSec: number): string {
  if (!Number.isFinite(perSec)) return "–";
  if (perSec === 0) return "0/s";
  if (perSec < 0.01) return `${trim((perSec * 60).toFixed(2))}/min`;
  if (perSec < 10) return `${trim(perSec.toFixed(2))}/s`;
  return `${formatCount(Math.round(perSec))}/s`;
}

const timeFmt = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
const dateTimeFmt = new Intl.DateTimeFormat(undefined, {
  month: "short",
  day: "numeric",
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hour12: false,
});

/** Local wall-clock time with milliseconds: 14:03:22.104. */
export function formatTime(iso: string | Date): string {
  const d = typeof iso === "string" ? new Date(iso) : iso;
  if (Number.isNaN(d.getTime())) return "–";
  return `${timeFmt.format(d)}.${String(d.getMilliseconds()).padStart(3, "0")}`;
}

/** Local date and time: Dec 14, 14:03:22. */
export function formatDateTime(iso: string | Date): string {
  const d = typeof iso === "string" ? new Date(iso) : iso;
  return Number.isNaN(d.getTime()) ? "–" : dateTimeFmt.format(d);
}

/** "3s ago", "5m ago", "2h ago", "4d ago". */
export function formatAgo(iso: string | Date, now: number): string {
  const t = (typeof iso === "string" ? new Date(iso) : iso).getTime();
  if (Number.isNaN(t)) return "–";
  const s = Math.max(0, Math.round((now - t) / 1000));
  if (s < 60) return `${s}s ago`;
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  return `${Math.floor(s / 86400)}d ago`;
}

/** First 8 hex digits of a trace or span ID, for compact display. */
export function shortId(id: string): string {
  return id.slice(0, 8);
}

/** Severity bucket for colour and filtering, from OTel severity number (1-24). */
export type SeverityLevel = "trace" | "debug" | "info" | "warn" | "error" | "fatal";

export function severityLevel(number: number, text = ""): SeverityLevel {
  if (number >= 21) return "fatal";
  if (number >= 17) return "error";
  if (number >= 13) return "warn";
  if (number >= 9) return "info";
  if (number >= 5) return "debug";
  if (number >= 1) return "trace";
  const t = text.toLowerCase();
  if (t.startsWith("fatal") || t.startsWith("crit")) return "fatal";
  if (t.startsWith("err")) return "error";
  if (t.startsWith("warn")) return "warn";
  if (t.startsWith("debug")) return "debug";
  if (t.startsWith("trace")) return "trace";
  return "info";
}

/** The OTel severity number at the bottom of each level, for severity_gte. */
export const severityFloor: Record<SeverityLevel, number> = { trace: 1, debug: 5, info: 9, warn: 13, error: 17, fatal: 21 };
