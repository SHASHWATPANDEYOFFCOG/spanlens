"use client";

import { Plus, Trash2 } from "lucide-react";
import { useId, useState } from "react";
import { Field, TextInput } from "@/components/form";
import { Section } from "@/components/layout";
import { EmptyState, ErrorState, LoadingState } from "@/components/states";
import { Button } from "@/components/ui/button";
import { ApiError } from "@/lib/api";
import { formatDateTime } from "@/lib/format";
import { useSession } from "@/components/auth/session-provider";
import {
  useMembers,
  useQuotas,
  useRetention,
  useSampling,
  useSaveQuotas,
  useSaveRetention,
  useSaveSampling,
  type Quotas,
  type Retention,
  type Sampling,
} from "./api";

function useIsAdmin() {
  const { session } = useSession();
  return session?.role === "admin" || session?.role === "owner";
}

/** Inline field error from a 422 response. */
function FieldErr({ error, field, id }: { error: unknown; field: string; id: string }) {
  const msg = error instanceof ApiError ? error.fieldError(field) : undefined;
  return msg ? (
    <p id={id} className="text-xs text-destructive">
      {msg}
    </p>
  ) : null;
}

function SaveBar({ pending, saved, error, disabled }: { pending: boolean; saved: boolean; error: unknown; disabled?: boolean }) {
  const generic = error != null && !(error instanceof ApiError && error.fieldErrors.length > 0);
  return (
    <div className="flex flex-col gap-2 border-t pt-3">
      {generic && <ErrorState error={error} />}
      <div className="flex items-center gap-3">
        <Button type="submit" size="sm" disabled={pending || disabled}>
          {pending ? "Saving…" : "Save"}
        </Button>
        {saved && !pending && (
          <span role="status" className="text-sm text-success">
            Saved
          </span>
        )}
      </div>
    </div>
  );
}

function Loadable<T>({ q, children }: { q: { isPending: boolean; isError: boolean; error: unknown; data?: T; refetch: () => unknown }; children: (d: T) => React.ReactNode }) {
  if (q.isPending) return <LoadingState minHeight={200} />;
  if (q.isError || q.data === undefined) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />;
  return <>{children(q.data)}</>;
}

// ---------- retention ----------

export function RetentionSettings() {
  const q = useRetention(useIsAdmin());
  // The mutation lives above the keyed form so "Saved" survives the remount
  // that a new updated_at causes.
  const save = useSaveRetention();
  return <Loadable q={q}>{(d) => <RetentionForm key={d.updated_at} initial={d} save={save} />}</Loadable>;
}

function RetentionForm({ initial, save }: { initial: Retention; save: ReturnType<typeof useSaveRetention> }) {
  const [traces, setTraces] = useState(String(initial.traces_days));
  const [logs, setLogs] = useState(String(initial.logs_days));
  const id = useId();
  return (
    <Section title="Retention" bodyClassName="p-3">
      <form
        className="flex max-w-xl flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          save.mutate({ traces_days: Number(traces), logs_days: Number(logs) });
        }}
      >
        <p className="text-sm text-foreground-secondary">
          How long traces and logs are kept before ClickHouse deletes them. The setting is stamped onto each row when it is written, so a change applies to data
          arriving from now on; data already stored keeps the retention it was written with.
        </p>
        <div className="grid gap-3 sm:grid-cols-2">
          <Field label="Traces (days)" htmlFor={`${id}-t`}>
            <TextInput id={`${id}-t`} type="number" min={1} max={365} required value={traces} onChange={(e) => setTraces(e.target.value)} aria-describedby={`${id}-te`} />
            <FieldErr error={save.error} field="traces_days" id={`${id}-te`} />
          </Field>
          <Field label="Logs (days)" htmlFor={`${id}-l`}>
            <TextInput id={`${id}-l`} type="number" min={1} max={365} required value={logs} onChange={(e) => setLogs(e.target.value)} aria-describedby={`${id}-le`} />
            <FieldErr error={save.error} field="logs_days" id={`${id}-le`} />
          </Field>
        </div>
        <p className="text-xs text-muted-foreground">Last changed {formatDateTime(initial.updated_at)}.</p>
        <SaveBar pending={save.isPending} saved={save.isSuccess} error={save.error} />
      </form>
    </Section>
  );
}

// ---------- sampling ----------

export function SamplingSettings() {
  const q = useSampling(useIsAdmin());
  const save = useSaveSampling();
  return <Loadable q={q}>{(d) => <SamplingForm key={d.updated_at} initial={d} save={save} />}</Loadable>;
}

interface SlowRow {
  key: number;
  service: string;
  ms: string;
}

function SamplingForm({ initial, save }: { initial: Sampling; save: ReturnType<typeof useSaveSampling> }) {
  const id = useId();
  const [rate, setRate] = useState(String(Math.round(initial.base_rate * 10000) / 100));
  const [wait, setWait] = useState(String(initial.decision_wait_ms / 1000));
  const [rows, setRows] = useState<SlowRow[]>(() => Object.entries(initial.slow_threshold_ms).map(([service, ms], i) => ({ key: i, service, ms: String(ms) })));
  const [nextKey, setNextKey] = useState(rows.length);

  return (
    <div className="flex flex-col gap-4">
      <Section title="What is kept" bodyClassName="p-3">
        <ul className="flex max-w-3xl list-disc flex-col gap-1.5 pl-5 text-sm text-foreground-secondary">
          <li>
            <strong className="font-medium text-foreground">Every trace with an error is kept.</strong> This cannot be turned off.
          </li>
          <li>Traces slower than their service&apos;s slow threshold below are kept.</li>
          <li>Of the remaining traces, the base rate is kept at random. The choice is made per trace ID, so a trace is kept or dropped as a whole.</li>
          <li>
            The processor waits for the decision wait after a trace&apos;s last span before deciding, so late spans can still mark it as an error or slow.
          </li>
          <li>
            Service health (rate, errors, latency) and the service map count every request before sampling, so they are not affected by these settings.
          </li>
        </ul>
      </Section>

      <Section title="Sampling policy" bodyClassName="p-3">
        <form
          className="flex max-w-3xl flex-col gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            const slow: Record<string, number> = {};
            for (const r of rows) if (r.service.trim()) slow[r.service.trim()] = Number(r.ms);
            save.mutate({ base_rate: Number(rate) / 100, decision_wait_ms: Math.round(Number(wait) * 1000), slow_threshold_ms: slow });
          }}
        >
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="Base rate (% of other traces kept)" htmlFor={`${id}-rate`}>
              <TextInput id={`${id}-rate`} type="number" min={0} max={100} step="any" required value={rate} onChange={(e) => setRate(e.target.value)} aria-describedby={`${id}-rate-e`} />
              <FieldErr error={save.error} field="base_rate" id={`${id}-rate-e`} />
            </Field>
            <Field label="Decision wait (seconds)" htmlFor={`${id}-wait`}>
              <TextInput id={`${id}-wait`} type="number" min={1} max={120} step="any" required value={wait} onChange={(e) => setWait(e.target.value)} aria-describedby={`${id}-wait-e`} />
              <FieldErr error={save.error} field="decision_wait_ms" id={`${id}-wait-e`} />
            </Field>
          </div>

          <fieldset className="flex flex-col gap-2">
            <legend className="mb-1 text-sm font-medium">Slow thresholds per service</legend>
            {rows.length === 0 && <p className="text-sm text-muted-foreground">No thresholds. Only errors and the base rate decide what is kept.</p>}
            {rows.map((r, i) => (
              <div key={r.key} className="flex items-end gap-2">
                <Field label="Service" htmlFor={`${id}-s${r.key}`} className="flex-1">
                  <TextInput
                    id={`${id}-s${r.key}`}
                    required
                    maxLength={256}
                    value={r.service}
                    onChange={(e) => setRows(rows.map((x, j) => (j === i ? { ...x, service: e.target.value } : x)))}
                  />
                </Field>
                <Field label="Slower than (ms)" htmlFor={`${id}-m${r.key}`} className="w-36">
                  <TextInput
                    id={`${id}-m${r.key}`}
                    type="number"
                    min={1}
                    max={600000}
                    required
                    value={r.ms}
                    onChange={(e) => setRows(rows.map((x, j) => (j === i ? { ...x, ms: e.target.value } : x)))}
                  />
                </Field>
                <Button type="button" variant="ghost" size="icon-sm" aria-label={`Remove threshold for ${r.service || "this service"}`} onClick={() => setRows(rows.filter((_, j) => j !== i))}>
                  <Trash2 aria-hidden />
                </Button>
              </div>
            ))}
            <FieldErr error={save.error} field="slow_threshold_ms" id={`${id}-slow-e`} />
            <div>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => {
                  setRows([...rows, { key: nextKey, service: "", ms: "1000" }]);
                  setNextKey(nextKey + 1);
                }}
              >
                <Plus aria-hidden />
                Add service
              </Button>
            </div>
          </fieldset>

          <p className="text-xs text-muted-foreground">
            Last changed {formatDateTime(initial.updated_at)}. The processor picks up changes within {initial.applies_within_s} seconds.
          </p>
          <SaveBar pending={save.isPending} saved={save.isSuccess} error={save.error} />
        </form>
      </Section>
    </div>
  );
}

// ---------- quotas ----------

export function QuotaSettings() {
  const q = useQuotas(useIsAdmin());
  const save = useSaveQuotas();
  return <Loadable q={q}>{(d) => <QuotaForm key={d.updated_at} initial={d} save={save} />}</Loadable>;
}

function QuotaForm({ initial, save }: { initial: Quotas; save: ReturnType<typeof useSaveQuotas> }) {
  const id = useId();
  const [spans, setSpans] = useState(String(initial.spans_per_sec));
  const [logs, setLogs] = useState(String(initial.logs_per_sec));
  const [payload, setPayload] = useState(String(Math.round((initial.max_payload_bytes / 1024 / 1024) * 100) / 100));
  const ro = !initial.editable;
  return (
    <Section title="Ingest quotas" bodyClassName="p-3">
      <form
        className="flex max-w-3xl flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          save.mutate({ spans_per_sec: Number(spans), logs_per_sec: Number(logs), max_payload_bytes: Math.round(Number(payload) * 1024 * 1024) });
        }}
      >
        <p className="text-sm text-foreground-secondary">
          Over the rate, ingest answers HTTP 429 with Retry-After (gRPC RESOURCE_EXHAUSTED) and OpenTelemetry exporters retry with backoff. Larger requests get
          413.
          {ro && " Only the workspace owner can change quotas."}
        </p>
        <div className="grid gap-3 sm:grid-cols-3">
          <Field label="Spans per second" htmlFor={`${id}-s`}>
            <TextInput id={`${id}-s`} type="number" min={1} max={1000000} required readOnly={ro} value={spans} onChange={(e) => setSpans(e.target.value)} aria-describedby={`${id}-se`} />
            <FieldErr error={save.error} field="spans_per_sec" id={`${id}-se`} />
          </Field>
          <Field label="Log records per second" htmlFor={`${id}-l`}>
            <TextInput id={`${id}-l`} type="number" min={1} max={1000000} required readOnly={ro} value={logs} onChange={(e) => setLogs(e.target.value)} aria-describedby={`${id}-le`} />
            <FieldErr error={save.error} field="logs_per_sec" id={`${id}-le`} />
          </Field>
          <Field label="Max request size (MiB)" htmlFor={`${id}-p`}>
            <TextInput id={`${id}-p`} type="number" min={0.001} max={64} step="any" required readOnly={ro} value={payload} onChange={(e) => setPayload(e.target.value)} aria-describedby={`${id}-pe`} />
            <FieldErr error={save.error} field="max_payload_bytes" id={`${id}-pe`} />
          </Field>
        </div>
        <p className="text-xs text-muted-foreground">
          Last changed {formatDateTime(initial.updated_at)}. Ingest picks up changes within {initial.applies_within_s} seconds.
        </p>
        {!ro && <SaveBar pending={save.isPending} saved={save.isSuccess} error={save.error} />}
      </form>
    </Section>
  );
}

// ---------- members ----------

export function MembersSettings() {
  const q = useMembers(useIsAdmin());
  return (
    <Section title="Members">
      {q.isPending ? (
        <LoadingState minHeight={160} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : q.data.length === 0 ? (
        <EmptyState title="No members" />
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-sm">
            <caption className="sr-only">Workspace members</caption>
            <thead className="border-b bg-surface text-left text-xs text-muted-foreground">
              <tr>
                <th scope="col" className="h-8 px-3 font-medium">
                  Email
                </th>
                <th scope="col" className="h-8 px-3 font-medium">
                  Role
                </th>
                <th scope="col" className="hidden h-8 px-3 font-medium sm:table-cell">
                  Joined
                </th>
              </tr>
            </thead>
            <tbody>
              {q.data.map((m) => (
                <tr key={m.user_id} className="border-b last:border-0">
                  <td className="px-3 py-2 break-all">{m.email}</td>
                  <td className="px-3 py-2 capitalize">{m.role}</td>
                  <td className="tabular hidden px-3 py-2 font-mono text-xs text-muted-foreground sm:table-cell">{formatDateTime(m.joined_at)}</td>
                </tr>
              ))}
            </tbody>
          </table>
          <p className="border-t px-3 py-2 text-xs text-muted-foreground">
            Roles: viewers read telemetry; developers also manage alert rules; admins manage keys and settings; the owner also sets quotas.
          </p>
        </div>
      )}
    </Section>
  );
}
