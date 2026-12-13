"use client";

import { useRouter } from "next/navigation";
import { useLayoutEffect, useRef, useState } from "react";
import type { TraceSummary } from "@/lib/api-types";
import { formatDuration, formatTime } from "@/lib/format";
import { serviceColorVar } from "@/lib/tokens";

const H = 176;
const PAD = { l: 52, r: 8, t: 8, b: 22 };

/**
 * Duration-vs-time scatter of search results. Click a point to open the
 * trace; drag across the plot to narrow the time range and duration filter.
 * The results table below is the accessible alternative.
 */
export function ScatterPlot({
  traces,
  start,
  end,
  onBrush,
}: {
  traces: TraceSummary[];
  start: Date;
  end: Date;
  onBrush: (b: { start: number; end: number; minMs: number; maxMs: number }) => void;
}) {
  const router = useRouter();
  const svg = useRef<SVGSVGElement>(null);
  const wrap = useRef<HTMLDivElement>(null);
  // The viewBox tracks the real width so text and points are never stretched.
  // The SVG is width 100% so it can never widen its container (a fixed
  // 800px first render once pushed narrow pages into horizontal overflow);
  // the first measurement happens before paint.
  const [W, setW] = useState(800);
  useLayoutEffect(() => {
    const el = wrap.current;
    if (!el) return;
    const measure = () => setW(Math.max(240, el.clientWidth));
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  const [drag, setDrag] = useState<{ x0: number; y0: number; x1: number; y1: number } | null>(null);
  const [hover, setHover] = useState<TraceSummary | null>(null);

  const t0 = start.getTime();
  const t1 = end.getTime();
  const maxDur = Math.max(1, ...traces.map((t) => t.duration_ms)) * 1.1;
  const x = (t: number) => PAD.l + ((t - t0) / (t1 - t0)) * (W - PAD.l - PAD.r);
  const y = (d: number) => H - PAD.b - (d / maxDur) * (H - PAD.t - PAD.b);
  const invX = (px: number) => t0 + ((px - PAD.l) / (W - PAD.l - PAD.r)) * (t1 - t0);
  const invY = (py: number) => ((H - PAD.b - py) / (H - PAD.t - PAD.b)) * maxDur;

  function toView(e: React.PointerEvent): { x: number; y: number } {
    const r = svg.current!.getBoundingClientRect();
    return { x: ((e.clientX - r.left) / r.width) * W, y: ((e.clientY - r.top) / r.height) * H };
  }

  const yTicks = [0, 0.25, 0.5, 0.75, 1].map((f) => f * maxDur);
  const xTicks = [0, 0.25, 0.5, 0.75, 1].map((f) => t0 + f * (t1 - t0));
  const errors = traces.filter((t) => t.error).length;

  return (
    <div ref={wrap} className="relative min-w-0">
      <svg
        ref={svg}
        viewBox={`0 0 ${W} ${H}`}
        width="100%"
        height={H}
        className="block touch-none select-none"
        role="img"
        aria-label={`Scatter plot of ${traces.length} traces by start time and duration; ${errors} with errors. The table below lists the same traces.`}
        onPointerDown={(e) => {
          if ((e.target as Element).tagName === "circle") return;
          const p = toView(e);
          (e.currentTarget as Element).setPointerCapture(e.pointerId);
          setDrag({ x0: p.x, y0: p.y, x1: p.x, y1: p.y });
        }}
        onPointerMove={(e) => drag && setDrag({ ...drag, ...{ x1: toView(e).x, y1: toView(e).y } })}
        onPointerUp={() => {
          if (drag && Math.abs(drag.x1 - drag.x0) > 8) {
            const [a, b] = [Math.min(drag.x0, drag.x1), Math.max(drag.x0, drag.x1)];
            const [lo, hi] = [Math.max(drag.y0, drag.y1), Math.min(drag.y0, drag.y1)];
            onBrush({ start: Math.round(invX(a)), end: Math.round(invX(b)), minMs: Math.max(0, Math.floor(invY(lo))), maxMs: Math.ceil(invY(hi)) });
          }
          setDrag(null);
        }}
      >
        {yTicks.map((d) => (
          <g key={d}>
            <line x1={PAD.l} x2={W - PAD.r} y1={y(d)} y2={y(d)} stroke="var(--border)" vectorEffect="non-scaling-stroke" />
            <text x={PAD.l - 6} y={y(d)} dy="0.32em" textAnchor="end" fontSize="10" fill="var(--muted-foreground)" style={{ fontVariantNumeric: "tabular-nums" }}>
              {formatDuration(d)}
            </text>
          </g>
        ))}
        {xTicks.map((t) => (
          <text key={t} x={x(t)} y={H - 6} textAnchor={t === t0 ? "start" : t === t1 ? "end" : "middle"} fontSize="10" fill="var(--muted-foreground)">
            {formatTime(new Date(t)).slice(0, 8)}
          </text>
        ))}
        {traces.map((t) => (
          <circle
            key={t.trace_id}
            cx={x(new Date(t.start).getTime())}
            cy={y(t.duration_ms)}
            r={t.error ? 4.5 : 3.5}
            fill={t.error ? "var(--destructive)" : serviceColorVar(t.root_service || "unknown")}
            fillOpacity={0.85}
            stroke={hover?.trace_id === t.trace_id ? "var(--foreground)" : "none"}
            className="cursor-pointer"
            onPointerEnter={() => setHover(t)}
            onPointerLeave={() => setHover(null)}
            onClick={() => router.push(`/traces/${t.trace_id}`)}
          />
        ))}
        {drag && (
          <rect
            x={Math.min(drag.x0, drag.x1)}
            y={Math.min(drag.y0, drag.y1)}
            width={Math.abs(drag.x1 - drag.x0)}
            height={Math.abs(drag.y1 - drag.y0)}
            fill="var(--primary)"
            fillOpacity={0.12}
            stroke="var(--primary)"
            vectorEffect="non-scaling-stroke"
          />
        )}
      </svg>
      {hover && (
        <div className="pointer-events-none absolute top-1 right-2 rounded-md border bg-popover px-2 py-1 text-xs shadow-md">
          <span className="font-medium">{hover.root_operation || "(missing root)"}</span> · <span className="tabular font-mono">{formatDuration(hover.duration_ms)}</span>
          {hover.error && <span className="text-destructive"> · error</span>}
        </div>
      )}
      <p className="mt-1 text-xs text-muted-foreground">Click a point to open the trace. Drag across the plot to filter by time and duration.</p>
    </div>
  );
}
