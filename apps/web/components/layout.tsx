import { cn } from "@/lib/utils";

/**
 * Page layout primitives. Every signed-in page is
 * <PageContainer><PageHeader/>{sections}</PageContainer>, so widths, padding
 * and header alignment are identical across views.
 */

export function PageContainer({ className, ...props }: React.ComponentProps<"div">) {
  return <div className={cn("mx-auto flex w-full max-w-page flex-col gap-4 px-4 py-4 md:px-6", className)} {...props} />;
}

export function PageHeader({
  title,
  description,
  actions,
  meta,
}: {
  title: React.ReactNode;
  description?: React.ReactNode;
  actions?: React.ReactNode;
  meta?: React.ReactNode;
}) {
  return (
    <div className="flex flex-wrap items-start justify-between gap-x-4 gap-y-2">
      <div className="flex min-w-0 flex-col gap-1">
        <h1 className="truncate text-lg font-semibold tracking-tight">{title}</h1>
        {description && <p className="text-sm text-foreground-secondary">{description}</p>}
        {meta && <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-sm text-foreground-secondary">{meta}</div>}
      </div>
      {actions && <div className="flex shrink-0 flex-wrap items-center gap-2">{actions}</div>}
    </div>
  );
}

/** A bordered panel with an optional header row. */
export function Section({
  title,
  actions,
  className,
  bodyClassName,
  children,
  ...props
}: Omit<React.ComponentProps<"section">, "title"> & { title?: React.ReactNode; actions?: React.ReactNode; bodyClassName?: string }) {
  return (
    <section className={cn("flex min-w-0 flex-col rounded-md border bg-card", className)} {...props}>
      {(title || actions) && (
        <header className="flex h-10 shrink-0 items-center justify-between gap-2 border-b px-3">
          {title && <h2 className="truncate text-sm font-medium">{title}</h2>}
          {actions && <div className="flex items-center gap-2">{actions}</div>}
        </header>
      )}
      <div className={cn("min-w-0", bodyClassName)}>{children}</div>
    </section>
  );
}

/** A labelled value for metric strips (rate, error rate, p95 ...). */
export function Metric({ label, value, tone }: { label: string; value: React.ReactNode; tone?: "error" | "default" }) {
  return (
    <div className="flex min-w-0 flex-col gap-1 rounded-md border bg-card px-3 py-2">
      <span className="truncate text-xs text-muted-foreground">{label}</span>
      <span className={cn("tabular truncate text-md font-semibold", tone === "error" && "text-destructive")}>{value}</span>
    </div>
  );
}

/** A row of filter controls; children are form controls at control height. */
export function Toolbar({ className, ...props }: React.ComponentProps<"div">) {
  return <div className={cn("flex flex-wrap items-end gap-2", className)} {...props} />;
}
