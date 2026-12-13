"use client";

import {
  createColumnHelper,
  createSortedRowModel,
  rowSortingFeature,
  sortFn_alphanumeric,
  sortFn_basic,
  tableFeatures,
  useTable,
  type RowData,
  type SortingState,
} from "@tanstack/react-table";
import { ArrowDown, ArrowUp, ArrowUpDown } from "lucide-react";
import { useState } from "react";
import { cn } from "@/lib/utils";

/**
 * The one table used across views: sortable headers (keyboard operable,
 * announced with aria-sort), sticky header, tabular numbers, consistent
 * row height. Numeric columns set `meta.numeric` to right-align.
 */
export const sortableFeatures = tableFeatures({
  rowSortingFeature,
  sortedRowModel: createSortedRowModel(),
  sortFns: { alphanumeric: sortFn_alphanumeric, basic: sortFn_basic },
});
export type Features = typeof sortableFeatures;

export function columnHelper<T extends RowData>() {
  return createColumnHelper<Features, T>();
}

/** The column array type `columnHelper<T>().columns([...])` returns. */
export type TableColumns<T extends RowData> = ReturnType<ReturnType<typeof createColumnHelper<Features, T>>["columns"]>;

export interface ColumnMeta {
  numeric?: boolean;
  /** Tailwind width class, for predictable column widths. */
  width?: string;
  /** Hidden below the md breakpoint. */
  hideOnMobile?: boolean;
}

function meta(c: object): ColumnMeta {
  return (c as { meta?: ColumnMeta }).meta ?? {};
}

export function DataTable<T extends RowData>({
  data,
  columns,
  initialSort = [],
  caption,
  rowKey,
  rowClassName,
}: {
  data: T[];
  columns: TableColumns<T>;
  initialSort?: SortingState;
  caption: string;
  rowKey: (row: T) => string;
  rowClassName?: (row: T) => string | undefined;
}) {
  const [sorting, setSorting] = useState<SortingState>(initialSort);
  const table = useTable({
    features: sortableFeatures,
    columns,
    data,
    state: { sorting },
    onSortingChange: setSorting,
    getRowId: (row: T) => rowKey(row),
  });

  return (
    <div className="min-w-0 overflow-x-auto">
      <table className="w-full border-collapse text-sm">
        <caption className="sr-only">{caption}</caption>
        <thead className="sticky top-0 z-[1] bg-surface">
          {table.getHeaderGroups().map((group) => (
            <tr key={group.id} className="border-b">
              {group.headers.map((header) => {
                const m = meta(header.column.columnDef);
                const sorted = header.column.getIsSorted();
                const canSort = header.column.getCanSort();
                return (
                  <th
                    key={header.id}
                    scope="col"
                    aria-sort={sorted === "asc" ? "ascending" : sorted === "desc" ? "descending" : undefined}
                    className={cn("h-8 px-3 text-xs font-medium whitespace-nowrap text-muted-foreground", m.numeric ? "text-right" : "text-left", m.width, m.hideOnMobile && "hidden md:table-cell")}
                  >
                    {header.isPlaceholder ? null : canSort ? (
                      <button
                        type="button"
                        onClick={header.column.getToggleSortingHandler()}
                        className={cn("inline-flex items-center gap-1 rounded-sm outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring", m.numeric && "flex-row-reverse")}
                      >
                        <table.FlexRender header={header} />
                        {sorted === "asc" ? <ArrowUp aria-hidden className="size-3" /> : sorted === "desc" ? <ArrowDown aria-hidden className="size-3" /> : <ArrowUpDown aria-hidden className="size-3 opacity-40" />}
                      </button>
                    ) : (
                      <table.FlexRender header={header} />
                    )}
                  </th>
                );
              })}
            </tr>
          ))}
        </thead>
        <tbody>
          {table.getRowModel().rows.map((row) => (
            <tr key={row.id} className={cn("h-9 border-b transition-colors last:border-0 hover:bg-accent/40", rowClassName?.(row.original))}>
              {row.getAllCells().map((cell) => {
                const m = meta(cell.column.columnDef);
                return (
                  <td key={cell.id} className={cn("px-3 py-1 align-middle", m.numeric && "tabular text-right font-mono text-xs", m.width, m.hideOnMobile && "hidden md:table-cell")}>
                    <table.FlexRender cell={cell} />
                  </td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
