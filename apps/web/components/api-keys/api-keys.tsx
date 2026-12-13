"use client";

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, Copy, KeyRound, Plus } from "lucide-react";
import { useState } from "react";
import { useSession } from "@/components/auth/session-provider";
import { EmptyState, ErrorState, LoadingState } from "@/components/states";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api, ApiError } from "@/lib/api";

export interface ApiKey {
  id: string;
  name: string;
  kind: "ingest" | "query";
  prefix: string;
  created_by: string | null;
  created_at: string;
  last_used_at: string | null;
  revoked_at: string | null;
}

interface CreatedKey {
  api_key: ApiKey;
  secret: string;
}

export const INGEST_URL = (process.env.NEXT_PUBLIC_INGEST_URL ?? "http://localhost:4318").replace(/\/$/, "");

const dateFmt = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" });
const fmt = (iso: string | null) => (iso ? dateFmt.format(new Date(iso)) : "Never");

function CopyButton({ text, label }: { text: string; label: string }) {
  const [copied, setCopied] = useState(false);
  const [failed, setFailed] = useState(false);
  return (
    <Button
      variant="outline"
      size="sm"
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(text);
          setCopied(true);
          setFailed(false);
          setTimeout(() => setCopied(false), 2000);
        } catch {
          setFailed(true);
        }
      }}
    >
      {copied ? <Check aria-hidden /> : <Copy aria-hidden />}
      {copied ? "Copied" : failed ? "Copy failed, select the text" : label}
    </Button>
  );
}

function OtlpSnippet({ secret }: { secret?: string }) {
  const text = `OTEL_EXPORTER_OTLP_ENDPOINT=${INGEST_URL}\nOTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer ${secret ?? "sl_ingest_<prefix>_<secret>"}"`;
  return (
    <pre className="overflow-x-auto rounded-md border bg-surface p-3 font-mono text-xs leading-relaxed">{text}</pre>
  );
}

function NewKeySecret({ created, onDone }: { created: CreatedKey; onDone: () => void }) {
  return (
    <section aria-labelledby="new-key-title" className="flex flex-col gap-3 rounded-md border border-success/50 bg-success/5 p-4">
      <h2 id="new-key-title" className="font-medium">
        Key “{created.api_key.name}” created
      </h2>
      <p className="text-sm text-foreground-secondary">
        Copy it now. Spanlens stores only a hash, so this is the only time the full key is shown.
      </p>
      <div className="flex flex-wrap items-center gap-2">
        <code className="break-all rounded-md border bg-surface px-2 py-1 font-mono text-xs" data-testid="new-key-secret">
          {created.secret}
        </code>
        <CopyButton text={created.secret} label="Copy key" />
      </div>
      {created.api_key.kind === "ingest" && (
        <>
          <p className="text-sm text-foreground-secondary">Point an OpenTelemetry SDK or Collector at Spanlens:</p>
          <OtlpSnippet secret={created.secret} />
        </>
      )}
      <div>
        <Button size="sm" onClick={onDone}>
          I have saved the key
        </Button>
      </div>
    </section>
  );
}

function CreateKeyForm({ onCreated }: { onCreated: (k: CreatedKey) => void }) {
  const qc = useQueryClient();
  const [kind, setKind] = useState<"ingest" | "query">("ingest");
  const create = useMutation({
    mutationFn: (body: { name: string; kind: string }) => api<CreatedKey>("/api/v1/api-keys", { method: "POST", json: body }),
    onSuccess: (k) => {
      void qc.invalidateQueries({ queryKey: ["api-keys"] });
      onCreated(k);
    },
  });
  const err = create.error instanceof ApiError ? create.error : null;

  return (
    <form
      className="flex flex-wrap items-end gap-3"
      onSubmit={(e) => {
        e.preventDefault();
        const form = e.currentTarget;
        const name = String(new FormData(form).get("name") ?? "");
        create.mutate({ name, kind }, { onSuccess: () => form.reset() });
      }}
    >
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="key-name">Name</Label>
        <Input
          id="key-name"
          name="name"
          required
          maxLength={100}
          placeholder="checkout-prod"
          className="w-56"
          aria-invalid={err?.fieldError("name") ? true : undefined}
          aria-describedby={err?.fieldError("name") ? "key-name-error" : undefined}
        />
      </div>
      <fieldset className="flex flex-col gap-1.5">
        <legend className="mb-1.5 text-sm font-medium">Kind</legend>
        <div className="flex gap-1 rounded-md border p-0.5" role="radiogroup">
          {(["ingest", "query"] as const).map((k) => (
            <label
              key={k}
              className="cursor-pointer rounded-sm px-2.5 py-1 text-sm has-checked:bg-accent has-checked:text-accent-foreground has-focus-visible:outline-2 has-focus-visible:outline-ring"
            >
              <input type="radio" name="kind" value={k} checked={kind === k} onChange={() => setKind(k)} className="sr-only" />
              {k === "ingest" ? "Ingest" : "Query"}
            </label>
          ))}
        </div>
      </fieldset>
      <Button type="submit" disabled={create.isPending}>
        <Plus aria-hidden />
        {create.isPending ? "Creating…" : "Create key"}
      </Button>
      <p className="basis-full text-xs text-muted-foreground">
        {kind === "ingest"
          ? "Ingest keys can only send telemetry. Use them in SDKs and Collectors."
          : "Query keys can read traces and logs through the API with viewer access."}
      </p>
      {err?.fieldError("name") && (
        <p id="key-name-error" className="basis-full text-xs text-destructive">
          Name {err.fieldError("name")}
        </p>
      )}
      {create.error && !err?.fieldErrors.length && (
        <div className="basis-full">
          <ErrorState error={create.error} />
        </div>
      )}
    </form>
  );
}

function KeyRow({ k, canRevoke }: { k: ApiKey; canRevoke: boolean }) {
  const qc = useQueryClient();
  const [confirming, setConfirming] = useState(false);
  const revoke = useMutation({
    mutationFn: () => api<void>(`/api/v1/api-keys/${encodeURIComponent(k.id)}`, { method: "DELETE" }),
    onSettled: () => qc.invalidateQueries({ queryKey: ["api-keys"] }),
  });
  const revoked = k.revoked_at !== null;

  return (
    <tr className="border-b last:border-0">
      <td className="py-2 pr-4 font-medium">{k.name}</td>
      <td className="py-2 pr-4">{k.kind}</td>
      <td className="py-2 pr-4 font-mono text-xs">
        sl_{k.kind}_{k.prefix}_…
      </td>
      <td className="py-2 pr-4 text-foreground-secondary">{fmt(k.created_at)}</td>
      <td className="py-2 pr-4 text-foreground-secondary">{fmt(k.last_used_at)}</td>
      <td className="py-2 pr-4">
        {revoked ? (
          <span className="text-muted-foreground">Revoked {fmt(k.revoked_at)}</span>
        ) : (
          <span className="text-success">Active</span>
        )}
      </td>
      <td className="py-2 text-right">
        {canRevoke && !revoked && (
          confirming ? (
            <span className="inline-flex items-center gap-2">
              <span className="text-xs text-foreground-secondary">Clients using it will be rejected.</span>
              <Button variant="destructive" size="sm" disabled={revoke.isPending} onClick={() => revoke.mutate()}>
                {revoke.isPending ? "Revoking…" : "Revoke"}
              </Button>
              <Button variant="ghost" size="sm" onClick={() => setConfirming(false)}>
                Cancel
              </Button>
            </span>
          ) : (
            <Button variant="ghost" size="sm" onClick={() => setConfirming(true)} aria-label={`Revoke key ${k.name}`}>
              Revoke
            </Button>
          )
        )}
        {revoke.error && <p className="mt-1 text-xs text-destructive">{revoke.error.message}</p>}
      </td>
    </tr>
  );
}

/** Lists, creates and revokes the workspace's API keys. Admins and owners only. */
export function ApiKeys() {
  const { session } = useSession();
  const isAdmin = session?.role === "admin" || session?.role === "owner";
  const [created, setCreated] = useState<CreatedKey | null>(null);
  const keys = useQuery({
    queryKey: ["api-keys"],
    queryFn: () => api<{ api_keys: ApiKey[] }>("/api/v1/api-keys").then((r) => r.api_keys),
    enabled: isAdmin,
  });

  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-6">
      <div>
        <h1 className="flex items-center gap-2 text-xl font-semibold">
          <KeyRound aria-hidden className="size-5" />
          API keys
        </h1>
        <p className="mt-1 text-sm text-foreground-secondary">
          Ingest keys send telemetry to Spanlens. Query keys read it through the API.
        </p>
      </div>

      {!isAdmin ? (
        <EmptyState title="Only admins can manage API keys">
          Your role in this workspace is {session?.role}. Ask an admin or the owner to create a key for you.
        </EmptyState>
      ) : (
        <>
          {created ? <NewKeySecret created={created} onDone={() => setCreated(null)} /> : <CreateKeyForm onCreated={setCreated} />}

          {keys.isPending ? (
            <LoadingState label="Loading API keys" />
          ) : keys.isError ? (
            <ErrorState error={keys.error} onRetry={() => void keys.refetch()} />
          ) : keys.data.length === 0 ? (
            <EmptyState title="No API keys yet">
              <p>Create an ingest key above, then configure your OpenTelemetry SDK or Collector with:</p>
              <div className="mt-2">
                <OtlpSnippet />
              </div>
              <p className="mt-2 text-xs text-muted-foreground">
                In this build the ingest service does not yet accept OTLP data. The receivers arrive in phase 2.
              </p>
            </EmptyState>
          ) : (
            <div className="overflow-x-auto rounded-md border">
              <table className="w-full text-sm">
                <caption className="sr-only">API keys in this workspace</caption>
                <thead className="border-b bg-surface text-left text-xs text-muted-foreground">
                  <tr>
                    <th scope="col" className="px-0 py-2 pr-4 pl-3 font-medium">Name</th>
                    <th scope="col" className="py-2 pr-4 font-medium">Kind</th>
                    <th scope="col" className="py-2 pr-4 font-medium">Key</th>
                    <th scope="col" className="py-2 pr-4 font-medium">Created</th>
                    <th scope="col" className="py-2 pr-4 font-medium">Last used</th>
                    <th scope="col" className="py-2 pr-4 font-medium">Status</th>
                    <th scope="col" className="py-2 pr-3"><span className="sr-only">Actions</span></th>
                  </tr>
                </thead>
                <tbody className="[&_td:first-child]:pl-3 [&_td:last-child]:pr-3">
                  {keys.data.map((k) => (
                    <KeyRow key={k.id} k={k} canRevoke={isAdmin} />
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
    </div>
  );
}
