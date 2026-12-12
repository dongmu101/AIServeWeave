# aiServeWeaveGateway

参见[配置索引](../../docs/configuration.md)。`aiserveweave-gateway -h` 按用途列出全部参数，租户与对话等待、工作流排队分别列出。

## 并发与排队

| 阶段 | 默认限制 | 达到上限后的处理 |
| --- | --- | --- |
| 租户入口 | 新租户并发 16，同一租户的所有 Key 共享 | 并发满时最多等 10 秒。每个副本每租户最多 8 个等待请求，所有租户合计最多 128 个 |
| 对话调度 | 已配置 Redis 时全体副本合计最多 128 个等待请求 | 新对话尝试过的候选全部繁忙时，按模型排队，最多等 180 秒 |
| Agent 整机 | 本地 CLI 共享 8 个执行名额 | 最多 32 个请求等候，每次最多等 30 秒 |
| Claude Code、Codex CLI、Antigravity CLI | 同一 Agent 内各 CLI 每个登录目录最多 8 个名额 | 无可用名额时向 Gateway 返回 `backpressure` |

租户入口的 `-tenant-queue-max-wait` 和 `-tenant-queue-max-waiters` 分别设置等待时间和单租户等待数，任一设为 0 即关闭入口等待。只有并发满才等。每分钟请求数或 Token 数超限仍立即返回 429。等待入口名额时不占租户并发，也不重复消耗请求额度。已进入对话调度的请求会占租户并发，直到响应结束。

对话队列由 `-chat-queue-max-wait` 和 `-chat-queue-max-waiters` 控制。未配置 Redis 时默认关闭对话队列，租户入口仍可短暂等待。调度队列不接收单独的 Token 计数、绑定原节点的工具续接或上游额度冷却。无空闲隧道槽时请求可能直接在 Gateway 排队，尚未到达 Agent。

各阶段独立计时，均受请求自身期限和取消信号约束。180 秒是对话排队上限，已启动的推理可以继续执行。入口队满或等待超时返回 429 `max_concurrent`，对话队列满或超时返回背压。已发送心跳的流通过流内错误事件报告后续失败。详见[部署参数](../../deploy/README.md#对话等待队列)和 [Agent 整机准入](../aiServeWeaveAgent/README.md#整机准入与负载上报)。

## Claude CLI 重试指标

`/metrics` 按 `replica_id` 和 `node_id` 提供 `tunnel_server_claude_cli_api_retries_total` 与 `tunnel_server_claude_cli_retry_delay_seconds_total`。每个 Messages 请求只记一次携带计数的回合计时帧，包括失败回合。旧 Agent 未上报或连接提前断开时无法计入。指标只统计 CLI 报告的重试和计划等待时长，Gateway 换节点次数单独计量。接入方式见[控制面](../aiServeWeaveControlPlane/README.md#claude-cli-重试历史)。

兼容桥接的纯文本输入超过管道限制时返回 413，CLI 本地上下文超限返回 400，均不换节点重试。详见[程序化调用与重试](../aiServeWeaveAgent/claudecode/README.md#程序化调用与重试)。

## Claude Code 账号停用

收到 Agent 上报的 `cli_usage.status=restricted` 后，Gateway 按节点和运行时 ID 排除对应 Claude Code 登录，覆盖新请求、计数与已绑定的工具续接。该状态不按额度窗口过期，后续完整上报可替换它。详见 [Agent 恢复步骤](../aiServeWeaveAgent/README.md#claude-账号保护与恢复)。

## Gemini Nano Banana 3

图像 API 与编排支持基础生成和参考图。Studio 专用生成请求支持蒙版及多文件输出，并提供个人图片工程、版本与素材接口。详见 [OpenAPI](openapi.yaml)。 [配置与验收说明](../../docs/studio-nano-banana-3.md)。
