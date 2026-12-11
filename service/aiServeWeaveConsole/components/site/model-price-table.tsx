import { meterLabel } from "@/components/console/usage-labels";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { DEFAULT_PRICE_MODEL, formatCredits, MODEL_CACHE_PRICE_METERS, type Catalog } from "@/lib/console/billing";
import type { Locale } from "@/lib/i18n/locale";
import type { Translator } from "@/lib/i18n/translate";

/**
 * ModelPriceTable lists the published base-tier model prices in credits per
 * million tokens. The landing page and `/pricing` share it.
 *
 * ModelPriceTable 列出已公布的模型基础档售价（点 / 百万 token），首页与
 * `/pricing` 共用。
 */
export function ModelPriceTable({ prices, locale, t }: { prices: Catalog["prices"]; locale: Locale; t: Translator }) {
  if (prices.length === 0) {
    return <p className="rounded-lg border p-6 text-sm text-muted-foreground">{t("pricing.noModelPrices")}</p>;
  }
  return (
    <>
      <div className="rounded-lg border">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{t("pricing.model")}</TableHead>
              <TableHead className="h-auto py-2 text-right whitespace-normal">{t("pricing.input")}</TableHead>
              <TableHead className="h-auto py-2 text-right whitespace-normal">{t("pricing.output")}</TableHead>
              {MODEL_CACHE_PRICE_METERS.map(meter => <TableHead key={meter} className="h-auto py-2 text-right whitespace-normal">{meterLabel(meter, t)}</TableHead>)}
            </TableRow>
          </TableHeader>
          <TableBody>
            {prices.map(price => (
              <TableRow key={price.model}>
                <TableCell className="whitespace-normal wrap-anywhere">
                  {price.model === DEFAULT_PRICE_MODEL ? t("pricing.defaultModel") : price.model}
                </TableCell>
                <TableCell className="text-right">{formatCredits(price.inputMicroPerMTok, locale)}</TableCell>
                <TableCell className="text-right">{formatCredits(price.outputMicroPerMTok, locale)}</TableCell>
                {MODEL_CACHE_PRICE_METERS.map(meter => {
                  const value = price.cachePrices[meter];
                  return <TableCell key={meter} className="text-right">{value === undefined ? "—" : formatCredits(value, locale)}</TableCell>;
                })}
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </div>
      <p className="text-sm text-muted-foreground">{t("tenant.billingPricesClaudeHourNote")}</p>
    </>
  );
}
