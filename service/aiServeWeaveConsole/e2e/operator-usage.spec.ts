import { test, expect } from "./fixtures.ts";

// The operator usage page folds one cross-tenant summary by tenant and by model.
// 运维用量页把一份跨租户汇总按租户与按模型折叠。
const row = (tenant_id: string, model: string, total: number, cost_micro: number) => ({
  tenant_id, model, prompt_tokens: total - 100, completion_tokens: 100, total_tokens: total, request_count: 2, cache_read_tokens: 10, cache_write_tokens: 0, cost_micro,
});
const summary = { items: [{ ...row("tnt_a", "model-x", 3000, 3_000_000), costed_requests: 2, upstream_cost_micro: 1_250_000, gross_profit_micro: 1_750_000, cache_samples: 2, system_changes: 1, savings_requests: 2, cache_savings_micro: 730_000, cache_miss_cost_micro: 410_000 }, row("tnt_a", "model-y", 1000, 1_000_000), row("tnt_b", "model-x", 5000, 5_000_000)] };
const alpha = {
  id: "tnt_a", name: "Alpha Studio", user_name: "Alice", email: "alice@example.com",
  status: "active", created_at: "2026-11-01T00:00:00Z",
};

test("operator usage ranks tenants by name, drills into one, and keeps it across windows", async ({ page }) => {
  const reads: string[] = [];
  await page.route(/\/api\/operator\/operator\/v1\/usage\/summary(\?|$)/, route => {
    reads.push(new URL(route.request().url()).search);
    return route.fulfill({ json: summary });
  });
  await page.route(/\/api\/operator\/operator\/v1\/tenants(\?|$)/, route => route.fulfill({ json: { items: [alpha], next_cursor: "" } }));
  await page.goto("/operator/usage");

  const rows = page.locator("tbody tr");
  await expect(rows).toHaveCount(2);
  await expect(rows.nth(0)).toContainText("tnt_b", { useInnerText: true });
  await expect(rows.nth(0)).toContainText("55.6%");
  await expect.poll(() => rows.nth(1).getByRole("button").innerText()).toBe(
    "Alpha Studio\ntnt_a\nAlice\nalice@example.com\n2 个模型",
  );
  await expect(rows.nth(0).getByRole("button")).toHaveText("tnt_b\n1 个模型", { useInnerText: true });
  await expect(page.locator("tfoot")).toContainText("9,000");
  await expect(page.locator("tfoot")).toContainText("0.34%");
  await expect(page.locator("tfoot")).toContainText("1.25");
  await expect(page.locator("tfoot")).toContainText("1.75");
  await expect(page.locator("tfoot")).toContainText("0.73");
  await expect(page.locator("tfoot")).toContainText("0.41");
  await expect(page.getByText("系统提示变化 1").first()).toBeVisible();
  await rows.nth(1).locator("summary").click();
  await expect(rows.nth(1).getByText("前缀保持一致 1")).toBeVisible();
  await expect(page.getByText("2 / 6", { exact: true })).toBeVisible();
  await expect(page.getByText("消耗美元", { exact: true }).first()).toBeVisible();

  await page.getByRole("button", { name: /Alpha Studio/ }).click();
  await expect(page.getByRole("tab")).toHaveCount(1);
  await expect(page.getByRole("combobox", { name: "用户" })).toContainText("Alpha Studio");
  await expect(page.locator('[data-slot="card"]').first()).toContainText("4,000");
  await expect(rows).toHaveCount(2);
  await expect(rows.nth(0)).toContainText("model-x");
  await expect(rows.nth(0)).toContainText("75%");

  await page.getByRole("button", { name: "近 7 天", exact: true }).click();
  await expect.poll(() => reads.length).toBe(2);
  expect(reads[1]).toMatch(/^\?since=/);
  expect(reads.every(search => !search.includes("tenant_id"))).toBe(true);
  await expect(page.getByRole("combobox", { name: "用户" })).toContainText("Alpha Studio");

  await page.getByRole("button", { name: "清除", exact: true }).click();
  await expect(page.getByRole("tab")).toHaveCount(2);
});

test("operator usage fetches contacts for the displayed tenants in batches", async ({ page }) => {
  const items = Array.from({ length: 65 }, (_, i) => row(`tnt_${i}`, "model-x", 500 - i, 0));
  const batches: string[][] = [];
  await page.route(/\/api\/operator\/operator\/v1\/usage\/summary(\?|$)/, route => route.fulfill({ json: { items } }));
  await page.route(/\/api\/operator\/operator\/v1\/tenants(\?|$)/, route => {
    const query = new URL(route.request().url()).searchParams;
    expect(query.get("contact")).toBe("1");
    const ids = query.get("ids")!.split(",");
    batches.push(ids);
    return route.fulfill({ json: {
      items: ids.map(id => ({ ...alpha, id, email: `${id}@example.com` })), next_cursor: "",
    } });
  });
  await page.goto("/operator/usage");
  const rows = page.locator("tbody tr");
  await expect(rows.last()).toContainText("tnt_64@example.com");
  await expect(rows.first()).toContainText("tnt_0@example.com");
  expect(batches.map(batch => batch.length)).toEqual([64, 1]);
});

test("operator usage hides credits with billing off and says when a window is empty", async ({ page }) => {
  let items: unknown[] = summary.items.map(entry => Object.fromEntries(Object.entries(entry).filter(([name]) => name !== "cost_micro")));
  await page.route(/\/api\/operator\/operator\/v1\/usage\/summary(\?|$)/, route => route.fulfill({ json: { items } }));
  await page.route(/\/api\/operator\/operator\/v1\/tenants(\?|$)/, route => route.fulfill({ status: 503, json: { error: "unavailable" } }));
  await page.goto("/operator/usage");
  await expect(page.locator("tbody tr").first()).toContainText("tnt_b");
  await expect(page.getByText("消耗美元")).toHaveCount(0);
  await expect(page.getByText("预估缓存净节省")).toHaveCount(0);
  await expect(page.getByRole("button", { name: /tnt_a/ })).toBeVisible();
  items = [];
  await page.getByRole("button", { name: "近 30 天", exact: true }).click();
  await expect(page.getByText("所选条件下没有用量记录", { exact: true })).toBeVisible();
});
