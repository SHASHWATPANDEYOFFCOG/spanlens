"use client";

import { BellRing, CircleCheck, Clock, KeyRound, Pencil, Plus, Send, Trash2, Waypoints } from "lucide-react";
import Link from "next/link";
import { useMemo, useState } from "react";
import { CopyIcon } from "@/components/attribute-table";
import { useSession } from "@/components/auth/session-provider";
import { columnHelper, DataTable } from "@/components/data-table";
import { Drawer } from "@/components/drawer";
import { Field, Select } from "@/components/form";
import { PageContainer, PageHeader, Section } from "@/components/layout";
import { EmptyState, ErrorState, LoadingState } from "@/components/states";
import { Button } from "@/components/ui/button";
import { formatAgo, formatDateTime, shortId } from "@/lib/format";
import { cn } from "@/lib/utils";
import {
  describeRule,
  formatValue,
  useAlertEvents,
  useAlertRules,
  useCreateRule,
  useDeleteRule,
  useTestRule,
  useUpdateRule,
  type AlertEvent,
  type AlertKind,
  type AlertRule,
  type AlertState,
  type RuleSpec,
} from "./api";
import { RuleEditor } from "./rule-editor";

const STATE_STYLE: Record<AlertState, { label: string; icon: typeof BellRing; className: string }> = {
  ok: { label: "OK", icon: CircleCheck, className: "text-success" },
  pending: { label: "Pending", icon: Clock, className: "text-warning" },
  firing: { label: "Firing", icon: BellRing, className: "text-destructive" },
};

export function StateBadge({ state }: { state: AlertState }) {
  const s = STATE_STYLE[state];
  return (
    <span className={cn("inline-flex items-center gap-1 text-xs font-medium", s.className)}>
      <s.icon aria-hidden className="size-3.5" />
      {s.label}
    </span>
  );
}

const col = columnHelper<AlertRule>();

type Panel = { kind: "create" } | { kind: "edit"; rule: AlertRule } | { kind: "test"; rule: AlertRule } | null;

/** The signing secret, shown once after creation or rotation. */
function SecretOnce({ secret, onDone }: { secret: string; onDone: () => void }) {
  return (
    <Section title="Save this signing secret now" bodyClassName="flex flex-col gap-3 p-3">
      <p className="text-sm text-foreground-secondary">
        Your receiver uses it to verify the <code className="font-mono text-xs">webhook-signature</code> header (Standard Webhooks, HMAC-SHA256). It is stored
        encrypted and will not be shown again. If you lose it, rotate it from the rule&apos;s editor.
      </p>
      <div className="flex items-center gap-2 rounded-md border bg-surface px-3 py-2">
        <code className="min-w-0 flex-1 font-mono text-xs break-all">{secret}</code>
        <CopyIcon text={secret} label="Copy signing secret" />
      </div>
      <div>
        <Button size="sm" onClick={onDone}>
          I have saved it
        </Button>
      </div>
    </Section>
  );
}

export function AlertsView() {
  const { session } = useSession();
  const canEdit = session?.role !== "viewer";
  const rules = useAlertRules(canEdit);
  const [panel, setPanel] = useState<Panel>(null);
  const [secret, setSecret] = useState<string | null>(null);
  const [historyRule, setHistoryRule] = useState("");
  const create = useCreateRule();
  const update = useUpdateRule();
  const now = rules.dataUpdatedAt;

  const close = () => {
    setPanel(null);
    create.reset();
    update.reset();
  };

  const columns = useMemo(
    () =>
      col.columns([
        col.accessor((r) => r.state.state, {
          id: "state",
          header: "State",
          sortFn: "alphanumeric",
          meta: { width: "w-24", hideOnMobile: true },
          cell: (c) => (
            <span className="flex flex-col">
              <StateBadge state={c.getValue()} />
              {c.row.original.state.state !== "ok" && now > 0 && (
                <span className="text-xs text-muted-foreground">for {formatAgo(c.row.original.state.since, now).replace(" ago", "")}</span>
              )}
            </span>
          ),
        }),
        col.accessor("name", {
          header: "Rule",
          sortFn: "alphanumeric",
          cell: (c) => (
            <span className="flex min-w-0 flex-col">
              <span className="flex flex-wrap items-center gap-x-2">
                {/* Wraps instead of truncating: a table cell cannot shrink below unbreakable text. */}
                <span className="font-medium break-words">{c.getValue()}</span>
                {!c.row.original.enabled && <span className="rounded-sm bg-muted px-1.5 text-xs text-muted-foreground">Disabled</span>}
              </span>
              <span className="text-xs text-muted-foreground">{describeRule(c.row.original)}</span>
              {/* The State column is hidden below md; show the state here instead. */}
              <span className="mt-0.5 md:hidden">
                <StateBadge state={c.row.original.state.state} />
              </span>
            </span>
          ),
        }),
        col.accessor((r) => r.state.last_value ?? -1, {
          id: "value",
          header: "Last value",
          sortFn: "basic",
          meta: { numeric: true, hideOnMobile: true },
          cell: (c) => {
            const r = c.row.original;
            if (!r.state.last_evaluated_at) return <span className="text-muted-foreground">Not evaluated yet</span>;
            return r.state.last_value == null ? <span className="text-muted-foreground">No data</span> : formatValue(r.kind, r.state.last_value);
          },
        }),
        col.display({
          id: "actions",
          header: () => <span className="sr-only">Actions</span>,
          meta: { width: "w-px" },
          cell: (c) => <RuleActions rule={c.row.original} onEdit={() => setPanel({ kind: "edit", rule: c.row.original })} onTest={() => setPanel({ kind: "test", rule: c.row.original })} />,
        }),
      ]),
    [now],
  );

  const submit = (spec: RuleSpec) => {
    if (panel?.kind === "edit") {
      const { webhook_url, ...rest } = spec;
      update.mutate({ id: panel.rule.id, patch: webhook_url ? spec : rest }, { onSuccess: close });
    } else {
      create.mutate(spec, {
        onSuccess: (r) => {
          close();
          setSecret(r.secret);
        },
      });
    }
  };

  const firing = rules.data?.filter((r) => r.state.state === "firing").length ?? 0;

  return (
    <PageContainer>
      <PageHeader
        title="Alerts"
        description="Threshold rules on error rate, p95 latency and log matches. Evaluated every 30 seconds; every state change is sent to the rule's webhook."
        actions={
          canEdit && (
            <Button size="sm" onClick={() => setPanel({ kind: "create" })}>
              <Plus aria-hidden />
              New rule
            </Button>
          )
        }
        meta={rules.data && rules.data.length > 0 ? <span>{firing === 0 ? "Nothing firing" : `${firing} firing`}</span> : undefined}
      />

      {secret && <SecretOnce secret={secret} onDone={() => setSecret(null)} />}

      <Section title="Rules">
        {!canEdit ? (
          <EmptyState title="Rules need the developer role" icon={BellRing}>
            Your role is viewer. You can read the history below; ask a developer or admin to create or change rules.
          </EmptyState>
        ) : rules.isPending ? (
          <LoadingState label="Loading rules" minHeight={160} />
        ) : rules.isError ? (
          <ErrorState error={rules.error} onRetry={() => void rules.refetch()} />
        ) : rules.data.length === 0 ? (
          <EmptyState
            title="No alert rules yet"
            icon={BellRing}
            action={
              <Button size="sm" onClick={() => setPanel({ kind: "create" })}>
                <Plus aria-hidden />
                New rule
              </Button>
            }
          >
            For example: fire when checkout&apos;s p95 latency stays above 800 ms for 5 minutes, and POST a signed notification with example traces to your webhook.
          </EmptyState>
        ) : (
          <DataTable data={rules.data} columns={columns} caption="Alert rules" rowKey={(r) => r.id} initialSort={[{ id: "state", desc: false }]} />
        )}
      </Section>

      <History ruleId={historyRule} setRuleId={setHistoryRule} rules={rules.data ?? []} />

      <Drawer
        open={panel?.kind === "create" || panel?.kind === "edit"}
        onOpenChange={(o) => !o && close()}
        title={panel?.kind === "edit" ? `Edit ${panel.rule.name}` : "New alert rule"}
        description="The preview uses the time range from the top bar."
      >
        {(panel?.kind === "create" || panel?.kind === "edit") && (
          <div className="flex flex-col gap-4 p-4">
            <RuleEditor
              key={panel.kind === "edit" ? panel.rule.id : "new"}
              initial={panel.kind === "edit" ? panel.rule : undefined}
              submitting={create.isPending || update.isPending}
              error={create.error ?? update.error}
              onSubmit={submit}
              onCancel={close}
            />
            {panel.kind === "edit" && (
              <RotateSecret
                rule={panel.rule}
                onRotated={(s) => {
                  close();
                  setSecret(s);
                }}
              />
            )}
          </div>
        )}
      </Drawer>

      <Drawer open={panel?.kind === "test"} onOpenChange={(o) => !o && close()} title={panel?.kind === "test" ? `Test ${panel.rule.name}` : "Test"}>
        {panel?.kind === "test" && <TestPanel rule={panel.rule} />}
      </Drawer>
    </PageContainer>
  );
}

function RuleActions({ rule, onEdit, onTest }: { rule: AlertRule; onEdit: () => void; onTest: () => void }) {
  const del = useDeleteRule();
  const [confirming, setConfirming] = useState(false);
  if (confirming) {
    return (
      <span className="flex items-center justify-end gap-1">
        <Button variant="destructive" size="xs" disabled={del.isPending} onClick={() => del.mutate(rule.id)}>
          {del.isPending ? "Deleting…" : "Delete rule"}
        </Button>
        <Button variant="ghost" size="xs" onClick={() => setConfirming(false)}>
          Cancel
        </Button>
        {del.error && <span className="text-xs text-destructive">{del.error.message}</span>}
      </span>
    );
  }
  return (
    <span className="flex items-center justify-end gap-1">
      <Button variant="ghost" size="xs" onClick={onTest} aria-label={`Test ${rule.name}`}>
        <Send aria-hidden />
        <span className="hidden lg:inline">Test</span>
      </Button>
      <Button variant="ghost" size="xs" onClick={onEdit} aria-label={`Edit ${rule.name}`}>
        <Pencil aria-hidden />
        <span className="hidden lg:inline">Edit</span>
      </Button>
      <Button variant="ghost" size="xs" onClick={() => setConfirming(true)} aria-label={`Delete ${rule.name}`}>
        <Trash2 aria-hidden />
      </Button>
    </span>
  );
}

function RotateSecret({ rule, onRotated }: { rule: AlertRule; onRotated: (secret: string) => void }) {
  const rotate = useUpdateRule();
  const [confirming, setConfirming] = useState(false);
  return (
    <div className="flex flex-col gap-2 border-t pt-4">
      <h3 className="text-sm font-medium">Signing secret</h3>
      <p className="text-xs text-muted-foreground">Rotating replaces the secret immediately; notifications signed with the old one stop verifying.</p>
      <div className="flex items-center gap-2">
        {confirming ? (
          <>
            <Button
              variant="destructive"
              size="sm"
              disabled={rotate.isPending}
              onClick={() => rotate.mutate({ id: rule.id, patch: { rotate_secret: true } }, { onSuccess: (r) => r.secret && onRotated(r.secret) })}
            >
              {rotate.isPending ? "Rotating…" : "Rotate now"}
            </Button>
            <Button variant="ghost" size="sm" onClick={() => setConfirming(false)}>
              Cancel
            </Button>
          </>
        ) : (
          <Button variant="outline" size="sm" onClick={() => setConfirming(true)}>
            <KeyRound aria-hidden />
            Rotate secret
          </Button>
        )}
      </div>
      {rotate.error && <ErrorState error={rotate.error} />}
    </div>
  );
}

function TestPanel({ rule }: { rule: AlertRule }) {
  const measure = useTestRule();
  const send = useTestRule();
  const res = send.data ?? measure.data;
  return (
    <div className="flex flex-col gap-4 p-4">
      <p className="text-sm text-foreground-secondary">{describeRule(rule)}</p>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" variant="outline" disabled={measure.isPending} onClick={() => measure.mutate({ id: rule.id, send: false })}>
          {measure.isPending ? "Measuring…" : "Measure now"}
        </Button>
        <Button size="sm" disabled={send.isPending} onClick={() => send.mutate({ id: rule.id, send: true })}>
          <Send aria-hidden />
          {send.isPending ? "Sending…" : "Send test notification"}
        </Button>
      </div>
      <p className="text-xs text-muted-foreground">Testing never changes the rule&apos;s state. A test notification has type alert.test.</p>
      {(measure.error || send.error) && <ErrorState error={measure.error ?? send.error} />}
      {res && (
        <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-sm">
          <dt className="text-muted-foreground">Value now</dt>
          <dd>{res.value == null ? "No data in the window" : formatValue(rule.kind, res.value)}</dd>
          <dt className="text-muted-foreground">Condition</dt>
          <dd className={res.breached ? "text-destructive" : "text-success"}>{res.breached ? "Breached" : "Not breached"}</dd>
          {res.delivery && (
            <>
              <dt className="text-muted-foreground">Delivery</dt>
              <dd className={res.delivery.ok ? "text-success" : "text-destructive"}>
                {res.delivery.ok ? `Delivered (HTTP ${res.delivery.status_code})` : `Failed: ${res.delivery.error}`}
              </dd>
            </>
          )}
        </dl>
      )}
      {res && (
        <div className="flex flex-col gap-1">
          <h3 className="text-sm font-medium">Notification body</h3>
          <pre className="max-h-80 overflow-auto rounded-md border bg-surface p-3 font-mono text-xs">{JSON.stringify(res.notification, null, 2)}</pre>
        </div>
      )}
    </div>
  );
}

function History({ ruleId, setRuleId, rules }: { ruleId: string; setRuleId: (id: string) => void; rules: AlertRule[] }) {
  const events = useAlertEvents(ruleId);
  const kinds = useMemo(() => new Map(rules.map((r) => [r.id, r.kind])), [rules]);
  const all = events.data?.pages.flatMap((p) => p.alert_events) ?? [];
  return (
    <Section
      title="History"
      actions={
        rules.length > 0 && (
          <Field label="Rule" htmlFor="history-rule" className="flex-row items-center gap-2">
            <Select id="history-rule" value={ruleId} onChange={(e) => setRuleId(e.target.value)} className="w-48">
              <option value="">All rules</option>
              {rules.map((r) => (
                <option key={r.id} value={r.id}>
                  {r.name}
                </option>
              ))}
            </Select>
          </Field>
        )
      }
    >
      {events.isPending ? (
        <LoadingState label="Loading history" minHeight={120} />
      ) : events.isError ? (
        <ErrorState error={events.error} onRetry={() => void events.refetch()} />
      ) : all.length === 0 ? (
        <EmptyState title="No state changes yet" icon={Clock}>
          Each time a rule moves between OK, pending and firing it is recorded here with example traces and the webhook delivery result.
        </EmptyState>
      ) : (
        <>
          <ol aria-label="State changes" className="divide-y">
            {all.map((e) => (
              <EventRow key={e.id} e={e} kind={kinds.get(e.rule_id)} />
            ))}
          </ol>
          {events.hasNextPage && (
            <div className="border-t p-2 text-center">
              <Button variant="ghost" size="sm" disabled={events.isFetchingNextPage} onClick={() => void events.fetchNextPage()}>
                {events.isFetchingNextPage ? "Loading…" : "Load older"}
              </Button>
            </div>
          )}
        </>
      )}
    </Section>
  );
}

function EventRow({ e, kind }: { e: AlertEvent; kind?: AlertKind }) {
  const d = e.deliveries[0];
  return (
    // One grid for every row so columns line up: stacked areas below xl, one line at xl.
    <li className="grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1 px-3 py-2 text-sm [grid-template-areas:'name_name_state'_'time_value_deliv'_'traces_traces_traces'] xl:grid-cols-[8.5rem_minmax(0,1fr)_10rem_5rem_15rem_10rem] xl:[grid-template-areas:'time_name_state_value_traces_deliv']">
      <time dateTime={e.at} className="tabular font-mono text-xs text-muted-foreground [grid-area:time]">
        {formatDateTime(e.at)}
      </time>
      <span className="min-w-0 font-medium break-words [grid-area:name] xl:truncate">{e.rule_name}</span>
      <span className="flex items-center gap-1.5 justify-self-end [grid-area:state] xl:justify-self-start">
        <StateBadge state={e.from_state} />
        <span aria-hidden className="text-muted-foreground">
          →
        </span>
        <span className="sr-only">to</span>
        <StateBadge state={e.to_state} />
      </span>
      <span className="tabular font-mono text-xs [grid-area:value] xl:text-right">{e.value == null ? "No data" : kind ? formatValue(kind, e.value) : e.value}</span>
      <span className="flex flex-wrap gap-x-3 gap-y-1 [grid-area:traces] empty:hidden">
        {e.example_trace_ids.map((t) => (
          <Link key={t} href={`/traces/${t}`} className="inline-flex items-center gap-1 font-mono text-xs text-primary hover:underline">
            <Waypoints aria-hidden className="size-3" />
            {shortId(t)}
            <span className="sr-only">Open example trace {t}</span>
          </Link>
        ))}
      </span>
      <span className="text-right text-xs [grid-area:deliv]">
        {!d ? (
          <span className="text-muted-foreground">No notification</span>
        ) : d.status === "delivered" ? (
          <span className="text-success">Delivered</span>
        ) : d.status === "failed" ? (
          <span className="text-destructive" title={d.last_error ?? undefined}>
            Failed after {d.attempts} attempts
          </span>
        ) : (
          <span className="text-warning" title={d.last_error ?? undefined}>
            {d.attempts === 0 ? "Sending" : `Retrying (${d.attempts} failed)`}
          </span>
        )}
      </span>
    </li>
  );
}
