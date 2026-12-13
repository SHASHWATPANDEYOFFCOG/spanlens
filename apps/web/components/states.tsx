import { AlertTriangle, Inbox, Loader2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { ApiError } from "@/lib/api";

/** Shown while data loads. Announced to screen readers. */
export function LoadingState({ label = "Loading" }: { label?: string }) {
  return (
    <div role="status" aria-live="polite" className="flex items-center gap-2 p-6 text-sm text-muted-foreground">
      <Loader2 aria-hidden className="size-4 animate-spin" />
      {label}…
    </div>
  );
}

/** Shown when a request succeeded but returned nothing. Should teach the next step. */
export function EmptyState({ title, children }: { title: string; children?: React.ReactNode }) {
  return (
    <div className="flex flex-col items-start gap-2 rounded-md border border-dashed p-6">
      <div className="flex items-center gap-2 font-medium">
        <Inbox aria-hidden className="size-4 text-muted-foreground" />
        {title}
      </div>
      {children && <div className="text-sm text-foreground-secondary">{children}</div>}
    </div>
  );
}

/** Shown when a request failed. Includes the request ID for support. */
export function ErrorState({ error, onRetry }: { error: unknown; onRetry?: () => void }) {
  const api = error instanceof ApiError ? error : null;
  return (
    <div role="alert" className="flex flex-col items-start gap-2 rounded-md border border-destructive/40 bg-destructive/5 p-4">
      <div className="flex items-center gap-2 font-medium text-destructive">
        <AlertTriangle aria-hidden className="size-4" />
        {api?.title ?? "Something went wrong"}
      </div>
      <p className="text-sm text-foreground-secondary">{api?.detail ?? (error instanceof Error ? error.message : String(error))}</p>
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
