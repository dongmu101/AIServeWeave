# Claude Code Agent 用量与上游成本

## 升级顺序

先升级 ControlPlane，确认用量库已完成 MySQL 或 PostgreSQL 的 `0009_upstream_cost.sql` 迁移，再升级 Gateway 和 Console。新版 Gateway 仅为 `claude_code_agent` 在内部用量上报中附带运行时 ID `claude_agent_id`，旧控制面可能拒收新字段。Agent 的 DeepSeek 选项可独立升级。旧用量不回填。

## Agent 的 DeepSeek 配置

将以下字段合并到已有的 `claude_code_agent` 实例，保留原有的密钥、模型和别名配置。

```yaml
base_url: https://api.deepseek.com/anthropic
deepseek:
  thinking: passthrough
  tool_continuity: true
```

只有 DeepSeek 官方 Anthropic 端点加载该适配器。其他厂商和自建代理请省略整个 `deepseek` 段，显式设置非默认选项会触发配置校验错误。协议相同或公开模型同名均不会启用适配器。带有效 `safeguards` 的请求跳过思考改写与续接，配置不会赋予节点安全检查能力。

| thinking | 行为 |
| --- | --- |
| passthrough（默认） | 保留请求中的思考设置 |
| auto | 只为单轮纯文本问候、致谢白名单关闭思考。有工具、显式思考设置、output_config 或多轮历史时保持原样 |
| enabled | 强制开启思考 |
| disabled | 强制关闭思考并移除 output_config.effort，保留其他输出设置 |

`tool_continuity` 默认关闭。开启后，原生 Messages 在工具调用后暂存私有思考块及签名，仅在后续工具结果匹配时补回上游请求。按运行时、租户、密钥 ID、模型、用户历史摘要和工具调用顺序匹配。缺少身份、已关闭思考或调用者已提供思考块时不补回。Chat 和 Responses 不使用此缓存。

每个运行时最多保存 64 条，每轮上限 128 KiB，10 分钟过期。仅保存在进程内存中，不写盘、不返回客户端。重启、切换节点或历史变化可能无法续接。续接用于保持工具上下文，可能增加输入量。上线前请用实际工具链验证。参见 [DeepSeek Anthropic 兼容说明](https://api-docs.deepseek.com/zh-cn/guides/anthropic_api/)。

## ControlPlane 的采购价

在已开启计费的控制面合并以下示例。四项单价均为每百万 token 的微美元整数，100 万微美元等于 1 美元。数值只演示计算，请按合同填写。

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

例如输入共 1000 token，其中缓存读取 600、写入 300，普通输入剩 100，另有输出 100。按示例单价，估算采购成本为 100 + 60 + 150 + 200 = 510 微美元。按入账时的上报用量和配置保存估算值。缺少用量、未匹配价格、租户自有节点或自有密钥不计入采购成本统计。平台免费节点仍可能发生成本。失败或取消请求可能产生的上游费用需另行对账。

## 运维用量页

可按时间、租户和模型查看。缓存命中率为缓存读取 token 总量除以含缓存的输入 token 总量，输入为零时显示「—」。比较同类请求的输入、输出、缓存读写与成本，避免将命中率直接当作节省比例。

开启计费时，`/operator/v1/usage/records` 与 `/operator/v1/usage/summary` 可返回 `upstream_cost_micro` 和 `gross_profit_micro`。汇总的 `costed_requests` 表示有成本估算的请求数。毛利仅按这些请求的实扣金额减去估算成本，允许负值。未定价的历史记录显示为未知。租户接口和关闭计费时均不展示采购价或毛利。
