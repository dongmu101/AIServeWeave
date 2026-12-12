// Run after a Studio production build. Uses the existing Console Playwright install.
// Only loopback listeners and a disposable in-memory project store are used.
import { createServer } from "node:http";
import { spawn } from "node:child_process";
import { randomBytes } from "node:crypto";
import { createRequire } from "node:module";
import { fileURLToPath } from "node:url";
import { once } from "node:events";
import assert from "node:assert/strict";
import {
  deriveSessionKey,
  seal,
  SESSION_COOKIE,
} from "../service/aiServeWeaveStudio/lib/studio/session-payload.ts";
const { chromium } = createRequire(
  new URL("../service/aiServeWeaveConsole/package.json", import.meta.url),
)("@playwright/test");
const cwd = fileURLToPath(
  new URL("../service/aiServeWeaveStudio/", import.meta.url),
);
const secret = randomBytes(32).toString("hex");
let project, mask, source, output;
const files = new Map();
const gateway = createServer(async (req, res) => {
  const path = req.url.split("?")[0],
    post = req.method === "POST";
  const answer = (o) => {
    res.setHeader("content-type", "application/json");
    res.end(JSON.stringify(o));
  };
  const bytes = (b) => {
    res.setHeader("content-type", "image/png");
    res.end(b);
  };
  const request = () =>
    new Request("http://localhost", {
      method: "POST",
      headers: req.headers,
      body: req,
      duplex: "half",
    });
  if (path.endsWith("/image-models"))
    return answer({
      data: [
        {
          id: "gemini-nano-banana-3",
          name: "Gemini Nano Banana 3",
          studio: { modes: ["mask"], ratios: ["auto", "1:1"] },
        },
      ],
    });
  if (path.endsWith("/generations")) {
    const data = await request().formData();
    assert.equal(JSON.parse(data.get("request")).params.studio.mode, "mask");
    mask = Buffer.from(await data.get("mask").arrayBuffer());
    source = Buffer.from(await data.get("ref_1").arrayBuffer());
    return answer({ id: "frn_test", status: "running" });
  }
  if (path.endsWith("/runs/frn_test"))
    return answer({
      id: "frn_test",
      status: "succeeded",
      steps: [
        {
          outputs: {
            artifacts: JSON.stringify([
              { artifact_id: "sart_1", filename: "mask-1.png", kind: "image" },
            ]),
          },
        },
      ],
    });
  if (path.endsWith("/artifacts/sart_1")) return bytes(output);
  if (path.endsWith("/assets")) {
    if (req.headers["content-type"] === "application/json") {
      assert.deepEqual(await request().json(), {
        run_id: "frn_test",
        artifact_id: "sart_1",
      });
      const id = "ipa_" + files.size;
      files.set(id, output);
      return answer({ id });
    }
    const f = (await request().formData()).get("file");
    const id = "ipa_" + files.size;
    files.set(id, Buffer.from(await f.arrayBuffer()));
    return answer({ id });
  }
  if (path.includes("/assets/"))
    return bytes(files.get(path.split("/").at(-1)));
  if (path.endsWith("/image-projects") && post)
    project = { ...(await request().json()), id: "ip_test", version: 1 };
  if (req.method === "PATCH") {
    const data = await request().json();
    assert.equal(data.base_version, project.version);
    project = { ...project, ...data, version: project.version + 1 };
  }
  return answer({ project });
});
async function listen(s) {
  s.listen(0, "127.0.0.1");
  await once(s, "listening");
  return s.address().port;
}
const gw = await listen(gateway),
  probe = createServer(),
  port = await listen(probe);
probe.close();
const url = "http://127.0.0.1:" + port;
const next = spawn(
  process.execPath,
  [
    "node_modules/next/dist/bin/next",
    "start",
    "-p",
    String(port),
    "-H",
    "127.0.0.1",
  ],
  {
    cwd,
    env: {
      ...process.env,
      AISW_STUDIO_SESSION_SECRET: secret,
      AISW_STUDIO_GATEWAY_URL: "http://127.0.0.1:" + gw,
    },
  },
);
next.stderr.pipe(process.stderr);
let browser;
try {
  for (let i = 0; i < 60; i++) {
    try {
      await fetch(url + "/media/design", { redirect: "manual" });
      break;
    } catch {
      await new Promise((r) => setTimeout(r, 150));
    }
  }
  browser = await chromium.launch({
    channel: process.env.AISW_BROWSER_CHANNEL || "chrome",
    headless: true,
  });
  const page = await browser.newPage({
    viewport: { width: 1280, height: 820 },
  });
  page.setDefaultTimeout(12000);
  const errors = [];
  page.on("pageerror", (e) => {
    console.error(e);
    errors.push(e);
  });
  page.on("response", (r) => {
    if (r.status() >= 400) console.log(r.status(), r.url());
  });
  await page
    .context()
    .addCookies([
      {
        url,
        name: SESSION_COOKIE,
        value: seal(
          {
            token: "local",
            expiresAt: new Date(Date.now() + 600000).toISOString(),
            user: {
              id: "u",
              tenantId: "t",
              email: "test@example.org",
              role: "member",
              name: "test",
            },
          },
          deriveSessionKey(secret),
        ),
      },
    ]);
  await page.goto(url + "/media/design?new=1");
  const png = async (color) =>
    Buffer.from(
      await page.evaluate((color) => {
        const c = document.createElement("canvas");
        c.width = c.height = 800;
        const g = c.getContext("2d");
        g.fillStyle = color;
        g.fillRect(0, 0, 800, 800);
        return c.toDataURL().split(",")[1];
      }, color),
      "base64",
    );
  output = await png("blue");
  await page
    .locator('.design-rail input[type="file"]')
    .setInputFiles({
      name: "red.png",
      mimeType: "image/png",
      buffer: await png("red"),
    });
  await page.getByText("red.png", { exact: true }).waitFor();
  const click = (name) =>
    page.getByRole("button", { name, exact: true }).click();
  await click("AI 编辑");
  await click("局部重绘");
  const b = await page.locator(".design-board").boundingBox();
  await page.mouse.move(b.x + b.width / 2, b.y + b.height / 2);
  await page.mouse.down();
  await page.mouse.move(b.x + b.width / 2 + 40, b.y + b.height / 2, {
    steps: 5,
  });
  await page.mouse.up();
  await page.getByLabel("编辑指令").fill("蓝色");
  await click("开始局部重绘");
  await page.getByText("局部重绘 1", { exact: true }).waitFor();
  assert(mask?.length && source?.length);
  assert.deepEqual(
    await page.evaluate(async (data) => {
      const img = new Image();
      img.src = "data:image/png;base64," + data;
      await img.decode();
      const c = document.createElement("canvas");
      c.width = c.height = 800;
      const g = c.getContext("2d");
      g.drawImage(img, 0, 0);
      return [0, 400].map((n) => Array.from(g.getImageData(n, n, 1, 1).data));
    }, mask.toString("base64")),
    [
      [0, 0, 0, 255],
      [255, 255, 255, 255],
    ],
  );
  const read = async () => {
    const download = page.waitForEvent("download");
    await click("导出");
    const chunks = [];
    for await (const b of await (await download).createReadStream())
      chunks.push(b);
    return page.evaluate(async (data) => {
      const img = new Image();
      img.src = "data:image/png;base64," + data;
      await img.decode();
      const c = document.createElement("canvas");
      c.width = c.height = 800;
      const g = c.getContext("2d");
      g.drawImage(img, 0, 0);
      return [0, 400].map((n) => Array.from(g.getImageData(n, n, 1, 1).data));
    }, Buffer.concat(chunks).toString("base64"));
  };
  const expected = [
    [255, 0, 0, 255],
    [0, 0, 255, 255],
  ];
  assert.deepEqual(await read(), expected);
  await page.getByTitle("立即保存").click();
  await page.waitForTimeout(600);
  assert.equal(project.document.layers.length, 2);
  await page.reload();
  await page.getByTitle("立即保存").waitFor();
  assert.deepEqual(await read(), expected);
  await page.setViewportSize({ width: 390, height: 844 });
  await click("图层");
  await page.getByText("局部重绘 1", { exact: true }).waitFor();
  assert.equal(errors.length, 0);
  console.log(
    "PASS: AI mask upload, outside pixels, clipped result, save/reload, mobile layers",
  );
} finally {
  await browser?.close();
  next.kill("SIGTERM");
  gateway.closeAllConnections();
  gateway.close();
}
