// Playwright drives the ordinary OpenVSCode or code-server web UI.
const native = process.argv[3] === "native";
const { chromium } = require(native && process.env.AISW_PLAYWRIGHT_CORE
  ? process.env.AISW_PLAYWRIGHT_CORE
  : "../../service/aiServeWeaveConsole/node_modules/@playwright/test");
const { createInterface } = require("node:readline");

async function probe() {
  const browser = await chromium.launch({
    headless: true,
    executablePath: native ? process.env.AISW_CHROMIUM : undefined,
  });
  const page = await browser.newPage({ viewport: { width: 1400, height: 900 } });
  const commands = createInterface({ input: process.stdin });
  const lines = commands;
  page.setDefaultTimeout(15000);
  try {
    const folder = native ? process.env.AISW_WORKSPACE : "/home/ubuntu/work";
    const url = new URL(process.argv[2]);
    if (url.hostname !== "127.0.0.1") throw Error("Only the local probe is supported");
    if (!native) url.searchParams.set("tkn", process.env.PROBE_TOKEN);
    url.searchParams.set("folder", folder);
    await page.goto(url.href, { waitUntil: "domcontentloaded" });
    if (native) {
      const password = page.locator('input[type="password"]');
      await password.fill(process.env.PROBE_TOKEN);
      await password.press("Enter");
    }
    await page.locator(".monaco-workbench").waitFor({ timeout: 40000 });
    function checkWorkspace() {
      if (native && (new URL(page.url()).searchParams.get("folder") !== folder ||
          !/^\/private\/tmp\/aisw-vscode\.[a-zA-Z0-9]{8}\/work$/.test(folder))) {
        throw Error("Cannot confirm isolated workspace");
      }
    }
    checkWorkspace();
    const trust = page.getByRole("button", { name: /Yes, I trust/i });
    await trust.waitFor({ timeout: 5000 }).catch(() => {});
    if (await trust.isVisible()) await trust.click();
    if (native && await page.getByText("Restricted Mode", { exact: true }).first().isVisible()) {
      checkWorkspace();
      await page.keyboard.press("F1");
      const picker = page.locator(".quick-input-widget input:visible").first();
      await picker.fill(">Workspaces: Manage Workspace Trust");
      await page.getByText("Workspaces: Manage Workspace Trust", { exact: true }).first().waitFor();
      await page.keyboard.press("Enter");
      const manage = page.locator(".workspace-trust-editor, .workspace-trust-management-editor").first();
      await manage.waitFor();
      checkWorkspace();
      await manage.getByRole("button", { name: "Trust", exact: true }).click();
      await page.getByText("Restricted Mode", { exact: true }).first().waitFor({ state: "hidden" });
    }

    const command = native ? "Claude Code: Focus on Claude Code View" :
      process.argv[3] === "pool" ? "Claude Code: Open in Side Bar" : "Claude Code: Open in New Tab";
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
    if (native) await trustFolder.waitFor({ timeout: 6000 }).catch(() => {});
    else await trustFolder.waitFor();
    if (await trustFolder.isVisible()) {
      const visibleText = await page.locator("body").innerText();
      if (!visibleText.split("\n").some((line) => line.trim() === folder)) {
        throw Error("Unexpected Claude workspace");
      }
      await trustFolder.click();
    }

    const chatInput = '[role="textbox"][aria-label="Message input"],[role="textbox"][aria-label="消息输入框"]';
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
    const stopButton = () => chat.getByRole("button", { name: /^(Stop|Stop generating|停止.*)$/i });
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
          await stopButton().waitFor({ state: "hidden" });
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
        checkWorkspace();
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
        await stopButton().click();
        if (native) await stopButton().waitFor({ state: "hidden" });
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
