# DeepSeek Harness 经 Claude 订阅返回 429

2026-12-15，时间为 UTC+8。只读核对生产日志，在本机使用合成请求和模拟上游。未改生产配置，未重放用户请求。

## 生产观察

同一脱敏调用标识访问 Opus 5.5。上午 09:27 至 10:42 的 Harness 0.3.0-rc.1 有 90 次 HTTP 200。下午 14:47 至 17:52 的 0.3.0-rc.2 有 12 次 HTTP 429。客户端和 Agent 在两个时段之间都发生了变化。HTTP 响应次数不能直接作为上游拒绝次数。

| 网关请求时间 | 先进入 Claude CLI 的请求 | 同组另一请求 |
| --- | --- | --- |
| 17:25:03 | Agent 收到 229468 字节，CLI 回合失败 | 所查 Agent 日志未见另一请求启动 |
| 17:32:10 | 网关 823 字节，Agent 845 字节，CLI 回合失败 | 大请求晚 325 毫秒到达网关，Agent 暂停约 119 秒 |
| 17:51:58 | Agent 收到 857 字节，CLI 回合失败 | 另一请求早 335 毫秒到达网关，但在 CLI 失败后才由 Agent 处理，暂停约 240 秒 |

三次失败均有 `limit_source=rate_limit_event`、`limit_window=unknown`、`reset_known=false`。后两组的第二个调用被 `quota_hold` 拦住，未启动第二个 CLI。最后一组前约 19 分钟该运行时没有推理回合。期间其他调用方存在成功的普通原生请求和带安全检查的请求。日志无法判断订阅在其他设备的用量，也无法推出上游的具体限制类型。

## 可复核的差异

- 比较 npm 上 `@deepseek-ai/dsh-llm`、`dsh-llm-pi-ai`、`dsh-session-title`、`dsh-session-title-llm`、`dsh-session-title-first-prompt-llm` 的两个候选版本。上述包的相关发包逻辑无变化，适配器源码仅有注释路径差异。未核验客户端最终解析的依赖和自定义插件。
- 首条用户消息可触发异步标题生成。未单独配置路由时，标题沿用主请求的模型和提供方。按 `@deepseek-ai/dsh-base@0.3.0-rc.2` 标题配置、单数字消息序号、两个汉字、`@earendil-works/pi-ai@1.9.0` 的标准 Messages 结构、两个临时缓存标记和无显式思考字段重建。得到 823 字节。[Gateway 缓存逻辑](../../service/aiServeWeaveGateway/httpapi/native_prompt_cache.go)改为一小时后，经 `ForClaudeCLI` 得到 845 字节。尺寸相符，无法仅凭尺寸确认原始正文。
- 对照 `18d01867` 的 `mergeNativeRequest` 和当前 [Agent 直连路径](../../service/aiServeWeaveAgent/claudecode/messages_process.go#L294)。`021129e9` 移除旧代理合并。用 Claude Code 2.1.347、临时凭据和回环服务器观察请求。原版 CLI 样本和省略 system 的样本均有 CLI 身份块和计费块。普通自定义 system、标题样本、空数组和带工具的大请求在历史合并函数输出中有这两块，在当前回环出站中没有。显式思考、工具和消息在所测样本中保留。未发现客户端 metadata 泄漏。
- 历史 README（`git show 18d01867:service/aiServeWeaveAgent/claudecode/README.md`）记录过缺少身份块的订阅请求返回 429。此次普通模拟 HTTP 429 产生的是 `assistant_rate_limit`，未复现生产的 `rate_limit_event`，不能将历史现象视为本次上游原因已获证实。

## 19:30 选路回归与修正

生产 Gateway 在 19:30:48 对两次 Harness Messages 请求返回 `gateway_schedule / claude_api_required`。请求没有进入订阅 CLI。客户端级别的订阅排除导致只有授权订阅可用的模型无法调用，现已在本地移除，按普通模型路由和权限选择后端。保留真实上游限流退避，未确认此前 429 的上游原因。

## 原排查建议（客户端分流方案已撤回）

优先区分第三方客户端的 API 路由和用户本人使用 Claude Code 的订阅路由。不要拼接身份或计费信息，也不要通过删除业务 system、关闭安全检查或恢复客户端隐私字段尝试消除 429。参见 [Anthropic 对认证及凭据使用的说明](https://code.claude.com/docs/en/legal-and-compliance#authentication-and-credential-use)。已有的退避修复只能缩短后续请求被暂停的时间。若需要进一步归因，保留上游允许提供的拒绝类别、窗口和重置时间，按请求编号关联，避免采集正文和凭据。
