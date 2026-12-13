"use client";

import { Search, Waypoints, X } from "lucide-react";
import Link from "next/link";
import { usePathname, useRouter, useSearchParams } from "next/navigation";
import { useMemo, useState } from "react";
import { DurationText, ErrorBadge, ServiceBadge } from "@/components/badges";
import { columnHelper, DataTable } from "@/components/data-table";
import { Field, Select, TextInput } from "@/components/form";
import { PageContainer, PageHeader, Section, Toolbar } from "@/components/layout";
import { EmptyState, ErrorState, LoadingState } from "@/components/states";
import { useTimeRange } from "@/components/time-range";
import { Button } from "@/components/ui/button";
import { useOperations, useServices } from "@/features/services/api";
import type { TraceSummary } from "@/lib/api-types";
import { formatCount, formatDateTime, shortId } from "@/lib/format";
import { writeRange } from "@/lib/time-range";
import { ATTR_KEY, MAX_ATTRS, readFilters, useTraceSearch, writeFilters, type TraceFilters } from "./api";
import { ScatterPlot } from "./scatter-plot";

const col = columnHelper<TraceSummary>();

function FilterBar({ initial, onApply }: { initial: TraceFilters; onApply: (f: TraceFilters) => void }) {
  const { range } = useTimeRange();
  const [f, setF] = useState(initial);
  const [attr, setAttr] = useState("");
  const [attrError, setAttrError] = useState<string | null>(null);
  const services = useServices(range);
  const ops = useOperations(f.service, range);

  function addAttr() {
    const i = attr.indexOf("=");
    const k = i > 0 ? attr.slice(0, i).trim() : "";
    const v = i > 0 ? attr.slice(i + 1).trim() : "";
    if (!ATTR_KEY.test(k) || v === "") return setAttrError("Use key=value; keys use letters, digits, _ . -");
    if (f.attrs.length >= MAX_ATTRS) return setAttrError(`At most ${MAX_ATTRS} attribute filters.`);
    setF({ ...f, attrs: [...f.attrs.filter(([x]) => x !== k), [k, v]] });
    setAttr("");
    setAttrError(null);
  }

  return (
    <form
      className="flex flex-col gap-2 p-3"
      onSubmit={(e) => {
        e.preventDefault();
        onApply(f);
      }}
    >
      <Toolbar>
        <Field label="Service" htmlFor="f-service" className="w-full sm:w-44">
          <Select id="f-service" value={f.service} onChange={(e) => setF({ ...f, service: e.target.value, operation: "" })}>
            <option value="">All services</option>
            {(services.data ?? []).map((s) => (
              <option key={s.service_name}>{s.service_name}</option>
            ))}
            {f.service && !(services.data ?? []).some((s) => s.service_name === f.service) && <option>{f.service}</option>}
          </Select>
        </Field>
        <Field label="Operation" htmlFor="f-op" className="w-full sm:w-52">
          <Select id="f-op" value={f.operation} disabled={!f.service} onChange={(e) => setF({ ...f, operation: e.target.value })}>
            <option value="">{f.service ? "All operations" : "Pick a service first"}</option>
            {(ops.data ?? []).map((o) => (
              <option key={o.span_name}>{o.span_name}</option>
            ))}
            {f.operation && !(ops.data ?? []).some((o) => o.span_name === f.operation) && <option>{f.operation}</option>}
          </Select>
        </Field>
        <Field label="Min duration (ms)" htmlFor="f-min" className="w-[calc(50%-4px)] sm:w-32">
          <TextInput id="f-min" type="number" min={0} inputMode="decimal" value={f.min_duration_ms} onChange={(e) => setF({ ...f, min_duration_ms: e.target.value })} />
        </Field>
        <Field label="Max duration (ms)" htmlFor="f-max" className="w-[calc(50%-4px)] sm:w-32">
          <TextInput id="f-max" type="number" min={0} inputMode="decimal" value={f.max_duration_ms} onChange={(e) => setF({ ...f, max_duration_ms: e.target.value })} />
        </Field>
        <Field label="Status" htmlFor="f-status" className="w-full sm:w-32">
          <Select id="f-status" value={f.status} onChange={(e) => setF({ ...f, status: e.target.value as TraceFilters["status"] })}>
            <option value="">Any</option>
            <option value="error">Error</option>
            <option value="ok">OK</option>
            <option value="unset">Unset</option>
          </Select>
        </Field>
        <Field label="Attribute (key=value)" htmlFor="f-attr" className="w-full sm:w-56">
          <TextInput
            id="f-attr"
            placeholder="http.route=/checkout"
            value={attr}
            aria-invalid={attrError ? true : undefined}
            aria-describedby={attrError ? "f-attr-error" : undefined}
            onChange={(e) => setAttr(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && attr) {
                e.preventDefault();
                addAttr();
              }
            }}
          />
        </Field>
        <Button type="submit" size="sm">
          <Search aria-hidden />
          Search
        </Button>
      </Toolbar>
      {attrError && (
        <p id="f-attr-error" role="alert" className="text-xs text-destructive">
          {attrError}
        </p>
      )}
      {f.attrs.length > 0 && (
        <ul aria-label="Attribute filters" className="flex flex-wrap gap-1">
          {f.attrs.map(([k, v]) => (
            <li key={k} className="inline-flex h-6 items-center gap-1 rounded-sm border bg-secondary pl-2 font-mono text-xs">
              {k}={v}
              <button
                type="button"
                aria-label={`Remove filter ${k}=${v}`}
                className="inline-flex size-6 items-center justify-center rounded-sm hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
                onClick={() => setF({ ...f, attrs: f.attrs.filter(([x]) => x !== k) })}
              >
                <X aria-hidden className="size-3" />
              </button>
            </li>
          ))}
        </ul>
      )}
    </form>
  );
}

export function TraceSearchView() {
  const params = useSearchParams();
  const router = useRouter();
  const pathname = usePathname();
  const { range } = useTimeRange();
  const filters = useMemo(() => readFilters(params), [params]);
  const search = useTraceSearch(filters, range);
  const traces = useMemo(() => search.data?.pages.flatMap((p) => p.traces ?? []) ?? [], [search.data]);

  function apply(f: TraceFilters) {
    const q = writeFilters(new URLSearchParams(params.toString()), f).toString();
    router.replace(q ? `${pathname}?${q}` : pathname, { scroll: false });
  }

  const columns = useMemo(
    () =>
      col.columns([
        col.accessor("start", { header: "Start", sortFn: "alphanumeric", meta: { width: "w-40", hideOnMobile: true }, cell: (c) => <span className="tabular font-mono text-xs whitespace-nowrap">{formatDateTime(c.getValue())}</span> }),
        col.accessor("root_operation", {
          header: "Root",
          sortFn: "alphanumeric",
          cell: (c) => (
            <Link href={`/traces/${c.row.original.trace_id}`} className="flex min-w-0 flex-col hover:underline">
              <span className="flex min-w-0 items-center gap-2">
                <span className="truncate font-medium">{c.getValue() || "(root span not received)"}</span>
                {c.row.original.error && <ErrorBadge className="shrink-0 md:hidden" />}
              </span>
              <span className="flex min-w-0 items-center gap-1 text-xs whitespace-nowrap text-muted-foreground">
                <ServiceBadge service={c.row.original.root_service} /> ·{" "}
                <span className="hidden font-mono md:inline">{shortId(c.row.original.trace_id)}</span>
                <span className="tabular font-mono md:hidden">{formatDateTime(c.row.original.start)}</span>
              </span>
            </Link>
          ),
        }),
        col.accessor("duration_ms", { header: "Duration", meta: { numeric: true }, cell: (c) => <DurationText ms={c.getValue()} /> }),
        col.accessor("span_count", { header: "Spans", meta: { numeric: true, hideOnMobile: true }, cell: (c) => formatCount(c.getValue()) }),
        col.accessor("services", {
          header: "Services",
          enableSorting: false,
          meta: { hideOnMobile: true },
          cell: (c) => (
            <span className="flex flex-wrap gap-x-3 gap-y-0.5 text-xs">
              {c.getValue().slice(0, 4).map((s) => (
                <ServiceBadge key={s} service={s} />
              ))}
              {c.getValue().length > 4 && <span className="text-muted-foreground">+{c.getValue().length - 4}</span>}
            </span>
          ),
        }),
        col.accessor("error", { header: "Status", sortFn: "basic", meta: { width: "w-20", hideOnMobile: true }, cell: (c) => (c.getValue() ? <ErrorBadge /> : <span className="text-xs text-muted-foreground">OK</span>) }),
      ]),
    [],
  );

  const active = filters.service || filters.operation || filters.min_duration_ms || filters.max_duration_ms || filters.status || filters.attrs.length > 0;

  return (
    <PageContainer>
      <PageHeader title="Traces" description="Find traces by service, operation, duration, status and attributes. Newest first." />
      <Section>
        <FilterBar key={params.toString()} initial={filters} onApply={apply} />
      </Section>
      {search.isPending ? (
        <Section>
          <LoadingState label="Searching traces" minHeight={320} />
        </Section>
      ) : search.isError ? (
        <Section>
          <ErrorState error={search.error} onRetry={() => search.refetch()} />
        </Section>
      ) : traces.length === 0 ? (
        <Section>
          <EmptyState icon={Waypoints} title={active ? "No traces match these filters" : "No traces in this time range"} minHeight={320}>
            {active ? (
              "Remove a filter or widen the time range."
            ) : (
              <>
                Traces appear once spans reach the ingest endpoint. <Link className="text-primary underline" href="/onboarding">Set up an SDK or Collector</Link>.
              </>
            )}
          </EmptyState>
        </Section>
      ) : (
        <>
          <Section title={`${traces.length}${search.hasNextPage ? "+" : ""} traces · ${traces.filter((t) => t.error).length} with errors`}>
            <div className="p-3">
              <ScatterPlot
                traces={traces}
                start={range.start}
                end={range.end}
                onBrush={(b) => {
                  const next = writeRange(writeFilters(new URLSearchParams(params.toString()), { ...filters, min_duration_ms: String(b.minMs), max_duration_ms: String(b.maxMs) }), {
                    kind: "absolute",
                    start: b.start,
                    end: b.end,
                  });
                  router.replace(`${pathname}?${next.toString()}`, { scroll: false });
                }}
              />
            </div>
          </Section>
          <Section>
            <DataTable caption="Trace search results" data={traces} columns={columns} rowKey={(t) => t.trace_id} rowClassName={(t) => (t.error ? "bg-destructive/[0.03]" : undefined)} />
            {search.hasNextPage && (
              <div className="flex justify-center border-t p-2">
                <Button variant="outline" size="sm" onClick={() => search.fetchNextPage()} disabled={search.isFetchingNextPage}>
                  {search.isFetchingNextPage ? "Loading…" : "Load more"}
                </Button>
              </div>
            )}
          </Section>
        </>
      )}
    </PageContainer>
  );
}
