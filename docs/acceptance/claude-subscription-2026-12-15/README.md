# Claude Code 生产订阅验收（2026-12-15）

本机 Claude Code 2.1.346 通过生产 Gateway 调用订阅 Agent。核对了 Agent 二进制的构建版本 `ebcc061a` 和节点 CLI 2.1.347，未单独核对 Gateway 二进制版本。测试使用合成数据，未调用业务 MCP。结果只适用于所测节点、模型和时段。

| 场景 | 实际结果 |
| --- | --- |
| Opus 5.5 原版 CLI 默认配置和 `CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS=1` | 两次均正常退出，各一轮，回复匹配随机校验值 |
| 原生 Messages 省略上下文策略、单独指定 adaptive | 两项均为 HTTP 200，回复正确 |
| 显式 `clear_thinking_20251015` | 首次 HTTP 429，稍后同配置重试 200。只传 effort beta 的对照也返回 200。未观察真实上游请求头 |
| Markdown 文本附件 | 原生 document 携带合成 Markdown，HTTP 200，准确读回校验值 |
| 原版 CLI 自动模式与合成 MCP 工具 | `TestLiveSafeguardsGateway` 通过，12 段依次读取、全部提交、最终校验通过。14 轮安全检查均为 `available`，耗时 47 秒 |
| 显式 `thinking.type=disabled` | Opus 5.5 两次 HTTP 502，Agent 记为 `cli_result`。Haiku 5.5 返回 200。该参数与关闭实验 beta 的客户端开关不同 |

## 验收边界

- 429 同期观察到 Opus 的 `rate_limit_event`、模型级暂停派发和 `quota_hold`。该次 429 的请求编号未出现在所查 Agent 日志中，无法确认 Gateway 的具体调度原因。上游未给出重置时间。
- [官方错误说明](https://platform.claude.com/docs/en/api/errors)明确 Opus 5.5 不支持关闭思考。生产日志未记录上游原文，SSH 会话也没有可用的直连登录。使用官方错误格式在本机模拟上游复现了错误分类遗漏。新增的 `thinking_type:disabled` 分类仅完成本地验证，生产仍需复验 HTTP 400 和脱敏错误。
- 本轮没有验证真实用户附件、客户端 IP 等隐私字段的上游取值、计费补计或多节点切换。上游拒绝上下文策略后由客户端自行降级的验证见[回环测试](../../cli-reference.md#agent-订阅模式执行参数)。
