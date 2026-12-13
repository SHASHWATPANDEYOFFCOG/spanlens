/**
 * Waterfall layout maths, kept pure so it can be unit-tested and stays cheap
 * for 5,000-span traces. The API returns spans depth-first (parents before
 * children), so a collapsed span hides the contiguous run of deeper spans
 * that follows it.
 */
import type { Span } from "./api-types";

export interface Row {
  span: Span;
  index: number; // index into trace.spans
  hasChildren: boolean;
  parentIndex: number; // -1 for top-level rows
}

/** Annotates depth-first spans with child and parent information. */
export function buildRows(spans: Span[]): Row[] {
  const rows: Row[] = spans.map((span, index) => ({ span, index, hasChildren: false, parentIndex: -1 }));
  const stack: number[] = [];
  for (let i = 0; i < spans.length; i++) {
    const d = spans[i].depth;
    while (stack.length > 0 && spans[stack[stack.length - 1]].depth >= d) stack.pop();
    if (stack.length > 0) {
      rows[i].parentIndex = stack[stack.length - 1];
      rows[stack[stack.length - 1]].hasChildren = true;
    }
    stack.push(i);
  }
  return rows;
}

/** Rows left visible when the spans in `collapsed` hide their descendants. */
export function visibleRows(rows: Row[], collapsed: ReadonlySet<string>): Row[] {
  const out: Row[] = [];
  let hideDeeperThan = Infinity;
  for (const r of rows) {
    if (r.span.depth > hideDeeperThan) continue;
    hideDeeperThan = Infinity;
    out.push(r);
    if (r.hasChildren && collapsed.has(r.span.span_id)) hideDeeperThan = r.span.depth;
  }
  return out;
}

/** A bar's left offset and width as percentages of the trace duration (min width keeps tiny spans visible). */
export function barGeometry(offsetMs: number, durationMs: number, traceMs: number, minWidthPct = 0.2): { left: number; width: number } {
  if (traceMs <= 0) return { left: 0, width: 100 };
  const left = clamp((offsetMs / traceMs) * 100, 0, 100 - minWidthPct);
  const width = clamp((durationMs / traceMs) * 100, minWidthPct, 100 - left);
  return { left, width };
}

/** Evenly spaced "nice" axis ticks (1, 2, 5 × 10^n) across a duration. */
export function niceTicks(totalMs: number, target = 5): number[] {
  if (totalMs <= 0) return [0];
  const raw = totalMs / target;
  const mag = 10 ** Math.floor(Math.log10(raw));
  const step = [1, 2, 5, 10].map((m) => m * mag).find((s) => s >= raw) ?? 10 * mag;
  const ticks: number[] = [];
  for (let t = 0; t <= totalMs + step * 1e-9; t += step) ticks.push(Number(t.toPrecision(12)));
  return ticks;
}

function clamp(v: number, lo: number, hi: number): number {
  return Math.min(hi, Math.max(lo, v));
}
