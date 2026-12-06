# 02 photocraft-web 宿主桥

Status: resolved
Blocked by: 01

## 内容

在 fork 的 `apps/photocraft-web/src/` 新增 `host_bridge.rs`，协议见 spec「宿主桥协议」。

第一步（最小原型）：`ready` 事件、`open`、`dispatch`、`export`；嵌入模式下 `write` 不触发下载。
第二步：`commands`、`snapshot`、`state`、`saveRequested`。

## 验收

- 宿主同源页面 postMessage 打开一张 PNG，dispatch 一个调整命令（如 `image.adjustments.invert` 或等价 id，以注册表为准），export 得到 PNG 字节且与预期一致。
- 非同源、非父窗口、未带 `?embed=1` 的消息全部被忽略。
- 不改动的情况下上游测试仍通过。

## Comments

2026-12-06：已实现 hello / open / dispatch / commands / state / export / markSaved 与 ready 事件，协议定稿见 spec。验证：无头 Chrome（SwiftShader WebGL2）同源宿主页走通 ready → open 64×32 PNG → state → commands（1031 条）→ dispatch `image.adjustments.invert`（左红变青、右蓝变黄）→ 未知命令 `command_failed` → export PNG → markSaved。clippy / 原生测试结果见 07。第二步（snapshot、saveRequested、置入为图层）未做。
