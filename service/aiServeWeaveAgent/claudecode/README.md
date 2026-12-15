# Claude Code CLI 运行时

如需 DeepSeek 上游和本机工具，请使用独立的 [Claude Code Agent](../cliagent/CLAUDE_AGENT.md)。本页的订阅适配器不加载该配置。

[Claude Code 官方文档与适配代码](../../../docs/cli-reference.md#claude-code)

同一 Agent 对同一登录目录最多同时运行 8 个 CLI，多个运行时共用这些名额。确认账号受限后会持久停用，停止推理、计数与后台探测。停用范围、告警与手工恢复见 [Agent 账号保护与恢复](../README.md#claude-账号保护与恢复)。

账户订阅用量与余量可在 Agent 本地配置页面查看；查询使用 CLI 实验性的 `get_usage` 控制请求，不执行推理，未提供额度时明确显示暂不可用，详见 [Agent 账户额度说明](../README.md#本地-cli-账户额度)。

Agent 本地 `kind: claude`，标准库实现，无新增第三方依赖。使用同一系统账户的 `claude.ai` 登录，CLI 自行管理认证；不读取、导出或转发 token。发布 `anthropic_messages` 能力，通过 Gateway 的原生 `/v1/messages` 以及兼容的 `/v1/chat/completions`、`/v1/responses` 服务。Chat 与 Responses 在 Gateway 边界转换，仍使用 Messages 隧道；不提供嵌入接口。

模型发现参考 [dbx 的 Claude CLI 适配器](https://github.com/t8y2/dbx/blob/03db4cad8c154a3126bc784f3b2428ba60357511/crates/dbx-ai-provider/src/ai_claude_code_cli.rs)：向隔离的 `claude --print --input-format stream-json --output-format stream-json` 进程发送 `initialize` 控制请求，从响应的 `models[].resolvedModel` 读取真实模型 ID，按真实 ID 去重并保留首次出现的顺序。CLI 的 `value` / `id` 简称及友好名称不作为公开模型名；没有 `resolvedModel` 的条目不发布。此步骤不提交用户提示词、不执行推理、不消耗模型额度。只发布 CLI 实际返回的目录，不使用静态候选列表兜底；CLI 不支持该查询、目录为空或响应畸形时标记未就绪并按既有策略重试。每次查询受 `probe_timeout`（CLI 默认 60 秒，可在运行时声明中调整）限制，输出最多 1 MiB、目录最多 256 项。

请求只能选择最近一次成功发现的真实模型 ID，传给 CLI 的 `--model` 与请求 ID 完全一致。`default`、`sonnet`、`opus`、`fable`、`haiku` 等简称不进入目录，也不能直接用于请求；同一真实模型经多个简称返回时只发布一次。工具续接保持原会话模型。不能据模型名称推断完整 API 兼容性；兼容桥接路径下，原版 Claude Code 客户端工具流程目前只验收过 `claude-sonnet-4-6`；Chat 兼容层已验证 `claude-sonnet-5-5` 的文本、流式、多轮历史和工具续接。

## 程序化调用与重试

Agent 使用 [Claude Code 程序化模式](https://code.claude.com/docs/en/headless)。首次启动和目录刷新都通过 `initialize` 实测流式协议、隔离选项和 `--permission-prompts none`，不发送用户回合。只有 CLI 明确报告不认识该可选参数才去掉它并重新初始化一次。成功后才对新推理进程使用协商结果。保留现有 `dontAsk`、带 `safeguards` 时的 `auto` 与工具隔离规则。订阅登录路径不加 `--bare`。

- 启动探测失败时不发布新目录。若升级后不再接受必需参数（`cli_required_option_unavailable`）或初始化响应不合规（`cli_invalid_initialize_response`），即便保留旧目录也会停止启动新推理和计数进程，健康检查报错。修复 CLI 后等下一次成功发现即可恢复。其他初始化失败记作 `cli_initialize_failed`。可在 Debug 日志查看版本和 `permission_prompts_none`。
- 如果 `system/init` 明确报告 `bypassPermissions` 或 `acceptEdits`，Agent 以 `unexpected_permission_mode` 中止回合。`assistant`、`user` 或 `stream_event` 带非空 `parent_tool_use_id` 表示子代理消息，按 `unexpected_subagent` 中止，避免混入主会话。
- 兼容桥接有工具时检查 `system/init` 中的 `aisw_bridge`，接受已连接的 `connected` 和可延迟连接的 `pending`。旧版不报告服务列表时检查桥接工具注册。配置错误、服务缺失或连接异常分别记为 `mcp_bridge_invalid`、`mcp_bridge_missing`、`mcp_bridge_unavailable`。发现意外的本机 MCP 服务或工具时停止回合。插件错误只记数量，初始化模型与请求不一致只记标记，不记录名称、路径或错误原文。
- 兼容桥接新进程的**最终纯文本 stdin** 最多 10 MiB，按附件转换、拼接历史与指令之后的字节数计算。超过返回 HTTP 413。模型上下文还可能更早用尽，CLI 明确给出本地上下文超限时返回 HTTP 400。两者均返回 `capability_rejected: prompt_too_long`，不触发换节点重试。应缩短输入或压缩历史。此管道限制不套用于原生 Messages 文档、结构化图文输入或存活会话的 MCP 工具结果。原有请求上限 32 MiB 不变。
- 有 `system/api_retry` 时，回合结束日志给出 `cli_api_retries`、`cli_retry_delay_ms`、`cli_retry_reasons`。每条事件计一次，静默重试无法计入。等待时间取 CLI 声明的计划延迟，单轮累计以 24 小时为限，取消可能导致实际等待更短。重试通知不进入模型输出，也不触发额外调度或账号停用。保留原有最终额度拒绝、首事件前换节点和已提交后不重试规则。
- Agent 指标 `agent_claude_cli_api_retries_total{runtime_id,reason}` 的原因限定为 `rate_limit`、`overloaded`、`authentication`、`server_error` 和 `other`。计划等待秒数见 `agent_claude_cli_retry_delay_seconds_total{runtime_id}`。跨轮保留的进程按公开回合分别计数。机群汇总见 [Gateway 说明](../../aiServeWeaveGateway/README.md#claude-cli-重试指标)。

在仓库根目录执行以下测试。第二条需要已安装的 CLI，使用临时凭据和回环模拟上游。

```bash
go test ./service/aiServeWeaveAgent/claudecode ./service/aiServeWeaveGateway/e2e -run 'Test(Headless|ClaudeBridgePromptRejections|ClaudeRetryTimingThroughTunnel|BridgeStdinLimit|BridgePromptTooLong)'
AISW_CLAUDE_CONTRACT_TEST=1 go test ./service/aiServeWeaveAgent/claudecode -run 'Test(Headless.*Contract|NativeCLISafeguardsContract|NativeCLIHistorySizeContract|NativeCLICallerToolIsolationContract)' -count=1
```

## OpenAI Chat Completions 兼容

客户端可保留 OpenAI Chat Completions 类型，Base URL 为 Gateway 地址（通常为 `http://127.0.0.1:8080/v1`），使用控制面签发的 Bearer Key，模型 ID 原样使用目录中的 `claude-sonnet-5-5` 等真实 ID。支持 JSON、SSE、`stream_options.include_usage`、文本、前置 system/developer、function 工具及工具结果续接。Gateway 同样要求身份校验和共享 Redis，工具仍由调用方执行。

普通多轮聊天以带角色标记的 JSON 历史文本作为新 CLI 回合上下文，不伪造 CLI 的 assistant 消息，也不重放历史工具。当前工具链保留原进程，并校验身份、完整历史、全部工具结果和原节点绑定。Chat 将 assistant 文本和工具分别存放，Agent 仅对带内部 `metadata.aisw_chat_completions` 标记的会话按这两个字段校验等价性；文本、工具顺序、ID 和参数仍必须一致。原生 Messages 保持块顺序校验。升级本兼容层后需要同时更新 Gateway 和重启 Agent。

支持 `max_tokens` 或 `max_completion_tokens`（正整数，默认 4096；同时指定必须相同）、`temperature`（0–1）、`reasoning_effort`（见下文「思考内容」）和自动工具选择。兼容 DeepSeek Harness 等 SDK 默认发送的 `store: false`，不持久化保存 Chat 回复；`store: true` 明确返回 400。接受 OpenCode 等客户端的 `tools[].function.strict: false`（或省略/null），保留工具定义与 schema；`strict: true` 要求严格 schema 保证，明确返回 400。不支持图片/音频、强制工具选择、`top_p`、`seed`、`stop`、输出 schema 或未知参数，明确返回 400；已知但不支持的 SDK 字段（如 `parallel_tool_calls`）会在错误中点名，不回显任意字段名或参数值。Chat 请求及转换后的 Messages 请求均最多 32 MiB，响应上限沿用原生 Messages 的 64 MiB；流式逐事件输出，不缓冲完整回合再伪装流式。Codex 的 Chat/Responses 路径独立，不受此转换影响。真实 `claude-sonnet-5-5` 已验证 JSON/SSE 文本、多轮历史和跨 Gateway 工具续接；原版 Claude 客户端验收范围仍见下文。

## OpenAI Responses 兼容

Gateway 先把 Responses 请求还原为 Chat 形式，再走上一节的转换。Agent 收到的仍是带 `metadata.aisw_chat_completions` 标记的 Messages 请求，因此无需为此升级 Agent。同一回合的 assistant 文本和工具调用在 Responses 中是独立的项，Gateway 会合并回一条后再做等价校验。默认每轮须在 `input` 中携带完整对话；续接时原样回放上一轮输出的调用项，以及对应的 `function_call_output`。Gateway 配置了控制面时，也可用 `store: true` 加 `previous_response_id` 续接，由 Gateway 重建完整历史后再转换，Agent 收到的请求与完整回放时相同，因此同样无需升级（见 [Gateway「Responses 持久会话（P2）」](../../aiServeWeaveGateway/STATUS.md#responses-持久会话p2)）。参数限制与 Chat 相同，只是字段名换成 Responses 的 `max_output_tokens` 和 `text.format`。与 Chat 不同，未知字段不会被拒绝（与普通 Responses 一致，也不生效）。完整范围见 [Gateway STATUS](../../aiServeWeaveGateway/STATUS.md#claude-code-原生-messages)。目前只做过离线端到端验证，尚未用真实 CLI 联调。

## 启用

确保 Agent 的 PATH 能找到真实 `claude` 可执行文件，以相同账户完成 `claude auth login`。在本地配置中添加并重启 Agent：

```yaml
runtimes:
  - id: claude-local
    kind: claude
```

`base_url` 省略或为空，不配置 API Key、请求头、TLS 或认证文件。设置了 `gateway.allowed_runtimes` 时加入 `claude-local`。Gateway 下发配置不能创建未在本地声明的 Claude ID。配置页面可选择 Claude Code CLI 并填写可选的账户目录（`account_dir`，作为 `CLAUDE_CONFIG_DIR`，见 [Agent 多账户说明](../README.md#同一-cli-的多个账户)）；保存后 Agent 即重新加载运行时，无需重启（见 [运行时热重载](../README.md#运行时热重载)）。

所有 Gateway 副本连接同一 Redis（`-redis-addr`），并启用控制面 API Key 校验。调用方使用控制面签发的 Key；静态 `-api-keys` 没有租户/Key 归属，不能用于此运行时。未启用模型别名路由时，`/v1/models` 保留 CLI 顺序列出发现的模型，其中 `id`、`name` 和 `display_name` 均为同一个真实模型 ID，例如 `claude-haiku-5-5`，不使用 `Haiku 5.5` 等友好名称替代。启用路由时只列出具有可用目标的公共别名。例如，将公共模型 `claude-sonnet-4-6` 路由到目录中的同名具体模型：

```json
[{"model":"claude-sonnet-4-6","targets":[{"runtime_model":"claude-sonnet-4-6"}]}]
```

客户端 Base URL 统一使用 Gateway 的 `/v1` 地址，OpenAI Chat Completions、Anthropic Messages 和 DeepSeek Harness 均相同。Anthropic SDK 额外追加的 `/v1` 由 Gateway 兼容；旧的根地址配置仍可用。以下配置要求部署支持统一基础路径的新版 Gateway：

```bash
export ANTHROPIC_BASE_URL="https://your-gateway.example/v1"
# ANTHROPIC_API_KEY 设置为控制面签发的调用方 Key。
export MAX_THINKING_TOKENS=0
export CLAUDE_CODE_DISABLE_ADAPTIVE_THINKING=1
export CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS=1
export DISABLE_PROMPT_CACHING=1
export CLAUDE_CODE_MAX_OUTPUT_TOKENS=4096
export CLAUDE_CODE_SIMPLE=1
claude --bare --print --model claude-sonnet-4-6 --tools Read,Edit --allowedTools Read,Edit --permission-mode acceptEdits "你的任务"
```

客户端工具权限由调用方管理。上述 `--bare` 用于连接 Gateway 的客户端；Agent 后端采用 `--restricted`，保留原生订阅登录读取能力。客户端若继续使用本机订阅或其他认证配置，应先隔离客户端配置，避免与 Gateway Key 混用。此配置验证了单次编程任务的连续工具流程。原生 Messages 的多轮追问目前只有离线测试（假 CLI 进程经真实 mTLS 隧道）覆盖，原版客户端的交互式多轮聊天和完整客户端功能尚未实机验收。

## CLI 版本与工具隔离

原生 Messages 的 `tools` 是调用方的工具定义，不是 Agent 的本地执行权限。工具名不按 Claude 内建清单做白名单：`Bash`、`Read`、`Write`、`Agent`、`ToolSearch`、自定义名称及 MCP 名称都按本轮声明校验和原样转发；执行与权限提示由调用方负责。上游工具调用缺少 ID、或 CLI 初始化注册了不允许的本机工具时，仍明确失败。上游返回**未声明**的工具名时：原生回合（含带 `safeguards` 的）原样转发给调用方，由调用方答复「没有这个工具」，与直连 API 一致；但名称若是本机 CLI 自己能执行的工具（`EndConversation` 或 `mcp__` 前缀），仍拒绝。兼容桥接回合经本机 MCP 桥执行调用，未声明名称一律拒绝。模型调用尚未载入 schema 的延迟工具（例如 Claude Code 的 `Monitor`）就会出现未声明名称，2026-11-11 16:28–16:29 的连续 400 即由此引起。延迟工具与 `tool_reference` 同样需要完整定义出现在顶层 `tools` 中，见 [Tool search 协议](https://platform.claude.com/docs/en/agents-and-tools/tool-use/tool-search-tool)。

Agent 的两条执行路径分别隔离：

- 原生路径同时使用 `--tools ""`、`--disallowedTools "*"`、空 MCP 配置和 `--strict-mcp-config`，另保留 `--restricted`。通配拒绝用于防止新增本机工具进入执行清单；它不删除原生 API 文档中的调用方定义，也不影响调用方执行自己的工具。
- 兼容桥接只注册 `aisw_bridge`，允许它的确定工具名，保留初始化和回调校验；此路径需要本地执行桥接回调，因此不使用通配拒绝。

依据 [CLI reference](https://code.claude.com/docs/en/cli-reference)，`--allowedTools` 表示免询问规则，不能替代工具隔离；`--tools ""` 不影响 MCP。受限模式保留托管设置；存在 `managed-mcp.json` 时，官方规定它与 `--strict-mcp-config` 冲突并拒绝启动，见 [Managed MCP](https://code.claude.com/docs/en/managed-mcp)。这种主机策略冲突需要运维确认，Agent 不移除或绕过托管策略。

2026-11-11 使用 Claude Code `2.1.322` 通过真实 CLI 加回环模拟 API 的工具隔离、原始字段、PDF、压缩、能力拒绝、大历史及三条链路各 12 段工具流程。2026-11-13 用 `2.1.323` 复跑全部门控测试通过，Agent 无需修改，见 [2.1.323 复验记录](../../../docs/acceptance/claude-code-2.1.323-2026-11-13/README.md)。默认测试不依赖安装 CLI。升级 Agent 主机的 CLI 前，在仓库根目录使用该主机实际的 Go 与 `claude` 执行下面的门控测试；可用 `AISW_CLAUDE_PATH` 指定待验版本，`claude` 是 shell 函数或别名时也须用它指向实际可执行文件。测试必须在装有待验 CLI 的主机上运行，可从 `TestNativeCLISafeguardsContract` 日志中的 `CLI version` 核对实际版本。测试只访问回环模拟 API，不使用真实登录或模型额度；它不能替代真实订阅长任务验收。

```bash
AISW_CLAUDE_CONTRACT_TEST=1 go test ./service/aiServeWeaveAgent/claudecode -run '^TestNativeCLI' -count=1 -timeout=180s -v
```

Agent 启动的每个后台 Claude 进程（推理、认证检查、模型目录与额度查询）都带 `CLAUDE_CODE_DISABLE_NONSTREAMING_FALLBACK=1`（[官方环境变量](https://code.claude.com/docs/en/env-vars)），禁止 CLI 把失败的流式请求改为非流式重试。原生回合的调用方文档只合并进流式请求，非流式回退会发出 CLI 自己的占位提示词，消耗额度后仍然失败。隐私设置见下文 [CLI 遥测](#cli-遥测默认关闭)。

这些进程还都带 `DISABLE_AUTOUPDATER=1`（[官方环境变量](https://code.claude.com/docs/en/env-vars)），不会在仍有请求运行时自行替换已安装的版本。Agent 只向 CLI 传递白名单内的环境变量，用户自己设置的这类变量会被过滤掉，因此由 Agent 显式设置。它管不到同一系统账户下交互使用的 Claude Code（包括 IDE 扩展）：2026-11-18 在开发机上观察到，PATH 上的 CLI 在使用过程中被自动从 `2.1.326` 更新为 `2.1.327`。生产主机应让 Agent 使用固定版本的 CLI，做法见 [Agent README](../README.md#claude-code)，升级时先跑上面的门控测试。

本次审查、回归与部署边界见[CLI 契约记录](../../../docs/acceptance/claude-cli-contract-2026-11-11/README.md)。现有节点需更新并重启 Agent；Gateway 推理协议无需改动。平台分发安装包时，还需刷新 Gateway 镜像内的 Agent 制品，已有节点仍须各自升级。

## Claude Code auto 服务端安全检查

带非空 `safeguards` 的原生 `/v1/messages` 请求使用独立路径，支持一个 `dangerous_tool_use` 与对象形式的 `classifier_context`。依据 [Claude Code classifier billing 协议](https://code.claude.com/docs/en/auto-mode-classifier-billing) 和 [Gateway 兼容指南](https://code.claude.com/docs/en/llm-gateway-protocol)，Gateway 经隧道传递 `anthropic-version`、`anthropic-beta`，Agent 由已登录的 Claude Code CLI 向真实上游提交请求，转发上游的 `safeguard_results`。不生成或猜测安全判定；`unsupported`、`unavailable`、缺少判定及未来扩展状态交由客户端按官方规则处理。是否获得新计费资格取决于上游账户、模型及真实返回，升级不代表所有账户都已获得免费 classifier 资格。

此路径保留原始 `system`、结构化 `messages`、工具名、工具 ID、思考历史、缓存及安全策略上下文，不经过旧路径的历史折叠、工具改名或 adaptive 思考转换。原生推理顶层字段可随 Anthropic API 扩展，新字段由上游校验。HTTP 地址、请求头、凭据、CLI 命令及设置等控制字段不能放进推理 JSON。原始工具只作为上游定义：Agent CLI 的本地工具及 MCP 注册表为空，工具由调用方执行。CLI 自行管理本机订阅认证，Agent 在回环代理中覆盖主请求的文档。临时 CLI 设置文件权限为 `0600`，进程结束后清理。

原生路径也不运行兼容路径的附件转换、历史渲染、`--effort` / `--thinking-display` 参数映射，或关闭 adaptive、beta 与缓存的环境设置；推理配置直接取自原生请求体。图片、PDF 和文本来源等原生内容由上游校验。Office MIME 与 `video` 是本平台扩展，在此路径不会自动转换；调用方须在生成安全上下文之前准备上游支持的原生内容，不能在策略生成后改写被检查的历史。`model` 按路由选择真实模型，`stream` 在内部设为 `true`，除此之外调用方推理字段保持原始结构。

带非空 `safeguards` 时，Gateway 的 `(high)`、数字思考预算及 `[1m]` / `[2m]` 后缀只用于解析路由模型名，不生成、覆盖或删除 `thinking`；思考设置须由调用方放在请求体中。`null` 或空数组继续采用旧路径的后缀语义。

支持上游阈值压缩的 `compaction_delta`、按需压缩的 `compaction: {"type":"summarize"}` 与 `stop_reason: "compaction"`。JSON 聚合保留摘要、原始签名及 `encrypted_content`，SSE 原样传递；未生成摘要的 `content: null` 保持不变。压缩停止后回收本轮 CLI，后续历史和压缩时机仍由调用方管理。Gateway 对存在非空 `usage.iterations` 的原生响应按全部采样迭代汇总输入/输出 token，用于指标、配额及账本，不改写公开响应的原始 `usage`。

能力拒绝从 CLI 标记的合成 API 错误中提取，只公开固定的 `capability_rejected:` 恢复分类；`context_management` 使用客户端可识别的固定 schema 拒绝文案。覆盖思考类型、签名、对话中途 system、输出格式、effort、上下文长度，以及请求实际携带的被拒 beta；beta 仅允许有界协议名称，不能回显任意上游内容。保留已识别的 400/413/422 状态；普通模型文本与 CLI 内部恢复成功的中间错误不触发客户端回退。其余上游错误按下文「上游响应头与错误透传」以上游原始状态码和错误文档返回，不再依赖 CLI 折叠后的文本。

每次请求带完整原始历史并开启独立进程，工具回合结束即停止该进程。后续请求不认领旧 MCP 会话、不依赖 Redis 续接记录，可以跨副本重试；每次仍校验调用方身份和模型权限、执行既有并发及大小限制。原始工具 ID 与判定中的 ID 一致，同名同参数的并行调用也可区分。JSON 聚合保留内容块扩展、判定及上下文管理字段；SSE 保留被 `max_tokens` 截断的不完整工具参数，非流式请求遇不完整参数返回明确的 502。

整个请求最多 32 MiB、响应最多 64 MiB；安全上下文不另设小于请求大小的限制。协议版本最多 128 字节，beta 列表最多 16 KiB，均只接受可打印 ASCII，拒绝换行注入。未带 `safeguards` 的请求默认走下一节的原生直通；只有下一节列出的情形才回到 MCP 桥接、历史校验和一次性续接规则。

升级时先更新并重启承载 Claude 运行时的 Agent，再重建并重启 Gateway，两端都需要此版本。客户端新建会话，并按客户端版本调整环境变量：

- 所有版本都要移除旧的 `CLAUDE_CODE_AUTO_MODE_SERVER=0`。从 `2.1.319` 起，`=0` 表示不使用服务端检查、退回客户端内置分类器（不发送 `safeguards`），只适合在链路暂不支持时临时使用。
- `2.1.318` 及以前：移除 `CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS=1`，否则客户端不会发送配套的 beta。
- `2.1.319` 及以后：两个变量都不设时，默认启用服务端检查。如果要保留 `CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS=1`，必须同时显式设置 `CLAUDE_CODE_AUTO_MODE_SERVER=1`，否则客户端不发送 `safeguards`，退回内置分类器。托管设置里配置了前者的，`=1` 也要写进托管设置。

从 `2.1.319` 起，客户端经网关使用 auto mode 时不再退回内置分类器。如果回合缺少 `safeguard_results` 或状态为 `unavailable`，需要检查的工具调用会被询问或拒绝；`-p` 模式下直接拒绝，`text`/`json` 输出的退出码为 1（`stream-json` 仍为 0），stderr 会提示网关没有转发服务端检查。因此客户端升级到 `2.1.319` 之前，承载 Claude 的 Agent 和 Gateway 必须已经升级到支持本节协议的版本，否则 auto mode 下的工具调用会被拒绝。Agent 内部的 CLI 使用 `stream-json`，并在工具回合主动停止，不受这次退出码变化的影响。客户端工具权限仍由调用方管理。

默认测试覆盖真实 mTLS 隧道、两个 Gateway 副本、JSON/SSE、原始历史与工具身份、上游状态的模拟转发、工具截断及旧路径续接保护。Claude Code `2.1.318` 离线实测确认原始 `Bash` 定义不会在 Agent 注册或执行；原版客户端经新 Agent 与真实 `claude-opus-5-5` 上游以两轮原生请求完成一次工具往返，收到两次 `available` 和一次 `evaluated/not_flagged`；[验收记录](../../../docs/acceptance/claude-auto-safeguards-2026-11-04/README.md)区分本机真实调用与双 Gateway 模拟 CLI 测试。生产 open7x.com 的受控长工具链已验证；Agent 主机直连对照、实际编程任务、其他 Claude Code 版本及账户的资格尚未验收。2026-11-05 新增的原生请求契约、原版客户端长工具链及真实订阅对照入口见[原生保留验收记录](../../../docs/acceptance/claude-native-preservation-2026-11-05/README.md)。2026-11-09 用 Claude Code `2.1.319` 复验：离线契约测试全部通过；真实订阅下直连通过，经 Agent 的长工具链因上游 cyber refusal 以及客户端改用回退模型重试而失败（`2.1.318` 下同样失败，不属于版本回归），见 [2.1.319 验收记录](../../../docs/acceptance/claude-code-2.1.319-2026-11-09/README.md)。

## 未带 safeguards 的原生直通

2026-11-05 起，Claude 运行时声明 `anthropic_messages_native` 能力。Gateway 看到该能力后，未带 `safeguards` 的 `/v1/messages` 也像带安全上下文的请求一样原样转发：隧道 `MessagesRequest.native` 置位，Agent 用与安全检查路径相同的方式通过本机已登录 CLI 把原始文档交给上游。与旧桥接相比：

- `thinking`（含 `adaptive`）、`output_config`、`context_management`、`compaction`、system/消息/工具上的 `cache_control`、`defer_loading` 工具、`tool_reference`、对话中途 `role:"system"`、assistant 预填、`stop_sequences`、`top_p`/`top_k` 等由上游原样执行和校验，不再改成固定思考预算、不再去掉缓存标记或改写工具。CLI 不再以 `MAX_THINKING_TOKENS`、`CLAUDE_CODE_DISABLE_ADAPTIVE_THINKING`、`DISABLE_PROMPT_CACHING`、`CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS` 运行。
- 结构化历史、思考块与签名、上游工具 ID（不再改写成 `toolu_aisw_…`）原样往返；JSON 聚合保留内容块与 delta 扩展、`context_management` 结果。
- 调用方省略 `context_management` 时，Agent 在转发主 Messages 请求前移除 CLI 自行生成的该字段。CLI 会按自己的思考模式生成 `clear_thinking_20251015`，与调用方关闭思考或使用 `between_tools` 的请求合并时会导致上游返回 400。调用方显式设置的策略由上游执行和校验。
- 每轮独立：本地工具与 MCP 注册表为空，遇到 `tool_use` 即停止本轮 CLI，下一轮请求携带完整历史，可跨副本、可重试，不需要 Redis 续接记录，也没有每回合 64 个工具 ID 的限制。代价是每个工具回合都新开一次 CLI 进程。
- 顶层字段采用与安全检查路径相同的推理文档校验，`safeguards: null` 或 `[]` 不转发上游。权限模式保持 `dontAsk`，不设置 `CLAUDE_CODE_AUTO_MODE_SERVER`，也不追加 `dangerous-tool-use` beta。
- 请求不带 `tools` 时向上游发送空数组。2026-11-05 修复前发送的是 `null`，上游以 `tools: Input should be a valid array` 拒绝，真实 CLI 下不带工具的原生请求因此失败。使用订阅登录时，上游要求 `system` 带 Claude Code 身份提示词，原版客户端总会携带；自行构造的原生请求缺少它时，上游返回 429 `rate_limit_error`。2026-11-15 起，Agent 在代理合并时补齐：调用方 `system` 中没有 Claude Code 身份块（`You are Claude Code, Anthropic's official CLI for Claude` 或 Agent SDK 身份行）时，把 CLI 自己请求里的计费头与身份块（去掉 `cache_control`，不占调用方缓存断点）放在调用方 system 之前；调用方 `metadata` 未给出 `user_id` 时补上 CLI 的值。调用方已带身份块（原版 Claude Code）或 CLI 未发送身份块时不做改动。为此 `system` 与 `metadata` 不再写入 `CLAUDE_CODE_EXTRA_BODY`，小请求也经每进程代理与 CLI 主流式请求合并（`messages_identity.go`）。同一类调用方（不带 `safeguards`）的自定义工具名也改成 Claude Code 的形式：`read`/`write`/`edit`/`bash`/`grep`/`glob` 改为 `Read` 等拼写，其余加 `mcp__caller__` 前缀；`mcp__` 开头的工具与 `web_search_20250305` 等带类型的工具不变。工具定义、强制 `tool_choice`、历史中的 `tool_use` 与 `tool_reference` 一并改写，上游返回的 `tool_use` 在发给调用方前改回原名，事件其他字段不变（`messages_tool_names.go`）。改名后会与其他工具重名时整轮不改名；加前缀后超过 64 字节的名称保持原样。DeepSeek Harness 等非 Claude Code 客户端因此可不依赖 `@huahao/dsh-llm-claude` 一类插件。离线单元测试覆盖，真实订阅尚未验收。
- 本平台附件扩展仍可用：视频与 PDF 以外的 base64 文档（Office、文本文件）在发送前由 Agent 按「Messages 文件与视频输入」转换为上游接受的文本、图片或 PDF 内容块，转换只替换这些块本身，其他块保持原始字段；被替换块的 `cache_control` 移到转换结果最后一块上。原生 PDF、`text` 来源文档与图片不经转换。工具结果中的文档同样按顶层内容转换，因为上游接受工具结果里的文档。带 `safeguards` 的请求仍不做任何转换。

以下情形继续走兼容桥接：模型的所有可用节点都没有该能力（旧版 Agent；运行时能力覆盖把 `anthropic_messages_native` 设为 `unsupported` 时同样不声明，但目前 Gateway 与控制面都没有下发能力覆盖的入口，只有测试使用，需要整节点回退时保留旧版 Agent）；最后一条消息是对桥接工具调用（`toolu_aisw_` ID）的结果，只有发起调用的 CLI 能接收它，同一对话的下一个提问会转为原生；OpenAI Chat/Responses 兼容层。混合版本的集群中，Gateway 只把原生请求派给声明能力的节点，旧节点继续接收桥接请求。

需先升级 Agent，再升级 Gateway：旧 Gateway 不发送该标志，新 Agent 照旧走桥接。生产日志的 `message_path` 新增 `native`。默认测试覆盖双 Gateway 真实 mTLS 隧道下的 JSON/SSE 首轮工具调用与跨副本无状态续接、旧节点回退、桥接续接保留与附件转换；真实 CLI 与真实上游的未带 `safeguards` 原生直通尚未验收。

## 原生大请求与 CLI 设置文件上限

Claude Code `2.1.319` 对 `--settings` 文件施加 2 MiB 上限。此前 Agent 把完整原生请求放进该文件的 `CLAUDE_CODE_EXTRA_BODY`，长历史、工具结果、图片或较大的 `safeguards` 上下文经过 JSON 再次转义后可超过该上限；CLI 会在输出任何结果前退出，Agent 因而记录 `missing_result`。这比平台原生请求的 32 MiB 上限更早触发。

Agent 检查最终设置文件的实际字节数。超过 2 MiB 时，设置中只保留小型 beta 选择参数。大小请求的完整原生文档都保留在本回合内存中，由每进程回环代理在发送上游前覆盖 CLI 构造的主请求。这样保留调用方的缓存断点、工具和 `safeguards`。调用方省略的顶层 `cache_control` 与 `context_management` 也从 CLI 构造的请求中移除。Claude Code 2.1.336 在内部启用一小时缓存时曾把消息末尾的断点改成 `1h`，导致它排在调用方的 `5m` system 断点后，触发上游 400。有效的缓存配置仍正常使用。见 [Anthropic 缓存断点顺序](https://platform.claude.com/docs/en/build-with-claude/prompt-caching#mixing-different-ttls)。

CLI 访问官方 API 并管理登录。代理保留 CLI 生成的认证头与请求合并所需的元数据。只有主 `POST /v1/messages` 的流式请求会覆盖文档。代理识别 gzip 种子请求（编码名不区分大小写），覆盖后更新长度并移除原压缩头。无法识别种子请求时明确失败，避免发出 CLI 的占位历史。调用方原生 JSON 最多 32 MiB，代理合并后的转发保护上限为 64 MiB。

本地缺少 CLI 结果、进程异常退出现在按后端错误报告（`upstream_error`，无已捕获上游错误时 HTTP 502）；已捕获的真实上游错误仍按原有规则透传。回合开始日志另带 `request_bytes`，只记录原始 JSON 字节数。默认测试覆盖设置大小边界、转义膨胀、代理字段与认证头保留、gzip 和旁路请求；真实 CLI `2.1.319` 已通过 2、4、16、31 MiB 历史、4 MiB safeguards 及转义密集请求的逐字段回环契约，见 [验收记录](../../../docs/acceptance/claude-settings-limit-2026-11-09/README.md)。这些测试使用真实 CLI 和模拟上游，不消耗真实模型额度；生产任务、其他系统与 CLI 版本仍待验收。现有运行节点需更新并重启 Agent；平台分发安装包时还需更新 Gateway 镜像内置制品，推理协议无需修改。

## 上游 token 计数

Gateway 的 `POST /v1/messages/count_tokens` 使用独立隧道操作。Claude Agent 启动隔离 CLI 获得该运行时的上游认证，由回环代理将固定种子请求替换为调用方计数文档，发往官方 `/v1/messages/count_tokens`。目标模型由 Gateway 路由决定，计数文档不进入生成请求。成功返回上游的 `input_tokens`，真实账户是否开通计数取决于上游。

计数和原生推理可接受额外的 `anthropic-*` 推理头。它们仅写入对应推理或计数请求，Agent 认证头、代理地址和 CLI 配置由运行时决定。CLI 所需的 beta 追加在调用方 beta 之后。请求经现有并发与超时限制，计数结束后回收 CLI。

## 上游响应头与错误透传

原生直通与带 `safeguards` 的请求（2026-11-05 起）在 CLI 之下截获真实上游的应答，响应头与错误文档不再受 CLI 输出格式限制。Agent 为每个原生回合的 CLI 进程启动一个回环 HTTP 代理，经 `HTTPS_PROXY` 接入，只接受携带本进程随机口令的连接。只有到 `api.anthropic.com:443` 的 CONNECT 被解密：叶子证书由本进程新建的 CA 签发，该 CA 名称约束为这一主机，签发后私钥即丢弃；CA 写入权限 `0600` 的临时证书包，通过 `NODE_EXTRA_CA_CERTS` 交给 CLI，并与 Agent 原有的 `NODE_EXTRA_CA_CERTS` 合并。其他主机原样隧道转发，不解密。出站遵循 Agent 自身的 `HTTPS_PROXY`/`HTTP_PROXY`/`ALL_PROXY`/`NO_PROXY`（支持 http、https、socks5 代理）。CLI 访问的仍是官方地址，订阅登录、官方配置接口与 beta 等 first-party 行为不变。CLI 内部重试时以最后一次请求为准；请求体带 `stream: true` 的 `POST /v1/messages` 视为本回合调用，额度探测、token 计数等旁路调用不截获。兼容桥接回合不经此代理。

同账户共用上游连接（2026-11-19 起）：解密后的 `api.anthropic.com` 请求（启动请求、模型请求与旁路调用）不再由每进程代理各自建连，而是交给所属运行时（一个 `account_dir`）的连接池，上游支持时以 HTTP/2 多路复用；不同运行时从不共用。临时 CA、回环监听、访问口令、截获、文档合并与错误透传仍按进程独立；到其他主机的 CONNECT 隧道照旧每次单独建立。出站路由与上面相同，经上级代理的连接同样共用。回合结束或取消只通过请求上下文取消它自己的上游请求，进程结束时不关闭共用连接；空闲连接 90 秒后回收，运行时关闭或被热重载移除时全部释放。请求在复用的共用连接上于收到任何响应之前出错时，只要完整请求体已保留（模型请求不超过 64 MiB，其他请求不超过 1 MiB），就改经该进程自己的新连接再发一次，即没有连接池时的路径；超过上限的请求按流转发，出错时照旧以 502 交给 CLI 自己重试。按运行时关闭的方法见 [Agent README](../README.md#共用上游连接)。

- **成功响应头**：随首个事件经隧道 `MessagesEvent.upstream_headers` 传给 Gateway，在正文之前发出。保留全部推理相关响应头，包括 `anthropic-ratelimit-*`（含 unified 订阅窗口与利用率）、`retry-after`、`x-should-retry`、`request-id`、`anthropic-organization-id`、`anthropic-workspace-id`、`cf-ray` 等。去掉逐跳头及 `Connection` 列出的头、`Content-*`、`Set-Cookie`、`Alt-Svc`、`Strict-Transport-Security`、CORS、`Date`/`Server`/`Via`/`Vary`/缓存类、`Report-To`/`NEL`/CSP、`WWW-Authenticate`，以及名称或取值非法（含 CR/LF）的头。最多 128 个名称、每名 16 个值、合计 32 KiB，Gateway 与 Agent 两端都执行这层过滤。Gateway 不覆盖自己已设置的头（如 `X-Request-Id`）。注意：这些包含节点订阅账户的组织 ID 与限额利用率，会暴露给调用方。
- **错误**：由上游导致的失败（CLI 报告失败结果、异常退出、缺少结果、额度拒绝、能力拒绝，以及流内错误事件之后的 CLI 流异常）携带上游状态码、响应头与原始错误文档（`{"type":"error","error":{...}}`，最多 64 KiB），经 `TunnelError.upstream` 传回。Gateway 的原生 `/v1/messages` 以该状态码和原样文档应答；SSE 已开始时以 `event: error` 发送原样文档；Chat/Responses 兼容层以各自格式渲染上游的 `error.type` 与 `message`。流中的 `event: error` 按错误类型映射状态码（如 `overloaded_error` 对应 529）。当前 Agent 不会把上游 `error` 事件作为普通事件转发；若 Gateway 收到有效的上游错误文档事件（例如来自原样转发它的 Agent），同样按上述规则透传，无效文档仍返回 `native Messages stream failed`。SSE 截获按完整事件合并多行 `data`，支持 LF/CRLF/CR 与字段顺序；未完成或超限事件不参与错误分类，原始转发字节始终保留。`Retry-After` 优先采用上游值。
- **保持原状的情况**：能力拒绝仍公开固定的 `capability_rejected:` 分类文案（客户端据此回退），只额外附带上游状态码与响应头。上游 401/403/407 属于节点订阅凭据问题，原样返回会让客户端误以为自己的 Gateway Key 无效，因此不透传。Agent 本地导致的失败（工具不安全、附件、取消等）不带上游信息。错误码只有 429 改为可重试的 `rate_limited`（与额度拒绝一致，`RetryAfter` 取上游 `retry-after`），其余保持原分类，熔断与换节点行为不变。
- **取消与超时**：代理关闭会中断尚未完成的 HTTP/HTTPS 父代理 CONNECT 握手；握手成功后的隧道不会随拨号上下文释放而关闭。Agent 的生成空闲或会话寿命计时器到期保留 `deadline_exceeded` 原因，按 `timeout`（正文前 HTTP 504）报告，不再误报为协议 400；已有 SSE 响应仍通过错误事件结束。客户端取消仍按取消处理，超时时长不变。
- **限制**：SSE 请求若在首个事件到达前已因心跳发出响应头，上游响应头无法再追加（HTTP 协议限制）。CLI 种子请求及其解压后的探测上限为 64 MiB：无大文档覆盖时，超限请求原样转发且不截获；需要覆盖时，种子不可读或合并后超限明确返回 502。

升级 Agent 后即开始截获，Gateway 与 Agent 都升级后才会向客户端输出；旧 Gateway 忽略新增字段，旧 Agent 不发送这些字段。2026-11-05 开发时以临时测试验证（未保留在仓库中），覆盖双 Gateway 真实 mTLS 隧道下的成功 JSON/SSE 响应头、529/429 原样错误与 `Retry-After`、流内错误事件，以及代理口令、CA、父代理链路、解压缩和关闭时的连接回收。本机 Claude Code `2.1.318` 加回环模拟上游，验证了 CLI 会带口令走代理、信任临时 CA 并经父代理访问；同一 CLI 经真实订阅上游完成一轮原生请求，首个事件带回 `request-id` 与 `anthropic-ratelimit-unified-*` 等真实响应头。真实上游的错误透传与生产部署尚未验收。

2026-11-09 的后续加固将父代理握手取消、多行 SSE 错误、gzip 大小写和会话超时分类加入默认离线回归，见[验证记录](../../../docs/acceptance/claude-native-robustness-2026-11-09/README.md)。这些修复只需更新运行中的 Agent；平台安装包分发仍需刷新 Gateway 镜像内置的 Agent 制品。

### 启动请求缓存

2026-11-27 起，运行时的连接池同时缓存 CLI 发模型请求前必须等待的两个启动请求的答复，两项均命中时可省掉两次串行上游往返（本机回环加 300 ms 延迟实测：到模型请求发出从约 890 ms 降到约 200 ms）。离线探测（CLI 2.1.330，API key 登录）显示，只有这两个请求阻塞模型请求；`settings`、`bootstrap` 与 `penguin_mode` 不阻塞，不缓存。生产节点的 OAuth 账户（CLI 2.1.332）不发 `policy_limits`，每回合只有功能开关求值一个命中，带安全检查回合的 `request_sent_ms` p50 从 1402 ms 降到 1080 ms。

- **缓存哪些请求**：`GET /api/claude_code/policy_limits`（无请求体）与 `POST /api/eval/<client key>`（未压缩的 JSON 请求体，不超过 1 MiB）。OAuth 登录且服务端打开功能开关 `tengu_gb_eval_authed_enable` 时，CLI 改发 `POST /api/eval-authed/<client key>`，按同样规则缓存，与 `/api/eval/` 不共用条目。答复状态为 200、304 或 404（policy_limits 用 404 表示没有策略），且响应体不超过 1 MiB 时才缓存。其他请求、其他状态码、读不懂的请求体一律照常转发。
- **缓存键**：方法、路径、查询串、全部端到端请求头（去掉逐跳头、`Content-Length` 与 `Accept-Encoding`，包括 `Authorization`，因此不同账户与 token 不共用条目）和请求体。功能开关请求体里每个进程都不同的 `attributes.sessionId` 去掉后再按键排序编码；其他属性不同则不共用。缓存属于单个运行时（一个 `account_dir`），运行时关闭或热重载替换时清空。
- 命中时，Agent 只向 CLI 返回缓存的状态码、响应头（去掉 `Set-Cookie` 和 `Content-Length`）及响应体。Agent 不会在后台重发请求，命中也不会延长缓存的有效期。
- 答复保存超过 10 分钟后，下一次相同的 CLI 请求会重新访问上游。缓存期间组织策略或功能开关发生变化时，CLI 可能继续读到旧值。写入新答复时同时清理过期条目。CLI 请求中的 `Cache-Control: no-cache` 不影响缓存。
- **未命中原因**：回合结束日志的 `startup_cache_misses` 列出本回合每个未命中的请求（最多 8 条，以 `; ` 分隔），格式为 `<类别>:<原因>[ 附加]`。类别为 `policy_limits`、`eval` 或 `eval-authed`。原因为 `first`（运行时启动后该类别的第一个请求）、`stale`（条目超过 10 分钟）、`differs=<部分>`（与同类别上一个请求不同的部分，如 `header:If-None-Match`、`attributes.<名称>`、`body:<字段>`、`query`、`path`，最多 8 个，只有名称，从不含值）或 `not_cached`（没有不同之处，但上次的答复没有缓存）。附加项为 `status=<状态码>`（答复状态码不缓存）、`too_large`（答复超过 1 MiB）或 `upstream_error`（上游请求出错）。
- **失败路径**：未命中时请求照原路径发送，答复边转发边记录，完整读完后才存入缓存；缓存不新增任何失败路径。关闭方法见 [Agent README](../README.md#启动请求缓存)。

### 额度查询诊断

在 `INFO` 级别下，Agent 额度监视器每次尝试读取 Claude 额度，都会在同批查询结束后记录一条 `Claude Code quota query finished`。按 `runtime_id` 和 `started_at` 可以核对查询频率。心跳读取快照、因限频合并的刷新和已经停用的账户不会产生这条日志。一次尝试包含本地并发检查和登录检查，可能在调用 `get_usage` 前结束。日志无法统计 CLI 实际发送的上游 HTTP 请求。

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

- 后台推理、认证检查和模型发现默认设置 `DISABLE_TELEMETRY=1` 与 `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`。独立额度查询的认证与 `get_usage`、本机 `-pty claude` 始终设置这两项。登录、推理和额度查询仍需联网。
- 这些进程都设置 `DISABLE_ERROR_REPORTING=1`、`DISABLE_FEEDBACK_COMMAND=1` 和 `CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY=1`，关闭 CLI 错误上报、反馈命令与调查。Agent 自己的运行日志和指标不受影响。
- 关闭遥测会停止拉取功能开关。Agent 设置 `CLAUDE_CODE_GB_DISK_CACHE_WHEN_TELEMETRY_OFF=1`，让支持此变量的版本沿用已有磁盘缓存。额度查询不再刷新缓存，旧值可能过期，依赖远程功能开关的能力可能不可用。
- 本地运行时显式配置 `cli_telemetry: true` 时，该运行时的推理、认证和模型发现允许遥测与非必要流量，错误上报和反馈仍关闭。Gateway 无法修改此选项。额度查询独立于该选项。

[账户训练授权、定位及提示范围](../README.md#claude-code-隐私设置)由节点操作者按账户核对。

## 兼容桥接的支持范围

支持以 user 文本、图片、文档或本平台视频附件结尾的单轮或多轮对话、system 文本、调用方定义的工具及其 JSON Schema、文本和附件工具结果（包括 `is_error`）、JSON/SSE、多轮工具往返。工具续接的后续请求必须携带未改动的完整历史和本回合全部 `tool_result`；原始附件、标题及字节也参与历史校验。客户端补入工具 schema 明确声明的默认值视为等价，其他参数修改被拒绝。

多轮追问开启一个新 CLI 会话：Agent 把此前的全部回合（包括已完成的工具调用与结果）渲染成带角色标记的 JSON 文本记录，作为 CLI 的首轮输入。这与 Chat 兼容层的做法一致，不伪造 CLI 的 assistant 消息，也不重放历史工具。历史图片以编号占位标记位置，并作为独立图片块附在文本记录之后，不把 base64 编码当作提示词文本。文本历史以引用形式提供，思考块不进入记录，thinking 也不跨会话保留。

支持 `max_tokens`（必填正整数）、`temperature`（0–1）、`thinking`（见下文「思考内容」）、`tool_choice: {"type":"auto"}`、`output_config.effort`（low/medium/high/xhigh/max）和 `stop_sequences`（见下文「停止序列」）。`metadata` 为调用方注记，不转发给 CLI。不支持缓存控制、独立音频附件、以 assistant 消息结尾的预填历史、强制工具选择、其他采样参数、输出 schema、上下文压缩或未定义的客户端扩展。未知字段严格拒绝，不静默丢弃。

### Messages 文件与视频输入

文件和视频只在原生 `/v1/messages` 路径接入，覆盖首轮、历史、工具结果和孤立回合恢复。支持 UTF-8 文本/代码、PDF、DOC/DOCX、XLS/XLSX、PPT/PPTX、MP4/MOV/WebM。PDF 以 `document` 输入，工具返回的 PDF 需要页图和文字时默认使用内嵌 PDFium。Office 默认提取正文、表格或幻灯片内容，也可配置 LibreOffice 转 PDF。视频通过 FFmpeg 采样画面并由本地 whisper.cpp 转录音轨。完整请求示例、本地 YAML、限额与未验收范围见 [附件说明](../attachments/README.md)。这不代表 OpenAI Chat/Responses 兼容层或原版客户端 UI 已开放这些格式。

### Messages 图片输入

`/v1/messages` 接受 user 消息及 `tool_result.content` 中的 `image` 块，来源必须为 `{"type":"base64","media_type":"image/png","data":"..."}`，媒体类型支持 JPEG、PNG、GIF、WebP。编码必须有效且非空；实际图片格式、尺寸和模型可接受性由 CLI/上游校验。图片沿用整个原生请求 32 MiB 上限，不额外落盘，也不进入日志。URL 来源明确返回 400，Agent 不抓取调用方提供的地址。

有图的新会话通过 `--input-format stream-json` 发送包含原生 image 块的 user 信封；单条提问保留文本和图片的原始顺序，完整历史及孤立工具回合恢复保留图片编号与对应图像。存活会话的图片工具结果转换为 MCP image 内容（`data`、`mimeType`），文本、图片顺序和 `is_error` 保留。纯图片工具结果也支持。纯文本请求保持原有 CLI 输入方式。OpenAI Chat/Responses 兼容层的图片限制仍按前两节执行。

输入形状依据 [Claude 官方结构化输入文档](https://code.claude.com/docs/en/agent-sdk/streaming-vs-single-mode)。也核对了 [CLIProxyAPI 的图片及工具结果转换](https://github.com/router-for-me/CLIProxyAPI/blob/01b24f1f95dc9b309765212c52b25b25e005ff01/internal/translator/claude/openai/chat-completions/claude_openai_request.go#L496)：参考其保留结构化图片内容的方式；该项目的 [Claude 执行器](https://github.com/router-for-me/CLIProxyAPI/blob/01b24f1f95dc9b309765212c52b25b25e005ff01/internal/runtime/executor/claude_executor_execute.go#L19) 直接访问 Anthropic HTTP API，本运行时继续由本机 CLI 管理订阅登录与推理。

图片支持需要更新并重启承载该 Claude 运行时的 Agent；Gateway 的现有原生 Messages 隧道无需修改。默认测试覆盖跨两个 Gateway 的 mTLS 首轮、JSON/SSE 工具续接、历史图片、工具返回图片与历史完整性。真实 CLI 看图测试为 `AISW_CLAUDE_LIVE_TEST=1 go test ./service/aiServeWeaveAgent/claudecode -run '^TestLiveMessagesImages$' -count=1 -timeout=180s -v`，可用 `AISW_CLAUDE_MODEL` 选择模型；此前图片专项验证时缺少可用订阅登录，真实图片理解仍未验收。

Gateway 与 Agent 不设置固定的输出 token 上限，客户端指定的数值原样传给 CLI 的 `CLAUDE_CODE_MAX_OUTPUT_TOKENS`；实际可用上限由 CLI、模型和账户能力决定。请求大小、响应大小与执行超时等资源边界仍然生效。此行为需要同时更新 Gateway 并重启 Agent。

## 思考内容

本节描述兼容桥接路径（见「未带 safeguards 的原生直通」最后一段）；原生直通与带安全上下文的请求保留原始思考配置和历史，由上游校验及执行。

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

并行工具只允许可通过名称和规范化参数区分的调用；同轮同名同参数会明确失败，因为公开 MCP 回调没有原生 tool ID，不能可靠消歧。工具仅在调用方执行；Agent 临时目录内无用户项目，内建执行工具、hooks、memory、浏览器与其他 MCP 均关闭。

## 终止原因与故障排查

以下常驻 CLI 和 409 续接说明适用于兼容桥接（MCP）路径；原生直通与带安全上下文的请求每轮独立，不使用该续接绑定。

CLI 返回的 `max_tokens`、`stop_sequence`、`refusal` 和 `model_context_window_exceeded` 作为终止响应传给客户端，保留原始 `stop_reason` 与已生成内容；收到完整 `message_stop` 后停止该 CLI，避免 CLI 的自动恢复续写越过调用方的输出边界。`tool_use` 仍保留原进程等待工具结果。自然结束 `end_turn` 继续校验 CLI 最终成功结果和退出状态。`auth_status`、`tool_progress`、`tool_use_summary`、`prompt_suggestion` 与非初始化 `system` 生命周期通知在结果前后均只由本机消费，不进入公开回复；成功结果后的额度通知也不推翻已完成的结果。结果前的额度拒绝仍参与失败分类。通知不能替代模型回复或成功结果；新的初始化、额外模型输出、重复结果和 `conversation_reset` 仍明确拒绝，不能把语义变化当成普通通知忽略。`keep_alive` 同样只是通知。

2026-11-18 起，对 CLI 不认识的内容，原生回合与兼容桥接回合分开处理：

- **原生回合**：新版 CLI 新增的顶层事件类型直接跳过（结果之前或之后都一样），回合结束日志记下跳过的数量 `ignored_cli_events`。原生回合的模型输出只经 `stream_event` 到达，其顺序仍照常校验，所以这些事件不含调用方需要的内容。`stream_event` 中不认识的事件类型、增量类型与停止原因原样转发，与 Messages API 的约定一致：API 可能新增事件，由客户端跳过不认识的。不认识的停止原因按终止原因处理，转发后停止 CLI。仍会让回合失败的有：`conversation_reset`、`control_request`（会等待答复），以及流中的 `error` 事件（随后附带截获的上游应答）。
- **兼容桥接回合**：继续拒绝一切未知内容，因为它要自行重建回复内容。事件分类参考 [Agent SDK 类型](https://code.claude.com/docs/en/agent-sdk/typescript)。

本机 CLI 设置失败、启动失败、非法流、失败结果、工具隔离失败、异常退出及缺少结果按 `upstream_error` 报告（响应开始前 HTTP 502，SSE 已开始时以错误事件结束），避免将 Agent 故障误报为调用方请求 400；诊断分类仍保留，且不因此开启自动重试。实际捕获的上游 400/429/529 及错误文档继续按上游返回，能力拒绝仍保留客户端恢复分类，超时仍为 504。

失败时 Agent 记录 `Claude Messages round failed`，包含 `runtime_id` 和固定的 `reason` 分类（如 `cli_protocol`、`cli_result`、`cli_exit`、`missing_result`、`unsafe_tools`）；CLI 事件解析器拒绝时额外记录 `cli_event_line` 与固定的 `cli_event_error`（如 `unsupported_stop_reason`、`ambiguous_tool_call`）。CLI 写过标准错误时，记录其最后 8 KiB 归入的固定分类 `cli_stderr`（如 `login_required`、`unknown_option`、`config_invalid`、`disk_full`、`out_of_memory`，无法识别时为 `other`）。CLI 拒绝启动时，记录它给出的 `startup_failure_reason`，字段为 `cli_startup_failure`（如 `proxy_invalid`、`config_file_invalid`）；为此每个 CLI 进程都带 `CLAUDE_CODE_STARTUP_FAILURE_RESULTS=1`。已观察到的失败即使遇到调用方断开，也会记录分类。这些字段不包含消息内容、工具参数、CLI 原始输出或任意错误文本。公开错误仍隐去底层细节。

同一账户的多个 CLI 进程共用一份登录，而刷新令牌只能使用一次，并发刷新时会有进程失败（[官方 issue #24317](https://github.com/anthropics/claude-code/issues/24317)，[错误说明](https://code.claude.com/docs/en/errors)）。2026-11-18 起有两项处理：

- CLI 报告「另一个进程正在刷新登录」（`another Claude Code process is refreshing it`，出现在合成错误消息或错误结果中）时，记为 `reason=login_refresh_busy`，按可重试的 `backpressure` 报告，Gateway 在首个事件之前换下一个候选。以前这种情况记为 `cli_result`，以 502 应答并计入熔断。只匹配 CLI 自己的错误（带 `error` 字段的合成消息或错误结果），不匹配模型输出。
- 推理请求被取消（客户端断开、超时、会话回收、运行时关闭）时，先向 CLI 进程组发送 SIGTERM，2 秒后再发 SIGKILL，让正在刷新登录的进程有机会保存新令牌，不至于留下已作废的旧令牌。Claude Code 2.1.326 收到 SIGTERM 后约 0.55 秒退出。回合正常结束（包括工具回合的终止）与隔离失败仍立即终止：此时 CLI 已经空闲，或者必须立刻停止；而终止事件要等进程退出后才发给客户端，改成 SIGTERM 会让每个工具回合慢半秒。
- 每个 CLI 进程都带 `CLAUDE_CODE_OAUTH_401_WAIT_MS=30000`：访问令牌刚被另一个进程轮换、请求收到 401 时，CLI 在凭据存储中等待新令牌，而不是直接失败。这个变量不在官方文档中，是从 Claude Code `2.1.326` 的程序里确认的；不认识它的 CLI 行为不变。登录确实过期时，每个请求最多多等 30 秒。尚未在真实并发刷新中验收。

2026-11-11 起，`unsafe_tools` 同样附带事件行号，并区分 `unexpected_local_tool`（CLI 初始化注册了不允许的本机工具）、`undeclared_upstream_tool`（桥接回合中上游返回未声明的工具名，或原生回合中返回未声明的本机 CLI 工具名）和 `missing_upstream_tool_id`（工具调用缺少 ID）。三类拒绝继续保留，公开错误按上段的后端失败规则处理。查看运行中 Agent 的实际 `-log-file`；旧手动运行的 `/tmp` 日志可能已停止更新，不能与后来启动的 LaunchAgent 混用。

进入生成回合之前拒绝请求时，Agent 另记录 `Claude Messages request rejected`，带 `runtime_id`、错误码和固定的 `reason`。续接历史、配置、归属、忙碌状态、结果数量、额外内容、重复结果及已消费结果分别分类；配置不匹配另带 `config_changes`，只列出 `system`、`tools`、`max_tokens`、`api_version` 等变更字段名，不含值、哈希或身份凭据。`invalid_config` 是运行时错误分类，并不特指 YAML 配置错误。入口拒绝的公开错误也携带本地运行时 ID，便于关联 Gateway 日志。此诊断需更新并重启 Agent，Gateway 无需修改。

原生回合的结束日志还带有各阶段耗时、上游连接等待以及进程 CPU 与内存（2026-11-18 起），字段、指标与离线基准见 [Agent README「本机 CLI 回合分段计时」](../README.md#本机-cli-回合分段计时)。

Agent 的生产 Messages 入口为每个已接纳回合记录 INFO 级 `Claude Messages round started` 和 `Claude Messages round finished`，共同携带本地随机 `round_id`、`runtime_id` 与 `message_path`。`native_safeguards` 表示本轮进入带安全上下文的原生路径，`native` 表示未带 `safeguards` 的原生直通，`mcp_bridge` 表示兼容桥接。结束日志包含 `outcome`（`completed` / `failed` / `canceled`）与 `safeguard_status`：`available`、`unsupported`、`unavailable`、`missing`（未收到对应结果）、`unknown`（未来状态）、`invalid`（结果形状异常）、`mixed`（同轮出现不同状态）；`native` 与 `mcp_bridge` 为 `not_requested`。只观察已投递结果，不改写判定或将 `available` 等同于工具已获准；不记录提示词、历史、工具参数、工具 ID、判定原因或凭据。客户端设为 `1` 后应结合这两个字段检查实际路径及上游支持状态。新增日志需更新并重启 Agent，Gateway 无需修改。

手动用 `go run` 启动时，日志默认写到终端，不会自动生成部署脚本使用的 `agent.log`。可用 `go run . -config /绝对路径/agent.yaml -log-file /绝对路径/agent.log` 留存日志，再查 `Claude Messages request rejected` 和 `Claude Messages round failed`。对齐日志时使用时间戳自身的 UTC 偏移，例如 Agent 的 `21:03+09:00` 与 Gateway 的 `12:03Z` 是同一时刻。

客户端的 `native Messages stream failed` 只能说明流已开始后失败，不能据此区分协议、进程或上游问题。流开始后响应已是 200，Gateway 的访问日志与请求检索都记为成功，失败原因只在 Gateway 的 WARN 日志 `native Messages relay failed` 中：`reason` 为发给客户端的错误文案，`last_event` 为失败时最后解析的事件类型（如 `message_delta` 表示该事件本身被拒绝），`error` 为隧道或 Agent 一侧的服务端错误（Gateway 自己拒绝事件时没有该字段），另带 `request_id`（与响应头 `X-Request-Id` 相同）、`node_id`、`runtime_id`、`received` 与 `stream`；客户端主动断开（如 Claude Code 中按 Esc）只记为 DEBUG。已透传的上游错误记为 `native Messages upstream error passed through`，不会再记 relay failed。工具结果已经投递或应用情况不确定时，Gateway 会消费本轮续接，重试同一批工具结果可能返回 409 `Messages continuation unavailable`；这个错误与前一次流失败需要分开判断。排查时按同一时区对齐 Agent 与 Gateway 日志，并结合请求 ID、运行时和上述错误分类定位；新建会话可以避开旧续接，但不能修复原始流故障。

## 生命周期与限额

以下等待工具、历史恢复、原节点绑定及每回合 64 个 ID 限制适用于兼容桥接（MCP）路径。原生直通与带安全上下文的请求共用运行时并发名额和请求/响应大小限制，每轮结束回收 CLI。

每个运行时的 CLI 会话并发默认值和上限均为 8。Go 适配器的 `runtime.Config.MaxConcurrent` 设为 1～7 可调低该运行时的上限。推理、计数和后台检查共同受登录目录的 8 个名额限制。等待调用方送回工具结果最多 1 小时，CLI 生成阶段无输出最多 10 分钟（与 CLI 自身的 API 请求超时一致；CLI 每输出一行即重新计时，持续输出的长回合不受限），会话总寿命 24 小时；超时的会话被回收后，其续接按孤立回合从文本记录恢复。名额已满时淘汰等待工具结果最久的空闲会话来开启新会话（它之后的续接同样从文本记录恢复），没有可用名额时答复会话已满。计数不会淘汰等待工具的会话。与 Messages API 一样，消息、工具、内容块、停止序列、每回合工具调用与并行工具调用的数量都不设上限。原生请求最多 32 MiB（与 Messages API 自身的请求上限一致），CLI 单行最多 256 MiB（仅防范进程异常）；Gateway 侧单次响应最多 64 MiB、续接每回合最多 64 个工具调用。流式事件逐条传递，使用同步背压。

新会话（包括下面恢复孤立回合开启的新会话）的首轮可以换节点。Gateway 的候选按隧道空闲槽排序，看不到 Agent 的 CLI 会话名额，所以首个事件到达之前，如果节点答复会话已满（`backpressure`）、运行时正在关闭（`runtime_closed`）、账户额度耗尽（`rate_limited`，附带恢复时长，见 [额度耗尽与限流](../README.md#额度耗尽与限流)）或带可重试标志的错误，调度器会依次尝试下一个候选。请求格式不合法等错误不换节点。续接不换节点，只有一个例外：原节点在首个事件之前答复 `rate_limited` 时，Gateway 在同一次请求中按新会话把该回合交给别的账户，由新节点从文本记录恢复（与孤立回合相同），见 [Gateway STATUS](../../aiServeWeaveGateway/STATUS.md)。

Redis 原子保存工具 ID 的完整集合、租户/Key、公共模型及原节点/runtime/实际模型，TTL 1 小时（与 Agent 等待工具的时限一致），不保存消息或工具结果；续接成功后保留已使用标记 24 小时。每次续接重新认证，除上述额度耗尽的情形外不换节点、不自动重试；已应用或结果不确定的工具结果不可重放。Agent 另外在本地记住已投递的工具 ID 24 小时（最多 8192 个，超出丢弃最早的），会话结束后重放同一批已投递的结果仍被拒绝（孤立回合的恢复不属于投递，见下文）。HTTP 断开取消未完成回合；正常完成的工具回合保留进程等待下一请求。Agent 关闭、会话超时及 CLI 退出会清理进程组、MCP 监听和临时文件。

Agent 按最近一轮实际公开的 `tool_use` ID 集合校验结果数量和归属。`pending` 邮箱可暂时保留已投递、但尚待迟到 MCP 回调取走的旧结果；这些旧邮箱不计入新一轮待决工具数量，也不会因开始新一轮而被清空。连续多轮与迟到回调已有跨两个 Gateway、真实 mTLS 隧道和模拟 CLI 的回归覆盖；原来按全部邮箱数量检查会产生的 `continuation_tool_count_mismatch` 已在本地复现并修复，真实长任务仍需更新 Agent 后验收。

`anthropic-beta` 按功能集合比较，顺序、逗号旁空格及重复项不影响续接；[官方 beta 文档](https://platform.claude.com/docs/en/api/beta-headers#multiple-beta-features)支持逗号列表与重复请求头。实际增加或删除功能时，只有归属、完整历史、本轮完整工具 ID 集合以及其他会话配置均匹配，才会终止旧 CLI，使用新 beta 设置开启新 CLI，并从包含已执行工具结果的完整记录恢复；不会把这些结果同时投递给旧 CLI。恢复采用与孤立回合相同的文本记录及媒体输入方式，效果可能略逊于保留原进程。API 版本变化及其他配置/历史不匹配仍明确拒绝，不会把新协议设置静默应用到旧进程。

续接失败按原因区分：

- 孤立回合（Gateway 租约已过期，或 Agent 重启、会话超时、CLI 已退出，没有任何会话还持有这些工具 ID，且这些 ID 未投递过）：不再返回 409，而是开启新会话恢复。新会话把完整历史连同最后的工具结果渲染成文本记录，提示 CLI 从这些结果继续任务、不要重复这些调用；工具已在调用方执行，不会重复执行。新会话看到的是文本记录而不是原进程上下文，效果可能略逊于原会话。租约仍有效时请求回到原节点恢复；租约已过期时按新会话调度到任一节点。恢复不触及存活的 CLI，因此不记录状态：与无状态的 Messages API 一样，以同一批孤立结果结尾的请求可以重复发送——回合失败后的重试，或客户端并发的旁路请求（Claude Code 会复用同一段历史）——各自开启新会话，不会被当作重放拒绝。
- 已消费（重放）或被并发认领：返回 409 `continuation_unavailable`。
- 会话还在，但历史、工具或归属不匹配：返回 400，租约保留，客户端修正后可以重试。
- 仅 beta 功能集合变化、其余匹配：按上述方式在原节点重建 CLI 并恢复，Gateway 无需修改。
- 节点失联：返回 503，租约同样被消费。

以上行为需要同时升级 Gateway 和 Agent。只升级 Gateway 时，旧 Agent 仍拒绝多轮追问，重启后的续接仍是 400；只升级 Agent 时，多轮追问可用，但重启后的续接会被旧 Gateway 报成 503。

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
