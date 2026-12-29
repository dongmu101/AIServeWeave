# Agent 依赖的 CLI 官方文档

核对日期为 2026-12-12。修改适配器时，先看对应协议和本仓库的调用位置。下列版本是本次核对的本机版本，部署时以 Agent 服务账户的 PATH 为准。

| 运行时 | 主协议 | 本机版本 | 本仓库的接入说明 |
| --- | --- | --- | --- |
| `claude` | [Claude Code 程序化调用](https://code.claude.com/docs/en/headless) · [Markdown 版](https://code.claude.com/docs/en/headless.md) | 2.1.346 | [claudecode](../service/aiServeWeaveAgent/claudecode/README.md) |
| `codex` | [Codex App Server](https://developers.openai.com/codex/app-server/) | 0.177.3 | [codexcli](../service/aiServeWeaveAgent/codexcli/README.md) |
| `antigravity` | [Antigravity Headless](https://antigravity.google/docs/cli/headless/) | 1.5.25 | [cliagent](../service/aiServeWeaveAgent/cliagent/README.md) |

## Claude Code

- [CLI 参数](https://code.claude.com/docs/en/cli-reference)和 [Headless](https://code.claude.com/docs/en/headless) 对应 [启动参数](../service/aiServeWeaveAgent/claudecode/messages_process.go)与[事件解析](../service/aiServeWeaveAgent/claudecode/messages_events.go)。检查 `--print`、`--verbose`、`stream-json`、部分消息和会话持久化。订阅登录依赖 CLI 自己的凭据，`--bare` 会跳过该登录方式。
- [权限模式](https://code.claude.com/docs/en/permissions)和 [MCP](https://code.claude.com/docs/en/mcp) 对应 [初始化探测](../service/aiServeWeaveAgent/claudecode/models.go)及 [MCP 状态与重试](../service/aiServeWeaveAgent/claudecode/headless.go)。区分工具可见性和免确认权限。检查新版本的 `system/init`、`system/api_retry` 和最终 `result`。
- [Agent SDK 消息类型](https://code.claude.com/docs/en/agent-sdk/typescript) 列出 `permissionMode`、`parent_tool_use_id` 等字段。子代理消息不进入主回合。
- `--permission-prompts none` 的可用性由本机初始化探测决定。原生 Messages、计数和 `get_usage` 等扩展需另跑对应契约测试。详见[本地验证命令](../service/aiServeWeaveAgent/claudecode/README.md#程序化调用与重试)。

### Agent 订阅模式执行参数

2026-12-16 按本仓库 `kind: claude` 实现核对。表中的固定项是 Agent 为流式协议、工具隔离和订阅登录选择的参数。Claude CLI 的其他用法可能不同。[客户端连接 Gateway 的示例](../service/aiServeWeaveAgent/claudecode/README.md#启用)使用 Gateway Key，不能照搬到 Agent 后端。

| 阶段 | 当前 Agent 的执行约定 |
| --- | --- |
| [登录检查](../service/aiServeWeaveAgent/claudecode/process_helpers.go) | `claude auth status --json` 必须返回 `loggedIn=true` 和 `authMethod=claude.ai`。后端不加 `--bare`。macOS 上从 Agent 的系统账户生成 `USER`，用于识别本机订阅。配置了 `account_dir` 时以该目录设置 `CLAUDE_CONFIG_DIR`。 |
| [模型发现](../service/aiServeWeaveAgent/claudecode/models.go)与[额度查询](../service/aiServeWeaveAgent/claudecode/usage.go) | 使用 `--input-format stream-json` 发送控制请求。发现模型使用 `initialize`，读取额度另发 `get_usage`。模型发现时探测 `--permission-prompts none`，仅在 CLI 明确不支持该参数时去掉并重试一次。推理进程按协商结果使用它。 |
| [原生 Messages 推理](../service/aiServeWeaveAgent/claudecode/messages_process.go) | 固定使用 `--print --model <真实模型 ID> --output-format stream-json --verbose --include-partial-messages`。通过 `--settings` 指向本轮临时文件，用其中的 `CLAUDE_CODE_EXTRA_BODY` 传结构化请求。原生回合的 stdin 是固定文本，无需 `--input-format stream-json`。 |
| 原生工具与会话隔离 | `--restricted --permission-mode dontAsk --tools "" --allowedTools "" --disallowedTools "*"`，搭配 `--strict-mcp-config --mcp-config <空 MCP 配置文件>`、`--setting-sources ""`、`--system-prompt-file <空文件>`、`--no-session-persistence --disable-slash-commands --no-chrome`。调用方的工具定义随请求体传递。兼容桥接使用独立的 MCP 设置。 |

**请求字段与兼容开关**

- `context_management` 是可选请求字段。原生请求省略时，Agent 不补空 `edits`，仅为本轮子进程设置 [`CLAUDE_CODE_DISABLE_THINKING=1`](https://code.claude.com/docs/en/env-vars)，避免 CLI 自动添加 `thinking` 和 `clear_thinking` 编辑。该路径不再统一关闭实验性 beta。调用方显式指定的 `thinking` 仍通过 `CLAUDE_CODE_EXTRA_BODY` 传递，两项均省略时由上游决定默认推理行为。客户端无需设置 `CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS=1`。
- 默认客户端可能同时发出 `context_management` 和 [上下文编辑 beta](https://platform.claude.com/docs/en/build-with-claude/context-editing)。若 Agent 显式构造 beta 列表，会[补齐清理策略所需的版本](../service/aiServeWeaveAgent/claudecode/messages_input.go)，避免覆盖 CLI 默认列表时遗失该项。已有版本不替换。未构造列表时由 CLI 自行选择。
- 若上游返回 `context_management: Extra inputs are not permitted`，Gateway 传递规范化错误。实测 2.1.346 和 2.1.347 客户端会移除该字段和相应 beta 后重试，Agent 遵循新请求。其他客户端需自行决定是否降级，服务端不会静默删除调用方的清理策略。
- `safeguards` 由调用方提供。非空时 Agent 显式传递 `dangerous-tool-use-2026-09-03`。策略里的 `classifier_context.rule_roots.session` 表示规则根目录，可能含客户端目录名。`artifacts.session` 对象是 Artifact 工具的功能开关，同样保留。Gateway 和 Agent 都执行[同一过滤规则](../common/runtime/claude_privacy.go)。客户端 auto 模式的开关另见[版本差异](../service/aiServeWeaveAgent/claudecode/README.md#claude-code-auto-服务端安全检查)。

**原生回合的错误与大小限制**

- [Agent](../service/aiServeWeaveAgent/claudecode/messages_errors.go) 从 CLI 标记的合成 API 错误、失败 `result` 的 `api_error_status`、拒绝型 `rate_limit_event` 和 `stream_event` 中的 `error` 对象提取分类。普通回答和工具结果中的错误字样不触发限流。未知 CLI 失败保留通用错误，日志不保存 CLI 原文。
- CLI 每轮独立启动。客户端提交完整历史，包含工具 ID、结果、思考签名和适用的策略。`--settings` 文件按转换附件、编码并转义 `CLAUDE_CODE_EXTRA_BODY` 后的长度检查，最多 2 MiB。超出时本地拒绝，不截掉工具结果或改发空提示词。隧道的 32 MiB 是单个文档或事件限制，Gateway 的 64 MiB 是响应事件累计限制。
- [Gateway](../service/aiServeWeaveGateway/README.md#claude-code-订阅请求排查) 通过 `request_id` 关联调度和 CLI 事件。可选的 `native_session` 仅在同一副本的短时日志中关联多轮，不会写入 CLI 设置。

**验证范围**　Claude Code 2.1.346、2.1.347 使用模拟上游验证了省略及显式策略、四种显式思考模式、MCP 工具禁用配置和安全检查。复验时可用 `AISW_CLAUDE_PATH` 指向目标 CLI，确认输出中的版本。本次用 2.1.346 补验四图、倒序并行工具结果、压缩后的 ID 复用和模拟 403、413、429、529。每个状态码用例的回环上游各收到一次推理请求。此测试不验证真实订阅上游是否接受请求。

```sh
AISW_CLAUDE_CONTRACT_TEST=1 go test ./service/aiServeWeaveAgent/claudecode \
  -run '^TestNativeCLI.*Contract$' -count=1 -timeout=260s -v
```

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

## Gemini CLI 生图

[geminicli](../service/aiServeWeaveAgent/geminicli/README.md) 只连接 Nano Banana 扩展。stdio MCP 调用顺序为 `initialize`、`notifications/initialized`、`tools/list`、一次 `tools/call`。工具固定为 `generate_image`，只读取隔离目录内校验通过的一张图片。独立 `gemini` 聊天 API 沿用原实现。

## 三种 CLI 的派发和排查

- [Gateway](../service/aiServeWeaveGateway/README.md#codexantigravity-与-gemini-cli-派发) 在确认未投递、本机满载或 Agent 启动前已有冷却时可换候选。上游限流、过载及在途断线均结束当前请求。
- [Agent](../service/aiServeWeaveAgent/README.md#额度耗尽与限流) 启动前检查等待时间。Codex 区分通用账户与生图额度，Antigravity 按实际模型及适用的额度组判断，Gemini 生图仅在当前运行时退避。
- 对照同一 `request_id` 下的 `dispatch_attempt` 与回合日志。`cli_retry_notices` 只统计 Codex 的 `willRetry` 通知。未上报的缓存计数留空。模拟进程和回环隧道验证上述行为，真实配额与限流恢复需另行验收。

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
