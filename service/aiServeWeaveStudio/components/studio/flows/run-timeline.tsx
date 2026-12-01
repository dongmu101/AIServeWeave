"use client";

import * as React from "react";
import { cn } from "cn";

import { duration } from "@/lib/studio/flow-run";
import { timeline } from "@/lib/studio/flow-trace";
import type { RunStep } from "@/lib/studio/flows";

/**
 * RunTimeline is a run's waterfall: one bar per node from where it started to
 * where it finished, so nodes that ran side by side overlap. A node taken
 * over from an earlier run, or skipped, is a mark rather than a bar. Clicking
 * a row selects the node on the canvas.
 *
 * RunTimeline 是运行的瀑布图：每个节点一条，从开始到结束，并行运行的节点因此相互重叠。沿用自
 * 更早运行或被跳过的节点显示为标记而不是条形。点击一行会在画布上选中该节点。
 */

const BAR_TONE: Record<string, string> = {
  running: "bg-sky-500 animate-pulse",
  succeeded: "bg-emerald-500",
  failed: "bg-destructive",
  canceled: "bg-muted-foreground/50",
  skipped: "bg-muted-foreground/30",
};

export function RunTimeline({ steps, running, now, selected, label, onSelect }: {
  steps: RunStep[];
  /** node id → when it started, for the nodes still running / 仍在运行的节点 → 开始时间 */
  running: Record<string, string>;
  now: number;
  selected: string | null;
  label: (id: string) => string;
  onSelect: (id: string) => void;
}) {
  const { rows, span } = React.useMemo(() => timeline(steps, running, now), [steps, running, now]);
  if (rows.length === 0) return null;
  return (
    <section className="grid gap-2" aria-label="时间线">
      <div className="flex items-baseline justify-between">
        <p className="font-medium">时间线</p>
        <span className="text-[11px] text-muted-foreground">共 {duration(new Date(0).toISOString(), new Date(span).toISOString()) || "不到 1 秒"}</span>
      </div>
      <ul className="grid gap-0.5">
        {rows.map((row) => {
          const left = (row.offset / span) * 100;
          const width = Math.max((row.length / span) * 100, 0.8);
          const mark = row.reused || row.status === "skipped";
          const took = row.length > 0 ? duration(new Date(0).toISOString(), new Date(row.length).toISOString()) || `${row.length} ms` : "";
          const detail = [row.reused ? "沿用" : row.status === "skipped" ? "已跳过" : took, row.model, row.tokens > 0 ? `${row.tokens} tokens` : ""].filter(Boolean).join(" · ");
          return (
            <li key={row.nodeId}>
              <button type="button" onClick={() => onSelect(row.nodeId)} title={detail}
                className={cn("grid w-full grid-cols-[7rem_1fr] items-center gap-2 rounded px-1 py-0.5 text-left text-[11px] hover:bg-muted", selected === row.nodeId && "bg-muted")}>
                <span className="truncate">{label(row.nodeId)}</span>
                <span className="relative h-4">
                  {mark ? (
                    <span className={cn("absolute top-1/2 size-2 -translate-x-1/2 -translate-y-1/2 rotate-45 border", row.reused ? "border-emerald-500" : "border-muted-foreground/50")} style={{ left: `${left}%` }} />
                  ) : (
                    <span className={cn("absolute top-1 h-2 rounded-full", BAR_TONE[row.status] ?? "bg-muted-foreground")} style={{ left: `${Math.min(left, 99.2)}%`, width: `${Math.min(width, 100 - Math.min(left, 99.2))}%` }} />
                  )}
                </span>
              </button>
            </li>
          );
        })}
      </ul>
      <p className="text-[10px] text-muted-foreground">悬停查看耗时、模型与 token；菱形表示沿用上次运行或已跳过。</p>
    </section>
  );
}
