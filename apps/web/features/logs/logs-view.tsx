"use client";

import { useVirtualizer } from "@tanstack/react-virtual";
import { Pause, Play, Radio, ScrollText, Search } from "lucide-react";
import Link from "next/link";
import { usePathname, useRouter, useSearchParams } from "next/navigation";
import { useMemo, useRef, useState } from "react";
import { Field, Select, TextInput } from "@/components/form";
import { PageContainer, PageHeader, Section, Toolbar } from "@/components/layout";
import { EmptyState, ErrorState, LoadingState } from "@/components/states";
import { useTimeRange } from "@/components/time-range";
import { Button } from "@/components/ui/button";
import { useServices } from "@/features/services/api";
import type { LogRecord } from "@/lib/api-types";
import { severityFloor } from "@/lib/format";
import { writeRange } from "@/lib/time-range";
import { readLogFilters, useLiveTail, useLogHistogram, useLogSearch, type LogFilters } from "./api";
import { SeverityHistogram } from "./histogram";
import { LogLine } from "./log-line";

function FilterBar({ initial, onApply, tailing }: { initial: LogFilters; onApply: (f: LogFilters) => void; tailing: boolean }) {
  const { range } = useTimeRange();
  const services = useServices(range);
  const [f, setF] = useState(initial);
  return (
    <form
      className="p-3"
      onSubmit={(e) => {
        e.preventDefault();
        onApply(f);
      }}
    >
      <Toolbar>
        <Field label="Search log bodies (all words must match)" htmlFor="l-q" className="w-full md:min-w-72 md:flex-1">
          <TextInput id="l-q" type="search" placeholder="payment declined" value={f.q} onChange={(e) => setF({ ...f, q: e.target.value })} />
        </Field>
        <Field label="Service" htmlFor="l-service" className="w-full sm:w-44">
          <Select id="l-service" value={f.service} onChange={(e) => setF({ ...f, service: e.target.value })}>
            <option value="">All services</option>
            {(services.data ?? []).map((s) => (
              <option key={s.service_name}>{s.service_name}</option>
            ))}
            {f.service && !(services.data ?? []).some((s) => s.service_name === f.service) && <option>{f.service}</option>}
          </Select>
        </Field>
        <Field label="Minimum severity" htmlFor="l-sev" className="w-[calc(50%-4px)] sm:w-36">
          <Select id="l-sev" value={f.severity_gte} disabled={tailing} onChange={(e) => setF({ ...f, severity_gte: e.target.value })}>
            <option value="">Any</option>
            {(["debug", "info", "warn", "error", "fatal"] as const).map((l) => (
              <option key={l} value={severityFloor[l]}>
                {l}+
              </option>
            ))}
          </Select>
        </Field>
        <Field label="Trace ID" htmlFor="l-trace" className="w-[calc(50%-4px)] sm:w-64">
          <TextInput
            id="l-trace"
            placeholder="32 hex characters"
            pattern="[0-9a-fA-F]{32}"
            title="32 hexadecimal characters"
            disabled={tailing}
            className="font-mono"
            value={f.trace_id}
            onChange={(e) => setF({ ...f, trace_id: e.target.value.trim().toLowerCase() })}
          />
        </Field>
        <Button type="submit" size="sm">
          <Search aria-hidden />
          Search
        </Button>
      </Toolbar>
    </form>
  );
}

/** A virtualized list of log lines with variable (expandable) row heights. */
function LogList({ logs, freshSince, onScrollAway, scrollRef }: { logs: { log: LogRecord; key: string; seq?: number }[]; freshSince?: number; onScrollAway?: (away: boolean) => void; scrollRef?: React.RefObject<HTMLDivElement | null> }) {
  const own = useRef<HTMLDivElement>(null);
  const el = scrollRef ?? own;
  const virtual = useVirtualizer({ count: logs.length, getScrollElement: () => el.current, estimateSize: () => 30, overscan: 20, getItemKey: (i) => logs[i].key });
  return (
    <div ref={el} className="h-[min(65vh,720px)] overflow-auto" onScroll={(e) => onScrollAway?.(e.currentTarget.scrollTop > 8)}>
      <div role="list" aria-label="Log records" className="relative" style={{ height: virtual.getTotalSize() }}>
        {virtual.getVirtualItems().map((vi) => {
          const item = logs[vi.index];
          return (
            <div key={vi.key} role="listitem" data-index={vi.index} ref={virtual.measureElement} className="absolute inset-x-0" style={{ transform: `translateY(${vi.start}px)` }}>
              <LogLine as="div" log={item.log} fresh={freshSince !== undefined && (item.seq ?? 0) > freshSince} />
            </div>
          );
        })}
      </div>
    </div>
  );
}

export function LogsView() {
  const params = useSearchParams();
  const router = useRouter();
  const pathname = usePathname();
  const { range } = useTimeRange();
  const filters = useMemo(() => readLogFilters(params), [params]);
  const [tailing, setTailing] = useState(false);
  const search = useLogSearch(filters, range, !tailing);
  const histogram = useLogHistogram(filters, range);
  const tail = useLiveTail(tailing, filters);
  const tailScroll = useRef<HTMLDivElement>(null);
  const [firstSeq, setFirstSeq] = useState(0);

  const logs = useMemo(
    () => (search.data?.pages.flatMap((p) => p.logs ?? []) ?? []).map((log, i) => ({ log, key: `${log.timestamp}-${i}` })),
    [search.data],
  );
  const tailItems = useMemo(() => tail.lines.map((l) => ({ log: l.log, key: `t${l.seq}`, seq: l.seq })), [tail.lines]);

  function apply(f: LogFilters) {
    const q = new URLSearchParams(params.toString());
    for (const [k, v] of Object.entries(f)) {
      if (v) q.set(k, v);
      else q.delete(k);
    }
    const s = q.toString();
    router.replace(s ? `${pathname}?${s}` : pathname, { scroll: false });
  }

  const active = filters.q || filters.service || filters.severity_gte || filters.trace_id;

  return (
    <PageContainer>
      <PageHeader
        title="Logs"
        description="Token search over log bodies. Lines with a trace ID link to their trace."
        actions={
          <Button
            variant={tailing ? "secondary" : "outline"}
            size="sm"
            aria-pressed={tailing}
            onClick={() => {
              setFirstSeq(tail.lines[0]?.seq ?? 0);
              setTailing((v) => !v);
            }}
          >
            {tailing ? <Pause aria-hidden /> : <Radio aria-hidden />}
            {tailing ? "Stop live tail" : "Live tail"}
          </Button>
        }
      />
      <Section>
        <FilterBar key={params.toString()} initial={filters} onApply={apply} tailing={tailing} />
      </Section>
      {!tailing && (
        <Section title="Volume by severity">
          <div className="p-3">
            {histogram.isPending ? (
              <LoadingState label="Loading histogram" minHeight={150} />
            ) : histogram.isError ? (
              <ErrorState error={histogram.error} onRetry={() => histogram.refetch()} />
            ) : (
              <SeverityHistogram
                buckets={histogram.data.buckets ?? []}
                stepSeconds={histogram.data.step_seconds}
                onZoom={(start, end) => router.replace(`${pathname}?${writeRange(new URLSearchParams(params.toString()), { kind: "absolute", start, end }).toString()}`, { scroll: false })}
              />
            )}
          </div>
        </Section>
      )}
      {tailing ? (
        <Section
          title={
            <span className="inline-flex items-center gap-2">
              {tail.status.kind === "live" && <span aria-hidden className="size-2 animate-pulse rounded-full bg-success motion-reduce:animate-none" />}
              Live tail{filters.service ? ` · ${filters.service}` : ""}
              {filters.q ? ` · “${filters.q}”` : ""}
            </span>
          }
          actions={
            tail.heldCount > 0 && (
              <Button
                size="xs"
                onClick={() => {
                  tailScroll.current?.scrollTo({ top: 0 });
                  tail.resume();
                }}
              >
                <Play aria-hidden />
                {tail.heldCount} new · resume
              </Button>
            )
          }
        >
          <div aria-live="polite" className="sr-only">
            {tail.status.kind === "live" ? "Live tail connected" : tail.status.kind === "ended" || tail.status.kind === "notice" ? tail.status.message : ""}
          </div>
          {(tail.status.kind === "notice" || tail.status.kind === "ended") && <p className="border-b px-3 py-2 text-sm text-warning">{tail.status.message}</p>}
          {tailItems.length === 0 ? (
            tail.status.kind === "connecting" ? (
              <LoadingState label="Connecting" minHeight={200} />
            ) : (
              <EmptyState icon={Radio} title="Waiting for new log records" minHeight={200}>
                New records matching the filters appear here as they are stored, newest first. Scroll down to pause; new lines are held until you resume.
              </EmptyState>
            )
          ) : (
            <LogList logs={tailItems} freshSince={firstSeq} scrollRef={tailScroll} onScrollAway={(away) => (away ? tail.pause() : tail.resume())} />
          )}
        </Section>
      ) : (
        <Section>
          {search.isPending ? (
            <LoadingState label="Searching logs" minHeight={300} />
          ) : search.isError ? (
            <ErrorState error={search.error} onRetry={() => search.refetch()} />
          ) : logs.length === 0 ? (
            <EmptyState icon={ScrollText} title={active ? "No log records match" : "No logs in this time range"} minHeight={300}>
              {active ? (
                "Words must all appear in the body (whole words, case-insensitive). Remove a filter or widen the range."
              ) : (
                <>
                  Send logs with an OpenTelemetry log bridge or the Collector. <Link className="text-primary underline" href="/onboarding">Setup steps</Link>.
                </>
              )}
            </EmptyState>
          ) : (
            <>
              <LogList logs={logs} />
              {search.hasNextPage && (
                <div className="flex justify-center border-t p-2">
                  <Button variant="outline" size="sm" onClick={() => search.fetchNextPage()} disabled={search.isFetchingNextPage}>
                    {search.isFetchingNextPage ? "Loading…" : "Load older"}
                  </Button>
                </div>
              )}
            </>
          )}
        </Section>
      )}
    </PageContainer>
  );
}
