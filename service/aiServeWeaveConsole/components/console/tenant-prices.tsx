"use client";

import * as React from "react";

import { useI18n } from "@/components/i18n/provider";
import { BillingDisabled } from "@/components/console/billing-tables";
import { EmptyState, ErrorState, LoadingState } from "@/components/console/states";
import { meterLabel, meterPrice } from "@/components/console/usage-labels";
import { useResource } from "@/components/console/use-resource";
import { ModelPriceSection, ModelPriceTable } from "@/components/pricing/model-price-table";
import { baseTierPrices, isUnitMeter, MODEL_PRICE_METERS } from "@/lib/console/model-prices";
import { parseTenantPrices, priceTiers, type PriceTier, type TenantPrice } from "@/lib/console/tenant-prices";
import { formatRate } from "@/lib/console/usage-records";

/**
 * TenantPrices lists the sale prices of every model this tenant may use, on
 * its price plan, in credits per million tokens. A model whose price list has
 * more than its base-tier columns can be expanded to every tier. With billing
 * off the endpoint is not mounted and the section says so, unless the caller
 * marks it optional (the overview), in which case it renders nothing.
 *
 * TenantPrices 列出本租户按其价格方案可用的每个模型的售价，单位为点 / 百万 token。单价
 * 表中不止基础档几列的模型可以展开查看全部档位。计费关闭时端点未挂载，分区会说明这一点；
 * 调用方标记为 optional（概览页）时则不渲染。
 */
export function TenantPrices({ optional = false }: { optional?: boolean }) {
  const { t } = useI18n();
  const prices = useResource<TenantPrice[]>({ method: "GET", path: "/admin/v1/billing/prices", parse: parseTenantPrices });

  if (optional && prices.errorKind === "not_found") return null;
  return (
    <ModelPriceSection>
      {prices.errorKind === "not_found" ? <BillingDisabled />
        : prices.error ? <ErrorState message={prices.error} onRetry={prices.reload} />
        : prices.loading || !prices.data ? <LoadingState label={t("tenant.billingPricesLoading")} rows={3} />
        : prices.data.length === 0 ? <EmptyState title={t("tenant.billingPricesEmpty")} />
        : <ModelPriceTable prices={prices.data.map(price => ({
            model: price.model,
            baseTierPrices: baseTierPrices(price.items),
            details: hasDetails(price) ? {
              show: t("tenant.billingPriceShowTiers"),
              hide: t("tenant.billingPriceHideTiers"),
              content: <PriceTiers price={price} />,
            } : undefined,
          }))} />}
    </ModelPriceSection>
  );
}

function hasDetails(price: TenantPrice) {
  return price.ratePpm !== 1_000_000 || price.items.some(item =>
    item.variant !== "" || item.aboveInputTokens > 0 || (!isUnitMeter(item.meter) && !MODEL_PRICE_METERS.some(meter => meter === item.meter))
  );
}

function PriceTiers({ price }: { price: TenantPrice }) {
  const { t, locale } = useI18n();
  return (
    <div className="grid gap-3 py-1">
      <p className="text-sm">{t("tenant.billingPriceRate", { rate: formatRate(price.ratePpm, locale) })}</p>
      <p className="text-xs text-muted-foreground">{t("tenant.billingPricesNote")}</p>
      <div className="grid gap-3 sm:grid-cols-2">
        {priceTiers(price).map(tier => <TierList key={`${tier.variant}|${tier.aboveInputTokens}`} tier={tier} />)}
      </div>
    </div>
  );
}

/** TierList is one tier's prices, as a short list.
 * TierList 以简短列表展示一个档位的单价。 */
function TierList({ tier }: { tier: PriceTier }) {
  const { t, locale } = useI18n();
  const title = [
    tier.aboveInputTokens > 0 ? t("tenant.billingPriceTier", { tokens: tier.aboveInputTokens.toLocaleString(locale) }) : t("tenant.billingPriceBaseTier"),
    tier.variant ? t("tenant.billingPriceVariant", { variant: tier.variant }) : "",
  ].filter(Boolean).join(" · ");
  return (
    <div className="grid gap-1">
      <span className="text-xs font-medium">{title}</span>
      <dl className="grid grid-cols-[1fr_auto] gap-x-4 gap-y-0.5 text-xs">
        {tier.items.map((item) => (
          <React.Fragment key={item.meter}>
            <dt className="text-muted-foreground">{meterLabel(item.meter, t)}</dt>
            <dd className="text-right font-mono">{meterPrice(item.meter, item.saleMicroPerM, t, locale)}</dd>
          </React.Fragment>
        ))}
      </dl>
    </div>
  );
}
