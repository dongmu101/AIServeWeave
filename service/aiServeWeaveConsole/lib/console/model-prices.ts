/** Model price columns in display order. 模型价格列按展示顺序排列。 */
export const MODEL_CACHE_PRICE_METERS = ["input.cache_read", "input.cache_write", "input.cache_write.1h"] as const;
export const MODEL_PRICE_METERS = ["input", "output", ...MODEL_CACHE_PRICE_METERS] as const;
export type ModelPriceMeter = (typeof MODEL_PRICE_METERS)[number];

/** UNIT_PRICE_METERS count images and seconds of video instead of tokens;
 * they mirror pricing.MeterImage and pricing.MeterVideoSecond. A resolution
 * without a price of its own falls back to "video_second".
 *
 * UNIT_PRICE_METERS 计的是图像张数与视频秒数而不是 token，镜像 pricing.MeterImage 与
 * pricing.MeterVideoSecond。某个分辨率没有自己的单价时回落到 "video_second"。 */
export const UNIT_PRICE_METERS = ["image", "video_second", "video_second.480p", "video_second.720p", "video_second.1080p"] as const;
export type UnitPriceMeter = (typeof UNIT_PRICE_METERS)[number];

/** isUnitMeter reports whether a meter is priced per image or per second.
 * isUnitMeter 报告计量项是否按张或按秒计价。 */
export function isUnitMeter(meter: string): boolean {
  const root = meter.split(".", 1)[0];
  return root === "image" || root === "video_second";
}

/** displayPrice turns a stored price, always micro-credits per million units,
 * into the micro-credits people read: per million tokens, or per image or
 * second.
 *
 * displayPrice 把始终以「micro 点 / 百万单位」存储的单价换算为给人看的 micro 点：token
 * 为每百万个，图像与视频为每张或每秒。 */
export function displayPrice(meter: string, microPerM: number): number {
  return isUnitMeter(meter) ? microPerM / 1_000_000 : microPerM;
}

/** Base-tier sale prices in micro-credits per million units.
 * 模型基础档售价，单位为 micro 点 / 百万单位。 */
export type BaseTierPrices = Partial<Record<ModelPriceMeter | UnitPriceMeter, number>>;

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
  for (const meter of [...MODEL_PRICE_METERS, ...UNIT_PRICE_METERS]) {
    const item = findPriceItem(items, meter);
    if (item) prices[meter] = item.saleMicroPerM;
  }
  return prices;
}
