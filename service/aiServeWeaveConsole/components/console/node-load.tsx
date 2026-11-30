"use client";

import { cn } from "cn";

import { Message } from "@/components/i18n/message";
import { useI18n } from "@/components/i18n/provider";
import type { NodeLoad } from "@/lib/console/fleet";
import { formatBytes, formatNumber } from "@/lib/i18n/format";
import type { Locale } from "@/lib/i18n/locale";

/**
 * Status tones shared by the badges and the status tiles. Only exceptional
 * states get a badge: a node that is approved, enabled and not in maintenance
 * shows none, so the badges that do appear are the ones worth reading.
 *
 * 徽章与状态卡片共用的状态色。只有异常状态才有徽章：已审批、未禁用、未维护的节点不显示
 * 任何徽章，因此出现的徽章都是值得一读的。
 */
export const STATUS_TONES = {
  online: { dot: "bg-emerald-500", badge: "border-emerald-500/30 bg-emerald-500/10 text-emerald-800 dark:text-emerald-300" },
  attention: { dot: "bg-amber-500", badge: "border-amber-500/30 bg-amber-500/10 text-amber-800 dark:text-amber-300" },
  maintenance: { dot: "bg-sky-500", badge: "border-sky-500/30 bg-sky-500/10 text-sky-800 dark:text-sky-300" },
  critical: { dot: "bg-destructive", badge: "" },
  offline: { dot: "bg-muted-foreground/45", badge: "text-muted-foreground" },
} as const;

/** LoadMeters draws CPU and memory use against their limits. The figure is
 * always printed beside the bar, so colour is never the only signal; values the
 * Agent did not measure are omitted rather than drawn as zero.
 * LoadMeters 画出 CPU 与内存相对上限的用量。数值始终印在条旁，颜色从不是唯一信号；
 * Agent 未测到的值被省略，而不是画成零。 */
export function LoadMeters({ load, live }: { load: NodeLoad | null; live: boolean }) {
  const { locale, t } = useI18n();
  const flagged = (reason: "cpu" | "memory") => live && load !== null && load.pressure && load.pressureReasons.includes(reason);
  const memoryKnown = load !== null && load.memoryAvailableBytes !== null && load.memoryTotalBytes !== null && load.memoryTotalBytes > 0;
  const notes = load === null ? [] : [
    memoryKnown ? t("tenant.memoryAvailable", { available: formatBytes(load.memoryAvailableBytes!, locale), total: formatBytes(load.memoryTotalBytes!, locale) }) : null,
    load.loadAverage1m !== null ? t("tenant.loadAverage1m", { value: formatNumber(load.loadAverage1m, locale, { maximumFractionDigits: 2 }) }) : null,
    load.admissionWaiting > 0 ? t("tenant.admissionWaiting", { value: load.admissionWaiting }) : null,
  ].filter((note): note is string => note !== null);
  const hasMeter = load !== null && (load.cpuUtilization !== null || memoryKnown);
  return (
    <div className="grid gap-1.5">
      <p className="text-xs text-muted-foreground"><Message id="tenant.liveLoad" /></p>
      {hasMeter ? (
        <div className="grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-3 gap-y-2 text-xs">
          {load.cpuUtilization !== null ? (
            <Meter
              label={t("tenant.pressureReasonCpu")}
              ratio={load.cpuUtilization}
              figure={`${load.cpuEstimated ? "≈" : ""}${wholePercent(load.cpuUtilization, locale)}`}
              flagged={flagged("cpu")}
            />
          ) : null}
          {memoryKnown ? (
            <Meter
              label={t("tenant.pressureReasonMemory")}
              ratio={1 - load.memoryAvailableBytes! / load.memoryTotalBytes!}
              figure={wholePercent(1 - load.memoryAvailableBytes! / load.memoryTotalBytes!, locale)}
              flagged={flagged("memory")}
            />
          ) : null}
        </div>
      ) : notes.length === 0 ? (
        <p className="text-sm text-muted-foreground"><Message id="tenant.loadNotReported" /></p>
      ) : null}
      {notes.length > 0 ? <p className="text-xs text-muted-foreground">{notes.join(" · ")}</p> : null}
    </div>
  );
}

/** Meter is one row of a meter list: name, bar and figure. The track is a
 * lighter step of the fill's own hue so the state reads across the whole bar.
 * Meter 是一行用量条：名称、条与数值。底轨是填充色同一色相的浅阶，状态在整条上都可读。 */
function Meter({ label, ratio, figure, flagged }: { label: string; ratio: number; figure: string; flagged: boolean }) {
  const level = flagged || ratio >= 0.9 ? "critical" : ratio >= 0.75 ? "warning" : "normal";
  const [track, fill] = {
    normal: ["bg-foreground/10", "bg-foreground/55"],
    warning: ["bg-amber-500/20", "bg-amber-500"],
    critical: ["bg-destructive/15", "bg-destructive"],
  }[level];
  const percent = Math.min(100, Math.max(0, ratio * 100));
  return (
    <>
      <span className="text-muted-foreground">{label}</span>
      <div
        role="meter"
        aria-label={label}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={Math.round(percent)}
        aria-valuetext={figure}
        className={cn("h-1.5 overflow-hidden rounded-full", track)}
      >
        <div className={cn("h-full rounded-full", fill)} style={{ width: `${percent}%` }} />
      </div>
      <span className={cn("text-right tabular-nums", level === "critical" ? "font-medium text-destructive" : undefined)}>{figure}</span>
    </>
  );
}

/** wholePercent prints a meter figure without decimals; the bar carries the detail.
 * wholePercent 以整数百分比印出用量数值，细节由条形承担。 */
export function wholePercent(ratio: number, locale: Locale): string {
  return formatNumber(ratio, locale, { style: "percent", maximumFractionDigits: 0 });
}

export function Fact({ label, value, className }: { label: string; value: string; className?: string }) {
  return (
    <div className={cn("grid min-w-0 gap-0.5", className)}>
      <dt className="text-xs text-muted-foreground">{label}</dt>
      <dd className="text-sm font-medium break-all">{value}</dd>
    </div>
  );
}
