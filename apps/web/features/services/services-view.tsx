"use client";

import { Activity } from "lucide-react";
import Link from "next/link";
import { useSearchParams } from "next/navigation";
import { useMemo } from "react";
import { ServiceBadge } from "@/components/badges";
import { Sparkline } from "@/components/charts/time-series";
import { columnHelper, DataTable } from "@/components/data-table";
import { Metric, PageContainer, PageHeader, Section } from "@/components/layout";
import { EmptyState, ErrorState, LoadingState } from "@/components/states";
import { useTimeRange } from "@/components/time-range";
import { Button } from "@/components/ui/button";
import type { ServiceSummary } from "@/lib/api-types";
import { formatCount, formatDuration, formatPercent, formatRate } from "@/lib/format";
import { rangeQuery, type ResolvedRange } from "@/lib/time-range";
import { serviceColorVar } from "@/lib/tokens";
import { alignRED, useRED, useServices } from "./api";

function RowSpark({ service, range, field }: { service: string; range: ResolvedRange; field: "rate" | "p95" }) {
  const red = useRED(range, service, "", 30);
  const a = useMemo(() => alignRED(red.data, range), [red.data, range]);
  return <Sparkline values={a[field]} color={serviceColorVar(service)} />;
}

const col = columnHelper<ServiceSummary>();

export function ServicesView() {
  const { range } = useTimeRange();
  const params = useSearchParams();
  const carry = rangeQuery(params);
  const services = useServices(range);

  const columns = useMemo(
    () =>
      col.columns([
      col.accessor("service_name", {
        header: "Service",
        sortFn: "alphanumeric",
        cell: (c) => (
          <Link href={`/services/${encodeURIComponent(c.getValue())}${carry}`} className="font-medium hover:underline">
            <ServiceBadge service={c.getValue()} />
          </Link>
        ),
      }),
      col.accessor("rate_per_sec", { header: "Rate", meta: { numeric: true }, cell: (c) => formatRate(c.getValue()) }),
      col.display({ id: "rate-spark", header: () => <span className="sr-only">Rate trend</span>, meta: { hideOnMobile: true, width: "w-28" }, cell: (c) => <RowSpark service={c.row.original.service_name} range={range} field="rate" /> }),
      col.accessor("error_rate", {
        header: "Errors",
        meta: { numeric: true },
        cell: (c) => <span className={c.getValue() > 0.01 ? "text-destructive" : undefined}>{formatPercent(c.getValue())}</span>,
      }),
      col.accessor("p50_ms", { header: "p50", meta: { numeric: true, hideOnMobile: true }, cell: (c) => formatDuration(c.getValue()) }),
      col.accessor("p95_ms", { header: "p95", meta: { numeric: true }, cell: (c) => formatDuration(c.getValue()) }),
      col.display({ id: "p95-spark", header: () => <span className="sr-only">p95 trend</span>, meta: { hideOnMobile: true, width: "w-28" }, cell: (c) => <RowSpark service={c.row.original.service_name} range={range} field="p95" /> }),
      col.accessor("p99_ms", { header: "p99", meta: { numeric: true, hideOnMobile: true }, cell: (c) => formatDuration(c.getValue()) }),
      col.accessor("calls", { header: "Calls", meta: { numeric: true, hideOnMobile: true }, cell: (c) => formatCount(c.getValue()) }),
      ]),
    [carry, range],
  );

  const totals = useMemo(() => {
    const s = services.data ?? [];
    const calls = s.reduce((a, x) => a + x.calls, 0);
    const errors = s.reduce((a, x) => a + x.errors, 0);
    const seconds = (range.end.getTime() - range.start.getTime()) / 1000;
    return { calls, errorRate: calls ? errors / calls : 0, rate: calls / seconds, count: s.length };
  }, [services.data, range]);

  return (
    <PageContainer>
      <PageHeader
        title="Services"
        description="Request rate, error rate and latency per service, from every entry span before sampling. Sorted by error rate."
      />
      {services.isSuccess && services.data.length > 0 && (
        <div className="grid grid-cols-2 gap-2 md:grid-cols-4">
          <Metric label="Services" value={totals.count} />
          <Metric label="Requests" value={formatRate(totals.rate)} />
          <Metric label="Error rate" value={formatPercent(totals.errorRate)} tone={totals.errorRate > 0.01 ? "error" : "default"} />
          <Metric label="Entry spans" value={formatCount(totals.calls)} />
        </div>
      )}
      <Section title={`${range.label}`}>
        {services.isPending ? (
          <LoadingState label="Loading services" minHeight={240} />
        ) : services.isError ? (
          <ErrorState error={services.error} onRetry={() => services.refetch()} />
        ) : services.data.length === 0 ? (
          <EmptyState
            icon={Activity}
            title="No services in this time range"
            minHeight={240}
            action={
              <Button asChild size="sm">
                <Link href="/onboarding">Send telemetry</Link>
              </Button>
            }
          >
            Services appear here once an OpenTelemetry SDK or Collector sends spans to the Spanlens ingest endpoint. Try a longer time range, or follow the setup steps.
          </EmptyState>
        ) : (
          <DataTable
            caption="Services with request rate, error rate and latency"
            data={services.data}
            columns={columns}
            initialSort={[{ id: "error_rate", desc: true }]}
            rowKey={(s) => s.service_name}
          />
        )}
      </Section>
    </PageContainer>
  );
}
