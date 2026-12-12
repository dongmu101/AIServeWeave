import { test, expect } from "./fixtures.ts";

// Reuse the same document across breakpoints so stale inline widths also fail.
const tenantPages = [
  "", "/account", "/audit", "/audit?tab=requests", "/billing", "/docs", "/docs/clients",
  "/jobs", "/jobs/history", "/jobs/history/job_p10", "/keys", "/models", "/nodes", "/profile",
  "/quota", "/settings", "/usage", "/users", "/video-tasks", "/workflows",
];
const operatorPages = [
  "/account", "/agent-enrollment", "/alert-rules", "/alerts", "/api-docs", "/ark", "/audit",
  "/billing", "/comfyui-managed", "/fleet", "/metrics", "/model-access", "/model-pulls", "/models",
  "/node-access", "/node-providers", "/operators", "/requests", "/routes", "/usage",
  "/workflow-templates", "/workflows",
];

for (const path of [
  ...tenantPages.map(page => "/console" + page),
  ...operatorPages.map(page => "/operator" + page),
]) {
  test(`responsive workspace ${path}`, async ({ page }) => {
    await page.setViewportSize({ width: 2560, height: 1200 });
    await page.goto(path);
    const main = page.getByRole("main");
    await expect(main.locator("h1").first()).toBeVisible();
    await expect(main.locator('[aria-busy="true"]')).toHaveCount(0);
    for (const [width, height] of [[2560, 1200], [768, 900], [320, 568]]) {
      await page.setViewportSize({ width, height });
      const frame = await main.evaluate(element => {
        const header = document.querySelector("header")!;
        const content = Array.from(element.children).find(child => child.getBoundingClientRect().width > 0)!;
        const bounds = content.getBoundingClientRect();
        return {
          headerHeight: header.getBoundingClientRect().height,
          headerScroll: header.scrollWidth,
          height: element.clientHeight,
          width: element.getBoundingClientRect().width,
          overflow: element.scrollWidth - element.clientWidth,
          brandLeft: header.querySelector("a")!.getBoundingClientRect().left,
          accountRight: header.clientWidth - header.lastElementChild!.getBoundingClientRect().right,
          left: bounds.left, right: element.clientWidth - bounds.right,
        };
      });
      expect.soft(frame, `${width}px`).toEqual({
        headerHeight: 56, headerScroll: width, height: height - 56,
        width, overflow: 0, brandLeft: 16, accountRight: 16, left: 16, right: 16,
      });
      if (path.startsWith("/console/docs")) {
        const title = await main.locator("h1").first().boundingBox();
        expect(title!.x + title!.width).toBeCloseTo(await main.evaluate(element => element.clientWidth - 16), 0);
      }
    }
  });
}
