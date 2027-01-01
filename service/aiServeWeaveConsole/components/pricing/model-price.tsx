"use client";

import { ChevronDown } from "lucide-react";
import { type ReactNode, useState } from "react";

import { meterLabel, meterPrice } from "@/components/console/usage-labels";
import { useI18n } from "@/components/i18n/provider";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { DEFAULT_PRICE_MODEL, formatCredits } from "@/lib/console/billing";
import { displayPrice, MODEL_PRICE_METERS, UNIT_PRICE_METERS, type BaseTierPrices, type ModelPriceMeter } from "@/lib/console/model-prices";
import type { Translator } from "@/lib/i18n/translate";

export type ModelPrice = {
  model: string;
  baseTierPrices: BaseTierPrices;
  annotation?: ReactNode;
  actions?: ReactNode;
  details?: { show: string; hide: string; content: ReactNode };
};

/** All price grids keep the same six columns. Extra information opens below the row.
 * A model priced per image or per second has no token prices, so its prices
 * span the price columns.
 *
 * 所有价格表使用相同的六列，附加信息在行下展开。按张或按秒计价的模型没有 token 单价，
 * 其单价横跨各价格列。 */
export function ModelPriceGrid({ prices, label }: { prices: readonly ModelPrice[]; label?: string }) {
  const { t } = useI18n();
  const [expanded, setExpanded] = useState<string | null>(null);
  const labels: Partial<Record<ModelPriceMeter, string>> = { input: t("pricing.input"), output: t("pricing.output") };
  return (
    <div className="overflow-hidden rounded-xl border bg-background">
      <Table aria-label={label ?? t("pricing.prices")} className="min-w-[42rem]">
        <TableHeader>
          <TableRow>
            <TableHead className="pl-4">{t("pricing.model")}</TableHead>
            {MODEL_PRICE_METERS.map(meter => (
              <TableHead key={meter} className="h-auto py-2 text-right whitespace-normal last:pr-4">
                {labels[meter] ?? meterLabel(meter, t)}
              </TableHead>
            ))}
          </TableRow>
        </TableHeader>
        <TableBody>
          {prices.map(price => (
            <PriceRow
              key={price.model}
              price={price}
              expanded={expanded === price.model}
              onToggle={() => setExpanded(expanded === price.model ? null : price.model)}
            />
          ))}
        </TableBody>
      </Table>
    </div>
  );
}

/** unitPriceList is a model's prices per image and per second.
 * unitPriceList 是一个模型的每张与每秒单价。 */
function unitPriceList(prices: BaseTierPrices, t: Translator, locale: string): string[] {
  return UNIT_PRICE_METERS.flatMap(meter => {
    const value = prices[meter];
    if (value === undefined) return [];
    const resolution = meter.startsWith("video_second.") ? meter.slice("video_second.".length) : "";
    return resolution
      ? t("pricing.perSecondAt", { price: formatCredits(displayPrice(meter, value), locale), resolution })
      : meterPrice(meter, value, t, locale);
  });
}

function PriceRow({ price, expanded, onToggle }: {
  price: ModelPrice;
  expanded: boolean;
  onToggle: () => void;
}) {
  const { locale, t } = useI18n();
  const { model, baseTierPrices, annotation, actions, details } = price;
  const name = model === DEFAULT_PRICE_MODEL ? t("pricing.defaultModel") : model;
  const action = expanded ? details?.hide : details?.show;
  const unitPrices = unitPriceList(baseTierPrices, t, locale);
  const tokenPriced = MODEL_PRICE_METERS.some(meter => baseTierPrices[meter] !== undefined);
  return (
    <>
      <TableRow>
        <TableCell className="min-w-32 pl-4 whitespace-normal wrap-anywhere">
          <div className="flex flex-wrap items-center gap-x-2">
            {details ? (
              <button
                type="button" aria-expanded={expanded} aria-label={`${name} · ${action}`} title={action}
                onClick={onToggle}
                className="inline-flex min-w-0 items-center gap-1 rounded-sm text-left hover:underline focus-visible:outline-2 focus-visible:outline-ring"
              >
                <span className="min-w-0">{name}</span>
                <ChevronDown aria-hidden="true" className={`size-3.5 shrink-0 text-muted-foreground ${expanded ? "rotate-180" : ""}`} />
              </button>
            ) : <span>{name}</span>}
            {actions}
          </div>
          {annotation}
          {tokenPriced && unitPrices.length > 0 && <p className="font-mono text-xs tabular-nums text-muted-foreground">{unitPrices.join(" · ")}</p>}
        </TableCell>
        {!tokenPriced && unitPrices.length > 0 ? (
          <TableCell colSpan={MODEL_PRICE_METERS.length} className="pr-4 text-right font-mono tabular-nums whitespace-normal">
            {unitPrices.join(" · ")}
          </TableCell>
        ) : MODEL_PRICE_METERS.map(meter => {
          const value = baseTierPrices[meter];
          return (
            <TableCell key={meter} className="text-right font-mono tabular-nums last:pr-4">
              {value === undefined ? <span className="text-muted-foreground">—</span> : formatCredits(value, locale)}
            </TableCell>
          );
        })}
      </TableRow>
      {details && expanded && (
        <TableRow className="hover:bg-transparent">
          <TableCell colSpan={MODEL_PRICE_METERS.length + 1} className="bg-muted/30 px-4 whitespace-normal">
            {details.content}
          </TableCell>
        </TableRow>
      )}
    </>
  );
}
