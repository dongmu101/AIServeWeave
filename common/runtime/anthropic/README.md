# Anthropic Messages 供应商

本包实现 `kind: anthropic`（Claude 官方 API）、`kind: anthropic_compatible`（以 Messages 协议提供服务的第三方端点）和 `kind: claude_vscode`（同机 VS Code 工作区池）。

## 为什么经 Chat 适配

Gateway 支持无状态原生 Messages 和依赖 Redis 定位的 CLI 会话。`claude_code_agent` 使用独立的原生转发路径。在其调用方工具路径，`BuildStreamRequest` 与 `DecodeChatStream` 负责 Chat 协议转换，Agent 负责认证、限流和取消。

本包不走那条通道，而是实现 `Chat` / `ChatStream`：先把协议无关的 `ChatRequest` 转换为 `POST /v1/messages`，再把响应和 SSE 转换回 OpenAI 形状。这样一来，Claude API 的服务路径与其他托管供应商完全相同：

- `/v1/chat/completions`
- 转换到 Chat 的 `/v1/responses` 和 `/v1/messages`

官方 `anthropic` 运行时还声明 `anthropic_messages_count_tokens`。Gateway 的 `/v1/messages/count_tokens` 将调用方文档和 Anthropic 协议头直接交给上游计数端点，使用路由选中的模型和运行时配置的 API Key。第三方 `anthropic_compatible` 可通过能力覆盖启用自己支持的计数端点。

## 端点与认证

| kind | 默认 base_url | 认证 |
| --- | --- | --- |
| `anthropic` | `https://api.anthropic.com` | `x-api-key` |
| `anthropic_compatible` | 无，必填 | `x-api-key` + `Authorization: Bearer`（兼容端点做法不一，两种都发） |
| `claude_vscode` | `http://127.0.0.1:18081` | `x-api-key`，使用本机池密钥 |

每个请求都携带 `anthropic-version: 2023-06-01`。两种托管运行时可通过 Headers 覆盖版本头。

重定向一律不跟随，以 `protocol_error`（"redirect not followed"）返回：Go 跨主机重定向时会转发 `x-api-key` 这类自定义请求头，跟随重定向就可能把 Key 带到未声明的地址。

托管端点的 `base_url` 末尾带不带 `/v1` 都可以，不会拼出重复的 `/v1`。

两种托管运行时的声明、密钥和模型规则见 [hosted](../hosted/README.md#声明)。

[VS Code 实例池](../../../service/aiServeWeaveAgent/README.md#claude-code-官方-vs-code-扩展) 只接受本机回环地址，不允许路径前缀。探测、健康检查和发现均请求 `GET /v1/models`，必须返回 `aisw_runtime=claude_vscode` 和唯一匹配的模型。只发布 `chat` 与 `chat_stream`，仅支持单条 user 文本或一个 text 块，UTF-8 长度 1–4096 字节，`max_tokens` 为 1–4096。多轮、工具、图片、推理、额外参数和能力覆盖均拒绝。以下完整转换与目录回退规则适用于托管端点。

## 请求转换

**system 提示词**

`system` 和 `developer` 消息只能是文本，按顺序以空行连接，作为顶层 `system`。

**工具调用**

- assistant 的 `tool_calls` 转为 `tool_use` 块。参数必须是 JSON 对象，空串按 `{}` 处理。
- `tool` 消息转为 user 角色的 `tool_result` 块。

**相邻同角色消息**

Messages 要求角色交替，所以相邻的同角色消息会被合并。

**图片**

接受以下两种：

- base64 data URL，类型为 png、jpeg、gif、webp；
- http(s) URL。

其他内容片段一律拒绝。

**工具定义**

`tools` 转为 `input_schema`，缺省时使用 `{"type":"object","properties":{}}`。

`tool_choice` 的映射：

| ChatRequest | Messages |
| --- | --- |
| `auto` / `none` | 原样传递 |
| `required` | `any` |
| 指名工具 `{"type":"function","function":{"name":"x"}}`（Gateway 各前门统一传递的形状） | `{"type":"tool","name":"x"}` |
| 其他值 | 拒绝 |

**输出上限与采样参数**

- `max_tokens` 缺省为 4096（Messages 要求必填）。
- `temperature`、`top_p` 和 `stop`（作为 `stop_sequences`）照常传递。部分新模型不接受同时设置 `temperature` 与 `top_p`，这类 400 会原样作为上游错误返回。
- `seed` 和 `text` 以外的 `response_format`（结构化输出）不被支持，拒绝，即使运维通过能力覆盖声明了结构化输出也不会被静默丢弃。

**扩展字段**

`Extra` 可以追加顶层字段（例如 `metadata`），但不能覆盖本包已写入的字段；`thinking` 已建模，不能再经 `Extra` 写入。

**扩展思考**

对 [Opus 5.6](https://platform.claude.com/docs/en/models/opus-5-6/migration-guide) 和 [Sonnet 5.6](https://platform.claude.com/docs/en/models/sonnet-5-6/migration-guide)，省略 `Reasoning` 时保持上游默认。开启时发送 `adaptive`，保留原 `max_tokens`，支持 `low / medium / high / xhigh / max`。显式 `Extra.output_config` 优先。带签名的空思考块保留 `thinking: ""`。关闭思考、指定预算、采样参数、强制工具和 assistant 预填会触发请求错误。

其他模型的 `ChatRequest.Reasoning` 按下列规则映射为 `thinking`。

- 关闭发送 `{"type":"disabled"}`。
- 对 `claude-opus-5-5`、`claude-sonnet-5-5`、`claude-haiku-5-5`，开启思考且没有显式 token 预算时使用 `adaptive`，保留支持的 `output_config.effort`。调用方通过 Extra 显式传入的 `output_config` 优先。其他模型仍使用预算换算。详见 [Anthropic 思考模式兼容性](https://platform.claude.com/docs/en/api/errors)。
- 开启时，调用方给的 `BudgetTokens` 原样作为 `budget_tokens` 发送，由上游判断；由档位换算的预算（见 [runtime README](../README.md#思考开关与兜底解析器)）收进 `max_tokens - 1` 以内，剩余不足 1024 时不开启。调用方没给 `max_tokens` 时发送 `预算 + 4096`，因为预算计入 `max_tokens`。
- 最后一个 assistant 回合调用了工具、却没有带回签过名的思考块时不开启：Messages 此时要求带回这些块，否则返回 400，而从没见过签名的客户端无法提供。

assistant 消息上的 `ReasoningBlocks` 按原顺序排在该回合内容最前回放：带签名的 `thinking` 块与带 `data` 的 `redacted_thinking` 块；缺签名或载荷的块跳过。

**错误文本**

错误文本是固定措辞，不回显请求中的角色名、字段名或内容。

## 响应转换

- 文本块拼接为 `content`，`tool_use` 块转为 `tool_calls`，thinking 块的文本拼接为 `ReasoningContent`（流式为 `thinking_delta` 增量）。每个 `thinking` 与 `redacted_thinking` 块另外完整保存在 `ReasoningBlocks` 里（含 `signature`/`data`）；流式时签名以 `ChatMessageDelta.ReasoningBlock{Type: "thinking", Signature}` 在 `signature_delta` 到达时送出，`redacted_thinking` 在块开始时整块送出。
- `prompt_tokens` 包含缓存命中和缓存写入的输入 token，与 OpenAI 的口径一致。

`stop_reason` 的映射：

| Messages | OpenAI |
| --- | --- |
| `max_tokens` / `model_context_window_exceeded` | `length` |
| `tool_use` | `tool_calls` |
| `refusal` | `content_filter` |
| 其他 | `stop` |

流式事件的处理：

| 事件 | 处理 |
| --- | --- |
| `message_start` | 角色与输入用量 |
| `content_block_start` / `content_block_delta` | 文本增量与工具调用增量 |
| `message_delta` | 结束原因与用量 |
| `message_stop` | 正常结束 |

另有几条规则：

- 在 `message_stop` 之前断流，报协议错误，不当作正常结束。
- 服务端工具块（如 `server_tool_use`、`mcp_tool_use`）的参数增量被忽略，它们不是客户端工具调用。
- 没有参数的工具调用在 `content_block_stop` 时补发 `{}`，与非流式响应一致。
- 输入用量取自 `message_start`；`message_delta` 携带非零的累计输入用量时以它为准。
- 上游的 `error` 事件报 `upstream_error`，消息中的 Key 会被脱敏。
- 空闲超过 `stream_idle_timeout` 时中止。

## 模型目录与能力

模型目录翻页读取 `GET /v1/models?limit=1000&after_id=…`，最多 16 页。声明了 `models` 时以声明为准，端点没有该路由（404/405）时也接受声明；没有声明时报上游错误，并提示声明 `models`。

| 能力 | `anthropic` | `anthropic_compatible` |
| --- | --- | --- |
| `chat`、`chat_stream`、`tools` | 发布 | 发布 |
| `vision` | 发布 | 不发布（兼容端点不一定支持） |
| 嵌入、转录、重排 | 明确拒绝 | 明确拒绝 |

## 验证

托管端点使用 httptest 验证转换与 SSE 解析。VS Code 实例池完成了[本机隧道与官方插件联调](../../../experiments/claude-vscode/README.md#第四阶段--agent-运行时与-gateway-联调)，使用离线回显上游。
