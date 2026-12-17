# Claude Code Agent 生产验收（2026-12-17）

日期：2026-12-17。源码基线 `c23f4ca0`。用户确认 Agent、Gateway 与控制面已部署到生产节点，本次未单独核对各组件的二进制版本。

调用方在本机经生产 Gateway `https://api.open7x.com` 使用临时验收 Key。响应 ID 前缀为 `claude_code_agent-`，确认由 `claude_code_agent` 运行时处理。全部输入为合成数据，每个用例使用独立随机校验值。结果只适用于所测路由、节点和时段。

用户提供的生产运行时配置（密钥已省略）：

```yaml
runtimes:
  - id: claude
    kind: claude_code_agent
    agent_mode: native
    models: [deepseek-flash]
    model_aliases:
      deepseek-flash: [claude-opus-5-5, claude-sonnet-5-5]
```

未配置 `base_url`、`agent_max_turns` 和 `deepseek` 段，即使用 DeepSeek 官方端点、默认 12 回合、思考设置透传、`tool_continuity` 关闭，`deepseek.cache` 的诊断与全部优化关闭。

## 结果

| 场景 | 实际结果 |
| --- | --- |
| 基础链路 | Chat 非流式与流式（20 个文本增量，末尾带用量）、Responses、Messages 非流式与流式均为 HTTP 200，回复与校验值一致，单次 1.0–1.9 秒 |
| 模型自我介绍 | Chat 与 Messages 均回复“当前会话的模型 ID 是 **claude-opus-5-5**。”，追问厂商时也未提及上游 |
| 一对多别名 | `/v1/models` 首次只列出 `claude-opus-5-5`，稍后复查列出两个别名，原因未确认。`claude-sonnet-5-5` 的 Chat 与 Messages 均由 `claude_code_agent` 处理，自我介绍为 `claude-sonnet-5-5` |
| 思考与响应过滤 | Messages 用量带 `output_tokens_details.thinking_tokens`，响应中没有思考块或签名增量 |
| 调用方工具 | Chat `tool_calls` 与 Responses `function_call` 参数正确，带工具结果续接后原样复述校验值 |
| 原生 Messages 多轮工具 | 3 段依次读取的工具链在省略思考、开启思考（非流式、流式）和关闭思考四种模式下均 4 轮完成，最终按顺序拼接 3 个校验值。`tool_continuity` 关闭，历史中不含思考块，DeepSeek 未拒绝。`cache_read_input_tokens` 随轮次由 128 增至 512，为未启用本地优化时的上游缓存 |
| 附件 | TXT、文字 PDF、纯图片扫描 PDF、DOCX、XLSX、PPTX、PNG 分别经 Chat `file_data`/`image_url` 与 Messages `document`/`image` 发送，14 项全部读回校验值 |
| 运行模式 | 要求使用 Bash 时模型回复 `NO_BASH`，提示词约 1440 token，判断所测节点为宿主机模式（本机工具禁用） |
| 服务端安全检查 | 带 `dangerous_tool_use` 的 Messages 返回 HTTP 400 `This model does not support the safeguards field.`，客户端可据此回退。`safeguards: null` 正常返回 200 |
| 并发与取消 | Messages 与 Chat 各 8 个同时请求全部成功，墙钟约 3 秒。8 个流式请求收到首批事件后断开，随后两组各 8 个并发请求仍全部成功，未观察到名额泄漏 |
| 原版客户端 | 本机 Claude Code 2.1.351 使用临时配置目录指向生产 Gateway，在本机依次执行 Bash、Bash、Read，4 轮完成，最终回复与本机生成文件首行一致 |

## 前缀诊断（补充）

上述验收完成后，生产节点加入以下配置并重载：

```yaml
deepseek:
  cache:
    enabled: true
    diagnostics: true
```

随后用固定 `X-Claude-Code-Session-Id`、关闭思考的原生 Messages 脚本依次发出 5 个请求，分别构造无历史、仅追加、修改系统提示、修改工具定义、修改第 2 条消息五种情形。5 个请求均返回 200，`cache_read_input_tokens` 依次为 0、768、384、768、768。

运维后台 `/operator/usage` 显示「前缀诊断 · 5」，其中前缀保持一致、无历史样本、系统提示变化、工具定义变化、历史消息变化各 1 条，与脚本构造一致。由此确认 Agent 诊断、Gateway 入账、控制面聚合与 Console 展示全链路可用，缓存指标迁移已生效。同页「已计成本请求」为 0 / 36,953，说明尚未配置 `Billing.ClaudeAgentCosts`，预估上游成本与缓存净节省不显示。

## 验收边界

- 未查看 Agent 日志或 DeepSeek 账单。未配置采购成本，缓存收益估算未核对。
- 只开启了 `deepseek.cache` 的诊断，各项 `stable_*` 和 `compact_*` 优化未开启，收益未验证。私有工具续接未开启，也未验证。
- 只覆盖宿主机模式。Docker 模式的容器工具、技能和记忆未在生产验收。
- 未覆盖 Gateway 二次别名。
- 取消只从调用方观察后续并发是否可用，未在节点上检查残留进程。未测 64 回合长任务。
- Messages 非流式响应的 `id` 为上游格式的 UUID，不是 `msg_` 前缀。本次使用的客户端未受影响。
