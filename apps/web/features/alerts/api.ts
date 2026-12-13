"use client";

import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@/lib/api";
import { formatCount, formatDuration, formatPercent } from "@/lib/format";
import { qs } from "@/lib/qs";

export type AlertKind = "error_rate" | "p95_latency" | "log_match_count";
export type Comparator = "gt" | "gte" | "lt" | "lte";
export type AlertSeverity = "info" | "warning" | "critical";
export type AlertState = "ok" | "pending" | "firing";

/** The editable part of a rule; mirrors `alerts.Spec` in Go. */
export interface RuleSpec {
  name: string;
  kind: AlertKind;
  service: string;
  span_name: string;
  log_query: string;
  comparator: Comparator;
  /** error_rate: a fraction (0.05 = 5%); p95_latency: ms; log_match_count: lines. */
  threshold: number;
  window_s: number;
  for_s: number;
  severity: AlertSeverity;
  webhook_url: string;
  enabled: boolean;
}

export interface AlertRule extends RuleSpec {
  id: string;
  /** Masked to its origin by the API, e.g. "https://hooks.example.com/…". */
  webhook_url: string;
  created_by: string | null;
  created_at: string;
  updated_at: string;
  state: { state: AlertState; since: string; last_value: number | null; last_evaluated_at: string | null };
}

export interface RuleWithSecret {
  alert_rule: AlertRule;
  secret: string;
}

export interface Delivery {
  id: string;
  status: "pending" | "delivered" | "failed";
  attempts: number;
  last_status_code: number | null;
  last_error: string | null;
  delivered_at: string | null;
}

export interface AlertEvent {
  id: string;
  rule_id: string;
  rule_name: string;
  from_state: AlertState;
  to_state: AlertState;
  value: number | null;
  example_trace_ids: string[];
  at: string;
  deliveries: Delivery[];
}

export interface TestResult {
  value: number | null;
  breached: boolean;
  notification: unknown;
  delivery?: { ok: boolean; status_code?: number; error?: string };
}

export const KIND_LABEL: Record<AlertKind, string> = {
  error_rate: "Error rate",
  p95_latency: "p95 latency",
  log_match_count: "Log matches",
};

export const COMPARATOR_LABEL: Record<Comparator, string> = { gt: ">", gte: "≥", lt: "<", lte: "≤" };

/** Formats a measured value or threshold in the rule's unit. */
export function formatValue(kind: AlertKind, v: number): string {
  if (kind === "error_rate") return formatPercent(v);
  if (kind === "p95_latency") return formatDuration(v);
  return `${formatCount(v)} ${v === 1 ? "line" : "lines"}`;
}

export function formatSeconds(s: number): string {
  if (s === 0) return "0s";
  if (s % 3600 === 0) return `${s / 3600}h`;
  if (s % 60 === 0) return `${s / 60}m`;
  return `${s}s`;
}

/** "p95 latency of checkout > 800ms over 5m, for 5m" */
export function describeRule(r: RuleSpec): string {
  const subject =
    r.kind === "log_match_count"
      ? `Log lines matching "${r.log_query}"${r.service ? ` in ${r.service}` : ""}`
      : `${KIND_LABEL[r.kind]} of ${r.service}${r.span_name ? ` ${r.span_name}` : ""}`;
  const hold = r.for_s > 0 ? `, for ${formatSeconds(r.for_s)}` : "";
  return `${subject} ${COMPARATOR_LABEL[r.comparator]} ${formatValue(r.kind, r.threshold)} over ${formatSeconds(r.window_s)}${hold}`;
}

export function useAlertRules(enabled: boolean) {
  return useQuery({
    queryKey: ["alert-rules"],
    queryFn: ({ signal }) => api<{ alert_rules: AlertRule[] }>("/api/v1/alert-rules", { signal }).then((r) => r.alert_rules),
    enabled,
    // The evaluator runs every 30 s; refresh state at the same pace.
    refetchInterval: 30_000,
  });
}

export function useAlertEvents(ruleId: string) {
  return useInfiniteQuery({
    queryKey: ["alert-events", ruleId],
    initialPageParam: "",
    queryFn: ({ pageParam, signal }) =>
      api<{ alert_events: AlertEvent[]; next_cursor?: string }>(`/api/v1/alert-events${qs({ rule_id: ruleId, cursor: pageParam, limit: 50 })}`, { signal }),
    getNextPageParam: (last) => last.next_cursor || undefined,
    refetchInterval: 30_000,
  });
}

function useInvalidate() {
  const qc = useQueryClient();
  return () => {
    void qc.invalidateQueries({ queryKey: ["alert-rules"] });
    void qc.invalidateQueries({ queryKey: ["alert-events"] });
  };
}

export function useCreateRule() {
  const invalidate = useInvalidate();
  return useMutation({
    mutationFn: (spec: RuleSpec) => api<RuleWithSecret>("/api/v1/alert-rules", { method: "POST", json: spec }),
    onSuccess: invalidate,
  });
}

/** Sends only changed fields; an empty webhook_url keeps the stored one. */
export function useUpdateRule() {
  const invalidate = useInvalidate();
  return useMutation({
    mutationFn: ({ id, patch }: { id: string; patch: Partial<RuleSpec> & { rotate_secret?: boolean } }) =>
      api<{ alert_rule: AlertRule; secret?: string }>(`/api/v1/alert-rules/${encodeURIComponent(id)}`, { method: "PATCH", json: patch }),
    onSuccess: invalidate,
  });
}

export function useDeleteRule() {
  const invalidate = useInvalidate();
  return useMutation({
    mutationFn: (id: string) => api<void>(`/api/v1/alert-rules/${encodeURIComponent(id)}`, { method: "DELETE" }),
    onSuccess: invalidate,
  });
}

export function useTestRule() {
  return useMutation({
    mutationFn: ({ id, send }: { id: string; send: boolean }) =>
      api<TestResult>(`/api/v1/alert-rules/${encodeURIComponent(id)}/test${send ? "?send=true" : ""}`, { method: "POST" }),
  });
}
