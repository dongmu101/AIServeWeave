// Playwright is used only to exercise the ordinary OpenVSCode web UI.
const { chromium } = require("../../service/aiServeWeaveConsole/node_modules/@playwright/test");
const { createInterface } = require("node:readline");

async function probe() {
  const browser = await chromium.launch({ headless: true });
  const page = await browser.newPage({ viewport: { width: 1400, height: 900 } });
  const commands = createInterface({ input: process.stdin });
  const lines = commands;
  page.setDefaultTimeout(15000);
  try {
    const folder = "/home/ubuntu/work";
    const url = new URL(process.argv[2]);
    if (url.hostname !== "127.0.0.1") throw Error("Only the local probe is supported");
    url.searchParams.set("tkn", process.env.PROBE_TOKEN);
    url.searchParams.set("folder", folder);
    await page.goto(url.href, { waitUntil: "domcontentloaded" });
    await page.locator(".monaco-workbench").waitFor({ timeout: 40000 });
    const trust = page.getByRole("button", { name: /Yes, I trust/i });
    await trust.waitFor({ timeout: 5000 }).catch(() => {});
    if (await trust.isVisible()) await trust.click();

    const command = process.argv[3] === "pool" ? "Claude Code: Open in Side Bar" : "Claude Code: Open in New Tab";
    // Wait for the command palette to own focus before typing. Extension
    // registration can finish after the first palette has already opened.
    const palette = page.locator(".quick-input-widget input:visible").first();
    for (let attempt = 0; attempt < 3; attempt++) {
      try {
        if (await trust.isVisible()) await trust.click();
        await page.keyboard.press("F1");
        await palette.waitFor({ timeout: 3000 });
        await palette.fill(">" + command);
        await page.getByText(command, { exact: true }).first().waitFor({ timeout: 6000 });
        await page.keyboard.press("Enter");
        break;
      } catch (err) {
        if (attempt === 2) throw err;
        await page.keyboard.press("Escape");
      }
    }
    // This is a fresh empty directory inside the networkless container.
    const trustFolder = page.getByText("Trust folder", { exact: true });
    await trustFolder.waitFor();
    const visibleText = await page.locator("body").innerText();
    if (!visibleText.split("\n").some((line) => line.trim() === folder)) {
      throw Error("Unexpected Claude workspace");
    }
    await trustFolder.click();

    const chatInput = '[role="textbox"][aria-label="Message input"]';
    let chat;
    for (let i = 0; i < 100 && !chat; i++) {
      for (const frame of page.frames()) {
        if (frame.parentFrame()?.parentFrame() && await frame.locator(chatInput).isVisible()) {
          chat = frame;
          break;
        }
      }
      if (!chat) await page.waitForTimeout(150);
    }
    if (!chat) throw Error("Claude input unavailable");
    // Restrict snapshots to the new assistant row. The driver never receives
    // the expected answer and never searches for a known response string.
    const rows = chat.locator("[data-assistant-message][data-row-id]");
    let existing = [], previous = "";
    console.log(JSON.stringify("ready"));
    for await (const line of lines) {
      const { op, text } = JSON.parse(line);
      if (op === "new") {
        // Stop hooks can finish before the webview has returned to input mode.
        // Retry only the local clear action, never a submitted user prompt.
        const input = chat.locator(chatInput);
        for (let attempt = 0; attempt < 2; attempt++) {
          await chat.getByRole("button", { name: "Stop", exact: true }).waitFor({ state: "hidden" });
          await input.fill("/clear");
          await input.press("Enter");
          try {
            await rows.first().waitFor({ state: "detached", timeout: 4000 });
            break;
          } catch (err) {
            if (attempt === 1) throw err;
            console.error("Retrying workspace clear");
            await input.press("Escape");
          }
        }
        await input.waitFor();
        console.log(JSON.stringify("new"));
      } else if (op === "drop") {
        // Fault injection: close the real browser before the next turn.
        await browser.close();
        return;
      } else if (op === "send") {
        existing = await rows.evaluateAll((nodes) => nodes.map((n) => n.dataset.rowId));
        previous = "";
        await chat.locator(chatInput).click();
        await page.keyboard.insertText(text);
        await page.keyboard.press("Enter");
      } else if (op === "next") {
        const result = await chat.waitForFunction(({ existing, previous }) => {
          const messages = document.querySelectorAll("[data-assistant-message][data-row-id]");
          const current = Array.from(messages)
            .filter((node) => !existing.includes(node.dataset.rowId))
            // A completed row includes a localized timestamp outside its
            // rendered Markdown. Read only the message body.
            .flatMap((node) => Array.from(node.querySelectorAll(':scope > span[class^="root_"]')))
            .map((body) => body.innerText.trim())
            .filter(Boolean)
            .join("\n");
          return current && current !== previous ? current : null;
        }, { existing, previous }, { timeout: 65000 });
        previous = await result.jsonValue();
        await result.dispose();
        console.log(JSON.stringify(previous));
      } else if (op === "stop") {
        await chat.getByRole("button", { name: "Stop", exact: true }).click();
        console.log(JSON.stringify("stopped"));
      } else {
        throw Error("Unknown driver command");
      }
    }
  } finally {
    commands.close();
    await browser.close();
  }
}
probe().catch((err) => {
  console.error(String(err).replaceAll(process.env.PROBE_TOKEN, "[token]"));
  process.exitCode = 1;
});
