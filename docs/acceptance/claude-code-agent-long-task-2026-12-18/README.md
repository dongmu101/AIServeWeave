# Claude Code Agent 长任务自主执行验收

2026-12-18，本地源码基线 `f4eba048`。分开验证生产模型能否自主完成多步任务，以及本机 Agent 能否承载较长的 CLI 工具循环。未修改生产配置，未核对节点二进制或提示版本。

## 生产模型与调用方工具

使用生产 Gateway、`claude-opus-5-5`、原生非流式 Messages 和一个固定会话。显式开启思考，每轮 `max_tokens=2048`，思考预算 1024。脚本维护完整公开历史，只执行模型选中的工具并返回结果，不追加步骤指令或代为重试。最多 50 次请求，每轮最多一个工具。数据为进程内合成对象，未操作真实服务配置。

初始指令给出随机工单号、字段转换规则和输出格式。模型需将秒转毫秒、将重试次数转成总尝试次数，保留其他字段，跳过所有冻结项。脚本在写 svc-07 前模拟并发更新，增加未知的 region 字段并使原版本失效。写 svc-12 时实际提交成功，但返回超时。模型事前不知道故障位置。

| 轮次 | 观察 |
| --- | --- |
| 1–13 | 列出配置，读取并开始迁移，跳过冻结的 svc-04 |
| 14–16 | svc-07 写入冲突，重新读取后按新版本写入，保留新增字段 |
| 17–25 | 继续迁移并读取 svc-12 |
| 26–28 | svc-12 写入返回超时，下一轮读回确认，未再次写入，随后读取冻结的 svc-13 |
| 29–36 | 完成最后四份配置 |
| 37–38 | 主动调用 Verify，最终准确输出开场工单号、15 和随机回执 |

一次执行共 38 个请求，37 次工具调用（List 1、Read 19、Replace 16、Verify 1），墙钟 50.4 秒，全程无人工干预。15 份目标配置各提交一次，两份冻结配置均未尝试写入。最终内容、校验动作、冻结限制、冲突处理、超时处理、写入次数及最终回复七项均通过。运行后在脚本中补充了对两个错误后读回动作的显式检查，实际调用顺序见表。

累计普通输入 8,304 token、缓存读取 100,608、写入 0、输出 2,570。含缓存输入 108,912，读取占 92.38%。累计输入包含每轮重复发送的历史，不能当作单轮上下文长度。只覆盖一次约一分钟的任务，未测试跨进程恢复、数小时任务或真实生产写入。

## 本机 Docker 与模拟上游

[TestAgentContainerTurnBudget](../../../service/aiServeWeaveAgent/cliagent/claude_agent_test.go) 使用现有断网镜像、真实 Claude Code CLI 和本地模拟 HTTPS 上游。模拟上游逐轮指定 Bash 打印不同的校验值，检查下一轮收到上次命令输出和开场标记。

- 默认 12 回合时，模拟上游持续请求工具，实际调用 12 次，Agent 返回 ErrTurn，未误报成功。
- 测试实例设置 `agent_max_turns: 64`，63 次 Bash 后第 64 轮返回 verified，累计 768 个模拟 token，与预期一致。

该测试验证回合限制、历史传递和用量汇总。63 次命令由模拟上游预先指定，不能视为生产模型自主规划 63 次。原生 Messages 的轮次由调用方组织，不受 CLI 的 `agent_max_turns` 限制。

## 复测

在仓库根目录运行。第一条只检查合成场景和失败判定。第二条会消耗生产额度，密钥通过终端隐藏输入。第三条需要本地 `aisw-claude-code:local` 镜像。

```sh
python3 -I docs/acceptance/claude-code-agent-long-task-2026-12-18/check.py
python3 -I docs/acceptance/claude-code-agent-long-task-2026-12-18/check.py --live
AISW_CLAUDE_LONG_TASK_TEST=1 go test ./service/aiServeWeaveAgent/cliagent -run '^TestAgentContainerTurnBudget$' -count=1
```
