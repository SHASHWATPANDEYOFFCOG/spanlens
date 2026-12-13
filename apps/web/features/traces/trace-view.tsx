"use client";

import { ArrowLeft, Route, TriangleAlert, Waypoints } from "lucide-react";
import Link from "next/link";
import { useParams, usePathname, useRouter, useSearchParams } from "next/navigation";
import { useMemo, useState } from "react";
import { CopyIcon } from "@/components/attribute-table";
import { DurationText, ErrorBadge, ServiceBadge } from "@/components/badges";
import { PageContainer, PageHeader, Section } from "@/components/layout";
import { EmptyState, ErrorState, LoadingState } from "@/components/states";
import { Button } from "@/components/ui/button";
import { ApiError } from "@/lib/api";
import type { Span } from "@/lib/api-types";
import { formatCount, formatDateTime, formatDuration } from "@/lib/format";
import { useTrace } from "./api";
import { SpanDrawer } from "./span-drawer";
import { Waterfall } from "./waterfall";

export function TraceView() {
  const { traceId } = useParams<{ traceId: string }>();
  const params = useSearchParams();
  const router = useRouter();
  const pathname = usePathname();
  const trace = useTrace(traceId);
  const [critical, setCritical] = useState(true);
  const selectedId = params.get("span");

  const byId = useMemo(() => new Map((trace.data?.spans ?? []).map((s) => [s.span_id, s])), [trace.data]);
  const selected = selectedId ? (byId.get(selectedId) ?? null) : null;
  const root = trace.data?.spans[0];
  const errorSpans = useMemo(() => (trace.data?.spans ?? []).filter((s) => s.status_code === "error").length, [trace.data]);
  const criticalNames = useMemo(() => {
    // The span on the critical path with the most self time is the usual suspect.
    const onPath = (trace.data?.spans ?? []).filter((s) => s.on_critical_path && (s.self_time_ms ?? 0) > 0);
    return onPath.sort((a, b) => (b.self_time_ms ?? 0) - (a.self_time_ms ?? 0)).slice(0, 3);
  }, [trace.data]);

  function select(span: Span | null) {
    const q = new URLSearchParams(params.toString());
    if (span) q.set("span", span.span_id);
    else q.delete("span");
    const s = q.toString();
    router.replace(s ? `${pathname}?${s}` : pathname, { scroll: false });
  }

  const back = (
    <Button variant="ghost" size="sm" asChild>
      <Link href="/traces">
        <ArrowLeft aria-hidden />
        Traces
      </Link>
    </Button>
  );

  if (trace.isPending) {
    return (
      <PageContainer>
        <LoadingState label="Loading trace" minHeight={400} />
      </PageContainer>
    );
  }
  if (trace.isError) {
    const notFound = trace.error instanceof ApiError && trace.error.status === 404;
    return (
      <PageContainer>
        <div>{back}</div>
        <Section>
          {notFound ? (
            <EmptyState icon={Waypoints} title="Trace not found" minHeight={300}>
              No trace <code className="font-mono">{traceId}</code> in this workspace. It may be outside the retention period, or tail sampling may have dropped it (traces with errors or slow entry spans are always kept).
            </EmptyState>
          ) : (
            <ErrorState error={trace.error} onRetry={() => trace.refetch()} />
          )}
        </Section>
      </PageContainer>
    );
  }

  const t = trace.data;
  return (
    <PageContainer>
      <div>{back}</div>
      <PageHeader
        title={
          <span className="flex min-w-0 items-center gap-2">
            <span className="truncate">{root ? `${root.span_name}` : "Trace"}</span>
            {t.error && <ErrorBadge />}
          </span>
        }
        meta={
          <>
            {root && <ServiceBadge service={root.service_name} />}
            <span>
              <DurationText ms={t.duration_ms} />
            </span>
            <span className="tabular">{formatCount(t.spans.length)} spans</span>
            {errorSpans > 0 && <span className="tabular text-destructive">{errorSpans} with errors</span>}
            <span>{formatDateTime(t.start)}</span>
            <span className="inline-flex items-center gap-1 font-mono text-xs">
              {t.trace_id}
              <CopyIcon text={t.trace_id} label="Copy trace ID" />
            </span>
            {t.sample_weight > 1 && <span title="Kept by probabilistic sampling; it stands for this many traces">sampled 1 in {Math.round(t.sample_weight)}</span>}
          </>
        }
        actions={
          <>
            <Button variant={critical ? "secondary" : "outline"} size="sm" aria-pressed={critical} onClick={() => setCritical((v) => !v)}>
              <Route aria-hidden />
              Critical path
            </Button>
            <Button variant="outline" size="sm" asChild>
              <Link href={`/logs?trace_id=${t.trace_id}&start=${encodeURIComponent(new Date(new Date(t.start).getTime() - 60_000).toISOString())}&end=${encodeURIComponent(new Date(new Date(t.start).getTime() + t.duration_ms + 60_000).toISOString())}`}>
                Logs for this trace
              </Link>
            </Button>
          </>
        }
      />
      {(t.warnings?.length ?? 0) > 0 && (
        <div role="note" className="flex flex-col gap-1 rounded-md border border-warning/40 bg-warning/5 px-3 py-2 text-sm">
          {t.warnings!.map((w) => (
            <p key={w} className="flex items-start gap-2">
              <TriangleAlert aria-hidden className="mt-0.5 size-4 shrink-0 text-warning" />
              {w}
            </p>
          ))}
        </div>
      )}
      {critical && criticalNames.length > 0 && (
        <p className="text-sm text-foreground-secondary">
          Critical path: most time is spent in{" "}
          {criticalNames.map((s, i) => (
            <span key={s.span_id}>
              {i > 0 && (i === criticalNames.length - 1 ? " and " : ", ")}
              <button type="button" className="font-medium text-foreground underline-offset-2 hover:underline" onClick={() => select(s)}>
                {s.service_name} {s.span_name}
              </button>{" "}
              <span className="tabular font-mono text-xs">({formatDuration(s.self_time_ms ?? 0)} self)</span>
            </span>
          ))}
          .
        </p>
      )}
      <Section>
        <Waterfall trace={t} selectedId={selectedId} onOpen={select} highlightCritical={critical} />
      </Section>
      <SpanDrawer trace={t} span={selected} onClose={() => select(null)} />
    </PageContainer>
  );
}
