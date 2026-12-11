import { ApiError } from "./errors.ts";
import type { Page } from "./contract.ts";
import { isSupportedCurrency } from "./currencies.ts";
import { EZFP_PAY_TYPES, withPayChoice, type EzfpPayType, type PayChoice } from "./payment-choice.ts";

/**
 * This module mirrors the control plane's prepaid credit billing API
 * (internal/types/billing.go): the tenant overview, checkout and portal links,
 * the ledger and order lists, and the operator's packages, model prices and
 * per-tenant billing state. It also holds the unit arithmetic the pages need,
 * because both units are easy to get wrong in a browser: credits travel as
 * micro-credit integers (one million to a credit) and money in the currency's
 * minor unit, whose size depends on the currency (JPY has none, USD has two).
 *
 * The Console never talks to a payment provider (Dodo, 易支付/EZFP, 一人付).
 * Checkout and the customer portal are links the control plane creates and
 * hands back; this module only checks that such a link is an https URL before
 * a page navigates to it.
 *
 * 本模块镜像控制面的预充值美元计费 API（internal/types/billing.go）：租户概览、结账
 * 与客户门户链接、账目与订单列表，以及运维侧的充值包、模型单价与按租户的计费状态。
 * 页面需要的单位换算也放在这里，因为两种单位在浏览器里都容易算错：美元以 micro 点
 * 整数传输（一百万为一点），金额以货币最小单位传输，而最小单位的大小取决于货币
 * （JPY 没有小数位，USD 有两位）。
 *
 * Console 从不与支付服务商（Dodo、易支付/EZFP、一人付）通信。结账与客户门户都是控制面
 * 创建并交回的链接；本模块只在页面跳转前确认这样的链接是 https URL。
 */

/** MICRO_PER_CREDIT mirrors model.MicroPerCredit.
 *
 * MICRO_PER_CREDIT 镜像 model.MicroPerCredit。 */
export const MICRO_PER_CREDIT = 1_000_000;

/** MAX_PRICE_MICRO_PER_MTOK mirrors model.MaxPriceMicroPerMTok: one million
 * credits per million tokens.
 *
 * MAX_PRICE_MICRO_PER_MTOK 镜像 model.MaxPriceMicroPerMTok：每百万 token 一百万点。 */
export const MAX_PRICE_MICRO_PER_MTOK = 1_000_000 * MICRO_PER_CREDIT;

/** MAX_TEXT_RUNES mirrors the control plane's 128-character bound on a package
 * name, a model alias and an adjustment reason.
 *
 * MAX_TEXT_RUNES 镜像控制面对充值包名称、模型别名与调整原因的 128 字符上限。 */
export const MAX_TEXT_RUNES = 128;

/** MAX_PRODUCT_ID_BYTES mirrors the control plane's bound on a provider
 * product id.
 *
 * MAX_PRODUCT_ID_BYTES 镜像控制面对服务商产品 id 的长度上限。 */
export const MAX_PRODUCT_ID_BYTES = 64;

/** EZFP_CURRENCY is the one currency EZFP charges. An item in it needs no
 * Dodo product id and can then be bought through EZFP only.
 *
 * EZFP_CURRENCY 是易支付唯一收取的货币。该货币的商品不需要 Dodo 产品 id，此时只能经
 * 易支付购买。 */
export const EZFP_CURRENCY = "CNY";

/** DEFAULT_PRICE_MODEL mirrors model.DefaultPriceModel: the alias whose price
 * applies to every alias without one of its own.
 *
 * DEFAULT_PRICE_MODEL 镜像 model.DefaultPriceModel：其单价适用于所有没有单独定价的
 * 别名。 */
export const DEFAULT_PRICE_MODEL = "*";

/** Cache meters shown beside input and output prices, in display order.
 * 与输入、输出售价一起显示的缓存计量项，按展示顺序排列。 */
export const MODEL_CACHE_PRICE_METERS = ["input.cache_read", "input.cache_write", "input.cache_write.1h"] as const;

/** TENANT_ACCOUNT_SALES_VISIBLE says whether tenants are shown in-stock
 * monthly accounts: the billing tab and the pricing page section. It is a
 * front-end switch only; the control plane still serves and authorizes the
 * endpoints, and the operator billing page keeps managing the offers.
 *
 * TENANT_ACCOUNT_SALES_VISIBLE 决定是否向租户展示「账号现货」：计费页分区与价格页
 * 板块。它只是前端开关；控制面仍提供并授权相关端点，运维计费页照常管理在售账号。 */
export const TENANT_ACCOUNT_SALES_VISIBLE = false;

/** BillingMode is a tenant's billing mode.
 *
 * BillingMode 是租户的计费模式。 */
export type BillingMode = "prepaid" | "exempt" | "account_monthly";

/** BILLING_MODES is the closed set of modes, in display order.
 *
 * BILLING_MODES 是计费模式的封闭集合，按展示顺序排列。 */
export const BILLING_MODES: readonly BillingMode[] = ["prepaid", "exempt", "account_monthly"];

/** PackageKind says how a package is priced: a fixed bundle, or an amount the
 * buyer chooses within a range.
 *
 * PackageKind 表示充值包的定价方式：固定组合，或由购买者在一个范围内自选金额。 */
export type PackageKind = "fixed" | "custom";

/** PACKAGE_KINDS is the closed set of package kinds.
 *
 * PACKAGE_KINDS 是充值包类型的封闭集合。 */
export const PACKAGE_KINDS: readonly PackageKind[] = ["fixed", "custom"];

/** LEDGER_KINDS is the vocabulary the control plane writes (model.LedgerKind*),
 * offered as the ledger filter.
 *
 * LEDGER_KINDS 是控制面写入的词汇表（model.LedgerKind*），用作账目筛选项。 */
export const LEDGER_KINDS = ["grant", "topup", "usage", "refund", "refund_reversal", "dispute", "dispute_reversal", "adjust", "account_purchase", "alipay_topup"] as const;

/** CreditType is which part of a balance credits belong to
 * (model.CreditType*): bought, or given by the platform. Usage spends gift
 * credits first.
 *
 * CreditType 表示美元属于余额的哪一部分（model.CreditType*）：购买的，或平台赠送的。
 * 用量先扣赠送美元。 */
export type CreditType = "purchased" | "gift";

/** CREDIT_TYPES is the closed set of credit types, gift first as the
 * adjustment default.
 *
 * CREDIT_TYPES 是美元类型的封闭集合，赠送在前，作为调整的默认值。 */
export const CREDIT_TYPES: readonly CreditType[] = ["gift", "purchased"];

/** ORDER_STATUSES is the vocabulary the control plane writes
 * (model.OrderStatus*), offered as the order filter.
 *
 * ORDER_STATUSES 是控制面写入的词汇表（model.OrderStatus*），用作订单筛选项。 */
export const ORDER_STATUSES = ["pending", "paid", "failed", "refunded", "disputed"] as const;

/** CreditPackage mirrors types.CreditPackage. Fields that do not apply to a
 * package's kind are zero, as the Go side omits them. `dodoProductId` is ""
 * on the tenant view, which never carries it. `dodoAvailable` and
 * `ezfpAvailable` say which providers can sell it; a control plane from
 * before EZFP sends neither, which reads as Dodo only.
 *
 * CreditPackage 镜像 types.CreditPackage。不适用于该类型的字段为零，与 Go 侧省略它们
 * 一致。租户视图从不携带 `dodoProductId`，此时为 ""。`dodoAvailable` 与 `ezfpAvailable`
 * 说明哪些服务商能出售它；早于易支付的控制面两者都不发送，按只有 Dodo 处理。 */
export interface CreditPackage {
  id: string;
  name: string;
  kind: PackageKind;
  creditsMicro: number;
  priceMinor: number;
  currency: string;
  creditsPerMinorUnitMicro: number;
  minAmountMinor: number;
  maxAmountMinor: number;
  active: boolean;
  sortOrder: number;
  dodoProductId: string;
  dodoAvailable: boolean;
  ezfpAvailable: boolean;
  createdAt: string;
  updatedAt: string;
}

/** BillingOverview mirrors types.BillingOverviewResponse.
 *
 * BillingOverview 镜像 types.BillingOverviewResponse。 */
export interface BillingOverview {
  mode: BillingMode;
  balanceMicro: number;
  /** purchasedBalanceMicro and giftBalanceMicro split balanceMicro; a
   * control plane from before the split sends neither, read as all
   * purchased.
   *
   * purchasedBalanceMicro 与 giftBalanceMicro 是 balanceMicro 的两部分；拆分之前的
   * 控制面两者都不发送，此时视为全部是购买美元。 */
  purchasedBalanceMicro: number;
  giftBalanceMicro: number;
  blocked: boolean;
  hasCustomer: boolean;
  packages: CreditPackage[];
  paymentMethods: PaymentMethods;
}

/** PaymentMethods mirrors types.PaymentMethods: Dodo sells credit packages
 * and fiat checkouts, Alipay (一人付) redeems Alipay quota into credits, and
 * EZFP (易支付) takes CNY checkouts through the payment types in `ezfpTypes`.
 *
 * PaymentMethods 镜像 types.PaymentMethods：Dodo 出售充值包与法币结账，Alipay（一人付）
 * 把支付宝额度兑换为美元，EZFP（易支付）经 `ezfpTypes` 中的支付类型接收人民币结账。 */
export interface PaymentMethods {
  dodo: boolean;
  alipay: boolean;
  ezfp: boolean;
  ezfpTypes: EzfpPayType[];
}

/** defaultPaymentMethods is what a control plane that sends no
 * `payment_methods` offers: Dodo alone.
 *
 * defaultPaymentMethods 是不发送 `payment_methods` 的控制面所提供的：只有 Dodo。 */
export function defaultPaymentMethods(): PaymentMethods {
  return { dodo: true, alipay: false, ezfp: false, ezfpTypes: [] };
}

/** OrderProvider says which provider took an order: Dodo or EZFP checkout,
 * or 一人付 quota.
 *
 * OrderProvider 表示订单由哪个服务商受理：Dodo 或易支付结账，或一人付额度。 */
export type OrderProvider = "dodo" | "ezfp" | "opcpay";

/** ORDER_PROVIDERS is the closed set of order providers.
 *
 * ORDER_PROVIDERS 是订单服务商的封闭集合。 */
export const ORDER_PROVIDERS: readonly OrderProvider[] = ["dodo", "ezfp", "opcpay"];

/** CheckoutResult mirrors types.CheckoutResponse.
 *
 * CheckoutResult 镜像 types.CheckoutResponse。 */
export interface CheckoutResult {
  orderId: string;
  checkoutUrl: string;
}

/** LedgerEntry mirrors types.LedgerEntry. `tenantId` is "" on the tenant view.
 *
 * LedgerEntry 镜像 types.LedgerEntry。租户视图上 `tenantId` 为 ""。 */
export interface LedgerEntry {
  id: string;
  tenantId: string;
  kind: string;
  amountMicro: number;
  balanceAfterMicro: number;
  /** giftAmountMicro is the gift part of amountMicro (the rest is purchased)
   * and giftBalanceAfterMicro the gift part of balanceAfterMicro; 0 from a
   * control plane from before the split.
   *
   * giftAmountMicro 是 amountMicro 中赠送的部分（其余为购买），giftBalanceAfterMicro
   * 是 balanceAfterMicro 中赠送的部分；拆分之前的控制面为 0。 */
  giftAmountMicro: number;
  giftBalanceAfterMicro: number;
  ref: string;
  createdAt: string;
  /** periodStart, periodEnd and requestCount describe a usage entry sealed
   * by a control plane with token pricing (.scratch/token-pricing「余额账目」):
   * its first and last charge and how many charged requests. null and 0
   * otherwise.
   *
   * periodStart、periodEnd 与 requestCount 描述由带 token 计价的控制面封账的一条用量账目
   * （.scratch/token-pricing「余额账目」）：它的第一笔与最后一笔扣费，以及扣费请求数。
   * 其余情况为 null 与 0。 */
  periodStart: string | null;
  periodEnd: string | null;
  requestCount: number;
}

/** PendingUsage mirrors types.PendingUsage: usage already taken off the
 * balance but not yet sealed into a ledger entry. amountMicro is negative
 * like a usage entry's, so the latest entry's balance plus it is the
 * balance.
 *
 * PendingUsage 镜像 types.PendingUsage：已经从余额中扣除、但尚未封账成账目的用量。
 * amountMicro 与用量账目一样为负数，因此最新一条账目的余额加上它就是当前余额。 */
export interface PendingUsage {
  amountMicro: number;
  /** giftAmountMicro is the part of amountMicro taken from gift credits.
   * giftAmountMicro 是 amountMicro 中从赠送美元扣除的部分。 */
  giftAmountMicro: number;
  requestCount: number;
  since: string | null;
  last: string | null;
  sealAt: string | null;
}

/** LedgerPage is a ledger page and, for one tenant's ledger, its pending
 * usage.
 *
 * LedgerPage 是一页账目，以及（单一租户的账目时）尚未封账的用量。 */
export interface LedgerPage extends Page<LedgerEntry> {
  pendingUsage: PendingUsage | null;
}

/** CheckoutOrder mirrors types.CheckoutOrder. `tenantId` is "" on the tenant
 * view and `paymentId` is "" until the provider reports a payment. A
 * monthly-account order has `accountId` instead of `packageId`, and
 * `accountExpiresAt` once its payment granted the month. A presale order has
 * `presaleId` instead; paid, it waits without `accountExpiresAt` until an
 * operator assigns its account, which then sets `accountId` too.
 * `alipayAmount` is the Alipay units a presale order was paid with (0 for
 * Dodo); such an order has no refund. `refundableMinor` is, on the operator view, what of the payment is not
 * refunded yet. `provider` is who took the payment and `payType` the EZFP
 * type ("" otherwise); a control plane from before EZFP sends neither, so
 * the provider is read from `alipayAmount`. For an EZFP order `paymentId` is
 * the EZFP trade number.
 *
 * CheckoutOrder 镜像 types.CheckoutOrder。租户视图上 `tenantId` 为 ""，服务商报告
 * 付款之前 `paymentId` 为 ""。包月账号订单以 `accountId` 代替 `packageId`，付款开通后
 * 带 `accountExpiresAt`。预售订单改带 `presaleId`；付款后在运维分配账号之前没有
 * `accountExpiresAt`，分配后同时带上 `accountId`。`refundableMinor` 在运维视图中是付款
 * 尚未退款的金额。`provider` 是收款的服务商，`payType` 是易支付的支付类型（其他为 ""）；
 * 早于易支付的控制面两者都不发送，此时按 `alipayAmount` 推断服务商。易支付订单的
 * `paymentId` 是易支付交易号。 */
export interface CheckoutOrder {
  id: string;
  tenantId: string;
  packageId: string;
  accountId: string;
  accountExpiresAt: string | null;
  presaleId: string;
  alipayAmount: number;
  amountMinor: number;
  currency: string;
  creditsMicro: number;
  refundedMinor: number;
  refundableMinor: number;
  status: string;
  paymentId: string;
  provider: OrderProvider | string;
  payType: EzfpPayType | string;
  createdAt: string;
  updatedAt: string;
}

/** ModelPrice mirrors types.ModelPrice.
 *
 * ModelPrice 镜像 types.ModelPrice。 */
export interface ModelPrice {
  model: string;
  inputMicroPerMTok: number;
  outputMicroPerMTok: number;
  updatedBy: string;
  updatedAt: string;
}

/** BillingTenant mirrors types.BillingTenant.
 *
 * BillingTenant 镜像 types.BillingTenant。 */
export interface BillingTenant {
  id: string;
  name: string;
  status: string;
  /** ownerEmail is the owner's sign-in email; "" when the control plane
   * omits it (no owner, or an older control plane).
   *
   * ownerEmail 是 owner 的登录邮箱；控制面省略时（没有 owner 或控制面版本较旧）
   * 为 ""。 */
  ownerEmail: string;
  mode: BillingMode;
  balanceMicro: number;
  purchasedBalanceMicro: number;
  giftBalanceMicro: number;
  blocked: boolean;
  createdAt: string;
}

/** BillingSettings mirrors types.BillingSettingsResponse. `saved` is false
 * while the control plane's config file default stands in.
 *
 * BillingSettings 镜像 types.BillingSettingsResponse。仍由控制面配置文件的默认值代替时
 * `saved` 为 false。 */
export interface BillingSettings {
  signupGrantMicro: number;
  saved: boolean;
  updatedBy: string;
  updatedAt: string | null;
}

function fail(): never {
  throw new ApiError("contract");
}

export function record(value: unknown): Record<string, unknown> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    fail();
  }
  return value as Record<string, unknown>;
}

export function required(source: Record<string, unknown>, key: string): string {
  const value = source[key];
  if (typeof value !== "string" || value === "") {
    fail();
  }
  return value;
}

/** text reads a string that is always present but may be empty.
 *
 * text 读取一个总会出现、但可能为空的字符串。 */
export function text(source: Record<string, unknown>, key: string): string {
  const value = source[key];
  if (typeof value !== "string") {
    fail();
  }
  return value;
}

/** optionalText reads an `omitempty` string field; absent becomes "".
 *
 * optionalText 读取一个 `omitempty` 的字符串字段；缺席时为 ""。 */
function optionalText(source: Record<string, unknown>, key: string): string {
  const value = source[key];
  if (value === undefined) {
    return "";
  }
  if (typeof value !== "string") {
    fail();
  }
  return value;
}

export function timestamp(source: Record<string, unknown>, key: string): string {
  const value = required(source, key);
  if (Number.isNaN(Date.parse(value))) {
    fail();
  }
  return value;
}

/** integer reads a required safe integer, which may be negative: a ledger
 * amount is negative for a deduction.
 *
 * integer 读取一个必填的安全整数，可以为负：扣减的账目金额就是负数。 */
export function integer(source: Record<string, unknown>, key: string): number {
  const value = source[key];
  if (typeof value !== "number" || !Number.isSafeInteger(value)) {
    fail();
  }
  return value;
}

/** optionalCount reads an `omitempty` non-negative integer; absent is zero,
 * matching Go's encoding.
 *
 * optionalCount 读取一个 `omitempty` 的非负整数；缺席即为零，与 Go 的编码一致。 */
function optionalCount(source: Record<string, unknown>, key: string): number {
  const value = source[key];
  if (value === undefined || value === null) {
    return 0;
  }
  if (typeof value !== "number" || !Number.isSafeInteger(value) || value < 0) {
    fail();
  }
  return value;
}

/** optionalInteger reads an integer a control plane from before it was added
 * does not send; absent takes `fallback`.
 *
 * optionalInteger 读取一个较旧控制面不会发送的整数；缺席时取 `fallback`。 */
function optionalInteger(source: Record<string, unknown>, key: string, fallback: number): number {
  return source[key] === undefined ? fallback : integer(source, key);
}

export function count(source: Record<string, unknown>, key: string): number {
  const value = integer(source, key);
  if (value < 0) {
    fail();
  }
  return value;
}

export function boolean(source: Record<string, unknown>, key: string): boolean {
  const value = source[key];
  if (typeof value !== "boolean") {
    fail();
  }
  return value;
}

/** optionalBoolean reads a boolean field a control plane from before it was
 * added does not send; absent takes `fallback`.
 *
 * optionalBoolean 读取一个较旧控制面不会发送的布尔字段；缺席时取 `fallback`。 */
export function optionalBoolean(source: Record<string, unknown>, key: string, fallback: boolean): boolean {
  const value = source[key];
  if (value === undefined) {
    return fallback;
  }
  if (typeof value !== "boolean") {
    fail();
  }
  return value;
}

function mode(source: Record<string, unknown>, key: string): BillingMode {
  const value = source[key];
  if (!(BILLING_MODES as readonly unknown[]).includes(value)) {
    fail();
  }
  return value as BillingMode;
}

/** list reads an array field; absent or null is empty, because a Go nil slice
 * encodes as null.
 *
 * list 读取一个数组字段；缺席或 null 视为空，因为 Go 的 nil 切片会编码成 null。 */
export function list<T>(value: unknown, parse: (item: unknown) => T): T[] {
  if (value === undefined || value === null) {
    return [];
  }
  if (!Array.isArray(value)) {
    fail();
  }
  return value.map(parse);
}

/** page reads a `{items, next_cursor}` envelope. An absent or empty cursor
 * means the last page, mirroring contract.ts's parsePage.
 *
 * page 读取一个 `{items, next_cursor}` 信封。游标缺席或为空表示末页，与 contract.ts
 * 的 parsePage 一致。 */
export function page<T>(value: unknown, parse: (item: unknown) => T): Page<T> {
  const source = record(value);
  const cursor = source.next_cursor;
  if (cursor !== undefined && cursor !== null && typeof cursor !== "string") {
    fail();
  }
  return {
    items: list(source.items, parse),
    nextCursor: typeof cursor === "string" && cursor !== "" ? cursor : null,
  };
}

/** httpsLink reads a link the page will navigate to. Anything but an absolute
 * https URL is a contract violation: navigating to a `javascript:` or
 * relative value handed back by a compromised upstream would run in this
 * origin.
 *
 * httpsLink 读取一个页面将跳转过去的链接。除绝对 https URL 外一律视为契约违例：
 * 跳转到一个被攻破的上游交回的 `javascript:` 或相对地址，会在本源中执行。 */
export function httpsLink(source: Record<string, unknown>, key: string): string {
  const value = required(source, key);
  let parsed: URL;
  try {
    parsed = new URL(value);
  } catch {
    fail();
  }
  if (parsed.protocol !== "https:") {
    fail();
  }
  return value;
}

/** parseCreditPackage validates one types.CreditPackage.
 *
 * parseCreditPackage 校验一个 types.CreditPackage。 */
export function parseCreditPackage(value: unknown): CreditPackage {
  const source = record(value);
  const kind = source.kind;
  if (!(PACKAGE_KINDS as readonly unknown[]).includes(kind)) {
    fail();
  }
  return {
    id: required(source, "id"),
    name: required(source, "name"),
    kind: kind as PackageKind,
    creditsMicro: optionalCount(source, "credits_micro"),
    priceMinor: optionalCount(source, "price_minor"),
    currency: required(source, "currency"),
    creditsPerMinorUnitMicro: optionalCount(source, "credits_per_minor_unit_micro"),
    minAmountMinor: optionalCount(source, "min_amount_minor"),
    maxAmountMinor: optionalCount(source, "max_amount_minor"),
    active: boolean(source, "active"),
    sortOrder: integer(source, "sort_order"),
    dodoProductId: optionalText(source, "dodo_product_id"),
    dodoAvailable: optionalBoolean(source, "dodo_available", true),
    ezfpAvailable: optionalBoolean(source, "ezfp_available", false),
    createdAt: timestamp(source, "created_at"),
    updatedAt: timestamp(source, "updated_at"),
  };
}

/** parseCreditPackages validates GET /operator/v1/billing/packages.
 *
 * parseCreditPackages 校验 GET /operator/v1/billing/packages。 */
export function parseCreditPackages(value: unknown): CreditPackage[] {
  return list(record(value).items, parseCreditPackage);
}

/** Catalog mirrors types.CatalogResponse, the public purchase information.
 *
 * Catalog 镜像 types.CatalogResponse，即公开的购买信息。 */
export interface Catalog {
  packages: Pick<CreditPackage, "id" | "name" | "kind" | "creditsMicro" | "priceMinor" | "currency" | "minAmountMinor" | "maxAmountMinor">[];
  accounts: { id: string; name: string; priceMinor: number; currency: string }[];
  /** `remaining` is the number of places still open; null from a control
   * plane from before it was sent.
   *
   * `remaining` 是仍未被占用的名额数；早于该字段的控制面不发送，此时为 null。 */
  presales: { id: string; kind: "claude" | "codex"; name: string; priceMinor: number; currency: string; available: boolean; remaining: number | null }[];
  prices: (Pick<ModelPrice, "model" | "inputMicroPerMTok" | "outputMicroPerMTok"> & {
    cachePrices: Partial<Record<(typeof MODEL_CACHE_PRICE_METERS)[number], number>>;
  })[];
}

/** parseCatalog validates GET /billing/v1/catalog.
 *
 * parseCatalog 校验 GET /billing/v1/catalog。 */
export function parseCatalog(value: unknown): Catalog {
  const source = record(value);
  return {
    packages: list(source.packages, item => {
      const pkg = record(item);
      const kind = pkg.kind;
      if (!(PACKAGE_KINDS as readonly unknown[]).includes(kind)) {
        fail();
      }
      return {
        id: required(pkg, "id"),
        name: required(pkg, "name"),
        kind: kind as PackageKind,
        creditsMicro: optionalCount(pkg, "credits_micro"),
        priceMinor: optionalCount(pkg, "price_minor"),
        currency: required(pkg, "currency"),
        minAmountMinor: optionalCount(pkg, "min_amount_minor"),
        maxAmountMinor: optionalCount(pkg, "max_amount_minor"),
      };
    }),
    accounts: list(source.accounts, item => {
      const account = record(item);
      const priceMinor = count(account, "price_minor");
      const currency = required(account, "currency");
      if (priceMinor <= 0 || !/^[A-Z]{3}$/.test(currency)) {
        fail();
      }
      return { id: required(account, "id"), name: required(account, "name"), priceMinor, currency };
    }),
    presales: list(source.presales, item => {
      const presale = record(item);
      const priceMinor = count(presale, "price_minor");
      const currency = required(presale, "currency");
      const kind = presale.kind;
      if (priceMinor <= 0 || !/^[A-Z]{3}$/.test(currency) || (kind !== "claude" && kind !== "codex")) {
        fail();
      }
      const remaining = presale.remaining === undefined || presale.remaining === null ? null : count(presale, "remaining");
      return { id: required(presale, "id"), kind, name: required(presale, "name"), priceMinor, currency, available: boolean(presale, "available"), remaining };
    }),
    prices: list(source.prices, entry => {
      const price = record(entry);
      const cachePrices: Catalog["prices"][number]["cachePrices"] = {};
      for (const item of list(price.items, record)) {
        const meter = MODEL_CACHE_PRICE_METERS.find(meter => meter === item.meter);
        if (meter && (item.variant == null || item.variant === "") && optionalCount(item, "above_input_tokens") === 0) {
          cachePrices[meter] = count(item, "price_micro_per_m");
        }
      }
      return {
        model: required(price, "model"),
        inputMicroPerMTok: count(price, "input_micro_per_mtok"),
        outputMicroPerMTok: count(price, "output_micro_per_mtok"),
        cachePrices,
      };
    }),
  };
}

/** parseBillingOverview validates GET /admin/v1/billing.
 *
 * parseBillingOverview 校验 GET /admin/v1/billing。 */
export function parseBillingOverview(value: unknown): BillingOverview {
  const source = record(value);
  const balanceMicro = integer(source, "balance_micro");
  return {
    mode: mode(source, "mode"),
    balanceMicro,
    purchasedBalanceMicro: optionalInteger(source, "purchased_balance_micro", balanceMicro),
    giftBalanceMicro: optionalInteger(source, "gift_balance_micro", 0),
    blocked: boolean(source, "blocked"),
    hasCustomer: boolean(source, "has_customer"),
    packages: list(source.packages, parseCreditPackage),
    paymentMethods: parsePaymentMethods(source.payment_methods),
  };
}

/** parsePaymentMethods reads types.PaymentMethods. A control plane from
 * before Alipay sends none and offers Dodo alone; one from before EZFP sends
 * no `ezfp` (read as off) and no `ezfp_types` (read as none). Unknown EZFP
 * types are dropped, so a newer control plane cannot make an unrenderable
 * button.
 *
 * parsePaymentMethods 读取 types.PaymentMethods。早于支付宝的控制面不发送该字段，
 * 此时只提供 Dodo；早于易支付的控制面不发送 `ezfp`（视为关闭）与 `ezfp_types`（视为
 * 空）。未知的易支付类型会被丢弃，较新的控制面因此不会造出无法渲染的按钮。 */
export function parsePaymentMethods(value: unknown): PaymentMethods {
  if (value === undefined) {
    return defaultPaymentMethods();
  }
  const source = record(value);
  return {
    dodo: boolean(source, "dodo"),
    alipay: boolean(source, "alipay"),
    ezfp: optionalBoolean(source, "ezfp", false),
    ezfpTypes: parseEzfpTypes(source.ezfp_types),
  };
}

function parseEzfpTypes(value: unknown): EzfpPayType[] {
  const types: EzfpPayType[] = [];
  for (const item of list(value, (entry) => entry)) {
    if ((EZFP_PAY_TYPES as readonly unknown[]).includes(item) && !types.includes(item as EzfpPayType)) {
      types.push(item as EzfpPayType);
    }
  }
  return types;
}

/** parseCheckout validates POST /admin/v1/billing/checkout.
 *
 * parseCheckout 校验 POST /admin/v1/billing/checkout。 */
export function parseCheckout(value: unknown): CheckoutResult {
  const source = record(value);
  return { orderId: required(source, "order_id"), checkoutUrl: httpsLink(source, "checkout_url") };
}

/** parsePortalLink validates POST /admin/v1/billing/portal and returns the
 * one-time link.
 *
 * parsePortalLink 校验 POST /admin/v1/billing/portal 并返回一次性链接。 */
export function parsePortalLink(value: unknown): string {
  return httpsLink(record(value), "url");
}

/** parseLedgerEntry validates one types.LedgerEntry.
 *
 * parseLedgerEntry 校验一个 types.LedgerEntry。 */
export function parseLedgerEntry(value: unknown): LedgerEntry {
  const source = record(value);
  return {
    id: required(source, "id"),
    tenantId: optionalText(source, "tenant_id"),
    kind: required(source, "kind"),
    amountMicro: integer(source, "amount_micro"),
    balanceAfterMicro: integer(source, "balance_after_micro"),
    giftAmountMicro: optionalInteger(source, "gift_amount_micro", 0),
    giftBalanceAfterMicro: optionalInteger(source, "gift_balance_after_micro", 0),
    ref: text(source, "ref"),
    createdAt: timestamp(source, "created_at"),
    periodStart: optionalTimestamp(source, "period_start"),
    periodEnd: optionalTimestamp(source, "period_end"),
    requestCount: optionalCount(source, "request_count"),
  };
}

/** optionalTimestamp reads an `omitempty` timestamp; absent is null.
 * optionalTimestamp 读取一个 `omitempty` 的时间戳；缺席为 null。 */
function optionalTimestamp(source: Record<string, unknown>, key: string): string | null {
  const value = source[key];
  return value === undefined || value === null ? null : timestamp(source, key);
}

/** parsePendingUsage validates a types.PendingUsage.
 * parsePendingUsage 校验一个 types.PendingUsage。 */
export function parsePendingUsage(value: unknown): PendingUsage {
  const source = record(value);
  return {
    amountMicro: integer(source, "amount_micro"),
    giftAmountMicro: optionalInteger(source, "gift_amount_micro", 0),
    requestCount: count(source, "request_count"),
    since: optionalTimestamp(source, "since"),
    last: optionalTimestamp(source, "last"),
    sealAt: optionalTimestamp(source, "seal_at"),
  };
}

/** parseLedgerPage validates one page of the ledger and, on one tenant's
 * ledger, its pending usage.
 *
 * parseLedgerPage 校验一页账目，以及单一租户账目的尚未封账用量。 */
export function parseLedgerPage(value: unknown): LedgerPage {
  const pending = record(value).pending_usage;
  return {
    ...page(value, parseLedgerEntry),
    pendingUsage: pending === undefined || pending === null ? null : parsePendingUsage(pending),
  };
}

/** parseCheckoutOrder validates one types.CheckoutOrder.
 *
 * parseCheckoutOrder 校验一个 types.CheckoutOrder。 */
export function parseCheckoutOrder(value: unknown): CheckoutOrder {
  const source = record(value);
  const accountId = optionalText(source, "account_id");
  const presaleId = optionalText(source, "presale_id");
  const alipayAmount = optionalCount(source, "alipay_amount");
  return {
    id: required(source, "id"),
    tenantId: optionalText(source, "tenant_id"),
    packageId: accountId === "" && presaleId === "" ? required(source, "package_id") : text(source, "package_id"),
    accountId,
    accountExpiresAt: source.account_expires_at === undefined || source.account_expires_at === null ? null : timestamp(source, "account_expires_at"),
    presaleId,
    alipayAmount,
    amountMinor: count(source, "amount_minor"),
    currency: required(source, "currency"),
    creditsMicro: count(source, "credits_micro"),
    refundedMinor: count(source, "refunded_minor"),
    refundableMinor: optionalCount(source, "refundable_minor"),
    status: required(source, "status"),
    paymentId: optionalText(source, "payment_id"),
    provider: orderProvider(source, alipayAmount),
    payType: orderPayType(source),
    createdAt: timestamp(source, "created_at"),
    updatedAt: timestamp(source, "updated_at"),
  };
}

/** orderProvider reads `provider`; absent (a control plane from before EZFP)
 * is derived from the Alipay amount: quota-paid is 一人付, anything else Dodo.
 * A provider this Console does not know is kept as sent, like an unknown
 * status, so a newer control plane cannot break the order list.
 *
 * orderProvider 读取 `provider`；缺席（早于易支付的控制面）时按支付宝额度推断：以额度
 * 支付的是一人付，其余是 Dodo。本 Console 不认识的服务商按原值保留（与未知状态一样），
 * 使较新的控制面不会让订单列表失效。 */
function orderProvider(source: Record<string, unknown>, alipayAmount: number): string {
  const value = source.provider;
  if (value === undefined) {
    return alipayAmount > 0 ? "opcpay" : "dodo";
  }
  if (typeof value !== "string" || value === "") {
    fail();
  }
  return value;
}

function orderPayType(source: Record<string, unknown>): string {
  const value = source.pay_type;
  if (value === undefined) {
    return "";
  }
  if (typeof value !== "string") {
    fail();
  }
  return value;
}

/** parseOrderPage validates one page of checkout orders.
 *
 * parseOrderPage 校验一页结账订单。 */
export function parseOrderPage(value: unknown): Page<CheckoutOrder> {
  return page(value, parseCheckoutOrder);
}

function parseBillingTenant(value: unknown): BillingTenant {
  const source = record(value);
  const balanceMicro = integer(source, "balance_micro");
  return {
    id: required(source, "id"),
    name: text(source, "name"),
    status: required(source, "status"),
    ownerEmail: optionalText(source, "owner_email"),
    mode: mode(source, "mode"),
    balanceMicro,
    purchasedBalanceMicro: optionalInteger(source, "purchased_balance_micro", balanceMicro),
    giftBalanceMicro: optionalInteger(source, "gift_balance_micro", 0),
    blocked: boolean(source, "blocked"),
    createdAt: timestamp(source, "created_at"),
  };
}

/** parseBillingTenants validates one page of GET /operator/v1/billing/tenants.
 *
 * parseBillingTenants 校验 GET /operator/v1/billing/tenants 的一页。 */
export function parseBillingTenants(value: unknown): Page<BillingTenant> {
  return page(value, parseBillingTenant);
}

/** parseBillingSettings validates GET and PUT /operator/v1/billing/settings.
 *
 * parseBillingSettings 校验 GET 与 PUT /operator/v1/billing/settings。 */
export function parseBillingSettings(value: unknown): BillingSettings {
  const source = record(value);
  return {
    signupGrantMicro: count(source, "signup_grant_micro"),
    saved: boolean(source, "saved"),
    updatedBy: optionalText(source, "updated_by"),
    updatedAt: optionalTimestamp(source, "updated_at"),
  };
}

/** settingsRequest validates a signup grant typed in whole or fractional
 * credits and builds types.BillingSettingsRequest. Zero is allowed: it turns
 * the grant off.
 *
 * settingsRequest 校验以点为单位输入的注册赠送美元（可带小数），并构造
 * types.BillingSettingsRequest。允许为零：表示关闭赠送。 */
export function settingsRequest(draft: { signupGrant: string }):
  | { request: { signup_grant_micro: number }; problem: null }
  | { request: null; problem: "signup_grant" } {
  const amount = parseCreditsInput(draft.signupGrant, { allowNegative: false });
  if (amount === null || amount < 0) return { request: null, problem: "signup_grant" };
  return { request: { signup_grant_micro: amount }, problem: null };
}

/** currencyDigits returns how many minor-unit digits a currency has, as
 * Intl knows it: 2 for USD, 0 for JPY, 3 for BHD. An unknown code falls back
 * to 2 rather than throwing, so one odd row cannot break a page.
 *
 * currencyDigits 返回某货币最小单位的小数位数，以 Intl 的认识为准：USD 为 2，JPY 为
 * 0，BHD 为 3。未知代码回退为 2 而不是抛错，免得一行异常数据拖垮整页。 */
export function currencyDigits(currency: string): number {
  try {
    return new Intl.NumberFormat("en", { style: "currency", currency }).resolvedOptions().maximumFractionDigits ?? 2;
  } catch {
    return 2;
  }
}

/** formatMoney renders an amount in minor units as currency.
 *
 * formatMoney 把以最小单位计的金额渲染为货币。 */
export function formatMoney(minor: number, currency: string, locale: string): string {
  const digits = currencyDigits(currency);
  const major = minor / 10 ** digits;
  try {
    return new Intl.NumberFormat(locale, {
      style: "currency",
      currency,
      minimumFractionDigits: digits,
      maximumFractionDigits: digits,
    }).format(major);
  } catch {
    return `${major.toFixed(digits)} ${currency}`;
  }
}

/** formatCredits renders micro-credits as credits with up to six fraction
 * digits, so a sub-credit usage charge is never displayed as zero.
 *
 * formatCredits 把 micro 点渲染为美元，最多六位小数，这样不足一点的用量扣费不会被
 * 显示成零。 */
export function formatCredits(micro: number, locale: string): string {
  return new Intl.NumberFormat(locale, { maximumFractionDigits: 6 }).format(micro / MICRO_PER_CREDIT);
}

/** formatCreditsUsd displays credits at one dollar of model usage per credit.
 * Primary amounts use the narrow currency symbol and omit fractional padding.
 *
 * formatCreditsUsd 按 1 点可抵 1 美元模型用量展示点数。主金额使用简短货币符号，小数不补零。 */
export function formatCreditsUsd(
  micro: number,
  locale: string,
  display: "usage" | "amount" = "usage",
): string {
  const whole = micro % MICRO_PER_CREDIT === 0;
  return new Intl.NumberFormat(locale, {
    style: "currency",
    currency: "USD",
    currencyDisplay: display === "amount" ? "narrowSymbol" : "symbol",
    minimumFractionDigits: display === "amount" || whole ? 0 : 2,
    maximumFractionDigits: 6,
  }).format(micro / MICRO_PER_CREDIT);
}

/** formatSignedCredits is formatCredits with an explicit sign, for ledger
 * amounts.
 *
 * formatSignedCredits 是带显式正负号的 formatCredits，用于账目金额。 */
export function formatSignedCredits(micro: number, locale: string): string {
  return new Intl.NumberFormat(locale, { maximumFractionDigits: 6, signDisplay: "exceptZero" }).format(micro / MICRO_PER_CREDIT);
}

/** parseScaled turns a decimal string into an integer scaled by 10^digits,
 * using string arithmetic so "0.1" is exactly 100000 micro rather than a
 * float that rounds. It returns null for anything that is not a plain
 * decimal, has more fraction digits than the scale, or does not fit a safe
 * integer. Both "." and "," are accepted as the decimal separator.
 *
 * parseScaled 把十进制字符串转换为放大 10^digits 倍的整数，采用字符串运算，因此
 * "0.1" 恰好是 100000 micro，而不是一个会舍入的浮点数。不是普通十进制数、小数位
 * 多于精度或超出安全整数范围的输入，一律返回 null。"." 与 "," 都可作小数点。 */
export function parseScaled(raw: string, digits: number, options: { allowNegative?: boolean } = {}): number | null {
  const match = /^([+-]?)(\d+)(?:[.,](\d*))?$/.exec(raw.trim());
  if (!match) {
    return null;
  }
  const [, sign, whole, fraction = ""] = match;
  if (sign === "-" && !options.allowNegative) {
    return null;
  }
  if (fraction.length > digits) {
    return null;
  }
  const scaled = Number(`${whole}${fraction.padEnd(digits, "0")}`);
  if (!Number.isSafeInteger(scaled)) {
    return null;
  }
  return sign === "-" ? -scaled : scaled;
}

/** formatScaled is parseScaled's inverse, for filling an edit form with a
 * stored value: no grouping, no trailing zeros, "." as the separator.
 *
 * formatScaled 是 parseScaled 的逆运算，用于把已存储的值填回编辑表单：不分组、
 * 不带末尾零、以 "." 为小数点。 */
export function formatScaled(value: number, digits: number): string {
  const sign = value < 0 ? "-" : "";
  const abs = Math.abs(value);
  const scale = 10 ** digits;
  const whole = Math.floor(abs / scale);
  const fraction = String(abs % scale).padStart(digits, "0").replace(/0+$/, "");
  return `${sign}${whole}${fraction === "" ? "" : `.${fraction}`}`;
}

/** parseCreditsInput reads a credit amount typed in credits and returns
 * micro-credits, or null.
 *
 * parseCreditsInput 读取以点为单位输入的美元并返回 micro 点，无效时返回 null。 */
export function parseCreditsInput(raw: string, options: { allowNegative?: boolean } = {}): number | null {
  return parseScaled(raw, 6, options);
}

/** parseMoneyInput reads an amount typed in the currency's major unit and
 * returns minor units, or null — "12.5" USD is 1250, "1000" JPY is 1000, and
 * "12.5" JPY is invalid because JPY has no minor unit.
 *
 * parseMoneyInput 读取以货币主单位输入的金额并返回最小单位，无效时返回 null——
 * "12.5" USD 为 1250，"1000" JPY 为 1000，而 "12.5" JPY 无效，因为 JPY 没有更小的单位。 */
export function parseMoneyInput(raw: string, currency: string): number | null {
  return parseScaled(raw, currencyDigits(currency));
}

/** customCredits returns the micro-credits an amount buys from a custom
 * package, or null when the product overflows a safe integer.
 *
 * customCredits 返回某金额从自定义充值包可购得的 micro 点；乘积超出安全整数时返回 null。 */
export function customCredits(pkg: Pick<CreditPackage, "creditsPerMinorUnitMicro">, amountMinor: number): number | null {
  const credits = amountMinor * pkg.creditsPerMinorUnitMicro;
  return Number.isSafeInteger(credits) ? credits : null;
}

/** AmountProblem says why a custom amount cannot be bought.
 *
 * AmountProblem 说明一个自定义金额为何无法购买。 */
export type AmountProblem = "invalid" | "below_min" | "above_max";

/** customAmountProblem checks a typed amount against a custom package's range,
 * the same check model.CreditPackage.Credits makes on the server.
 *
 * customAmountProblem 依充值包的范围检查输入的金额，与服务端
 * model.CreditPackage.Credits 做的检查相同。 */
export function customAmountProblem(
  pkg: Pick<CreditPackage, "currency" | "minAmountMinor" | "maxAmountMinor" | "creditsPerMinorUnitMicro">,
  raw: string
): { amountMinor: number; problem: null } | { amountMinor: null; problem: AmountProblem } {
  const amountMinor = parseMoneyInput(raw, pkg.currency);
  if (amountMinor === null || amountMinor <= 0 || customCredits(pkg, amountMinor) === null) {
    return { amountMinor: null, problem: "invalid" };
  }
  if (amountMinor < pkg.minAmountMinor) {
    return { amountMinor: null, problem: "below_min" };
  }
  if (amountMinor > pkg.maxAmountMinor) {
    return { amountMinor: null, problem: "above_max" };
  }
  return { amountMinor, problem: null };
}

/** CheckoutBody is types.CheckoutRequest as sent: `provider` and `pay_type`
 * appear only for an EZFP checkout.
 *
 * CheckoutBody 是实际发送的 types.CheckoutRequest：`provider` 与 `pay_type` 只在易支付
 * 结账时出现。 */
export type CheckoutBody = { package_id: string; amount_minor?: number; provider?: "ezfp"; pay_type?: EzfpPayType };

/** checkoutBody builds types.CheckoutRequest. A fixed package never carries
 * an amount: the control plane rejects one, because its price is the
 * package's, not the buyer's. `choice` defaults to Dodo, which adds nothing.
 *
 * checkoutBody 构造 types.CheckoutRequest。固定充值包从不携带金额：控制面会拒绝它，
 * 因为价格属于充值包而不是购买者。`choice` 缺省为 Dodo，此时不附加任何字段。 */
export function checkoutBody(pkg: Pick<CreditPackage, "id" | "kind">, amountMinor: number | null, choice?: PayChoice): CheckoutBody {
  const body: CheckoutBody = pkg.kind === "fixed" || amountMinor === null
    ? { package_id: pkg.id }
    : { package_id: pkg.id, amount_minor: amountMinor };
  return withPayChoice(body, choice);
}

/** PackageDraft is the operator's package form, as typed: credits in credits
 * and money in major units.
 *
 * PackageDraft 是运维的充值包表单原样输入：美元以点计，金额以主单位计。 */
export interface PackageDraft {
  name: string;
  kind: PackageKind;
  dodoProductId: string;
  currency: string;
  credits: string;
  price: string;
  creditsPerMinorUnit: string;
  minAmount: string;
  maxAmount: string;
  active: boolean;
  sortOrder: string;
}

/** PackageRequest mirrors types.CreditPackageRequest, which rejects unknown
 * fields, so this shape carries exactly its keys.
 *
 * PackageRequest 镜像 types.CreditPackageRequest；该请求拒绝未知字段，因此这里恰好
 * 只携带它的那些键。 */
export interface PackageRequest {
  name: string;
  kind: PackageKind;
  dodo_product_id: string;
  credits_micro: number;
  price_minor: number;
  currency: string;
  credits_per_minor_unit_micro: number;
  min_amount_minor: number;
  max_amount_minor: number;
  active: boolean;
  sort_order: number;
}

/** PackageProblem names the first field a package draft gets wrong.
 *
 * PackageProblem 指出充值包草稿里第一个出错的字段。 */
export type PackageProblem = "name" | "product" | "currency" | "credits" | "price" | "rate" | "range" | "sort_order";

/** emptyPackageDraft is a new package form.
 *
 * emptyPackageDraft 是一份新建充值包的表单。 */
export function emptyPackageDraft(): PackageDraft {
  return {
    name: "", kind: "fixed", dodoProductId: "", currency: "USD", credits: "", price: "",
    creditsPerMinorUnit: "", minAmount: "", maxAmount: "", active: true, sortOrder: "0",
  };
}

/** packageDraft fills the form from a stored package, so editing starts from
 * what the server holds.
 *
 * packageDraft 用已存储的充值包填充表单，让编辑从服务端持有的值开始。 */
export function packageDraft(pkg: CreditPackage): PackageDraft {
  const digits = currencyDigits(pkg.currency);
  const fixed = pkg.kind === "fixed";
  return {
    name: pkg.name,
    kind: pkg.kind,
    dodoProductId: pkg.dodoProductId,
    currency: pkg.currency,
    credits: fixed ? formatScaled(pkg.creditsMicro, 6) : "",
    price: fixed ? formatScaled(pkg.priceMinor, digits) : "",
    creditsPerMinorUnit: fixed ? "" : formatScaled(pkg.creditsPerMinorUnitMicro, 6),
    minAmount: fixed ? "" : formatScaled(pkg.minAmountMinor, digits),
    maxAmount: fixed ? "" : formatScaled(pkg.maxAmountMinor, digits),
    active: pkg.active,
    sortOrder: String(pkg.sortOrder),
  };
}

function runes(value: string): number {
  return Array.from(value).length;
}

/** packageRequest validates a draft with the rules packageFromInput applies
 * and builds the request. The fields of the other kind are sent as zero,
 * which the control plane requires rather than tolerates.
 *
 * packageRequest 按 packageFromInput 的规则校验草稿并构造请求。另一种类型的字段以零
 * 发送——这是控制面的要求，而不只是它能容忍的写法。 */
export function packageRequest(draft: PackageDraft): { request: PackageRequest; problem: null } | { request: null; problem: PackageProblem } {
  const name = draft.name.trim();
  const product = draft.dodoProductId.trim();
  const currency = draft.currency.trim();
  if (name === "" || runes(name) > MAX_TEXT_RUNES || new TextEncoder().encode(name).length > 4 * MAX_TEXT_RUNES) return { request: null, problem: "name" };
  // A CNY package may leave the Dodo product blank: it can then be bought
  // through EZFP only. CNY 充值包可以不填 Dodo 产品：此时只能经易支付购买。
  if ((product === "" && currency !== EZFP_CURRENCY) || new TextEncoder().encode(product).length > MAX_PRODUCT_ID_BYTES) return { request: null, problem: "product" };
  if (!isSupportedCurrency(currency)) return { request: null, problem: "currency" };
  const sortOrder = parseScaled(draft.sortOrder, 0, { allowNegative: true });
  const base = {
    name, kind: draft.kind, dodo_product_id: product, currency, active: draft.active,
    credits_micro: 0, price_minor: 0, credits_per_minor_unit_micro: 0, min_amount_minor: 0, max_amount_minor: 0,
  };
  if (draft.kind === "fixed") {
    const credits = parseCreditsInput(draft.credits);
    if (credits === null || credits <= 0) return { request: null, problem: "credits" };
    const price = parseMoneyInput(draft.price, currency);
    if (price === null || price <= 0) return { request: null, problem: "price" };
    if (sortOrder === null) return { request: null, problem: "sort_order" };
    return { request: { ...base, credits_micro: credits, price_minor: price, sort_order: sortOrder }, problem: null };
  }
  const rate = parseCreditsInput(draft.creditsPerMinorUnit);
  if (rate === null || rate <= 0) return { request: null, problem: "rate" };
  const min = parseMoneyInput(draft.minAmount, currency);
  const max = parseMoneyInput(draft.maxAmount, currency);
  if (min === null || max === null || min <= 0 || max < min || !Number.isSafeInteger(max * rate)) {
    return { request: null, problem: "range" };
  }
  if (sortOrder === null) return { request: null, problem: "sort_order" };
  return {
    request: { ...base, credits_per_minor_unit_micro: rate, min_amount_minor: min, max_amount_minor: max, sort_order: sortOrder },
    problem: null,
  };
}

/** AdjustProblem names what a balance adjustment draft gets wrong.
 *
 * AdjustProblem 指出余额调整草稿哪里出错。 */
export type AdjustProblem = "amount" | "reason";

/** adjustRequest validates an adjustment typed in credits (negative to
 * deduct) and builds types.CreditAdjustRequest. Zero is refused, as on the
 * server: an adjustment that changes nothing would only add a ledger row.
 *
 * adjustRequest 校验以点为单位输入的调整（为负则扣减），并构造
 * types.CreditAdjustRequest。与服务端一致拒绝零：什么都不改变的调整只会多出一行账目。 */
export function adjustRequest(draft: { amount: string; reason: string; creditType?: CreditType }):
  | { request: { amount_micro: number; credit_type: CreditType; reason: string }; problem: null }
  | { request: null; problem: AdjustProblem } {
  const amount = parseCreditsInput(draft.amount, { allowNegative: true });
  if (amount === null || amount === 0) return { request: null, problem: "amount" };
  const reason = draft.reason.trim();
  if (reason === "" || runes(reason) > MAX_TEXT_RUNES || new TextEncoder().encode(reason).length > MAX_TEXT_RUNES) {
    return { request: null, problem: "reason" };
  }
  return { request: { amount_micro: amount, credit_type: draft.creditType ?? "gift", reason }, problem: null };
}

/** isPaymentReturn reports whether the page was reached from the provider's
 * return redirect, which appends `status` (and `payment_id`). It is a hint to
 * start watching for the server's confirmation and nothing more: the value
 * of `status` is never read as an outcome, because anyone can type it.
 *
 * isPaymentReturn 报告页面是否由服务商的回跳到达——回跳会附加 `status`（以及
 * `payment_id`）。它只是开始等待服务端确认的提示，别无其他：`status` 的取值从不被
 * 当作结果读取，因为任何人都可以手动输入它。 */
export function isPaymentReturn(params: Readonly<Record<string, string | string[] | undefined>>): boolean {
  return params.status !== undefined || params.payment_id !== undefined;
}

/** EZFP_ORDER_ID is the shape of an order id the control plane issues:
 * `ord_` and 32 lowercase hex digits (a UUIDv7), or 28 for an order created
 * before ids became UUIDv7, which may still be awaiting payment.
 *
 * EZFP_ORDER_ID 是控制面签发的订单 id 的形状：`ord_` 加 32 位小写十六进制（UUIDv7）；
 * id 改为 UUIDv7 之前创建的订单是 28 位，可能仍在等待付款，因此也接受。 */
const EZFP_ORDER_ID = /^ord_(?:[0-9a-f]{32}|[0-9a-f]{28})$/;

/** ezfpReturnOrderId reads the order id off an EZFP return redirect, or
 * null when the page was not reached that way. EZFP appends its own
 * parameters (`out_trade_no` is our order id, `trade_no` its trade number)
 * to the configured return URL. They are a hint and nothing more: the id only
 * says which order to ask the control plane to re-check, and every other
 * parameter, `trade_status` and `sign` included, is ignored because anyone
 * can type them.
 *
 * ezfpReturnOrderId 从易支付的回跳中读取订单 id；页面不是这样到达时返回 null。易支付
 * 会把自己的参数（`out_trade_no` 是我们的订单 id，`trade_no` 是它的交易号）附加到配置
 * 的回跳地址上。它们只是提示，别无其他：订单 id 只说明要请求控制面复核哪一笔订单，其余
 * 参数（包括 `trade_status` 与 `sign`）一律忽略，因为任何人都可以手动输入。 */
export function ezfpReturnOrderId(params: Readonly<Record<string, string | string[] | undefined>>): string | null {
  const order = params.out_trade_no;
  const trade = params.trade_no;
  if (typeof order !== "string" || typeof trade !== "string" || trade === "" || !EZFP_ORDER_ID.test(order)) {
    return null;
  }
  return order;
}

/** PollOutcome is how a bounded poll ended.
 *
 * PollOutcome 是一次有界轮询的结束方式。 */
export type PollOutcome = "settled" | "exhausted" | "aborted";

/** PollOptions configures pollUntilSettled. `read` and `sleep` are injected
 * so a test drives the loop without a network or a clock.
 *
 * PollOptions 配置 pollUntilSettled。`read` 与 `sleep` 由外部注入，测试因此无需网络
 * 或真实时钟即可驱动循环。 */
export interface PollOptions<T> {
  read: (signal: AbortSignal) => Promise<T>;
  sleep: (ms: number, signal: AbortSignal) => Promise<void>;
  settled: (value: T) => boolean;
  onResult: (value: T) => void;
  signal: AbortSignal;
  intervalMs?: number;
  maxAttempts?: number;
  /** giveUp reports a failure that more attempts cannot fix — billing
   * switched off (404), the session gone (401) — so the poll ends at once.
   *
   * giveUp 报告再试也无济于事的失败——计费已关闭（404）、会话已失效（401）——
   * 此时轮询立即结束。 */
  giveUp?: (error: unknown) => boolean;
}

/** POLL_INTERVAL_MS and POLL_MAX_ATTEMPTS bound the wait after a payment
 * return to about half a minute: long enough for a webhook that is on time,
 * short enough that an abandoned tab does not keep asking.
 *
 * POLL_INTERVAL_MS 与 POLL_MAX_ATTEMPTS 把支付回跳后的等待限定在半分钟左右：足够一个
 * 准时的 webhook 到达，又短到不会让一个被遗忘的标签页一直问下去。 */
export const POLL_INTERVAL_MS = 3_000;
export const POLL_MAX_ATTEMPTS = 10;

/** pollUntilSettled reads up to `maxAttempts` times, `intervalMs` apart,
 * handing each result to `onResult` and stopping early once `settled` says
 * the server has confirmed an outcome. A failed read counts as an attempt
 * and does not end the loop, since one dropped request says nothing about the
 * payment — unless `giveUp` says retrying cannot help. It never polls without
 * bound.
 *
 * pollUntilSettled 最多读取 `maxAttempts` 次，每次间隔 `intervalMs`，把每次结果交给
 * `onResult`，一旦 `settled` 表明服务端已确认结果就提前停止。读取失败计为一次尝试，
 * 但不结束循环，因为一次丢失的请求说明不了付款的任何情况——除非 `giveUp` 表明再试
 * 也无济于事。它绝不无界轮询。 */
export async function pollUntilSettled<T>(options: PollOptions<T>): Promise<PollOutcome> {
  const interval = options.intervalMs ?? POLL_INTERVAL_MS;
  const attempts = options.maxAttempts ?? POLL_MAX_ATTEMPTS;
  for (let attempt = 0; attempt < attempts; attempt += 1) {
    if (attempt > 0) {
      await options.sleep(interval, options.signal);
    }
    if (options.signal.aborted) {
      return "aborted";
    }
    try {
      const value = await options.read(options.signal);
      if (options.signal.aborted) {
        return "aborted";
      }
      options.onResult(value);
      if (options.settled(value)) {
        return "settled";
      }
    } catch (error) {
      if (options.signal.aborted) {
        return "aborted";
      }
      if (options.giveUp?.(error)) {
        return "exhausted";
      }
    }
  }
  return "exhausted";
}

/** abortableSleep waits `ms`, resolving early when `signal` aborts. It is the
 * default `sleep` for pollUntilSettled in the browser.
 *
 * abortableSleep 等待 `ms` 毫秒，`signal` 中止时提前 resolve。它是浏览器里
 * pollUntilSettled 默认使用的 `sleep`。 */
export function abortableSleep(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    if (signal.aborted) {
      resolve();
      return;
    }
    const timer = setTimeout(() => {
      signal.removeEventListener("abort", stop);
      resolve();
    }, ms);
    function stop() {
      clearTimeout(timer);
      resolve();
    }
    signal.addEventListener("abort", stop, { once: true });
  });
}
