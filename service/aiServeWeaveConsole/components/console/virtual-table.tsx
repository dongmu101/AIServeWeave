"use client";

import { useRef, type ReactNode } from "react";
import type { ReactTable, RowData, TableFeatures, TableState } from "@tanstack/react-table";
import { useVirtualizer } from "@tanstack/react-virtual";

const ROW_HEIGHT = 40;

/** Fill the space between the filters and pager. The header scrolls horizontally
 * with the rows, while only the virtualized body scrolls vertically.
 * 占用筛选区与分页之间的剩余空间。表头跟随行横向滚动，只有虚拟列表纵向滚动。 */
export function VirtualTable<
  TFeatures extends TableFeatures,
  TData extends RowData,
  TSelected = TableState<TFeatures>,
>({
  table, grid, minWidth, label, listLabel, emptyMessage,
}: {
  table: ReactTable<TFeatures, TData, TSelected>;
  grid: string;
  minWidth: string;
  label: string;
  listLabel: string;
  emptyMessage: ReactNode;
}) {
  const rows = table.getRowModel().rows;
  const scrollRef = useRef<HTMLDivElement>(null);
  // The virtualizer maintains its own live scroll subscription.
  // eslint-disable-next-line react-hooks/incompatible-library
  const virtualizer = useVirtualizer({
    count: rows.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => ROW_HEIGHT,
    getItemKey: (index) => rows[index]?.id ?? index,
    overscan: 12,
  });

  return (
    <div className="@container min-h-48 flex-1 overflow-x-auto rounded-xl border bg-card" role="table" aria-label={label}>
      <div className="flex h-full flex-col" style={{ minWidth }}>
        {table.getHeaderGroups().map((group) => (
          <div
            key={group.id}
            role="row"
            className="grid shrink-0 gap-2 overflow-hidden border-b bg-muted/40 px-3 py-2 text-sm font-medium [scrollbar-gutter:stable]"
            style={{ gridTemplateColumns: grid }}
          >
            {group.headers.map((header) => (
              <div key={header.id} role="columnheader">
                {header.isPlaceholder ? null : <table.FlexRender header={header} />}
              </div>
            ))}
          </div>
        ))}
        {rows.length === 0 ? (
          <p className="sticky left-0 max-w-[100cqw] px-3 py-8 text-center text-sm text-muted-foreground">{emptyMessage}</p>
        ) : (
          <div
            ref={scrollRef}
            className="min-h-0 flex-1 overflow-y-auto [scrollbar-gutter:stable]"
            tabIndex={0}
            aria-label={listLabel}
          >
            <div className="relative" style={{ height: virtualizer.getTotalSize() }}>
              {virtualizer.getVirtualItems().map((item) => {
                const row = rows[item.index];
                if (!row) return null;
                return (
                  <div
                    key={row.id}
                    role="row"
                    data-index={item.index}
                    className="absolute inset-x-0 grid items-center gap-2 border-b px-3 text-sm"
                    style={{
                      minHeight: ROW_HEIGHT,
                      transform: `translateY(${item.start}px)`,
                      gridTemplateColumns: grid,
                    }}
                  >
                    {row.getAllCells().map((cell) => (
                      <div key={cell.id} role="cell" className="min-w-0 truncate">
                        <table.FlexRender cell={cell} />
                      </div>
                    ))}
                  </div>
                );
              })}
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
