"use client";

import { useRouter } from "next/navigation";
import { Tabs } from "radix-ui";
import { useState } from "react";
import { AttributeTable } from "@/components/attribute-table";
import { DurationText, ErrorBadge, ServiceBadge } from "@/components/badges";
import { Drawer } from "@/components/drawer";
import { Segmented } from "@/components/form";
import { EmptyState, ErrorState, LoadingState } from "@/components/states";
import { LogLine } from "@/features/logs/log-line";
import type { Span, Trace } from "@/lib/api-types";
import { formatDateTime, formatDuration } from "@/lib/format";
import { useTraceLogs } from "./api";

const tabClass =
  "h-9 border-b-2 border-transparent px-3 text-sm text-foreground-secondary outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring data-[state=active]:border-primary data-[state=active]:font-medium data-[state=active]:text-foreground";

export function SpanDrawer({ trace, span, onClose }: { trace: Trace; span: Span | null; onClose: () => void }) {
  const router = useRouter();
  const [tab, setTab] = useState("attributes");
  const [logScope, setLogScope] = useState<"span" | "trace">("span");
  const logs = useTraceLogs(trace.trace_id, span !== null && tab === "logs");

  const spanLogs = (logs.data?.logs ?? []).filter((l) => logScope === "trace" || l.span_id === span?.span_id);
  const events = span?.events ?? [];

  return (
    <Drawer
      open={span !== null}
      onOpenChange={(o) => !o && onClose()}
      title={span ? span.span_name : ""}
      description={
        span && (
          <span className="flex flex-wrap items-center gap-x-3 gap-y-1">
            <ServiceBadge service={span.service_name} />
            <DurationText ms={span.duration_ms} />
            <span className="text-muted-foreground">{span.span_kind}</span>
            {span.status_code === "error" && <ErrorBadge />}
            {span.on_critical_path && <span className="text-xs">On critical path{span.self_time_ms ? ` · ${formatDuration(span.self_time_ms)} self time` : ""}</span>}
          </span>
        )
      }
    >
      {span && (
        <div className="flex flex-col">
          <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 border-b px-4 py-3 text-sm">
            <dt className="text-muted-foreground">Span ID</dt>
            <dd className="font-mono text-xs break-all">{span.span_id}</dd>
            <dt className="text-muted-foreground">Start</dt>
            <dd className="tabular font-mono text-xs">
              {formatDateTime(span.start)} (+{formatDuration(span.offset_ms)})
            </dd>
            {span.status_message && (
              <>
                <dt className="text-muted-foreground">Status</dt>
                <dd className="text-destructive">{span.status_message}</dd>
              </>
            )}
            {span.orphan && (
              <>
                <dt className="text-muted-foreground">Parent</dt>
                <dd className="text-warning">Parent span {span.parent_span_id} was not received; shown under the trace root.</dd>
              </>
            )}
            {!!span.skew_adjusted_ms && (
              <>
                <dt className="text-muted-foreground">Clock skew</dt>
                <dd className="text-warning">Shifted by {formatDuration(Math.abs(span.skew_adjusted_ms))} to start inside its parent (the services&apos; clocks disagree).</dd>
              </>
            )}
          </dl>
          <Tabs.Root value={tab} onValueChange={setTab}>
            <Tabs.List aria-label="Span details" className="sticky top-0 z-[1] flex border-b bg-elevated px-2">
              <Tabs.Trigger value="attributes" className={tabClass}>
                Attributes
              </Tabs.Trigger>
              <Tabs.Trigger value="events" className={tabClass}>
                Events{events.length ? ` (${events.length})` : ""}
              </Tabs.Trigger>
              <Tabs.Trigger value="resource" className={tabClass}>
                Resource
              </Tabs.Trigger>
              <Tabs.Trigger value="logs" className={tabClass}>
                Logs
              </Tabs.Trigger>
            </Tabs.List>
            <Tabs.Content value="attributes">
              <AttributeTable
                label="Span attributes"
                attributes={span.attributes}
                onFilter={(k, v) => router.push(`/traces?${new URLSearchParams({ service: span.service_name, [`attr.${k}`]: v }).toString()}`)}
              />
            </Tabs.Content>
            <Tabs.Content value="events" className="px-4 py-3">
              {events.length === 0 ? (
                <p className="text-sm text-muted-foreground">No events on this span.</p>
              ) : (
                <ol className="flex flex-col gap-3">
                  {events.map((ev, i) => (
                    <li key={i} className="rounded-md border">
                      <div className="flex items-center justify-between gap-2 border-b px-3 py-1.5 text-sm">
                        <span className="font-medium">{ev.name}</span>
                        <span className="tabular font-mono text-xs text-muted-foreground">+{formatDuration(new Date(ev.time).getTime() - new Date(span.start).getTime())}</span>
                      </div>
                      <AttributeTable label="Event attributes" attributes={ev.attributes} />
                    </li>
                  ))}
                </ol>
              )}
            </Tabs.Content>
            <Tabs.Content value="resource">
              <AttributeTable label="Resource attributes" attributes={span.resource_attributes} />
            </Tabs.Content>
            <Tabs.Content value="logs" className="flex flex-col">
              <div className="flex items-center justify-between gap-2 border-b px-4 py-2">
                <Segmented
                  label="Which logs"
                  value={logScope}
                  onChange={setLogScope}
                  options={[
                    { value: "span", label: "This span" },
                    { value: "trace", label: "Whole trace" },
                  ]}
                />
                {logs.data?.truncated && <span className="text-xs text-muted-foreground">Showing the first 1,000</span>}
              </div>
              {logs.isPending ? (
                <LoadingState label="Loading logs" />
              ) : logs.isError ? (
                <ErrorState error={logs.error} onRetry={() => logs.refetch()} />
              ) : spanLogs.length === 0 ? (
                <EmptyState title={logScope === "span" ? "No logs carry this span ID" : "No logs carry this trace ID"}>
                  Logs are linked when the logging library records the active trace and span IDs (OpenTelemetry log bridges do this).
                </EmptyState>
              ) : (
                <ul>
                  {spanLogs.map((l, i) => (
                    <LogLine key={`${l.timestamp}-${i}`} log={l} hideTraceLink />
                  ))}
                </ul>
              )}
            </Tabs.Content>
          </Tabs.Root>
        </div>
      )}
    </Drawer>
  );
}
