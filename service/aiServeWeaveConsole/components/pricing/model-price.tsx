import { meterLabel } from "@/components/console/usage-labels";
import { TableCell, TableHead } from "@/components/ui/table";
import { formatCredits } from "@/lib/console/billing";
import { MODEL_CACHE_PRICE_METERS, MODEL_PRICE_METERS, type BaseTierPrices, type ModelPriceMeter } from "@/lib/console/model-prices";
import type { Translator } from "@/lib/i18n/translate";
import { cn } from "@/lib/utils";

type TablePriceProps = { cacheOnly?: boolean; className?: string };

export function ModelPriceHeaders({ t, cacheOnly, className, labels }: TablePriceProps & {
  t: Translator;
  labels?: Partial<Record<ModelPriceMeter, string>>;
}) {
  const meters = cacheOnly ? MODEL_CACHE_PRICE_METERS : MODEL_PRICE_METERS;
  return meters.map(meter => (
    <TableHead key={meter} className={cn("text-right", className)}>{labels?.[meter] ?? meterLabel(meter, t)}</TableHead>
  ));
}

export function ModelPriceCells({ prices, locale, cacheOnly, className }: TablePriceProps & { prices: BaseTierPrices; locale: string }) {
  const meters = cacheOnly ? MODEL_CACHE_PRICE_METERS : MODEL_PRICE_METERS;
  return meters.map(meter => (
    <TableCell key={meter} className={cn("text-right font-mono tabular-nums", className)}>
      <PriceValue value={prices[meter]} locale={locale} />
    </TableCell>
  ));
}

export function ModelPriceList({ prices, locale, t }: { prices: BaseTierPrices; locale: string; t: Translator }) {
  return (
    <dl className="flex flex-wrap gap-x-4 gap-y-1 text-xs">
      {MODEL_PRICE_METERS.map(meter => (
        <div key={meter} className="flex flex-wrap items-baseline gap-x-1.5">
          <dt className="text-muted-foreground">{meterLabel(meter, t)}</dt>
          <dd className="font-mono"><PriceValue value={prices[meter]} locale={locale} /></dd>
        </div>
      ))}
    </dl>
  );
}

export function ModelPriceNote({ t, className }: { t: Translator; className?: string }) {
  return <p className={cn("text-sm text-muted-foreground", className)}>{t("tenant.billingPricesClaudeHourNote")}</p>;
}

function PriceValue({ value, locale }: { value: number | undefined; locale: string }) {
  return value === undefined ? <span className="text-muted-foreground">—</span> : formatCredits(value, locale);
}
