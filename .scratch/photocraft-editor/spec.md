# Studio 图片编辑器（PhotoCraft 网页版 + AI）

状态：最小原型已交付（01–03 完成，04 部分完成），默认测试通过；未经真实部署验收（2026-12-06）

## 需求

Studio 部署在 Web，用户在浏览器里打开图片编辑器编辑图片，AI 能接入。

决定（用户已确认，2026-12-06）：

- 编辑器选用 [storytold/photocraft](https://github.com/storytold/photocraft) 的网页版（Rust + egui，编译为 WebAssembly，MIT OR Apache-2.0）。以 v0.24.1 为基线。
- AI 两类都做：
  1. **AI 操作编辑器**：LLM 以工具调用驱动 PhotoCraft 命令（调色、裁剪、加文字……），在浏览器里执行，用户可见可撤销。
  2. **AI 生成能力**：在编辑器中把图像/选区交给 Studio 已有的生图（带参考图），结果作为新图层导回。
- 先记录（本文件与 `issues/`），再按任务顺序实施；先做最小原型（open / dispatch / export）验证链路。

## 现状调研（2026-12-06）

- PhotoCraft 网页版是纯静态站（`photocraft-web-<ver>.zip`，约 32 MB 压缩包；应用 wasm 约 70 MB，gzip 后约 28.5 MB），无服务端。需要 WebGPU 或 WebGL2。
- 网页版**没有任何宿主接口**：`apps/photocraft-web/src/web.rs` 只用浏览器文件选择打开、`write` 回调直接触发下载；URL 参数只有诊断开关（`?webgl`、`?cpu`、`?free-mb`）。控制通道（`photocraft --control`）与 MCP（`photocraft-cli mcp`）只在原生桌面/CLI 中存在。
- 引擎是命令驱动：约 700 个命令，每个有稳定 `CommandId` 与 JSON 参数 schema（`CommandRegistry`），UI、CLI、MCP 都走 `Session.dispatch(doc, CommandInvocation{id, params})`。引擎编译进网页版 wasm，所以只缺一层 JS 桥。
- 未发布 crates.io / npm 包；项目自述为 early alpha，上游几乎每天更新。
- Gateway 的 OpenAI 兼容 `/v1/chat/completions` 已支持 function 工具（`httpapi/chat.go`）；Studio 对话（`/studio/v1/conversations`）目前不支持客户端工具。

## 架构

```
Studio 页面 /media/edit（Next.js）
 ├─ AI 面板 ──LLM 工具调用──┐
 │                          │ postMessage（同源）
 └─ <iframe src="/photocraft/?embed=1">  ← fork 的 photocraft-web
       └─ 宿主桥（新增 Rust，wasm-bindgen）
            open / commands / dispatch / export / snapshot / 事件
```

### 宿主桥协议（v1，已实现：`apps/photocraft-web/src/host_bridge.rs`；宿主客户端 `service/aiServeWeaveStudio/lib/studio/photocraft-bridge.ts`）

- 只在 URL 带 `embed=1` 且页面确实在 frame 中时启用；只接受 `event.origin === location.origin` 且 `event.source` 为父窗口的消息，其余忽略。
- 请求 `{"pc": 1, "id": <number>, "method": <string>, "params"?: {…}, "bytes"?: ArrayBuffer|Uint8Array}`；应答 `{"pc": 1, "id", "ok": true, "result", "bytes"?: ArrayBuffer}` 或 `{"pc": 1, "id", "ok": false, "error": {"code", "message"}}`。二进制以 `ArrayBuffer` transfer，不 base64。
- 事件：`{"pc": 1, "event": "ready", "version"}`，应用启动时发一次。宿主监听可能晚于它（服务端渲染的 iframe 先开始加载），所以宿主另以 `hello` 轮询握手。
- 方法：
  - `hello {}` → `{version}`。
  - `open {name?}` + bytes → `{warnings}`；单个文件上限 256 MiB（`too_large`）。
  - `dispatch {command, params?}`：以编程方式在当前文档执行一条**引擎**命令（同控制通道 `engine.execute`：不弹对话框，模态对话框打开时拒绝），一步撤销；失败码 `command_failed`。
  - `commands {}`：`command.list`（id、label、menu、params 说明文本、enabled、disabledReason、needsDocument、keywords）。注意 params 是给 agent 读的说明文本，不是 JSON Schema。
  - `state {}` → `{documents: [{index, name, width, height, dirty, active}], active}`。
  - `export {format?: png|jpeg|webp, quality?: 1..100}` → `{name, mime, warnings}` + bytes；拼合导出当前文档，不触发下载。
  - `markSaved {}`：当前文档记为已保存（宿主已存下导出结果），避免离开页面的提示。
- 启动后台任务的请求（大文件打开、长滤镜）在任务结束时才应答 `{job, done: true}`。
- 错误码：`bad_request`、`too_large`、`open_failed`、`command_failed`、`no_document`、`export_failed`、`unknown_method`。
- 尚未实现：`snapshot`（宿主可用 `export` 后自行缩放）、编辑器内「保存」通知宿主（`saveRequested`）、置入为新图层（AI 生成回填需要）。

### Studio 侧

- 托管：fork 的网页版构建产物放在 Studio 同源 `/photocraft/` 下（候选：构建时复制进 `public/photocraft/`；或单独静态容器由反向代理挂载）。需带会话才能访问（`proxy.ts` 已对非 api 路径要求会话 Cookie）。
- 页面：侧边栏「编排」下新增「图片编辑」`/media/edit`；从生图结果、历史与编排产物「在编辑器中打开」。
- 存回：导出的图片作为文件上传，可在生图参考图、视频首尾帧与编排输入中复用（沿用现有上传/`ref_N` 路径，不新增存储）。
- AI 操作：命令白名单（几十个常用、`Instant`、参数可校验）映射为工具；LLM 调用经 Gateway（具体入口见 issue 05 的待定项）；工具在浏览器里经桥执行，结果与 `snapshot` 回传给模型。
- AI 生成：导出当前图层/选区 → Studio 生图（参考图）→ `open`/置入为新图层。

## fork 的位置与改动（2026-12-06）

- 源码快照：`third_party/photocraft/`，上游 storytold/photocraft tag v0.24.1（tarball，不含上游 git 历史）。改动同时以补丁保存在 `third_party/photocraft-patches/`，升级流程见该目录 README（`scripts/update-photocraft.sh`、`export-photocraft-patches.sh`、`test-photocraft.sh`）。改动处均以 `AIServeWeave fork` 注释标出：
  - `crates/ui-egui/src/app/host_embed.rs`（新增）：`host_execute`、`host_open`、`host_job_running`；`app.rs`、`lib.rs` 导出 `HostOutcome`。
  - `apps/photocraft-web/src/host_bridge.rs`（新增）、`main.rs`、`web.rs`（安装并每帧处理）、`Cargo.toml`（web-sys `MessageEvent`）。
  - **上游缺陷修复**：v0.24.x 网页版启动即 panic「time not implemented on this platform」（上游 issue #21023、#21180 未修，main 同样存在）。原因是 `app/frame.rs` 每帧以 `std::time::Instant::now()` 调 `prefs_ui::tick`。改为 `web_time::Instant`，并在 wasm 上不编译自动保存（craft-platform 的计时器写死 std Instant；网页版本来就没有自动保存）：`app/frame.rs`、`prefs/prefs_ui/save.rs`。
- 构建：`scripts/build-photocraft.sh`（trunk 0.21.14，Rust 1.100.0 + wasm32）→ `service/aiServeWeaveStudio/public/photocraft/`（gitignore）。wasm 约 70 MB（未压缩），gzip 后约 28.5 MB（2026-12-06 实测；上游 README 的 24 MB / 11 MB 是 0.8 时的数据）。需反向代理对 `application/wasm` 启用压缩，且资源带哈希可长期缓存。

## 风险

- 长期维护 fork，定期合并上游；桥代码尽量集中在 `apps/photocraft-web/src/` 新文件，减少冲突。
- 首次加载约 30 MB（gzip）；界面为 Photoshop 风格，手机不可用（页面需提示）。
- 浏览器须支持 WebGPU 或 WebGL2。
- alpha 项目，命令 id 与参数可能变化：白名单与工具 schema 跟随固定版本生成，升级时重新核对。

## 任务

见 `issues/`：

- [x] 01 fork 与构建环境
- [x] 02 photocraft-web 宿主桥（最小：open / dispatch / export）
- [x] 03 Studio 托管 `/photocraft/`
- [ ] 04 Studio 编辑页与打开/存回（页面、打开、导出已做；结果页入口与存回 Studio 未做）
- [ ] 05 AI 操作编辑器
- [ ] 06 AI 生成接入编辑器
- [ ] 07 文档与 STATUS
