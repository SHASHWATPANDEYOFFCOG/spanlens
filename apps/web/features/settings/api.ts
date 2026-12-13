"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@/lib/api";

export interface Retention {
  traces_days: number;
  logs_days: number;
  updated_at: string;
}

export interface Sampling {
  keep_errors: boolean;
  slow_threshold_ms: Record<string, number>;
  base_rate: number;
  decision_wait_ms: number;
  updated_at: string;
  applies_within_s: number;
}

export interface Quotas {
  spans_per_sec: number;
  logs_per_sec: number;
  max_payload_bytes: number;
  updated_at: string;
  editable: boolean;
  applies_within_s: number;
}

export interface Member {
  user_id: string;
  email: string;
  role: "viewer" | "developer" | "admin" | "owner";
  joined_at: string;
}

function useSetting<T>(path: string, enabled: boolean) {
  return useQuery({
    queryKey: ["settings", path],
    queryFn: ({ signal }) => api<T>(`/api/v1/settings/${path}`, { signal }),
    enabled,
  });
}

function useSave<T, B>(path: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: B) => api<T>(`/api/v1/settings/${path}`, { method: "PUT", json: body }),
    onSuccess: (data) => qc.setQueryData(["settings", path], data),
  });
}

export const useRetention = (enabled: boolean) => useSetting<Retention>("retention", enabled);
export const useSaveRetention = () => useSave<Retention, Pick<Retention, "traces_days" | "logs_days">>("retention");
export const useSampling = (enabled: boolean) => useSetting<Sampling>("sampling", enabled);
export const useSaveSampling = () => useSave<Sampling, Pick<Sampling, "slow_threshold_ms" | "base_rate" | "decision_wait_ms">>("sampling");
export const useQuotas = (enabled: boolean) => useSetting<Quotas>("quotas", enabled);
export const useSaveQuotas = () => useSave<Quotas, Pick<Quotas, "spans_per_sec" | "logs_per_sec" | "max_payload_bytes">>("quotas");

export function useMembers(enabled: boolean) {
  return useQuery({
    queryKey: ["members"],
    queryFn: ({ signal }) => api<{ members: Member[] }>("/api/v1/members", { signal }).then((r) => r.members),
    enabled,
  });
}
