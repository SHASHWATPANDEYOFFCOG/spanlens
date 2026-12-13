"use client";

import { Table2 } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { sevFill } from "@/components/badges";
import { Button } from "@/components/ui/button";
import type { HistogramBucket } from "@/lib/api-types";
import { formatCount, formatDateTime, formatTime, severityLevel, type SeverityLevel } from "@/lib/format";

const LEVELS: SeverityLevel[] = ["fatal", "error", "warn", "info", "debug", "trace"];
const H = 120;
const PAD = { l: 40, b: 18, t: 4 };

/** Stacked severity bars over time. Click a bar to zoom into its bucket. Has a summary and a data-table alternative. */
export function SeverityHistogram({ buckets, stepSeconds, onZoom }: { buckets: HistogramBucket[]; stepSeconds: number; onZoom: (start: number, end: number) => void }) {
  const wrap = useRef<HTMLDivElement>(null);
  const [W, setW] = useState(800);
  const [table, setTable] = useState(false);
  useEffect(() => {
    const el = wrap.current;
    if (!el) return;
    const ro = new ResizeObserver(() => setW(Math.max(240, el.clientWidth)));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const rows = useMemo(
    () =>
      buckets.map((b) => {
        const by: Record<SeverityLevel, number> = { fatal: 0, error: 0, warn: 0, info: 0, debug: 0, trace: 0 };
        for (const [text, n] of Object.entries(b.counts)) by[severityLevel(0, text)] += n;
        return { t: new Date(b.time).getTime(), by, total: Object.values(by).reduce((a, x) => a + x, 0) };
      }),
    [buckets],
  );
  const max = Math.max(1, ...rows.map((r) => r.total));
  const total = rows.reduce((a, r) => a + r.total, 0);
  const errs = rows.reduce((a, r) => a + r.by.error + r.by.fatal, 0);
  const peak = rows.reduce((p, r) => (r.total > p.total ? r : p), rows[0] ?? { t: 0, total: 0 });
  const bw = rows.length ? (W - PAD.l) / rows.length : 0;
  const y = (n: number) => ((H - PAD.b - PAD.t) * n) / max;
  const summary = `${formatCount(total)} log records, ${formatCount(errs)} at error or above${rows.length ? `; busiest ${formatTime(new Date(peak.t)).slice(0, 5)} with ${formatCount(peak.total)}` : ""}.`;

  return (
    <figure className="flex flex-col gap-1">
      <div className="flex items-center justify-between">
        <figcaption className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
          {LEVELS.map((l) => (
            <span key={l} className="inline-flex items-center gap-1">
              <span aria-hidden className="size-2 rounded-xs" style={{ background: sevFill[l] }} />
              {l}
            </span>
          ))}
        </figcaption>
        <Button variant="ghost" size="xs" aria-expanded={table} onClick={() => setTable((v) => !v)}>
          <Table2 aria-hidden />
          {table ? "Hide data" : "Data table"}
        </Button>
      </div>
      <div ref={wrap}>
        <svg width={W} height={H} role="img" aria-label={`Log volume by severity over time. ${summary}`} className="block">
          {[0, 0.5, 1].map((f) => (
            <g key={f}>
              <line x1={PAD.l} x2={W} y1={H - PAD.b - y(max * f)} y2={H - PAD.b - y(max * f)} stroke="var(--border)" />
              <text x={PAD.l - 6} y={H - PAD.b - y(max * f)} dy="0.32em" textAnchor="end" fontSize="10" fill="var(--muted-foreground)">
                {formatCount(Math.round(max * f))}
              </text>
            </g>
          ))}
          {rows.map((r, i) => {
            let acc = 0;
            return (
              <g key={r.t} className="cursor-zoom-in" onClick={() => onZoom(r.t, r.t + stepSeconds * 1000)}>
                <title>{`${formatDateTime(new Date(r.t))}: ${formatCount(r.total)} records`}</title>
                <rect x={PAD.l + i * bw} y={PAD.t} width={bw} height={H - PAD.b - PAD.t} fill="transparent" />
                {[...LEVELS].reverse().map((l) => {
                  const h = y(r.by[l]);
                  acc += h;
                  return h > 0 ? <rect key={l} x={PAD.l + i * bw + 0.5} y={H - PAD.b - acc} width={Math.max(1, bw - 1)} height={h} fill={sevFill[l]} /> : null;
                })}
              </g>
            );
          })}
          {rows.length > 0 &&
            [0, Math.floor(rows.length / 2), rows.length - 1].map((i) => (
              <text key={i} x={PAD.l + i * bw + bw / 2} y={H - 4} textAnchor={i === 0 ? "start" : i === rows.length - 1 ? "end" : "middle"} fontSize="10" fill="var(--muted-foreground)">
                {formatTime(new Date(rows[i].t)).slice(0, 5)}
              </text>
            ))}
        </svg>
      </div>
      <p className="text-xs text-muted-foreground">{summary} Click a bar to zoom in.</p>
      {table && (
        <div className="max-h-60 overflow-auto rounded-md border">
          <table className="w-full text-xs">
            <caption className="sr-only">Log counts per time bucket and severity</caption>
            <thead className="sticky top-0 bg-surface">
              <tr>
                <th scope="col" className="px-2 py-1 text-left font-medium">
                  Time
                </th>
                {LEVELS.map((l) => (
                  <th key={l} scope="col" className="px-2 py-1 text-right font-medium">
                    {l}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.t} className="border-t">
                  <td className="px-2 py-1 whitespace-nowrap">{formatDateTime(new Date(r.t))}</td>
                  {LEVELS.map((l) => (
                    <td key={l} className="px-2 py-1 text-right font-mono">
                      {r.by[l]}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </figure>
  );
}
