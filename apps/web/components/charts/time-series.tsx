"use client";

import { Table2 } from "lucide-react";
import { useEffect, useId, useRef, useState, useSyncExternalStore } from "react";
import uPlot from "uplot";
import "uplot/dist/uPlot.min.css";
import { Button } from "@/components/ui/button";
import { formatDateTime } from "@/lib/format";

export interface Series {
  label: string;
  /** A CSS colour or `var(--token)`; resolved against the active theme. */
  color: string;
  values: (number | null)[];
  dash?: boolean;
}

// Canvas cannot read CSS variables, so colours are resolved here and charts
// redraw when the theme class on <html> changes.
function subscribeTheme(onChange: () => void) {
  const o = new MutationObserver(onChange);
  o.observe(document.documentElement, { attributes: true, attributeFilter: ["class"] });
  return () => o.disconnect();
}
const themeKey = () => document.documentElement.className;
export function useThemeKey(): string {
  return useSyncExternalStore(subscribeTheme, themeKey, () => "dark");
}

export function resolveColor(c: string): string {
  const m = /^var\((--[\w-]+)\)$/.exec(c);
  if (!m || typeof window === "undefined") return c;
  return getComputedStyle(document.documentElement).getPropertyValue(m[1]).trim() || "#888";
}

/**
 * A uPlot line chart with a crosshair synchronised across charts sharing
 * `syncKey`, an accessible summary line, and a data-table toggle.
 */
export function TimeSeriesChart({
  title,
  times,
  series,
  format,
  height = 160,
  syncKey,
  summary,
}: {
  title: string;
  /** Unix seconds. */
  times: number[];
  series: Series[];
  format: (v: number) => string;
  height?: number;
  syncKey?: string;
  /** One sentence describing the data for screen readers (and shown under the chart). */
  summary: string;
}) {
  const host = useRef<HTMLDivElement>(null);
  const theme = useThemeKey();
  const [showTable, setShowTable] = useState(false);
  const tableId = useId();

  useEffect(() => {
    const el = host.current;
    if (!el) return;
    const axisStroke = resolveColor("var(--muted-foreground)");
    const grid = resolveColor("var(--border)");
    const font = `11px ${getComputedStyle(document.body).fontFamily}`;
    const opts: uPlot.Options = {
      width: Math.max(200, el.clientWidth),
      height,
      legend: { show: true, live: true },
      cursor: { sync: syncKey ? { key: syncKey } : undefined, points: { size: 6 } },
      scales: { x: { time: true }, y: { range: (_u, min, max) => [Math.min(0, min), max > 0 ? max * 1.1 : 1] } },
      axes: [
        { stroke: axisStroke, grid: { stroke: grid, width: 1 }, ticks: { stroke: grid }, font, size: 28 },
        { stroke: axisStroke, grid: { stroke: grid, width: 1 }, ticks: { show: false }, font, size: 56, values: (_u, vals) => vals.map((v) => format(v)) },
      ],
      series: [
        { value: (_u, v) => (v == null ? "–" : formatDateTime(new Date(v * 1000))) },
        ...series.map((s) => ({
          label: s.label,
          stroke: resolveColor(s.color),
          width: 1.5,
          dash: s.dash ? [4, 3] : undefined,
          spanGaps: false,
          points: { show: false },
          value: (_u: uPlot, v: number | null) => (v == null ? "–" : format(v)),
        })),
      ],
    };
    const data = [times, ...series.map((s) => s.values)] as uPlot.AlignedData;
    const chart = new uPlot(opts, data, el);
    const ro = new ResizeObserver(() => chart.setSize({ width: Math.max(200, el.clientWidth), height }));
    ro.observe(el);
    return () => {
      ro.disconnect();
      chart.destroy();
    };
  }, [times, series, format, height, syncKey, theme]);

  return (
    <figure className="flex min-w-0 flex-col gap-1">
      <div className="flex items-center justify-between gap-2">
        <figcaption className="text-sm font-medium">{title}</figcaption>
        <Button variant="ghost" size="xs" aria-expanded={showTable} aria-controls={tableId} onClick={() => setShowTable((v) => !v)}>
          <Table2 aria-hidden />
          {showTable ? "Hide data" : "Data table"}
        </Button>
      </div>
      <div ref={host} role="img" aria-label={`${title}. ${summary}`} className="spanlens-uplot min-w-0" />
      <p className="text-xs text-muted-foreground">{summary}</p>
      {showTable && (
        <div id={tableId} className="max-h-60 overflow-auto rounded-md border">
          <table className="w-full text-xs">
            <caption className="sr-only">{title} data</caption>
            <thead className="sticky top-0 bg-surface">
              <tr>
                <th scope="col" className="px-2 py-1 text-left font-medium">
                  Time
                </th>
                {series.map((s) => (
                  <th key={s.label} scope="col" className="px-2 py-1 text-right font-medium">
                    {s.label}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {times.map((t, i) => (
                <tr key={t} className="border-t">
                  <td className="px-2 py-1 whitespace-nowrap">{formatDateTime(new Date(t * 1000))}</td>
                  {series.map((s) => (
                    <td key={s.label} className="px-2 py-1 text-right font-mono">
                      {s.values[i] == null ? "–" : format(s.values[i] as number)}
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

/** A tiny line for table cells. Decorative: the row already shows the numbers. */
export function Sparkline({ values, color, width = 96, height = 24 }: { values: (number | null)[]; color: string; width?: number; height?: number }) {
  const nums = values.filter((v): v is number => v != null);
  if (nums.length < 2) return <span aria-hidden className="inline-block" style={{ width, height }} />;
  const max = Math.max(...nums, 1e-9);
  const step = width / (values.length - 1);
  let d = "";
  values.forEach((v, i) => {
    if (v == null) return;
    const x = i * step;
    const y = height - 2 - (v / max) * (height - 4);
    d += `${d === "" || values[i - 1] == null ? "M" : "L"}${x.toFixed(1)},${y.toFixed(1)}`;
  });
  return (
    <svg aria-hidden width={width} height={height} viewBox={`0 0 ${width} ${height}`} className="inline-block align-middle">
      <path d={d} fill="none" stroke={color} strokeWidth={1.5} />
    </svg>
  );
}
