"use client";

import { useDeferredValue, useId, useState } from "react";
import { TimeSeriesChart } from "@/components/charts/time-series";
import { Field, Select, TextInput } from "@/components/form";
import { ErrorState, LoadingState } from "@/components/states";
import { useTimeRange } from "@/components/time-range";
import { Button } from "@/components/ui/button";
import { useLogHistogram } from "@/features/logs/api";
import { alignRED, useRED, useServices } from "@/features/services/api";
import { ApiError } from "@/lib/api";
import { formatCount, formatDuration, formatPercent } from "@/lib/format";
import type { ResolvedRange } from "@/lib/time-range";
import { COMPARATOR_LABEL, formatSeconds, KIND_LABEL, type AlertKind, type AlertRule, type Comparator, type RuleSpec } from "./api";

const WINDOWS = [60, 300, 600, 900, 1800, 3600, 21600, 86400];
const FORS = [0, 60, 120, 300, 600, 900, 1800, 3600];

export function blankSpec(): RuleSpec {
  return {
    name: "",
    kind: "p95_latency",
    service: "",
    span_name: "",
    log_query: "",
    comparator: "gt",
    threshold: 800,
    window_s: 300,
    for_s: 300,
    severity: "warning",
    webhook_url: "",
    enabled: true,
  };
}

/** Thresholds are typed in the unit people think in: percent for error rate. */
function toInput(kind: AlertKind, v: number): string {
  return kind === "error_rate" ? String(Math.round(v * 10000) / 100) : String(v);
}
function fromInput(kind: AlertKind, s: string): number {
  const n = Number(s);
  return kind === "error_rate" ? n / 100 : n;
}
const UNIT: Record<AlertKind, string> = { error_rate: "%", p95_latency: "ms", log_match_count: "lines" };

/**
 * Create or edit a rule. On edit, the webhook URL field starts empty and an
 * empty value keeps the stored URL, which the API only ever shows masked.
 */
export function RuleEditor({
  initial,
  submitting,
  error,
  onSubmit,
  onCancel,
}: {
  initial?: AlertRule;
  submitting: boolean;
  error: unknown;
  onSubmit: (spec: RuleSpec) => void;
  onCancel: () => void;
}) {
  const [spec, setSpec] = useState<RuleSpec>(() => (initial ? { ...initial, webhook_url: "" } : blankSpec()));
  const [threshold, setThreshold] = useState(() => toInput(spec.kind, spec.threshold));
  const services = useServices(useTimeRange().range);
  const id = useId();
  const set = <K extends keyof RuleSpec>(k: K, v: RuleSpec[K]) => setSpec((s) => ({ ...s, [k]: v }));
  const apiErr = error instanceof ApiError ? error : null;
  const fieldErr = (f: string) => apiErr?.fieldError(f);
  const isLog = spec.kind === "log_match_count";

  const submit = (e: React.FormEvent) => {
    e.preventDefault();
    onSubmit({
      ...spec,
      threshold: fromInput(spec.kind, threshold),
      span_name: isLog ? "" : spec.span_name,
      log_query: isLog ? spec.log_query : "",
    });
  };

  const errText = (f: string) =>
    fieldErr(f) ? (
      <p id={`${id}-${f}-err`} className="text-xs text-destructive">
        {fieldErr(f)}
      </p>
    ) : null;
  const invalid = (f: string) => (fieldErr(f) ? { "aria-invalid": true, "aria-describedby": `${id}-${f}-err` } : {});

  return (
    <form onSubmit={submit} className="flex flex-col gap-4">
      <Field label="Name" htmlFor={`${id}-name`}>
        <TextInput id={`${id}-name`} required maxLength={100} value={spec.name} onChange={(e) => set("name", e.target.value)} placeholder="Checkout p95 above 800 ms" {...invalid("name")} />
        {errText("name")}
      </Field>

      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="Measure" htmlFor={`${id}-kind`}>
          <Select
            id={`${id}-kind`}
            value={spec.kind}
            onChange={(e) => {
              const kind = e.target.value as AlertKind;
              const def = kind === "error_rate" ? 0.05 : kind === "p95_latency" ? 800 : 10;
              setSpec((s) => ({ ...s, kind, threshold: def }));
              setThreshold(toInput(kind, def));
            }}
          >
            {(Object.keys(KIND_LABEL) as AlertKind[]).map((k) => (
              <option key={k} value={k}>
                {KIND_LABEL[k]}
              </option>
            ))}
          </Select>
        </Field>
        <Field label={isLog ? "Service (optional)" : "Service"} htmlFor={`${id}-service`}>
          <TextInput
            id={`${id}-service`}
            list={`${id}-services`}
            required={!isLog}
            maxLength={256}
            value={spec.service}
            onChange={(e) => set("service", e.target.value)}
            placeholder={isLog ? "All services" : "checkout"}
            {...invalid("service")}
          />
          <datalist id={`${id}-services`}>
            {(services.data ?? []).map((s) => (
              <option key={s.service_name} value={s.service_name} />
            ))}
          </datalist>
          {errText("service")}
        </Field>
      </div>

      {isLog ? (
        <Field label="Log lines containing all of these words" htmlFor={`${id}-q`}>
          <TextInput id={`${id}-q`} required maxLength={200} value={spec.log_query} onChange={(e) => set("log_query", e.target.value)} placeholder="payment declined" {...invalid("log_query")} />
          {errText("log_query")}
        </Field>
      ) : (
        <Field label="Operation (optional)" htmlFor={`${id}-op`}>
          <TextInput id={`${id}-op`} maxLength={256} value={spec.span_name} onChange={(e) => set("span_name", e.target.value)} placeholder="All entry operations" {...invalid("span_name")} />
          {errText("span_name")}
        </Field>
      )}

      <div className="grid gap-3 sm:grid-cols-[auto_1fr]">
        <Field label="Condition" htmlFor={`${id}-cmp`}>
          <Select id={`${id}-cmp`} value={spec.comparator} onChange={(e) => set("comparator", e.target.value as Comparator)} className="w-24">
            {(Object.keys(COMPARATOR_LABEL) as Comparator[]).map((c) => (
              <option key={c} value={c}>
                {COMPARATOR_LABEL[c]}
              </option>
            ))}
          </Select>
        </Field>
        <Field label={`Threshold (${UNIT[spec.kind]})`} htmlFor={`${id}-threshold`}>
          <TextInput
            id={`${id}-threshold`}
            type="number"
            inputMode="decimal"
            required
            min={0}
            max={spec.kind === "error_rate" ? 100 : undefined}
            step="any"
            value={threshold}
            onChange={(e) => setThreshold(e.target.value)}
            {...invalid("threshold")}
          />
          {errText("threshold")}
        </Field>
      </div>

      <div className="grid gap-3 sm:grid-cols-3">
        <Field label="Measured over" htmlFor={`${id}-window`}>
          <Select id={`${id}-window`} value={spec.window_s} onChange={(e) => set("window_s", Number(e.target.value))}>
            {WINDOWS.map((w) => (
              <option key={w} value={w}>
                {formatSeconds(w)}
              </option>
            ))}
          </Select>
        </Field>
        <Field label="Fires after holding for" htmlFor={`${id}-for`}>
          <Select id={`${id}-for`} value={spec.for_s} onChange={(e) => set("for_s", Number(e.target.value))}>
            {FORS.map((f) => (
              <option key={f} value={f}>
                {f === 0 ? "Immediately" : formatSeconds(f)}
              </option>
            ))}
          </Select>
        </Field>
        <Field label="Severity" htmlFor={`${id}-sev`}>
          <Select id={`${id}-sev`} value={spec.severity} onChange={(e) => set("severity", e.target.value as RuleSpec["severity"])}>
            <option value="info">Info</option>
            <option value="warning">Warning</option>
            <option value="critical">Critical</option>
          </Select>
        </Field>
      </div>
      <p className="text-xs text-muted-foreground">
        A firing rule resolves after the value stays clear for one full window ({formatSeconds(spec.window_s)}), so a value hovering at the threshold does not
        flap.
      </p>

      <Field label="Webhook URL" htmlFor={`${id}-url`}>
        <TextInput
          id={`${id}-url`}
          type="url"
          required={!initial}
          maxLength={2048}
          value={spec.webhook_url}
          onChange={(e) => set("webhook_url", e.target.value)}
          placeholder={initial ? `Unchanged: ${initial.webhook_url}` : "https://hooks.example.com/spanlens"}
          {...invalid("webhook_url")}
        />
        {errText("webhook_url")}
        <p className="text-xs text-muted-foreground">
          Must be https and publicly reachable. Every state change is POSTed with Standard Webhooks signature headers.
          {initial && " Leave empty to keep the current URL."}
        </p>
      </Field>

      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={spec.enabled} onChange={(e) => set("enabled", e.target.checked)} className="size-4 accent-primary" />
        Enabled
      </label>

      <RulePreview spec={{ ...spec, threshold: fromInput(spec.kind, threshold) }} />

      {error != null && !apiErr?.fieldErrors.length ? <ErrorState error={error} /> : null}

      <div className="flex justify-end gap-2 border-t pt-4">
        <Button type="button" variant="ghost" size="sm" onClick={onCancel}>
          Cancel
        </Button>
        <Button type="submit" size="sm" disabled={submitting}>
          {submitting ? "Saving…" : initial ? "Save rule" : "Create rule"}
        </Button>
      </div>
    </form>
  );
}

/** The metric the rule measures over the selected time range, with the threshold drawn across it. */
function RulePreview({ spec }: { spec: RuleSpec }) {
  const { range } = useTimeRange();
  const deferred = useDeferredValue(spec);
  return (
    <section aria-label="Preview" className="rounded-md border bg-surface p-3">
      <h3 className="mb-2 text-sm font-medium">Preview · {range.label}</h3>
      {deferred.kind === "log_match_count" ? <LogPreview spec={deferred} range={range} /> : <SpanPreview spec={deferred} range={range} />}
    </section>
  );
}

function SpanPreview({ spec, range }: { spec: RuleSpec; range: ResolvedRange }) {
  const red = useRED(range, spec.service, spec.span_name, 90);
  if (!spec.service) return <p className="text-sm text-muted-foreground">Pick a service to preview its {KIND_LABEL[spec.kind].toLowerCase()}.</p>;
  if (red.isPending) return <LoadingState label="Loading preview" minHeight={180} />;
  if (red.isError) return <ErrorState error={red.error} />;
  const a = alignRED(red.data, range);
  const values = spec.kind === "error_rate" ? a.errorRate : a.p95;
  if (a.points === 0) return <p className="text-sm text-muted-foreground">No requests to {spec.service} in this range, so the rule would not fire.</p>;
  const fmt = spec.kind === "error_rate" ? formatPercent : formatDuration;
  const over = values.filter((v) => v != null && breaches(spec, v)).length;
  return (
    <TimeSeriesChart
      title={KIND_LABEL[spec.kind]}
      times={a.times}
      series={[
        { label: KIND_LABEL[spec.kind], color: "var(--primary)", values },
        { label: "Threshold", color: "var(--destructive)", values: values.map(() => spec.threshold), dash: true },
      ]}
      format={fmt}
      height={160}
      summary={`${over} of ${values.filter((v) => v != null).length} steps cross the threshold of ${fmt(spec.threshold)}.`}
    />
  );
}

function LogPreview({ spec, range }: { spec: RuleSpec; range: ResolvedRange }) {
  const hist = useLogHistogram({ q: spec.log_query, service: spec.service, severity_gte: "", trace_id: "" }, range);
  if (!spec.log_query.trim()) return <p className="text-sm text-muted-foreground">Enter the words to match to preview how often they appear.</p>;
  if (hist.isPending) return <LoadingState label="Loading preview" minHeight={180} />;
  if (hist.isError) return <ErrorState error={hist.error} />;
  const buckets = hist.data.buckets ?? [];
  const times = buckets.map((b) => Math.floor(new Date(b.time).getTime() / 1000));
  const counts = buckets.map((b) => Object.values(b.counts).reduce((s, n) => s + n, 0));
  const step = hist.data.step_seconds;
  return (
    <TimeSeriesChart
      title={`Matching lines per ${formatSeconds(step)}`}
      times={times}
      series={[{ label: "Matches", color: "var(--primary)", values: counts }]}
      format={formatCount}
      height={160}
      summary={`${formatCount(counts.reduce((s, n) => s + n, 0))} matching lines in this range. The rule counts over its ${formatSeconds(spec.window_s)} window, not per bar.`}
    />
  );
}

function breaches(s: RuleSpec, v: number): boolean {
  switch (s.comparator) {
    case "gt":
      return v > s.threshold;
    case "gte":
      return v >= s.threshold;
    case "lt":
      return v < s.threshold;
    case "lte":
      return v <= s.threshold;
  }
}
