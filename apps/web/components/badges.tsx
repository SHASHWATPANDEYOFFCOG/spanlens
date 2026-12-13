import { CircleAlert } from "lucide-react";
import { formatDuration, severityLevel, type SeverityLevel } from "@/lib/format";
import { serviceColorVar } from "@/lib/tokens";
import { cn } from "@/lib/utils";

/** A service name with its stable palette colour (the same in waterfall, map and charts). */
export function ServiceBadge({ service, className }: { service: string; className?: string }) {
  return (
    <span className={cn("inline-flex min-w-0 items-center gap-1.5", className)}>
      <span aria-hidden className="size-2 shrink-0 rounded-full" style={{ background: serviceColorVar(service || "unknown") }} />
      <span className="truncate">{service || <span className="text-muted-foreground">unknown</span>}</span>
    </span>
  );
}

/** Error marker. Shown only for errors; absence means no error. */
export function ErrorBadge({ label = "Error", className }: { label?: string; className?: string }) {
  return (
    <span className={cn("inline-flex items-center gap-1 rounded-sm bg-destructive/10 px-1.5 text-xs leading-5 font-medium text-destructive", className)}>
      <CircleAlert aria-hidden className="size-3" />
      {label}
    </span>
  );
}

const sevClass: Record<SeverityLevel, string> = {
  trace: "text-sev-trace",
  debug: "text-sev-debug",
  info: "text-sev-info",
  warn: "text-sev-warn",
  error: "text-sev-error",
  fatal: "text-sev-fatal",
};

export const sevFill: Record<SeverityLevel, string> = {
  trace: "var(--sev-trace)",
  debug: "var(--sev-debug)",
  info: "var(--sev-info)",
  warn: "var(--sev-warn)",
  error: "var(--sev-error)",
  fatal: "var(--sev-fatal)",
};

export function SeverityBadge({ number, text, className }: { number: number; text: string; className?: string }) {
  const level = severityLevel(number, text);
  return <span className={cn("inline-block w-12 shrink-0 font-mono text-xs font-medium uppercase", sevClass[level], className)}>{text || level}</span>;
}

/** A duration with automatic units and tabular figures. */
export function DurationText({ ms, className }: { ms: number; className?: string }) {
  return <span className={cn("tabular font-mono", className)}>{formatDuration(ms)}</span>;
}
