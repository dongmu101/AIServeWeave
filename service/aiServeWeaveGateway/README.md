# AIServeWeave Gateway

Messages 会话亲和按会话稳定选择同优先级加权目标。原生请求可用首轮用户输入摘要回退，显式会话 ID 优先。Claude Code Agent 用量可带前缀诊断，升级前先更新控制面。见[配置和升级说明](../../docs/claude-agent-usage.md)。

## Claude Code VS Code 验证

[本机实验池](../aiServeWeaveAgent/README.md#claude-code-官方-vs-code-扩展)通过 `claude_vscode` 发布 `aisw-vscode-echo`，供隔离测试环境的 Chat Completions 和 Messages 入口验证单轮 JSON、SSE。客户端仍使用 Gateway 鉴权。该模型只返回模拟回显，不应用于计费。

插件回源请求携带 `X-AISW-VSCode-Hop: 1`，代理须保留该头。Gateway 检测到该头就从模型目录、调度候选和离线等待判断中排除所有 `claude_vscode` 实例，其他后端仍按原权限调度。该头不提供任何权限。请求可能已交给插件时，Gateway 不会因超时、连接中断或上游错误自动换节点重放。

## Codex 与 Responses 请求地址

Codex 和 CC Switch 推荐将 API 请求地址填为 `https://<网关域名>/v1`。在 CC Switch 中选择「Responses（原生）」并关闭「完整 URL」，客户端会请求 `POST /v1/responses`。

如果客户端只填了网关根地址，Gateway 也接受 `POST /responses`。两个入口共用鉴权、限流、计费和请求日志，均支持普通响应与 SSE 流式响应，无需重定向。此别名仅适用于 Responses，获取模型列表仍使用 `GET /v1/models`。

Codex Agent 支持[进程和会话复用](../aiServeWeaveAgent/codexcli/README.md#进程和会话复用)。Gateway 对有租户和密钥标识的已验证请求，将两者与显式会话头一起计算摘要，通过隧道传给 Codex 运行时。会话头按 `X-Session-Id`、`Session_id`、`Conversation_id` 的顺序读取，最长 512 字节。建议每个对话使用唯一且稳定的值。没有会话头时仅传身份摘要，用于工具续接隔离。`prompt_cache_key` 仍可用于路由亲和，不能单独用于复用已完成的线程。静态密钥或匿名模式仅支持一次性工具续接。升级无需修改客户端工具格式或数据库。

Responses 合并 `tools` 和 `input` 中的 `additional_tools`，按[客户端工具兼容层](../../common/clienttools/README.md)的规则转换声明、指定工具和历史。使用 `tool_choice` 指定命名空间内的工具时，应同时传入 `namespace` 和 `name`。普通响应和流式响应都会按声明还原工具类型和原名。

工具声明完全相同时只注册一次。函数或自定义工具缺少名称、同名声明存在不同定义、不同类型或命名空间的工具转换后重名时，Gateway 返回 HTTP 400。例如顶层 `functions__exec` 和 `functions` 命名空间下的 `exec` 会映射到同一个后端名称，客户端应只声明其中一个或改名。

支持 [Responses 客户端工具搜索](../../common/clienttools/README.md#客户端工具搜索)。声明 `type=tool_search` 和 `execution=client` 后，Gateway 隐藏未加载的 `defer_loading` 工具。客户端收到 `tool_search_call` 后，用相同 `call_id` 返回 `tool_search_output` 和工具定义。搜索调用的参数是 JSON 对象。普通响应和 SSE 的完成项形状相同。搜索结果可随完整历史或 `previous_response_id` 续接。

Gateway 不提供服务端托管搜索。原生 Messages 候选中包含工具集合固定的 `kind: claude` 时，动态搜索请求返回 400。后端返回无效搜索参数时，普通请求返回 502，流式请求发送 `response.failed`，本轮不写入持久历史。

回传工具结果时，`function_call_output.call_id` 应与对应的 `function_call.call_id` 一致。客户端漏传、传空白字符串或 `null` 时，两个入口按以下规则处理。

- 同一组相邻的函数调用和结果中，若只有一个调用和一个结果尚未配对，Gateway 补用该调用的 ID。并行调用按已有 ID 配对，不按结果顺序猜测。
- 输入含非空用户消息、未使用 `previous_response_id`，且其余调用和结果在每轮内都已一一配对时，Gateway 忽略多出的无 ID 结果，返回响应头 `X-Gateway-Ignored-Input-Items: function_call_output`。助手消息与已配对的工具历史会保留。被忽略的内容不会发给模型或存入会话。
- 其余无法配对的情况仍返回 400。请保留原始 `call_id`，不要用结果项自身的 `id` 代替。运维可在请求日志的 `error_detail` 查看无关联结果数 `unlinked`、检查中发现的待配对调用数 `pending` 和拒绝原因 `reason`。使用 `previous_response_id` 时，在加载历史前即拒绝无关联结果。

### Responses 缓存用量

两个 Responses 入口的普通响应、`response.completed` 和 `response.incomplete` 都在响应对象的 `usage.input_tokens_details.cached_tokens` 返回后端报告的缓存读取量。它已计入 `usage.input_tokens`。仅当读取量大于零且不超过输入总量时输出该明细。字段缺失时，可能没有命中，也可能是后端没有上报有效值。

按输入 token 统计命中率时，用同一范围内的缓存读取总量除以输入总量。Agent 日志中的 `codex_reuse` 记录进程和线程复用情况，与上游缓存读取量分开统计。

### Codex CLI 思考摘要

当请求实际由 Codex CLI 处理且上游返回摘要时，两个 Responses 入口都会把摘要放在 `reasoning` 输出项的 `summary` 数组中，元素类型为 `summary_text`。流式客户端按 `item_id` 和 `summary_index` 接收 `response.reasoning_summary_part.added`、`response.reasoning_summary_text.delta`、`response.reasoning_summary_text.done` 和 `response.reasoning_summary_part.done`。完成项保留同一份摘要，客户端拼接增量后无需再次追加完成项。

`reasoning.effort` 向模型提示推理强度。能否看到摘要还取决于上游是否返回摘要以及客户端是否展示。Gateway 不根据 token 用量生成摘要。其他后端继续使用 `reasoning_text`，Chat Completions 仍使用 `reasoning_content`。修复摘要显示只需更新 Gateway。

## 公开模型 ID 与响应头

路由改写模型名后，Chat 的普通响应和流式分块使用请求的公开模型 ID。对 `claude_code_agent`，Gateway 还通过隧道向 Agent 传递客户端选中的公开 ID，供自我介绍和原生 Messages 使用。先升级 Gateway，再升级 Agent，无需修改 YAML。旧版 Agent 会忽略新增字段。

该适配器会过滤上游思考块和响应头，详见 [模型自我介绍](../aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md#模型自我介绍)。CLI 忽略输出上限时，Gateway 保留 `X-Gateway-Ignored-Parameters` 和 `Warning: 299 - "output token limit is not enforced"`，提示中省略后端名称。

## 对话违规检查

Gateway 默认在调度前检查所有模型的 Messages、Chat Completions、Responses、Gemini 文本生成请求，流式和非流式共用规则。无需新增文件、Redis 或本地审核模型。升级并重启 Gateway 就会启用拦截。已有 Agent 和控制面 YAML 不需要修改。

**公网部署请配置鉴权。** 设置 `-control-plane-addr` 时由控制面校验密钥。未接控制面时 Gateway 使用 `-api-keys`。两项都为空时按本地开发模式允许匿名访问，违规检查仍生效，但无法跨请求累计同一身份的行为。

- 默认策略检查用户文本和系统、开发者指令。直接命中明确的拒绝短语，或同一请求中同时出现提取模型输出和训练模型的意图时，返回 HTTP 403。单独讨论“蒸馏”或模型训练不触发该组合。历史用户消息只检查完整组合和直接拒绝短语。
- 在 10 分钟固定窗口内，同一身份针对模型的辱骂在第 3 次开始拒绝，明确批量提取回答的短语在第 5 次开始拒绝。每类只计算请求末尾用户消息一次，普通问题照常放行。窗口从该类首次命中开始。客户端重新提交请求会重新计数。
- 计数按租户和 API Key ID、Studio 用户或已验证的静态密钥区分。无身份请求只检查本次输入。设置 `-redis-addr` 后由各副本共享计数。未配置或不可用时使用单副本内存计数，最多 4096 个计数项，满时淘汰最早到期项。重启后本机计数清零。
- 检查模块不保存提示词、回复、原始密钥、客户端 IP、语言或位置。Redis 只保存带过期时间的摘要键和次数。命中日志仅标记是否拦截。原有的会话存储设置独立生效。
- 拦截发生在发往 Agent 及开启 SSE 之前。Messages 返回 `permission_error`，OpenAI 接口返回 `content_policy_violation`，Gemini 返回 `PERMISSION_DENIED`。响应不回显命中内容。

要调整策略，给 Gateway 启动命令追加 `-moderation-config /path/to/moderation.yaml`，参考[完整默认值](moderation.example.yaml)。只想试运行时可仅写以下两行。

```yaml
moderation:
  mode: observe
```

`enabled` 默认为 `true`，设为 `false` 可关闭。空文件、`{}` 和只写部分字段都继承默认值。指定的配置路径不存在、字段未知或策略无效时启动报错。配置文件限单个 YAML 文档、1 MiB，修改后重启生效。

`block_words` 追加拦截短语，`allow_words` 只豁免其覆盖的命中。两表共最多 10000 项，每项 1 到 255 个字符。使用 go-swd 的自定义中英文词库，未加载通用敏感词表。`block_when` 是由运维提供、启动时编译的 Expr 布尔表达式，最长 1024 字节。覆盖它会替换默认判断。可用字段为 `Blocked`、`Extraction`、`Training`、本次命中对应的 `Abuse` 和 `Batch` 次数，以及阈值 `AbuseLimit`、`BatchLimit`。

规则只能识别部分明确的文字模式，可能误判引用和讨论，也可能漏过改写、分散请求和未说明用途的数据收集。检查不解析附件、图片、音频、工具返回或模型回复，也不覆盖单独的 Token 计数和非对话端点。它不能判定下游实际训练用途或保证符合全部上游政策。

## Claude 5.6

订阅桥接按实际选中的模型转换思考参数，适用于 Chat 的 `reasoning_effort`、Responses 的 `reasoning.effort` 和 Messages 的 `output_config.effort`。5.6 支持 `low / medium / high / xhigh / max`。省略档位时由上游决定。原生 Messages 会保留签名历史，见 [Agent 思考内容](../aiServeWeaveAgent/claudecode/README.md#思考内容)。

Messages 的 `claude-opus-5-6(high)` 和只指向 5.6 的别名后缀使用自适应思考，不受旧版 1024 token 预算下限影响。混合目标别名沿用旧后缀规则，建议改用请求体中的 `thinking: {"type":"adaptive"}` 和 `output_config.effort`。带安全策略时后缀仍只用于解析模型名。已有指向 5.5 的别名不会自动切换。

## Claude Code 客户端隐私

Gateway 选中 `kind: claude` 后，在发送隧道请求前移除客户端元数据、IP、时区、搜索定位及扩展请求头。客户端协议头只传递经过校验的版本和 beta 选择。Gateway 和 Agent 共用过滤规则，按协议位置保留工具参数、动态工具定义和 MCP 工具的禁用配置。两端都需更新，避免旧版本提前删除这些数据。若原始 Messages 文档存在重复键、安全策略含识别出的客户端隐私字段，或出现未经审核的顶层扩展，Gateway 返回 HTTP 400。其他后端继续按各自的协议处理请求。详见 [Agent 客户端信息隔离](../aiServeWeaveAgent/claudecode/README.md#客户端信息隔离)。

## DeepSeek Harness 与其他客户端

Harness 的主请求和异步标题请求与其他客户端遵循相同的模型路由、能力、节点权限、账号租约和限额。Gateway 不根据 `User-Agent` 或 `X-DSH-Attribution` 排除订阅节点。已授权且具备所需能力的 `kind: claude` 节点可单独提供服务。只有声明计数能力的运行时才会收到精确计数请求。已有的 [Anthropic API 后端](../../common/runtime/anthropic/README.md) 仍按配置参与选路，按该后端计费。

使用 Gateway Key 和 `anthropic-messages` 协议。若另设标题模型，请检查它的可用路由。订阅工具续接也执行账号授权和隐私过滤，旧会话缺少运行时类型时会核对当前节点。工具对应关系见 [Agent 工具名称规则](../aiServeWeaveAgent/claudecode/README.md#cli-版本与工具隔离)。

### Claude CLI 订阅的执行路径

Gateway 在首次派发前[选择执行路径](httpapi/claude_messages_route.go)。对 `kind: claude` 订阅，只有识别为 Claude Code 官方客户端的请求可以使用原生路径。外部协议仍为 Anthropic Messages JSON 或 SSE。

| 请求 | 订阅执行方式 |
| --- | --- |
| Claude Code 官方 CLI、官方 VS Code 插件 | 节点支持时走 `native`。带有效非空 `safeguards` 的请求保留完整策略，在 Agent 记为 `native_safeguards`。 |
| DeepSeek Harness、其他第三方客户端、SDK、未知或缺少标识的客户端 | 主请求和标题请求都只能走 `mcp_bridge`。缺少共享 Redis 会话存储时返回 503。 |
| 桥接工具续接 | `toolu_aisw_` 按租户、调用方、模型和工具 ID 集合认领原会话。切换客户端后继续走桥接。 |

Gateway 要求同时具备单个 `User-Agent`（首个产品名为 `claude-cli`、`claude-code` 或 `claude-vscode`）和单个 `X-Claude-Code-Session-Id`。会话 ID 按带连字符的 36 位非零 UUID 格式检查。缺失、重复或格式异常时按第三方处理，通用会话头和 `metadata.user_id` 仅能提供调度线索。`X-DSH-Attribution` 标明 `deepseek-harness` 时优先按第三方处理。请求头只用于协议适配，身份和权限由鉴权流程校验。

客户端会话 ID 在 Gateway 内用于识别、会话亲和哈希及短时诊断标签。发往 Claude 订阅的隧道请求会过滤客户端 `metadata`，并排除 `X-Claude-Code-Session-Id`、`X-Claude-Code-Agent-Id` 和 `X-Claude-Code-Parent-Agent-Id`。详见[客户端信息隔离](../aiServeWeaveAgent/claudecode/README.md#客户端信息隔离)。

桥接将自适应思考转换为预算，关闭提示词缓存，保留客户端工具名。自定义工具支持 `defer_loading`；桥接时延迟工具从一开始就注册给 CLI，模型未加载就调用也能到达客户端。空数组和 null 表示未启用 `safeguards`。第三方订阅请求使用非空策略、服务端工具、严格工具、强制工具选择、结构化输出、上下文管理或原生工具续接时，无法桥接的请求返回 400。原生工具结果需要由原生客户端续接。

对于同名模型，订阅运行时 `claude` 和 API 运行时 `claude_code_agent` 独立参与调度。非空 `safeguards` 要求 `anthropic_messages_safeguards`，兼容只声明 `anthropic_messages` 的旧版 Claude 订阅节点。若同时携带推理扩展头，同一候选还须支持 `anthropic_messages_protocol_headers`。API 上游须[显式启用服务端安全检查](../aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md)。先升级 Gateway，再升级 Agent。

同一模型配置了多种 Messages 后端时，优先按调度顺序选择。桥接无法表达的请求可交给获授权的其他 Messages 后端，按相应后端计费。已选用的 API 原文只发给非订阅后端，桥接文档只发给匹配的运行时。Claude 订阅返回 429 后停止本次派发。

本次调整只需升级 Gateway。按 `request_id` 查询 `Messages route` 的 `path` 和 `reason`。路径包括 `native`、`mcp_bridge`、`api` 和 `rejected`。拒绝原因中，`native_tool_type` 表示非自定义工具类型，`native_tool_strict` 表示严格工具约束，`native_tool_extension` 表示桥接无法处理的工具扩展。消息内容的拒绝原因有 `native_content_type`（服务端工具等原生块）、`native_content_source`（图片或文件不是 base64）、`native_content_citations`、`native_content_caller`、`native_content_system`（无法理解的 `system` 轮次）和 `native_content_malformed`。历史中调用过的工具不必在本次请求中声明。对照 Agent 的 `Claude Messages round finished` 查看实际执行路径。主请求和异步标题请求有独立的请求编号。

## Claude Code 订阅请求排查

在 Gateway 和 Agent 的 JSON 日志里按响应头 `X-Request-Id` 对应的 `request_id` 检索。每次客户端重试会得到新 ID。若只有报错时间，先按时区、路径 `/v1/messages` 和 HTTP 状态码筛选 Gateway 的 `request` 记录，再查同一 ID 的 `dispatch failed` 和 `scheduler dispatch decided`。

| 现象 | 定位方法 |
| --- | --- |
| 400，`stage=gateway_filter` | 该次派发在进入隧道前被拒。查看 `filter_reason`。其中 `safeguards_rule_roots_session` 表示安全策略的规则根目录不符合路径格式。旧版会拒绝此字段的所有值，需同时升级 Gateway 和 Agent。`safeguards_client_context` 表示其他客户端信息，旧版还会误拒 VS Code 入口发送的 `artifacts.session`，需同时升级 Gateway 和 Agent，`unknown_top_level_field` 表示未审核的顶层字段，`ambiguous_original_json` 表示原始 JSON 有重复键等问题。 |
| 400，`stage=claude_cli` | 按 `rejection` 查 CLI 拒绝分类，如 `context_management`、`beta_header`。若返回 `capability_rejected: thinking_type:disabled`，模型拒绝关闭思考，调用方可按模型能力省略该设置或选择 adaptive。再查 Agent 的同一请求。 |
| 413、422 | Agent 的 `settings_oversized=true` 表示本地 CLI 设置超出 2 MiB。检查历史、媒体与工具字节数。上游拒绝按 `status` 与 `rejection` 区分。 |
| 503，`code=subscription_unavailable` | 订阅登录或模型权限暂不可用。核对 Agent 记录的 401、403 和现有账号暂停状态。 |
| 529，`overloaded_error` | 上游过载，本次订阅派发结束。不会将其计为额度耗尽或切换账号重放。 |
| 504、502 | 分别检查超时与未识别的 CLI 失败或事件协议异常。 |
| 429，`code=rate_limited` | `stage=agent` 表示 Agent 返回限流，`stage=gateway_cooldown` 表示候选仍在冷却。调度记录的 `runtime_model` 是解析别名后的模型，`cooldown_ms` 是当时剩余的冷却毫秒数。失败记录仅在有等待时长时附带 `retry_after_ms`。 |
| 429，`code=backpressure` | 查并发、排队及 Agent 的 `reason`。单凭 HTTP 429 无法判断订阅额度是否耗尽。 |
| 400，`stage=gateway_schedule`、`code=unsupported_safeguards` | 有可用的 `claude_code_agent` 能处理普通原生请求和所需扩展头，但路由不支持服务端检查。Gateway 返回点名 `safeguards` 的 `invalid_request_error`，不代删策略或重发。支持[客户端回退](https://code.claude.com/docs/en/llm-gateway-protocol)的 Claude Code 可自行改用独立分类请求。检查下一条请求是否成功。 |
| 503，`stage=gateway_schedule`、`code=node_unavailable` | 原生 Messages 没有符合条件的节点。响应列出请求所需能力，日志字段为 `required_capabilities`。按 `model`、`guarded` 和时间检查节点发布的模型、能力以及 Agent 的 `Claude Code login check failed`。隧道连接正常时，Claude 运行时仍可能未就绪。这类请求没有派发到 Agent。 |
| 404，`no node can serve this request` | 按 `request_id` 和 `model` 核对模型可见性及路由。无可用节点时，同一客户端发出的其他模型请求可能走 Chat 兼容路径并返回 404。 |

Claude 的 429 响应保留 `rate_limit_error`。有等待时间时，错误消息和 `Retry-After` 使用相同的向上取整秒数。日志的 `reason` 区分上游临时限流（`temporary_rate_limit`）、上游指定重置（`upstream_rate_limit`）、Agent 暂停（`quota_backoff`、`quota_reset`、`quota_spent`）、网关冷却（`cooldown`）和容量不足（`capacity`）。旧版 Agent 缺少细分原因时只提示限流。Agent 估算的暂停时间不用于推断其他模型的额度重置窗口。

新增字段不包含原始请求体、目录、密钥或 beta 参数值。两端分别升级重启后可查看完整诊断，详见 [Agent 订阅诊断](../aiServeWeaveAgent/claudecode/README.md#订阅请求的关联日志)。

### 原生回合日志

- 同一 `request_id` 的 `scheduler dispatch decided` 里，`dispatch_attempt` 从 1 起累计 Messages 新请求的候选尝试，包括队列唤醒后的尝试。它包含可能在发往 Agent 前就失败的尝试。Agent 的 `cli_api_retries` 只统计 CLI 报告的内部重试。客户端另行提交会生成新的请求 ID。
- `dispatch failed` 的 `response_stage` 区分 `before_headers`、`heartbeat` 和 `model_event`。发送响应头前，错误走 HTTP JSON，限流有等待时间时带 `Retry-After`。流式响应已经开始时保留原 HTTP 状态，用一个 `error` 事件终止。订阅原生 SSE 等待隧道确认成功后才发送 `message_stop`，其他内容照常逐条发送。
- `Claude native round` 仅记录 `kind: claude` 的原生回合，含 `safeguards`。`first_content_ms` 从收到请求计到首个有效内容，忽略心跳和空块。`tool_count` 为工具定义数，`tool_call_count` 为收到的 `tool_use` 块数。
- 已有会话标识时，`native_session` 使用副本内存中的随机 32 字节密钥，对租户、调用主体和会话键做 HMAC-SHA256，保留 128 位。密钥每小时轮换，重启或切换副本后标签失效。该标签仅用于 Gateway 服务日志，不下发给 Agent、客户端、请求检索或指标，不决定路由或工具续接。没有会话键时省略。
- `cache_usage=reported` 时，`input_tokens`、`cache_read_input_tokens`、`cache_creation_input_tokens` 分别是普通输入、缓存读取、缓存写入。`cache_read_ratio` 为读取量除以三项之和，分母为零时省略。非空 `iterations` 只汇总各次采样。5 分钟和 1 小时写入明细仅在两项完整且与总量一致时展示。缺少可靠计数或回合中断时标记 `unknown`，不估算命中率。计费、缓存策略和 API Key 后端保持原有行为。

## Claude Code 订阅工具调用

`mcp_bridge` 每回合最多 64 个调用。续接请求必须一次提交本轮的完整结果集。只提交结果时，优先继续原进程。结果之后还可跟用户文本，此时必须保有原节点、运行时及可核验的原会话。绑定已过期时返回 409，Gateway 不把含新文字的历史转发给其他节点。纯结果的过期恢复规则保持不变。

对订阅 Claude，首轮和续接收到 `rate_limited` 都停止本次派发，遵守 `Retry-After`。同一次请求不会自动切换账号、API 后端或执行路径。工具续接只有在 Gateway 冷却期内未派发，或 Agent 明确回报 `NOT_APPLIED` 时，才在限流后释放该租约供客户端稍后重试。已投递或状态未知（包括旧 Agent）时消费租约。2026-12-17 起，任何错误只要带 Agent 明确的 `NOT_APPLIED` 回执都释放租约，例如 Agent 在投递前转换工具结果附件失败；此前非限流错误只对配置、能力和背压类错误释放。客户端收到 429 后应先等待，遇到 409 时检查会话状态，避免重复执行有副作用的工具。

心跳携带的 CLI 名额仅用于同级候选排序。优先选择有空位的候选，其次为可回收等待会话的候选。未上报及无效样本不施加惩罚。工具绑定、授权和 API Key 后端沿用原规则。

Gateway 将 Messages 流转换为 OpenAI Chat、Responses 和 Gemini 时，按请求维护工具调用顺序和参数分片。空对象占位符（包括 `{ }`）不会拼入后续 JSON。无参数调用在块结束时补齐一次 `{}`，非流式聚合也保留空对象。Gemini 需要一次提交完整的参数对象，流式转换发现 JSON 截断或类型错误时返回上游协议错误，避免发出错误的空参数调用。原生 Messages SSE 仍保留原协议事件。

## Claude Code 订阅断线处理

已派发给 `kind: claude` 的请求遇到隧道断开时，Gateway 直接报错。即使还没有收到首个事件，原节点也可能已开始生成，因此 Gateway 不再为此重发请求。新会话在首个事件之前收到容量不足时仍可切换候选。订阅 Claude 返回限流时停止派发，保留等待时间。调用方自行重试可能再次消耗额度。

## Codex、Antigravity 与 Gemini CLI 派发

适用于 `codex` 对话和生图、`antigravity` 对话及 `gemini-cli` 生图。`gemini` 聊天和其他 API 后端保持原有处理方式。

- 只有能确认未送达、本机满载或 Agent 在启动之前报告已有冷却时，才可继续选择候选。CLI 明确限流或过载、在途断线均结束本次请求，即使还没收到首个事件。流开始后仅发送一次对应协议的失败事件。
- 独立新请求跳过冷却候选，继续使用已有授权和优先级。全部冷却时返回 429 和最短 `Retry-After`，向上取整到秒。兼容的 Claude 与 Antigravity 混合路由遵循相同规则。已有 Claude 会话继续绑定原节点。
- `toolu_agy_` 的工具结果按类型续接。允许同一授权范围内的其他健康 Antigravity 节点。没有适用节点返回 503，候选全部冷却返回 429，缺失对应调用或混合结果返回 400。
- 错误按请求不兼容 400、请求过大 413、限流或本机容量不足 429、后端协议异常 502、CLI 权限或上游过载 503、超时 504 分类。按 `request_id` 连接 Gateway 的 `dispatch_attempt` 和 [Agent 回合日志](../aiServeWeaveAgent/README.md#额度耗尽与限流)。本机容量和上游限流的原因分别记录。

先升级 Gateway，再升级 Agent。旧 Agent 可能缺少限流来源或等待时间。无需数据库迁移。

## Claude Code Agent API 版

`claude_code_agent` 支持 `/v1/chat/completions`、`/v1/responses` 和无状态的 `/v1/messages`。Chat 和 Responses 可传内联图片、文档，设置 `stream: true` 可实时读取文本。携带自定义工具或调用结果时，由客户端负责运行工具。原生 Messages 保留结构化历史并使用已认证的租户和密钥身份。见[请求示例与执行位置](../aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md#接口和工具执行位置)。

## OpenAI 图片

沿用图像调度和产物存储，按实际后端发布高级编辑选项和上游计费提示。OpenAI 生图派发失败不再换节点重放。[OpenAI 图片配置与验收](../../docs/studio-openai-images.md)。

## 多 Agent 协作

以 `-studio -studio-collab` 启动后，Studio 用户可建立[协作房间](../../docs/agent-collaboration.md)。各副本共同认领并执行回合，须使用同一控制面。传文件需要对象存储。
