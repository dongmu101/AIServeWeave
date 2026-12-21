# 编程智能体 CLI 运行时

[Claude Code Agent](CLAUDE_AGENT.md) 使用本机临时容器和独立的上游 API Key，允许在容器内执行工具，支持图片、文档和文本增量。原生 Messages 和调用方工具使用独立的直连路径。以下登录、工具限制和命令行说明适用于其余 CLI。

[Antigravity CLI 官方文档与适配代码](../../../docs/cli-reference.md#antigravity-cli)

Agent 本地 `kind: grok` / `opencode` / `cursor` / `codebuddy` / `qoder` / `pi` / `antigravity`。标准库实现，没有新增第三方依赖。

这些后端复用本机对应 CLI 自己的登录，认证由 CLI 管理；Agent 不读取、导出或转发 token。它们发布 `chat` / `chat_stream` 能力，通过 Gateway 现有的 `/v1/chat/completions`（以及转换到 Chat 的 `/v1/responses`）对外服务。Antigravity 额外支持结构化输出和由调用方执行的函数调用。

命令行参数、输出事件和模型发现方式参考 [dbx](https://github.com/t8y2/dbx) 的各个 CLI 适配器，但去掉了 dbx 的 MCP 工具面：下列适配器不给模型任何本机执行工具。Antigravity 不在 dbx 中，它的参数和事件格式以 [官方 CLI 参考](https://antigravity.google/docs/cli/reference/) 和 agy 1.5.25 实测为准。

## 结构

所有 CLI 共用的部分只实现一次，在 `runtime.go`、`process.go` 和 `prompt.go`：

- 进程生命周期；
- 期限，由注入的 `runtime.Clock` 控制；
- 背压与各项上限；
- 提示词渲染；
- 错误类别。

每种 CLI 在自己的文件里登记一份 `cliSpec`，内容包括：

- 候选可执行文件名，以及 `$HOME` 下的安装目录；
- 额外透传的环境变量；
- 隔离目录的准备；
- 未登录措辞；
- 模型发现；
- 回合命令行；
- 输出方言的解析器；
- 可选的回合后清理（`AfterTurn`，目前只有 Antigravity 使用）。

CodeBuddy 与 Qoder 共用 Claude Code 风格的 `stream-json` 解析器，见 `claudestyle.go`。

## 启用

1. 以运行 Agent 的同一系统账户登录对应 CLI（例如 `grok login`、`opencode auth login`、`cursor-agent login`；Antigravity 不带参数运行 `agy`，在交互界面中登录）。
2. 确认可执行文件在 Agent 的 PATH 中，或位于下表的 `$HOME` 安装目录。候选名按表中顺序逐个查找，每个名字先查 PATH、再查安装目录。
3. 在本地配置中添加运行时，然后重启 Agent：

```yaml
runtimes:
  - id: opencode-local
    kind: opencode
```

`base_url`、API Key、Headers 与 TLS 都必须留空。


Gateway 下发的配置不能创建未在本地声明的 ID，也不能把已声明的 ID 换成别的种类。

配置页面的「本机 CLI」分组里可以直接选择这些 CLI，保存后运行时立即重新加载，见 [Agent README「运行时热重载」](../README.md#运行时热重载)。

| kind | 可执行文件 | `$HOME` 安装目录 | 额外透传的环境变量 |
| --- | --- | --- | --- |
| `grok` | `grok` | `.grok/bin` | `XAI_API_KEY` |
| `opencode` | `opencode` | `.opencode/bin` | `XDG_*_HOME`、所有 `*_API_KEY` |
| `cursor` | `cursor-agent`，其次 `agent`（通用名字，放在后面） | `.local/bin` | `CURSOR_API_KEY` |
| `codebuddy` | `codebuddy`，其次 `cbc` | — | `CODEBUDDY_*` |
| `qoder` | `qodercli` | — | `QODER_*` |
| `pi` | `pi` | — | `PI_CODING_AGENT_DIR`、所有 `*_API_KEY` |
| `antigravity` | `agy` | `.local/bin` | `GEMINI_API_KEY` |

## 隔离

### 每次运行都在新的临时目录里

每次发现或推理都在新建的临时目录中运行，进程以它为工作目录，结束后目录被删除。

### 环境变量

环境变量按允许列表传递，其余一律不传。允许列表包括：

- `HOME`、语言、代理与证书相关变量；
- 上表中各 CLI 额外透传的变量。

`CLAUDECODE` 这类变量自然不会传入。

OpenCode 与 Pi 透传所有 `*_API_KEY`。托管运行时的密钥写在 `agent.yaml` 的 `api_key`，无需导出为进程环境变量。

### 用户级配置仍会加载

临时目录只隔离项目级配置。除 Grok 之外，CLI 仍以运维账户的 `HOME` 运行，所以该账户的用户级设置、hooks、记忆文件等仍可能被加载：

- CodeBuddy、Qoder 显式使用 `--setting-sources user`；
- Cursor、OpenCode、Pi、Antigravity 读取各自的用户配置目录（Antigravity 的用户级权限设置被 `--settings` 覆盖，见下文）。

建议用一个专用系统账户运行 Agent，该账户下只做 CLI 登录，不放个人配置。

### 各 CLI 的隔离方式

**Grok**

- `HOME` 与 `GROK_HOME` 指向临时目录。目录里只有一份 `config.toml`，不声明 MCP，所以用户自己的配置和项目规则都不会加载。
- 登录文件按以下顺序解析，以 `GROK_AUTH_PATH` 传给子进程，只复用、不复制：
  1. `GROK_AUTH_PATH`
  2. `$GROK_HOME/auth.json`
  3. `$HOME/.grok/auth.json`
- 推理时禁用全部内建工具、网页搜索、子代理和计划模式。

**OpenCode**

- 设置以下环境变量：
  - `OPENCODE_DB=:memory:`
  - `OPENCODE_DISABLE_PROJECT_CONFIG=1`
  - `OPENCODE_CONFIG_CONTENT={"permission":{"*":"deny"}}`
- 以 `--pure` 运行。

**Cursor**

- 临时工作区写入 `.cursor/cli.json`，拒绝 `Shell` / `Read` / `Write` / `WebFetch`。
- 不传 dbx 使用的 `--approve-mcps`。

**CodeBuddy**

参数为 `--permission-mode dontAsk --setting-sources user --strict-mcp-config --tools "" --no-session-persistence`。

**Qoder**

参数为 `--permission-mode dont_ask --setting-sources user --strict-mcp-config --tools "" --no-session-persistence`。

**Pi**

参数为 `--mode rpc --no-session --no-extensions --no-skills --no-prompt-templates --no-context-files --no-builtin-tools --no-approve`。

**Antigravity**

- 参数为 `--input-format stream-json --output-format stream-json --disable-slash-commands --settings <JSON> --model <id>`。
- 每个 agy 进程（包括模型发现与清理）都设置 `AGY_CLI_DISABLE_AUTO_UPDATE=1`，避免 agy 在并发回合期间就地替换自己的二进制。变量名取自 agy 1.5.25 的程序，官方文档没有列出；生产主机应固定 CLI 版本，手动执行 `agy update`。
- `--settings` 只对本次运行生效，不会写回 `settings.json`。它将 `agentMode` 设为空字符串以选择默认执行模式，把 `toolPermission` 设为 `strict`，`allowNonWorkspaceAccess` 设为 `false`，并在 `permissions.deny` 中拒绝官方文档列出的全部动作命名空间：`command(*)`、`unsandboxed(*)`、`read_file(*)`、`write_file(*)`、`read_url(*)`、`execute_url(*)`、`mcp(*)`。
- 如果 `init.permission_mode` 出现，必须为 `strict`。每进程只处理一个回合。拒绝重复初始化、会话 UUID 不一致及成功结果后的额外事件。只有 `init` 声明的 UUID 可以作为清理目标。未登录时 stderr 中的 `authentication required` 归为认证失败。
- agy 没有关闭工具的参数。上述设置下它仍会把内建工具（浏览器、子代理、生图等）提供给模型，只是调用会被权限拒绝。所以真正的保障是下一节的「出现工具事件即中止」。实测中，被拒的 `read_file` 先以 `step_type: tool`、`state: ACTIVE` 出现，本包看到这个事件就中止回合。
- 用户级的插件、技能和 `~/.gemini/GEMINI.md` 仍可能被加载，建议使用专用系统账户。
- agy 把每个回合都保存到 `~/.gemini/antigravity-cli/` 下，没有关闭持久化的参数。进程退出后（无论回合成功与否；成功时在终止事件发出之后），Agent 按 `init` 事件中的 `conversation_id` 依次执行 `agy conversations clean --yes <id>`，并删除 `brain/<id>/`；前者不会删除 `brain/<id>/` 下的转录。会话 ID 只接受 UUID 格式。清理是尽力而为的，限时 10 秒，失败时文件留在原处。未见于本包实测的其他落盘位置（例如 `conversation_summaries.db`）不在清理范围内。
- 隔离 `HOME` 的办法对 agy 不可行：在临时 `HOME` 下 agy 报告未登录，而本包不复制凭据。

### 出现工具事件即中止

解析器一旦看到任何工具事件，立即终止整个进程组，回合按协议错误失败。工具事件包括：

- `tool_call` / `tool_use` / `tool_result`；
- 流式 `tool_use` 块；
- Pi 的 `tool_execution_*` 与 `toolcall_*`；
- Antigravity 中 `step_type` 为 `tool` 或 `subagent` 的步骤，以及带 `tool_name`、`tool_info` 或 `subagent_info` 的 `step_update`。

### 提示词的传递

| CLI | 提示词传递方式 |
| --- | --- |
| Grok | 写入临时目录中的 `prompt.txt`（`0600`），以 `--prompt-file` 传入，随目录一起删除 |
| Pi | 作为一条 RPC `prompt` 命令发送 |
| Antigravity | 作为一条 stream-json 消息 `{"event":"user","message":{"role":"user","content":[{"type":"text","text":…}]}}` 写入 stdin 后关闭管道（`--print` 只接受 argv 中的提示词） |
| 其余 CLI | 写入 stdin 后关闭管道 |

提示词从不出现在 argv 或进程列表里，只有 Grok 会把它写到磁盘。stdin 在独立协程中写入，大提示词不会与未读的 stdout 互相等待。

## 模型发现

各 CLI 读取模型目录的方式如下，都不提交提示词、不执行推理：

| CLI | 模型来源 |
| --- | --- |
| Grok | ACP `initialize` 的 `modelState.availableModels`；失败时退回 `grok models` |
| OpenCode | `opencode models --verbose --pure` 中不缩进的 `provider/model` 行 |
| Cursor | `--list-models` 中 `<id> - <label>` 形式的行（去掉 ` (current)`） |
| CodeBuddy | stream-json `control_request` `initialize` 的 `control_response.models`；`account: null` 不视为未登录 |
| Qoder | `--list-models`，JSON（`models` / `data` / `items`）或表格的第一列 |
| Pi | RPC `get_available_models`，发布为 `provider/id` |
| Antigravity | `agy models` 中 `<id>\t<名称>` 形式的行；不含制表符的提示行跳过。未登录时 agy 打印 `Please sign in…` 且仍以零状态退出，按未登录处理。另为带档位后缀的一组 ID 发布基础名，见下文「思考档位」 |

发布规则：

- 只发布 CLI 实际返回的 ID（Antigravity 额外发布的基础名除外），按 CLI 顺序去重。
- 不发布 `default`；CodeBuddy 的 `default-model` 也不发布。
- 不使用静态候选列表兜底。
- 以 `-` 开头、或含空白与控制字符的 ID 不发布，避免被 CLI 当作参数。
- Cursor 的 `auto` 与 Qoder 的档位名（`auto`、`performance` 等）是 CLI 可接受的 `--model` 值，照常发布。

以下情况都会让运行时标记为未就绪，并按既有策略重试：

- 目录为空；
- 输出格式异常；
- CLI 报告未登录。

每次查询受 `probe_timeout`（CLI 默认 60 秒，可在运行时声明中调整）限制，列表输出最多 1 MiB。过滤前最多保留 4096 个原始条目；过滤去重后最多发布 256 个模型，更长的目录被截断而不是拒绝。

请求只能选择最近一次成功发现的模型 ID，并原样传给 `--model`。Pi 例外：在第一个 `/` 处拆成 `--provider` 与 `--model`。

## 回合结束的判定

| CLI | 成功条件 |
| --- | --- |
| Grok | 进程以零状态退出 |
| OpenCode | 进程以零状态退出，且输出了非空文本（没有结束事件） |
| Cursor、CodeBuddy、Qoder | 出现 `subtype: success`、`is_error` 不为真的 `result` 事件；之后立即结束进程，不等它自行退出 |
| Antigravity | 出现 `status: SUCCESS` 的 `result` 事件，且进程以零状态退出。与 Cursor 等不同，不在 `result` 后立即结束进程，而是等它自行退出，保证会话写完后再删除 |
| Pi | 出现 `agent_settled`（`agent_end` 不算）。任何一次尝试失败（`error` 事件或 `stopReason: error`）都立即中止回合，不等待 Pi 的自动重试，因为重试会重复已经转发的文本 |

各 CLI 的用量来源：

- Grok：`end` 事件；
- OpenCode：`step_finish`，按步骤累加；
- Cursor / CodeBuddy / Qoder：`result.usage`；
- Pi：assistant 的 `message_end`，按消息累加；
- Antigravity：`result.usage`。`input_tokens` 不含 `cache_read_tokens`，两者相加计为输入，缓存读取另记明细。实测 `output_tokens` 已包含 `thinking_tokens`，不重复相加。

输入用量包含缓存读取与缓存写入的 token，输出用量包含推理 token（CLI 给出时）。只统计未缓存部分会少算用量，租户配额就能被绕过。

文本按以下规则提取：

- Cursor 只把带 `timestamp_ms` 的 assistant 事件当作增量，整条消息不重复输出。
- Qoder 先流式发送的 `text_delta` 与之后的完整 assistant 文本按前缀去重。
- Cursor / CodeBuddy / Qoder 若在 `result` 之前没有任何文本，就使用 `result` 中的文本。

## 思考内容

各 CLI 输出的思考文本映射为 `ChatStream` 中独立的 `ReasoningContent` 增量，非流式 `Chat` 聚合进 `ChatMessage.ReasoningContent`，从不混进回复文本 `Content`：

| CLI | 思考事件 |
| --- | --- |
| Grok | `{"type":"thought","data":"…"}`，形状与 `text` 相同；`data` 不是字符串时跳过，不让回合失败 |
| OpenCode | `{"type":"reasoning","part":{"text":"…"}}`，每条是一段已完成的思考 |
| Cursor | `{"type":"thinking","subtype":"delta","text":"…"}`；`subtype: completed` 不含文本 |
| CodeBuddy、Qoder | `stream_event` 的 `thinking_delta`，以及完整 assistant 消息里的 `thinking` 块（与已流出的增量按前缀去重，规则同文本）；`redacted_thinking` 没有可读文本，跳过 |
| Pi | assistant `message_update` 的 `thinking_delta`；`thinking_start` / `thinking_end` 不含文本 |
| Antigravity | 无。stream-json 只给出 `thinking_tokens` 计数，不输出思考文本 |

思考不算回复：OpenCode 只有思考没有文本时仍按失败处理；Cursor / CodeBuddy / Qoder 只有思考时仍会取 `result` 中的文本作为回复。事件形状参照 dbx 与各 CLI 的公开协议，与其余参数一样尚未用真实 CLI 实机验收。

请求中的 `reasoning`（`ChatRequest.Reasoning`）是提示：

- Pi 映射为 `--thinking`：关闭思考为 `off`，否则为请求的档位（`minimal`–`xhigh`；`max`、`ultra` 记为 `xhigh`），要求思考却没给档位时为 `medium`。Pi 自己按所选模型收敛档位。
- 其余 CLI 没有可用的思考开关（Cursor 由模型名决定是否思考，OpenCode 的 variant 是各供应商自己的名字，Antigravity 见下一条），提示被丢弃，请求照常执行，不会因此被拒绝。
- Antigravity 的模型 ID 已带档位后缀（例如 `gemini-4-hydrogen-low` / `-high`）。对形如 `<基础名>-<档位>` 的一组 ID（档位为 `minimal`–`ultra` 之一），Agent 在该组前面额外发布基础名（如 `gemini-4-hydrogen`）；基础名本身已在 `agy models` 中时不做处理，目录超过上限时不添加。请求基础名时按提示选择变体传给 `--model`：请求的档位，没有该档时取最接近的（距离相同取较高档）；显式关闭思考时取最低档；没有提示或提示不含档位时取 `medium` 或最接近它的档位。思考预算先按 `EffortLevel` 换算为档位。响应中的模型名仍是请求的基础名。原因是 Antigravity 应用接入 Gateway 时会自己去掉档位后缀、只请求基础名。直接请求带后缀的 ID 时行为不变。

非零退出即使已经输出了部分文本，也按失败处理。进程以零状态退出、却没有给出成功条件时，如果输出中出现了未登录措辞，按 `unauthorized` 处理，否则按协议错误处理。

## 支持范围

支持：

- `system` / `developer` / `user` / `assistant` 文本消息（包括纯文本 `content` 片段）；
- JSON 与 SSE；
- `tool_choice` 为空、`auto` 或 `none`；
- `response_format: text`。

最后一条消息必须是非空的 `user`，Antigravity 也接受与历史调用匹配的 `tool` 消息。

多轮历史以带角色标记的 JSON 文本，作为一次全新 headless 回合的上下文。Agent 不伪造 CLI 会话，也不保存跨请求状态。

### Antigravity 结构化输出与工具调用

- `response_format: json_object` 和 `json_schema` 使用 `agy --json-schema`。Schema 写入每回合隔离目录中权限为 `0600` 的文件。SSE 在 CLI 成功结束后一次性返回终态 `structured_output`，避免把中间文本当成 JSON。独立输出 Schema 可使用文档内引用。
- 最多接收 64 个函数，每回合最多返回一个工具调用。支持 `auto`、`none`、`required` 和指定函数。Agent 用 JSON Schema 约束函数名和参数形状，检查终态打包结果后返回 `tool_calls`。调用方执行函数，并带完整历史和匹配的 `tool_call_id` 提交结果。下一回合仍使用新的 CLI 进程。
- 省略工具选择或使用 `auto` 时，[客户端工具兼容层](../../../common/clienttools/README.md)按当前声明提供终端、标准输入或工具目录快捷入口。回调还原为客户端原名和参数格式。若加入快捷入口后超过 64 个函数或 1 MiB 的输出 Schema 限制，Agent 只使用原始声明。原始请求仍须满足上述限制。客户端搜索函数和搜索后加载的工具都计入实际工具数。
- 函数参数 Schema 嵌套在输出 Schema 中，暂不接受 `$ref` 和 `$dynamicRef`。当前回合可调用工具时，不支持同时指定独立的结构化输出。签名思考块以及图片、音频、文件输入仍会明确拒绝。
- 隔离 CLI 自身的工具与以往一样。任何内建或 MCP 工具步骤都会中止回合。此方式使用调用方的工具权限，并通过 Gateway 的 Chat 兼容路径工作。

功能需要安装支持 `--json-schema` 的 agy。参数和结果格式见 [Antigravity CLI 官方 headless 文档](https://antigravity.google/docs/cli/headless/)。

同一个公开模型可以同时指向 Claude Code 和 Antigravity。两端的上游限流均结束本次请求。新请求跳过冷却候选。`toolu_agy_` 结果须关联上一条助手调用并携带完整历史，只能由有权访问的 Antigravity 节点续答。缺失、重复、混用其他类型的结果或无法转换的原生字段返回 400。提示和 Schema 各限 1 MiB，按编码后大小判断。见 [Gateway 调度](../../aiServeWeaveGateway/README.md#codexantigravity-与-gemini-cli-派发)。

`max_tokens` 等正数输出上限作为兼容参数接收，但 CLI 不执行该上限。Gateway 在成功响应中通过 `X-Gateway-Ignored-Parameters` 和 `Warning: 299` 首部明确提示，规则与 [Codex 的输出上限兼容](../codexcli/README.md#harness-与输出上限兼容) 相同。

以下请求会被明确拒绝。Antigravity 的扩展范围见上节。

- 工具定义与工具历史；
- 图片、音频、文件输入；
- `temperature`、`top_p`、`seed`、`stop`；
- JSON Schema 输出；
- 强制工具选择；
- 未知扩展字段；
- 嵌入、重排、转录。

## 生命周期与限额

每个请求一个独立进程。Go 适配器的 `runtime.Config.MaxConcurrent` 在本包中默认 10，Antigravity 默认 8，可设为 1～7 调低。同一 Agent 进程内，使用同一主目录的 Antigravity 运行时共享 8 个名额，推理、模型发现、健康检查和额度查询均计入，详见[单账号并发](../README.md#单账号并发)。

请求总期限与流空闲期限都由注入的 `runtime.Clock` 控制。以下任一情况都会终止整个进程组，并等待回收：

- 客户端断开；
- 流被关闭；
- 超时；
- Agent 关闭。

单行事件与提示词各最多 1 MiB；每个回合的回复与思考文本合计最多 1 MiB，进程的全部 stdout 最多 64 MiB。

文本与思考增量逐条同步转发，不预读。消费者读得慢时，转发会阻塞在背压上，但仍响应客户端断开、超时与 Agent 关闭。

逐条转发只对流式输出增量的方言成立。CodeBuddy、Qoder 与 OpenCode 可能只在消息结束时输出整段文本，这期间流上没有任何事件；回复较长时，可能需要调大 `stream_idle_timeout`。

错误只含固定类别，不包含 CLI 输出、提示词或路径：

| 情况 | 错误类别 |
| --- | --- |
| 未登录（stderr、非 JSON 输出或错误事件中出现该 CLI 的未登录措辞） | `unauthorized` |
| 找不到可执行文件 | `connection_error` |
| 回合失败 | `upstream_error` |
| 输出异常或工具事件 | `protocol_error` |

## 平台

只支持 darwin 与 linux：需要进程组来终止 CLI 派生的子进程。在其他系统上，每次启动 CLI 进程都会直接失败，运行时不会就绪。

## 验证

命令行参数与事件格式以 dbx 的适配器为准，以下登录适配器的验收情况见各自说明。Antigravity 的文本参数、stdin 消息、事件格式与清理命令已在 agy 1.5.25 上手动实测。模拟 CLI 测试覆盖 Schema 输出和工具续接，两副本 mTLS 测试覆盖 JSON 与 SSE 的跨副本工具往返。真实账户经 Agent 和 Gateway 的验收仍待完成。

其中 CodeBuddy 与 Qoder 的 `--tools ""` 和 CodeBuddy 的 `--strict-mcp-config` 是本包在 dbx 参数之外加的收紧项，尚未验证这些 CLI 版本都接受。如果升级后回合一律失败，先用 `--help` 核对这两个参数。

启用后按以下顺序确认：

1. 以 Agent 的同一账户运行该 CLI 的模型列表命令（见「模型发现」），确认已登录且能列出模型。
2. 启动 Agent，Gateway `/v1/models` 应出现上一步的真实模型 ID。
3. 用 `/v1/chat/completions` 分别发送一条非流式和一条 `stream: true` 的纯文本消息。
