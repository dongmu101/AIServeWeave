# Claude Code CLI 运行时

如需 DeepSeek 上游和本机工具，请使用独立的 [Claude Code Agent](../cliagent/CLAUDE_AGENT.md)。本页的订阅适配器不加载该配置。

[Claude Code 官方文档与适配代码](../../../docs/cli-reference.md#claude-code)

同一 Agent 对同一登录目录最多同时运行 8 个 CLI，多个运行时共用这些名额。确认账号受限后会持久停用，停止推理与后台探测。停用范围、告警与手工恢复见 [Agent 账号保护与恢复](../README.md#claude-账号保护与恢复)。

账户订阅用量与余量可在 Agent 本地配置页面查看；查询使用 CLI 实验性的 `get_usage` 控制请求，不执行推理，未提供额度时明确显示暂不可用，详见 [Agent 账户额度说明](../README.md#本地-cli-账户额度)。

Agent 本地 `kind: claude`，标准库实现，无新增第三方依赖。使用同一系统账户的 `claude.ai` 登录，CLI 自行管理认证；不读取、导出或转发 token。发布 `anthropic_messages` 能力，通过 Gateway 的原生 `/v1/messages` 以及兼容的 `/v1/chat/completions`、`/v1/responses` 服务。Chat 与 Responses 在 Gateway 边界转换，仍使用 Messages 隧道；不提供嵌入接口。

模型发现参考 [dbx 的 Claude CLI 适配器](https://github.com/t8y2/dbx/blob/03db4cad8c154a3126bc784f3b2428ba60357511/crates/dbx-ai-provider/src/ai_claude_code_cli.rs)：向隔离的 `claude --print --input-format stream-json --output-format stream-json` 进程发送 `initialize` 控制请求，从响应的 `models[].resolvedModel` 读取真实模型 ID，按真实 ID 去重并保留首次出现的顺序。CLI 的 `value` / `id` 简称及友好名称不作为公开模型名；没有 `resolvedModel` 的条目不发布。此步骤不提交用户提示词、不执行推理、不消耗模型额度。只发布 CLI 实际返回的目录，不使用静态候选列表兜底；CLI 不支持该查询、目录为空或响应畸形时标记未就绪并按既有策略重试。每次查询受 `probe_timeout`（CLI 默认 60 秒，可在运行时声明中调整）限制，输出最多 1 MiB、目录最多 256 项。

请求只能选择最近一次成功发现的真实模型 ID，传给 CLI 的 `--model` 与请求 ID 完全一致。`default`、`sonnet`、`opus`、`fable`、`haiku` 等简称不进入目录，也不能直接用于请求；同一真实模型经多个简称返回时只发布一次。工具续接保持原会话模型。不能据模型名称推断完整 API 兼容性；兼容桥接路径下，原版 Claude Code 客户端工具流程目前只验收过 `claude-sonnet-4-6`；Chat 兼容层已验证 `claude-sonnet-5-5` 的文本、流式、多轮历史和工具续接。

注册时立即验证登录并发现模型，此后两项默认共用 60 分钟定时器，同一登录目录的运行时、健康检查、目录发现与额度查询共享 60 分钟的 `auth status --json` 结果。自动发现遇到已安装但登录或初始化失败的 Claude CLI，至少等待 60 分钟再尝试注册。其他 CLI 的扫描周期不变。额度查询本身仍沿用[额度监视器的触发条件](../README.md#本地-cli-账户额度)。

登录缓存仅在 Agent 内存中保留检查时间、结果和额度身份摘要，不保存邮箱、组织或凭据原文。取消的检查不写入缓存。明确的 401 会使缓存失效，暂停期间不再探测，403 只暂停相关模型。账号停用保护优先。手动切换账号或重新登录后，缓存可能在下次到期前仍反映上一次登录状态，需要立即生效时可重启 Agent。

实际登录检查失败并写入缓存时，`Claude Code login check failed` 会记录 `runtime_id`、`reason` 和 `cache_expires_at`。命中缓存不会重复记录。到期时间表示此后可以重新检查，实际检查由探测或额度查询触发。

- `not_logged_in` 表示 CLI 在 Agent 运行环境中未识别到登录，`wrong_auth_method` 表示已登录但未使用 claude.ai 订阅。用运行 Agent 的系统用户和相同的登录目录执行 `claude auth status`。macOS 上需同时确认桌面会话的登录状态。
- `probe_setup_failed` 表示无法创建隔离临时目录，`auth_check_failed` 表示检查进程或响应异常。日志不记录原始 CLI 输出、邮箱、目录或凭据。

## 程序化调用与重试

Agent 使用 [Claude Code 程序化模式](https://code.claude.com/docs/en/headless)。首次启动和目录刷新都通过 `initialize` 实测流式协议、隔离选项和 `--permission-prompts none`，不发送用户回合。只有 CLI 明确报告不认识该可选参数才去掉它并重新初始化一次。成功后才对新推理进程使用协商结果。所有服务端回合使用 `dontAsk` 并隔离本机工具。订阅登录路径不加 `--bare`。

- 启动探测失败时不发布新目录。若升级后不再接受必需参数（`cli_required_option_unavailable`）或初始化响应不合规（`cli_invalid_initialize_response`），即便保留旧目录也会停止启动新推理进程，健康检查报错。修复 CLI 后等下一次成功发现即可恢复。其他初始化失败记作 `cli_initialize_failed`。可在 Debug 日志查看版本和 `permission_prompts_none`。
- 如果 `system/init` 明确报告 `bypassPermissions` 或 `acceptEdits`，Agent 以 `unexpected_permission_mode` 中止回合。`assistant`、`user` 或 `stream_event` 带非空 `parent_tool_use_id` 表示子代理消息，按 `unexpected_subagent` 中止，避免混入主会话。
- 兼容桥接有工具时检查 `system/init` 中的 `aisw_bridge`，接受已连接的 `connected` 和可延迟连接的 `pending`。旧版不报告服务列表时检查桥接工具注册。配置错误、服务缺失或连接异常分别记为 `mcp_bridge_invalid`、`mcp_bridge_missing`、`mcp_bridge_unavailable`。发现意外的本机 MCP 服务或工具时停止回合。插件错误只记数量，初始化模型与请求不一致只记标记，不记录名称、路径或错误原文。
- 兼容桥接新进程的**最终纯文本 stdin** 最多 10 MiB，按附件转换、拼接历史与指令之后的字节数计算。超过返回 HTTP 413。模型上下文还可能更早用尽，CLI 明确给出本地上下文超限时返回 HTTP 400。两者均返回 `capability_rejected: prompt_too_long`，不触发换节点重试。应缩短输入或压缩历史。此管道限制不套用于原生 Messages 文档、结构化图文输入或存活会话的 MCP 工具结果。原生回合还受 2 MiB 设置文件上限约束。
- 有 `system/api_retry` 时，回合结束日志给出 `cli_api_retries`、`cli_retry_delay_ms`、`cli_retry_reasons`。每条事件计一次，静默重试无法计入。等待时间取 CLI 声明的计划延迟，单轮累计以 24 小时为限，取消可能导致实际等待更短。重试通知不进入模型输出，也不触发额外调度或账号停用。保留原有最终额度拒绝、首事件前换节点和已提交后不重试规则。
- Agent 指标 `agent_claude_cli_api_retries_total{runtime_id,reason}` 的原因限定为 `rate_limit`、`overloaded`、`authentication`、`server_error` 和 `other`。计划等待秒数见 `agent_claude_cli_retry_delay_seconds_total{runtime_id}`。跨轮保留的进程按公开回合分别计数。机群汇总见 [Gateway 说明](../../aiServeWeaveGateway/README.md#claude-cli-重试指标)。

在仓库根目录执行以下测试。第二条需要已安装的 CLI，使用临时凭据和回环模拟上游。

```bash
go test ./service/aiServeWeaveAgent/claudecode ./service/aiServeWeaveGateway/e2e -run 'Test(Headless|ClaudeBridgePromptRejections|ClaudeRetryTimingThroughTunnel|BridgeStdinLimit|BridgePromptTooLong)'
AISW_CLAUDE_CONTRACT_TEST=1 go test ./service/aiServeWeaveAgent/claudecode -run 'Test(Headless.*Contract|NativeCLISafeguardsContract|NativeCLIHistorySizeContract|NativeCLICallerToolIsolationContract)' -count=1
```

## OpenAI Chat Completions 兼容

客户端可保留 OpenAI Chat Completions 类型，Base URL 为 Gateway 地址（通常为 `http://127.0.0.1:8080/v1`），使用控制面签发的 Bearer Key，模型 ID 原样使用目录中的 `claude-sonnet-5-5` 等真实 ID。支持 JSON、SSE、`stream_options.include_usage`、文本、前置 system/developer、function 工具及工具结果续接。Gateway 同样要求身份校验和共享 Redis，工具仍由调用方执行。

普通多轮聊天以带角色标记的 JSON 历史文本作为新 CLI 回合上下文，不伪造 CLI 的 assistant 消息，也不重放历史工具。纯工具结果优先保留原进程，校验身份、完整历史、全部工具结果和原节点绑定。Chat 将 assistant 文本和工具分别存放，Agent 仅对带内部 `metadata.aisw_chat_completions` 标记的会话按这两个字段校验等价性；文本、工具顺序、ID 和参数仍必须一致。原生 Messages 保持块顺序校验。升级本兼容层后需要同时更新 Gateway 和重启 Agent。

支持 `max_tokens` 或 `max_completion_tokens`（正整数，默认 4096，开启思考时为思考预算加 4096；同时指定必须相同）、`temperature`（0–1）、`reasoning_effort`（见下文「思考内容」）和自动工具选择。兼容 DeepSeek Harness 等 SDK 默认发送的 `store: false`，不持久化保存 Chat 回复；`store: true` 明确返回 400。接受 OpenCode 等客户端的 `tools[].function.strict: false`（或省略/null），保留工具定义与 schema；`strict: true` 要求严格 schema 保证，明确返回 400。不支持图片/音频、强制工具选择、`top_p`、`seed`、`stop`、输出 schema 或未知参数，明确返回 400；已知但不支持的 SDK 字段（如 `parallel_tool_calls`）会在错误中点名，不回显任意字段名或参数值。Chat 请求及转换后的 Messages 请求均最多 32 MiB，响应上限沿用原生 Messages 的 64 MiB；流式逐事件输出，不缓冲完整回合再伪装流式。Codex 的 Chat/Responses 路径独立，不受此转换影响。真实 `claude-sonnet-5-5` 已验证 JSON/SSE 文本、多轮历史和跨 Gateway 工具续接；原版 Claude 客户端验收范围仍见下文。

## OpenAI Responses 兼容

Gateway 先把 Responses 请求还原为 Chat 形式，再走上一节的转换。Agent 收到的仍是带 `metadata.aisw_chat_completions` 标记的 Messages 请求，因此无需为此升级 Agent。同一回合的 assistant 文本和工具调用在 Responses 中是独立的项，Gateway 会合并回一条后再做等价校验。默认每轮须在 `input` 中携带完整对话；续接时原样回放上一轮输出的调用项，以及对应的 `function_call_output`。Gateway 配置了控制面时，也可用 `store: true` 加 `previous_response_id` 续接，由 Gateway 重建完整历史后再转换，Agent 收到的请求与完整回放时相同，因此同样无需升级（见 [Gateway「Responses 持久会话（P2）」](../../aiServeWeaveGateway/STATUS.md#responses-持久会话p2)）。参数限制与 Chat 相同，只是字段名换成 Responses 的 `max_output_tokens` 和 `text.format`。与 Chat 不同，未知字段不会被拒绝（与普通 Responses 一致，也不生效）。完整范围见 [Gateway STATUS](../../aiServeWeaveGateway/STATUS.md#claude-code-原生-messages)。目前只做过离线端到端验证，尚未用真实 CLI 联调。

## 启用

确保 Agent 的 PATH 能找到真实 `claude` 可执行文件，以相同账户完成 `claude auth login`。在本地配置中添加并重启 Agent：

```yaml
runtimes:
  - id: claude-local
    kind: claude
```

`base_url` 省略或为空，不配置 API Key、请求头、TLS 或认证文件。Gateway 下发配置不能创建未在本地声明的 Claude ID。配置页面可选择 Claude Code CLI 并填写可选的账户目录（`account_dir`，作为 `CLAUDE_CONFIG_DIR`，见 [Agent 多账户说明](../README.md#同一-cli-的多个账户)）；保存后 Agent 即重新加载运行时，无需重启（见 [运行时热重载](../README.md#运行时热重载)）。

所有 Gateway 副本连接同一 Redis（`-redis-addr`），并启用控制面 API Key 校验。调用方使用控制面签发的 Key；静态 `-api-keys` 没有租户/Key 归属，不能用于此运行时。未启用模型别名路由时，`/v1/models` 保留 CLI 顺序列出发现的模型，其中 `id`、`name` 和 `display_name` 均为同一个真实模型 ID，例如 `claude-haiku-5-5`，不使用 `Haiku 5.5` 等友好名称替代。启用路由时只列出具有可用目标的公共别名。例如，将公共模型 `claude-sonnet-4-6` 路由到目录中的同名具体模型：

```json
[{"model":"claude-sonnet-4-6","targets":[{"runtime_model":"claude-sonnet-4-6"}]}]
```

客户端 Base URL 统一使用 Gateway 的 `/v1` 地址，OpenAI Chat Completions、Anthropic Messages 和 DeepSeek Harness 均相同。Anthropic SDK 额外追加的 `/v1` 由 Gateway 兼容；旧的根地址配置仍可用。以下配置要求部署支持统一基础路径的新版 Gateway：

```bash
export ANTHROPIC_BASE_URL="https://your-gateway.example/v1"
# ANTHROPIC_API_KEY 设置为控制面签发的调用方 Key。
claude --bare --print --model claude-sonnet-4-6 --tools Read,Edit --allowedTools Read,Edit --permission-mode acceptEdits "你的任务"
```

客户端工具权限由调用方管理。上述 `--bare` 用于连接 Gateway 的客户端；Agent 后端采用 `--restricted`，保留原生订阅登录读取能力。客户端若继续使用本机订阅或其他认证配置，应先隔离客户端配置，避免与 Gateway Key 混用。原生直通无需用户设置 `CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS=1` 或关闭思考、缓存。2.1.346、2.1.347 的默认客户端配置已通过模拟上游的上下文编辑和重试测试。此前真实编程任务使用了关闭实验功能等兼容设置。原生 Messages 的多轮追问目前只有离线测试（假 CLI 进程经真实 mTLS 隧道）覆盖，原版客户端的交互式多轮聊天和完整客户端功能尚未实机验收。

DeepSeek Harness 和其他客户端按 [Gateway 的选路规则](../../aiServeWeaveGateway/README.md#deepseek-harness-与其他客户端) 使用获授权的订阅或 API 后端。选中订阅后，Agent 使用相同的工具隔离和客户端信息过滤规则。

## CLI 版本与工具隔离

原生 Messages 的 `tools` 由调用方提供，工具始终由调用方执行，权限提示也由调用方负责。Agent 按 [Claude Code 官方工具清单](https://code.claude.com/docs/en/tools-reference) 的拼写向 CLI 提交有明确对应项的工具。具体规则见[名称映射](messages_tool_names.go)。

- 匹配官方名称的大小写和下划线写法，例如 `bash` 映射到 `Bash`，`web_fetch` 映射到 `WebFetch`。工具说明和参数结构由客户端提供。
- Agent 还识别以下固定别名。
  - 文件操作有 `read_file` → `Read`、`write_file` → `Write`、`edit_file` → `Edit`。
  - 搜索工具有 `grep_search` → `Grep`、`file_search` → `Glob`。
  - 委派工具 `subagent` → `Agent`，返回时还原为 `subagent`。分叉工具 `subagent_fork` 保留原名。
  - 其他别名有 `pwsh` → `PowerShell`、`fetch_webpage` → `WebFetch`、`manage_todo_list` → `TodoWrite`。
- 没有对应项时保留原名，包括 `get_weather` 和客户端已有的 MCP 工具名。多个名称映射到同一名称时，冲突组全部保留原名，其余工具照常映射。顺序变化不影响映射。
- 原生回合同步处理工具定义、指定工具、历史调用和工具引用。返回工具调用和搜索引用时还原客户端名称，保留 ID、参数及扩展字段。带版本类型的 API 工具保留协议原名。带 `safeguards` 的请求保留原始名称，防止与策略上下文不一致。
- 使用 [工具结果清理](https://platform.claude.com/docs/en/build-with-claude/context-editing) 时，`clear_tool_uses_20250919` 的 `context_management.edits[].exclude_tools` 与本次请求的工具定义使用相同映射。例如 `read_file` 映射为 `Read` 时，排除名单也会发出 `Read`。未声明的名称和其他策略保持原样。
- 原生回复优先精确还原。若上游只改变了官方名称的大小写，且本次请求中只有一个工具与它对应，也能还原。例如客户端声明 `fetch_webpage`，收到 `webfetch` 时仍返回 `fetch_webpage`。冲突组、未知名称、带版本的工具、`EndConversation` 和 MCP 名称均不做大小写容错。兼容桥接仍严格核对 MCP 名称。
- 工具名称规则不读取身份提示词，不会新增工具、启用本地执行权限或发起额外请求。

上游工具调用缺少 ID、或 CLI 初始化注册了不允许的本机工具时，仍明确失败。上游返回**未声明**的工具名时：原生回合（含带 `safeguards` 的）原样转发给调用方，由调用方答复「没有这个工具」，与直连 API 一致；但名称若是本机 CLI 自己能执行的工具（`EndConversation` 或 `mcp__` 前缀），仍拒绝。兼容桥接回合经本机 MCP 桥执行调用，未声明名称一律拒绝。模型调用尚未载入 schema 的延迟工具（例如 Claude Code 的 `Monitor`）就会出现未声明名称，2026-11-11 16:28–16:29 的连续 400 即由此引起。延迟工具与 `tool_reference` 同样需要完整定义出现在顶层 `tools` 中，见 [Tool search 协议](https://platform.claude.com/docs/en/agents-and-tools/tool-use/tool-search-tool)。

Agent 的两条执行路径分别隔离：

- 原生路径同时使用 `--tools ""`、`--disallowedTools "*"`、空 MCP 配置和 `--strict-mcp-config`，另保留 `--restricted`。通配拒绝用于防止新增本机工具进入执行清单；它不删除原生 API 文档中的调用方定义，也不影响调用方执行自己的工具。
- 只有兼容桥接且请求声明工具时，Agent 才在回环地址启动 `aisw_bridge`，向 MCP 注册稳定的工具名。CLI 内部仍有服务命名空间，例如 `mcp__aisw_bridge__Read`，调用方看到自己声明的名称。兼容桥接的名称会进入 CLI 权限参数，只接受英文字母、数字、下划线、连字符和点。无工具的兼容请求和所有原生请求使用严格空 MCP 配置，不监听端口，拒绝意外注册的本地服务。

依据 [CLI reference](https://code.claude.com/docs/en/cli-reference)，`--allowedTools` 表示免询问规则，不能替代工具隔离；`--tools ""` 不影响 MCP。受限模式保留托管设置；存在 `managed-mcp.json` 时，官方规定它与 `--strict-mcp-config` 冲突并拒绝启动，见 [Managed MCP](https://code.claude.com/docs/en/managed-mcp)。这种主机策略冲突需要运维确认，Agent 不移除或绕过托管策略。

2026-11-11 使用 Claude Code `2.1.322` 通过真实 CLI 加回环模拟 API 的工具隔离、原始字段、PDF、压缩、能力拒绝、大历史及三条链路各 12 段工具流程。2026-11-13 用 `2.1.323` 复跑全部门控测试通过，Agent 无需修改，见 [2.1.323 复验记录](../../../docs/acceptance/claude-code-2.1.323-2026-11-13/README.md)。默认测试不依赖安装 CLI。升级 Agent 主机的 CLI 前，在仓库根目录使用该主机实际的 Go 与 `claude` 执行下面的门控测试；可用 `AISW_CLAUDE_PATH` 指定待验版本，`claude` 是 shell 函数或别名时也须用它指向实际可执行文件。测试必须在装有待验 CLI 的主机上运行，可从 `TestNativeCLISafeguardsContract` 日志中的 `CLI version` 核对实际版本。测试只访问回环模拟 API，不使用真实登录或模型额度；它不能替代真实订阅长任务验收。

```bash
AISW_CLAUDE_CONTRACT_TEST=1 go test ./service/aiServeWeaveAgent/claudecode -run '^TestNativeCLI' -count=1 -timeout=180s -v
```

Agent 为后台 CLI 设置 `CLAUDE_CODE_MAX_RETRIES=0`、`CLAUDE_CODE_DISABLE_NONSTREAMING_FALLBACK=1` 和 `CLAUDE_CODE_DISABLE_REPLAYED_THINKING_PROBE=1`。连接中断时，Agent 不重放推理 POST。Gateway 派发给订阅 Claude 的请求遇到隧道断线时直接返回错误，即使尚未收到首个事件也不改投其他节点。订阅 Claude 限流时 Gateway 停止本次派发。客户端重新提交和不同版本 CLI 的内部行为仍可能产生额外请求。

这些进程还都带 `DISABLE_AUTOUPDATER=1`（[官方环境变量](https://code.claude.com/docs/en/env-vars)），不会在仍有请求运行时自行替换已安装的版本。Agent 只向 CLI 传递白名单内的环境变量，用户自己设置的这类变量会被过滤掉，因此由 Agent 显式设置。它管不到同一系统账户下交互使用的 Claude Code（包括 IDE 扩展）：2026-11-18 在开发机上观察到，PATH 上的 CLI 在使用过程中被自动从 `2.1.326` 更新为 `2.1.327`。生产主机应让 Agent 使用固定版本的 CLI，做法见 [Agent README](../README.md#claude-code)，升级时先跑上面的门控测试。

本次审查、回归与部署边界见[CLI 契约记录](../../../docs/acceptance/claude-cli-contract-2026-11-11/README.md)。现有节点需更新并重启 Agent；Gateway 推理协议无需改动。平台分发安装包时，还需刷新 Gateway 镜像内的 Agent 制品，已有节点仍须各自升级。

## 客户端信息隔离

`kind: claude` 的原生请求、兼容请求和工具续接都使用 [MessagesRequest.ForClaudeCLI](../../../common/runtime/claude_privacy.go)。Gateway 确定候选后过滤，Agent 在解析请求和创建会话前再次过滤，覆盖旧版 Gateway 与本机回环入口。其他上游的原始请求不受影响。

- 客户端协议头只保留日期格式的 `anthropic-version` 和符合名称规则的 `anthropic-beta` 列表。其他 `anthropic-*` 扩展头不写入 `ANTHROPIC_CUSTOM_HEADERS`。
- 不传调用方 `metadata`、会话或设备标识、IP、时区、定位和 [web_search 的 user_location](https://platform.claude.com/docs/en/agents-and-tools/tool-use/web-search-tool)。兼容桥接只读取内部布尔标记 `aisw_chat_completions`，不会写入 CLI 设置。CLI 可生成自己的账户或会话元数据。保留指定推理处理区域的 `inference_geo`。
- Gateway 根据原始 Messages 文档校验重复键，避免模型后缀和缓存改写掩盖重复字段。普通结构化字段中的代理来源地址、语言和地区信息会被移除，包括 `X-Envoy-External-Address`、`CF-Timezone` 和 `client_language` 等。未列入允许列表的顶层字段、重复 JSON 键、无效协议选择以及 `safeguards` 中识别出的客户端信息会导致请求在派发或启动进程前被拒绝。拒绝信息不回显字段值。新增上游选项时同步检查允许列表及测试。
- 仅在 `safeguards[0].classifier_context.rule_roots.session` 处接受以 `/` 或 Windows 盘符加路径分隔符开头、无 ASCII 控制字符（0–31）的字符串。该字段是权限规则根目录，会随策略发送给订阅上游，可能包含客户端目录名。其他位置的客户端会话标识仍按原规则过滤。Gateway 和 Agent 都需要更新。
- `classifier_context.artifacts.session`（以及 `prior_turn_context[].context` 下的同名字段）是客户端 Artifact 工具的功能开关，仅接受对象，对象内的字段继续检查客户端信息。Claude Code `2.1.358` 从 VS Code 入口启动时会发送它，旧版 Gateway 或 Agent 会因此拒绝整个请求，客户端随后退回自己的分类器请求。
- [MCP 工具集](https://platform.claude.com/docs/en/agents-and-tools/mcp-connector)的 `configs` 以工具名为键。当工具名与隐私字段同名（例如 `session`、`location` 或 `ip`）时，仅保留布尔选项 `enabled` 和 `defer_loading`，避免丢失 `enabled: false` 或传出客户端标识。动态工具定义中的参数结构和示例与顶层工具定义同样保留。只有协议规定位置的工具输入、参数定义和输出结构可跳过内部字段过滤。
- 提示词、工具输入、工具定义中的 JSON Schema 和附件属于推理内容，系统不扫描或替换其中的地址、地名和时间。部署边界及宿主机时区见 [Agent 隐私设置](../README.md#claude-code-隐私设置)。

## Claude Code auto 服务端安全检查

带非空 `safeguards` 的原生 `/v1/messages` 请求使用独立路径，支持一个 `dangerous_tool_use` 与对象形式的 `classifier_context`。依据 [Claude Code classifier billing 协议](https://code.claude.com/docs/en/auto-mode-classifier-billing) 和 [Gateway 兼容指南](https://code.claude.com/docs/en/llm-gateway-protocol)，Gateway 经隧道传递 `anthropic-version`、`anthropic-beta`，Agent 由已登录的 Claude Code CLI 向真实上游提交请求，转发上游的 `safeguard_results`。不生成或猜测安全判定；`unsupported`、`unavailable`、缺少判定及未来扩展状态交由客户端按官方规则处理。是否获得新计费资格取决于上游账户、模型及真实返回，升级不代表所有账户都已获得免费 classifier 资格。

带 `safeguards` 时，Agent 将调用方的 `classifier_context`、结构化历史、工具和缓存标记一并交给 CLI，转发实际返回的 `safeguard_results`。本机 CLI 保持 `dontAsk`、空工具与空 MCP 配置，工具由调用方执行。在本机启用 `auto` 会让 CLI 用自己的消息和策略上下文覆盖调用方文档。客户端仍按下文配置服务端检查。

原生路径也不运行兼容路径的附件转换、历史渲染、`--effort` / `--thinking-display` 参数映射，或关闭 adaptive 与缓存的环境设置。推理配置取自原生请求体，未指定上下文管理策略时按[原生直通规则](#未带-safeguards-的原生直通)阻止 CLI 自动添加思考设置和清理策略。图片、PDF 和文本来源等原生内容由上游校验。Office MIME 与 `video` 是本平台扩展，在此路径不会自动转换；调用方须在生成安全上下文之前准备上游支持的原生内容，不能在策略生成后改写被检查的历史。`model` 按路由选择真实模型，`stream` 在内部设为 `true`，通过[客户端信息隔离](#客户端信息隔离)的推理字段保持原始结构。

带非空 `safeguards` 时，Gateway 的 `(high)`、数字思考预算及 `[1m]` / `[2m]` 后缀只用于解析路由模型名，不生成、覆盖或删除 `thinking`；思考设置须由调用方放在请求体中。`null` 或空数组继续采用旧路径的后缀语义。

支持上游阈值压缩的 `compaction_delta`、按需压缩的 `compaction: {"type":"summarize"}` 与 `stop_reason: "compaction"`。JSON 聚合保留摘要、原始签名及 `encrypted_content`，SSE 原样传递；未生成摘要的 `content: null` 保持不变。压缩停止后回收本轮 CLI，后续历史和压缩时机仍由调用方管理。Gateway 对存在非空 `usage.iterations` 的原生响应按全部采样迭代汇总输入/输出 token，用于指标、配额及账本，不改写公开响应的原始 `usage`。

能力拒绝从 CLI 标记的合成 API 错误中提取，只公开固定的 `capability_rejected:` 恢复分类；`context_management` 使用客户端可识别的固定 schema 拒绝文案。覆盖思考类型、签名、对话中途 system、输出格式、effort、上下文长度，以及请求实际携带的被拒 beta；beta 仅允许有界协议名称，不能回显任意上游内容。保留已识别的 400/413/422 状态；普通模型文本与 CLI 内部恢复成功的中间错误不触发客户端回退。其余上游错误按下文「上游响应头与错误透传」以上游原始状态码和错误文档返回，不再依赖 CLI 折叠后的文本。

每次请求带完整原始历史并开启独立进程，工具回合结束即停止该进程。后续请求不认领旧 MCP 会话、不依赖 Redis 续接记录，可以跨副本重试；每次仍校验调用方身份和模型权限、执行既有并发及大小限制。原始工具 ID 与判定中的 ID 一致，同名同参数的并行调用也可区分。JSON 聚合保留内容块扩展、判定及上下文管理字段；SSE 保留被 `max_tokens` 截断的不完整工具参数，非流式请求遇不完整参数返回明确的 502。

隧道请求上限为 32 MiB，响应上限为 64 MiB。原生请求另受 [CLI 设置文件大小](#原生大请求与-cli-设置文件上限) 限制。协议版本最多 128 字节，beta 列表最多 16 KiB，均只接受可打印 ASCII。

升级时先更新并重启承载 Claude 运行时的 Agent，再重建并重启 Gateway，两端都需要此版本。客户端新建会话，并按客户端版本调整环境变量：

- 所有版本都要移除旧的 `CLAUDE_CODE_AUTO_MODE_SERVER=0`。从 `2.1.319` 起，`=0` 表示不使用服务端检查、退回客户端内置分类器（不发送 `safeguards`），只适合在链路暂不支持时临时使用。
- `2.1.318` 及以前：移除 `CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS=1`，否则客户端不会发送配套的 beta。
- `2.1.319` 及以后：两个变量都不设时，默认启用服务端检查。如果要保留 `CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS=1`，必须同时显式设置 `CLAUDE_CODE_AUTO_MODE_SERVER=1`，否则客户端不发送 `safeguards`，退回内置分类器。托管设置里配置了前者的，`=1` 也要写进托管设置。

从 `2.1.319` 起，客户端经网关使用 auto mode 时不再退回内置分类器。如果回合缺少 `safeguard_results` 或状态为 `unavailable`，需要检查的工具调用会被询问或拒绝；`-p` 模式下直接拒绝，`text`/`json` 输出的退出码为 1（`stream-json` 仍为 0），stderr 会提示网关没有转发服务端检查。因此客户端升级到 `2.1.319` 之前，承载 Claude 的 Agent 和 Gateway 必须已经升级到支持本节协议的版本，否则 auto mode 下的工具调用会被拒绝。Agent 内部的 CLI 使用 `stream-json`，并在工具回合主动停止，不受这次退出码变化的影响。客户端工具权限仍由调用方管理。

默认测试覆盖真实 mTLS 隧道、两个 Gateway 副本、JSON/SSE、原始历史与工具身份、上游状态的模拟转发、工具截断及旧路径续接保护。Claude Code `2.1.318` 离线实测确认原始 `Bash` 定义不会在 Agent 注册或执行；原版客户端经新 Agent 与真实 `claude-opus-5-5` 上游以两轮原生请求完成一次工具往返，收到两次 `available` 和一次 `evaluated/not_flagged`；[验收记录](../../../docs/acceptance/claude-auto-safeguards-2026-11-04/README.md)区分本机真实调用与双 Gateway 模拟 CLI 测试。生产 open7x.com 的受控长工具链已验证；Agent 主机直连对照、实际编程任务、其他 Claude Code 版本及账户的资格尚未验收。2026-11-05 新增的原生请求契约、原版客户端长工具链及真实订阅对照入口见[原生保留验收记录](../../../docs/acceptance/claude-native-preservation-2026-11-05/README.md)。2026-11-09 用 Claude Code `2.1.319` 复验：离线契约测试全部通过；真实订阅下直连通过，经 Agent 的长工具链因上游 cyber refusal 以及客户端改用回退模型重试而失败（`2.1.318` 下同样失败，不属于版本回归），见 [2.1.319 验收记录](../../../docs/acceptance/claude-code-2.1.319-2026-11-09/README.md)。

## 未带 safeguards 的原生直通

`kind: claude` 继续声明 `anthropic_messages_native`。Gateway 设置 `MessagesRequest.native` 后，Agent 把经过隐私过滤的推理文档作为 CLI 设置传入，每轮使用独立进程。CLI 管理认证并自行发送请求。

- 调用方提供的 `system`、工具历史、缓存标记、思考与压缩策略进入 `CLAUDE_CODE_EXTRA_BODY`。Agent 不再合并 CLI 生成的身份块、计费头或用户 ID。CLI 可能自行补充或调整字段，实际行为需要按版本验证。
- 结构化历史、思考块与签名、上游工具 ID（不再改写成 `toolu_aisw_…`）原样往返；JSON 聚合保留内容块与 delta 扩展、`context_management` 结果。
- 未提供 `context_management` 时，Agent 不填入空策略，为本轮子进程设置 `CLAUDE_CODE_DISABLE_THINKING=1`，避免 CLI 自动添加 `thinking` 和 `clear_thinking` 编辑。显式指定的 `thinking` 仍通过 `CLAUDE_CODE_EXTRA_BODY` 传递，未指定时由上游决定默认行为。调用方指定的 beta 和安全检查所需的 beta 仍显式传递。客户端重试时省略该字段，Agent 同样不会补回。
- 提供 `context_management` 时保留策略。CLI 自行选择 beta 时由它负责发送配套的请求头。Agent 因调用方指定 beta 或安全检查而覆盖列表时，会为 `clear_thinking_20251015`、`clear_tool_uses_20250919` 和显式空 `edits` 补齐缺失的 `context-management-2025-06-27`。保留调用方已选的版本，单独的压缩或未知策略不会触发补齐。见[上下文编辑协议](https://platform.claude.com/docs/en/build-with-claude/context-editing)。
- 每轮独立：本地工具与 MCP 注册表为空，遇到 `tool_use` 即停止本轮 CLI，下一轮请求携带完整历史，可跨副本、可重试，不需要 Redis 续接记录，也没有每回合 64 个工具 ID 的限制。代价是每个工具回合都新开一次 CLI 进程。
- 空 `safeguards` 不转发。没有 `tools` 时向上游发送空数组。工具定义、`tool_choice` 和历史工具引用遵循[工具名称规则](#cli-版本与工具隔离)，回复始终使用客户端声明的名称。
- 本平台附件扩展仍可用：视频与 PDF 以外的 base64 文档（Office、文本文件）在发送前由 Agent 按「Messages 文件与视频输入」转换为上游接受的文本、图片或 PDF 内容块，转换只替换这些块本身，其他块保持原始字段；被替换块的 `cache_control` 移到转换结果最后一块上。原生 PDF、`text` 来源文档与图片不经转换。工具结果中的文档同样按顶层内容转换，因为上游接受工具结果里的文档。带 `safeguards` 的请求仍不做任何转换。

[Gateway 选路](../../aiServeWeaveGateway/README.md#claude-cli-订阅的执行路径) 只允许识别为 Claude Code 官方客户端的请求使用订阅原生路径。第三方客户端、未知客户端、OpenAI Chat 和 Responses 使用兼容桥接。桥接工具结果（`toolu_aisw_`）继续按原会话续接。未声明 `anthropic_messages_native` 能力的旧节点继续接收桥接请求。

需先升级 Agent，再升级 Gateway：旧 Gateway 不发送该标志，新 Agent 照旧走桥接。生产日志的 `message_path` 新增 `native`。默认测试覆盖双 Gateway 真实 mTLS 隧道下的 JSON/SSE 首轮工具调用与跨副本无状态续接、旧节点回退、桥接续接保留与附件转换；[生产订阅验收](../../../docs/acceptance/claude-subscription-2026-12-15/README.md)覆盖了未带 `safeguards` 的原生文本与 Markdown 附件请求。

## 原生大请求与 CLI 设置文件上限

原生回合使用权限为 `0600` 的临时 `--settings` 文件，进程结束后清理。完整设置文件最多 2 MiB，按附件转换、JSON 转义后的实际字节数计算。超限时在启动 CLI 前返回 HTTP 413（`capability_rejected: prompt_too_long`），不截断历史或发送占位请求。可缩短历史或减小附件。

这个上限来自 CLI 本身：2026-12-17 用 Claude Code 2.1.351 实测，2、4、16、31 MiB 的设置文件都在发出请求之前被拒绝。CLI 只从环境变量 `CLAUDE_CODE_EXTRA_BODY` 读取请求体，没有文件形式；改用命令行或进程环境变量传递会受操作系统更小的限制（Linux 单个环境变量 128 KiB，macOS 参数与环境合计 1 MiB），设置文件已是容量最大的载体。请求体在设置文件中是 JSON 字符串，引号、反斜杠和换行转义各多占 1 字节；Claude Code 风格、代码较多的文档实测约为原始文档的 1.10 倍。Agent 重新编码文档（工具名别名、附件转换）时不再把 `<`、`>`、`&` 转义成 `\u003c` 等形式：这类转义在设置文件里每个占 7 字节，代码较多的历史此前会膨胀到约 1.45 倍。

同日用真实 CLI 对回环模拟 API 验证：Claude Code 把这里的 413 与上游的 "prompt is too long" 一样识别为 "Prompt is too long"，多轮对话会尝试自动压缩；只有单轮请求本身（例如一张很大的图片）超限时无法压缩，需要调用方缩小附件。

`Claude Messages round started` 的 `request_bytes` 是 Agent 收到的文档长度。原生回合结束时记录转换前的 `history_bytes`、`system_bytes`、`tools_bytes` 及图片、文档、视频的数量与块字节数。媒体统计包含工具结果中的嵌套块，已计入历史长度，不能重复相加。`media_counts_complete=false` 表示无法完整统计。`settings_bytes` 是最终文件所需长度，未到编码阶段为 0。`settings_oversized=true` 表示超过 2 MiB。

## 推理 Token 用量

Agent 只读取 Claude Code 已有的标准输出。Gateway 将普通输入、缓存读取和缓存写入相加得到总输入，输出单独统计。缓存写入的 5 分钟和 1 小时明细已经包含在写入总数里。

1. 优先采用 `message_start.message.usage` 与 `message_delta.usage`。开头的 `output_tokens` 是暂时值，结束事件提供的最终值即使为零也会保留。
2. 单回合正常以 `end_turn` 结束时，若缺少用量，Agent 暂存最后一条 `message_delta`，在收到成功的 `result` 后按字段补齐。先取 `result.usage`，再取 `result.modelUsage` 中唯一且与本回合匹配的模型。只补普通输入、输出、缓存读取和缓存写入。缓存时长明细之和必须等于写入总数才会补入。正文照常流式发送，JSON 和 SSE 使用相同的统计规则。
3. 已有逐次采样明细 `iterations`、同一 CLI 进程跨多轮工具调用、提前终止或失败时，均不套用进程汇总。用量缺失时不估算、不重发推理。失败处理与结算规则保持不变。

日志中的 `cli_usage_fallback=true` 表示本轮补齐过用量，`cli_usage_mismatch=true` 表示来源之间的计数有差异。不同来源的同一字段只计一次，CLI 的费用和结果正文不会被复制到用量中。

## 上游 token 计数

订阅 CLI 不发布 `anthropic_messages_count_tokens`。需要 `POST /v1/messages/count_tokens` 时应配置支持计数的上游，例如 Anthropic API。Agent 不启动推理来估算计数。

## 上游响应头与错误透传

自 2026-12-15 起，Agent 不再创建 HTTPS 代理、生成证书或解密 CLI 流量。原生回合也不再监听本机 MCP 端口。Agent 宿主机配置的代理与受信 CA 环境变量保留。`ANTHROPIC_CUSTOM_HEADERS` 只携带校验过的 `anthropic-version`，beta 通过请求设置传入。客户端的扩展头不会转发。

Agent 仅根据 CLI 事件和进程结果判断状态，无法返回原始 HTTP 响应头、错误文档或网络阶段计时。CLI 明确报告 401 时暂停该登录的推理 1 分钟，403 暂停对应模型 1 分钟。明确的账号限制仍会触发持久停用。

### 启动请求缓存

旧配置 `share_upstream_connections` 和 `cache_startup_requests` 仍可读取，均不再生效。每个 CLI 进程自行管理连接和启动请求。独立的额度缓存不受影响。

### 额度查询诊断

在 `INFO` 级别下，Agent 额度监视器每次尝试读取 Claude 额度，都会在同批查询结束后记录一条 `Claude Code quota query finished`。按 `runtime_id` 和 `started_at` 可以核对查询频率。心跳读取快照、因限频合并的刷新和已经停用的账户不会产生这条日志。一次尝试检查本地并发及登录状态，登录结果在有效期内复用，可能在调用 `get_usage` 前结束。日志无法统计 CLI 实际发送的上游 HTTP 请求。

| 字段 | 含义 |
| --- | --- |
| `trigger` | `startup` 监视器启动，`scheduled` 定时查询，`retry` 失败后重试，`limit_event` 限额事件，`settings` 本地设置页打开、轮询或手动刷新 |
| `started_at`、`duration_ms` | 本账户查询的开始时间和耗时，不计等待其他账户完成的时间 |
| `status` | 本次查询结果。成功为 `ready`，未提供额度为 `unavailable`，需要登录为 `unauthorized`，其他失败为 `error` |
| `used_cache`、`checked_at` | 是否沿用 Agent 旧读数，以及当前读数的原始查询时间。没有读数时省略 `checked_at`。CLI 内部缓存对 Agent 不可见 |
| `next_query_at` | 按本批结果预计的下次后台查询时间。设置页、限额事件或其他账户的变化可能调整时间。没有后台计划时为 `null` |

Agent 发送 `get_usage` 时沿用 Claude CLI 的默认行为。CLI 可能扫描近期本地会话来生成行为统计，Agent 不保存或上报这些统计。`rate_limits_available` 是 CLI 返回的字段，安装脚本不设置它。即使该字段为 `true`，本次 `rate_limits` 也可能为空。Agent 单独解析各个额度窗口，某个窗口缺失或格式异常时仍展示其余有效窗口。查询失败时检查 Agent 日志中的 `Claude Code quota query failed`，按 `reason` 区分原因。

- `get_usage_rejected` 表示 CLI 对控制请求返回失败，`missing_response` 表示未收到对应应答。
- `no_valid_windows` 表示 CLI 声明额度可用，但所有已知窗口都缺少有效的已用比例或重置时间。Agent 会在后台自动重查该账户，连续出现时依次等待 1、2、5、10 分钟，此后每 10 分钟一次。只要有一个有效窗口就会恢复上报，例如仅有 7 天额度时，5 小时额度仍留空。无需打开设置页。
- `rate_limits_unavailable` 表示 CLI 未声明额度可用，`invalid_response` 表示响应格式异常。
- `busy`、`timeout`、`unauthorized` 和 `query_failed` 分别表示本地检查繁忙、超时、需要登录和其他查询错误。

`no_valid_windows` 的 `detail` 进一步区分返回结构：

| detail | 含义 |
| --- | --- |
| `missing_rate_limits` / `null_rate_limits` / `empty_rate_limits` | 整个 `rate_limits` 字段缺失、值为 `null` 或值为空对象 |
| `unknown_windows` / `null_windows` | 没有已知窗口，或返回的已知窗口均为 `null` |
| `missing_fields` / `invalid_fields` | 比例或重置时间缺失，或字段值、类型、时间格式不符合要求 |

这些分类不能证明上游发生 HTTP 429。采用缓存时 `last_success` 记录原查询时间。日志不含 CLI 原始输出和登录目录。缓存与后台重试见 [本地 CLI 账户额度](../README.md#本地-cli-账户额度)。

### CLI 遥测（默认关闭）

Agent 通过[子进程环境](../internal/cliprocess/environment.go)设置 [Claude Code 环境变量](https://code.claude.com/docs/en/env-vars)，不写用户的全局配置。

- 后台任务和本机 `-pty claude` 固定设置 `TERM_PROGRAM=vscode`，并通过 `OTEL_RESOURCE_ATTRIBUTES` 补充 `app.entrypoint=claude-vscode`。遥测中的 `terminal.type` 和 `app.entrypoint` 表示配置的 VS Code 标识，不改变 CLI 的认证入口。
- macOS 下，Agent 根据自身系统账户设置 Claude 子进程的 `USER`，供 CLI 识别本机订阅。后台任务与本地终端都不继承调用方提供的 `USER`、`LOGNAME` 或 SSH 会话信息。
- 后台推理、认证检查和模型发现默认设置 `DISABLE_TELEMETRY=1` 与 `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`。独立额度查询的认证与 `get_usage`、本机 `-pty claude` 始终设置这两项。登录、推理和额度查询仍需联网。
- 这些进程都设置 `DISABLE_ERROR_REPORTING=1`、`DISABLE_FEEDBACK_COMMAND=1` 和 `CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY=1`，关闭 CLI 错误上报、反馈命令与调查。Agent 自己的运行日志和指标不受影响。
- 关闭遥测会停止拉取功能开关。Agent 设置 `CLAUDE_CODE_GB_DISK_CACHE_WHEN_TELEMETRY_OFF=1`，让支持此变量的版本沿用已有磁盘缓存。额度查询不再刷新缓存，旧值可能过期，依赖远程功能开关的能力可能不可用。
- 本地运行时显式配置 `cli_telemetry: true` 时，该运行时的推理、认证和模型发现允许遥测与非必要流量，错误上报和反馈仍关闭。Gateway 无法修改此选项。额度查询独立于该选项。

[账户训练授权、定位及提示范围](../README.md#claude-code-隐私设置)由节点操作者按账户核对。

## 兼容桥接的支持范围

支持以 user 文本、图片、文档或本平台视频附件结尾的单轮或多轮对话、system 文本、调用方定义的工具及其 JSON Schema、文本和附件工具结果（包括 `is_error`）、JSON/SSE、多轮工具往返。工具续接的后续请求必须携带未改动的完整历史和本回合全部 `tool_result`；原始附件、标题及字节也参与历史校验。客户端补入工具 schema 明确声明的默认值视为等价，其他参数修改被拒绝。

多轮追问优先交给刚回答完的 CLI（见[追问复用 CLI](#追问复用-cli)）。没有可用的 CLI 时开启新会话：Agent 把此前的全部回合（包括已完成的工具调用与结果）渲染成带角色标记的 JSON 文本记录，每行一条消息，作为 CLI 的首轮输入，不伪造 CLI 的 assistant 消息，也不重放历史工具。记录以一段固定说明开头，之后每个用户提问结束一个文本块。CLI 的缓存标记在最后一块，因此下一个提问到来时此前各块不变，可从缓存读取；说明文字与分块方式不能随请求变化，否则缓存失效。历史图片以编号占位标记位置，并作为独立图片块附在提到它的文本块之后，不把 base64 编码当作提示词文本。已声明工具在记录中使用 CLI 注册的全名（`mcp__aisw_bridge__` 前缀），避免模型照着调用不存在的工具；多余的 `\u` 转义还原为原字符。文本历史以引用形式提供，思考块不进入记录，thinking 也不跨会话保留。历史 `tool_use` 可以是本次 `tools` 未声明的工具，例如客户端已移除它，或为生成摘要而不带工具；该工具不会因此注册给 CLI。

支持 `max_tokens`（必填正整数）、`temperature`（0–1）、`thinking`（见下文「思考内容」）、`tool_choice: {"type":"auto"}`、`output_config.effort`（low/medium/high/xhigh/max）和 `stop_sequences`（见下文「停止序列」）。`metadata` 为调用方注记，不转发给 CLI。不支持缓存控制、独立音频附件、以 assistant 消息结尾的预填历史、强制工具选择、其他采样参数、输出 schema、上下文压缩或未定义的客户端扩展。未知字段严格拒绝，不静默丢弃。

### 传给模型的工具内容

CLI 对 MCP 内容有默认上限，超出部分模型看不到。桥接放宽如下（已用 2.1.358 与本机模拟上游验证）：

| 内容 | CLI 默认 | 桥接 |
| --- | --- | --- |
| 工具说明 | 截断到 4096 字符 | 不截断（`CLAUDE_CODE_MAX_MCP_DESCRIPTION_LENGTH`，需要 CLI 2.1.280） |
| 工具结果 | 超过 5 万字符或 2.5 万 token 时存成 Agent 本机文件，模型读不到 | 每个工具声明 `anthropic/maxResultSizeChars` 为 CLI 允许的最大值 50 万字符，含图片的结果另放宽 `MAX_MCP_OUTPUT_TOKENS` |
| 超过 50 万字符的结果 | 同上 | 用新 CLI 从文本记录恢复，`bridge_restore_reason` 为 `large_result` |
| 失败的工具结果 | 超过 1 万字符时剪掉中段 | 作为普通结果完整发送，开头注明调用失败 |

带工具的请求在调用方 `system` 之后附加一段英文说明：CLI 描述的工作目录、平台等是中转主机，应当忽略；工具在用户机器上执行，须用注册的全名调用。所有桥接 CLI 共用一个空工作目录（运行时关闭时删除），因为 CLI 会把目录写在对话之前，每个会话用不同目录会使缓存失效。以 `/` 开头的提问前加一个空格，否则 `/compact`、`/help` 等会被 CLI 当作自己的命令执行。

### Messages 文件与视频输入

文件和视频只在原生 `/v1/messages` 路径接入，覆盖首轮、历史、工具结果和孤立回合恢复。2026-12-17 起，存活会话的工具结果附件在续接准入时转换，转换失败时请求带「未应用」回执拒绝，存活会话不受影响，Gateway 据此保留续接租约，客户端修正结果后可以重试；此前转换发生在结果投递之后，失败会结束会话，重试同一批结果只能得到 409。Gateway 按明确的「未应用」回执释放租约（不再限于部分错误码）需要同时更新 Gateway；旧 Gateway 仅对 `invalid_attachment`、`converter_unavailable`、`converter_busy` 保留租约。支持 UTF-8 文本/代码、PDF、DOC/DOCX、XLS/XLSX、PPT/PPTX、MP4/MOV/WebM。PDF 以 `document` 输入，工具返回的 PDF 需要页图和文字时默认使用内嵌 PDFium。Office 默认提取正文、表格或幻灯片内容，也可配置 LibreOffice 转 PDF。视频通过 FFmpeg 采样画面并由本地 whisper.cpp 转录音轨。完整请求示例、本地 YAML、限额与未验收范围见 [附件说明](../attachments/README.md)。这不代表 OpenAI Chat/Responses 兼容层或原版客户端 UI 已开放这些格式。

### Messages 图片输入

`/v1/messages` 接受 user 消息及 `tool_result.content` 中的 `image` 块，来源必须为 `{"type":"base64","media_type":"image/png","data":"..."}`，媒体类型支持 JPEG、PNG、GIF、WebP。编码必须有效且非空；实际图片格式、尺寸和模型可接受性由 CLI/上游校验。图片沿用整个原生请求 32 MiB 上限，不额外落盘，也不进入日志。URL 来源明确返回 400，Agent 不抓取调用方提供的地址。

有图的新会话通过 `--input-format stream-json` 发送包含原生 image 块的 user 信封；单条提问保留文本和图片的原始顺序，完整历史及孤立工具回合恢复保留图片编号与对应图像。存活会话的图片工具结果转换为 MCP image 内容（`data`、`mimeType`），文本、图片顺序和 `is_error` 保留。纯图片工具结果也支持。纯文本请求保持原有 CLI 输入方式。OpenAI Chat/Responses 兼容层的图片限制仍按前两节执行。

输入形状依据 [Claude 官方结构化输入文档](https://code.claude.com/docs/en/agent-sdk/streaming-vs-single-mode)。也核对了 [CLIProxyAPI 的图片及工具结果转换](https://github.com/router-for-me/CLIProxyAPI/blob/01b24f1f95dc9b309765212c52b25b25e005ff01/internal/translator/claude/openai/chat-completions/claude_openai_request.go#L496)：参考其保留结构化图片内容的方式；该项目的 [Claude 执行器](https://github.com/router-for-me/CLIProxyAPI/blob/01b24f1f95dc9b309765212c52b25b25e005ff01/internal/runtime/executor/claude_executor_execute.go#L19) 直接访问 Anthropic HTTP API，本运行时继续由本机 CLI 管理订阅登录与推理。

图片支持需要更新并重启承载该 Claude 运行时的 Agent；Gateway 的现有原生 Messages 隧道无需修改。默认测试覆盖跨两个 Gateway 的 mTLS 首轮、JSON/SSE 工具续接、历史图片、工具返回图片与历史完整性。真实 CLI 看图测试为 `AISW_CLAUDE_LIVE_TEST=1 go test ./service/aiServeWeaveAgent/claudecode -run '^TestLiveMessagesImages$' -count=1 -timeout=180s -v`，可用 `AISW_CLAUDE_MODEL` 选择模型；此前图片专项验证时缺少可用订阅登录，真实图片理解仍未验收。

Gateway 与 Agent 不设置固定的输出 token 上限，客户端指定的数值原样传给 CLI 的 `CLAUDE_CODE_MAX_OUTPUT_TOKENS`；实际可用上限由 CLI、模型和账户能力决定。请求大小、响应大小与执行超时等资源边界仍然生效。此行为需要同时更新 Gateway 并重启 Agent。

## 思考内容

### Claude 5.6

[Claude Code 2.1.354](https://code.claude.com/docs/en/changelog) 起支持 `claude-opus-5-6` 和 `claude-sonnet-5-6`。升级服务账户使用的 CLI 和 Agent，再升级 Gateway。模型仍以登录账户实际发现的目录为准。

原生 Messages 可省略 `thinking` 或指定 `{"type":"adaptive"}`。Agent 转发带签名的空思考块和 `redacted_thinking`。续接时保留此前的系统提示、工具定义、顺序及历史消息，追加工具结果。编辑已签名的历史可能触发上游 `thinking_signature` 拒绝。切换模型或修改历史时建议开启新对话。

兼容桥接由 CLI 保存思考历史。5.6 不设置固定预算，也不关闭自适应思考。显式请求思考时要求 CLI 返回摘要，未指定档位时沿用模型默认。支持 `low / medium / high / xhigh / max`。不支持关闭思考、手动预算、采样参数、强制工具和 assistant 预填。桥接仍只支持自动选工具。

### 其他模型的兼容桥接

原生直通与带安全上下文的请求保留原始思考配置和历史，由上游校验及执行。

请求要求思考时，Agent 以 `MAX_THINKING_TOKENS=<预算>` 启动 CLI，并加 `--thinking-display summarized`，让默认省略思考文本的新模型也给出可读文本；否则保持 `MAX_THINKING_TOKENS=0`。`--thinking-display` 需要较新的 Claude Code（本机 `2.1.311` 已有该参数），旧版本只会在请求要求思考时因参数不识别而失败。

- **原生 Messages**：Agent 只接受 `thinking: {"type":"disabled"}` 或 `{"type":"enabled","budget_tokens":N}`（1024 ≤ N < `max_tokens`，且不带 `temperature`）。Gateway 先把客户端的 `thinking` 当作提示改写成这种形式：`adaptive` 按 `output_config.effort` 换算固定预算（`low` 2048、`medium` 8192、`high` 16384、`xhigh`/`max` 32768，未给或无法识别时取 8192）。这是降级而非原生 adaptive：CLI 以 `CLAUDE_CODE_DISABLE_ADAPTIVE_THINKING=1` 和固定的 `MAX_THINKING_TOKENS` 运行，模型不再按请求自行决定思考深度；直接发给 Agent 的 `adaptive` 仍返回 400。Claude Code 附带的 `context_management`、`cache_control`、`defer_loading` 工具与对话中途的 `role:"system"` 轮次同样由 Gateway 先整形再转发（见 [Gateway STATUS「Claude Code 原生 Messages」](../../aiServeWeaveGateway/STATUS.md#claude-code-原生-messages)），Agent 本身仍严格拒绝它们，放不进 `max_tokens` 的预算收敛到 `max_tokens - 1`，带 `temperature`、关闭思考或 `max_tokens` ≤ 1024 时去掉该字段；只有格式错误的对象返回 400。开启后，CLI 的 `thinking`（含签名）与 `redacted_thinking` 块按原索引原样转发。
- **Chat**：`reasoning_effort` 换算为思考预算（`none` 为关闭），同样按上面的规则收敛或丢弃；`thinking_delta` 渲染为 `reasoning_content`，签名与 redacted 块没有 Chat 形式，不输出。
- **Responses**：`reasoning` 对象按同样规则转换；思考渲染为 `reasoning` 输出项。

思考历史始终由保留的 CLI 自己持有。客户端回传的 `thinking` / `redacted_thinking` 块（只允许出现在 assistant 回合）以及 Chat 的 `reasoning_content` 被接受后即丢弃：不进入新会话的文本记录，也不参与续接的历史比对，所以回传与否都能续接。未要求思考时，部分新模型仍会生成内部思考块，这些块照旧不对外输出，文本与工具块的公开索引重新连续编号。

Anthropic 的 usage 不单独报告思考 token，思考计入 `output_tokens`。以上行为只有离线测试覆盖，尚未用真实 CLI 验收开启思考的回合。

## 停止序列

本节描述兼容桥接路径；原生直通与带安全上下文的请求由上游处理原始停止序列。

CLI 没有停止序列选项，`stop_sequences` 由桥接在 CLI 流出的文本上模拟（`messages_stop.go`），最多 16 个、每个 1–256 字节。可能是某个序列开头的文本尾部先暂扣，因此跨增量拆开的序列也能识别，序列本身及其之后的内容从不放出。命中时放出命中位置之前的文本并关闭该文本块，回合以 `stop_reason: "stop_sequence"` 和 `stop_sequence` 结束，与 Messages API 一致；随后停止 CLI，会话不保留。只匹配文本块，思考与工具参数不参与。

- `usage.output_tokens` 取 CLI 在该消息结束时报告的值，包含 CLI 越过停止序列后多生成的部分，即实际消耗。
- 命中之后 CLI 若开始工具调用，立即结束回合且不登记该调用（API 本不会产生它），此时没有 CLI 的输出用量可报告。
- Claude Code auto 模式的安全判断请求依赖此功能：它带 `stop_sequences: ["</severity>"]`，不支持时判断失败，Bash 等需要判断的操作会被拦下并提示 "temporarily unavailable"。

Chat Completions 的 `stop` 仍明确返回 400，未接入此模拟。此行为只有离线测试覆盖（含伪造 CLI 的端到端用例），需同时更新 Agent；尚未用真实 CLI 验收。

同名同参并行工具通过 MCP 回调中的 `_meta["claudecode/toolUseId"]` 匹配 CLI 事件的原始 ID，并同时核对名称和规范化参数。对外继续使用独立的 `toolu_aisw_` ID。缺少回调 ID 时仅允许唯一匹配，无法消歧时拒绝，绝不按回调顺序分配结果。MCP 回调与 CLI 输出是两条独立的流，Agent 按客户端接收的速度读取 CLI 输出，回调可能比对应的模型事件早到任意时长。2026-12-17 起，10 秒等待只计 Agent 已追上 CLI 输出的时间（阻塞等待 CLI 新输出、已写出的行都已处理），等待客户端接收事件的时间不计，因此客户端或网络较慢时不会误拒；追上后仍满 10 秒未匹配才拒绝，会话结束时立即拒绝。匹配后的工具等待时限仍为 1 小时。桥接 MCP 服务按 [MCP 生命周期](https://modelcontextprotocol.io/specification/2025-11-25/basic/lifecycle#version-negotiation) 协商协议版本：CLI 请求 `2025-11-25`、`2025-06-18` 或 `2025-03-26` 时原样返回，其他版本返回 `2025-11-25`。工具仅在调用方执行；Agent 临时目录内无用户项目，内建执行工具、hooks、memory、浏览器与其他 MCP 均关闭。

## 终止原因与故障排查

以下常驻 CLI 和 409 续接说明适用于兼容桥接（MCP）路径；原生直通与带安全上下文的请求每轮独立，不使用该续接绑定。

CLI 返回的 `max_tokens`、`stop_sequence`、`refusal` 和 `model_context_window_exceeded` 作为终止响应传给客户端，保留原始 `stop_reason` 与已生成内容；收到完整 `message_stop` 后停止该 CLI，避免 CLI 的自动恢复续写越过调用方的输出边界。`tool_use` 仍保留原进程等待工具结果。自然结束 `end_turn` 继续校验 CLI 最终成功结果；不保留的 CLI 还校验退出状态。`auth_status`、`tool_progress`、`tool_use_summary`、`prompt_suggestion` 与非初始化 `system` 生命周期通知在结果前后均只由本机消费，不进入公开回复；成功结果后的额度通知也不推翻已完成的结果。结果前的额度拒绝仍参与失败分类。通知不能替代模型回复或成功结果；没有新提问时，成功结果之后新的初始化、额外模型输出、重复结果和 `conversation_reset` 仍明确拒绝，不能把语义变化当成普通通知忽略。`keep_alive` 同样只是通知。

2026-11-18 起，对 CLI 不认识的内容，原生回合与兼容桥接回合分开处理：

- **原生回合**：新版 CLI 新增的顶层事件类型直接跳过（结果之前或之后都一样），回合结束日志记下跳过的数量 `ignored_cli_events`。原生回合的模型输出只经 `stream_event` 到达，其顺序仍照常校验，所以这些事件不含调用方需要的内容。`stream_event` 中不认识的事件类型、增量类型与停止原因原样转发，与 Messages API 的约定一致：API 可能新增事件，由客户端跳过不认识的。不认识的停止原因按终止原因处理，转发后停止 CLI。仍会让回合失败的有：`conversation_reset`、`control_request`（会等待答复），以及流中的 `error` 事件。
- **兼容桥接回合**：继续拒绝一切未知内容，因为它要自行重建回复内容。事件分类参考 [Agent SDK 类型](https://code.claude.com/docs/en/agent-sdk/typescript)。

CLI 设置或启动失败、非法流、失败结果、工具隔离失败、异常退出和缺少结果均按 `upstream_error` 报告（响应开始前 HTTP 502，SSE 已开始时发送错误事件）。能力拒绝仍保留客户端恢复分类，超时仍为 504。

失败时 Agent 记录 `Claude Messages round failed`，包含 `runtime_id` 和固定的 `reason` 分类（如 `cli_protocol`、`cli_result`、`cli_exit`、`missing_result`、`unsafe_tools`）；CLI 事件解析器拒绝时额外记录 `cli_event_line` 与固定的 `cli_event_error`（如 `unsupported_stop_reason`、`ambiguous_tool_call`）。CLI 写过标准错误时，记录其最后 8 KiB 归入的固定分类 `cli_stderr`（如 `login_required`、`unknown_option`、`config_invalid`、`disk_full`、`out_of_memory`，无法识别时为 `other`）。CLI 拒绝启动时，记录它给出的 `startup_failure_reason`，字段为 `cli_startup_failure`（如 `proxy_invalid`、`config_file_invalid`）；为此每个 CLI 进程都带 `CLAUDE_CODE_STARTUP_FAILURE_RESULTS=1`。已观察到的失败即使遇到调用方断开，也会记录分类。这些字段不包含消息内容、工具参数、CLI 原始输出或任意错误文本。公开错误仍隐去底层细节。

同一账户的多个 CLI 进程共用一份登录，而刷新令牌只能使用一次，并发刷新时会有进程失败（[官方 issue #24317](https://github.com/anthropics/claude-code/issues/24317)，[错误说明](https://code.claude.com/docs/en/errors)）。2026-11-18 起有两项处理：

- CLI 报告「另一个进程正在刷新登录」（`another Claude Code process is refreshing it`，出现在合成错误消息或错误结果中）时，记为 `reason=login_refresh_busy`，按可重试的 `backpressure` 报告，Gateway 在首个事件之前换下一个候选。以前这种情况记为 `cli_result`，以 502 应答并计入熔断。只匹配 CLI 自己的错误（带 `error` 字段的合成消息或错误结果），不匹配模型输出。
- 推理请求被取消（客户端断开、超时、会话回收、运行时关闭）时，先向 CLI 进程组发送 SIGTERM，2 秒后再发 SIGKILL，让正在刷新登录的进程有机会保存新令牌，不至于留下已作废的旧令牌。Claude Code 2.1.326 收到 SIGTERM 后约 0.55 秒退出。回合正常结束（包括工具回合的终止）与隔离失败仍立即终止：此时 CLI 已经空闲，或者必须立刻停止；而终止事件要等进程退出后才发给客户端，改成 SIGTERM 会让每个工具回合慢半秒。
- 每个 CLI 进程都带 `CLAUDE_CODE_OAUTH_401_WAIT_MS=30000`：访问令牌刚被另一个进程轮换、请求收到 401 时，CLI 在凭据存储中等待新令牌，而不是直接失败。这个变量不在官方文档中，是从 Claude Code `2.1.326` 的程序里确认的；不认识它的 CLI 行为不变。登录确实过期时，每个请求最多多等 30 秒。尚未在真实并发刷新中验收。

2026-11-11 起，`unsafe_tools` 同样附带事件行号，并区分 `unexpected_local_tool`（CLI 初始化注册了不允许的本机工具）、`undeclared_upstream_tool`（原生回合中返回未声明的本机 CLI 工具名；桥接回合中返回 CLI 自己注册过的未声明名称如 `EndConversation`，或尚未收到 CLI 的 init）和 `missing_upstream_tool_id`（工具调用缺少 ID）。

2026-12-17 起，桥接回合中模型调用本回合未声明、且 CLI 未注册的工具时不再中止整轮：CLI 只注册已声明的桥接工具（`--tools ""`、`--strict-mcp-config`、`--allowedTools` 仅含已声明工具，并在 init 时校验），无法执行这类调用，会以错误结果答复模型并再次采样。Agent 不把该调用转发给客户端；若它是这条消息中唯一的工具调用，CLI 的下一次采样接续同一条公开消息（不再发送 `message_start`，内容块序号连续），各次采样的 `input_tokens`、`output_tokens`、`cache_read_input_tokens`、`cache_creation_input_tokens` 及 `cache_creation` 细分相加后写入最终的 `message_delta`；同一消息中还有已声明的调用时，回合照常在工具调用处结束。回合结束日志记录 `bridge_hidden_tool_calls`、`bridge_hidden_tool_kind` 与 `bridge_hidden_tool_in_history`（取值同下），指标 `MetricClaudeBridgeEvents` 计入 `event="hidden_tool_call"`。CLI 未再采样就结束时，回合仍按 `cli_result` 失败。

`undeclared_upstream_tool` 另记录两个不含工具名的字段：`cli_event_tool_kind` 取 `bridge`（带 `mcp__aisw_bridge__` 前缀，但本次请求未声明去掉前缀后的名称）、`other_mcp`（其他 `mcp__` 前缀）、`declared_bare`（已声明工具的原名，未加桥接前缀）、`official`（Claude Code 内置工具名，如 `Read`、`ToolSearch`）、`end_conversation` 或 `unknown`；`cli_event_tool_in_history` 表示请求历史中助手的 `tool_use` 是否调用过同一工具（去掉桥接前缀并按别名比较）。三类拒绝继续保留。`unsafe_tools` 以固定消息 `runtime.ClaudeUnsafeTools` 的 `upstream_error` 交给 Gateway，Gateway 返回 502 `api_error`，错误码 `unsafe_tool_call`，说明为 "the model called a tool this request did not declare, so the turn was stopped"，`dispatch failed` 日志带 `reason=unsafe_tools`；其他后端失败仍按上段规则处理。查看运行中 Agent 的实际 `-log-file`；旧手动运行的 `/tmp` 日志可能已停止更新，不能与后来启动的 LaunchAgent 混用。

进入生成回合之前拒绝请求时，Agent 另记录 `Claude Messages request rejected`，带 `runtime_id`、错误码和固定的 `reason`。续接历史、配置、归属、忙碌状态、结果数量、额外内容、重复结果及已消费结果分别分类；配置不匹配另带 `config_changes`，只列出 `system`、`tools`、`max_tokens`、`api_version` 等变更字段名，不含值、哈希或身份凭据。`invalid_config` 是运行时错误分类，并不特指 YAML 配置错误。入口拒绝的公开错误也携带本地运行时 ID，便于关联 Gateway 日志。此诊断需更新并重启 Agent，Gateway 无需修改。

原生回合的结束日志记录进程启动、CLI 就绪、首个事件、完成与退出等阶段，以及进程 CPU 和内存。离线基准见 `TestCLIStartupBenchmark`。

Agent 的生产 Messages 入口为每个已接纳回合记录 INFO 级 `Claude Messages round started` 和 `Claude Messages round finished`，共同携带本地随机 `round_id`、`runtime_id` 与 `message_path`。`native_safeguards` 表示本轮进入带安全上下文的原生路径，`native` 表示未带 `safeguards` 的原生直通，`mcp_bridge` 表示兼容桥接。结束日志包含 `outcome`（`completed` / `failed` / `canceled`）与 `safeguard_status`：`available`、`unsupported`、`unavailable`、`missing`（未收到对应结果）、`unknown`（未来状态）、`invalid`（结果形状异常）、`mixed`（同轮出现不同状态）；`native` 与 `mcp_bridge` 为 `not_requested`。只观察已投递结果，不改写判定或将 `available` 等同于工具已获准；不记录提示词、历史、工具参数、工具 ID、判定原因或凭据。客户端设为 `1` 后应结合这两个字段检查实际路径及上游支持状态。新增日志需更新并重启 Agent，Gateway 无需修改。

手动用 `go run` 启动时，日志默认写到终端，不会自动生成部署脚本使用的 `agent.log`。可用 `go run . -config /绝对路径/agent.yaml -log-file /绝对路径/agent.log` 留存日志，再查 `Claude Messages request rejected` 和 `Claude Messages round failed`。对齐日志时使用时间戳自身的 UTC 偏移，例如 Agent 的 `21:03+09:00` 与 Gateway 的 `12:03Z` 是同一时刻。

客户端的 `native Messages stream failed` 只能说明流已开始后失败，不能据此区分协议、进程或上游问题。流开始后响应已是 200，Gateway 的访问日志与请求检索都记为成功，失败原因只在 Gateway 的 WARN 日志 `native Messages relay failed` 中：`reason` 为发给客户端的错误文案，`last_event` 为失败时最后解析的事件类型（如 `message_delta` 表示该事件本身被拒绝），`error` 为隧道或 Agent 一侧的服务端错误（Gateway 自己拒绝事件时没有该字段），另带 `request_id`（与响应头 `X-Request-Id` 相同）、`node_id`、`runtime_id`、`received` 与 `stream`；客户端主动断开（如 Claude Code 中按 Esc）只记为 DEBUG。已透传的上游错误记为 `native Messages upstream error passed through`，不会再记 relay failed。工具结果已经投递或应用情况不确定时，Gateway 会消费本轮续接，重试同一批工具结果可能返回 409 `Messages continuation unavailable`；这个错误与前一次流失败需要分开判断。排查时按同一时区对齐 Agent 与 Gateway 日志，并结合请求 ID、运行时和上述错误分类定位；新建会话可以避开旧续接，但不能修复原始流故障。

### 订阅请求的关联日志

通过隧道调用 Messages 时，Agent 使用 Gateway 下发的 `request_id`。回合开始、结束和失败记录还带有 `round_id`、实际 `model` 和 `message_path`。同一时刻可能有多次并发调用，按 ID 区分。可在 Agent 主机用下列命令筛选 JSON 日志。

```bash
jq -c --arg id '替换为响应头 X-Request-Id 的值' 'select(.request_id == $id)' agent.log
```

- `Claude Messages request rejected` 保留原来的 `reason`。请求经过隐私过滤被拒时另记 `filter_reason`，不记录实际字段值或客户端目录。
- `reason=capability_rejected` 会记录 `rejection` 和 `status`。若为 `context_management`，`context_management_provided` 表示进入 Agent 的原生文档是否已带该字段，不能据此推断 CLI 最终发送的完整内容。
- `reason=temporary_rate_limit` 表示本轮遭到限流，CLI 没有提供可用的未来重置时间。`reason=upstream_rate_limit` 表示上游提供了未来重置时间。`limit_source` 区分 `rate_limit_event`、`assistant_rate_limit`、`result_status` 和 `stream_error`。同一已识别窗口再次拒绝但省略重置时间时保留此前的重置时间，`limit_window` 未识别时记为 `unknown`。`resets_at` 使用 UTC。旧版的 `quota_exhausted` 可能包括临时限流。
- Agent 在启动 CLI 前拒绝请求时，`quota_backoff` 表示临时退避，`quota_reset` 表示等待上游重置，`quota_spent` 表示相关用量窗口已达 100%。`retry_after_ms` 为本次建议等待的毫秒数。限流策略见[额度耗尽与限流](../README.md#额度耗尽与限流)。
- 原生订阅的上游认证、权限、过载和超时分别记录 `subscription_authentication_failed`、`subscription_permission_denied`、`upstream_overloaded`、`upstream_timeout`。先检查 `status` 和 `reason`，再查 Gateway 同一请求的 `response_stage`。订阅登录或模型暂停沿用原规则。上游的拒绝正文、工具参数与本地路径不进入这些诊断字段。

## 生命周期与限额

以下等待工具、历史恢复、原节点绑定及每回合 64 个 ID 限制适用于兼容桥接（MCP）路径。原生直通与带安全上下文的请求共用运行时并发名额和请求/响应大小限制，每轮结束回收 CLI。

每个运行时的 CLI 会话并发默认值和上限均为 8。Go 适配器的 `runtime.Config.MaxConcurrent` 设为 1～7 可调低该运行时的上限。推理和后台检查共同受登录目录的 8 个名额限制。等待调用方送回工具结果最多 1 小时，CLI 生成阶段无输出最多 10 分钟（与 CLI 自身的 API 请求超时一致；CLI 每输出一行即重新计时，持续输出的长回合不受限），会话总寿命 24 小时；超时的会话被回收后，其续接按孤立回合从文本记录恢复。运行时或共享登录目录的名额已满时，先回收等待下一个提问最久的 CLI（同一登录下的任一运行时），没有时再回收本运行时等待工具结果最久的一个会话来开启新会话（它之后的续接同样从文本记录恢复），没有可用名额时答复会话已满。消息、工具定义、内容块和停止序列受请求大小约束。Agent 与 Gateway 对桥接单回合均限制 64 个工具调用，第 65 个调用触发 `tool_round_limit`。隧道请求最多 32 MiB，原生回合的最终 CLI 设置文件最多 2 MiB，CLI 单行最多 256 MiB（仅防范进程异常）；Gateway 侧单次响应最多 64 MiB、续接每回合最多 64 个工具调用。流式事件逐条传递，使用同步背压。

心跳按运行时报告 `starting`、`generating`、`waiting_tool`、`closing`、`reclaimable` 和 `available`。可回收数是等待工具的子集，可用名额已扣除该登录目录下的其他进程和后台检查；等待下一个提问的 CLI 会立即让出名额，按可用计算，不计入其他状态。采样遇到锁竞争时省略本轮。Gateway 只参考这些数据排序。会话已满时新请求可尝试其他候选，订阅 Claude 限流后本次请求停止派发。

`agent_claude_cli_sessions` 按状态记录名额。`agent_claude_bridge_events_total` 记录新建、续接、追问复用、恢复、混合重建、淘汰与容量拒绝。`agent_claude_bridge_phase_seconds` 记录进程启动、首行输出、MCP 初始化、首个公开事件、工具等待、投递和回合时长。阶段随路径而异。日志按 `request_id` 关联 `bridge_mode` 和各阶段的毫秒数，不记录登录摘要、历史、参数或工具结果。在新 CLI 中恢复的回合另记 `bridge_restore_reason`：`history_mismatch`、`tools_changed`、`beta_features`、`user_text`（附带用户文本）、`large_result`（结果超过 CLI 上限）或 `session_gone`（原会话已不存在），并按 `restore_<原因>` 计入事件计数。原因为 `history_mismatch` 时附带 `bridge_history_diff`、`bridge_history_diff_turn`（从 0 起第一个不同的回合）、`bridge_history_turns_expected` 与 `bridge_history_turns_received`。续接因其他原因被拒绝而历史也不同时，`Claude Messages request rejected` 同样附带不带前缀的这组字段。

每个桥接回合另记上游报告的用量，含未对外展示的采样：`bridge_samplings`（采样次数）、`bridge_input_tokens`、`bridge_cache_read_tokens`、`bridge_cache_write_tokens`、`bridge_cache_write_1h_tokens`（写入中 1 小时有效的部分）和 `bridge_output_tokens`。上游没有给出的字段省略，不估算。缓存命中率为 `bridge_cache_read_tokens` 除以前三项输入（普通输入、缓存读取、缓存写入）之和。

`history_diff` 只含固定分类：位置 `last_assistant`（请求工具的那条 CLI 回复）或 `earlier`，加字段 `role`、`block_count`、`block_type`、`text`、`text_whitespace`（仅首尾空白不同）、`tool_id`、`tool_name`、`tool_input`、`tool_result_id`、`tool_result_content`、`tool_result_error`、`content`、`other`；`tool_input` 另附具体类别：`tool_input_added`、`tool_input_removed`（字段增减）、`tool_input_type`（类型变化）、`tool_input_whitespace`（仅空白不同）或 `tool_input_value`；另有 `message_count_fewer`、`message_count_more`，以及末尾对齐后最近回合仍一致时的 `suffix_aligned`（通常说明客户端删除或压缩了较早回合）。比较前与历史校验相同地忽略思考块、统一工具参数写法并合并 Chat 文本。统一写法用于抵消客户端解析后重新序列化的影响：数字写法（`1.0` 与 `1`）、按 schema 声明类型转换的标量（`"42"` 与 `42`）、省略的可选 null 和默认值视为相同，其他差异都算改动。会话只保留每个字段 8 字节摘要，不保留也不记录内容。

Redis 原子保存工具 ID 的完整集合、租户/Key、公共模型及原节点/runtime/实际模型，TTL 1 小时（与 Agent 等待工具的时限一致），不保存消息或工具结果；续接成功后保留已使用标记 24 小时。每次续接重新认证，限流后不换节点、不自动重试；已应用或结果不确定的工具结果不可重放。Agent 另外在本地记住已投递的工具 ID 24 小时（最多 8192 个，超出丢弃最早的），会话结束后重放同一批已投递的结果仍被拒绝（孤立回合的恢复不属于投递，见下文）。HTTP 断开取消未完成回合；正常完成的工具回合保留进程等待下一请求。Agent 关闭、会话超时及 CLI 退出会清理进程组、MCP 监听和临时文件。

Agent 按最近一轮实际公开的 `tool_use` ID 集合校验结果数量和归属。`pending` 邮箱可暂时保留已投递、但尚待迟到 MCP 回调取走的旧结果；这些旧邮箱不计入新一轮待决工具数量，也不会因开始新一轮而被清空。连续多轮与迟到回调已有跨两个 Gateway、真实 mTLS 隧道和模拟 CLI 的回归覆盖；原来按全部邮箱数量检查会产生的 `continuation_tool_count_mismatch` 已在本地复现并修复，真实长任务仍需更新 Agent 后验收。

`anthropic-beta` 按功能集合比较，顺序、逗号旁空格及重复项不影响续接；[官方 beta 文档](https://platform.claude.com/docs/en/api/beta-headers#multiple-beta-features)支持逗号列表与重复请求头。实际增加或删除功能时，只有归属、本轮完整工具 ID 集合以及其他会话配置均匹配，才会终止旧 CLI，使用新 beta 设置开启新 CLI，并从包含已执行工具结果的完整记录恢复；不会把这些结果同时投递给旧 CLI。恢复采用与孤立回合相同的文本记录及媒体输入方式，效果可能略逊于保留原进程。API 版本变化及其他配置不匹配仍明确拒绝，不会把新协议设置静默应用到旧进程。

2026-12-29 起，工具列表变化（增减、改定义或调整顺序）同样改为恢复。DeepSeek Harness 会在工具调用与结果之间增减工具，而运行中的 CLI 只认启动时的列表。归属、本轮完整工具 ID 集合（均未投递）及其余配置都匹配时，终止旧 CLI，用本次的工具列表开启新 CLI，并从完整记录恢复。`system`、`max_tokens` 等其他配置变化仍拒绝。此前返回 400 `continuation_config_mismatch`。

2026-12-18 起，历史不匹配也改为恢复：归属、本轮完整工具 ID 集合（均未投递）及 beta 以外的会话配置都匹配，只有此前的历史与原会话不同（例如客户端压缩、裁剪或改写了较早回合）时，终止旧 CLI，按调用方本次发送的完整记录开启新 CLI，`bridge_mode` 为 `restored`（附带用户文本时为 `rebuilt`）。结果绝不投递给旧 CLI，新进程只看到调用方的版本。此前返回 400 `continuation_history_mismatch`，小型客户端收到后会整段重来。

工具结果后可以附加一段或多段用户文本。所有结果必须排在文本前。Agent 校验原会话、调用方、配置和本机登录摘要（历史不同按上文从调用方记录重建），预检完整记录可输入后才替换旧进程。新 CLI 推理前复核登录，登录无法确认时停止。结果只进入新进程的记录，既不发给旧进程，也不把用户文本拼入工具结果。没有可验证原会话时不能混合恢复。预检发现纯文本输入过大时返回 413，保留原进程。

限流时，Gateway 只在本地未派发或 Agent 明确回报工具结果未应用时释放租约。收到已应用回执或无法确认投递状态时消费租约。先升级 Gateway，再升级 Agent，旧 Agent 在限流时没有投递回执。

### 追问复用 CLI

带工具且没有 `stop_sequences` 的桥接会话，在 `end_turn` 回答后保留 CLI，最多等 15 分钟。下一个请求满足以下条件时交给同一个 CLI，`bridge_mode` 为 `reused`，`bridge_idle_ms` 为等待时长：

- 租户、Key 与会话配置（`system`、`tools`、`max_tokens`、思考等）不变；
- 历史与 CLI 持有的一致，之后只追加了用户提问；
- 本机登录未变，账号与模型未被暂停。

模型因此保留自己的思考与工具记录，上游缓存沿用整个前缀。不满足时照常开启新 CLI，不报错。若空闲 CLI 持有的正是同一对话，日志记录 `bridge_reuse_miss`：`config`（另附 `bridge_config_changes`）、`history`（附历史差异字段）、`login` 或 `session_gone`。新提问的附件转换失败时，该 CLI 继续保留。

空闲的 CLI 不占用名额：新请求或后台检查需要时立即回收。无工具的请求（标题、摘要等）、停止序列、`max_tokens` 等终止原因和原生回合不保留 CLI。Chat 与 Responses 的历史由 Gateway 折叠为一段文本，追问时历史不一致，因此不会复用。

### 续接失败的处理

- 仅有工具结果的孤立回合（Gateway 租约已过期，或 Agent 重启、会话超时、CLI 已退出，没有任何会话还持有这些工具 ID，且这些 ID 未投递过）：不再返回 409，而是开启新会话恢复。新会话把完整历史连同最后的工具结果渲染成文本记录，提示 CLI 从这些结果继续任务、不要重复这些调用；工具已在调用方执行，不会重复执行。新会话看到的是文本记录而不是原进程上下文，效果可能略逊于原会话。租约仍有效时请求回到原节点恢复；租约已过期时按新会话调度到任一节点。恢复不触及存活的 CLI，因此不记录状态：与无状态的 Messages API 一样，以同一批孤立结果结尾的请求可以重复发送——回合失败后的重试，或客户端并发的旁路请求（Claude Code 会复用同一段历史）——各自开启新会话，不会被当作重放拒绝。
- 已消费（重放）或被并发认领：返回 409 `continuation_unavailable`。
- 会话还在，但工具结果 ID、归属，或工具列表与 beta 以外的配置不匹配：返回 400，租约保留，客户端修正后可以重试。
- 仅 beta 功能集合、工具列表或历史变化，其余匹配：按上述方式在原节点重建 CLI 并恢复，Gateway 无需修改。
- 节点失联：返回 503，租约同样被消费。

2026-12-17 起，桥接不再设置 `DISABLE_PROMPT_CACHING=1`，保留 CLI 默认的提示缓存。常驻 CLI 每个工具回合都会重发完整上下文，缓存标记让上游复用这段前缀。调用方请求中的 `cache_control` 仍由 Gateway 去掉，缓存断点由 CLI 按自己的提示布局放置。以下可选测试用隔离目录、测试密钥和本机 HTTP 上游运行已安装的 CLI，检查桥接发出的请求带有缓存标记。该测试无法测量实际缓存命中、费用或订阅额度消耗，真实订阅下的命中率尚未验收，部署后可用上文的 `bridge_*_tokens` 日志字段计算。

```sh
AISW_CLAUDE_CONTRACT_TEST=1 go test ./service/aiServeWeaveAgent/claudecode -run '^TestBridge.*CLIContract$' -count=1
```

## 验证

默认测试使用离线事件和注入时钟，不访问真实模型或 Redis：

```bash
go test ./service/aiServeWeaveAgent/claudecode ./service/aiServeWeaveGateway/messagesession ./common/tunnelwire
```

安装了真实 CLI 时，可执行回环模拟 API 契约测试，不使用订阅认证或模型额度。覆盖原始字段一致性、8 轮请求与客户端压缩历史、Agent 用户级 `CLAUDE.md` 隔离，以及原版客户端直连/经 Agent 的 12 次工具读取和最终结果校验：

```bash
AISW_CLAUDE_CONTRACT_TEST=1 go test ./service/aiServeWeaveAgent/claudecode -run '^TestNativeCLI.*Contract$' -v -count=1 -timeout=180s
```

在客户电脑上验证现有远端 Gateway/Agent 链路，读取客户端环境或当前 `CLAUDE_CONFIG_DIR/settings.json`（默认 `~/.claude/settings.json`）里的 Base URL、调用方 Key 和模型，不要求客户电脑有订阅登录：

```bash
AISW_CLAUDE_GATEWAY_TEST=1 go test ./service/aiServeWeaveAgent/claudecode -run '^TestLiveSafeguardsGateway$' -v -count=1 -timeout=10m
```

可用 `AISW_CLAUDE_GATEWAY_URL`、`AISW_CLAUDE_MODEL` 显式选择端点和模型；不在命令行打印 Key。测试通过本机回环观察代理统计原生请求与上游状态，正文和认证头原样发送至选定 Gateway，SSE 即时转发。它验证真实远端链路，不能代替在 Agent 主机直接使用 CLI 的基线。

在 Agent 主机运行同一长工具链的直连/本机 Agent 对照，使用该系统账户的 `claude.ai` 登录，不导出 token：

```bash
AISW_CLAUDE_LIVE_TEST=1 AISW_CLAUDE_MODEL=claude-opus-5-5 go test ./service/aiServeWeaveAgent/claudecode -run '^TestLiveSafeguardsDirectComparison$' -v -count=1 -timeout=20m
```

上述真实测试会消耗服务端订阅额度；只使用回环 MCP 返回随机测试文本，不读写项目或执行命令。校验任务完成且至少 12 轮带原生请求及 `available` 结果，同时统计其他固定状态；重试等额外请求不等于任务轮数。不作为模型智力评分，也不代替自动压缩及实际编程任务的对照验收。直连测试的登录前提适用于 Agent 主机，不适用于仅持调用方 Key 的客户电脑；不能用客户机的认证类型判断远端 Agent 是否已登录。当前执行证据见[验收记录](../../../docs/acceptance/claude-native-preservation-2026-11-05/README.md)。

真实模型发现测试仅查询本机 CLI，不执行推理：

```bash
AISW_CLAUDE_LIVE_TEST=1 go test ./service/aiServeWeaveAgent/claudecode -run '^TestLiveModelDiscovery$' -v -count=1
AISW_CLAUDE_LIVE_TEST=1 go test ./service/aiServeWeaveGateway/e2e -run '^TestLiveClaudeModelCatalogueThroughTunnel$' -v -count=1
```

若在 macOS 沙箱中查询出现未登录，先在正常终端以同一账户执行 `claude auth status --json`，确认是否因沙箱无法访问系统钥匙串；不要导出 token 绕过认证。

其余真实测试显式使用本机订阅额度；Redis 测试仅使用随机测试 key，不清空数据库：

```bash
AISW_CLAUDE_LIVE_TEST=1 go test ./service/aiServeWeaveAgent/claudecode -run TestLiveMessages -v -count=1
AISW_MESSAGES_REDIS_ADDR=127.0.0.1:6379 go test ./service/aiServeWeaveGateway/messagesession -v -count=1
AISW_CLAUDE_LIVE_TEST=1 AISW_MESSAGES_REDIS_ADDR=127.0.0.1:6379 go test ./service/aiServeWeaveGateway/e2e -run TestLiveClaudeClientsThroughTunnel -v -count=1
AISW_CLAUDE_LIVE_TEST=1 AISW_CLAUDE_MODEL=claude-sonnet-5-5 AISW_MESSAGES_REDIS_ADDR=127.0.0.1:6379 go test ./service/aiServeWeaveGateway/e2e -run '^TestLiveClaudeChatThroughTunnel$' -v -count=1
AISW_CLAUDE_LIVE_TEST=1 AISW_CLAUDE_MODEL=claude-sonnet-5-5 AISW_MESSAGES_REDIS_ADDR=127.0.0.1:6379 AISW_OPENCODE_PATH=/path/to/opencode go test ./service/aiServeWeaveGateway/e2e -run '^TestLiveOpenCodeChatThroughTunnel$' -v -count=1
```

OpenCode 实机测试使用隔离配置与临时文件，验证读取、编辑、再次读取及最终回复，不修改用户的客户端设置或项目文件。

`AISW_CLAUDE_PATH` 可为测试指定本地可执行文件；生产程序仅从可信 Agent PATH 解析 `claude`，外部请求不能设置程序路径、命令、环境变量或目标地址。运行证据与尚未验证的范围见 [RESULTS.md](../../../experiments/claude-code-bridge/RESULTS.md)。
