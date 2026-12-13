"use client";

import { ChevronDown, ChevronRight, Waypoints } from "lucide-react";
import Link from "next/link";
import { useState } from "react";
import { AttributeTable } from "@/components/attribute-table";
import { SeverityBadge, ServiceBadge } from "@/components/badges";
import type { LogRecord } from "@/lib/api-types";
import { formatTime, shortId } from "@/lib/format";
import { cn } from "@/lib/utils";

/** One log record in monospace; expands to show attributes. Used in the logs page and the span drawer. */
export function LogLine({
  log,
  hideTraceLink,
  fresh,
  className,
  as: Tag = "li",
}: {
  log: LogRecord;
  hideTraceLink?: boolean;
  fresh?: boolean;
  className?: string;
  /** "div" inside a virtualized list, whose positioned wrapper carries the listitem role. */
  as?: "li" | "div";
}) {
  const [open, setOpen] = useState(false);
  return (
    <Tag className={cn("border-b last:border-0", fresh && "animate-in fade-in-0 slide-in-from-top-1 duration-200", className)}>
      <div className="flex flex-wrap items-start gap-x-2 px-3 py-1 hover:bg-accent/40 md:flex-nowrap">
        <button
          type="button"
          aria-expanded={open}
          aria-label={open ? "Hide log details" : "Show log details"}
          onClick={() => setOpen((v) => !v)}
          className="inline-flex size-5 shrink-0 items-center justify-center rounded-sm text-muted-foreground hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
        >
          {open ? <ChevronDown aria-hidden className="size-3.5" /> : <ChevronRight aria-hidden className="size-3.5" />}
        </button>
        <time dateTime={log.timestamp} className="tabular shrink-0 font-mono text-xs leading-5 text-muted-foreground">
          {formatTime(log.timestamp)}
        </time>
        <SeverityBadge number={log.severity_number} text={log.severity_text} className="leading-5" />
        <ServiceBadge service={log.service_name} className="hidden h-5 w-32 shrink-0 text-xs md:inline-flex" />
        <p className={cn("order-last w-full min-w-0 flex-none pl-7 font-mono md:order-none md:w-auto md:flex-1 md:pl-0 text-xs leading-5 break-words whitespace-pre-wrap", !open && "line-clamp-2")}>{log.body}</p>
        {log.trace_id && !hideTraceLink && (
          <Link
            href={`/traces/${log.trace_id}${log.span_id ? `?span=${log.span_id}` : ""}`}
            className="ml-auto inline-flex shrink-0 items-center gap-1 rounded-sm px-1 font-mono md:ml-0 text-xs leading-5 text-primary hover:underline"
            title="Open trace"
          >
            <Waypoints aria-hidden className="size-3" />
            {shortId(log.trace_id)}
            <span className="sr-only">Open trace {log.trace_id}</span>
          </Link>
        )}
      </div>
      {open && (
        <div className="ml-8 border-l pb-2">
          <dl className="grid grid-cols-[auto_1fr] gap-x-4 px-4 pt-2 text-xs md:hidden">
            <dt className="text-muted-foreground">Service</dt>
            <dd>{log.service_name}</dd>
          </dl>
          {log.trace_id && (
            <dl className="grid grid-cols-[auto_1fr] gap-x-4 px-4 pt-2 font-mono text-xs">
              <dt className="font-sans text-muted-foreground">trace_id</dt>
              <dd className="break-all">{log.trace_id}</dd>
              {log.span_id && (
                <>
                  <dt className="font-sans text-muted-foreground">span_id</dt>
                  <dd>{log.span_id}</dd>
                </>
              )}
            </dl>
          )}
          <AttributeTable label="Log attributes" attributes={log.attributes} />
          <AttributeTable label="Resource attributes" attributes={log.resource_attributes} />
        </div>
      )}
    </Tag>
  );
}
