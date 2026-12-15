# AIServeWeave Gateway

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

## Claude Code 客户端隐私

Gateway 选中 `kind: claude` 后，在发送隧道请求前移除客户端元数据、IP、时区、搜索定位及扩展请求头。客户端协议头只传递经过校验的版本和 beta 选择。Gateway 和 Agent 共用过滤规则，按协议位置保留工具参数、动态工具定义和 MCP 工具的禁用配置。两端都需更新，避免旧版本提前删除这些数据。若原始 Messages 文档存在重复键、安全策略含识别出的客户端隐私字段，或出现未经审核的顶层扩展，Gateway 返回 HTTP 400。其他后端继续按各自的协议处理请求。详见 [Agent 客户端信息隔离](../aiServeWeaveAgent/claudecode/README.md#客户端信息隔离)。

## DeepSeek Harness 使用 Claude API

Harness 的主请求和异步标题请求可能同时使用同一模型。Gateway 在 Messages、Messages 计数、Chat Completions 和 Responses 入口检查 `User-Agent` 与 `X-DSH-Attribution` 的首个产品名。匹配 `deepseek-harness` 时，本请求排除 `kind: claude` 订阅节点，包括排队重选和已有工具续接。其他候选继续遵循模型路由、节点权限和账号租约。这个标识只用于缩小候选范围，不能授予权限。代理移除这两个标识后，请求走原有选路。Gateway 不检查提示词来猜测调用方，也不改写身份或计费信息。

为 Harness 配置已授权的 [Anthropic API 后端](../../common/runtime/anthropic/README.md)，使用 `kind: anthropic` 或 `kind: anthropic_compatible`，确保公开模型路由指向该后端。客户端使用 Gateway Key 和 `anthropic-messages` 协议，供应商密钥只放在 API 节点。若标题单独选择了模型，也要为它配置可用路由。API 调用按该后端计费。选择 API 后端时使用已有 Chat 转换，支持流式工具调用，不能把只支持原生 Messages 的安全检查降级成普通 Chat。

只有已授权订阅节点符合要求时，返回 HTTP 400，提示需要 API 路由，日志记录 `stage=gateway_schedule`、`code=claude_api_required`。此时无需重试，也不会触发订阅退避。已配置的 API 节点临时离线时沿用可用性等待和 503，未知模型仍返回 404。不会自动新增付费后端。原生 Claude Code 客户端的选路保持不变。

## Claude Code 订阅请求排查

在 Gateway 和 Agent 的 JSON 日志里按响应头 `X-Request-Id` 对应的 `request_id` 检索。每次客户端重试会得到新 ID。若只有报错时间，先按时区、路径 `/v1/messages` 和 HTTP 状态码筛选 Gateway 的 `request` 记录，再查同一 ID 的 `dispatch failed` 和 `scheduler dispatch decided`。

| 现象 | 定位方法 |
| --- | --- |
| 400，`stage=gateway_filter` | 该次派发在进入隧道前被拒。查看 `filter_reason`。其中 `safeguards_rule_roots_session` 表示安全策略的规则根目录不符合路径格式。旧版会拒绝此字段的所有值，需同时升级 Gateway 和 Agent。`safeguards_client_context` 表示其他客户端信息，`unknown_top_level_field` 表示未审核的顶层字段，`ambiguous_original_json` 表示原始 JSON 有重复键等问题。 |
| 400，`stage=claude_cli` | 按 `rejection` 查 CLI 拒绝分类，如 `context_management`、`beta_header`。若返回 `capability_rejected: thinking_type:disabled`，模型拒绝关闭思考，调用方可按模型能力省略该设置或选择 adaptive。再查 Agent 的同一请求。 |
| 429，`code=rate_limited` | `stage=agent` 表示 Agent 返回限流，`stage=gateway_cooldown` 表示候选仍在冷却。调度记录的 `runtime_model` 是解析别名后的模型，`cooldown_ms` 是当时剩余的冷却毫秒数。失败记录仅在有等待时长时附带 `retry_after_ms`。 |
| 429，`code=backpressure` | 查并发、排队及 Agent 的 `reason`。单凭 HTTP 429 无法判断订阅额度是否耗尽。 |
| 503，`stage=gateway_schedule`、`code=node_unavailable` | 原生 Messages 没有符合条件的节点。按 `model`、`guarded` 和时间检查节点发布的模型、能力以及 Agent 的 `Claude Code login check failed`。隧道连接正常时，Claude 运行时仍可能未就绪。这类请求没有派发到 Agent。 |
| 404，`no node can serve this request` | 按 `request_id` 和 `model` 核对模型可见性及路由。无可用节点时，同一客户端发出的其他模型请求可能走 Chat 兼容路径并返回 404。 |

Claude 的 429 响应保留 `rate_limit_error`。有等待时间时，错误消息和 `Retry-After` 使用相同的向上取整秒数。日志的 `reason` 区分上游临时限流（`temporary_rate_limit`）、上游指定重置（`upstream_rate_limit`）、Agent 暂停（`quota_backoff`、`quota_reset`、`quota_spent`）、网关冷却（`cooldown`）和容量不足（`capacity`）。旧版 Agent 缺少细分原因时只提示限流。Agent 估算的暂停时间不用于推断其他模型的额度重置窗口。

新增字段不包含原始请求体、目录、密钥或 beta 参数值。两端分别升级重启后可查看完整诊断，详见 [Agent 订阅诊断](../aiServeWeaveAgent/claudecode/README.md#订阅请求的关联日志)。

## Claude Code 订阅工具调用

Gateway 将 Messages 流转换为 OpenAI Chat、Responses 和 Gemini 时，按请求维护工具调用顺序和参数分片。空对象占位符（包括 `{ }`）不会拼入后续 JSON。无参数调用在块结束时补齐一次 `{}`，非流式聚合也保留空对象。Gemini 需要一次提交完整的参数对象，流式转换发现 JSON 截断或类型错误时返回上游协议错误，避免发出错误的空参数调用。原生 Messages SSE 仍保留原协议事件。

## Claude Code 订阅断线处理

已派发给 `kind: claude` 的请求遇到隧道断开时，Gateway 直接报错。即使还没有收到首个事件，原节点也可能已开始生成，因此 Gateway 不再为此重发请求。节点明确报告容量不足或额度耗尽时，仍可按原规则切换候选。调用方自行重试可能再次消耗额度。

## Claude Code Agent API 版

`claude_code_agent` 支持 `/v1/chat/completions`、`/v1/responses` 和无状态的 `/v1/messages`。Chat 和 Responses 可传内联图片、文档，设置 `stream: true` 可实时读取文本。携带自定义工具或调用结果时，由客户端负责运行工具。原生 Messages 保留结构化历史并使用已认证的租户和密钥身份。见[请求示例与执行位置](../aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md#接口和工具执行位置)。
