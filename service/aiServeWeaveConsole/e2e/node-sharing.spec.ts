import { test, expect } from "./fixtures.ts";

const at = "2026-11-09T00:00:00Z";

test("operator enrollment explicitly opts into sharing", async ({ page }) => {
  const writes: unknown[] = [];
  await page.route("**/api/operator/operator/v1/agent-install-codes", async route => {
    writes.push(route.request().postDataJSON());
    await route.fulfill({ status: 503, json: { error: "unavailable" } });
  });
  await page.route("**/api/operator/operator/v1/agent-enrollment", route => route.fulfill({ json: { ca_pem: "-----BEGIN CERTIFICATE-----\nY2VydA==\n-----END CERTIFICATE-----\n", ca_sha256: "a".repeat(64) } }));
  await page.goto("/operator/agent-enrollment");
  const shared = page.getByRole("checkbox", { name: "共享给所有用户", exact: true });
  await expect(shared).not.toBeChecked();
  await page.getByLabel("Registry 注册地址").fill("registry.example.com:9443");
  await page.getByLabel("Gateway 隧道地址").fill("agent.example.com:8443");
  await shared.check();
  await page.locator('form').filter({ has: page.locator('#install-os') }).getByRole("button", { name: "生成命令", exact: true }).click();
  await expect.poll(() => writes.length).toBe(1);
  expect(writes[0]).toMatchObject({ shared: true, registry_addr: "registry.example.com:9443", gateway_addr: "agent.example.com:8443" });
});

for (const sharedChoice of [false, true]) {
test(`operator approval records explicit sharing choice: ${sharedChoice}`, async ({ page }) => {
  const writes: unknown[] = [];
  await page.route("**/api/operator/operator/v1/nodes/states", route => route.fulfill({ json: { items: [
    { node_id: "agent-private", pending_approval: true, disabled: false, maintenance: false, first_seen_at: at, last_seen_at: at },
  ] } }));
  await page.route("**/api/operator/operator/v1/nodes/agent-private/approve", async route => {
    writes.push(route.request().postDataJSON());
    await route.fulfill({ status: 204 });
  });
  await page.goto("/operator/fleet");
  await page.getByRole("button", { name: "审批通过", exact: true }).click();
  const dialog = page.getByRole("dialog");
  const shared = dialog.getByRole("checkbox", { name: "共享给所有用户", exact: true });
  await expect(shared).not.toBeChecked();
  if (sharedChoice) await shared.check();
  await dialog.getByRole("button", { name: "确认执行", exact: true }).click();
  await expect(dialog).toHaveCount(0);
  expect(writes).toEqual([{ shared: sharedChoice }]);
});
}

test("operator changes an Agent from private to shared and back", async ({ page }) => {
  let mode = "private";
  const writes: unknown[] = [];
  await page.route("**/api/operator/operator/v1/node-access", route => route.fulfill({ json: { items: [{ node_id: "agent-private", mode, tenants: [], updated_at: at, updated_by: "operator" }] } }));
  await page.route("**/api/operator/operator/v1/node-access/agent-private", async route => {
    const body = route.request().postDataJSON();
    writes.push(body); mode = body.mode;
    await route.fulfill({ json: { node_id: "agent-private", mode, tenants: [], updated_at: at, updated_by: "operator" } });
  });
  await page.route("**/api/operator/operator/v1/tenants?*", route => route.fulfill({ json: { items: [], next_cursor: "" } }));
  await page.goto("/operator/node-access");
  await expect(page.getByRole("heading", { name: "Agent 共享设置", exact: true })).toBeVisible();
  await page.getByRole("button").filter({ hasText: "agent-private" }).click();
  const save = page.getByRole("button", { name: "保存", exact: true });
  const privateMode = page.getByRole("radio", { name: "不共享", exact: true });
  const sharedMode = page.getByRole("radio", { name: "共享", exact: true });
  await expect(privateMode).toBeChecked();
  await sharedMode.check();
  await save.click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toContainText("agent-private");
  expect(writes).toHaveLength(0);
  await dialog.getByRole("button", { name: "取消", exact: true }).click();
  await expect(sharedMode).toBeChecked();
  await save.click();
  await dialog.getByRole("button", { name: "确认执行", exact: true }).click();
  await expect(dialog).toHaveCount(0);
  await expect(save).toBeDisabled();
  expect(writes[0]).toEqual({ mode: "shared", tenants: [] });
  await privateMode.check();
  await save.click();
  await expect.poll(() => writes.length).toBe(2);
  expect(writes[1]).toEqual({ mode: "private", tenants: [] });
});

test("operator excludes selected tenants from a shared Agent via the fleet card", async ({ page }) => {
  const writes: unknown[] = [];
  await page.route("**/api/operator/operator/v1/nodes/states", route => route.fulfill({ json: { items: [
    { node_id: "agent-open", pending_approval: false, disabled: false, maintenance: false, first_seen_at: at, last_seen_at: at },
  ] } }));
  await page.route("**/api/operator/operator/v1/node-access", route => route.fulfill({ json: { items: [{ node_id: "agent-open", mode: "shared", tenants: [] }] } }));
  await page.route("**/api/operator/operator/v1/node-access/agent-open", async route => {
    const body = route.request().postDataJSON();
    writes.push(body);
    await route.fulfill({ json: { node_id: "agent-open", ...body, updated_at: at, updated_by: "operator" } });
  });
  await page.route("**/api/operator/operator/v1/tenants?*", route => route.fulfill({ json: { items: [
    { id: "tnt_alpha", name: "Alpha", status: "active", created_at: at },
    { id: "tnt_beta", name: "Beta", status: "active", created_at: at },
  ], next_cursor: "" } }));
  await page.goto("/operator/fleet");
  await page.getByRole("link", { name: "访问设置", exact: true }).click();
  await expect(page).toHaveURL(/\/operator\/node-access\?node=agent-open$/);
  const exceptMode = page.getByRole("radio", { name: "共享（排除指定商户）", exact: true });
  const save = page.getByRole("button", { name: "保存", exact: true });
  await expect(page.getByRole("radio", { name: "共享", exact: true })).toBeChecked();
  await exceptMode.check();
  await expect(page.getByText("排除的商户", { exact: true })).toBeVisible();
  await expect(save).toBeDisabled();
  await page.getByRole("checkbox", { name: /Beta/ }).check();
  await save.click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toContainText("除排除的 1 个商户外");
  await dialog.getByRole("button", { name: "确认执行", exact: true }).click();
  await expect(dialog).toHaveCount(0);
  expect(writes).toEqual([{ mode: "shared_except", tenants: ["tnt_beta"] }]);
  await expect(page.getByRole("button").filter({ hasText: "agent-open" })).toContainText("共享，排除 1 个商户");
});

test("node access preserves tenant selections and confirms before discarding them", async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 800 });
  const writes: unknown[] = [];
  await page.route("**/api/operator/operator/v1/node-access", route => route.fulfill({ json: { items: [
    { node_id: "agent-edit", mode: "dedicated", tenants: ["tnt_alpha"], updated_at: at, updated_by: "operator" },
    { node_id: "agent-other", mode: "private", tenants: [] },
  ] } }));
  await page.route("**/api/operator/operator/v1/node-access/agent-edit", async route => {
    const body = route.request().postDataJSON();
    writes.push(body);
    await route.fulfill({ json: { node_id: "agent-edit", ...body, updated_at: at, updated_by: "operator" } });
  });
  await page.route("**/api/operator/operator/v1/tenants?*", route => {
    const query = new URL(route.request().url()).searchParams.get("q");
    const items = [
      { id: "tnt_alpha", name: "Alpha", status: "active", created_at: at },
      { id: "tnt_beta", name: "Beta", status: "active", created_at: at },
    ].filter(tenant => !query || tenant.name.startsWith(query));
    return route.fulfill({ json: { items, next_cursor: "" } });
  });

  await page.goto("/operator/node-access");
  const edit = page.getByRole("button").filter({ hasText: "agent-edit" });
  const other = page.getByRole("button").filter({ hasText: "agent-other" });
  const save = page.getByRole("button", { name: "保存", exact: true });
  const privateMode = page.getByRole("radio", { name: "不共享", exact: true });
  const dedicatedMode = page.getByRole("radio", { name: "指定租户", exact: true });
  const alpha = page.getByRole("checkbox", { name: /Alpha/ });
  const beta = page.getByRole("checkbox", { name: /Beta/ });
  const dialog = page.getByRole("dialog");
  await edit.click();
  await expect(alpha).toBeChecked();
  await expect(save).toBeDisabled();
  await alpha.uncheck();
  await expect(save).toBeDisabled();
  await alpha.check();
  await expect(save).toBeDisabled();
  await page.getByRole("textbox", { name: "按租户 ID、名称、用户名或邮箱搜索" }).fill("Beta");
  await beta.check();
  await expect(page.getByRole("button", { name: "移除 Alpha" })).toBeVisible();

  await privateMode.check();
  await save.click();
  await expect(dialog).toContainText("保存后将移除当前的商户绑定");
  await dialog.getByRole("button", { name: "取消", exact: true }).click();
  await dedicatedMode.check();
  await expect(alpha).toBeChecked();
  await expect(beta).toBeChecked();
  await other.click();
  await expect(dialog).toContainText("agent-other");
  await dialog.getByRole("button", { name: "取消", exact: true }).click();
  await expect(beta).toBeChecked();
  await other.click();
  await dialog.getByRole("button", { name: "放弃修改", exact: true }).click();
  await expect(privateMode).toBeChecked();
  await edit.click();
  await expect(alpha).toBeChecked();
  await expect(beta).not.toBeChecked();
  expect(writes).toHaveLength(0);

  await beta.check();
  await save.click();
  await expect(save).toBeDisabled();
  expect(writes).toEqual([{ mode: "dedicated", tenants: ["tnt_alpha", "tnt_beta"] }]);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(320);
});

test("fleet tabs filter nodes, status counts and search together", async ({ page }) => {
  const ownedId = `tnode.tenant.${"a".repeat(32)}`;
  const nodeIds = ["agent-shared", "agent-dedicated", "agent-private", ownedId];
  await page.route("**/api/operator/operator/v1/nodes/states", route => route.fulfill({ json: {
    items: nodeIds.map(node_id => ({ node_id, pending_approval: false, disabled: false, maintenance: false, first_seen_at: at, last_seen_at: at })),
  } }));
  await page.route("**/api/operator/operator/v1/nodes", route => route.fulfill({ json: {
    collected_at: at, replicas: [], partial: false,
    nodes: nodeIds.map(node_id => ({ node_id, live: node_id !== "agent-dedicated", maintenance: false, observed_at: at })),
  } }));
  await page.route("**/api/operator/operator/v1/node-access", route => route.fulfill({ json: { items: [
    { node_id: "agent-shared", mode: "shared", tenants: [] },
    { node_id: "agent-dedicated", mode: "dedicated", tenants: ["tenant"] },
  ] } }));

  await page.goto("/operator/fleet");
  const all = page.getByRole("tab", { name: "全部", exact: true });
  const cloud = page.getByRole("tab", { name: "在线AI", exact: true });
  const dedicated = page.getByRole("tab", { name: "独享AI", exact: true });
  const panel = page.getByRole("tabpanel");
  const headings = panel.getByRole("heading", { level: 2 });
  await expect(all).toHaveAttribute("aria-selected", "true");
  await expect(headings).toHaveCount(4);

  await cloud.click();
  await expect(panel).toHaveAccessibleName("在线AI");
  await expect(headings).toHaveText(["agent-shared"]);
  await panel.getByRole("button", { name: "在线 1", exact: true }).click();

  await dedicated.click();
  await expect(panel).toHaveAccessibleName("独享AI");
  await expect(headings).toHaveText([ownedId]);
  await expect(panel.getByText("显示 1 / 2 个节点")).toBeVisible();
  await panel.getByRole("button", { name: "全部 2", exact: true }).click();
  await expect(headings).toHaveText([ownedId, "agent-dedicated"]);

  const search = panel.getByRole("textbox", { name: "筛选节点 ID、标签或运行时" });
  await search.fill("agent-private");
  await expect(panel.getByText("没有符合筛选条件的节点")).toBeVisible();
  await all.click();
  await expect(search).toHaveValue("agent-private");
  await expect(headings).toHaveText(["agent-private"]);
});

test("fleet node buttons enable and stop sharing after confirmation", async ({ page }) => {
  let mode = "private";
  const writes: unknown[] = [];
  const ownedId = `tnode.tenant.${"a".repeat(32)}`;
  await page.route("**/api/operator/operator/v1/nodes/states", route => route.fulfill({ json: { items: ["agent-inline", ownedId].map(node_id => ({ node_id, pending_approval: false, disabled: false, maintenance: false, first_seen_at: at, last_seen_at: at })) } }));
  await page.route("**/api/operator/operator/v1/node-access", route => route.fulfill({ json: { items: [{ node_id: "agent-inline", mode, tenants: [] }] } }));
  await page.route("**/api/operator/operator/v1/node-access/agent-inline", async route => {
    const body = route.request().postDataJSON();
    writes.push(body); mode = body.mode;
    await route.fulfill({ json: { node_id: "agent-inline", mode, tenants: [] } });
  });
  await page.goto("/operator/fleet");
  await expect(page.getByRole("button", { name: "开启共享", exact: true })).toHaveCount(1);
  await page.getByRole("button", { name: "开启共享", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toContainText("agent-inline");
  expect(writes).toHaveLength(0);
  await dialog.getByRole("button", { name: "确认执行", exact: true }).click();
  await expect(dialog).toHaveCount(0);
  await page.getByRole("button", { name: "停止共享", exact: true }).click();
  await expect(dialog).toContainText("有效的独享账号权益仍保留");
  await dialog.getByRole("button", { name: "确认执行", exact: true }).click();
  await expect(dialog).toHaveCount(0);
  await expect(page.getByRole("button", { name: "开启共享", exact: true })).toBeEnabled();
  expect(writes).toEqual([{ mode: "shared", tenants: [] }, { mode: "private", tenants: [] }]);
  await expect(page.getByText("共享状态已保存，正在同步至各 Gateway。", { exact: true })).toBeVisible();
});

test("fleet sharing warns before replacing dedicated bindings and never retries a write automatically", async ({ page }) => {
  let writes = 0;
  await page.route("**/api/operator/operator/v1/nodes/states", route => route.fulfill({ json: { items: [
    { node_id: "agent-dedicated", pending_approval: false, disabled: false, maintenance: false, first_seen_at: at, last_seen_at: at },
  ] } }));
  await page.route("**/api/operator/operator/v1/node-access", route => route.fulfill({ json: { items: [{ node_id: "agent-dedicated", mode: "dedicated", tenants: ["tenant"] }] } }));
  await page.route("**/api/operator/operator/v1/node-access/agent-dedicated", async route => {
    writes++;
    await route.fulfill({ status: 503, json: { error: "private diagnostic" } });
  });
  await page.goto("/operator/fleet");
  await page.getByRole("button", { name: "开启共享", exact: true }).click();
  const dialog = page.getByRole("dialog");
  await expect(dialog).toContainText("开启共享会替换当前的指定租户绑定。");
  await dialog.getByRole("button", { name: "确认执行", exact: true }).click();
  await expect(dialog.getByRole("alert")).toBeVisible();
  expect(writes).toBe(1);
  await expect(dialog).not.toContainText("private diagnostic");
});

test("fleet sharing stays disabled when the current sharing policy cannot load", async ({ page }) => {
  await page.route("**/api/operator/operator/v1/node-access", route => route.fulfill({ status: 404, json: { error: "not_found" } }));
  await page.goto("/operator/fleet");
  await expect(page.getByRole("button", { name: "开启共享", exact: true })).toBeDisabled();
});

test("node access cannot open manual nodes until the current policies load", async ({ page }) => {
  await page.route("**/api/operator/operator/v1/node-access", route => route.fulfill({ status: 404, json: { error: "not_found" } }));
  await page.goto("/operator/node-access");
  await expect(page.getByRole("button", { name: "打开", exact: true })).toBeDisabled();
  await expect(page.getByRole("radio")).toHaveCount(0);
});

test("fleet shows a restricted Claude login and links to the official review page", async ({ page }) => {
  const node_id = "agent-claude";
  await page.route("**/api/operator/operator/v1/nodes/states", route => route.fulfill({ json: {
    items: [{ node_id, pending_approval: false, disabled: false, maintenance: false, first_seen_at: at, last_seen_at: at }],
  } }));
  await page.route("**/api/operator/operator/v1/nodes", route => route.fulfill({ json: {
    collected_at: at, replicas: [], partial: false,
    nodes: [{ node_id, live: true, maintenance: false, observed_at: at,
      cli_usage: [{ runtime_id: "claude-local", kind: "claude", status: "restricted", checked_at: at }] }],
  } }));

  await page.goto("/operator/fleet");
  const review = page.getByRole("link", { name: "Claude 账号受限，已暂停调用。查看详情或申诉" });
  await expect(review).toBeVisible();
  await expect(review).toHaveAttribute("href", "https://claude.ai/restricted");
  await expect(review).toHaveAttribute("rel", "noopener noreferrer");
});

test("fleet co-rental searches users, saves tenant IDs and restores off-page selections", async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 800 });
  const node_id = "agent-pool";
  const writes: unknown[] = [];
  let policy = { node_id, mode: "shared_except", tenants: ["tnt_beta"] };
  const alpha = { id: "tnt_alpha", name: "A", user_name: "Alice", email: "alice@example.com", status: "active", created_at: at };
  const beta = { id: "tnt_beta", name: "B", user_name: "Bob", email: "bob@example.com", status: "active", created_at: at };
  await page.route("**/api/operator/operator/v1/nodes/states", route => route.fulfill({ json: { items: [
    { node_id, pending_approval: true, disabled: false, maintenance: false, first_seen_at: at, last_seen_at: at },
  ] } }));
  await page.route("**/api/operator/operator/v1/node-access", route => route.fulfill({ json: { items: [policy] } }));
  await page.route("**/api/operator/operator/v1/node-access/agent-pool", async route => {
    const body = route.request().postDataJSON();
    writes.push(body);
    policy = { node_id, ...body };
    await route.fulfill({ json: policy });
  });
  await page.route("**/api/operator/operator/v1/tenants?*", route => {
    const params = new URL(route.request().url()).searchParams;
    const ids = params.get("ids")?.split(",");
    const items = ids ? [alpha, beta].filter(row => ids.includes(row.id)) : params.get("q") === beta.email ? [beta] : [alpha];
    return route.fulfill({ json: { items: params.get("contact") === "1" ? items : [] } });
  });
  await page.goto("/operator/fleet");
  const open = page.getByRole("button", { name: "合租设置", exact: true });
  const dialog = page.getByRole("dialog");
  const save = dialog.getByRole("button", { name: "保存", exact: true });
  await open.click();
  await expect(save).toBeDisabled();
  await dialog.getByRole("checkbox", { name: /Alice.*alice@example.com.*tnt_alpha/ }).check();
  await dialog.getByRole("textbox").fill(beta.email);
  const bob = dialog.getByRole("checkbox", { name: /Bob.*bob@example.com.*tnt_beta/ });
  await expect(bob).not.toBeChecked();
  await bob.check();
  await expect(dialog.getByRole("button", { name: /移除 Alice/ })).toContainText(alpha.email);
  expect(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
  await save.click();
  await expect(page.getByText("合租 2 个租户")).toBeVisible();
  expect(writes).toEqual([{ mode: "dedicated", tenants: [alpha.id, beta.id] }]);

  await open.click();
  await expect(save).toBeDisabled();
  const removeBob = dialog.getByRole("button", { name: /移除 Bob/ });
  await expect(removeBob).toContainText(beta.email);
  await removeBob.click();
  await dialog.getByRole("button", { name: /移除 Alice/ }).click();
  await expect(save).toBeDisabled();
  await dialog.getByRole("checkbox", { name: /Alice/ }).check();
  await save.click();
  await expect(page.getByText("合租 1 个租户")).toBeVisible();
  expect(writes[1]).toEqual({ mode: "dedicated", tenants: [alpha.id] });
  await page.getByRole("button", { name: "审批通过", exact: true }).click();
  await expect(dialog).toContainText("保留当前合租名单");
  await expect(dialog.getByRole("checkbox")).toHaveCount(0);
});
