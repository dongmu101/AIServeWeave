# Agent 依赖的 CLI 官方文档

核对日期为 2026-12-12。修改适配器时，先看对应协议和本仓库的调用位置。下列版本是本次核对的本机版本，部署时以 Agent 服务账户的 PATH 为准。

| 运行时 | 主协议 | 本机版本 | 本仓库的接入说明 |
| --- | --- | --- | --- |
| `claude` | [Claude Code 程序化调用](https://code.claude.com/docs/en/headless) · [Markdown 版](https://code.claude.com/docs/en/headless.md) | 2.1.346 | [claudecode](../service/aiServeWeaveAgent/claudecode/README.md) |
| `codex` | [Codex App Server](https://developers.openai.com/codex/app-server/) | 0.177.3 | [codexcli](../service/aiServeWeaveAgent/codexcli/README.md) |
| `antigravity` | [Antigravity Headless](https://antigravity.google/docs/cli/headless/) | 1.5.25 | [cliagent](../service/aiServeWeaveAgent/cliagent/README.md) |

## Claude Code

- [CLI 参数](https://code.claude.com/docs/en/cli-reference)和 [Headless](https://code.claude.com/docs/en/headless) 对应 [启动参数与事件解析](../service/aiServeWeaveAgent/claudecode/messages_process.go)。检查 `--print`、`--verbose`、`stream-json`、部分消息和会话持久化。订阅登录依赖 CLI 自己的凭据，`--bare` 会跳过该登录方式。
- [权限模式](https://code.claude.com/docs/en/permissions)和 [MCP](https://code.claude.com/docs/en/mcp) 对应 [初始化探测](../service/aiServeWeaveAgent/claudecode/models.go)及 [MCP 状态与重试](../service/aiServeWeaveAgent/claudecode/headless.go)。区分工具可见性和免确认权限。检查新版本的 `system/init`、`system/api_retry` 和最终 `result`。
- [Agent SDK 消息类型](https://code.claude.com/docs/en/agent-sdk/typescript) 列出 `permissionMode`、`parent_tool_use_id` 等字段。子代理消息不进入主回合。
- `--permission-prompts none` 的可用性由本机初始化探测决定。原生 Messages、计数和 `get_usage` 等扩展需另跑对应契约测试。详见[本地验证命令](../service/aiServeWeaveAgent/claudecode/README.md#程序化调用与重试)。

## Codex CLI

- [App Server 协议](https://developers.openai.com/codex/app-server/) 对应 [进程与握手](../service/aiServeWeaveAgent/codexcli/server.go)、[模型发现](../service/aiServeWeaveAgent/codexcli/runtime.go)、[回合事件](../service/aiServeWeaveAgent/codexcli/runtime_protocol.go)和 [额度查询](../service/aiServeWeaveAgent/codexcli/usage.go)。Agent 使用 `codex app-server` 的 stdio JSON-RPC。[非交互执行](https://developers.openai.com/codex/noninteractive/) 描述的是独立的 `codex exec` 接口。
- [CLI 命令](https://developers.openai.com/codex/cli/reference/)和 [配置参考](https://developers.openai.com/codex/config-reference/) 对应 [启动选项、沙箱和审批策略](../service/aiServeWeaveAgent/codexcli/probe.go)。修改动态工具或历史注入前核对本机实验协议。用以下命令导出当前版本的定义并查看输出目录。

  ```bash
  schema_dir="$(mktemp -d)"
  codex app-server generate-json-schema --experimental --out "$schema_dir"
  echo "$schema_dir"
  ```

- 检查 `initialize` / `initialized` 顺序、线程与回合 ID、`item/agentMessage/delta` 和 `item/completed` 的关系。区分条目完成、`willRetry` 通知及整个回合的 `turn/completed`。另有独立的[生图处理](../service/aiServeWeaveAgent/codexcli/image.go)。

## Antigravity CLI

- [Headless 流式输入输出](https://antigravity.google/docs/cli/headless/)和 [CLI 参数与设置](https://antigravity.google/docs/cli/reference/) 对应 [agy 启动与事件解析](../service/aiServeWeaveAgent/cliagent/antigravity.go)。每次请求只向 stdin 写入一条 `user` 事件并关闭管道。检查 `init.permission_mode`、`step_update.subagent_info`、各事件的 `conversation_id`、终态 `result` 和退出码。Schema 结果取自终态 `structured_output`，见 [结构化输出](../service/aiServeWeaveAgent/cliagent/antigravity_output.go)。
- [权限规则](https://antigravity.google/docs/permissions/)和 [会话管理](https://antigravity.google/docs/cli/conversations/) 用于核对工具拒绝、子代理及会话清理。不要对共享账号使用 `--continue`。升级后单独检查 `agy models`、[额度输出](../service/aiServeWeaveAgent/cliagent/antigravity_usage.go)和本地残留文件，这些细节可能随版本变化。

## 本机 PTY

使用 [Agent 的独立终端入口](../service/aiServeWeaveAgent/README.md#本机交互终端)查看交互界面。终端分配与尺寸见 [xpty](https://pkg.go.dev/github.com/charmbracelet/x/xpty)，屏幕、光标和查询应答见 [Charm VT](https://github.com/charmbracelet/cvt)。[会话实现](../service/aiServeWeaveAgent/internal/cliterminal/session.go) 独立于上面的推理协议，不从屏幕猜测模型回复、用量或工具调用。

## 回归入口

在仓库根目录运行以下命令。默认测试不需要真实账号，安装了 CLI 也不会自动开启付费验收。

```bash
go test ./service/aiServeWeaveAgent/{claudecode,codexcli,cliagent}
go test -race ./service/aiServeWeaveAgent/{claudecode,codexcli,cliagent}
go test ./service/aiServeWeaveGateway/e2e -run 'Test(Codex|Claude|Antigravity)'
```

升级时记录 CLI 版本、文档链接、测试覆盖范围和仍需真实环境确认的行为。样例只保留脱敏事件，避免提交登录目录、凭据或真实用户输入。
