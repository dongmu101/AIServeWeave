import { test, expect } from "./fixtures.ts";

for (const path of ["/console/nodes", "/operator/agent-enrollment"]) {
  test(`copy maintenance commands without issuing credentials on ${path}`, async ({ page, context }) => {
    await context.grantPermissions(["clipboard-read", "clipboard-write"]);
    const posts: string[] = [];
    page.on("request", request => {
      if (request.method() === "POST" && request.url().includes("install-codes")) posts.push(request.url());
    });
    await page.goto(path);
    await page.getByRole("button", { name: "更新与卸载 Agent" }).click();
    const dialog = page.getByRole("dialog", { name: "更新与卸载 Agent" });
    await dialog.getByLabel("平台地址").fill("https://www.open7x.com");
    await expect(dialog.locator("pre").first()).toContainText("sudo bash -s -- --upgrade");
    await dialog.getByRole("region", { name: "更新 Agent" }).getByRole("button").click();
    await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toContain("/agent/install.sh' | sudo bash -s -- --upgrade");
    await page.setViewportSize({ width: 320, height: 680 });
    await dialog.getByRole("combobox").selectOption("macos");
    await expect(dialog.locator("pre").first()).not.toContainText("sudo");
    await dialog.getByRole("region", { name: "卸载 Agent" }).getByRole("button").click();
    await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toContain("/agent/uninstall.sh' | bash");
    expect(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true);
    expect(posts).toEqual([]);
  });
}
