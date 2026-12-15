# AIServeWeave Gateway

## Claude Code 订阅断线处理

已派发给 `kind: claude` 的请求遇到隧道断开时，Gateway 直接报错。即使还没有收到首个事件，原节点也可能已开始生成，因此 Gateway 不再为此重发请求。节点明确报告容量不足或额度耗尽时，仍可按原规则切换候选。调用方自行重试可能再次消耗额度。

## Claude Code Agent API 版

`claude_code_agent` 支持 `/v1/chat/completions`、`/v1/responses` 和无状态的 `/v1/messages`。Chat 和 Responses 可传内联图片、文档，设置 `stream: true` 可实时读取文本。携带自定义工具或调用结果时，由客户端负责运行工具。原生 Messages 保留结构化历史并使用已认证的租户和密钥身份。见[请求示例与执行位置](../aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md#接口和工具执行位置)。
