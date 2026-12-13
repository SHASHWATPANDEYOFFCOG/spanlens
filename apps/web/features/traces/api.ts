"use client";

import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { rangeParams } from "@/components/time-range";
import { api } from "@/lib/api";
import type { Trace, TraceLogsResponse, TraceSearchResponse } from "@/lib/api-types";
import { qs } from "@/lib/qs";
import type { ResolvedRange } from "@/lib/time-range";

/** Trace search filters as they appear in the URL (and in the API query). */
export interface TraceFilters {
  service: string;
  operation: string;
  min_duration_ms: string;
  max_duration_ms: string;
  status: "" | "error" | "ok" | "unset";
  attrs: [string, string][];
}

export const ATTR_KEY = /^[A-Za-z0-9_.-]{1,128}$/;
export const MAX_ATTRS = 5;

export function readFilters(params: URLSearchParams | { get(k: string): string | null; forEach(fn: (v: string, k: string) => void): void }): TraceFilters {
  const attrs: [string, string][] = [];
  params.forEach((v, k) => {
    if (k.startsWith("attr.") && ATTR_KEY.test(k.slice(5)) && attrs.length < MAX_ATTRS) attrs.push([k.slice(5), v]);
  });
  const status = params.get("status") ?? "";
  return {
    service: params.get("service") ?? "",
    operation: params.get("operation") ?? "",
    min_duration_ms: params.get("min_duration_ms") ?? "",
    max_duration_ms: params.get("max_duration_ms") ?? "",
    status: status === "error" || status === "ok" || status === "unset" ? status : "",
    attrs,
  };
}

/** Writes filters into URL parameters, keeping unrelated ones (the time range). */
export function writeFilters(base: URLSearchParams, f: TraceFilters): URLSearchParams {
  const out = new URLSearchParams();
  base.forEach((v, k) => {
    if (!k.startsWith("attr.") && !["service", "operation", "min_duration_ms", "max_duration_ms", "status"].includes(k)) out.append(k, v);
  });
  if (f.service) out.set("service", f.service);
  if (f.operation) out.set("operation", f.operation);
  if (f.min_duration_ms) out.set("min_duration_ms", f.min_duration_ms);
  if (f.max_duration_ms) out.set("max_duration_ms", f.max_duration_ms);
  if (f.status) out.set("status", f.status);
  for (const [k, v] of f.attrs) out.set(`attr.${k}`, v);
  return out;
}

export function useTraceSearch(f: TraceFilters, range: ResolvedRange, limit = 100) {
  const p = rangeParams(range);
  const query: Record<string, string | number> = { ...p, limit };
  if (f.service) query.service = f.service;
  if (f.operation) query.operation = f.operation;
  if (f.min_duration_ms) query.min_duration_ms = f.min_duration_ms;
  if (f.max_duration_ms) query.max_duration_ms = f.max_duration_ms;
  if (f.status) query.status = f.status;
  for (const [k, v] of f.attrs) query[`attr.${k}`] = v;
  return useInfiniteQuery({
    queryKey: ["traces", query],
    initialPageParam: "",
    queryFn: ({ pageParam, signal }) => api<TraceSearchResponse>(`/api/v1/traces${qs({ ...query, cursor: pageParam })}`, { signal }),
    getNextPageParam: (last) => last.next_cursor || undefined,
  });
}

export function useTrace(traceId: string) {
  return useQuery({
    queryKey: ["trace", traceId],
    queryFn: ({ signal }) => api<Trace>(`/api/v1/traces/${encodeURIComponent(traceId)}`, { signal }),
    staleTime: 5 * 60_000, // stored traces do not change (late spans aside)
  });
}

export function useTraceLogs(traceId: string, enabled: boolean) {
  return useQuery({
    queryKey: ["trace-logs", traceId],
    queryFn: ({ signal }) => api<TraceLogsResponse>(`/api/v1/traces/${encodeURIComponent(traceId)}/logs`, { signal }),
    enabled,
  });
}
