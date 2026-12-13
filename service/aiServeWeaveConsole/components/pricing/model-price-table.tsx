"use client";

import { LayoutGrid } from "lucide-react";
import { type ReactNode, useMemo, useRef, useState } from "react";

import { ListPager, PAGE_SIZE } from "@/components/console/list-pager";
import { ModelFamilyIcon } from "@/components/console/model-family-icon";
import { useI18n } from "@/components/i18n/provider";
import { ModelPriceGrid, type ModelPrice } from "@/components/pricing/model-price";
import { groupByFamily } from "@/lib/console/model-family";

export function ModelPriceSection({ id, title, hint, actions, children }: {
  id?: string;
  title?: string;
  hint?: string;
  actions?: ReactNode;
  children: ReactNode;
}) {
  const { t } = useI18n();
  return (
    <section id={id} className="grid min-w-0 scroll-mt-4 grid-cols-1 gap-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="space-y-1">
          <h2 className="text-lg font-medium">{title ?? t("pricing.prices")}</h2>
          <p className="text-sm text-muted-foreground">{hint ?? t("pricing.pricesHint")}</p>
        </div>
        {actions}
      </div>
      {children}
    </section>
  );
}

/** All pages filter their own prices locally, before pagination.
 * 各页面使用自己的报价，先按系列筛选，再分页。 */
export function ModelPriceTable({ prices, paginate = false }: { prices: readonly ModelPrice[]; paginate?: boolean }) {
  const { t } = useI18n();
  const groups = useMemo(() => groupByFamily(prices, price => price.model), [prices]);
  const [selected, setSelected] = useState<string | null>(null);
  const [page, setPage] = useState(0);
  const active = groups.find(group => group.id === selected);
  const container = useRef<HTMLDivElement>(null);

  if (prices.length === 0) {
    return <p className="rounded-lg border p-6 text-sm text-muted-foreground">{t("pricing.noModelPrices")}</p>;
  }

  const rows = active ? active.items : groups.flatMap(group => group.items);
  const currentPage = Math.min(page, Math.ceil(rows.length / PAGE_SIZE) - 1);
  const filters = [
    { id: null, label: t("tenant.usageAllModels"), count: prices.length, family: null },
    ...groups.map(({ id, family, items }) => ({
      id, label: family?.name ?? t("tenant.billingPriceOtherFamily"), count: items.length, family,
    })),
  ];

  function selectFamily(id: string | null) {
    if (id === selected) return;
    setSelected(id);
    setPage(0);
    // Bring the column labels back when switching from deep in a long list.
    // 在长列表下方切换系列时，让表头回到视野内。
    if (container.current && container.current.getBoundingClientRect().top < 0) {
      container.current.scrollIntoView({ block: "start" });
    }
  }

  return (
    <div ref={container} className="grid min-w-0 scroll-mt-4 grid-cols-1 items-start gap-4 lg:grid-cols-[12rem_minmax(0,1fr)]">
      <div
        role="group"
        aria-label={t("pricing.prices")}
        className="flex gap-1 overflow-auto rounded-xl border bg-background p-1.5 lg:sticky lg:top-4 lg:max-h-[calc(100dvh-2rem)] lg:flex-col"
      >
        {filters.map(({ id, label, count, family }) => (
          <button
            key={id ?? "all"}
            type="button"
            aria-pressed={id === (active?.id ?? null)}
            onClick={() => selectFamily(id)}
            className="flex min-h-10 shrink-0 items-center gap-2.5 rounded-lg px-2.5 text-sm font-medium whitespace-nowrap text-muted-foreground aria-[pressed=false]:hover:bg-muted focus-visible:outline-2 focus-visible:outline-ring aria-pressed:bg-foreground aria-pressed:text-background"
          >
            {id === null
              ? <LayoutGrid aria-hidden="true" className="mx-1 size-4" />
              : <ModelFamilyIcon family={family} className="size-6 rounded-md" />}
            {label}
            <span className="ml-auto text-xs tabular-nums opacity-80">{count}</span>
          </button>
        ))}
      </div>

      <div className="grid min-w-0 grid-cols-1 gap-3">
        <ModelPriceGrid
          key={`${active?.id ?? "all"}-${currentPage}`}
          prices={paginate ? rows.slice(currentPage * PAGE_SIZE, (currentPage + 1) * PAGE_SIZE) : rows}
        />
        {paginate && <ListPager page={currentPage} count={rows.length} onChange={setPage} label={t("tenant.modelPagination")} />}
        <p className="text-sm text-muted-foreground">{t("tenant.billingPricesClaudeHourNote")}</p>
      </div>
    </div>
  );
}
