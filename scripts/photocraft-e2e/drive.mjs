// drive.mjs runs the host-bridge end-to-end test (scripts/test-photocraft.sh): it serves
// host.html and the built editor from one origin, opens the page in headless Chrome over
// the DevTools protocol, prints each check, and writes the editor's command ids.
// drive.mjs 运行宿主桥端到端测试：同源提供 host.html 与已构建的编辑器，经 DevTools 协议在
// 无头 Chrome 中打开页面，逐项打印检查结果，并写出编辑器的命令 id。
//
// Usage / 用法: node drive.mjs <built site dir> <command ids output file>
// Env: CHROME (browser binary), PHOTOCRAFT_E2E_TIMEOUT_MS (default 300000).

import { spawn } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { dirname, extname, join, normalize, resolve, sep } from "node:path";
import { fileURLToPath } from "node:url";

const [siteDir, commandsOut] = process.argv.slice(2);
if (!siteDir || !commandsOut) {
  console.error("usage: node drive.mjs <built site dir> <command ids output file>");
  process.exit(2);
}
const here = dirname(fileURLToPath(import.meta.url));
const site = resolve(siteDir);
const timeoutMs = Number(process.env.PHOTOCRAFT_E2E_TIMEOUT_MS ?? 300000);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const TYPES = { ".html": "text/html; charset=utf-8", ".js": "text/javascript", ".wasm": "application/wasm", ".txt": "text/plain", ".json": "application/json" };
const server = createServer((req, res) => {
  const path = decodeURIComponent(new URL(req.url, "http://x").pathname);
  let file;
  if (path === "/" || path === "/host.html") file = join(here, "host.html");
  else if (path.startsWith("/photocraft/")) {
    file = normalize(join(site, path.slice("/photocraft/".length)));
    if (file !== site && !file.startsWith(site + sep)) file = "";
  }
  try {
    if (!file || !statSync(file).isFile()) throw new Error("missing");
    res.writeHead(200, { "content-type": TYPES[extname(file)] ?? "application/octet-stream" });
    res.end(readFileSync(file));
  } catch {
    res.writeHead(404).end();
  }
});
await new Promise((r) => server.listen(0, "127.0.0.1", r));
const origin = `http://127.0.0.1:${server.address().port}`;

function chromePath() {
  if (process.env.CHROME) return process.env.CHROME;
  if (process.platform === "darwin") return "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome";
  return "google-chrome";
}
const profile = mkdtempSync(join(tmpdir(), "photocraft-e2e-"));
// SwiftShader gives a WebGL2 device without a GPU, as in CI. / SwiftShader 无需 GPU 即可提供 WebGL2。
const chrome = spawn(chromePath(), [
  "--headless=new", `--user-data-dir=${profile}`, "--remote-debugging-port=0", "--no-first-run", "--no-default-browser-check",
  "--use-angle=swiftshader", "--enable-unsafe-swiftshader", "--window-size=1300,900", "about:blank",
], { stdio: ["ignore", "ignore", "pipe"] });
let exitCode = 1;
const cleanup = () => {
  chrome.kill();
  server.close();
  try { rmSync(profile, { recursive: true, force: true }); } catch { /* still held by Chrome */ }
};

try {
  // Chrome prints the DevTools endpoint on stderr. / Chrome 在 stderr 输出 DevTools 地址。
  const endpoint = await new Promise((resolveEndpoint, reject) => {
    let buffered = "";
    const timer = setTimeout(() => reject(new Error("Chrome did not start (set CHROME to its binary)")), 30000);
    chrome.on("error", (e) => reject(new Error(`cannot start Chrome: ${e.message} (set CHROME)`)));
    chrome.stderr.on("data", (chunk) => {
      buffered += chunk;
      const m = buffered.match(/DevTools listening on (ws:\/\/\S+)/);
      if (m) { clearTimeout(timer); resolveEndpoint(m[1]); }
    });
  });
  const port = new URL(endpoint).port;
  const target = await (await fetch(`http://127.0.0.1:${port}/json/new?${origin}/host.html`, { method: "PUT" })).json();
  const ws = new WebSocket(target.webSocketDebuggerUrl);
  let id = 0;
  const pending = new Map();
  const errors = [];
  ws.onmessage = (m) => {
    const d = JSON.parse(m.data);
    if (d.id && pending.has(d.id)) { pending.get(d.id)(d); pending.delete(d.id); }
    if (d.method === "Runtime.exceptionThrown") errors.push((d.params.exceptionDetails.exception?.description ?? d.params.exceptionDetails.text).split("\n")[0]);
  };
  await new Promise((r, reject) => { ws.onopen = r; ws.onerror = () => reject(new Error("DevTools connection failed")); });
  const send = (method, params = {}) => new Promise((r) => { const i = ++id; pending.set(i, r); ws.send(JSON.stringify({ id: i, method, params })); });
  await send("Runtime.enable");

  const deadline = Date.now() + timeoutMs;
  let result = null;
  while (Date.now() < deadline) {
    const r = await send("Runtime.evaluate", { expression: "JSON.stringify(window.__result || null)", returnByValue: true });
    result = JSON.parse(r.result?.result?.value ?? "null");
    if (result?.done) break;
    await sleep(1000);
  }
  if (!result?.done) {
    console.log(`FAIL  the test did not finish within ${timeoutMs} ms`);
    for (const e of errors.slice(0, 5)) console.log(`      page error: ${e}`);
  } else {
    for (const c of result.checks) console.log(`${c.ok ? "ok  " : "FAIL"}  ${c.name}${c.ok ? "" : `\n      ${c.detail}`}`);
    for (const e of errors.slice(0, 5)) console.log(`      page error: ${e}`);
    writeFileSync(commandsOut, result.commands.join("\n") + "\n");
    const failed = result.checks.filter((c) => !c.ok).length;
    console.log(`${result.checks.length - failed}/${result.checks.length} checks passed, ${result.commands.length} commands`);
    exitCode = failed === 0 && result.checks.length > 0 ? 0 : 1;
  }
} catch (e) {
  console.log(`FAIL  ${e.message}`);
} finally {
  cleanup();
}
process.exit(exitCode);
