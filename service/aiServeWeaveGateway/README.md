# AIServeWeave Gateway

## Claude Code 客户端隐私

Gateway 选中 `kind: claude` 后，在发送隧道请求前移除客户端元数据、IP、时区、搜索定位及扩展请求头。只向 Claude 传递经过校验的版本和 beta 选择。若原始 Messages 文档存在重复键、安全策略含识别出的客户端隐私字段，或出现未经审核的顶层扩展，Gateway 返回 HTTP 400。其他后端继续按各自的协议处理请求。详见 [Agent 客户端信息隔离](../aiServeWeaveAgent/claudecode/README.md#客户端信息隔离)。

## Claude Code 订阅工具调用

Gateway 将 Messages 流转换为 OpenAI Chat、Responses 和 Gemini 时，按请求维护工具调用顺序和参数分片。空对象占位符（包括 `{ }`）不会拼入后续 JSON。无参数调用在块结束时补齐一次 `{}`，非流式聚合也保留空对象。Gemini 需要一次提交完整的参数对象，流式转换发现 JSON 截断或类型错误时返回上游协议错误，避免发出错误的空参数调用。原生 Messages SSE 仍保留原协议事件。

## Claude Code 订阅断线处理

已派发给 `kind: claude` 的请求遇到隧道断开时，Gateway 直接报错。即使还没有收到首个事件，原节点也可能已开始生成，因此 Gateway 不再为此重发请求。节点明确报告容量不足或额度耗尽时，仍可按原规则切换候选。调用方自行重试可能再次消耗额度。

## Claude Code Agent API 版

`claude_code_agent` 支持 `/v1/chat/completions`、`/v1/responses` 和无状态的 `/v1/messages`。Chat 和 Responses 可传内联图片、文档，设置 `stream: true` 可实时读取文本。携带自定义工具或调用结果时，由客户端负责运行工具。原生 Messages 保留结构化历史并使用已认证的租户和密钥身份。见[请求示例与执行位置](../aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md#接口和工具执行位置)。
