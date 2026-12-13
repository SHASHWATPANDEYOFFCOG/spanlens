"use client";

import { useQuery } from "@tanstack/react-query";
import { rangeParams } from "@/components/time-range";
import { api } from "@/lib/api";
import type { Operation, REDSeries, ServiceMap, ServiceSummary } from "@/lib/api-types";
import { qs } from "@/lib/qs";
import { stepFor, type ResolvedRange } from "@/lib/time-range";

export function useServices(range: ResolvedRange) {
  const p = rangeParams(range);
  return useQuery({
    queryKey: ["services", p],
    queryFn: ({ signal }) => api<{ services: ServiceSummary[] | null }>(`/api/v1/services${qs(p)}`, { signal }),
    select: (d) => d.services ?? [],
  });
}

export function useOperations(service: string, range: ResolvedRange) {
  const p = rangeParams(range);
  return useQuery({
    queryKey: ["operations", service, p],
    queryFn: ({ signal }) => api<{ operations: Operation[] | null }>(`/api/v1/services/${encodeURIComponent(service)}/operations${qs(p)}`, { signal }),
    select: (d) => d.operations ?? [],
    enabled: service !== "",
  });
}

export function useRED(range: ResolvedRange, service: string, operation = "", points = 120) {
  const p = rangeParams(range);
  const step = stepFor(range.start, range.end, points);
  return useQuery({
    queryKey: ["red", service, operation, p, step],
    queryFn: ({ signal }) => api<REDSeries>(`/api/v1/metrics/red${qs({ ...p, service, operation, step })}`, { signal }),
    enabled: service !== "",
  });
}

export function useServiceMap(range: ResolvedRange) {
  const p = rangeParams(range);
  return useQuery({
    queryKey: ["service-map", p],
    queryFn: ({ signal }) => api<ServiceMap>(`/api/v1/service-map${qs(p)}`, { signal }),
  });
}

/** Aligns RED points onto a full time axis so gaps show as gaps, not as lines across them. */
export function alignRED(series: REDSeries | undefined, range: ResolvedRange) {
  const step = series?.step_seconds ?? stepFor(range.start, range.end);
  const first = Math.floor(range.start.getTime() / 1000 / step) * step;
  const last = Math.floor(range.end.getTime() / 1000 / step) * step;
  const times: number[] = [];
  for (let t = first; t <= last; t += step) times.push(t);
  const byTime = new Map((series?.points ?? []).map((p) => [Math.floor(new Date(p.time).getTime() / 1000 / step) * step, p]));
  const pick = (f: (p: NonNullable<REDSeries["points"]>[number]) => number) => times.map((t) => (byTime.has(t) ? f(byTime.get(t)!) : null));
  return {
    times,
    rate: pick((p) => p.rate_per_sec),
    errorRate: pick((p) => p.error_rate),
    p50: pick((p) => p.p50_ms),
    p95: pick((p) => p.p95_ms),
    p99: pick((p) => p.p99_ms),
    points: series?.points?.length ?? 0,
  };
}
