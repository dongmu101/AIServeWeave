import type { Page } from "./contract.ts";
import { ApiError } from "./errors.ts";
import { boolean, count, httpsLink, integer, list, MICRO_PER_CREDIT, optionalBoolean, page, record, required, text, timestamp } from "./billing.ts";

/**
 * Alipay (一人付) credits: a tenant buys a count or point package in Alipay,
 * and redeems quota into credits through the control plane. Nothing here
 * decides that a payment happened — 一人付 reports none. The page shows the
 * quota the control plane read, and a redemption counts only once the control
 * plane reports it succeeded.
 *
 * 支付宝（一人付）点数：租户在支付宝购买次数或积分套餐，经控制面把额度兑换为点数。这里
 * 没有任何东西判定一笔付款发生——一人付不报告逐笔付款。页面展示控制面读到的额度，兑换只有
 * 在控制面报告成功之后才算数。
 */

/** QuotaUnit is the unit of an Alipay quantity package.
 *
 * QuotaUnit 是支付宝数量套餐的单位。 */
export type QuotaUnit = "COUNT" | "POINT";

/** RedemptionStatus mirrors model.AlipayRedemption*.
 *
 * RedemptionStatus 镜像 model.AlipayRedemption*。 */
export type RedemptionStatus = "pending" | "succeeded" | "failed";

/** AlipayPlan mirrors types.AlipayPlan. Price is Alipay's decimal string,
 * shown as it is.
 *
 * AlipayPlan 镜像 types.AlipayPlan。Price 是支付宝的十进制字符串，原样展示。 */
export interface AlipayPlan {
  skuId: string;
  name: string;
  price: string;
  currency: string;
  quotaUnit: string;
  quotaAmount: number;
}

/** AlipayRedemption mirrors types.AlipayRedemption.
 *
 * AlipayRedemption 镜像 types.AlipayRedemption。 */
export interface AlipayRedemption {
  id: string;
  actionId: string;
  amount: number;
  quotaUnit: string;
  creditsMicro: number;
  presaleOrderId: string;
  status: RedemptionStatus;
  reasonCode: string;
  createdAt: string;
  updatedAt: string;
}

/** AlipayOverview mirrors types.AlipayOverviewResponse. `access` is null when
 * the control plane could not read the quota.
 *
 * AlipayOverview 镜像 types.AlipayOverviewResponse。控制面无法读取额度时 `access` 为 null。 */
export interface AlipayOverview {
  capabilityStatus: string;
  productName: string;
  billingMode: string;
  quotaUnit: string;
  supported: boolean;
  canPurchase: boolean;
  canRedeem: boolean;
  plans: AlipayPlan[];
  access: { total: number; used: number; remaining: number } | null;
  creditsPerUnitMicro: number;
  maxAmount: number;
  pending: AlipayRedemption | null;
  /** autoRedeem: the control plane books the tenant's quota as credits on
   * its own, so the page offers no 入账 button for it.
   *
   * autoRedeem：控制面会自动把租户额度入账为点数，页面因此不为它提供「入账」按钮。 */
  autoRedeem: boolean;
}

/** AlipayPurpose is what a purchase is for: "credits" is redeemed into
 * credits by the control plane once the quota arrives, "presale" stays for
 * the presale.
 *
 * AlipayPurpose 是一次购买的用途："credits" 在额度到账后由控制面兑换为点数，"presale" 留给预售。 */
export type AlipayPurpose = "credits" | "presale";

/** AlipayPurchase mirrors types.AlipayPurchaseResponse.
 *
 * AlipayPurchase 镜像 types.AlipayPurchaseResponse。 */
export interface AlipayPurchase {
  id: string;
  purchaseUrl: string;
}

const STATUSES: readonly RedemptionStatus[] = ["pending", "succeeded", "failed"];

function fail(): never {
  throw new ApiError("contract");
}

function parsePlan(value: unknown): AlipayPlan {
  const source = record(value);
  return {
    skuId: required(source, "sku_id"),
    name: text(source, "name"),
    price: text(source, "price"),
    currency: text(source, "currency"),
    quotaUnit: text(source, "quota_unit"),
    quotaAmount: count(source, "quota_amount"),
  };
}

/** parseAlipayRedemption validates one types.AlipayRedemption.
 *
 * parseAlipayRedemption 校验一个 types.AlipayRedemption。 */
export function parseAlipayRedemption(value: unknown): AlipayRedemption {
  const source = record(value);
  const status = source.status;
  if (!(STATUSES as readonly unknown[]).includes(status)) {
    fail();
  }
  const amount = count(source, "amount");
  if (amount < 1) {
    fail();
  }
  return {
    id: required(source, "id"),
    actionId: required(source, "action_id"),
    amount,
    quotaUnit: text(source, "quota_unit"),
    creditsMicro: count(source, "credits_micro"),
    presaleOrderId: source.presale_order_id === undefined ? "" : required(source, "presale_order_id"),
    status: status as RedemptionStatus,
    reasonCode: text(source, "reason_code"),
    createdAt: timestamp(source, "created_at"),
    updatedAt: timestamp(source, "updated_at"),
  };
}

/** parseAlipayRedemptionPage validates GET /admin/v1/billing/alipay/redemptions.
 *
 * parseAlipayRedemptionPage 校验 GET /admin/v1/billing/alipay/redemptions。 */
export function parseAlipayRedemptionPage(value: unknown): Page<AlipayRedemption> {
  return page(value, parseAlipayRedemption);
}

/** parseAlipayOverview validates GET /admin/v1/billing/alipay.
 *
 * parseAlipayOverview 校验 GET /admin/v1/billing/alipay。 */
export function parseAlipayOverview(value: unknown): AlipayOverview {
  const source = record(value);
  let access: AlipayOverview["access"] = null;
  if (source.access !== null && source.access !== undefined) {
    const a = record(source.access);
    access = { total: integer(a, "total"), used: integer(a, "used"), remaining: integer(a, "remaining") };
  }
  const pending = source.pending === null || source.pending === undefined ? null : parseAlipayRedemption(source.pending);
  if (pending !== null && pending.status !== "pending") {
    fail();
  }
  return {
    capabilityStatus: text(source, "capability_status"),
    productName: text(source, "product_name"),
    billingMode: text(source, "billing_mode"),
    quotaUnit: text(source, "quota_unit"),
    supported: boolean(source, "supported"),
    canPurchase: boolean(source, "can_purchase"),
    canRedeem: boolean(source, "can_redeem"),
    plans: list(source.plans, parsePlan),
    access,
    creditsPerUnitMicro: count(source, "credits_per_unit_micro"),
    maxAmount: count(source, "max_amount"),
    pending,
    autoRedeem: optionalBoolean(source, "auto_redeem", false),
  };
}

/** parseAlipayPurchase validates POST /admin/v1/billing/alipay/purchases.
 * The entry is navigated to, so it must be an absolute https URL.
 *
 * parseAlipayPurchase 校验 POST /admin/v1/billing/alipay/purchases。页面会跳转到该入口，
 * 因此它必须是绝对 https URL。 */
export function parseAlipayPurchase(value: unknown): AlipayPurchase {
  const source = record(value);
  return { id: required(source, "id"), purchaseUrl: httpsLink(source, "purchase_url") };
}

/** newActionId mints the id of one click. A retry of the same click after a
 * lost answer reuses it, so the control plane resumes rather than repeats.
 *
 * newActionId 生成一次点击的编号。丢失答复后重试同一次点击时沿用它，使控制面恢复而不是重复。 */
export function newActionId(random: () => string = () => crypto.randomUUID()): string {
  return random();
}

/** ActionOutcome is how a write ended, for deciding whether its action id may
 * be reused: "unknown" (no answer, a timeout or a 5xx) keeps it, anything
 * definite discards it.
 *
 * ActionOutcome 是一次写操作的结束方式，用于决定其 action id 能否沿用："unknown"（无答复、
 * 超时或 5xx）保留它，任何确定的结果都丢弃它。 */
export type ActionOutcome = "unknown" | "definite";

/** actionOutcome classifies a failed write.
 *
 * actionOutcome 对一次失败的写操作分类。 */
export function actionOutcome(error: unknown): ActionOutcome {
  if (error instanceof ApiError && (error.kind === "network" || error.kind === "timeout" || error.kind === "server" || error.status >= 500)) {
    return "unknown";
  }
  return "definite";
}

/** AmountCheck is a typed redemption amount and what it redeems into.
 *
 * AmountCheck 是输入的兑换数量及其可兑换的点数。 */
export type AmountCheck = { amount: number; creditsMicro: number; problem: null } | { amount: null; creditsMicro: null; problem: "invalid" | "above_max" };

/** checkRedeemAmount validates a typed amount as the control plane will: a
 * whole number from 1 to maxAmount (1 for a count package).
 *
 * checkRedeemAmount 按控制面的规则校验输入的数量：1 到 maxAmount 之间的整数（次数包为 1）。 */
export function checkRedeemAmount(raw: string, overview: Pick<AlipayOverview, "maxAmount" | "creditsPerUnitMicro">): AmountCheck {
  const trimmed = raw.trim();
  if (!/^[1-9][0-9]{0,15}$/.test(trimmed)) {
    return { amount: null, creditsMicro: null, problem: "invalid" };
  }
  const amount = Number(trimmed);
  if (!Number.isSafeInteger(amount) || amount > overview.maxAmount) {
    return { amount: null, creditsMicro: null, problem: "above_max" };
  }
  const creditsMicro = amount * overview.creditsPerUnitMicro;
  if (!Number.isSafeInteger(creditsMicro)) {
    return { amount: null, creditsMicro: null, problem: "above_max" };
  }
  return { amount, creditsMicro, problem: null };
}

/** quotaShort reports whether the known quota cannot cover amount, which is
 * when the page steers the buyer to Alipay first.
 *
 * quotaShort 报告已知额度是否不足以覆盖 amount，此时页面先引导购买者去支付宝购买。 */
export function quotaShort(overview: Pick<AlipayOverview, "access">, amount: number): boolean {
  return overview.access !== null && overview.access.remaining < amount;
}

/** isAlipayReturn reports whether Alipay sent the buyer back: the configured
 * return URL carries `alipay_return`. It only starts a bounded wait for the
 * quota to move; its value is never read as an outcome.
 *
 * isAlipayReturn 报告支付宝是否把购买者送回：配置的回跳地址带有 `alipay_return`。它只会
 * 开始一段有限的额度等待；其取值从不被当作结果。 */
export function isAlipayReturn(params: Record<string, string | string[] | undefined>): boolean {
  return params.alipay_return !== undefined;
}

/** formatPlanPrice shows Alipay's price string with its currency, formatted
 * when it is a plain decimal and as given otherwise.
 *
 * formatPlanPrice 带币种展示支付宝的价格字符串；是普通十进制数时格式化，否则原样展示。 */
export function formatPlanPrice(plan: Pick<AlipayPlan, "price" | "currency">, locale: string): string {
  if (/^\d+(\.\d+)?$/.test(plan.price) && /^[A-Z]{3}$/.test(plan.currency)) {
    try {
      return new Intl.NumberFormat(locale, { style: "currency", currency: plan.currency }).format(Number(plan.price));
    } catch {
      // An unknown currency falls through to the raw text.
    }
  }
  return plan.currency ? `${plan.price} ${plan.currency}` : plan.price;
}

/** PresaleTopUp says how a presale costing `amount` Alipay units can be paid
 * now: from the quota already there ("enough", also when the quota could not
 * be read and the control plane will judge), by first buying `plan` in Alipay
 * ("plan"), or not at all because no plan covers the shortfall ("none").
 * 一人付 buys only whole plans, never an arbitrary amount, so a plan must
 * cover the shortfall by itself.
 *
 * PresaleTopUp 说明一个需要 `amount` 个支付宝单位的预售此刻如何支付：用已有额度（"enough"，
 * 额度读不到时也是，由控制面判断）、先在支付宝购买 `plan`（"plan"），或者因为没有套餐能补足
 * 差额而无法支付（"none"）。一人付只能整档购买套餐、不能购买任意数量，因此一档套餐必须
 * 单独补足差额。 */
export type PresaleTopUp =
  | { kind: "enough" }
  | { kind: "plan"; plan: AlipayPlan; shortfall: number }
  | { kind: "none"; shortfall: number };

function planPrice(plan: AlipayPlan): number {
  return /^\d+(\.\d+)?$/.test(plan.price) ? Number(plan.price) : Number.POSITIVE_INFINITY;
}

/** presaleTopUp picks the cheapest plan in the overview's unit whose quota
 * alone covers what the tenant lacks, the smaller quota winning a tie.
 *
 * presaleTopUp 选出与概览同单位、单档额度即可补足差额的最便宜套餐，价格相同时额度较小者优先。 */
export function presaleTopUp(overview: Pick<AlipayOverview, "access" | "plans" | "quotaUnit" | "canPurchase">, amount: number): PresaleTopUp {
  if (!quotaShort(overview, amount) || overview.access === null) {
    return { kind: "enough" };
  }
  const shortfall = amount - overview.access.remaining;
  if (!overview.canPurchase) {
    return { kind: "none", shortfall };
  }
  let best: AlipayPlan | null = null;
  for (const plan of overview.plans) {
    if ((plan.quotaUnit !== "" && plan.quotaUnit !== overview.quotaUnit) || plan.quotaAmount < shortfall) {
      continue;
    }
    if (best === null || planPrice(plan) < planPrice(best) || (planPrice(plan) === planPrice(best) && plan.quotaAmount < best.quotaAmount)) {
      best = plan;
    }
  }
  return best === null ? { kind: "none", shortfall } : { kind: "plan", plan: best, shortfall };
}

/** PresaleIntent remembers, across the trip to Alipay, which presale the
 * tenant is buying quota for. It lives in the browser only: it lets the page
 * finish the purchase once the quota arrives, and proves nothing — the
 * control plane still checks the quota, the price and the place.
 *
 * PresaleIntent 在前往支付宝的往返期间记住商户为哪个预售购买额度。它只存在于浏览器：
 * 使页面在额度到账后完成购买，本身不证明任何事——控制面仍会核对额度、价格与名额。 */
export interface PresaleIntent {
  presaleId: string;
  amount: number;
  savedAt: number;
}

/** PRESALE_INTENT_KEY is the localStorage key of the pending PresaleIntent.
 *
 * PRESALE_INTENT_KEY 是待完成 PresaleIntent 的 localStorage 键。 */
export const PRESALE_INTENT_KEY = "aisw.alipay.presale-intent";

/** PRESALE_INTENT_TTL_MS bounds how long after leaving for Alipay a return
 * still completes the purchase on its own.
 *
 * PRESALE_INTENT_TTL_MS 限定离开前往支付宝之后多久内的回跳仍会自动完成购买。 */
export const PRESALE_INTENT_TTL_MS = 60 * 60 * 1000;

/** encodePresaleIntent serializes an intent for storage.
 *
 * encodePresaleIntent 把意图序列化以便存储。 */
export function encodePresaleIntent(intent: PresaleIntent): string {
  return JSON.stringify({ presale_id: intent.presaleId, amount: intent.amount, saved_at: intent.savedAt });
}

/** decodePresaleIntent reads a stored intent, refusing anything malformed,
 * from the future or older than PRESALE_INTENT_TTL_MS.
 *
 * decodePresaleIntent 读取已存储的意图，拒绝格式不符、来自未来或早于
 * PRESALE_INTENT_TTL_MS 的内容。 */
export function decodePresaleIntent(raw: string | null, now: number): PresaleIntent | null {
  if (raw === null) {
    return null;
  }
  let value: unknown;
  try {
    value = JSON.parse(raw);
  } catch {
    return null;
  }
  if (typeof value !== "object" || value === null) {
    return null;
  }
  const { presale_id: presaleId, amount, saved_at: savedAt } = value as Record<string, unknown>;
  if (typeof presaleId !== "string" || !/^[A-Za-z0-9_-]{1,64}$/.test(presaleId)) {
    return null;
  }
  if (typeof amount !== "number" || !Number.isSafeInteger(amount) || amount < 1 || amount > 99_999_999) {
    return null;
  }
  if (typeof savedAt !== "number" || !Number.isFinite(savedAt) || savedAt > now || now - savedAt > PRESALE_INTENT_TTL_MS) {
    return null;
  }
  return { presaleId, amount, savedAt };
}

/** presaleQuotaArrived reports whether the quota now covers the intent.
 *
 * presaleQuotaArrived 报告额度此刻是否已足够支付该意图。 */
export function presaleQuotaArrived(overview: Pick<AlipayOverview, "access">, intent: Pick<PresaleIntent, "amount">): boolean {
  return overview.access !== null && overview.access.remaining >= intent.amount;
}

/** planCreditsMicro is what a plan's quota redeems into, the figure the page
 * shows in place of the quota: tenants buy credits, never Alipay units. It is
 * null when the plan's unit is not the overview's or the product overflows.
 *
 * planCreditsMicro 是一档套餐的额度可兑换的点数，页面以它代替额度展示：租户购买的是点数，
 * 从不是支付宝单位。套餐单位与概览不同或乘积溢出时为 null。 */
export function planCreditsMicro(plan: Pick<AlipayPlan, "quotaUnit" | "quotaAmount">, overview: Pick<AlipayOverview, "quotaUnit" | "creditsPerUnitMicro">): number | null {
  if (plan.quotaAmount < 1 || (plan.quotaUnit !== "" && plan.quotaUnit !== overview.quotaUnit)) {
    return null;
  }
  const credits = plan.quotaAmount * overview.creditsPerUnitMicro;
  return Number.isSafeInteger(credits) ? credits : null;
}

/** formatCreditsUsd shows the model usage credits pay for, in US dollars: 1
 * credit buys 1 dollar of usage. It is not a cash value.
 *
 * formatCreditsUsd 以美元展示点数可抵的模型用量：1 点抵 1 美元用量。它不是现金价值。 */
export function formatCreditsUsd(micro: number, locale: string): string {
  const whole = micro % MICRO_PER_CREDIT === 0;
  return new Intl.NumberFormat(locale, { style: "currency", currency: "USD", minimumFractionDigits: whole ? 0 : 2, maximumFractionDigits: whole ? 0 : 6 }).format(micro / MICRO_PER_CREDIT);
}

/** PlanDeal is how a plan's price per credit compares with the others.
 * `saving` is against the plan with the fewest credits, and null when there
 * is no real one.
 *
 * PlanDeal 说明一档套餐的每点价格与其他套餐相比如何。`saving` 相对点数最少的一档，没有真实
 * 优惠时为 null。 */
export interface PlanDeal {
  unitPrice: number;
  best: boolean;
  saving: { percent: number; baseCreditsMicro: number } | null;
}

/** planDeals compares plans by price per credit, keyed by SKU. A plan without
 * a plain price or known credits is left out, and nothing is compared across
 * currencies. Savings round down, so none is overstated; "best" needs a
 * strictly lowest price.
 *
 * planDeals 按每点价格比较套餐，以 SKU 为键。没有普通价格或点数未知的套餐不参与，不同币种
 * 之间不比较。节省比例向下取整，不会夸大；「最低」要求价格严格最低。 */
export function planDeals(overview: Pick<AlipayOverview, "plans" | "quotaUnit" | "creditsPerUnitMicro">): Map<string, PlanDeal> {
  const priced = overview.plans.flatMap((plan) => {
    const credits = planCreditsMicro(plan, overview);
    const price = planPrice(plan);
    return credits !== null && credits > 0 && Number.isFinite(price) && price > 0 ? [{ plan, credits, unitPrice: price / (credits / MICRO_PER_CREDIT) }] : [];
  });
  const comparable = priced.length > 1 && priced.every((entry) => entry.plan.currency === priced[0].plan.currency);
  const lowest = Math.min(...priced.map((entry) => entry.unitPrice));
  const winners = priced.filter((entry) => entry.unitPrice <= lowest * (1 + 1e-9));
  // Of equally small plans the cheaper is the baseline, the smaller claim.
  // 同为最小档时以更便宜的一档为基准，得出的节省更保守。
  const base = comparable ? priced.reduce((a, b) => b.credits < a.credits || (b.credits === a.credits && b.unitPrice < a.unitPrice) ? b : a) : null;
  return new Map(priced.map((entry) => {
    const percent = base === null ? 0 : Math.floor((1 - entry.unitPrice / base.unitPrice) * 100 + 1e-9);
    return [entry.plan.skuId, {
      unitPrice: entry.unitPrice,
      best: comparable && winners.length === 1 && winners[0] === entry,
      saving: base !== null && percent >= 1 ? { percent, baseCreditsMicro: base.credits } : null,
    }];
  }));
}

/** formatUnitPrice shows a price per credit, with extra digits for small ones.
 * An unknown currency falls back to its code.
 *
 * formatUnitPrice 展示每点价格，金额很小时多保留几位。未知币种退回币种代码。 */
export function formatUnitPrice(value: number, currency: string, locale: string): string {
  try {
    return new Intl.NumberFormat(locale, { style: "currency", currency, maximumFractionDigits: 4 }).format(value);
  } catch {
    return `${new Intl.NumberFormat(locale, { maximumFractionDigits: 4 }).format(value)} ${currency}`.trim();
  }
}

/** claimAmount is how much of the quota one redemption books: all of it, up
 * to the per-redemption maximum, and nothing while the quota is unknown or a
 * redemption is still pending (the control plane would refuse a second).
 *
 * claimAmount 是一次兑换入账的额度：全部额度，以单次上限为界；额度未知或仍有待确认兑换
 * 时为 0（控制面会拒绝第二笔）。 */
export function claimAmount(overview: Pick<AlipayOverview, "access" | "maxAmount" | "pending" | "canRedeem">): number {
  if (overview.access === null || overview.pending !== null || !overview.canRedeem) {
    return 0;
  }
  return Math.max(0, Math.min(overview.access.remaining, overview.maxAmount));
}

/** TopUpIntent remembers, across the trip to Alipay, that the tenant bought a
 * plan for credits: its quota and the quota already there when they left.
 * Back on the page, once Alipay reports quota covering both, it is booked as
 * credits. It lives in the browser only and proves nothing — the control
 * plane still consumes the quota before booking anything.
 *
 * TopUpIntent 在前往支付宝的往返期间记住租户为充值点数购买了套餐：套餐额度，以及离开时
 * 已有的额度。回到页面、支付宝报告的额度覆盖两者之后，就把它入账为点数。它只存在于浏览器，
 * 不证明任何事——控制面仍须先核销额度才会入账。 */
export interface TopUpIntent {
  quota: number;
  baseline: number;
  savedAt: number;
}

/** TOP_UP_INTENT_KEY is the localStorage key of the pending TopUpIntent.
 *
 * TOP_UP_INTENT_KEY 是待完成 TopUpIntent 的 localStorage 键。 */
export const TOP_UP_INTENT_KEY = "aisw.alipay.topup-intent";

/** encodeTopUpIntent serializes an intent for storage.
 *
 * encodeTopUpIntent 把意图序列化以便存储。 */
export function encodeTopUpIntent(intent: TopUpIntent): string {
  return JSON.stringify({ quota: intent.quota, baseline: intent.baseline, saved_at: intent.savedAt });
}

/** decodeTopUpIntent reads a stored intent, refusing anything malformed, from
 * the future or older than PRESALE_INTENT_TTL_MS.
 *
 * decodeTopUpIntent 读取已存储的意图，拒绝格式不符、来自未来或早于
 * PRESALE_INTENT_TTL_MS 的内容。 */
export function decodeTopUpIntent(raw: string | null, now: number): TopUpIntent | null {
  if (raw === null) {
    return null;
  }
  let value: unknown;
  try {
    value = JSON.parse(raw);
  } catch {
    return null;
  }
  if (typeof value !== "object" || value === null) {
    return null;
  }
  const { quota, baseline, saved_at: savedAt } = value as Record<string, unknown>;
  if (typeof quota !== "number" || !Number.isSafeInteger(quota) || quota < 1) {
    return null;
  }
  if (typeof baseline !== "number" || !Number.isSafeInteger(baseline) || baseline < 0) {
    return null;
  }
  if (typeof savedAt !== "number" || !Number.isFinite(savedAt) || savedAt > now || now - savedAt > PRESALE_INTENT_TTL_MS) {
    return null;
  }
  return { quota, baseline, savedAt };
}

/** topUpArrived reports whether the quota now holds the plan bought on top of
 * what was there before.
 *
 * topUpArrived 报告额度此刻是否已在原有额度之上包含所购套餐。 */
export function topUpArrived(overview: Pick<AlipayOverview, "access">, intent: Pick<TopUpIntent, "quota" | "baseline">): boolean {
  return overview.access !== null && overview.access.remaining >= intent.baseline + intent.quota;
}

/** RETURN_LOOKBACK_MS is how far back a return without a remembered
 * purchase (another browser, or Alipay's own app signed in afresh) looks for
 * the control plane's automatic redemption.
 *
 * RETURN_LOOKBACK_MS 是没有记住购买的回跳（换了浏览器，或在支付宝 App 内重新登录）向前查找
 * 控制面自动兑换的时长。 */
export const RETURN_LOOKBACK_MS = 30 * 60 * 1000;

/** CLOCK_SLACK_MS allows for the browser's clock running ahead of the
 * control plane's when a redemption's time is compared with the browser's.
 *
 * CLOCK_SLACK_MS 用于容忍浏览器时钟快于控制面时钟：比较兑换时间与浏览器时间时留出余量。 */
export const CLOCK_SLACK_MS = 5 * 60 * 1000;

/** redemptionSince reports whether `latest`, the tenant's newest redemption,
 * is a settled redemption into credits made at or after `since` (browser
 * time, less CLOCK_SLACK_MS) — the one the control plane made for a purchase.
 *
 * redemptionSince 报告租户最新的兑换 `latest` 是否为在 `since`（浏览器时间，减去
 * CLOCK_SLACK_MS）或之后创建、已有结果的点数兑换——即控制面为一次购买发起的兑换。 */
export function redemptionSince(latest: Pick<AlipayRedemption, "presaleOrderId" | "status" | "createdAt"> | null, since: number): boolean {
  if (latest === null || latest.presaleOrderId !== "" || latest.status === "pending") {
    return false;
  }
  const created = Date.parse(latest.createdAt);
  return Number.isFinite(created) && created >= since - CLOCK_SLACK_MS;
}
