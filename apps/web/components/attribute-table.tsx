"use client";

import { Check, Copy, Filter } from "lucide-react";
import { useMemo, useState } from "react";
import { Button } from "@/components/ui/button";
import { TextInput } from "@/components/form";
import type { Attributes } from "@/lib/api-types";

/**
 * Key/value attributes with search, copy and an optional "filter by this"
 * action (used to add an `attr.<key>=<value>` trace search filter).
 */
export function AttributeTable({
  attributes,
  onFilter,
  label,
}: {
  attributes: Attributes | null | undefined;
  onFilter?: (key: string, value: string) => void;
  label: string;
}) {
  const [q, setQ] = useState("");
  const rows = useMemo(() => {
    const all = Object.entries(attributes ?? {}).sort(([a], [b]) => a.localeCompare(b));
    const needle = q.trim().toLowerCase();
    return needle ? all.filter(([k, v]) => k.toLowerCase().includes(needle) || v.toLowerCase().includes(needle)) : all;
  }, [attributes, q]);
  const total = Object.keys(attributes ?? {}).length;

  if (total === 0) return <p className="px-4 py-3 text-sm text-muted-foreground">No {label.toLowerCase()}.</p>;

  return (
    <div className="flex flex-col gap-2 px-4 py-3">
      {total > 8 && <TextInput type="search" placeholder={`Search ${total} ${label.toLowerCase()}`} aria-label={`Search ${label.toLowerCase()}`} value={q} onChange={(e) => setQ(e.target.value)} />}
      <table className="w-full table-fixed text-sm">
        <caption className="sr-only">{label}</caption>
        <tbody>
          {rows.map(([k, v]) => (
            <tr key={k} className="group border-b last:border-0 align-top">
              <th scope="row" className="w-2/5 py-1.5 pr-3 text-left font-mono text-xs font-normal break-all text-foreground-secondary">
                {k}
              </th>
              <td className="py-1.5 font-mono text-xs break-all whitespace-pre-wrap">{v}</td>
              <td className="w-16 py-0.5 text-right">
                <span className="inline-flex opacity-60 group-focus-within:opacity-100 group-hover:opacity-100">
                  <CopyIcon text={v} label={`Copy value of ${k}`} />
                  {onFilter && (
                    <Button variant="ghost" size="icon-xs" aria-label={`Filter traces by ${k}=${v}`} title="Filter by this" onClick={() => onFilter(k, v)}>
                      <Filter aria-hidden />
                    </Button>
                  )}
                </span>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      {rows.length === 0 && <p className="text-sm text-muted-foreground">No attribute matches “{q}”.</p>}
    </div>
  );
}

export function CopyIcon({ text, label }: { text: string; label: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <Button
      variant="ghost"
      size="icon-xs"
      aria-label={label}
      title={copied ? "Copied" : "Copy"}
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(text);
          setCopied(true);
          setTimeout(() => setCopied(false), 1500);
        } catch {
          // Clipboard can be blocked; the value stays selectable.
        }
      }}
    >
      {copied ? <Check aria-hidden /> : <Copy aria-hidden />}
    </Button>
  );
}
