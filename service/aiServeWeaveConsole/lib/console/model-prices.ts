/** Model price columns in display order. 模型价格列按展示顺序排列。 */
export const MODEL_CACHE_PRICE_METERS = ["input.cache_read", "input.cache_write", "input.cache_write.1h"] as const;
export const MODEL_PRICE_METERS = ["input", "output", ...MODEL_CACHE_PRICE_METERS] as const;
export type ModelPriceMeter = (typeof MODEL_PRICE_METERS)[number];

/** Base-tier sale prices in micro-credits per million tokens.
 * 模型基础档售价，单位为 micro 点 / 百万 token。 */
export type BaseTierPrices = Partial<Record<ModelPriceMeter, number>>;

export interface ModelPriceItem {
  meter: string;
  variant: string;
  aboveInputTokens: number;
  saleMicroPerM: number;
}

/** Finds a price at the specified tier of the default service level.
 * 查找默认服务等级下指定档位的单价。 */
export function findPriceItem<T extends Pick<ModelPriceItem, "meter" | "variant" | "aboveInputTokens">>(items: readonly T[], meter: string, tier = 0): T | undefined {
  return items.find(item => item.meter === meter && item.variant === "" && item.aboveInputTokens === tier);
}

/** Projects the configured base prices shown by the model pricing module.
 * 取出模型价格模块展示的基础档售价。 */
export function baseTierPrices(items: readonly ModelPriceItem[]): BaseTierPrices {
  const prices: BaseTierPrices = {};
  for (const meter of MODEL_PRICE_METERS) {
    const item = findPriceItem(items, meter);
    if (item) prices[meter] = item.saleMicroPerM;
  }
  return prices;
}
