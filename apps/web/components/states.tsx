import { AlertTriangle, Inbox, Loader2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { ApiError } from "@/lib/api";
import { cn } from "@/lib/utils";

/**
 * Loading, empty and error states. Every view renders exactly one of these
 * or its content. `minHeight` lets a state reserve the space of the content
 * it replaces so the layout does not jump when data arrives.
 */

export function LoadingState({ label = "Loading", minHeight, className }: { label?: string; minHeight?: number; className?: string }) {
  return (
    <div
      role="status"
      aria-live="polite"
      style={minHeight ? { minHeight } : undefined}
      className={cn("flex items-center justify-center gap-2 p-6 text-sm text-muted-foreground", className)}
    >
      <Loader2 aria-hidden className="size-4 animate-spin" />
      {label}…
    </div>
  );
}

/** A successful request that returned nothing. Should teach the next step. */
export function EmptyState({
  title,
  children,
  action,
  icon: Icon = Inbox,
  minHeight,
  className,
}: {
  title: string;
  children?: React.ReactNode;
  action?: React.ReactNode;
  icon?: React.ComponentType<{ className?: string; "aria-hidden"?: boolean }>;
  minHeight?: number;
  className?: string;
}) {
  return (
    <div
      style={minHeight ? { minHeight } : undefined}
      className={cn("flex flex-col items-center justify-center gap-2 px-6 py-10 text-center", className)}
    >
      <Icon aria-hidden className="size-5 text-muted-foreground" />
      <p className="font-medium">{title}</p>
      {children && <div className="max-w-prose text-sm text-foreground-secondary">{children}</div>}
      {action && <div className="mt-2">{action}</div>}
    </div>
  );
}

/** A failed request, with the request ID for support and a hint for query limits. */
export function ErrorState({ error, onRetry, className }: { error: unknown; onRetry?: () => void; className?: string }) {
  const api = error instanceof ApiError ? error : null;
  const hint =
    api?.status === 422
      ? "Narrow the time range or add a filter, then try again."
      : api?.status === 503
        ? "A storage backend is unreachable. Retrying usually helps once it is back."
        : null;
  return (
    <div role="alert" className={cn("m-3 flex flex-col items-start gap-2 rounded-md border border-destructive/40 bg-destructive/5 p-4", className)}>
      <div className="flex items-center gap-2 font-medium text-destructive">
        <AlertTriangle aria-hidden className="size-4" />
        {api?.title ?? "Something went wrong"}
      </div>
      <p className="text-sm text-foreground-secondary">{api?.detail ?? (error instanceof Error ? error.message : String(error))}</p>
      {hint && <p className="text-sm text-foreground-secondary">{hint}</p>}
      {api?.requestId && (
        <p className="text-xs text-muted-foreground">
          Request ID <code className="font-mono">{api.requestId}</code>
        </p>
      )}
      {onRetry && (
        <Button variant="outline" size="sm" onClick={onRetry}>
          Try again
        </Button>
      )}
    </div>
  );
}
