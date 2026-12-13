"use client";

import { useVirtualizer } from "@tanstack/react-virtual";
import { ChevronDown, ChevronRight, CircleAlert, Unlink } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { resolveColor, useThemeKey } from "@/components/charts/time-series";
import type { Span, Trace } from "@/lib/api-types";
import { formatDuration } from "@/lib/format";
import { serviceColorVar } from "@/lib/tokens";
import { useNarrow } from "@/lib/use-media";
import { cn } from "@/lib/utils";
import { barGeometry, buildRows, niceTicks, visibleRows, type Row } from "@/lib/waterfall";

const INDENT = 12;
const MAX_INDENT_DEPTH = 24;

/**
 * Virtualized, keyboard-navigable span tree on a shared time axis.
 * Keys: Up/Down move, Home/End jump, Right expands or enters the first
 * child, Left collapses or moves to the parent, Enter opens the span.
 */
export function Waterfall({
  trace,
  selectedId,
  onOpen,
  highlightCritical,
}: {
  trace: Trace;
  selectedId: string | null;
  onOpen: (span: Span) => void;
  highlightCritical: boolean;
}) {
  const narrow = useNarrow();
  const rowH = narrow ? 44 : 28;
  const rows = useMemo(() => buildRows(trace.spans), [trace.spans]);
  const [collapsed, setCollapsed] = useState<Set<string>>(() => new Set());
  const visible = useMemo(() => visibleRows(rows, collapsed), [rows, collapsed]);
  const [active, setActive] = useState(0);
  const scroller = useRef<HTMLDivElement>(null);
  const total = Math.max(trace.duration_ms, 1e-6);
  const ticks = useMemo(() => niceTicks(total), [total]);

  const virtual = useVirtualizer({ count: visible.length, getScrollElement: () => scroller.current, estimateSize: () => rowH, overscan: 12 });
  useEffect(() => virtual.measure(), [rowH, virtual]);

  const activeIdx = Math.min(active, Math.max(0, visible.length - 1));
  const move = useCallback(
    (i: number) => {
      const next = Math.max(0, Math.min(visible.length - 1, i));
      setActive(next);
      virtual.scrollToIndex(next, { align: "auto" });
    },
    [visible.length, virtual],
  );

  function toggle(id: string) {
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }

  function onKeyDown(e: React.KeyboardEvent) {
    const row = visible[activeIdx];
    if (!row) return;
    const id = row.span.span_id;
    switch (e.key) {
      case "ArrowDown":
        move(activeIdx + 1);
        break;
      case "ArrowUp":
        move(activeIdx - 1);
        break;
      case "Home":
        move(0);
        break;
      case "End":
        move(visible.length - 1);
        break;
      case "PageDown":
        move(activeIdx + 10);
        break;
      case "PageUp":
        move(activeIdx - 10);
        break;
      case "ArrowRight":
        if (row.hasChildren && collapsed.has(id)) toggle(id);
        else if (row.hasChildren) move(activeIdx + 1);
        break;
      case "ArrowLeft":
        if (row.hasChildren && !collapsed.has(id)) toggle(id);
        else if (row.parentIndex >= 0) move(visible.findIndex((r) => r.index === row.parentIndex));
        break;
      case "Enter":
      case " ":
        onOpen(row.span);
        break;
      default:
        return;
    }
    e.preventDefault();
  }

  const rowId = (r: Row) => `span-row-${r.span.span_id}`;
  const height = Math.min(visible.length * rowH, 640);

  return (
    <div className="flex min-w-0 flex-col">
      {/* Axis */}
      <div className="flex h-7 items-end border-b text-xs text-muted-foreground" aria-hidden>
        <div className="hidden w-[38%] shrink-0 px-3 pb-1 md:block">Span</div>
        <div className="relative h-full flex-1 md:mr-20">
          {ticks.map((t) => (
            <span key={t} className="tabular absolute bottom-1 -translate-x-1/2 font-mono first:translate-x-0" style={{ left: `${(t / total) * 100}%` }}>
              {formatDuration(t)}
            </span>
          ))}
        </div>
      </div>
      {visible.length > 60 && <Minimap rows={visible} total={total} scroller={scroller} highlightCritical={highlightCritical} />}
      <div
        ref={scroller}
        role="tree"
        aria-label={`Spans of trace ${trace.trace_id}. Arrow keys move, Left and Right collapse and expand, Enter opens a span.`}
        aria-activedescendant={visible[activeIdx] ? rowId(visible[activeIdx]) : undefined}
        tabIndex={0}
        onKeyDown={onKeyDown}
        className="relative overflow-auto outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
        style={{ height }}
      >
        <div style={{ height: virtual.getTotalSize(), position: "relative" }}>
          {virtual.getVirtualItems().map((vi) => {
            const r = visible[vi.index];
            const s = r.span;
            const isActive = vi.index === activeIdx;
            const isSelected = s.span_id === selectedId;
            const dim = highlightCritical && !s.on_critical_path;
            const g = barGeometry(s.offset_ms, s.duration_ms, total);
            const isError = s.status_code === "error";
            const indent = Math.min(s.depth, MAX_INDENT_DEPTH) * INDENT;
            return (
              <div
                key={s.span_id}
                id={rowId(r)}
                role="treeitem"
                aria-level={s.depth + 1}
                aria-expanded={r.hasChildren ? !collapsed.has(s.span_id) : undefined}
                aria-selected={isSelected}
                aria-label={`${s.service_name} ${s.span_name}, ${formatDuration(s.duration_ms)}${isError ? ", error" : ""}${s.on_critical_path ? ", on critical path" : ""}`}
                onClick={() => {
                  setActive(vi.index);
                  onOpen(s);
                }}
                className={cn(
                  "absolute inset-x-0 flex cursor-pointer border-b border-border/50 text-sm",
                  narrow ? "flex-col justify-center gap-1 px-3" : "items-center",
                  isSelected ? "bg-accent" : "hover:bg-accent/50",
                  isActive && "outline-2 -outline-offset-2 outline-ring",
                )}
                style={{ top: vi.start, height: rowH }}
              >
                <div className={cn("flex min-w-0 items-center gap-1", !narrow && "w-[38%] shrink-0 pr-2")} style={{ paddingLeft: narrow ? 0 : indent + 4 }}>
                  {r.hasChildren ? (
                    <button
                      type="button"
                      tabIndex={-1}
                      aria-hidden
                      onClick={(e) => {
                        e.stopPropagation();
                        toggle(s.span_id);
                      }}
                      className="inline-flex size-5 shrink-0 items-center justify-center rounded-sm text-muted-foreground hover:bg-accent"
                    >
                      {collapsed.has(s.span_id) ? <ChevronRight className="size-3.5" /> : <ChevronDown className="size-3.5" />}
                    </button>
                  ) : (
                    <span className="size-5 shrink-0" />
                  )}
                  <span aria-hidden className="h-3.5 w-0.5 shrink-0 rounded-full" style={{ background: serviceColorVar(s.service_name) }} />
                  <span className="truncate text-xs text-muted-foreground">{s.service_name}</span>
                  <span className="truncate">{s.span_name}</span>
                  {isError && <CircleAlert aria-hidden className="size-3.5 shrink-0 text-destructive" />}
                  {s.orphan && <Unlink aria-hidden className="size-3.5 shrink-0 text-warning" />}
                  {narrow && <span className="tabular ml-auto shrink-0 pl-2 font-mono text-xs">{formatDuration(s.duration_ms)}</span>}
                </div>
                <div className={cn("relative min-w-0", narrow ? "h-1.5 w-full" : "h-full flex-1")}>
                  {!narrow &&
                    ticks.map((t) => <span key={t} aria-hidden className="absolute inset-y-0 w-px bg-border/40" style={{ left: `${(t / total) * 100}%` }} />)}
                  <span
                    aria-hidden
                    className={cn("absolute rounded-xs transition-opacity duration-160", narrow ? "inset-y-0" : "top-1/2 h-3 -translate-y-1/2", isError && "ring-1 ring-destructive", s.on_critical_path && highlightCritical && "ring-1 ring-foreground")}
                    style={{ left: `${g.left}%`, width: `${g.width}%`, background: serviceColorVar(s.service_name), opacity: dim ? 0.25 : 1 }}
                  />
                </div>
                {!narrow && <span className="tabular w-20 shrink-0 pr-3 text-right font-mono text-xs">{formatDuration(s.duration_ms)}</span>}
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
}

/** Overview of every visible row; click or drag to scroll the waterfall. Drawn on canvas for 5,000+ rows. */
function Minimap({ rows, total, scroller, highlightCritical }: { rows: Row[]; total: number; scroller: React.RefObject<HTMLDivElement | null>; highlightCritical: boolean }) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const [view, setView] = useState({ top: 0, height: 1 });
  const theme = useThemeKey();

  useEffect(() => {
    const c = canvas.current;
    if (!c) return;
    const dpr = window.devicePixelRatio || 1;
    const w = c.clientWidth;
    const h = c.clientHeight;
    c.width = w * dpr;
    c.height = h * dpr;
    const ctx = c.getContext("2d");
    if (!ctx) return;
    ctx.scale(dpr, dpr);
    ctx.clearRect(0, 0, w, h);
    const colors = new Map<string, string>();
    const rowH = h / rows.length;
    rows.forEach((r, i) => {
      const s = r.span;
      let col = colors.get(s.service_name);
      if (!col) {
        col = resolveColor(serviceColorVar(s.service_name));
        colors.set(s.service_name, col);
      }
      ctx.globalAlpha = highlightCritical && !s.on_critical_path ? 0.25 : 1;
      ctx.fillStyle = s.status_code === "error" ? resolveColor("var(--destructive)") : col;
      const g = barGeometry(s.offset_ms, s.duration_ms, total, 0.3);
      ctx.fillRect((g.left / 100) * w, i * rowH, Math.max(1, (g.width / 100) * w), Math.max(1, rowH));
    });
  }, [rows, total, theme, highlightCritical]);

  useEffect(() => {
    const el = scroller.current;
    if (!el) return;
    const update = () => setView({ top: el.scrollTop / el.scrollHeight, height: el.clientHeight / el.scrollHeight });
    update();
    el.addEventListener("scroll", update, { passive: true });
    return () => el.removeEventListener("scroll", update);
  }, [scroller, rows.length]);

  function jump(e: React.PointerEvent<HTMLDivElement>) {
    const el = scroller.current;
    if (!el || (e.type === "pointermove" && e.buttons !== 1)) return;
    const r = e.currentTarget.getBoundingClientRect();
    const f = (e.clientY - r.top) / r.height;
    el.scrollTo({ top: f * el.scrollHeight - el.clientHeight / 2 });
  }

  return (
    <div className="relative h-12 cursor-ns-resize border-b md:mr-20 md:ml-[38%]" onPointerDown={jump} onPointerMove={jump} aria-hidden>
      <canvas ref={canvas} className="absolute inset-0 h-full w-full" />
      <div className="pointer-events-none absolute inset-x-0 border border-primary bg-primary/10" style={{ top: `${view.top * 100}%`, height: `${Math.max(view.height * 100, 4)}%` }} />
    </div>
  );
}
