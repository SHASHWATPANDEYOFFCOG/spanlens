"use client";

import { CalendarClock, RefreshCw } from "lucide-react";
import { usePathname, useRouter, useSearchParams } from "next/navigation";
import { Popover } from "radix-ui";
import { createContext, use, useCallback, useMemo, useState } from "react";
import { Button } from "@/components/ui/button";
import { Field, TextInput } from "@/components/form";
import { formatDateTime } from "@/lib/format";
import { MAX_RANGE_MS, parseRange, RELATIVE_RANGES, resolveRange, writeRange, type RangeSpec, type ResolvedRange } from "@/lib/time-range";

interface TimeRangeContext {
  range: ResolvedRange;
  /** Moves "now" for relative ranges to the current time; queries refetch because their keys change. */
  refresh: () => void;
  setRange: (spec: RangeSpec) => void;
}

const Ctx = createContext<TimeRangeContext | null>(null);

export function TimeRangeProvider({ children }: { children: React.ReactNode }) {
  const params = useSearchParams();
  const router = useRouter();
  const pathname = usePathname();
  const [anchor, setAnchor] = useState(() => Date.now());
  const spec = useMemo(() => parseRange(params), [params]);
  const range = useMemo(() => resolveRange(spec, anchor), [spec, anchor]);

  const refresh = useCallback(() => setAnchor(Date.now()), []);
  const setRange = useCallback(
    (next: RangeSpec) => {
      setAnchor(Date.now());
      const q = writeRange(new URLSearchParams(params.toString()), next).toString();
      router.replace(q ? `${pathname}?${q}` : pathname, { scroll: false });
    },
    [params, pathname, router],
  );
  const value = useMemo(() => ({ range, refresh, setRange }), [range, refresh, setRange]);
  return <Ctx value={value}>{children}</Ctx>;
}

export function useTimeRange(): TimeRangeContext {
  const v = use(Ctx);
  if (!v) throw new Error("useTimeRange outside TimeRangeProvider");
  return v;
}

/** `start` and `end` query parameters for the API. */
export function rangeParams(range: ResolvedRange): { start: string; end: string } {
  return { start: range.start.toISOString(), end: range.end.toISOString() };
}

function toLocalInput(d: Date): string {
  const off = d.getTimezoneOffset() * 60_000;
  return new Date(d.getTime() - off).toISOString().slice(0, 16);
}

/** Relative presets plus a custom absolute range. Lives in the top bar; URL-synced. */
export function TimeRangePicker() {
  const { range, refresh, setRange } = useTimeRange();
  const [open, setOpen] = useState(false);
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");
  const [error, setError] = useState<string | null>(null);
  const current = range.spec.kind === "relative" ? range.spec.key : "custom";

  function openChange(o: boolean) {
    if (o) {
      setFrom(toLocalInput(range.start));
      setTo(toLocalInput(range.end));
      setError(null);
    }
    setOpen(o);
  }

  function applyCustom(e: React.FormEvent) {
    e.preventDefault();
    const s = new Date(from).getTime();
    const t = new Date(to).getTime();
    if (!Number.isFinite(s) || !Number.isFinite(t)) return setError("Enter both times.");
    if (s >= t) return setError("The start must be before the end.");
    if (t - s > MAX_RANGE_MS) return setError("Ranges are limited to 7 days.");
    setRange({ kind: "absolute", start: s, end: t });
    setOpen(false);
  }

  return (
    <div className="flex items-center gap-1">
      <label htmlFor="time-range" className="sr-only">
        Time range
      </label>
      <Popover.Root open={open} onOpenChange={openChange}>
        <div className="flex h-control items-center rounded-md border bg-background">
          <select
            id="time-range"
            value={current}
            onChange={(e) => {
              if (e.target.value === "custom") openChange(true);
              else setRange({ kind: "relative", key: e.target.value as RangeSpec extends { key: infer K } ? K : never });
            }}
            className="h-full appearance-none rounded-l-md bg-transparent pr-2 pl-2.5 text-sm outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            {RELATIVE_RANGES.map((r) => (
              <option key={r.key} value={r.key}>
                {r.label}
              </option>
            ))}
            <option value="custom">{current === "custom" ? `${formatDateTime(range.start)} – ${formatDateTime(range.end)}` : "Custom range…"}</option>
          </select>
          <Popover.Trigger asChild>
            <Button variant="ghost" size="icon-sm" className="h-full rounded-l-none border-l" aria-label="Choose a custom time range">
              <CalendarClock aria-hidden />
            </Button>
          </Popover.Trigger>
        </div>
        <Popover.Portal>
          <Popover.Content align="end" sideOffset={4} collisionPadding={8} className="z-(--z-dropdown) w-72 rounded-md border bg-popover p-3 text-popover-foreground shadow-md">
            <form onSubmit={applyCustom} className="flex flex-col gap-3">
              <Field label="From" htmlFor="range-from">
                <TextInput id="range-from" type="datetime-local" value={from} onChange={(e) => setFrom(e.target.value)} />
              </Field>
              <Field label="To" htmlFor="range-to">
                <TextInput id="range-to" type="datetime-local" value={to} onChange={(e) => setTo(e.target.value)} />
              </Field>
              {error && (
                <p role="alert" className="text-sm text-destructive">
                  {error}
                </p>
              )}
              <Button type="submit" size="sm">
                Apply
              </Button>
            </form>
          </Popover.Content>
        </Popover.Portal>
      </Popover.Root>
      <Button
        variant="ghost"
        size="icon-sm"
        onClick={refresh}
        disabled={range.spec.kind === "absolute"}
        aria-label="Refresh: move the range to now"
        title={range.spec.kind === "absolute" ? "A custom range does not move" : "Refresh"}
      >
        <RefreshCw aria-hidden />
      </Button>
    </div>
  );
}
