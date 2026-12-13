"use client";

import { ArrowLeft, ArrowRight } from "lucide-react";
import Link from "next/link";
import { useParams, useSearchParams } from "next/navigation";
import { useMemo } from "react";
import { DurationText, ErrorBadge, ServiceBadge } from "@/components/badges";
import { TimeSeriesChart } from "@/components/charts/time-series";
import { columnHelper, DataTable } from "@/components/data-table";
import { Metric, PageContainer, PageHeader, Section } from "@/components/layout";
import { EmptyState, ErrorState, LoadingState } from "@/components/states";
import { useTimeRange } from "@/components/time-range";
import { Button } from "@/components/ui/button";
import { useTraceSearch } from "@/features/traces/api";
import type { Operation, TraceSummary } from "@/lib/api-types";
import { formatCount, formatDateTime, formatDuration, formatPercent, formatRate } from "@/lib/format";
import { rangeQuery } from "@/lib/time-range";
import { serviceColorVar } from "@/lib/tokens";
import { alignRED, useOperations, useRED, useServiceMap, useServices } from "./api";

const col = columnHelper<Operation>();

function ExampleTraces({ title, traces, pending, error, empty, more }: { title: string; traces: TraceSummary[]; pending: boolean; error: unknown; empty: string; more: string }) {
  return (
    <Section
      title={title}
      actions={
        <Button variant="ghost" size="xs" asChild>
          <Link href={more}>
            Search <ArrowRight aria-hidden />
          </Link>
        </Button>
      }
    >
      {pending ? (
        <LoadingState minHeight={160} />
      ) : error ? (
        <ErrorState error={error} />
      ) : traces.length === 0 ? (
        <p className="px-3 py-6 text-center text-sm text-muted-foreground">{empty}</p>
      ) : (
        <ul>
          {traces.map((t) => (
            <li key={t.trace_id} className="border-b last:border-0">
              <Link href={`/traces/${t.trace_id}`} className="flex items-center gap-3 px-3 py-2 text-sm hover:bg-accent/40">
                <span className="min-w-0 flex-1 truncate">{t.root_operation || "(root span not received)"}</span>
                {t.error && <ErrorBadge />}
                <DurationText ms={t.duration_ms} className="w-12 text-right text-xs" />
                <span className="tabular hidden font-mono text-xs text-muted-foreground sm:inline">{formatDateTime(t.start)}</span>
              </Link>
            </li>
          ))}
        </ul>
      )}
    </Section>
  );
}

export function ServiceDetail() {
  const { name } = useParams<{ name: string }>();
  const service = decodeURIComponent(name);
  const params = useSearchParams();
  const carry = rangeQuery(params);
  const { range } = useTimeRange();
  const summary = useServices(range);
  const red = useRED(range, service);
  const ops = useOperations(service, range);
  const map = useServiceMap(range);
  const s = summary.data?.find((x) => x.service_name === service);
  const p95 = s?.p95_ms ?? 0;
  const failing = useTraceSearch({ service, operation: "", min_duration_ms: "", max_duration_ms: "", status: "error", attrs: [] }, range, 5);
  const slow = useTraceSearch({ service, operation: "", min_duration_ms: p95 > 0 ? String(Math.floor(p95)) : "", max_duration_ms: "", status: "", attrs: [] }, range, 5);

  const a = useMemo(() => alignRED(red.data, range), [red.data, range]);
  const syncKey = `red-${service}`;
  const color = serviceColorVar(service);
  const rateSeries = useMemo(() => [{ label: "Requests/s", color, values: a.rate }], [a.rate, color]);
  const errSeries = useMemo(() => [{ label: "Error rate", color: "var(--destructive)", values: a.errorRate }], [a.errorRate]);
  const latSeries = useMemo(
    () => [
      { label: "p50", color, values: a.p50, dash: true },
      { label: "p95", color, values: a.p95 },
      { label: "p99", color: "var(--muted-foreground)", values: a.p99 },
    ],
    [a.p50, a.p95, a.p99, color],
  );
  const peak = (v: (number | null)[]) => Math.max(0, ...v.filter((x): x is number => x != null));

  const upstream = (map.data?.edges ?? []).filter((e) => e.child_service === service);
  const downstream = (map.data?.edges ?? []).filter((e) => e.parent_service === service);

  const columns = useMemo(
    () =>
      col.columns([
        col.accessor("span_name", {
          header: "Operation",
          sortFn: "alphanumeric",
          cell: (c) => (
            <Link className="hover:underline" href={`/traces?${new URLSearchParams({ service, operation: c.getValue() }).toString()}${carry ? `&${carry.slice(1)}` : ""}`}>
              {c.getValue()}
            </Link>
          ),
        }),
        col.accessor("rate_per_sec", { header: "Rate", meta: { numeric: true }, cell: (c) => formatRate(c.getValue()) }),
        col.accessor("error_rate", { header: "Errors", meta: { numeric: true }, cell: (c) => <span className={c.getValue() > 0.01 ? "text-destructive" : undefined}>{formatPercent(c.getValue())}</span> }),
        col.accessor("p50_ms", { header: "p50", meta: { numeric: true, hideOnMobile: true }, cell: (c) => formatDuration(c.getValue()) }),
        col.accessor("p95_ms", { header: "p95", meta: { numeric: true }, cell: (c) => formatDuration(c.getValue()) }),
        col.accessor("p99_ms", { header: "p99", meta: { numeric: true, hideOnMobile: true }, cell: (c) => formatDuration(c.getValue()) }),
        col.accessor("calls", { header: "Calls", meta: { numeric: true, hideOnMobile: true }, cell: (c) => formatCount(c.getValue()) }),
      ]),
    [service, carry],
  );

  const neighbours = (title: string, edges: typeof upstream, pick: (e: (typeof upstream)[number]) => string) => (
    <Section title={title}>
      {map.isPending ? (
        <LoadingState minHeight={80} />
      ) : edges.length === 0 ? (
        <p className="px-3 py-4 text-sm text-muted-foreground">None seen in this range.</p>
      ) : (
        <ul>
          {edges.map((e) => (
            <li key={pick(e)} className="flex items-center gap-3 border-b px-3 py-2 text-sm last:border-0">
              <Link className="min-w-0 flex-1 hover:underline" href={`/services/${encodeURIComponent(pick(e))}${carry}`}>
                <ServiceBadge service={pick(e)} />
              </Link>
              <span className="tabular font-mono text-xs">{formatCount(e.calls)} calls</span>
              <span className={`tabular font-mono text-xs ${e.error_rate > 0.01 ? "text-destructive" : "text-muted-foreground"}`}>{formatPercent(e.error_rate)}</span>
              <span className="tabular hidden font-mono text-xs sm:inline">p95 {formatDuration(e.p95_ms)}</span>
            </li>
          ))}
        </ul>
      )}
    </Section>
  );

  return (
    <PageContainer>
      <div>
        <Button variant="ghost" size="sm" asChild>
          <Link href={`/services${carry}`}>
            <ArrowLeft aria-hidden />
            Services
          </Link>
        </Button>
      </div>
      <PageHeader title={<ServiceBadge service={service} />} description={`Entry spans of ${service}, counted before sampling.`} />
      <div className="grid grid-cols-2 gap-2 md:grid-cols-4">
        <Metric label="Requests" value={s ? formatRate(s.rate_per_sec) : "–"} />
        <Metric label="Error rate" value={s ? formatPercent(s.error_rate) : "–"} tone={s && s.error_rate > 0.01 ? "error" : "default"} />
        <Metric label="p95 latency" value={s ? formatDuration(s.p95_ms) : "–"} />
        <Metric label="p99 latency" value={s ? formatDuration(s.p99_ms) : "–"} />
      </div>
      <Section title="Rate, errors, duration">
        {red.isPending ? (
          <LoadingState label="Loading metrics" minHeight={540} />
        ) : red.isError ? (
          <ErrorState error={red.error} onRetry={() => red.refetch()} />
        ) : a.points === 0 ? (
          <EmptyState title="No requests in this range" minHeight={200}>
            {service} sent no entry spans between these times. Widen the time range.
          </EmptyState>
        ) : (
          <div className="grid gap-4 p-3 xl:grid-cols-3">
            <TimeSeriesChart title="Requests per second" times={a.times} series={rateSeries} format={formatRate} syncKey={syncKey} summary={`Peak ${formatRate(peak(a.rate))}.`} />
            <TimeSeriesChart title="Error rate" times={a.times} series={errSeries} format={formatPercent} syncKey={syncKey} summary={`Peak ${formatPercent(peak(a.errorRate))}.`} />
            <TimeSeriesChart title="Latency" times={a.times} series={latSeries} format={formatDuration} syncKey={syncKey} summary={`Peak p95 ${formatDuration(peak(a.p95))}, peak p99 ${formatDuration(peak(a.p99))}.`} />
          </div>
        )}
      </Section>
      <Section title="Operations">
        {ops.isPending ? (
          <LoadingState minHeight={160} />
        ) : ops.isError ? (
          <ErrorState error={ops.error} onRetry={() => ops.refetch()} />
        ) : ops.data.length === 0 ? (
          <p className="px-3 py-6 text-center text-sm text-muted-foreground">No operations in this range.</p>
        ) : (
          <DataTable caption={`Operations of ${service}`} data={ops.data} columns={columns} initialSort={[{ id: "error_rate", desc: true }]} rowKey={(o) => o.span_name} />
        )}
      </Section>
      <div className="grid gap-4 lg:grid-cols-2">
        <ExampleTraces
          title="Failing traces"
          traces={failing.data?.pages[0]?.traces ?? []}
          pending={failing.isPending}
          error={failing.error}
          empty="No error traces in this range."
          more={`/traces?${new URLSearchParams({ service, status: "error" }).toString()}`}
        />
        <ExampleTraces
          title={p95 > 0 ? `Slow traces (≥ p95, ${formatDuration(p95)})` : "Slow traces"}
          traces={slow.data?.pages[0]?.traces ?? []}
          pending={slow.isPending}
          error={slow.error}
          empty="No traces at or above p95 in this range."
          more={`/traces?${new URLSearchParams({ service, ...(p95 > 0 ? { min_duration_ms: String(Math.floor(p95)) } : {}) }).toString()}`}
        />
      </div>
      <div className="grid gap-4 lg:grid-cols-2">
        {neighbours("Called by (upstream)", upstream, (e) => e.parent_service)}
        {neighbours("Calls (downstream)", downstream, (e) => e.child_service)}
      </div>
    </PageContainer>
  );
}
