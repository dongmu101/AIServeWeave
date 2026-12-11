import { ModelPriceCells, ModelPriceHeaders, ModelPriceNote } from "@/components/pricing/model-price";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { DEFAULT_PRICE_MODEL, type Catalog } from "@/lib/console/billing";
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
              <ModelPriceHeaders t={t} labels={{ input: t("pricing.input"), output: t("pricing.output") }} className="h-auto py-2 whitespace-normal" />
            </TableRow>
          </TableHeader>
          <TableBody>
            {prices.map(price => (
              <TableRow key={price.model}>
                <TableCell className="whitespace-normal wrap-anywhere">
                  {price.model === DEFAULT_PRICE_MODEL ? t("pricing.defaultModel") : price.model}
                </TableCell>
                <ModelPriceCells prices={price.baseTierPrices} locale={locale} />
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </div>
      <ModelPriceNote t={t} />
    </>
  );
}
