"use client";

import { LayoutGrid } from "lucide-react";
import { useMemo, useRef, useState } from "react";

import { ModelFamilyIcon } from "@/components/console/model-family-icon";
import { useI18n } from "@/components/i18n/provider";
import { ModelPriceCells, ModelPriceHeaders, ModelPriceNote } from "@/components/pricing/model-price";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { DEFAULT_PRICE_MODEL, type Catalog } from "@/lib/console/billing";
import { groupByFamily } from "@/lib/console/model-family";
import { MODEL_PRICE_METERS } from "@/lib/console/model-prices";

/** The landing and pricing pages filter the same published prices locally.
 * 首页和价格页共用公开单价表，切换系列时只筛选已加载的报价。 */
export function ModelPriceTable({ prices }: { prices: Catalog["prices"] }) {
  const { locale, t } = useI18n();
  const groups = useMemo(() => groupByFamily(prices, price => price.model), [prices]);
  const [selected, setSelected] = useState<string | null>(null);
  const active = groups.find(group => group.id === selected);
  const container = useRef<HTMLDivElement>(null);

  if (prices.length === 0) {
    return <p className="rounded-lg border p-6 text-sm text-muted-foreground">{t("pricing.noModelPrices")}</p>;
  }

  const filters = [
    { id: null, label: t("tenant.usageAllModels"), count: prices.length, family: null },
    ...groups.map(({ id, family, items }) => ({
      id, label: family?.name ?? t("tenant.billingPriceOtherFamily"), count: items.length, family,
    })),
  ];

  function selectFamily(id: string | null) {
    setSelected(id);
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
        className="flex gap-1 overflow-auto rounded-xl border p-1.5 lg:sticky lg:top-4 lg:max-h-[calc(100dvh-2rem)] lg:flex-col"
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
        <div className="overflow-hidden rounded-xl border">
          <Table className="min-w-[42rem]">
            <TableHeader>
              <TableRow>
                <TableHead className="pl-4">{t("pricing.model")}</TableHead>
                <ModelPriceHeaders t={t} labels={{ input: t("pricing.input"), output: t("pricing.output") }} className="h-auto py-2 whitespace-normal last:pr-4" />
              </TableRow>
            </TableHeader>
            {(active ? [active] : groups).map(({ id, family, items }) => (
              <TableBody key={id} className="border-b last:border-b-0">
                {!active && groups.length > 1 && (
                  <TableRow className="bg-muted/40">
                    <TableHead scope="rowgroup" colSpan={MODEL_PRICE_METERS.length + 1} className="pl-4 text-foreground">
                      <span className="flex items-center gap-2">
                        <ModelFamilyIcon family={family} className="size-5 rounded-md" />
                        {family?.name ?? t("tenant.billingPriceOtherFamily")}
                      </span>
                    </TableHead>
                  </TableRow>
                )}
                {items.map(price => (
                  <TableRow key={price.model}>
                    <TableCell className="min-w-32 pl-4 whitespace-normal wrap-anywhere">
                      {price.model === DEFAULT_PRICE_MODEL ? t("pricing.defaultModel") : price.model}
                    </TableCell>
                    <ModelPriceCells prices={price.baseTierPrices} locale={locale} className="last:pr-4" />
                  </TableRow>
                ))}
              </TableBody>
            ))}
          </Table>
        </div>
        <ModelPriceNote t={t} />
      </div>
    </div>
  );
}
