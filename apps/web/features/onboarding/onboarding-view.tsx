"use client";

import { useQuery } from "@tanstack/react-query";
import { CheckCircle2, Loader2 } from "lucide-react";
import Link from "next/link";
import { Tabs } from "radix-ui";
import { useState } from "react";
import { CreateKeyForm, INGEST_URL, NewKeySecret, type CreatedKey } from "@/components/api-keys/api-keys";
import { CopyIcon } from "@/components/attribute-table";
import { useSession } from "@/components/auth/session-provider";
import { ServiceBadge } from "@/components/badges";
import { PageContainer, PageHeader, Section } from "@/components/layout";
import { ErrorState } from "@/components/states";
import { Button } from "@/components/ui/button";
import { api } from "@/lib/api";
import type { OnboardingStatus } from "@/lib/api-types";
import { formatAgo, formatCount } from "@/lib/format";

const KEY_PLACEHOLDER = "sl_ingest_<prefix>_<secret>";

function envBlock(key: string, service: string) {
  return [
    `OTEL_EXPORTER_OTLP_ENDPOINT=${INGEST_URL}`,
    `OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf`,
    `OTEL_EXPORTER_OTLP_HEADERS="Authorization=Bearer ${key}"`,
    `OTEL_SERVICE_NAME=${service}`,
  ].join("\n");
}

function snippets(key: string): { id: string; label: string; steps: { title: string; code: string }[] }[] {
  return [
    {
      id: "node",
      label: "Node.js",
      steps: [
        { title: "Install the SDK and automatic instrumentation", code: "npm install @opentelemetry/api @opentelemetry/auto-instrumentations-node" },
        { title: "Set the environment", code: `${envBlock(key, "my-node-service")}\nOTEL_LOGS_EXPORTER=otlp` },
        { title: "Start your app with the instrumentation loaded", code: "node --require @opentelemetry/auto-instrumentations-node/register app.js" },
      ],
    },
    {
      id: "python",
      label: "Python",
      steps: [
        { title: "Install the distro and OTLP exporter, then the instrumentations for your libraries", code: "pip install opentelemetry-distro opentelemetry-exporter-otlp\nopentelemetry-bootstrap -a install" },
        { title: "Set the environment", code: `${envBlock(key, "my-python-service")}\nOTEL_LOGS_EXPORTER=otlp\nOTEL_PYTHON_LOGGING_AUTO_INSTRUMENTATION_ENABLED=true` },
        { title: "Run your app under the instrumentation wrapper", code: "opentelemetry-instrument python app.py" },
      ],
    },
    {
      id: "go",
      label: "Go",
      steps: [
        { title: "Add the SDK and the OTLP/HTTP exporter", code: "go get go.opentelemetry.io/otel go.opentelemetry.io/otel/sdk go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp" },
        {
          title: "Create a tracer provider at startup (the exporter reads the OTEL_EXPORTER_OTLP_* variables)",
          code: `exp, err := otlptracehttp.New(ctx)
if err != nil {
\treturn err
}
tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exp))
defer tp.Shutdown(ctx)
otel.SetTracerProvider(tp)`,
        },
        { title: "Set the environment", code: envBlock(key, "my-go-service") },
      ],
    },
    {
      id: "collector",
      label: "Collector",
      steps: [
        {
          title: "Add an exporter to your OpenTelemetry Collector configuration and use it in the traces and logs pipelines",
          code: `exporters:
  otlphttp/spanlens:
    endpoint: ${INGEST_URL}
    headers:
      Authorization: "Bearer ${key}"
    compression: gzip

service:
  pipelines:
    traces:
      exporters: [otlphttp/spanlens]
    logs:
      exporters: [otlphttp/spanlens]`,
        },
      ],
    },
  ];
}

function Code({ code, label }: { code: string; label: string }) {
  return (
    <div className="relative">
      <pre className="overflow-x-auto rounded-md border bg-surface p-3 pr-10 font-mono text-xs leading-relaxed">{code}</pre>
      <span className="absolute inset-y-px right-px rounded-r-md bg-surface pt-1.5 pr-1.5 pl-1 shadow-[-8px_0_8px_var(--surface)]">
        <CopyIcon text={code} label={`Copy: ${label}`} />
      </span>
    </div>
  );
}

const tabClass =
  "h-9 border-b-2 border-transparent px-3 text-sm text-foreground-secondary outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring data-[state=active]:border-primary data-[state=active]:font-medium data-[state=active]:text-foreground";

export function OnboardingView() {
  const { session } = useSession();
  const isAdmin = session?.role === "admin" || session?.role === "owner";
  const [created, setCreated] = useState<CreatedKey | null>(null);
  const status = useQuery({
    queryKey: ["onboarding-status"],
    queryFn: ({ signal }) => api<OnboardingStatus>("/api/v1/onboarding/status", { signal }),
    // Poll until the first data arrives, then slow down.
    refetchInterval: (q) => (q.state.data?.received ? 30_000 : 3_000),
  });
  const key = created?.secret ?? KEY_PLACEHOLDER;
  const received = status.data?.received ?? false;

  return (
    <PageContainer className="max-w-4xl">
      <PageHeader title="Send telemetry" description="Spanlens speaks OTLP: point any OpenTelemetry SDK or Collector at it with three environment variables." />

      <Section title="Status" aria-live="polite">
        <div className="flex flex-col gap-2 p-4">
          {status.isError ? (
            <ErrorState error={status.error} onRetry={() => status.refetch()} />
          ) : received ? (
            <>
              <p className="flex items-center gap-2 font-medium text-success">
                <CheckCircle2 aria-hidden className="size-5" />
                Data is arriving
              </p>
              <p className="text-sm text-foreground-secondary">
                {status.data?.last_span_at ? `Last span ${formatAgo(status.data.last_span_at, status.dataUpdatedAt)}. ` : ""}
                {formatCount(status.data?.spans_last_hour ?? 0)} spans in the last hour.
              </p>
              {(status.data?.services?.length ?? 0) > 0 && (
                <p className="flex flex-wrap items-center gap-x-3 gap-y-1 text-sm">
                  {status.data!.services!.map((s) => (
                    <ServiceBadge key={s} service={s} />
                  ))}
                </p>
              )}
              <div className="mt-1 flex flex-wrap gap-2">
                <Button size="sm" asChild>
                  <Link href="/traces">Search traces</Link>
                </Button>
                <Button size="sm" variant="outline" asChild>
                  <Link href="/services">Service health</Link>
                </Button>
              </div>
            </>
          ) : (
            <p className="flex items-center gap-2 text-sm text-foreground-secondary">
              <Loader2 aria-hidden className="size-4 animate-spin" />
              Waiting for the first span or log. This updates every few seconds.
            </p>
          )}
        </div>
      </Section>

      <Section title="1. Create an ingest key">
        <div className="flex flex-col gap-3 p-4">
          {!isAdmin ? (
            <p className="text-sm text-foreground-secondary">Ask an admin of this workspace for an ingest key (your role is {session?.role}). Ingest keys can only send telemetry.</p>
          ) : created ? (
            <NewKeySecret created={created} onDone={() => setCreated(null)} />
          ) : (
            <CreateKeyForm onCreated={setCreated} />
          )}
        </div>
      </Section>

      <Section title="2. Configure your service">
        <Tabs.Root defaultValue="node">
          <Tabs.List aria-label="Language or agent" className="flex overflow-x-auto border-b px-2">
            {snippets(key).map((s) => (
              <Tabs.Trigger key={s.id} value={s.id} className={tabClass}>
                {s.label}
              </Tabs.Trigger>
            ))}
          </Tabs.List>
          {snippets(key).map((s) => (
            <Tabs.Content key={s.id} value={s.id} className="flex flex-col gap-4 p-4">
              {s.steps.map((step) => (
                <div key={step.title} className="flex flex-col gap-1.5">
                  <p className="text-sm">{step.title}</p>
                  <Code code={step.code} label={step.title} />
                </div>
              ))}
            </Tabs.Content>
          ))}
        </Tabs.Root>
        {!created && <p className="border-t px-4 py-2 text-xs text-muted-foreground">Replace {KEY_PLACEHOLDER} with your ingest key; the snippets fill it in when you create one above.</p>}
      </Section>

      <Section title="No app handy?">
        <div className="flex flex-col gap-2 p-4 text-sm text-foreground-secondary">
          <p>
            The repository bundles a three-service demo shop (Node.js, Go, Python) that sends real OpenTelemetry traces and logs through a Collector: run <code className="font-mono text-xs">make demo</code>. Or generate synthetic spans with the Collector project&apos;s{" "}
            <code className="font-mono text-xs">telemetrygen</code>:
          </p>
          <Code code={`telemetrygen traces --otlp-http --otlp-insecure --otlp-endpoint ${INGEST_URL.replace(/^https?:\/\//, "")} --otlp-header Authorization=\\"Bearer ${key}\\" --traces 20`} label="telemetrygen" />
        </div>
      </Section>
    </PageContainer>
  );
}
