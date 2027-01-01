import { test } from "node:test";
import assert from "node:assert/strict";

import {
  abortableSleep,
  adjustRequest,
  checkoutBody,
  currencyDigits,
  customAmountProblem,
  customCredits,
  emptyPackageDraft,
  ezfpReturnOrderId,
  formatCredits,
  formatMoney,
  formatScaled,
  formatSignedCredits,
  isPaymentReturn,
  packageDraft,
  packageRequest,
  parseBillingOverview,
  parseBillingTenants,
  parseCatalog,
  parseCheckout,
  parseCreditPackage,
  parseCreditPackages,
  parseCreditsInput,
  parseLedgerPage,
  parseMoneyInput,
  parsePaymentMethods,
  parseOrderPage,
  parsePortalLink,
  pollUntilSettled,
  type CreditPackage,
  type PackageDraft,
} from "./billing.ts";
import { ApiError } from "./errors.ts";

const at = "2026-10-29T00:00:00Z";
const fixedWire = { id: "pkg_fixed", name: "Starter", kind: "fixed", credits_micro: 10_000_000, price_minor: 999, currency: "USD", active: true, sort_order: 1, created_at: at, updated_at: at };
const customWire = { id: "pkg_custom", name: "Any amount", kind: "custom", currency: "USD", credits_per_minor_unit_micro: 10_000, min_amount_minor: 500, max_amount_minor: 100_000, active: true, sort_order: 2, created_at: at, updated_at: at };

/** rejects asserts that a parser refuses a value as a contract violation.
 * rejects 断言解析器以契约违例拒绝某个值。 */
function rejects(name: string, run: () => unknown) {
  assert.throws(run, (error: unknown) => error instanceof ApiError && error.kind === "contract", name);
}

test("billing responses parse in the shapes the control plane sends", () => {
  const overview = parseBillingOverview({ mode: "prepaid", balance_micro: -1_500_000, blocked: true, has_customer: false, packages: [fixedWire, customWire] });
  assert.equal(overview.mode, "prepaid");
  assert.equal(overview.balanceMicro, -1_500_000);
  assert.equal(overview.blocked, true);
  assert.equal(overview.packages.length, 2);
  assert.equal(overview.packages[0]?.dodoProductId, "", "the tenant view carries no product id");
  assert.equal(overview.packages[1]?.creditsMicro, 0, "omitted custom fields read as zero");
  assert.equal(overview.packages[1]?.creditsPerMinorUnitMicro, 10_000);
  assert.deepEqual(parseBillingOverview({ mode: "exempt", balance_micro: 0, blocked: false, has_customer: true, packages: null }).packages, []);
  assert.deepEqual(overview.paymentMethods, { dodo: true, alipay: false, ezfp: false, ezfpTypes: [] }, "a control plane from before Alipay offers Dodo alone");
  assert.deepEqual(parseBillingOverview({ mode: "prepaid", balance_micro: 0, blocked: false, has_customer: false, packages: [], payment_methods: { dodo: false, alipay: true } }).paymentMethods, { dodo: false, alipay: true, ezfp: false, ezfpTypes: [] }, "a control plane from before EZFP sends no ezfp fields");
  assert.throws(() => parseBillingOverview({ mode: "prepaid", balance_micro: 0, blocked: false, has_customer: false, packages: [], payment_methods: { dodo: "yes" } }), ApiError);

  assert.equal(parseCreditPackages({ items: [{ ...fixedWire, dodo_product_id: "pdt_1" }] })[0]?.dodoProductId, "pdt_1");
  assert.deepEqual(parseCreditPackages({ items: [] }), []);

  const ledger = parseLedgerPage({ items: [{ id: "led_1", kind: "usage", amount_micro: -42, balance_after_micro: 100, ref: "", created_at: at }], next_cursor: "c1" });
  assert.equal(ledger.items[0]?.amountMicro, -42);
  assert.equal(ledger.items[0]?.tenantId, "");
  assert.equal(ledger.nextCursor, "c1");
  const operatorLedger = parseLedgerPage({ items: [{ id: "led_2", tenant_id: "tnt_1", kind: "a_future_kind", amount_micro: 1, balance_after_micro: 1, ref: "r", created_at: at }] });
  assert.equal(operatorLedger.items[0]?.tenantId, "tnt_1");
  assert.equal(operatorLedger.items[0]?.kind, "a_future_kind", "an unknown kind is shown rather than breaking the page");
  assert.equal(operatorLedger.nextCursor, null);

  const orders = parseOrderPage({ items: [{ id: "ord_1", package_id: "pkg", amount_minor: 999, currency: "USD", credits_micro: 1, refunded_minor: 0, status: "pending", created_at: at, updated_at: at }], next_cursor: "" });
  assert.equal(orders.items[0]?.paymentId, "");
  assert.equal(orders.nextCursor, null);

  const tenants = parseBillingTenants({ items: [{ id: "tnt_1", name: "", status: "active", mode: "exempt", balance_micro: 0, blocked: false, created_at: at }] });
  assert.equal(tenants.items[0]?.mode, "exempt");

  assert.deepEqual(parseCheckout({ order_id: "ord_1", checkout_url: "https://checkout.example.test/s/1" }), { orderId: "ord_1", checkoutUrl: "https://checkout.example.test/s/1" });
  assert.equal(parsePortalLink({ url: "https://portal.example.test/x" }), "https://portal.example.test/x");
});

test("billing parsers reject what the contract does not allow", () => {
  const cases: { name: string; run: () => unknown }[] = [
    { name: "unknown mode", run: () => parseBillingOverview({ mode: "postpaid", balance_micro: 0, blocked: false, has_customer: false, packages: [] }) },
    { name: "fractional balance", run: () => parseBillingOverview({ mode: "prepaid", balance_micro: 1.5, blocked: false, has_customer: false, packages: [] }) },
    { name: "unsafe balance", run: () => parseBillingOverview({ mode: "prepaid", balance_micro: 2 ** 60, blocked: false, has_customer: false, packages: [] }) },
    { name: "missing blocked", run: () => parseBillingOverview({ mode: "prepaid", balance_micro: 0, has_customer: false, packages: [] }) },
    { name: "packages not an array", run: () => parseBillingOverview({ mode: "prepaid", balance_micro: 0, blocked: false, has_customer: false, packages: {} }) },
    { name: "unknown package kind", run: () => parseCreditPackage({ ...fixedWire, kind: "subscription" }) },
    { name: "negative price", run: () => parseCreditPackage({ ...fixedWire, price_minor: -1 }) },
    { name: "missing currency", run: () => parseCreditPackage({ ...fixedWire, currency: undefined }) },
    { name: "bad timestamp", run: () => parseCreditPackage({ ...fixedWire, created_at: "yesterday" }) },
    { name: "not an object", run: () => parseCreditPackage([]) },
    { name: "checkout javascript link", run: () => parseCheckout({ order_id: "o", checkout_url: "javascript:alert(1)" }) },
    { name: "checkout plain http", run: () => parseCheckout({ order_id: "o", checkout_url: "http://checkout.example.test" }) },
    { name: "checkout relative link", run: () => parseCheckout({ order_id: "o", checkout_url: "/console" }) },
    { name: "portal without url", run: () => parsePortalLink({}) },
    { name: "ledger cursor not a string", run: () => parseLedgerPage({ items: [], next_cursor: 3 }) },
    { name: "ledger missing kind", run: () => parseLedgerPage({ items: [{ id: "l", amount_micro: 1, balance_after_micro: 1, ref: "", created_at: at }] }) },
    { name: "order negative refund", run: () => parseOrderPage({ items: [{ id: "o", package_id: "p", amount_minor: 1, currency: "USD", credits_micro: 1, refunded_minor: -1, status: "paid", created_at: at, updated_at: at }] }) },
    { name: "tenant unknown mode", run: () => parseBillingTenants({ items: [{ id: "t", name: "", status: "active", mode: "free", balance_micro: 0, blocked: false, created_at: at }] }) },
  ];
  for (const item of cases) {
    rejects(item.name, item.run);
  }
});

test("money and credits convert between minor units and display exactly", () => {
  assert.equal(currencyDigits("USD"), 2);
  assert.equal(currencyDigits("JPY"), 0);
  assert.equal(currencyDigits("BHD"), 3);
  assert.equal(currencyDigits("not-a-code"), 2);

  assert.equal(formatMoney(999, "USD", "en-US"), "$9.99");
  assert.equal(formatMoney(1000, "JPY", "en-US"), "¥1,000");
  assert.match(formatMoney(1234, "BHD", "en-US"), /^BHD\s1\.234$/u);
  assert.match(formatMoney(5, "??", "en-US"), /0\.05 \?\?/);

  assert.equal(formatCredits(1_500_000, "en-US"), "1.5");
  assert.equal(formatCredits(1, "en-US"), "0.000001", "a single micro-credit is still visible");
  assert.equal(formatCredits(0, "en-US"), "0");
  assert.equal(formatSignedCredits(2_000_000, "en-US"), "+2");
  assert.equal(formatSignedCredits(-250_000, "en-US"), "-0.25");
  assert.equal(formatSignedCredits(0, "en-US"), "0");

  const money: { raw: string; currency: string; want: number | null }[] = [
    { raw: "12.5", currency: "USD", want: 1250 },
    { raw: "12,50", currency: "USD", want: 1250 },
    { raw: " 7 ", currency: "USD", want: 700 },
    { raw: "0.001", currency: "USD", want: null },
    { raw: "1000", currency: "JPY", want: 1000 },
    { raw: "12.5", currency: "JPY", want: null },
    { raw: "-1", currency: "USD", want: null },
    { raw: "", currency: "USD", want: null },
    { raw: "1e3", currency: "USD", want: null },
    { raw: "99999999999999999", currency: "USD", want: null },
  ];
  for (const item of money) {
    assert.equal(parseMoneyInput(item.raw, item.currency), item.want, `${item.raw} ${item.currency}`);
  }

  const credits: { raw: string; negative: boolean; want: number | null }[] = [
    { raw: "0.1", negative: false, want: 100_000 },
    { raw: "1.000001", negative: false, want: 1_000_001 },
    { raw: "1.0000001", negative: false, want: null },
    { raw: "-2.5", negative: true, want: -2_500_000 },
    { raw: "-2.5", negative: false, want: null },
    { raw: "+3", negative: false, want: 3_000_000 },
    { raw: "abc", negative: true, want: null },
  ];
  for (const item of credits) {
    assert.equal(parseCreditsInput(item.raw, { allowNegative: item.negative }), item.want, item.raw);
  }

  for (const [value, digits, want] of [[1_500_000, 6, "1.5"], [1, 6, "0.000001"], [-2_500_000, 6, "-2.5"], [1250, 2, "12.5"], [1000, 0, "1000"], [0, 2, "0"]] as const) {
    assert.equal(formatScaled(value, digits), want, `${value}/${digits}`);
    assert.equal(parseCreditsInput(formatScaled(value, 6), { allowNegative: true }) !== null, true);
  }
});

test("a custom amount is checked against the package range before checkout", () => {
  const pkg = parseCreditPackage(customWire);
  const cases: { raw: string; amount: number | null; problem: string | null }[] = [
    { raw: "5", amount: 500, problem: null },
    { raw: "1000", amount: 100_000, problem: null },
    { raw: "4.99", amount: null, problem: "below_min" },
    { raw: "1000.01", amount: null, problem: "above_max" },
    { raw: "0", amount: null, problem: "invalid" },
    { raw: "five", amount: null, problem: "invalid" },
    { raw: "", amount: null, problem: "invalid" },
  ];
  for (const item of cases) {
    const result = customAmountProblem(pkg, item.raw);
    assert.equal(result.amountMinor, item.amount, item.raw);
    assert.equal(result.problem, item.problem, item.raw);
  }
  assert.equal(customCredits(pkg, 500), 5_000_000);
  assert.equal(customCredits({ creditsPerMinorUnitMicro: 2 ** 40 }, 2 ** 20), null);

  assert.deepEqual(checkoutBody(pkg, 500), { package_id: "pkg_custom", amount_minor: 500 });
  assert.deepEqual(checkoutBody(parseCreditPackage(fixedWire), 500), { package_id: "pkg_fixed" }, "a fixed package never sends an amount");
});

test("payment methods and package flags default for a control plane from before EZFP", () => {
  assert.deepEqual(parsePaymentMethods({ dodo: true, alipay: false, ezfp: true, ezfp_types: ["alipay", "wxpay"] }), { dodo: true, alipay: false, ezfp: true, ezfpTypes: ["alipay", "wxpay"] });
  assert.deepEqual(parsePaymentMethods({ dodo: false, alipay: false, ezfp: true, ezfp_types: ["wxpay", "paypal", 7, "wxpay"] }).ezfpTypes, ["wxpay"], "unknown and repeated types are dropped");
  assert.deepEqual(parsePaymentMethods({ dodo: false, alipay: false, ezfp: true, ezfp_types: ["alipay", "usdt"] }).ezfpTypes, ["alipay", "usdt"], "usdt is a known type");
  assert.deepEqual(parsePaymentMethods({ dodo: true, alipay: false, ezfp: true, ezfp_types: null }).ezfpTypes, []);
  assert.deepEqual(parsePaymentMethods({ dodo: true, alipay: false, ezfp_types: ["alipay"] }).ezfp, false, "a missing ezfp reads as off");
  rejects("ezfp must be a boolean", () => parsePaymentMethods({ dodo: true, alipay: false, ezfp: "yes" }));
  rejects("ezfp_types must be a list", () => parsePaymentMethods({ dodo: true, alipay: false, ezfp: true, ezfp_types: "alipay" }));

  const old = parseCreditPackage(fixedWire);
  assert.deepEqual([old.dodoAvailable, old.ezfpAvailable], [true, false]);
  const flagged = parseCreditPackage({ ...fixedWire, currency: "CNY", dodo_available: false, ezfp_available: true });
  assert.deepEqual([flagged.dodoAvailable, flagged.ezfpAvailable], [false, true]);
  rejects("dodo_available must be a boolean", () => parseCreditPackage({ ...fixedWire, dodo_available: 1 }));
});

test("order provider and pay type are read, or derived for a control plane from before EZFP", () => {
  const order = { id: "ord_a", package_id: "pkg_fixed", amount_minor: 100, currency: "CNY", credits_micro: 1, refunded_minor: 0, status: "pending", created_at: at, updated_at: at };
  const [plain, quota, ezfp, noType] = parseOrderPage({ items: [
    order,
    { ...order, package_id: "", presale_id: "pre_a", alipay_amount: 25 },
    { ...order, provider: "ezfp", pay_type: "wxpay", payment_id: "2026111200001" },
    { ...order, provider: "dodo", pay_type: "" },
  ] }).items;
  assert.deepEqual([plain?.provider, plain?.payType], ["dodo", ""], "no provider and no Alipay amount is Dodo");
  assert.deepEqual([quota?.provider, quota?.payType], ["opcpay", ""], "no provider and an Alipay amount is 一人付");
  assert.deepEqual([ezfp?.provider, ezfp?.payType, ezfp?.paymentId], ["ezfp", "wxpay", "2026111200001"]);
  assert.deepEqual([noType?.provider, noType?.payType], ["dodo", ""]);
  assert.equal(parseCheckoutOrderFor({ ...order, provider: "opcpay" }).provider, "opcpay");
  rejects("non-string provider", () => parseOrderPage({ items: [{ ...order, provider: 1 }] }));
  const later = parseCheckoutOrderFor({ ...order, provider: "stripe", pay_type: "bank" });
  assert.deepEqual([later.provider, later.payType], ["stripe", "bank"], "a provider this Console predates is kept as sent");
});

function parseCheckoutOrderFor(wire: unknown) {
  return parseOrderPage({ items: [wire] }).items[0]!;
}

test("an EZFP checkout adds provider and pay_type, and Dodo adds nothing", () => {
  const custom = parseCreditPackage(customWire);
  const fixed = parseCreditPackage(fixedWire);
  assert.deepEqual(checkoutBody(fixed, null, { provider: "dodo" }), { package_id: "pkg_fixed" });
  assert.deepEqual(checkoutBody(fixed, null, { provider: "ezfp", payType: "alipay" }), { package_id: "pkg_fixed", provider: "ezfp", pay_type: "alipay" });
  assert.deepEqual(checkoutBody(fixed, 500, { provider: "ezfp", payType: "wxpay" }), { package_id: "pkg_fixed", provider: "ezfp", pay_type: "wxpay" }, "a fixed package still never sends an amount");
  assert.deepEqual(checkoutBody(custom, 1250, { provider: "ezfp", payType: "wxpay" }), { package_id: "pkg_custom", amount_minor: 1250, provider: "ezfp", pay_type: "wxpay" });
  assert.deepEqual(checkoutBody(custom, 1250, { provider: "dodo" }), { package_id: "pkg_custom", amount_minor: 1250 });
  assert.equal("provider" in checkoutBody(custom, 1250, { provider: "dodo" }), false);
});

test("an EZFP return names an order only when it carries our id and EZFP's trade number", () => {
  const id = `ord_${"0123456789abcdef".repeat(2)}`;
  const legacy = `ord_${"0123456789abcdef".repeat(2).slice(0, 28)}`;
  assert.equal(ezfpReturnOrderId({ out_trade_no: id, trade_no: "2026111200001", trade_status: "TRADE_SUCCESS", sign: "x" }), id);
  assert.equal(ezfpReturnOrderId({ out_trade_no: legacy, trade_no: "T1" }), legacy, "an order created before UUIDv7 ids still returns");
  assert.equal(ezfpReturnOrderId({ out_trade_no: id, trade_no: "T1" }), id, "trade_status is not read at all");
  for (const params of [
    {}, { out_trade_no: id }, { trade_no: "T1" }, { out_trade_no: id, trade_no: "" },
    { out_trade_no: "ord_ABCDEF0123456789abcdef0123456789", trade_no: "T1" },
    { out_trade_no: `${legacy}00`, trade_no: "T1" },
    { out_trade_no: `${id}0`, trade_no: "T1" }, { out_trade_no: id.slice(0, -1), trade_no: "T1" },
    { out_trade_no: `x${id}`, trade_no: "T1" }, { out_trade_no: `${id}\n`, trade_no: "T1" },
    { out_trade_no: [id, id], trade_no: "T1" }, { out_trade_no: id, trade_no: ["T1"] },
    { status: "succeeded", payment_id: "pay_1" },
  ]) {
    assert.equal(ezfpReturnOrderId(params), null, JSON.stringify(params));
  }
  assert.equal(isPaymentReturn({ out_trade_no: id, trade_no: "T1", trade_status: "TRADE_SUCCESS" }), false, "an EZFP return is not a Dodo return");
});

test("a CNY package may leave the Dodo product blank, any other currency may not", () => {
  const draft: PackageDraft = { ...emptyPackageDraft(), name: "CNY pack", currency: "CNY", credits: "10", price: "68" };
  assert.deepEqual(packageRequest(draft).request?.dodo_product_id, "");
  assert.equal(packageRequest({ ...draft, currency: "USD" }).problem, "product");
  assert.equal(packageRequest({ ...draft, dodoProductId: "x".repeat(65) }).problem, "product", "the length bound still applies");
  assert.equal(packageRequest({ ...draft, kind: "custom", creditsPerMinorUnit: "0.01", minAmount: "5", maxAmount: "1000" }).problem, null);
});

test("package drafts validate per kind and zero the other kind's fields", () => {
  const fixed: PackageDraft = { ...emptyPackageDraft(), name: " Starter ", dodoProductId: "pdt_1", credits: "10", price: "9.99" };
  const custom: PackageDraft = { ...emptyPackageDraft(), name: "Any", kind: "custom", dodoProductId: "pdt_2", creditsPerMinorUnit: "0.01", minAmount: "5", maxAmount: "1000", sortOrder: "-1" };
  assert.deepEqual(packageRequest(fixed), {
    problem: null,
    request: { name: "Starter", kind: "fixed", dodo_product_id: "pdt_1", currency: "USD", active: true, credits_micro: 10_000_000, price_minor: 999, credits_per_minor_unit_micro: 0, min_amount_minor: 0, max_amount_minor: 0, sort_order: 0 },
  });
  assert.deepEqual(packageRequest(custom), {
    problem: null,
    request: { name: "Any", kind: "custom", dodo_product_id: "pdt_2", currency: "USD", active: true, credits_micro: 0, price_minor: 0, credits_per_minor_unit_micro: 10_000, min_amount_minor: 500, max_amount_minor: 100_000, sort_order: -1 },
  });

  const cases: { name: string; draft: PackageDraft; problem: string }[] = [
    { name: "blank name", draft: { ...fixed, name: "  " }, problem: "name" },
    { name: "long name", draft: { ...fixed, name: "n".repeat(129) }, problem: "name" },
    { name: "blank product", draft: { ...fixed, dodoProductId: "" }, problem: "product" },
    { name: "long product", draft: { ...fixed, dodoProductId: "p".repeat(65) }, problem: "product" },
    { name: "lowercase currency", draft: { ...fixed, currency: "usd" }, problem: "currency" },
    { name: "unsupported currency", draft: { ...fixed, currency: "ISO" }, problem: "currency" },
    { name: "zero credits", draft: { ...fixed, credits: "0" }, problem: "credits" },
    { name: "price with too many digits", draft: { ...fixed, price: "9.999" }, problem: "price" },
    { name: "JPY price with a fraction", draft: { ...fixed, currency: "JPY", price: "100.5" }, problem: "price" },
    { name: "fractional sort order", draft: { ...fixed, sortOrder: "1.5" }, problem: "sort_order" },
    { name: "zero rate", draft: { ...custom, creditsPerMinorUnit: "0" }, problem: "rate" },
    { name: "max below min", draft: { ...custom, maxAmount: "4" }, problem: "range" },
    { name: "zero min", draft: { ...custom, minAmount: "0" }, problem: "range" },
    { name: "overflowing max", draft: { ...custom, creditsPerMinorUnit: "1000000", maxAmount: "99999999999" }, problem: "range" },
  ];
  for (const item of cases) {
    assert.equal(packageRequest(item.draft).problem, item.problem, item.name);
  }

  const stored: CreditPackage = parseCreditPackage({ ...customWire, dodo_product_id: "pdt_2", currency: "JPY", min_amount_minor: 500, max_amount_minor: 10_000 });
  const round = packageDraft(stored);
  assert.equal(round.minAmount, "500", "JPY amounts round-trip without a decimal point");
  assert.equal(round.creditsPerMinorUnit, "0.01");
  assert.equal(round.credits, "");
  assert.equal(packageRequest(round).problem, null);
});

test("adjustments convert credits to micro-credits", () => {
  assert.deepEqual(adjustRequest({ amount: "-12.5", reason: " chargeback " }), { problem: null, request: { amount_micro: -12_500_000, credit_type: "gift", reason: "chargeback" } });
  const adjustments: { name: string; draft: { amount: string; reason: string }; problem: string }[] = [
    { name: "zero", draft: { amount: "0", reason: "r" }, problem: "amount" },
    { name: "not a number", draft: { amount: "ten", reason: "r" }, problem: "amount" },
    { name: "blank reason", draft: { amount: "1", reason: "   " }, problem: "reason" },
    { name: "long reason", draft: { amount: "1", reason: "r".repeat(129) }, problem: "reason" },
    { name: "multi-byte reason over 128 bytes", draft: { amount: "1", reason: "退".repeat(43) }, problem: "reason" },
  ];
  for (const item of adjustments) {
    assert.equal(adjustRequest(item.draft).problem, item.problem, item.name);
  }
});

test("a payment return is recognised from its parameters, not trusted for its value", () => {
  assert.equal(isPaymentReturn({}), false);
  assert.equal(isPaymentReturn({ status: "succeeded" }), true);
  assert.equal(isPaymentReturn({ status: "failed", payment_id: "pay_1" }), true);
  assert.equal(isPaymentReturn({ payment_id: "pay_1" }), true);
  assert.equal(isPaymentReturn({ tab: "orders" }), false);
});

test("polling after a payment return is bounded and stops on confirmation", async () => {
  /** harness runs pollUntilSettled with a scripted read and a recording sleep.
   * harness 用脚本化的读取与记录型 sleep 运行 pollUntilSettled。 */
  async function harness(script: (attempt: number) => number | Error, options: { abortAfter?: number } = {}) {
    const controller = new AbortController();
    const waits: number[] = [];
    const seen: number[] = [];
    let reads = 0;
    const outcome = await pollUntilSettled<number>({
      signal: controller.signal,
      intervalMs: 3000,
      maxAttempts: 10,
      sleep: async (ms) => { waits.push(ms); },
      read: async () => {
        reads += 1;
        if (options.abortAfter !== undefined && reads > options.abortAfter) controller.abort();
        const next = script(reads);
        if (next instanceof Error) throw next;
        return next;
      },
      onResult: (value) => seen.push(value),
      settled: (value) => value >= 3,
    });
    return { outcome, waits, seen, reads };
  }

  const settled = await harness((attempt) => attempt);
  assert.equal(settled.outcome, "settled");
  assert.equal(settled.reads, 3);
  assert.deepEqual(settled.waits, [3000, 3000], "no wait before the first read");
  assert.deepEqual(settled.seen, [1, 2, 3]);

  const exhausted = await harness(() => 0);
  assert.equal(exhausted.outcome, "exhausted");
  assert.equal(exhausted.reads, 10, "the poll never exceeds its bound");

  const failing = await harness((attempt) => (attempt < 5 ? new ApiError("network") : 3));
  assert.equal(failing.outcome, "settled", "a failed read counts as an attempt but does not end the poll");
  assert.equal(failing.reads, 5);
  assert.deepEqual(failing.seen, [3]);

  const allFailing = await harness(() => new ApiError("server"));
  assert.equal(allFailing.outcome, "exhausted");
  assert.equal(allFailing.reads, 10);

  const aborted = await harness(() => 0, { abortAfter: 2 });
  assert.equal(aborted.outcome, "aborted");
  assert.equal(aborted.reads, 3);
  assert.deepEqual(aborted.seen, [0, 0], "a read finishing after cancellation is not reported");

  let attempts = 0;
  const gaveUp = await pollUntilSettled({
    signal: new AbortController().signal,
    sleep: async () => {},
    read: async () => { attempts += 1; throw new ApiError(attempts < 2 ? "network" : "not_found", attempts < 2 ? 0 : 404); },
    onResult: () => {},
    settled: () => true,
    giveUp: (error) => error instanceof ApiError && error.kind === "not_found",
  });
  assert.equal(gaveUp, "exhausted");
  assert.equal(attempts, 2, "a transient failure is retried, a 404 ends the poll");

  const preAborted = new AbortController();
  preAborted.abort();
  let calls = 0;
  const none = await pollUntilSettled({ signal: preAborted.signal, sleep: async () => {}, read: async () => { calls += 1; return 1; }, onResult: () => {}, settled: () => true });
  assert.equal(none, "aborted");
  assert.equal(calls, 0);
});

test("the browser sleep resolves on time or as soon as it is canceled", async () => {
  const done = new AbortController();
  await abortableSleep(0, done.signal);
  const early = new AbortController();
  early.abort();
  await abortableSleep(60_000, early.signal);
  const later = new AbortController();
  const pending = abortableSleep(60_000, later.signal);
  later.abort();
  await pending;
});

test("parseCatalog reads the public catalog and tolerates null lists", () => {
  const catalog = parseCatalog({
    packages: [
      { id: "pkg_1", name: "Starter", kind: "fixed", credits_micro: 5_000_000, price_minor: 500, currency: "USD" },
      { id: "pkg_2", name: "Custom", kind: "custom", currency: "USD", min_amount_minor: 100, max_amount_minor: 10000 },
    ],
    accounts: [{ id: "acc_1", name: "Claude A", price_minor: 1999, currency: "USD" }],
    prices: null,
  });
  assert.equal(catalog.packages.length, 2);
  assert.equal(catalog.packages[1].minAmountMinor, 100);
  assert.deepEqual(catalog.accounts, [{ id: "acc_1", name: "Claude A", priceMinor: 1999, currency: "USD" }]);
  assert.deepEqual(catalog.prices, []);
});

test("parseCatalog keeps the default base-tier cache prices and accepts older catalog entries", () => {
  const catalog = parseCatalog({ prices: [
    { model: "claude-x", input_micro_per_mtok: 3_000_000, output_micro_per_mtok: 15_000_000, items: [
      { meter: "input.cache_read", price_micro_per_m: 0 },
      { meter: "input.cache_write", price_micro_per_m: 3_750_000 },
      { meter: "input.cache_write.1h", price_micro_per_m: 6_000_000 },
      { meter: "input.cache_write.1h", above_input_tokens: 200_000, price_micro_per_m: 12_000_000 },
      { meter: "input.cache_write.1h", variant: "priority", price_micro_per_m: 9_000_000 },
    ] },
    { model: "local-llama", input_micro_per_mtok: 1_000_000, output_micro_per_mtok: 2_000_000 },
  ] });
  assert.deepEqual(catalog.prices, [
    { model: "claude-x", baseTierPrices: {
      input: 3_000_000, output: 15_000_000,
      "input.cache_read": 0, "input.cache_write": 3_750_000, "input.cache_write.1h": 6_000_000,
    } },
    { model: "local-llama", baseTierPrices: { input: 1_000_000, output: 2_000_000 } },
  ]);
});

test("parseCatalog does not show a model priced per image or second as free", () => {
  const catalog = parseCatalog({ prices: [
    { model: "wan-video", input_micro_per_mtok: 0, output_micro_per_mtok: 0, items: [
      { meter: "video_second.720p", price_micro_per_m: 100_000_000_000 },
    ] },
    { model: "omni", input_micro_per_mtok: 1_000_000, output_micro_per_mtok: 2_000_000, items: [
      { meter: "input", price_micro_per_m: 1_000_000 }, { meter: "image", price_micro_per_m: 30_000_000_000 },
    ] },
  ] });
  assert.deepEqual(catalog.prices, [
    { model: "wan-video", baseTierPrices: { "video_second.720p": 100_000_000_000 } },
    { model: "omni", baseTierPrices: { input: 1_000_000, output: 2_000_000, image: 30_000_000_000 } },
  ]);
});

test("parseCatalog rejects malformed entries", () => {
  assert.throws(() => parseCatalog([]));
  assert.throws(() => parseCatalog({ packages: [{ id: "p", name: "n", kind: "weird", currency: "USD" }] }));
  for (const account of [{ price_minor: -1, currency: "USD" }, { price_minor: 0, currency: "USD" }, { price_minor: 100, currency: "usd" }, { price_micro: 100 }]) {
    assert.throws(() => parseCatalog({ accounts: [{ id: "a", name: "n", ...account }] }));
  }
});
