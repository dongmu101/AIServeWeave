# Claude Code Agent 用量与上游成本

## 升级顺序

先升级 ControlPlane，确认用量库已完成 MySQL 或 PostgreSQL 的 `0009_upstream_cost.sql`、`0010_cache_metrics.sql` 和 `0011_cache_metrics_comments.sql` 迁移，再升级 Gateway 和 Console。新版 Gateway 仅为 `claude_code_agent` 在内部用量上报中附带运行时 ID `claude_agent_id`，旧控制面可能拒收新字段。Agent 的 DeepSeek 选项可独立升级。前缀诊断需要同时升级 Agent 和 Gateway。旧用量不回填。

## Agent 的 DeepSeek 配置

以下示例开启全部缓存和工具输出优化。将 `deepseek` 段合并到已有的 `claude_code_agent` 实例，保留原有的密钥、模型和别名配置。新建实例请参考[完整的 runtimes 示例](configuration.md#deepseek-缓存与工具输出优化示例)。

```yaml
base_url: https://api.deepseek.com/anthropic
deepseek:
  thinking: auto
  tool_continuity: true
  cache:
    enabled: true
    diagnostics: true
    stable_system: true
    stable_tools: true
    stable_history: true
    reuse_documents: true
    compact_tool_results: true  # 若要完整保留当前轮工具结果，改为 false
    compact_bash: true
    diff_reads: true
    compact_grep: true
    compact_json: true
```

只有 DeepSeek 官方 Anthropic 端点加载该适配器。其他厂商和自建代理请省略整个 `deepseek` 段，显式设置非默认选项会触发配置校验错误。协议相同或公开模型同名均不会启用适配器。带有效 `safeguards` 的请求跳过思考改写与续接，配置不会赋予节点安全检查能力。

| thinking | 行为 |
| --- | --- |
| passthrough（默认） | 保留请求中的思考设置 |
| auto | 只为单轮纯文本问候、致谢白名单关闭思考。有工具、显式思考设置、output_config 或多轮历史时保持原样 |
| enabled | 强制开启思考 |
| disabled | 强制关闭思考并移除 output_config.effort，保留其他输出设置 |

带调用方工具的 Chat 与 Responses 会把思考强度写入 `output_config.effort`，没给输出上限时使用更大的默认值，见[思考强度与输出上限](../service/aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md#带调用方工具时的思考强度与输出上限)。`thinking: disabled` 仍会移除思考强度。

`tool_continuity` 默认关闭。开启后，原生 Messages 在工具调用后暂存私有思考块及签名，仅在后续工具结果匹配时补回上游请求。按运行时、租户、密钥 ID、模型、公开模型、会话摘要、用户历史摘要和工具调用顺序（ID 与名称）匹配。建议每条独立会话固定使用唯一的 `X-Claude-Code-Session-Id`。缺少身份、已关闭思考或调用者已提供思考块时不补回。Chat 和 Responses 不使用此缓存。

调用方应原样保留上轮的 `tool_use.id`，并在 `tool_result.tool_use_id` 引用该值。同时改写两处 ID 也会导致私有续接失配。原生透传 Messages 遇到上游 HTTP 400 或 422 时，Gateway 返回 HTTP 400 `invalid_request_error`，隐藏上游错误正文。Agent 不会自动关闭思考重试。

每个运行时最多保存 64 条，每轮上限 128 KiB，10 分钟过期。仅保存在进程内存中，不写盘、不返回客户端。重启、切换节点或历史变化可能无法续接。续接用于保持工具上下文，可能增加输入量。上线前请用实际工具链验证。参见 [DeepSeek Anthropic 兼容说明](https://api-docs.deepseek.com/zh-cn/guides/anthropic_api/)。

## 提高前缀复用率

DeepSeek 的[上下文缓存](https://api-docs.deepseek.com/zh-cn/guides/kv_cache/)由上游自动管理。`deepseek.cache.enabled` 仅控制本地优化，省略时关闭。子开关也默认关闭。建议先只开启 `enabled` 和 `diagnostics` 采集基线，再按变化来源逐项打开优化。所有开关均跳过带有效 safeguards 的请求。

| 子开关 | 作用和边界 |
| --- | --- |
| stable_system | 把纯字符串变成文本块，统一 JSON 对象字段顺序。保留指令、动态文字和已有块的顺序。调用方应避免把时间戳和随机 ID 插在系统提示开头 |
| stable_tools | 按名称排序自定义工具并规范参数对象字段顺序。含重名、特殊工具、缺少 schema 或工具级缓存标记时整组跳过。依赖工具排列顺序时关闭 |
| stable_history | 统一历史消息的 JSON 对象字段顺序，保留数组顺序、文本和数字精度。工具输入依赖对象键顺序时关闭 |
| reuse_documents | 在原生 Messages 中复用相同内嵌 base64 文档的转换结果，包括 PDF 生成的页面图片。原生图片本来直接透传。按运行时、租户和密钥 ID 隔离，最多 32 份，估算载荷总计 16 MiB，每份保留 5 分钟。转换结果含原文，限进程内存，关闭运行时清空。敏感文档可关闭 |
| compact_tool_results | 单次请求内重复的成功纯文本工具结果达到 4096 字节时保留第一次原文，用向前引用代替后续副本。跳过错误、混合媒体和带缓存标记的结果。不改用户正文，不调用摘要模型。可能影响模型引用工具结果，建议先小流量验证 |
| compact_bash | 历史 Bash 输出超过 16 KiB 且截取能缩短内容时，首尾各保留约 8 KiB，按 UTF-8 字符边界切分，标明省略字节数。检测到常见报错或堆栈标记时保留原文 |
| diff_reads | 对同一请求中 `file_path` 和全部读取参数相同、各至少 4096 字节的历史 Read，以最近保留的完整结果为基准，发送变化行及其位置。行数变化时发送去除公共首尾后的整个变化区间。补丁不比原文短时保留原文 |
| compact_grep | 历史 Grep 输出超过 200 行时，按原顺序保留前 200 行，其余替换为省略行数提示。保留重复行、空行和上下文分隔符 `--`，不改写已保留的行。需要完整匹配列表的任务请关闭 |
| compact_json | 对历史工具返回的完整 JSON 对象或数组文本，达到 4096 字节时移除字符串外的格式空白，保留数字原文、键顺序与字符串内容。跳过 Read 和 Bash（可能是 `cat` 等输出的文件原文，之后的 Edit 需要逐字引用），也跳过匹配不到 `tool_use` 的结果。`compact_bash` 不截取合法的 JSON 输出 |
| diagnostics | 原生 Messages 比较本运行时相同租户、密钥、模型和会话的上一次完成请求。按系统、工具、消息顺序记录第一处变化。最多 128 个会话，每个最多 2048 条消息，只保留摘要，30 分钟后视为无基线 |

Gateway 默认开启 `-session-affinity`。优先使用明确的会话标识，如 `X-Claude-Code-Session-Id`。未提供标识且首条为用户消息的无安全策略原生 Messages 使用租户、调用身份、公开模型和首条内容摘要作为路由提示。相同开场白可能合并诊断基线，请尽量提供独立会话 ID。相同会话对同优先级模型按权重稳定选取，仍按授权、可用性、负载和冷却规则切换。权重按会话分配，单个长会话的请求量可能偏向一个上游。关闭会话亲和后恢复逐次抽选。

前缀比较只使用应用本地配置后准备发送的 system、tools、messages。输入只是追加时计入前缀保持一致。上游淘汰、模型切换、分词和其他参数都可能让实际命中率不同。比较前后请使用同模型、相近任务和相同时间跨度，并同时观察总输入、命中率及采购成本。

### 历史工具输出

`compact_bash`、`diff_reads`、`compact_grep`、`compact_json` 独立于旧的 `compact_tool_results`，都需要 `cache.enabled: true`。四项只处理最后一条 assistant 消息之前的成功工具结果，支持字符串和单一文本块。原有精确去重开关仍可替换当前轮的重复副本。要保证当前轮原文完整，请将它保持为 `false`。

Agent 按 `tool_use_id` 匹配上一条 assistant 消息中的工具，工具名区分大小写。只改变发给上游的历史副本，保留工具 ID、用户正文、错误结果、含缓存标记的结果和混合媒体。不会读取本机文件或跨请求保存文件内容。建议先试 `compact_json`，再按任务启用其他三项。截取可能遗漏日志中间的重要内容，差分引用也可能增加模型理解难度。当前轮转为历史时，前缀可能变化，需结合总输入量和实际成本评估。

## ControlPlane 的采购价

在已开启计费的控制面合并以下示例。四项单价均为每百万 token 的微美元整数，100 万微美元等于 1 美元。四项都必须填写，不适用的填 0；缺项时控制面启动报错。数值只演示计算，请按合同填写。

```yaml
Billing:
  ClaudeAgentCosts:
    - NodeID: node_example
      RuntimeID: deepseek-agent
      Model: claude-opus-5-5
      Input: 1000000
      Output: 2000000
      CacheRead: 100000
      CacheWrite: 500000
```

按节点 ID、Agent 实例 ID、公开模型 ID 精确匹配。用户照常按公开模型售价、方案倍率和减免规则扣费。采购价独立计算，不影响用户扣款，也不应用销售倍率。同名订阅节点不会套用该采购价。

例如输入共 1000 token，其中缓存读取 600、写入 300，普通输入剩 100，另有输出 100。按示例单价，估算采购成本为 100 + 60 + 150 + 200 = 510 微美元。按入账时的上报用量和配置保存估算值。上报为一小时缓存写入的 token 与用户扣费一致，按普通输入单价的两倍估算。缺少用量、未匹配价格、租户自有节点或自有密钥不计入采购成本统计。平台免费节点仍可能发生成本。失败或取消请求可能产生的上游费用需另行对账。

## 运维用量页

可按时间、租户和模型查看。缓存命中率为缓存读取 token 总量除以含缓存的输入 token 总量，输入为零时显示「—」。比较同类请求的输入、输出、缓存读写与成本，避免将命中率直接当作节省比例。

开启计费时，`/operator/v1/usage/records` 与 `/operator/v1/usage/summary` 可返回 `upstream_cost_micro` 和 `gross_profit_micro`。汇总的 `costed_requests` 表示有成本估算的请求数。毛利仅按这些请求的实扣金额减去估算成本，允许负值。未定价的历史记录显示为未知。租户接口和关闭计费时均不展示采购价或毛利。

### 缓存诊断与收益

运维页显示无历史样本、前缀保持一致及三类首个变化的请求数。在租户或模型行展开命中率可查看分组。运维汇总字段为 `cache_samples`、`cold_prefixes`、`system_changes`、`tool_changes`、`history_changes`。单笔运维用量的 `cache_prefix` 取值如下。租户接口没有这些字段。

| 值 | 含义 |
| --- | --- |
| 缺省 | 未诊断 |
| -1 | 无可比较的历史 |
| -2 / -3 | 内容相同 / 仅追加 |
| -4 / -5 | 系统提示 / 工具定义首先变化 |
| 正数 | 第一条变化的消息序号，从 1 开始 |

计费开启、采购价匹配且用量无需校正时，按同一请求全部输入以普通价计费的假设总成本减去实际用量对应的估算采购成本，得到 `cache_savings_micro`。已计入写入溢价，可以为负。`cache_miss_cost_micro` 为普通输入行的估算成本，不含缓存读写和输出。金额单位为微美元。上例的无缓存成本为 1200，净节省 690，普通输入成本 100。汇总的 `savings_requests` 是有收益估算的样本数。未估算的历史请求不参与，用户扣费不变。
