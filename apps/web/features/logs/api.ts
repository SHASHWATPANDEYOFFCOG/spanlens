"use client";

import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { useCallback, useEffect, useRef, useState } from "react";
import { rangeParams } from "@/components/time-range";
import { api, apiStream, ApiError } from "@/lib/api";
import type { LogHistogram, LogRecord, LogSearchResponse } from "@/lib/api-types";
import { qs } from "@/lib/qs";
import { readSSE } from "@/lib/sse";
import type { ResolvedRange } from "@/lib/time-range";

export interface LogFilters {
  q: string;
  service: string;
  severity_gte: string;
  trace_id: string;
}

export function readLogFilters(p: { get(k: string): string | null }): LogFilters {
  return { q: p.get("q") ?? "", service: p.get("service") ?? "", severity_gte: p.get("severity_gte") ?? "", trace_id: p.get("trace_id") ?? "" };
}

function query(f: LogFilters, range: ResolvedRange) {
  return { ...rangeParams(range), q: f.q, service: f.service, severity_gte: f.severity_gte, trace_id: f.trace_id };
}

export function useLogSearch(f: LogFilters, range: ResolvedRange, enabled: boolean) {
  const params = { ...query(f, range), limit: 200 };
  return useInfiniteQuery({
    queryKey: ["logs", params],
    initialPageParam: "",
    queryFn: ({ pageParam, signal }) => api<LogSearchResponse>(`/api/v1/logs${qs({ ...params, cursor: pageParam })}`, { signal }),
    getNextPageParam: (last) => last.next_cursor || undefined,
    enabled,
  });
}

export function useLogHistogram(f: LogFilters, range: ResolvedRange) {
  const params = query(f, range);
  return useQuery({
    queryKey: ["logs-histogram", params],
    queryFn: ({ signal }) => api<LogHistogram>(`/api/v1/logs/histogram${qs(params)}`, { signal }),
  });
}

export type TailStatus = { kind: "idle" } | { kind: "connecting" } | { kind: "live" } | { kind: "notice"; message: string } | { kind: "ended"; message: string };

const MAX_TAIL = 2000;

/**
 * Live tail over SSE. New records arrive newest-first. While `paused`
 * (the reader scrolled away), arrivals are held back and counted instead of
 * moving the list under the reader.
 */
export function useLiveTail(enabled: boolean, f: Pick<LogFilters, "q" | "service">) {
  const [lines, setLines] = useState<{ log: LogRecord; seq: number }[]>([]);
  const held = useRef<{ log: LogRecord; seq: number }[]>([]);
  const [heldCount, setHeldCount] = useState(0);
  const [status, setStatus] = useState<TailStatus>({ kind: "idle" });
  const seq = useRef(0);
  const pausedRef = useRef(false);

  /** Hold new arrivals (the reader scrolled away from the newest line). */
  const pause = useCallback(() => {
    pausedRef.current = true;
  }, []);
  /** Show held arrivals and follow new ones again. */
  const resume = useCallback(() => {
    pausedRef.current = false;
    const h = held.current;
    held.current = [];
    setHeldCount(0);
    if (h.length > 0) setLines((prev) => [...h.toReversed(), ...prev].slice(0, MAX_TAIL));
  }, []);

  useEffect(() => {
    if (!enabled) return;
    const ctrl = new AbortController();
    pausedRef.current = false;
    (async () => {
      try {
        setLines([]);
        held.current = [];
        setHeldCount(0);
        setStatus({ kind: "connecting" });
        const res = await apiStream(`/api/v1/logs/tail${qs({ q: f.q, service: f.service })}`, ctrl.signal);
        setStatus({ kind: "live" });
        await readSSE(
          res.body!,
          (m) => {
            if (m.event === "log") {
              const item = { log: JSON.parse(m.data) as LogRecord, seq: ++seq.current };
              if (pausedRef.current) {
                held.current = [...held.current, item].slice(-MAX_TAIL);
                setHeldCount(held.current.length);
              }
              else setLines((prev) => [item, ...prev].slice(0, MAX_TAIL));
            } else if (m.event === "dropped") {
              setStatus({ kind: "notice", message: "Logs are arriving faster than the tail can show; some were skipped. Add a filter to follow fewer." });
            } else if (m.event === "error") {
              setStatus({ kind: "notice", message: (JSON.parse(m.data) as { message: string }).message });
            } else if (m.event === "end") {
              setStatus({ kind: "ended", message: "Live tail stopped after 15 minutes. Start it again to continue." });
            }
          },
          ctrl.signal,
        );
        setStatus((s) => (s.kind === "ended" ? s : { kind: "ended", message: "The live tail connection closed." }));
      } catch (err) {
        if (ctrl.signal.aborted) return;
        const msg =
          err instanceof ApiError && err.status === 429 ? "A live tail is already open for you in another tab. Close it first." : err instanceof Error ? err.message : "Live tail failed.";
        setStatus({ kind: "ended", message: msg });
      }
    })();
    return () => ctrl.abort();
  }, [enabled, f.q, f.service]);

  return { lines, heldCount, status, pause, resume };
}
