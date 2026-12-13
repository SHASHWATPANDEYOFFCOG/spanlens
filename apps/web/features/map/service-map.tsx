"use client";

import ELK from "elkjs/lib/elk.bundled.js";
import type { ElkNode } from "elkjs/lib/elk-api";
import { List, Network } from "lucide-react";
import Link from "next/link";
import { useSearchParams } from "next/navigation";
import { useEffect, useMemo, useState } from "react";
import { ServiceBadge } from "@/components/badges";
import { Segmented } from "@/components/form";
import { PageContainer, PageHeader, Section } from "@/components/layout";
import { EmptyState, ErrorState, LoadingState } from "@/components/states";
import { useTimeRange } from "@/components/time-range";
import { useServiceMap } from "@/features/services/api";
import type { MapEdge, MapNode } from "@/lib/api-types";
import { formatCount, formatDuration, formatPercent } from "@/lib/format";
import { rangeQuery } from "@/lib/time-range";
import { serviceColorVar } from "@/lib/tokens";
import { useNarrow } from "@/lib/use-media";
import { cn } from "@/lib/utils";

const NODE_W = 168;
const NODE_H = 52;

interface Layout {
  width: number;
  height: number;
  nodes: { id: string; x: number; y: number }[];
  edges: { id: string; from: string; to: string; points: { x: number; y: number }[] }[];
}

const elk = new ELK();

/** Layered layout with callers first: left to right, or top to bottom on narrow screens. Stable for the same graph. */
async function layout(nodes: MapNode[], edges: MapEdge[], vertical: boolean): Promise<Layout> {
  const graph: ElkNode = {
    id: "root",
    layoutOptions: {
      "elk.algorithm": "layered",
      "elk.direction": vertical ? "DOWN" : "RIGHT",
      "elk.spacing.nodeNode": "28",
      "elk.layered.spacing.nodeNodeBetweenLayers": vertical ? "48" : "72",
      "elk.edgeRouting": "SPLINES",
      "elk.layered.considerModelOrder.strategy": "NODES_AND_EDGES",
    },
    children: [...nodes].sort((a, b) => a.service_name.localeCompare(b.service_name)).map((n) => ({ id: n.service_name, width: NODE_W, height: NODE_H })),
    edges: edges.filter((e) => e.parent_service !== e.child_service).map((e) => ({ id: `${e.parent_service}->${e.child_service}`, sources: [e.parent_service], targets: [e.child_service] })),
  };
  const g = await elk.layout(graph);
  return {
    width: g.width ?? 0,
    height: g.height ?? 0,
    nodes: (g.children ?? []).map((c) => ({ id: c.id, x: c.x ?? 0, y: c.y ?? 0 })),
    edges: (g.edges ?? []).map((e) => {
      const sec = e.sections?.[0];
      const pts = sec ? [sec.startPoint, ...(sec.bendPoints ?? []), sec.endPoint] : [];
      return { id: e.id, from: e.sources[0], to: e.targets[0], points: pts };
    }),
  };
}

function edgeColor(rate: number): string {
  if (rate >= 0.05) return "var(--destructive)";
  if (rate >= 0.01) return "var(--warning)";
  return "var(--muted-foreground)";
}

function pathFor(points: { x: number; y: number }[]): string {
  if (points.length === 0) return "";
  let d = `M${points[0].x},${points[0].y}`;
  if (points.length === 2) return `${d}L${points[1].x},${points[1].y}`;
  // Spline routing returns control points in groups of three after the start.
  for (let i = 1; i + 2 < points.length; i += 3) d += `C${points[i].x},${points[i].y} ${points[i + 1].x},${points[i + 1].y} ${points[i + 2].x},${points[i + 2].y}`;
  const rest = (points.length - 1) % 3;
  if (rest) for (let i = points.length - rest; i < points.length; i++) d += `L${points[i].x},${points[i].y}`;
  return d;
}

export function ServiceMapView() {
  const { range } = useTimeRange();
  const params = useSearchParams();
  const carry = rangeQuery(params);
  const map = useServiceMap(range);
  const [view, setView] = useState<"graph" | "list">("graph");
  const [focus, setFocus] = useState<string | null>(null);
  const [lay, setLay] = useState<{ key: string; layout: Layout } | null>(null);
  const [layoutError, setLayoutError] = useState<unknown>(null);
  const vertical = useNarrow();

  const nodes = useMemo(() => map.data?.nodes ?? [], [map.data]);
  const edges = useMemo(() => map.data?.edges ?? [], [map.data]);
  const key = useMemo(() => JSON.stringify([vertical, nodes.map((n) => n.service_name), edges.map((e) => [e.parent_service, e.child_service])]), [vertical, nodes, edges]);

  useEffect(() => {
    if (nodes.length === 0) return;
    let live = true;
    layout(nodes, edges, vertical).then(
      (l) => live && setLay({ key, layout: l }),
      (err: unknown) => live && setLayoutError(err),
    );
    return () => {
      live = false;
    };
  }, [key, nodes, edges, vertical]);

  const byNode = useMemo(() => new Map(nodes.map((n) => [n.service_name, n])), [nodes]);
  const byEdge = useMemo(() => new Map(edges.map((e) => [`${e.parent_service}->${e.child_service}`, e])), [edges]);
  const maxCalls = Math.max(1, ...edges.map((e) => e.calls));
  const related = (id: string) => !focus || id === focus || edges.some((e) => (e.parent_service === focus && e.child_service === id) || (e.child_service === focus && e.parent_service === id));

  const current = lay?.key === key ? lay.layout : null;

  return (
    <PageContainer>
      <PageHeader
        title="Service map"
        description="Who calls whom, from every cross-service parent-child span pair before sampling. Edge width shows calls; colour shows error rate."
        actions={
          <Segmented
            label="View"
            value={view}
            onChange={setView}
            options={[
              { value: "graph", label: "Graph" },
              { value: "list", label: "List" },
            ]}
          />
        }
      />
      <Section
        title={nodes.length ? `${nodes.length} services · ${edges.length} dependencies` : undefined}
        actions={
          focus && (
            <button type="button" className="text-xs text-primary hover:underline" onClick={() => setFocus(null)}>
              Clear focus on {focus}
            </button>
          )
        }
      >
        {map.isPending ? (
          <LoadingState label="Loading service map" minHeight={420} />
        ) : map.isError ? (
          <ErrorState error={map.error} onRetry={() => map.refetch()} />
        ) : nodes.length === 0 ? (
          <EmptyState icon={Network} title="No services in this time range" minHeight={420}>
            The map is built from spans whose parent belongs to a different service. Send traces from two or more instrumented services. <Link className="text-primary underline" href="/onboarding">Setup steps</Link>.
          </EmptyState>
        ) : view === "list" ? (
          <EdgeList nodes={nodes} edges={edges} carry={carry} />
        ) : layoutError ? (
          <ErrorState error={layoutError} />
        ) : !current ? (
          <LoadingState label="Laying out" minHeight={420} />
        ) : (
          <div className="overflow-auto p-4">
            <svg
              width={current.width}
              height={current.height}
              viewBox={`0 0 ${current.width} ${current.height}`}
              role="img"
              aria-label={`Service map with ${nodes.length} services and ${edges.length} dependencies. The list view shows the same data as a table.`}
              className="mx-auto block"
            >
              <defs>
                <marker id="arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="9" markerHeight="9" markerUnits="userSpaceOnUse" orient="auto-start-reverse">
                  <path d="M0,0 L10,5 L0,10 z" fill="context-stroke" />
                </marker>
              </defs>
              {current.edges.map((e) => {
                const m = byEdge.get(e.id);
                const on = !focus || e.from === focus || e.to === focus;
                return (
                  <path
                    key={e.id}
                    d={pathFor(e.points)}
                    fill="none"
                    stroke={edgeColor(m?.error_rate ?? 0)}
                    strokeWidth={1 + 4 * Math.sqrt((m?.calls ?? 0) / maxCalls)}
                    strokeOpacity={on ? 0.9 : 0.15}
                    markerEnd="url(#arrow)"
                    className="transition-[stroke-opacity] duration-160"
                  >
                    <title>{`${e.from} → ${e.to}: ${formatCount(m?.calls ?? 0)} calls, ${formatPercent(m?.error_rate ?? 0)} errors, p95 ${formatDuration(m?.p95_ms ?? 0)}`}</title>
                  </path>
                );
              })}
              {current.nodes.map((n) => {
                const d = byNode.get(n.id);
                const on = related(n.id);
                return (
                  <g
                    key={n.id}
                    transform={`translate(${n.x},${n.y})`}
                    opacity={on ? 1 : 0.3}
                    className="cursor-pointer transition-opacity duration-160"
                    onClick={() => setFocus(focus === n.id ? null : n.id)}
                  >
                    <title>{`${n.id}: ${formatCount(d?.calls ?? 0)} calls, ${formatPercent(d?.error_rate ?? 0)} errors, p95 ${formatDuration(d?.p95_ms ?? 0)}`}</title>
                    <rect width={NODE_W} height={NODE_H} rx={6} fill="var(--card)" stroke={focus === n.id ? "var(--ring)" : "var(--border)"} strokeWidth={focus === n.id ? 2 : 1} />
                    <rect width={4} height={NODE_H} rx={2} fill={serviceColorVar(n.id)} />
                    <text x={14} y={21} fontSize="13" fontWeight={500} fill="var(--foreground)">
                      {n.id.length > 20 ? `${n.id.slice(0, 19)}…` : n.id}
                    </text>
                    <text x={14} y={39} fontSize="11" fill={(d?.error_rate ?? 0) >= 0.01 ? "var(--destructive)" : "var(--muted-foreground)"} style={{ fontVariantNumeric: "tabular-nums" }}>
                      {`${formatPercent(d?.error_rate ?? 0)} err · p95 ${formatDuration(d?.p95_ms ?? 0)}`}
                    </text>
                  </g>
                );
              })}
            </svg>
            <p className="mt-2 text-center text-xs text-muted-foreground">
              Click a service to highlight its neighbours. {focus && <Link className="text-primary underline" href={`/services/${encodeURIComponent(focus)}${carry}`}>Open {focus}</Link>}
            </p>
          </div>
        )}
      </Section>
    </PageContainer>
  );
}

/** The accessible alternative: every dependency as a table row. */
function EdgeList({ nodes, edges, carry }: { nodes: MapNode[]; edges: MapEdge[]; carry: string }) {
  const sorted = [...edges].sort((a, b) => b.error_rate - a.error_rate || b.calls - a.calls);
  const lonely = nodes.filter((n) => !edges.some((e) => e.parent_service === n.service_name || e.child_service === n.service_name));
  return (
    <div className="overflow-x-auto">
      <table className="w-full text-sm">
        <caption className="sr-only">Service dependencies</caption>
        <thead className="bg-surface">
          <tr className="border-b text-xs text-muted-foreground">
            <th scope="col" className="h-8 px-3 text-left font-medium">
              Caller
            </th>
            <th scope="col" className="px-3 text-left font-medium">
              Callee
            </th>
            <th scope="col" className="px-3 text-right font-medium">
              Calls
            </th>
            <th scope="col" className="px-3 text-right font-medium">
              Errors
            </th>
            <th scope="col" className="px-3 text-right font-medium">
              p95
            </th>
          </tr>
        </thead>
        <tbody>
          {sorted.map((e) => (
            <tr key={`${e.parent_service}->${e.child_service}`} className="h-9 border-b last:border-0">
              <td className="px-3">
                <Link className="hover:underline" href={`/services/${encodeURIComponent(e.parent_service)}${carry}`}>
                  <ServiceBadge service={e.parent_service} />
                </Link>
              </td>
              <td className="px-3">
                <Link className="hover:underline" href={`/services/${encodeURIComponent(e.child_service)}${carry}`}>
                  <ServiceBadge service={e.child_service} />
                </Link>
              </td>
              <td className="tabular px-3 text-right font-mono text-xs">{formatCount(e.calls)}</td>
              <td className={cn("tabular px-3 text-right font-mono text-xs", e.error_rate >= 0.01 && "text-destructive")}>{formatPercent(e.error_rate)}</td>
              <td className="tabular px-3 text-right font-mono text-xs">{formatDuration(e.p95_ms)}</td>
            </tr>
          ))}
        </tbody>
      </table>
      {lonely.length > 0 && (
        <p className="flex flex-wrap items-center gap-x-3 gap-y-1 border-t px-3 py-2 text-xs text-muted-foreground">
          <List aria-hidden className="size-3.5" /> No cross-service calls seen for:
          {lonely.map((n) => (
            <ServiceBadge key={n.service_name} service={n.service_name} />
          ))}
        </p>
      )}
    </div>
  );
}
