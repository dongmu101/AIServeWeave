import { test, expect, CATALOG_ENTRY, EFFECTIVE_PRICES, LONG_TEXT, PRICING_CONFIG } from "./fixtures.ts";

/** Operator token pricing pages (.scratch/token-pricing, item 07). The
 * control plane is the fixture interceptor; each case overrides the reads it
 * needs and records the writes.
 *
 * 运维 token 计价页面（.scratch/token-pricing 第 07 项）。控制面由夹具拦截器充当；
 * 每个用例覆盖它需要的读取并记录写操作。 */

type Write = { method: string; path: string; body: unknown };

test("model pricing warns about unpriced aliases, copies the official price and sends the revision", async ({ page }) => {
  const writes: Write[] = [];
  let conflict = false;
  const [priced] = EFFECTIVE_PRICES.items;
  await page.route("**/api/operator/operator/v1/billing/effective-prices", route => route.fulfill({ json: {
    ...EFFECTIVE_PRICES, unpriced_aliases: ["local-llama"], unpriced_requests_24h: 12,
    items: [{ ...priced, items: [...priced.items,
      { meter: "input.cache_read", base_micro_per_m: 300_000, sale_micro_per_m: 450_000 },
      { meter: "input.cache_write", base_micro_per_m: 3_750_000, sale_micro_per_m: 5_625_000 },
      { meter: "input.cache_write.1h", base_micro_per_m: 6_000_000, sale_micro_per_m: 9_000_000 },
    ] }, { model: "local-llama", routed: true, source: "none", rate_ppm: 1_000_000, items: [] }],
  } }));
  await page.route("**/api/operator/operator/v1/billing/pricing/models", async route => {
    const request = route.request();
    writes.push({ method: request.method(), path: new URL(request.url()).pathname, body: request.postDataJSON() });
    if (conflict) await route.fulfill({ status: 409, json: { error: "conflict" } });
    else await route.fulfill({ json: PRICING_CONFIG });
  });
  await page.goto("/operator/billing");
  await page.getByRole("tab", { name: "模型定价", exact: true }).click();

  await expect(page.locator("main").getByRole("alert").filter({ hasText: "有 1 个别名正在以 0 价计费" })).toContainText("最近 24 小时有 12 次请求按 0 价计费");
  await expect(page.getByText("3,689 个条目，来源：embedded", { exact: true })).toBeVisible();
  const table = page.getByRole("table", { name: "模型单价" });
  const filters = page.getByRole("group", { name: "模型单价" });
  await expect(filters.getByRole("button", { name: /全部模型\s*2/ })).toHaveAttribute("aria-pressed", "true");
  await expect(table.getByRole("columnheader")).toHaveText(["模型", "输入 / 百万 token", "输出 / 百万 token", "缓存读取", "缓存写入（5 分钟）", "缓存写入（1 小时）"]);
  await expect(table.getByText("未定价")).toBeVisible();
  await filters.getByRole("button", { name: /其他模型/ }).click();
  const row = table.getByRole("row").filter({ hasText: `org/${LONG_TEXT}` });
  await expect(row.locator("td:not(:first-child)")).toHaveText(["4.5", "22.5", "0.45", "5.625", "9"]);
  await row.getByRole("button", { name: /全部单价/ }).click();
  await expect(table.getByText("模型倍率 1.5x", { exact: true })).toBeVisible();
  await expect(table.getByText("claude-x", { exact: true })).toBeVisible();
  await expect(page.getByText("输入超过 200,000 token", { exact: true })).toBeVisible();

  await page.getByRole("button", { name: `编辑 org/${LONG_TEXT} 的定价`, exact: true }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByLabel("参照模型（价目表条目）", { exact: true })).toHaveValue("claude-x");
  await expect(dialog.getByLabel("模型倍率", { exact: true })).toHaveValue("1.5");
  await dialog.getByRole("button", { name: "从官方价复制", exact: true }).click();
  await expect(dialog.getByLabel("输入单价（点 / 百万 token）", { exact: true })).toHaveValue("3");
  await expect(dialog.getByLabel("缓存读取单价（点 / 百万 token）", { exact: true })).toHaveValue("0.3");
  await dialog.getByLabel("输入单价（点 / 百万 token）", { exact: true }).fill("2.5");
  await dialog.getByLabel("输出单价（点 / 百万 token）", { exact: true }).fill("");
  await dialog.getByRole("button", { name: "保存", exact: true }).click();
  await expect(dialog.getByRole("alert")).toHaveText("输出单价必须填写。");
  expect(writes).toEqual([]);

  await dialog.getByLabel("输出单价（点 / 百万 token）", { exact: true }).fill("15");
  conflict = true;
  await dialog.getByRole("button", { name: "保存", exact: true }).click();
  await expect(dialog.getByRole("alert")).toHaveText("定价配置已被其他人修改，已重新读取，请确认后再试。");
  expect(writes).toEqual([{ method: "PUT", path: "/api/operator/operator/v1/billing/pricing/models", body: {
    model: `org/${LONG_TEXT}`, catalog_model: "claude-x", rate_ppm: 1_500_000, base_revision: 7,
    prices: [{ meter: "input", price_micro_per_m: 2_500_000 }, { meter: "output", price_micro_per_m: 15_000_000 }, { meter: "input.cache_read", price_micro_per_m: 300_000 }],
  } }]);
});

test("adding pricing uses a discovered model and keeps catalog search separate from the saved reference", async ({ page }) => {
  const writes: unknown[] = [];
  const model = "claude-sonnet-5-5";
  await page.route("**/api/operator/operator/v1/models", route => route.fulfill({ json: {
    collected_at: PRICING_CONFIG.revision.effective_at, models: [{ id: model, available_deployments: 1, deployments: [] }],
  } }));
  await page.route("**/api/operator/operator/v1/billing/pricing/models", async route => {
    writes.push(route.request().postDataJSON());
    await route.fulfill({ json: PRICING_CONFIG });
  });
  await page.route("**/api/operator/operator/v1/billing/catalog?*", route => route.fulfill({ json: {
    items: new URL(route.request().url()).searchParams.get("q") === "do-not-save-this-text" ? [] : [CATALOG_ENTRY],
    sync: { source: "embedded", entry_count: 1, version: 1 },
  } }));
  await page.goto("/operator/billing");
  await page.getByRole("tab", { name: "模型定价", exact: true }).click();
  await page.getByRole("button", { name: "设置别名定价", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog.getByRole("textbox", { name: "手动填写模型 ID" })).toHaveCount(0);
  await dialog.getByRole("combobox", { name: "模型别名", exact: true }).selectOption(model);
  const reference = dialog.getByRole("combobox", { name: "参照模型（价目表条目）", exact: true });
  await reference.selectOption("claude-x");
  await dialog.getByRole("searchbox", { name: "搜索价目表模型" }).fill("do-not-save-this-text");
  await expect(dialog.getByRole("status")).toContainText("do-not-save-this-text");
  await expect(reference).toHaveValue("claude-x");
  await reference.selectOption("");
  await dialog.getByRole("button", { name: "保存", exact: true }).click();
  await expect(dialog).toHaveCount(0);
  expect(writes).toEqual([{ model, catalog_model: "", prices: [], rate_ppm: 1_000_000, base_revision: 7 }]);
});

for (const width of [1280, 320]) {
  test(`an unpriced video model is priced per second from the warning at ${width}px`, async ({ page }, info) => {
    const writes: unknown[] = [];
    await page.setViewportSize({ width, height: 900 });
    const served = (id: string, capability: string) => ({ id, available_deployments: 1, deployments: [
      { node_id: "node-1", runtime_id: "bailian", backend: "qwen", state: "healthy", node_live: true, capabilities: { [capability]: "supported" } },
    ] });
    await page.route("**/api/operator/operator/v1/models", route => route.fulfill({ json: {
      collected_at: PRICING_CONFIG.revision.effective_at, models: [served("happywan", "video_generation"), served("qwen-plus", "chat")],
    } }));
    await page.route("**/api/operator/operator/v1/billing/pricing/models", async route => {
      writes.push(route.request().postDataJSON());
      await route.fulfill({ json: PRICING_CONFIG });
    });
    await page.goto("/operator/billing");
    await page.getByRole("tab", { name: "模型定价", exact: true }).click();
    await page.locator("main").getByRole("alert").getByRole("button", { name: "编辑 happywan 的定价", exact: true }).click();

    const dialog = page.getByRole("dialog");
    const custom = dialog.getByRole("radio", { name: "自定义单价", exact: true });
    await expect(custom).toBeChecked();
    await expect(dialog.getByLabel("参照模型（价目表条目）", { exact: true })).toHaveCount(0);
    await expect(dialog.getByLabel("输入单价（点 / 百万 token）", { exact: true })).toHaveCount(0);
    await expect(dialog.getByLabel("每张图像（点）", { exact: true })).toHaveCount(0);
    await dialog.getByLabel("每秒 480p 视频（点）", { exact: true }).fill("0.0449");
    await dialog.getByLabel("每秒 720p 视频（点）", { exact: true }).fill("0.0899");
    await dialog.getByRole("button", { name: "保存", exact: true }).click();
    await expect(dialog.getByRole("alert")).toHaveText("每秒 1080p 视频单价必须填写。");
    expect(writes).toEqual([]);
    expect(await dialog.evaluate(node => node.scrollWidth - node.clientWidth)).toBeLessThanOrEqual(1);
    await page.screenshot({ path: info.outputPath("media-dialog.png") });
    await dialog.getByLabel("每秒 1080p 视频（点）", { exact: true }).fill("0.1797");
    await dialog.getByRole("button", { name: "保存", exact: true }).click();
    await expect(dialog).toHaveCount(0);
    expect(writes).toEqual([{ model: "happywan", catalog_model: "", rate_ppm: 1_000_000, base_revision: 7, prices: [
      { meter: "video_second.480p", price_micro_per_m: 44_900_000_000 },
      { meter: "video_second.720p", price_micro_per_m: 89_900_000_000 },
      { meter: "video_second.1080p", price_micro_per_m: 179_700_000_000 },
    ] }]);

    // A chat model starts on the catalog and keeps the unit prices folded.
    // 聊天模型默认使用价目表，并收起按张与按秒的单价。
    await page.getByRole("button", { name: "设置别名定价", exact: true }).click();
    await dialog.getByRole("combobox", { name: "模型别名", exact: true }).selectOption("qwen-plus");
    await expect(dialog.getByRole("radio", { name: "使用价目表", exact: true })).toBeChecked();
    await page.screenshot({ path: info.outputPath("catalog-dialog.png") });
    await custom.check();
    await expect(dialog.getByLabel("每张图像（点）", { exact: true })).toHaveCount(0);
    const cache = dialog.getByLabel("缓存读取单价（点 / 百万 token）", { exact: true });
    await cache.fill("1");
    await cache.fill("");
    await expect(cache).toBeVisible();
    await page.screenshot({ path: info.outputPath("token-dialog.png") });
    await dialog.getByRole("button", { name: "添加图像、视频单价", exact: true }).click();
    await expect(dialog.getByLabel("每张图像（点）", { exact: true })).toBeVisible();
  });
}

test("the catalog review shows old and new prices and approves exactly once", async ({ page }) => {
  const writes: Write[] = [];
  let decided = false;
  await page.route("**/api/operator/operator/v1/billing/catalog/pending*", route => route.fulfill({ json: { next_cursor: "", items: decided ? [] : [{
    model: "gpt-x", kind: "change", status: "active", max_change_bp: 5_000, detected_at: "2026-11-16T08:00:00Z",
    current: [{ meter: "input", price_micro_per_m: 2_000_000 }, { meter: "output", price_micro_per_m: 8_000_000 }],
    proposed: [{ meter: "input", price_micro_per_m: 3_000_000 }, { meter: "output", price_micro_per_m: 8_000_000 }],
  }] } }));
  await page.route("**/api/operator/operator/v1/billing/catalog/pending/approve", async route => {
    const request = route.request();
    writes.push({ method: request.method(), path: new URL(request.url()).pathname, body: request.postDataJSON() });
    decided = true;
    await route.fulfill({ json: { model: "gpt-x", kind: "change", version: 2, before: [], after: [] } });
  });
  await page.goto("/operator/billing");
  const tab = page.getByRole("tab", { name: /价目表审核/ });
  await expect(tab.getByLabel("1 项待审核", { exact: true })).toBeVisible();
  await tab.click();
  await expect(page.getByText("最大变动 50%", { exact: true })).toBeVisible();
  const changes = page.getByRole("row").filter({ has: page.getByRole("cell", { name: "输入", exact: true }) });
  await expect(changes).toContainText("2");
  await expect(changes).toContainText("3");
  await expect(changes).toContainText("+50%");
  await expect(page.getByRole("cell", { name: "输出", exact: true })).toHaveCount(0);

  await page.getByRole("button", { name: "批准", exact: true }).click();
  await page.getByRole("dialog").getByRole("button", { name: "批准", exact: true }).click();
  await expect(page.getByText("没有待审核的变动", { exact: true })).toBeVisible();
  expect(writes).toEqual([{ method: "POST", path: "/api/operator/operator/v1/billing/catalog/pending/approve", body: { model: "gpt-x" } }]);
});

test("approve all confirms the entire queue and requires a fresh preview after a conflict", async ({ page }) => {
  const path = "**/api/operator/operator/v1/billing/catalog/pending";
  const writes: unknown[] = [];
  let revision = "a".repeat(64);
  let approved = false;
  await page.route(`${path}?*`, route => route.fulfill({ json: approved ? { items: [], next_cursor: "" } : {
    next_cursor: "next-page", items: [{ model: "removed-model", kind: "remove", status: "removed_upstream", detected_at: "2026-11-16T08:00:00Z", current: [], proposed: [] }],
  } }));
  await page.route(`${path}/approve-all`, async route => {
    const request = route.request();
    if (request.method() === "GET") {
      return route.fulfill({ json: { revision, count: revision.startsWith("a") ? 201 : 202, removals: 1 } });
    }
    const body = request.postDataJSON();
    writes.push(body);
    if (body.revision !== revision) return route.fulfill({ status: 409, json: { error: "conflict" } });
    approved = true;
    return route.fulfill({ json: { approved: 202 } });
  });
  await page.goto("/operator/billing");
  await page.getByRole("tab", { name: /价目表审核/ }).click();
  const open = page.getByRole("button", { name: "全部批准", exact: true });
  const dialog = page.getByRole("dialog");
  const confirm = dialog.getByRole("button", { name: "全部批准", exact: true });
  await open.click();
  await expect(dialog).toContainText("当前待审核的 201 项变动将立即生效");
  await expect(dialog).toContainText("其中 1 项为移除条目");
  await dialog.getByRole("button", { name: "取消", exact: true }).click();
  expect(writes).toEqual([]);

  await open.click();
  await expect(confirm).toBeEnabled();
  revision = "b".repeat(64);
  await confirm.click();
  await expect(dialog.getByRole("alert")).toContainText("待审核列表已变化");
  await expect(confirm).toBeDisabled();
  await dialog.getByRole("button", { name: "取消", exact: true }).click();
  await open.click();
  await expect(dialog).toContainText("当前待审核的 202 项变动将立即生效");
  await confirm.click();
  await expect(dialog).toHaveCount(0);
  await expect(page.getByText("没有待审核的变动", { exact: true })).toBeVisible();
  await expect(open).toHaveCount(0);
  expect(writes).toEqual([{ revision: "a".repeat(64) }, { revision }]);
});

test("plans are created with factors and a tenant is moved onto one", async ({ page }) => {
  const writes: Write[] = [];
  const vip = { id: "plan_vip", name: "VIP", default_rate_ppm: 800_000, is_default: false, tenant_count: 0, models: [{ model: "a", rate_ppm: 900_000 }] };
  let plans: unknown[] = PRICING_CONFIG.plans;
  await page.route("**/api/operator/operator/v1/models", route => route.fulfill({ json: {
    collected_at: PRICING_CONFIG.revision.effective_at, models: [{ id: "a", available_deployments: 1, deployments: [] }],
  } }));
  await page.route("**/api/operator/operator/v1/billing/plans", async route => {
    const request = route.request();
    if (request.method() === "GET") return route.fulfill({ json: { revision: PRICING_CONFIG.revision, items: plans } });
    writes.push({ method: request.method(), path: new URL(request.url()).pathname, body: request.postDataJSON() });
    plans = [...PRICING_CONFIG.plans, vip];
    await route.fulfill({ status: 201, json: { plan: vip, revision: { ...PRICING_CONFIG.revision, id: 8 } } });
  });
  await page.route("**/api/operator/operator/v1/billing/tenants/*/plan", async route => {
    const request = route.request();
    writes.push({ method: request.method(), path: new URL(request.url()).pathname, body: request.postDataJSON() });
    await route.fulfill({ status: 204 });
  });
  await page.route("**/api/operator/operator/v1/billing/tenants?*", route => route.fulfill({ json: { next_cursor: "", items: [
    { id: "tnt_p10", name: LONG_TEXT, status: "active", mode: "prepaid", balance_micro: 0, blocked: true, created_at: "2026-09-12T00:00:00Z",
      price_plan_id: "", pending_usage: { amount_micro: -400_000, request_count: 3, since: "2026-11-16T00:00:00Z", seal_at: "2026-11-17T00:00:00Z" } },
  ] } }));
  await page.goto("/operator/billing");
  await page.getByRole("tab", { name: "价格方案", exact: true }).click();
  await expect(page.getByRole("row").filter({ hasText: "Default" })).toContainText("所有未指定方案的用户");
  await expect(page.getByRole("row").filter({ hasText: "Default" }).getByRole("button", { name: "删除", exact: true })).toHaveCount(0);

  await page.getByRole("button", { name: "新建方案", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("名称", { exact: true }).fill("VIP");
  await dialog.getByLabel("默认系数", { exact: true }).fill("0.8");
  await dialog.getByRole("button", { name: "添加别名", exact: true }).click();
  await dialog.getByRole("combobox", { name: "模型别名", exact: true }).selectOption("a");
  await dialog.getByLabel("系数", { exact: true }).fill("101");
  await dialog.getByRole("button", { name: "保存", exact: true }).click();
  await expect(dialog.getByRole("alert")).toHaveText("第 1 行 倍率须在 0 到 100 之间，最多六位小数。");
  await dialog.getByLabel("系数", { exact: true }).fill("0.9");
  await dialog.getByRole("button", { name: "保存", exact: true }).click();
  await expect(dialog).toHaveCount(0);
  await expect(page.getByRole("row").filter({ hasText: "VIP" })).toContainText("0.8x");

  await page.getByRole("tab", { name: "商户", exact: true }).click();
  await expect(page.getByRole("row").filter({ hasText: "tnt_p10" })).toContainText("0.4 点 · 3 次请求");
  await page.getByLabel(`${LONG_TEXT} 的价格方案`, { exact: true }).selectOption("plan_vip");
  await expect(page.getByText("价格方案已更新", { exact: true })).toBeVisible();

  expect(writes).toEqual([
    { method: "POST", path: "/api/operator/operator/v1/billing/plans", body: { name: "VIP", default_rate_ppm: 800_000, models: [{ model: "a", rate_ppm: 900_000 }], base_revision: 7 } },
    { method: "PUT", path: "/api/operator/operator/v1/billing/tenants/tnt_p10/plan", body: { plan_id: "plan_vip" } },
  ]);
});

for (const width of [1280, 320]) {
  test(`the pricing tabs fit a ${width}px screen without page-level horizontal scrolling`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.route("**/api/operator/operator/v1/billing/catalog/pending*", route => route.fulfill({ json: { next_cursor: "", items: [{
      model: `${LONG_TEXT}/model`, kind: "remove", status: "removed_upstream", max_change_bp: null, detected_at: "2026-11-16T08:00:00Z", current: CATALOG_ENTRY.prices,
    }] } }));
    await page.goto("/operator/billing");
    for (const name of [/模型定价/, /价目表审核/, /价格方案/]) {
      await page.getByRole("tab", { name }).click();
      await expect(page.locator("main").getByRole("heading").first()).toBeVisible();
      await page.waitForLoadState("networkidle");
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width + 1);
    }
    await page.getByRole("tab", { name: /价目表审核/ }).click();
    await expect(page.getByText("变动无界（含新增、删除或从 0 起）", { exact: true })).toBeVisible();
  });
}
