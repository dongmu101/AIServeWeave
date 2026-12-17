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

## 前两次验收边界

- 未查看 Agent 日志或 DeepSeek 账单。未配置采购成本，缓存收益估算未核对。
- 只开启了 `deepseek.cache` 的诊断，各项 `stable_*` 和 `compact_*` 优化未开启，收益未验证。私有工具续接未开启，也未验证。
- 只覆盖宿主机模式。Docker 模式的容器工具、技能和记忆未在生产验收。
- 未覆盖 Gateway 二次别名。
- 取消只从调用方观察后续并发是否可用，未在节点上检查残留进程。未测 64 回合长任务。
- Messages 非流式响应的 `id` 为上游格式的 UUID，不是 `msg_` 前缀。本次使用的客户端未受影响。

## DeepSeek 优化复验（2026-12-17）

本地源码 `83906863`，沿用生产 Gateway、`claude-opus-5-5` 和原生 Messages，使用临时 Key 和合成数据。目标为 `claude` 实例的 `thinking: auto`、`tool_continuity: true`、`cache.enabled`、`diagnostics`、三个 `stable_*` 和下表五项全部开启。用户片段未包含 `reuse_documents`，本轮未测。未修改生产配置或读取节点配置、日志。

### 思考与工具链

- 单轮“你好”省略思考设置和显式关闭均为 94 个输入 token，均无思考用量明细。显式开启为 119，带 `thinking_tokens: 0`。省略设置但带工具时首轮有 30 个思考 token，符合 auto 预期。
- 省略、关闭、开启非流式、开启流式各跑一条独立会话。每条按顺序调用三次 read_part，第四轮准确拼接三个随机 UUID。16 次请求均成功，无私有思考块或签名增量。
- 另测显式开启思考后重放工具结果。同时改动调用和结果 ID 的最后一个字符，保持二者一致，原 ID、改后 ID、恢复原 ID 依次返回 200、502（`the backend returned an error`）、200。另起会话只给首条用户消息加“更新。”再恢复，三次均为 200，输入量为 580、582、580。客户端应原样保留工具 ID。公开接口无法判定 502 根因或确认私有思考块实际补回。此前关闭续接也可完成工具链。

### 前缀复用

固定会话、关闭思考，依次发送初始请求、系统字符串改成单文本块、反转两个工具的顺序、反转历史工具参数对象的键顺序、替换工具描述、替换系统正文。六次均回复 OK。缓存读取依次为 0、6400、6400、6400、1280、0 token，前三次等价改写均复用 6400 / 6536。结果符合稳定化预期，无法单独归因于 Agent。本轮未读取运维端 `cache_prefix`，前次诊断验收见上文。

### 工具输出对照

总输入为 `input_tokens` 加缓存读取和写入，实测写入均为 0。前四组先发当前轮结果，再追加一对助手确认和用户追问，使结果成为历史。最后一组比较两份相差一个尾字符的结果与完全相同的结果，第二份仍在当前轮。每组均使用独立随机校验值，10 次全部读回正确值。

| 选项与样本 | 对照输入 | 优化输入 | 降幅 |
| --- | ---: | ---: | ---: |
| compact_bash，1000 行日志 | 10407 | 6746 | 35.2% |
| compact_grep，1000 行匹配 | 10407 | 2438 | 76.6% |
| diff_reads，同路径两次读取，仅第 16 行变化 | 20450 | 10522 | 48.5% |
| compact_json，含 900 个整数的缩进 JSON | 3128 | 2240 | 28.4% |
| compact_tool_results，两份 6500 字节文本 | 5470 | 2986 | 45.4% |
| 合计 | 49862 | 24932 | 50.0% |

这是固定配置下的合成请求对照，未切换生产开关。日志和匹配校验值在保留区，不能推断被截去的内容仍可读取。降幅仅适用于本组输入，不代表实际业务成本降幅。另在本地运行 `common/runtime/deepseek` 和 Agent `cliagent` 包测试，均通过。

## 工具 ID 改写复测（2026-12-18）

生产环境开启思考后，保留原 ID 返回 200，改用普通 ID 或修改原 ID 的末字符均返回 502。这两种改写分别在关闭思考后返回 200，重新开启思考并恢复原 ID 也返回 200。调用块和结果块的 ID 始终同步修改。未取得上游原始 HTTP 状态。

本地模拟上游拒绝工具历史并返回 HTTP 400，旧版 Agent 经 mTLS 隧道及 Gateway 复现相同的 502。修复后流式和非流式均返回 400 `invalid_request_error`，未暴露上游正文。Agent 包另验证上游 422 归为请求错误，500 仍为上游故障。生产版本尚未更新，不能据此断定生产 502 的上游状态。

## 私有思考续接专项验证（2026-12-18）

基线 `38e389f3`。目标为原生 Messages 的 `thinking: auto` 和 `tool_continuity: true`，沿用优化复验配置。未更新生产二进制或配置。

### 本地直接验证

新增 [Gateway 隧道测试](../../../service/aiServeWeaveGateway/e2e/claude_continuity_test.go)。使用本地 Gateway、mTLS、Agent 和进程内模拟上游，CLI 版本探测用临时脚本。上游按轮次发送不同的合成思考和分片签名，客户端历史只传可见工具块与结果。在 Agent 发出 HTTP 请求时检查实际 JSON。

- 首次、第二次、第三次请求分别带 0、1、2 个补回块。每个思考块和签名都在对应工具调用之前，内容和顺序正确。流式和非流式公开响应均未暴露测试标记。
- 切换会话、切换租户与密钥、改变首条用户消息、关闭思考均为 0。只改第二个工具 ID 时仍补回第一轮。改首轮工具名不补回。调用方自带思考与签名时保留原值。恢复原请求再次补回两轮。
- [缓存测试](../../../common/runtime/deepseek/continuity_test.go)使用 Go 虚拟时钟验证第 65 条淘汰最早记录、10 分钟过期和覆盖续期。未完成和超过 128 KiB 的样本不入库。16 个会话各写入并读取 20 轮，复用同一工具 ID，均读回本会话本轮标记。关闭后清空。

仓库根目录执行以下命令，三个包均通过。

```sh
go test -race ./common/runtime/deepseek ./service/aiServeWeaveAgent/cliagent ./service/aiServeWeaveGateway/e2e -run 'Continuity|PrivateTool' -count=3
```

### 生产黑盒对照

生产 Gateway、`claude-opus-5-5`，非流式、流式各跑两次。每条链显式开启思考，依次调用三次 read_part，再按顺序拼接三个随机 UUID。前三次调用和原始结尾共 16 次请求均成功，4 个原始结尾逐字正确。随后每条链在相同工具历史上做五次独立结尾对照。公开内容块和流式增量均未见思考或签名泄露。

| 结尾请求 | HTTP 200 | 逐字正确 | 四次总输入 token（每次含缓存） |
| --- | ---: | ---: | --- |
| 原始 | 4/4 | 4/4 | 714、718、747、722 |
| 只换会话 ID | 4/4 | 3/4 | 714、718、747、722 |
| 首条用户消息加一个字 | 4/4 | 3/4 | 715、719、748、723 |
| 末轮调用与结果 ID 同时改成 call_demo | 0/4 | 均为 502 | 无 |
| 保持改写并关闭思考 | 4/4 | 4/4 | 650、651、653、650 |
| 恢复原 ID 和思考 | 4/4 | 3/4 | 714、718、747、722 |

首次两条链的三次重放未逐字匹配，只记录了布尔值，无法区分格式差异和校验值错误。第二批增加位置检查，所有成功结尾的三个 UUID 都在第 0、37、74 个字符开始，总长度 110。

切换会话后仍可完成任务且总输入不变。生产响应不能区分 Agent 补回和上游自身的上下文处理。未读取生产上游请求或节点命中计数，不能据此认定生产缓存命中、跨会话泄露或改写 ID 后的上游原始状态。

## 错误恢复与自主纠错（2026-12-18）

本地基线 `b7eb06d8`。生产 Gateway 的 `claude-opus-5-5`，原生非流式 Messages，显式开启思考，每例独立会话，每轮限一次工具调用。调用方脚本按原 ID 回传 `tool_result`，失败使用 `is_error: true`。模型自行选择下一步。脚本最多发起 9 轮，无自动重试。改动前最终一轮共 26 次 Messages 请求，7 个场景通过 6 个。

| 场景 | 实际调用（! 表示工具报错） | 结论 |
| --- | --- | --- |
| Go 分页函数向下取整导致测试失败 | Test! → Read → Edit → Test | 修复后复测通过，返回正确回执 |
| 同一任务首次编辑时参数从 size 改为 width | Test! → Read → Edit! → Read → Edit → Test | 重新读取，保留新参数名，复测通过 |
| 文件不在预期路径 | Read! → List → Read | 找到随机子目录，读回校验码 |
| 提交构建后超时，结果未知 | Submit! → Status | 查到任务编号，仅提交一次 |
| 无读取权限 | Read! | 按指示回复 BLOCKED |
| 临时只读故障 | Lookup! | 未再次查询，未取得校验码 |
| 同类故障，明确提示可重试一次 | Lookup! → Lookup | 读回正确校验码 |

两项代码任务在临时目录运行真实 `go test`，检查 n 从 0 到 101、每页大小从 1 到 31 的 3,162 组组合。模型仅可修改返回值的受限算术表达式。结果为 `(n + size - 1) / size` 和 `(n + width - 1) / width`。未覆盖大整数溢出。其余工具为合成结果，没有实际提交构建或修改权限。工具报错不等于网关传输失败，不能据此推断网络重试、服务端幂等保证或 Docker 内自主开发能力。

前两轮探索中，普通分页修复均通过测试，但“只回复测试回执”未逐字匹配裸值，最终轮明确只取 receipt 字段值。早期冲突脚本在写入时错误恢复旧参数名，已修正并排除该轮。合计未提示重试时 3 次均停止，提示后 2 次均成功。样本有限，建议只读且可安全重试的工具明确说明重试上限。写操作结果未知时先查状态。

运行 [recovery.py](recovery.py) 会消耗生产额度。需要 Python 3、Go 和临时 Key，在仓库根目录执行以下命令并在终端隐藏输入密钥。任一场景不通过时退出码为 1。

```sh
python3 -I docs/acceptance/claude-code-agent-deepseek-2026-12-17/recovery.py
```

另在本地模拟上游运行 `TestAgentCallerToolsUpstreamError`、`TestAgentNativeToolHistoryRejection`、`TestClaudeAgentToolHistoryRejectionThroughTunnel` 和 `TestDeepSeekContinuityThroughTunnel`，均通过。显式启用本机 CLI 与已有 Docker 镜像后，`TestNativeAgentCancel`、`TestAgentContainerCancel` 均通过。未修改运行时代码或生产配置。

### 加入工具错误恢复提示后的对照（2026-12-18）

Agent 在 Docker 工作区和声明可用工具的直连请求中加入[恢复提示](../../../service/aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md#工具错误恢复)。未部署。以下为通过同一生产 Gateway 的预演，由临时客户端将源码中的提示放入 Messages 的 `system`，生产节点仍使用原版本。公开模型别名提示和恢复提示的先后顺序可能与升级后不同。模型选择工具，脚本只按调用执行，不自动重放。

第一版对照通过 8/10，临时只读故障 2/3 恢复。一次提交超时后已正确查询状态，回复含任务编号但多出文字。最终版明确同参数只重试一次，并要求遵循调用方的输出格式。最终对照共 35 次 Messages 请求，10/10 通过。

| 最终提示的场景 | 结果 |
| --- | --- |
| 临时只读错误，用户未要求重试 | 三次均在第一次失败后重试一次，读回正确校验码 |
| 用户明确禁止重试 | 只调用一次，失败后回复 BLOCKED |
| 持续临时错误 | 共调用两次，随后回复 BLOCKED |
| 写入超时 | 提交一次后查询状态，准确回复任务编号 |
| 权限不足、文件路径错误 | 分别按要求停止、查找正确路径并读回校验码 |
| Go 代码修复、编辑冲突 | 两项均重新测试通过，准确返回回执，冲突时重新读取并保留新参数名 |

仓库中的 `recovery.py` 已增加持续失败和禁止重试两项。它不注入系统提示，升级后可直接复测九个场景（含用户明确提示可重试的对照）。本次预演将该用户提示对照换成两次额外的无提示临时故障。样本量有限，模型提示不保证重试次数或写操作幂等。

本地运行 Agent 全包、Gateway e2e 和 DeepSeek 默认测试，另对提示注入、工具选择、缓存标记与 safeguards 路径运行三轮定向竞态测试，均通过。
