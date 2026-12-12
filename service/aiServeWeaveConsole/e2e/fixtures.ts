import fs from "node:fs";
import path from "node:path";
import { test as base, expect, type Page } from "@playwright/test";
import { deriveSessionKey, seal, SESSION_COOKIE } from "../lib/console/session-payload.ts";
import { sealOperator, OPERATOR_COOKIE } from "../lib/console/operator-session.ts";
import { LANGUAGE_NAMES, type Locale } from "../lib/i18n/locale.ts";

/** LONG_TEXT exercises unbroken identifiers and names within a bounded fixture.
 * LONG_TEXT 用有上限的样本覆盖不含空格的长标识符与名称。 */
export const LONG_TEXT = "P10_" + "LongIdentifier".repeat(12);
const docsDirectory = path.resolve(__dirname, "../../aiServeWeaveControlPlane/internal/apidocs/seed/");
/** API_DOCS provides the same compiled-in originals without a live control plane.
 * API_DOCS 无需真实控制面便提供相同的编译内置原文。 */
export const API_DOCS = fs.readdirSync(docsDirectory).filter(name => name.endsWith(".json")).map(name => ({ ...JSON.parse(fs.readFileSync(path.join(docsDirectory, name), "utf8")), updated_at: "2026-09-12T00:00:00Z" }));
const at = "2026-09-12T00:00:00Z";
const user = { id: "usr_p10", tenant_id: "tnt_p10", name: LONG_TEXT, email: "p10@example.invalid", role: "owner", status: "active", created_at: at };
const key = { id: "key_p10", tenant_id: user.tenant_id, name: LONG_TEXT, display: "aisw_test12345", status: "active", created_by: user.id, created_at: at };
const observed = { collected_at: at, replicas: [], partial: false };
const job = { id: "job_p10", workflow_id: LONG_TEXT, state: "running", created_at: at, updated_at: at, artifact_ids: [] };
const history = { job_id: job.id, workflow_id: job.workflow_id, workflow_version: "1", state: "succeeded", created_at: at, updated_at: at, artifacts: [] };
const routeSnapshot = { revision: 1, digest: "d".repeat(64), created_at: at, actor_id: "op_p10", routes: [{ model: LONG_TEXT, targets: [{ runtime_model: LONG_TEXT }] }] };
const fixedPackage = { id: "pkg_fixed", name: LONG_TEXT, kind: "fixed", credits_micro: 10_000_000, price_minor: 999, currency: "USD", active: true, sort_order: 1, created_at: at, updated_at: at };
const customPackage = { id: "pkg_custom", name: "Custom top-up", kind: "custom", currency: "USD", credits_per_minor_unit_micro: 10_000, min_amount_minor: 500, max_amount_minor: 100_000, active: true, sort_order: 2, created_at: at, updated_at: at };
const ledgerEntry = { id: "led_p10", kind: "topup", amount_micro: 10_000_000, balance_after_micro: 12_345_678, ref: LONG_TEXT, created_at: at };
const order = { id: "ord_p10", package_id: fixedPackage.id, amount_minor: 999, currency: "USD", credits_micro: 10_000_000, refunded_minor: 0, status: "paid", payment_id: "pay_p10", created_at: at, updated_at: at };
/** PRICING_CONFIG, EFFECTIVE_PRICES and CATALOG_ENTRY are the operator token
 * pricing reads (.scratch/token-pricing); tests override them per case.
 * PRICING_CONFIG、EFFECTIVE_PRICES 与 CATALOG_ENTRY 是运维 token 计价的读取样本
 * （.scratch/token-pricing）；各用例可按需覆盖。 */
export const PRICING_CONFIG = {
  revision: { id: 7, effective_at: at, created_by: "op_p10", summary: "fixture", created_at: at },
  default_prices: [{ meter: "input", price_micro_per_m: 1_000_000 }, { meter: "output", price_micro_per_m: 2_000_000 }],
  models: [{ model: `org/${LONG_TEXT}`, catalog_model: "claude-x", prices: null, rate_ppm: 1_500_000 }],
  plans: [{ id: "plan_default", name: "Default", default_rate_ppm: 1_000_000, is_default: true, models: null }],
  default_plan: "plan_default",
};
export const EFFECTIVE_PRICES = {
  revision: 7, plan_id: "plan_default", unpriced_aliases: [], unpriced_requests_24h: 0,
  items: [{ model: `org/${LONG_TEXT}`, routed: true, source: "catalog", ref: "claude-x", model_rate_ppm: 1_500_000, plan_rate_ppm: 1_000_000, rate_ppm: 1_500_000, items: [
    { meter: "input", base_micro_per_m: 3_000_000, sale_micro_per_m: 4_500_000 },
    { meter: "output", base_micro_per_m: 15_000_000, sale_micro_per_m: 22_500_000 },
    { meter: "input", above_input_tokens: 200_000, base_micro_per_m: 6_000_000, sale_micro_per_m: 9_000_000 },
  ] }],
};
export const CATALOG_ENTRY = { model: "claude-x", provider: "anthropic", mode: "chat", status: "active", updated_at: at, prices: [
  { meter: "input", price_micro_per_m: 3_000_000 }, { meter: "output", price_micro_per_m: 15_000_000 }, { meter: "input.cache_read", price_micro_per_m: 300_000 },
] };
/** BILLING_OVERVIEW is the tenant billing read; tests override it per case.
 * BILLING_OVERVIEW 是租户计费读取的样本；各用例可按需覆盖。 */
export const BILLING_OVERVIEW = { mode: "prepaid", balance_micro: 12_345_678, purchased_balance_micro: 10_345_678, gift_balance_micro: 2_000_000, blocked: false, has_customer: true, packages: [fixedPackage, customPackage] };
export const BILLING_SETTINGS = { signup_grant_micro: 5_000_000, saved: true, updated_by: "op_p10", updated_at: "2026-09-12T00:00:00Z" };
const template = { template_id: LONG_TEXT, revision: 1, digest: "d".repeat(64), created_at: at, actor_id: "op_p10", description: LONG_TEXT, visible_tenant_ids: ["tnt_p10"], inputs: [{ name: "text", node: "1", field: "text", type: "string", required: true }] };

/** auditPage serves at most 200 rows from a synthetic 10,000-entry data set.
 * auditPage 从一万条合成记录中每次最多提供 200 行。 */
export function auditPage(url: URL) {
  const size = Math.min(200, Math.max(1, Number(url.searchParams.get("limit")) || 100));
  const start = Math.max(0, Number(url.searchParams.get("cursor")) || 0);
  const filtered = !!url.searchParams.get("actor_id");
  const end = Math.min(filtered ? 1 : 10_000, start + size);
  return {
    items: Array.from({ length: Math.max(0, end - start) }, (_, i) => ({
      id: `audit_${start + i}`, actor_id: filtered ? url.searchParams.get("actor_id") : `actor_${start + i}`,
      action: "apikey.create", target: `target_${start + i}`, detail: `${LONG_TEXT}_${start + i}`, ip: "127.0.0.1", created_at: at,
    })),
    next_cursor: end < (filtered ? 1 : 10_000) ? String(end) : "",
  };
}

/** installFixtures seals test-only identities and intercepts every browser API call.
 * installFixtures 密封仅用于测试的身份，并拦截浏览器发出的全部 API 调用。 */
async function installFixtures(page: Page, unexpected: string[]) {
  const sessionKey = deriveSessionKey("p10-browser-acceptance-only-not-a-deployment-secret");
  const expiresAt = new Date(Date.now() + 3_600_000).toISOString();
  const cookies = [
    { name: SESSION_COOKIE, value: seal({ token: "synthetic-tenant-token", expiresAt, user: { id: user.id, tenantId: user.tenant_id, email: user.email, name: user.name, role: user.role } }, sessionKey) },
    { name: OPERATOR_COOKIE, value: sealOperator({ token: "synthetic-operator-token", expiresAt, operator: { id: "op_p10", email: "operator@example.invalid", name: LONG_TEXT } }, sessionKey) },
  ];
  await page.context().addCookies(cookies.map(cookie => ({ ...cookie, url: "http://127.0.0.1:3100", httpOnly: true, sameSite: "Lax" as const })));
  await page.route("**/api/**", async route => {
    const url = new URL(route.request().url());
    if (url.pathname.startsWith("/api/operator/comfy-editor/")) { await route.continue(); return; }
    const path = url.pathname.replace(/^\/api\/(admin|operator)/, "");
    const method = route.request().method();
    let json: unknown;
    if (method === "GET") {
      if (path === "/admin/v1/billing") json = BILLING_OVERVIEW;
      else if (path === "/admin/v1/billing/accounts" || path === "/operator/v1/billing/accounts") json = { items: [] };
      else if (path === "/admin/v1/billing/presales" || path === "/operator/v1/billing/presales") json = { items: [] };
      else if (path === "/admin/v1/billing/ledger") json = { items: [ledgerEntry], next_cursor: "" };
      else if (path === "/admin/v1/billing/orders") json = { items: [order], next_cursor: "" };
      else if (path === "/operator/v1/billing/packages") json = { items: [{ ...fixedPackage, dodo_product_id: "pdt_fixed" }, { ...customPackage, active: false, dodo_product_id: LONG_TEXT.slice(0, 64) }] };
      else if (path === "/operator/v1/billing/pricing") json = PRICING_CONFIG;
      else if (path === "/operator/v1/billing/effective-prices") json = EFFECTIVE_PRICES;
      else if (path === "/operator/v1/billing/catalog") json = { items: [CATALOG_ENTRY], next_cursor: "", sync: { source: "embedded", entry_count: 3689, version: 1, synced_at: at, last_error: "" } };
      else if (path === "/operator/v1/billing/catalog/pending") json = { items: [], next_cursor: "" };
      else if (path === "/operator/v1/billing/plans") json = { revision: PRICING_CONFIG.revision, items: PRICING_CONFIG.plans };
      else if (path === "/operator/v1/billing/tenants") json = { items: [{ id: user.tenant_id, name: LONG_TEXT, status: "active", mode: "prepaid", balance_micro: 0, purchased_balance_micro: 0, gift_balance_micro: 0, blocked: true, created_at: at }], next_cursor: "" };
      else if (path === "/operator/v1/billing/settings") json = BILLING_SETTINGS;
      else if (path === "/operator/v1/billing/orders") json = { items: [{ ...order, tenant_id: user.tenant_id }], next_cursor: "" };
      else if (path === "/operator/v1/billing/ledger") json = { items: [{ ...ledgerEntry, tenant_id: user.tenant_id }], next_cursor: "" };
      else if (path.endsWith("/audit")) json = auditPage(url);
      else if (path === "/admin/v1/api-docs") json = { items: API_DOCS };
      else if (path.startsWith("/admin/v1/api-docs/")) json = API_DOCS.find(doc => doc.slug === path.split("/").at(-1));
      else if (path === "/admin/v1/users") json = { items: [user, { ...user, id: "usr_peer", email: "peer@example.invalid", role: "member" }], next_cursor: "" };
      else if (path === "/admin/v1/apikeys") json = { items: [key], next_cursor: "" };
      else if (path === "/admin/v1/models") json = { collected_at: at, partial: false, services: [{ agent_id: "agent-fixture", service_id: "ollama-fixture", kind: "ollama", node_online: true, state: "healthy", models: [{ id: "fixture-model", capabilities: { chat: "supported" } }] }] };
      else if (path.endsWith("/usage/summary")) json = { items: [{ tenant_id: user.tenant_id, model: "fixture-model", prompt_tokens: 100, completion_tokens: 50, total_tokens: 150, request_count: 2 }] };
      else if (path === "/admin/v1/ark" || path === "/operator/v1/ark") json = { enabled: true, credential: null };
      else if (path === "/admin/v1/nodes") json = { items: [], max_per_tenant: 10, max_creates_per_day: 5 };
      else if (path === "/operator/v1/model-access/platform") json = { scope: "platform", models: [] };
      else if (path === "/operator/v1/agent-enrollment") json = { ca_pem: "-----BEGIN CERTIFICATE-----\nY2VydA==\n-----END CERTIFICATE-----\n", ca_sha256: "a".repeat(64) };
      else if (path === "/admin/v1/storage") json = { enabled: true, allow_private_endpoints: false, storage: null };
      else if (path === "/admin/v1/usage/records") json = { items: [], next_cursor: "" };
      else if (path === "/admin/v1/billing/prices") json = { items: [] };
      else if (path.endsWith("/requests")) {
        const data = auditPage(url);
        json = { ...data, items: data.items.map(row => ({ request_id: row.id.replace("audit_", "req_"), key_display: key.display, endpoint: "chat", outcome: "ok", status_code: 200, duration_ms: 42, created_at: at })) };
      }
      else if (path === "/admin/v1/tenants/current") json = { tenant: { id: user.tenant_id, name: LONG_TEXT, status: "active", created_at: at }, limits: {} };
      else if (path.endsWith("/workflows")) json = { ...observed, templates: [{ id: LONG_TEXT, description: LONG_TEXT, valid: true, inputs: [] }] };
      else if (path === "/admin/v1/jobs") json = { ...observed, truncated: false, jobs: [job] };
      else if (path === "/admin/v1/jobs/history") json = { items: [history], next_cursor: "" };
      else if (path === "/admin/v1/jobs/history/job_p10") json = history;
      else if (path === "/operator/v1/operators") json = { items: ["op_p10", "op_peer"].map(id => ({ id, name: LONG_TEXT, email: `${id}@example.invalid`, status: "active", created_at: at })), next_cursor: "" };
      else if (path === "/operator/v1/node-access" || path === "/operator/v1/node-billing") json = { items: [] };
      else if (path === "/operator/v1/tenants") json = { items: [{ id: user.tenant_id, name: LONG_TEXT, status: "active", created_at: at }], next_cursor: "" };
      else if (path === "/operator/v1/nodes/states") json = { items: [{ node_id: LONG_TEXT, pending_approval: true, disabled: false, maintenance: false, first_seen_at: at, last_seen_at: at }] };
      else if (path === "/operator/v1/nodes") json = { ...observed, replicas: [{ endpoint: "http://gateway-fixture:8091", replica_id: "gateway-fixture", generated_at: at, node_count: 1 }], nodes: [{ node_id: LONG_TEXT, live: true, maintenance: false, observed_at: at, labels: { region: LONG_TEXT }, runtimes: [] }] };
      else if (path === "/operator/v1/models") json = { ...observed, models: [{ id: LONG_TEXT, available_deployments: 0, deployments: [] }] };
      else if (path === "/operator/v1/alerts" || path === "/operator/v1/alert-rules") json = { items: [], next_cursor: "" };
      else if (path === "/operator/v1/api-docs") json = { items: [] };
      else if (path === "/operator/v1/routes") json = routeSnapshot;
      else if (path === "/operator/v1/routes/history") json = { items: [] };
      else if (path === "/operator/v1/routes/status") json = { desired_revision: 0, desired_digest: "", checked_at: at, complete: false, replicas: [] };
      else if (path === "/operator/v1/workflow-templates") json = { items: [template] };
      else if (path === `/operator/v1/workflow-templates/${LONG_TEXT}`) json = { ...template, graph: { "1": { class_type: "Text", inputs: { text: "synthetic input" } } } };
      else if (path === `/operator/v1/workflow-templates/${LONG_TEXT}/history`) json = { items: [] };
      else if (path === "/operator/v1/workflow-templates/status") json = { desired_template_count: 1, desired_bundle_digest: "d".repeat(64), checked_at: at, complete: false, replicas: [] };
      else if (path === "/operator/v1/metrics/history") {
        const points = (value: number) => [{ bucket_at: at, value: 12 }, { bucket_at: "2026-09-12T00:05:00Z", value }];
        json = { since: at, until: "2026-09-13T00:00:00Z", series: [
          { metric: "gateway_http_requests_total", labels: { endpoint: "chat", status: "200" }, points: points(24) },
          { metric: "tunnel_server_claude_cli_api_retries_total", labels: {}, points: points(16) },
          { metric: "tunnel_server_claude_cli_retry_delay_seconds_total", labels: {}, points: points(13.25) },
        ] };
      }
    }
    if (json === undefined) {
      unexpected.push(`${method} ${url.pathname}`);
      await route.fulfill({ status: 501, json: { error: "unexpected_fixture_request" } });
    } else await route.fulfill({ json });
  });
}

/** test adds isolated API fixtures and fails on unhandled API or browser errors.
 * test 添加隔离的 API 样本，遇到未声明的 API 请求或浏览器异常时判失败。 */
export const test = base.extend({
  page: async ({ page }, runFixture) => {
    const unexpected: string[] = [];
    page.on("pageerror", error => unexpected.push(error.message));
    await installFixtures(page, unexpected);
    await runFixture(page);
    expect(unexpected, "all API calls and browser errors must be accounted for").toEqual([]);
  },
});
export { expect };

/** chooseLanguage drives the themed language popup, which has no native selectOption. behindModal dispatches synthetic clicks so an open modal is not dismissed by an outside press.
 * chooseLanguage 操作主题化语言弹层（非原生 select，无法使用 selectOption）。behindModal 派发合成点击，避免外部点击关闭已打开的模态框。 */
export async function chooseLanguage(page: Page, locale: Locale, options: { behindModal?: boolean } = {}) {
  const trigger = page.locator("[data-language-switcher]");
  const option = page.getByRole("option", { name: LANGUAGE_NAMES[locale], exact: true });
  if (options.behindModal) {
    await trigger.dispatchEvent("click");
    await option.dispatchEvent("pointerdown", { pointerType: "mouse" });
    await option.dispatchEvent("click");
  } else {
    await trigger.click();
    await option.click();
  }
}
