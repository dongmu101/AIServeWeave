# 7x-agent

## 百炼的 HappyWan 与万相 3.0 视频模型（2027-01-01）

- `qwen` 供应商支持 `happywan*` 与 `wan3.0-video*`，同样必须写进 `models` 才开放。
- `happywan*` 在共用的 DashScope 域名上不发布，警告说明须改用业务空间专属域名。
- **行为变化**：`happywan*`、`happyhorse*`、`happyoyster*` 不再被当作聊天模型。后两者没有对应的客户端，不发布。

代码已交付，默认测试与竞态检查通过。未部署，真实 Key 待验收。参数见[百炼说明](../../common/runtime/qwen/README.md#视频)。

## 阿里云百炼的图像、视频与重排（2027-01-01）

`kind: qwen` 改由新包 [common/runtime/qwen](../../common/runtime/qwen/README.md) 提供，旧配置不用改。

- 对话、向量与模型列表使用 OpenAI 官方 Go SDK，重排、图像与视频调用百炼原生接口。
- 向量与重排模型默认开放。图像与视频模型必须写进 `models` 才开放，此时列表要包含节点提供的全部模型。
- 视频沿用现有的工作流操作，运行 ID 是百炼的任务 ID，Agent 重启不影响已提交的任务。创建任务从不重试。
- 结果文件的下载防护从 `apimart` 抽到 [common/mediafetch](../../common/mediafetch/mediafetch.go) 共用：只连公网 https 地址，拒绝重定向，不携带 Key。

**行为变化**：`qwen-mt-*`、语音与 OCR 等模型仍不列出；`text-embedding-*` 与重排模型升级后自动开放，重排开始计费。

代码已交付，默认测试、竞态检查与模拟百炼的端到端测试通过。未部署，真实 Key 待验收。

## Claude Code Agent 的上下文窗口与压缩点（2026-12-30）

使用 DeepSeek 官方端点时，CLI 任务与协作房间的回合现在声明 1M 上下文，并在约 75 万 token 时压缩，见[上下文超长与压缩](cliagent/CLAUDE_AGENT.md#上下文超长与压缩)。解决两个问题：

- Claude Code 2.1.323 之前的版本把 DeepSeek 模型当作 200K，过早压缩。之后的版本已默认按 1M 处理，每日更新的默认镜像不受此项影响。
- CLI 自身约在 97 万 token 时压缩，摘要请求可能超出上游上限。被拒绝后，CLI 会丢弃包含任务本身的最早消息。

**行为变化**：新版 CLI 的压缩点由约 97 万提前到约 75 万。只需升级 Agent，不必重建镜像，配置不变。

代码已交付，默认测试通过。已用真实 Claude Code 2.1.322、2.1.346、2.1.358 和模拟上游验证窗口与压缩点，并在严格执行 1M 上限的模拟上游上复现了丢弃任务的情况。未部署，真实 DeepSeek 的超长任务待验收。

## Claude Code Agent 长任务的时限与限流等待（2026-12-30）

Docker 模式的长任务此前常在完成前失败，原因有三：

- 总时限固定为 5 分钟。现在可用 `request_timeout` 设置，最长 30 分钟，见[请求时限](cliagent/CLAUDE_AGENT.md#请求时限)。**默认值不变，需要修改配置才会放宽。**
- 工具静默运行超过 60 秒，任务就被当作卡住而终止。现在工具运行期间不计空闲时间。
- 任务中途遇到一次限流或过载就整体失败。现在 Agent 等待后重发该次调用，单次调用最多等 5 分钟，见[上游限流与过载](cliagent/CLAUDE_AGENT.md#上游限流与过载)。协作房间的回合同样适用。

另外，单个任务的容器输出上限由 128 MiB 提高到 2 GiB，与协作房间一致，避免带图片的多回合任务因反复发送对话而失败。

**行为变化**：限流时任务会占用并发名额等待，而不是立即返回 429。`request_timeout` 对其他运行时也生效（`claude` 与 `claude_vscode` 除外），以前写了会被忽略，超出范围现在会拒绝加载。只需升级 Agent，不必重建镜像。

代码已交付，默认测试与竞态检查通过。已用本机 Docker 中的真实 Claude Code 和模拟上游验证工具静默、限流等待后继续，以及一次 290 秒的限流等待。未部署，真实上游限流和接近 30 分钟的任务待验收。

## Claude Code Agent 带工具请求的输出上限与思考强度（2026-12-30）

连接 DeepSeek 官方端点的 `claude_code_agent`，处理带调用方工具的 Chat 与 Responses 时有两个问题：

- 调用方没设置输出上限时，首次工具调用之后的每一轮都只有 4096，思考可能用完额度，返回空内容或不完整的工具调用。现在默认 65536，思考强度为 `max` 时 131072。
- 思考强度换算成了 DeepSeek 不读取的 `budget_tokens`，选哪一档都没有区别。现在写入 `output_config.effort`。

**行为变化**：没设置上限的请求可能输出更长，耗时和用量随之增加，显式设置的上限不变。其他上游、原生 Messages 和 CLI 任务不受影响。只需升级 Agent，配置不变，见[说明](cliagent/CLAUDE_AGENT.md#带调用方工具时的思考强度与输出上限)。

代码已交付，默认测试通过。新增用例经 mTLS 隧道覆盖 Chat、Responses 和工具结果之后的回合，上游为内存模拟。未部署，真实 DeepSeek 下的效果与用量变化待验收。

## Claude Code Agent 上游限流分类（2026-12-30）

`claude_code_agent` 的上游返回 429 时，此前与后端故障一样报 502，也不换节点，连续 5 次会触发熔断。现在报 429 并带上等待时间，503、529 保留状态码并允许换节点，见[上游限流与过载](cliagent/CLAUDE_AGENT.md#上游限流与过载)。**行为变化**：429 之后 Gateway 会暂停向该节点的这个模型派发，上游没给等待时间时为 30 秒。只需升级 Agent，配置不变。

代码已交付，Agent 与 Gateway 端到端默认测试通过。新增用例经 mTLS 隧道覆盖 Messages 与 Chat 的流式和非流式请求。未部署，真实上游限流待验收。

## 隧道传输优化（2026-12-30）

1. [对话请求只传增量](tunnel/README.md#对话请求只传增量)。Agent 在内存中保留最近的请求，最多 64 MB、10 分钟，不落盘。两端都升级才生效。
2. [Control 断开时不再切断在途请求](tunnel/README.md#control-断开时的在途请求)，并在新的 TCP 连接上重连。只升级 Agent 即可生效。
3. 重连后告知 Gateway 旧链路已停用，由它立即清槽并重发未送达的请求。两端都升级才生效。

代码已交付，默认测试、隧道包竞态检查与故障注入通过。临时端到端用例在回环 mTLS 上覆盖增量还原、Agent 重启、Control 断开或静默、整条链路静默、持续断线下的并发对话，以及与 `b2e7c31d` 构建的新旧混跑。未部署，真实跨境链路待验收。

## 隧道自动返回默认路径（2026-12-30）

开启 `gateway.direct_fallback` 的节点切到直连后，此前会一直停在直连，直到直连也失败或 Agent 重启。现在默认路径恢复约 3 到 4 分钟后自动返回，不中断请求，见[返回默认路径](tunnel/README.md#返回默认路径)。只需升级 Agent，配置不变。Gateway 需为 v5.3.6 或更高版本，否则返回时尚在途中的请求会失败。

代码已交付，隧道包默认测试与竞态检查通过。临时测试用真实 Gateway、回环 mTLS、可切断的默认路径和限速直连验证：切换期间在途的 1.6 MB 请求与运行中的流都完成，后端没有重复执行，并发小请求没有失败。未部署，真实 TUN 代理与跨境链路待验收。

## Claude Code Agent 思考强度（2026-12-29）

`claude_code_agent` 的 CLI 任务此前忽略 Chat 的 `reasoning_effort` 和 Responses 的 `reasoning.effort`，现在会传给 Claude Code，两种运行模式都支持，见 [思考强度](cliagent/CLAUDE_AGENT.md#思考强度)。只需升级 Agent。已用真实 CLI 2.1.358 和本机模拟上游确认请求中的 `output_config.effort`，Docker 模式以宿主机进程代替容器运行 runner。未部署，真实容器与上游待验收。

## Claude 桥接节省 token 与工具内容完整性（2026-12-29）

代码已交付，默认测试通过。工具内容、请求前缀与追问复用已用真实 CLI 2.1.358 和本机模拟上游验证。真实订阅下的缓存命中率、额度节省和长时间运行尚未验收。只需升级 Agent。

- 工具说明、较大的工具结果和较长的失败输出完整交给模型；历史中的工具名与 CLI 注册名一致。
- 历史按用户提问分块，桥接 CLI 共用固定的空工作目录，追问可读取此前的缓存。
- 带工具的会话回答后保留 CLI 最多 15 分钟，追问交给同一进程；需要名额时立即回收。每个保留的进程占用内存。
- 工具参数的等价写法不再触发重开 CLI。以往 33 次重开都归类为 `tool_input`，当时没有记录具体差异，不能确认全部由此消除；日志现在记录差异类别。
- 日志新增 `bridge_*_tokens`、`bridge_reuse_miss`。
- Chat 与 Responses 由 Gateway 折叠历史，不受益于分块与复用。

细节见 [claudecode README](claudecode/README.md#追问复用-cli)。

## 工具回合中途改变工具列表（2026-12-29）

[兼容桥接](claudecode/README.md#生命周期与限额)续接时，工具列表变化不再返回 400 `continuation_config_mismatch`，改为用当前列表开启新 CLI 并从调用方记录恢复，结果不投递给旧 CLI。恢复回合记录 `bridge_restore_reason=tools_changed`。生产日志中 2026-12-26 有两次此类拒绝。只需升级 Agent。默认测试通过，临时测试覆盖配置组合、并发、取消及真实 mTLS 隧道。未部署，真实 Harness 会话待验收。

## 历史中未声明的工具（2026-12-29）

兼容桥接不再因历史 `tool_use` 的工具未在本次 `tools` 中声明而返回 400，见[支持范围](claudecode/README.md#兼容桥接的支持范围)。Gateway 有配套修改，需先升级 Agent。默认测试与临时的续接、竞态检查通过。未部署，真实 Harness 会话待验收。

## Claude Code Docker 探测（2026-12-29）

Docker 模式的 `claude_code_agent` 按运行时和镜像 ID 复用[容器验证结果](cliagent/CLAUDE_AGENT.md#docker-健康检查)，失败后指数退避。只需更新 Agent。Agent 全包默认测试和 cliagent 竞态检查通过。本机 Docker 29.10.2 使用模拟版本输出的临时镜像验证，连续三次检查只创建一个容器，模拟一小时到期后再次创建。未部署，未在故障节点或真实 Claude 镜像上验收。

## 多 Agent 协作（2026-12-29，代码已交付，未部署，真实上游待验收）

Docker 模式的 `claude_code_agent` 可承载[协作房间成员](cliagent/CLAUDE_AGENT.md#协作房间成员)：每名成员一个持久 Docker 卷、容器内 MCP 工具、代码快照与 git bundle 传递。实现在 `cliagent/collab.go`、`collab.cjs`、`collab_mcp.cjs`。`agent_collab` 默认关闭，镜像缺少 `/workspace` 时不上报 `agent_run`。本地设置页没有这三个配置项，保存时保留原值。工作区大小靠定期检查，不是磁盘配额。宿主机模式、订阅账号和 Codex 不支持。[验收状态](../../docs/agent-collaboration.md#验收状态)。

## 慢链路大请求断线（2026-12-28）

隧道 [连接窗口](tunnel/README.md#http2-流控窗口) 改为 2 MiB，慢链路传输大请求时不再被 Gateway 的 keepalive 误判断开。临时测试用限速代理复现旧窗口断开，新窗口下传输完成、槽可复用，停住的链路仍会断开。未部署，尚未在真实跨境链路验收。

## Claude Code VS Code 运行时（2026-12-28）

[`claude_vscode`](README.md#claude-code-官方-vs-code-扩展) 已接入本地声明、设置页、健康检查和隧道派发。默认关闭，依赖单独启动的本机工作区池。两个真实工作区完成离线回显验证，本地配置页和定向竞态检查通过。未部署，尚未验证真实上游。

## OpenAI 图片（2026-12-27）

本机 `kind: openai` 复用已有 Key，支持图像模型发现、文生图、参考图和局部重绘。本地模拟上游和定向竞态测试通过。未部署或使用真实 Key 验收。[OpenAI 图片配置与验收](../../docs/studio-openai-images.md)。

## Claude 5.6 兼容（2026-12-25）

[订阅运行时](claudecode/README.md#思考内容) 的 5.6 桥接使用自适应思考，原生回合保留默认思考签名。自定义工具直连按上游区分 5.6 与使用同名别名的 DeepSeek。默认测试、模拟 CLI 和本地 HTTP 上游验证通过。需配套 Gateway，尚未部署或使用真实 5.6 验收。

## 客户端工具注册与动态发现（2026-12-21）

Codex 先保留客户端原名，再处理别名冲突，对已知终端参数补齐整数约束。Codex、Antigravity 和 Claude Code Agent 自定义工具路径使用共享注册表。Claude CLI 订阅会话的工具配置仍固定。默认回归通过。真实 Codex 首轮搜索、第二轮重建线程并调用新工具、第三轮复用工具回调，均在本机隧道通过。尚未部署。

## 客户端工具兼容层（2026-12-20）

[Codex](codexcli/README.md#工作区工具选择) 和 [Antigravity](cliagent/README.md#antigravity-结构化输出与工具调用) 共享工作区工具识别、快捷入口和回调还原。默认测试和共享包竞态检查通过。本机原版 Codex 客户端经 Gateway、mTLS 和 Agent 调用真实模型，成功读回客户端随机文件。Antigravity 已验证模拟 CLI 的工具回传和超限回退，尚未使用真实 CLI 验收。本次改动尚未部署。

## Codex 客户端源码读取（2026-12-20）

报障节点的诊断日志显示，部分请求使用了先前未识别的代码模式入口。Agent 现兼容 `functions__exec`、`functions.exec`、`exec`，回调保留原名。客户端提供 `ALL_TOOLS` 但没有明确声明终端时，可先查询客户端目录。见[终端入口和日志](codexcli/README.md#工作区工具选择)。仅需更新 Agent。

本机 Codex 客户端经 Gateway、mTLS 和 Agent 调用真实模型，读取客户端随机文件并续接成功。模拟先前回答无法读文件的历史时，真实模型在两种新增入口下均请求读取 README。单独的 `exec` 通过真实模型和本机隧道回传模拟文件结果。Codex 包竞态测试、Gateway 的 Codex 端到端测试和静态检查通过。

报障节点切换至修复版后，用户已确认 VS Code 扩展可读取项目文件和项目外的 macOS 系统版本文件。复验期间 6 条回合日志均记录 `client_exec_form=bare`、`client_terminal=code_mode` 和 `client_code_mode=terminal`，其中 4 条为工具续接。此次验证覆盖以 `exec` 到达 Agent 的客户端读取请求，未验证写入权限。

## Codex CLI 进程和会话复用（2026-12-19）

工具调用用一次性 ID 和完整历史匹配后，直接回复原进程的动态工具回调。已完成对话仅凭新版 Gateway 提供的已鉴权会话摘要和相同历史续接。空闲进程最多 4 个，90 秒回收，单个进程最多服务 64 次请求。详见 [进程和会话复用](codexcli/README.md#进程和会话复用)。

Codex 包竞态测试、Agent 主包和隧道测试、双服务编译通过。模拟十次连续工具调用使用一个进程。真实 gpt-6.3-astra 的工具回传和普通对话续接通过。未部署。

## Codex 工作区工具选择（2026-12-19）

Codex 对话将 system 历史按 developer 注入，识别客户端代码模式中声明的终端方法，提示模型读代码时优先选文件或终端工具。客户端保留 Computer Use、命令执行和审批。只需更新 Agent。见 [工作区工具选择](codexcli/README.md#工作区工具选择)。

Codex 包默认和竞态测试、go vet、Gateway 工具转换与隧道测试通过。Mac mini 已部署。真实 gpt-6.3-astra 在模拟界面工具和终端同时可用时选择了终端快捷入口，参数包含仅在客户端指令中提供的随机文件名。原版 Codex 客户端通过临时 Gateway 读文件并回传结果成功。另一台电脑的 VS Code 公网链路尚未复验，聊天仍不支持截图输入。

## Codex CLI 0.179.0 启动兼容（2026-12-19）

移除会导致 app-server 启动退出的 `tools.view_image=false`，聊天和生图均保留 `features.view_image=false`。只需更新 Agent。Codex 包、Gateway 模拟隧道测试通过。Mac mini 常驻 Agent 已更新，模型发现恢复，Gateway 隧道已连接。本机临时 Gateway 的真实流式推理测试通过，另一台电脑的 VS Code 到公网 Gateway 链路尚未复验。

## Codex 宿主 MCP 隔离修复（2026-12-19）

原来的 `-c mcp_servers={}` 不能隔离宿主 MCP：空表与本机 `config.toml` 合并后什么也删不掉，每次 Chat、生图请求与健康检查都会启动宿主配置的 MCP 服务，带 `required` 且不应答的服务会让 `thread/start` 在 30 秒后失败。现改为 `thread/start` 前经 `config/read` 读出生效的 MCP 服务，在线程配置里逐个设为 `enabled=false`，读取失败时请求失败。见 [协议与隔离边界](codexcli/README.md#协议与隔离边界)。只需升级 Agent，无配置变更。本机 VS Code 插件附带的 codex-cli 0.179.0-alpha.5.1 实测：修复后宿主 MCP 启动 0 次、`thread/start` 约 1.4 秒返回；修复前同配置启动 4 次并卡到 60 秒期限。Codex 包默认与竞态测试、Gateway Codex 端到端测试通过。未在 Mac mini 的 0.177.3 与真实推理上复验，生产节点未部署。

## Codex 客户端自动审核（2026-12-19）

Agent 适配 [Codex 自动审核的四字段输出格式](codexcli/README.md#codex-客户端自动审核)，补充聊天失败分类。仅需更新 Agent，无配置变更。使用本机 VS Code 插件附带的 Codex、Gateway 请求转换和隧道编解码复现严格输出缺少必填声明。在 Mac mini 的独立 Codex 0.177.3 进程与模拟上游验证了修复前拒绝、修复后完成、审核拒绝仍生效及模拟 MCP 工具回调。Codex 包、Gateway 端到端默认测试及 Codex 定向竞态测试通过。生产日志未保存原始请求，尚不能确认所有失败的根因，未验证真实上游。

## Claude Code Agent 镜像缺失时自动拉取（2026-12-18）

Docker 模式的 `claude_code_agent` 在运行时启动后于后台检查 `agent_image`，本地没有时自动拉取：默认 `aisw-claude-code:local` 拉取 `docker.io/dongmu101/aisw-claude-code:latest` 并在本地打标签，之后照常每日更新 Claude Code；自定义镜像按原名拉取，不更新。拉取失败 5 分钟后重试，单次拉取期限 1 小时，本地已有的镜像不会被覆盖。容器启动仍为 `--pull=never`。见 [Docker 模式](cliagent/CLAUDE_AGENT.md#docker-模式默认)。只需升级 Agent。单元测试用假 Docker 覆盖默认与自定义镜像的已存在、缺失、拉取失败、打标签失败、拉取后仍缺失、取消、并发只拉一次和自定义镜像不查询 npm。未在真实 Docker 和 Docker Hub 上实测，生产节点未部署。

## Claude Code Agent 子代理、任务清单与离线工具链（2026-12-18）

Docker 模式的 `claude_code_agent` 放行子代理（`Agent`/`Task`）和任务清单工具（`TaskCreate` 等/`TodoWrite`）。中继不再按 `agent_max_turns + 4` 截断上游调用，runner 也不再在排队请求达到 4 个时退出，单次任务由主会话回合数和请求时限约束，宿主机模式不变。容器 `/tmp` 改为可执行，编译产物和 `go test` 才能运行。示例镜像预装 Go、gcc/g++/make、Python 3、git、jq、ripgrep、sqlite3，新增 `verify-code`、`deliver-patch` 技能，并改写项目说明。文档新增[选择用法](cliagent/CLAUDE_AGENT.md#选择用法)，推荐在真实仓库中编程时用本机 Claude Code 连接 Gateway。见 [Docker 模式的工具、技能和记忆](cliagent/CLAUDE_AGENT.md#docker-模式的工具技能和记忆)。已有部署需升级 Agent 并重新构建 `:local` 镜像。本机 Docker 用模拟上游实测：Claude Code 2.1.352 并行启动 5 个子代理，均在容器内通过 `go test`，18 次上游调用全部成功；原有容器测试与回合上限测试通过。未用真实 DeepSeek 验证模型实际使用子代理和任务清单的效果，本机 Claude Code 连接 Gateway 的用法已在 [2026-12-17](../../docs/acceptance/claude-code-agent-deepseek-2026-12-17/README.md#结果) 通过基本工具链验收，未覆盖子代理。生产节点未部署。

## Claude Code Agent 镜像自动更新（2026-12-18）

使用默认镜像的 Docker `claude_code_agent` 在启动时和之后每天检查 npm 上的 Claude Code 最新版。版本不同时在 `:base` 上叠加安装，检查通过后切换 `:local` 标签。示例 Dockerfile 改为安装最新版。见 [Claude Code 自动更新](cliagent/CLAUDE_AGENT.md#claude-code-自动更新)。只需升级 Agent，已有镜像无需手动重建。单元测试覆盖手动构建、已托管、基础镜像丢失、已是最新、构建与检查失败、版本注入、代理参数、并发和调度。本机 Docker 29.10.1 实测把手动构建的 2.1.346 镜像更新为 2.1.352，保留了 profile、project 内容，第二次检查跳过构建；更新后的镜像通过了容器工具任务和超长压缩测试。生产节点未部署。

## Claude Code Agent 上下文超长后压缩（2026-12-18）

Docker 与宿主机 CLI 任务遇到上游 400、413、422 时，Agent 把原始错误交给 CLI，CLI 可压缩后重试，不再立即中止。仍失败时报 400，不再报 502。原生 `/v1/messages` 识别到上游超长时返回固定的 `prompt is too long`，经 Gateway 透传，客户端据此压缩。见[上下文超长与压缩](cliagent/CLAUDE_AGENT.md#上下文超长与压缩)。只需升级 Agent。Agent 全包测试和竞态测试通过。本机用 Claude Code 2.1.351、node 运行的容器 runner 和模拟上游，验证了超长后压缩并重试成功，之后又在本机 Docker 中用 2.1.352 镜像复验。未用真实 DeepSeek 验证，尚未部署。

## Claude Code Agent 长任务自主执行（2026-12-18）

[长任务专项验收](../../docs/acceptance/claude-code-agent-long-task-2026-12-18/README.md)中，生产原生 Messages 在 38 轮内自主调用工具 37 次，完成 15 份合成配置迁移，保留并发更改且未重复写入。本机 Docker 配合模拟上游验证默认 12 回合限制和 64 回合完成。未验证生产 Docker 自主长任务或跨进程续跑。

## Claude Code Agent 跨文件修改（2026-12-18）

已加入通用编程指导，提示模型检查接口和调用方、分步实施并验证失败路径。客户端注入通用提示后，用原始任务预演 1 次，7 轮完成，独立检查 70/70。首次写文件使用 7,634 / 8,192 个输出 token，仍有耗尽风险。只需升级 Agent，无需调整 YAML，尚未部署。

[生产 Messages 合成 Go 项目验收](../../docs/acceptance/claude-code-agent-refactor-2026-12-18/README.md)中，明确分阶段顺序和接口原子性后，模型 9 轮完成三个源码文件及测试，独立复验 70/70。原提示开启思考时两次未产出修改，关闭思考时生成的备用路径在库存不足时部分扣减。尚未验证大型真实仓库。

## Claude Code Agent 错误恢复与自主纠错（2026-12-18）

新增工具错误恢复提示，适用于 Docker 工作区和声明可用工具的直连请求。Agent 全包、Gateway 端到端、DeepSeek 默认测试和定向竞态测试通过。客户端通过生产网关预演最终提示，10/10 通过，其中临时只读故障 3/3 恢复。仅需升级 Agent，无需修改配置，尚未部署。

[生产 Messages 调用方工具基线验收](../../docs/acceptance/claude-code-agent-deepseek-2026-12-17/README.md#错误恢复与自主纠错2026-12-18)改动前通过 6/7。模型能根据 Go 测试失败和编辑冲突纠错，提交超时后查询状态，权限不足时停止。临时只读错误未提示时 3 次均未重试，明确允许一次重试后 2 次均成功。宿主机与 Docker 取消测试在模拟上游通过。

## Claude Code Agent 私有思考续接（2026-12-18）

[专项验证](../../docs/acceptance/claude-code-agent-deepseek-2026-12-17/README.md#私有思考续接专项验证2026-12-18)通过本地 mTLS 隧道直接检查模拟上游请求，确认两轮思考块和签名按原位置补回，跨会话不补回。生产四条原始工具链均正确，改写末轮工具 ID 且开启思考仍返回 502。公开响应无法确认生产节点的私有缓存命中。

## Claude Code Agent 工具续接错误分类（2026-12-18）

原生透传 Messages 收到上游 HTTP 400 或 422 时，Agent 将其标记为请求错误，Gateway 返回 400。模拟上游、流式与非流式 mTLS 隧道回归通过。只需升级 Agent，尚未部署。生产改写工具 ID 的 502 仍需核对上游状态并复测。

## Claude Code Agent 生产验收（2026-12-17）

已部署到生产节点。经生产 Gateway 验收宿主机模式：Chat、Responses、Messages、自我介绍、一对多别名、调用方工具、四种思考设置下的 Messages 多轮工具（未开启私有续接）、七类附件、8 路并发与取消后恢复、本机 Claude Code 2.1.351 工具链均通过。带策略请求返回点名 `safeguards` 的 400。随后开启 `deepseek.cache` 诊断，5 种脚本构造的前缀情形在运维用量页按类计数正确。见[验收记录](../../docs/acceptance/claude-code-agent-deepseek-2026-12-17/README.md)。

生产复验中，auto、四组多轮工具链与三种等价前缀改写符合预期。五组合成工具输出总输入从 49,862 降至 24,932 token。改写工具 ID 曾返回 502。私有思考块是否补回、Docker 模式及采购成本与缓存收益估算仍待核实。

## Claude Code Agent 用量（2026-12-17）

DeepSeek 官方端点可选启用前缀诊断、系统提示和工具稳定化、历史格式统一、文档复用及工具结果压缩。默认关闭，思考设置默认透传。见[配置和升级说明](../../docs/claude-agent-usage.md)。

已实现历史 Bash、Read、Grep 和 JSON 工具结果优化。模拟 HTTPS 上游已验证并行调用匹配和当前轮保留，生产合成样本的用量和校验值见上文。

## Claude Code Agent API 安全策略（2026-12-17）

[Claude Code Agent](cliagent/CLAUDE_AGENT.md) 可使用 `supports_safeguards: true` 显式声明 API 上游支持安全策略，保留原始提示和历史，透传实际判定。默认关闭。Agent 和 Gateway 默认测试通过。本机 Claude Code CLI 配合模拟 HTTPS 上游的隧道测试通过，覆盖 SSE 与聚合 JSON。未部署，未验证真实上游。

## Ubuntu 升级时的凭据校验（2026-12-16）

[部署脚本](../../deploy/agent/README.md)在切换版本前通过 systemd 按服务账户、工作目录、HOME 和 PATH 校验配置，保留日志中带引号的运行时 ID 和完整报错。已用 v5.1.0 和模拟凭据在 macOS 复现并验证诊断，部署脚本测试通过 36 项、跳过 1 项 Ubuntu 专用测试。systemd 调用仅用桩验证，未发布，Ubuntu 实机升级待验收。

## 公开模型 ID 与响应过滤（2026-12-16）

Claude Code Agent 自我介绍优先使用 Gateway 传入的公开 ID。直连请求过滤上游思考和响应头。签名思考块续接限制见 [适配器说明](cliagent/CLAUDE_AGENT.md#思考内容与响应头)。本地回归及本机 CLI 配合模拟上游的隧道测试通过。未部署，未验证真实上游。

## Claude Code Agent 一对多别名（2026-12-16）

[模型别名](cliagent/CLAUDE_AGENT.md#模型别名) 支持字符串及非空列表。仅需升级 Agent。配置读写、设置页保存、本机 Claude Code CLI 与模拟上游的 Gateway 隧道测试已通过，覆盖模型列表、Chat 和原生 Messages。未部署，未调用真实上游。

## Claude Code Agent 模型自我介绍（2026-12-16）

[模型自我介绍](cliagent/CLAUDE_AGENT.md#模型自我介绍) 使用公开别名，保留实际上游模型。仅需升级 Agent。本机 Claude Code 与模拟 TLS 上游已验证提示词和模型映射。未部署，真实模型回复待验收。

## 运行时自动检查（2026-12-16）

[Agent](README.md#运行时热重载) 按当前注册实例处理派发，移除重复的 ID 名单。升级前检查自动发现的本机账号，仅需更新 Agent。Agent 默认测试、核心包竞态测试和 Gateway 端到端测试通过，尚未部署。

## Claude Code 宿主机模式（2026-12-16）

[宿主机模式](cliagent/CLAUDE_AGENT.md#宿主机模式) 支持 `agent_mode: native`，按 `agent.yaml` 中的 `api_key`运行本机 CLI，禁用本机工具。旧配置默认使用 Docker。Agent 全包、共享运行时和 Gateway 端到端默认测试通过，关键路径竞态测试和 Linux amd64 交叉编译通过。macOS 上用 Claude Code 2.1.348、本地 Gateway、mTLS 隧道与模拟 HTTPS 上游验证模型别名、流式文本、附件、客户端工具、Messages 和取消。未调用真实 DeepSeek，未部署或在 Linux 服务器实测。

## Agent 进程名（2026-12-16）

[部署脚本](../../deploy/agent/README.md#agent-进程名)、本地开发构建和自动升级使用 `code-<哈希>`，后缀取二进制 SHA-256 前 10 位。已在 macOS 用 `ps` 核对暂存安装和开发构建的进程名。Agent 主包和升级包测试通过，部署测试通过 33 项，跳过 1 项 Ubuntu 专用测试。未部署，未做系统服务和 Windows 实机验收。

## Codex、Antigravity 与 Gemini CLI（2026-12-16）

[CLI 运行时](README.md#额度耗尽与限流) 区分过载、限流和本机容量，按作用范围报告剩余等待时长，校验编码大小和工具历史。新增脱敏回合计数与耗时。本地默认回归和模拟隧道测试通过。未部署，真实账户待验收。

## Claude 附件缓存与原生设置文件（2026-12-17）

附件转换结果改为在运行时内跨回合、跨会话共享（按租户区分，64 MiB 按最近最少使用淘汰，同一附件并发只转换一次），原生路径不再每轮重新转换历史附件，桥接重建与恢复也复用（[附件说明](attachments/README.md)）。原生文档重新编码时不再转义 `<`、`>`、`&`，代码较多且需要改写工具名或转换附件的历史在 2 MiB 设置文件中的占用从约 1.45 倍降到约 1.10 倍（[设置文件上限](claudecode/README.md#原生大请求与-cli-设置文件上限)）。Claude Code 2.1.351 实测仍拒绝 2 MiB 以上的设置文件；客户端会把超限 413 识别为 "Prompt is too long" 并尝试压缩。Agent 全包测试通过；真实订阅未验收。

## Claude 兼容桥接历史不匹配恢复（2026-12-18）

[兼容桥接](claudecode/README.md#生命周期与限额)续接时，若只有此前的历史与原会话不同（归属、未投递的工具 ID 集合及 beta 以外的配置均匹配），不再返回 400 `continuation_history_mismatch`，改为终止旧 CLI、按调用方记录恢复（`restored`，附带用户文本时为 `rebuilt`），结果不投递给旧 CLI。生产中曾有小型客户端每次续接被拒后整段重来。恢复回合记录 `bridge_restore_reason`，历史原因附带只含固定分类的 `bridge_history_diff`；其他原因的拒绝若历史也不同，同样附带差异分类。Agent 全包测试通过；生产未验收。

## Claude 兼容桥接优化（2026-12-17）

[兼容桥接](claudecode/README.md#生命周期与限额)恢复 CLI 默认提示缓存（不再设置 `DISABLE_PROMPT_CACHING=1`）；MCP 回调的 10 秒等待只计 stdout 读取已追上 CLI 输出的时间，客户端较慢时不再误拒（同日修正：最初按「公开消息结束」判定的版本会让 `TestClaudeLongToolContinuation` 约 10% 失败）；存活会话的工具结果附件改在续接准入时转换，失败带「未应用」回执拒绝且保留会话；桥接 MCP 按规范协商协议版本；事件解析拆到 `messages_events.go`。Gateway 对任何带明确 `NOT_APPLIED` 回执的错误释放续接租约，需同时更新 Gateway。Agent、Gateway 与 common 全包回归通过，本机 Claude Code 2.1.351 回环契约测试确认请求带缓存标记、并行同参调用与隐藏工具续接正常。真实订阅的缓存命中率与额度变化未验收。

## Claude 原生 Messages（2026-12-16）

原生路径按结构化错误区分限流、过载、认证和请求拒绝。同一已知窗口的重复通知保留重置时间。记录媒体字节数和最终设置文件大小。Agent 全包回归通过，[原版 CLI 回环测试](../../docs/cli-reference.md#agent-订阅模式执行参数)覆盖四图并行工具、压缩后复用 ID 和失败时推理请求次数。真实订阅未验收。

## Claude 桥接与限流（2026-12-16）

[桥接](claudecode/README.md#生命周期与限额) 增加工具投递回执、带新文字的续接预检与重建、CLI 容量心跳和分阶段计时。Agent 全包测试通过。本机原版 CLI 对接模拟上游，验证同名同参调用的结果归属与缓存开关。未对真实订阅测量缓存命中率、吞吐或限流恢复。

## 隧道连接隔离（2026-12-15）

[控制、推理和大文件](README.md#隧道连接) 各自建连。回环测试暂停约 1.2 MB 模拟推理请求六个心跳周期，心跳继续更新，恢复后响应完整，后端只执行一次。未部署，跨网传输待验收。

## 隧道控制流无应答（2026-12-15）

已启用[网络直连兜底](README.md#网络直连兜底)时，HelloAck 超时或心跳应答连续缺失达到阈值，下一次重连会尝试另一条网络路径。模拟无应答与正常 EOF 的回归测试、隧道包竞态测试通过。未部署，实际跨网图片传输仍待验收。

## Claude 客户端工具与隐私（2026-12-15）

[工具名称规则](claudecode/README.md#cli-版本与工具隔离) 增加 `subagent` 与 `Agent` 的双向映射。Claude Code 2.1.346、2.1.347 的本机回环测试覆盖 28 组工具名称、上下文排除名单、工具参数和客户端信息过滤。未使用真实订阅。解除 Harness 选路限制需更新 Gateway。

## Claude 5.5 API 适配（2026-12-15）

[Anthropic API 适配器](../../common/runtime/anthropic/README.md) 将 Opus、Sonnet、Haiku 5.5 无显式预算的思考请求转换为 adaptive。已通过本机 JSON、流式和 Gateway 隧道模拟测试。生产尚未验收。需要更新承载 API 的 Agent，订阅 CLI 的身份、计费及隐私处理没有变动。

## macOS Claude 订阅登录（2026-12-15）

在同一 LaunchAgent 会话中复现 Claude Code 2.1.347 缺少 `USER` 时无法识别已有订阅。改为根据运行 Agent 的系统账户设置 `USER`，仍过滤调用方身份。登录检查失败日志增加原因与缓存到期时间。已在一个 macOS 节点验证修复，Claude 从未就绪恢复为健康，发现 4 个模型，额度查询返回 `ready`，Codex 保持健康。此验证覆盖登录、目录与额度，不涵盖原始用户回合。

## Claude Code 客户端信息隔离（2026-12-15）

Agent 在 CLI 会话入口过滤 IP、时区、定位、语言、地区、客户端元数据和扩展头。回环测试复现并修复了嵌套代理地址进入 CLI 设置的问题。安全策略含这些字段时，Agent 会拒绝启动推理。后台进程及 `-pty claude` 使用宿主机系统时区。离线测试覆盖子进程环境、PTY 时间偏移、CLI 设置和容器参数。Claude Code 2.1.346 经本机模拟 API 验证了搜索定位过滤、8 轮安全检查及大历史边界。Docker 守护进程未运行，未做容器实测。生产账户与部署尚未验收。见[客户端信息隔离](claudecode/README.md#客户端信息隔离)。

## Claude Code 订阅直连（2026-12-15）

修复原生 Messages 工具清理排除名单 `exclude_tools` 未随工具定义改名的问题。Claude Code 2.1.347 与本机模拟 API 验证了 19 组工具名和排除名单，覆盖全部 8 个固定别名，原版客户端的 12 次连续 MCP 读取也通过。未连接真实订阅，未部署。此项修复只需升级并重启 Agent。

原生回复中的工具名称和搜索引用可按本次请求唯一对应的官方拼写忽略大小写还原。重名、策略文档及 MCP 权限匹配规则不变。原生工具参数分片只累计长度，兼容桥接按需拼接。Claude Code 运行时包和针对性竞态测试通过，尚未用真实订阅验证本次变更。详见[工具名称规则](claudecode/README.md#cli-版本与工具隔离)。

推理结束后的 [Token 用量](claudecode/README.md#推理-token-用量) 直接取自 CLI 标准输出。单回合成功时可用 `result.usage` 和匹配的 `modelUsage` 补缺，跨回合工具续接跳过进程汇总。此次补计使用模拟 CLI 输出验证，未调用真实订阅。

本机 Claude Code 2.1.346 配合临时配置和模拟 API 验证了 10 种工具名，覆盖官方拼写、自定义名称和 MCP 工具，返回时均还原客户端名称且未在 Agent 执行。原版客户端经 Agent 的 12 次 MCP 读取和最终结果校验通过。模拟 API 读完请求后断开，收到的推理 POST 只有一次。登录缓存过期和登录失效、工具隔离、用量补计以及网关断线派发通过针对性竞态测试。

`kind: claude` 的登录检查和模型发现改为启动时一次、随后默认每 60 分钟一轮。自动注册失败后也按小时重试。同一登录目录的多个运行时和额度查询共享 60 分钟登录缓存。已移除 Agent 的 HTTPS 代理、临时 CA、请求重放、共用连接池和启动请求缓存。旧 YAML 开关可保留。订阅节点不再提供精确 token 计数、原始上游响应头和错误文档。原生请求的最终设置文件超过 2 MiB 时返回 413。见 [直连限制](claudecode/README.md#原生大请求与-cli-设置文件上限)。

共享运行时、Agent 全包及 Gateway 端到端离线测试通过。Claude Code 2.1.346 与本机模拟 API 通过 8 轮安全检查和 10 次断线回归，每次断线模拟均只收到一个完整推理请求。定时调度、登录复用与账号保护通过针对性竞态测试。未连接真实订阅或部署生产节点。已安装的 Agent 需升级并重启。登录共享、工具名保留与无工具回合的隔离已通过离线回归。隧道断开后停止改投还需要升级 Gateway。

## DeepSeek 与 Claude Code Agent（2026-12-14）

Agent 默认内置 PDFium WebAssembly、Excelize 与 Office 内容提取，无需安装外部文档转换软件。已在 macOS 上用两个 PDF（含三页扫描件）和 DOC、DOCX、XLS、XLSX、PPT、PPTX 文件经本机 Gateway、mTLS 与真实 Claude Code 容器验证模拟上游收到的文字和图片。未用真实 DeepSeek 复验这些文档，未部署到生产节点。

API 版默认并发 8，支持主会话文本增量、内联图片和文档、无状态原生 Messages 及调用方自定义工具。本机通过真实 Docker、Gateway、mTLS 与模拟 HTTPS 上游验证了提前收到首段文本、PNG 和文本文件输入、工具参数分片与结果续接。

本机经 Gateway、mTLS 和真实 DeepSeek Flash 验收，公开模型 ID 为 `7x-ops-Flash`。容器识别了 PNG 左右两侧的颜色和文本附件中的校验码，长答复收到 409 个文本增量，首段早于上游结束。Chat 和原生 Messages 完成了自定义工具调用与结果续接，Responses 收到了函数参数增量及完成事件。该次付费验收未包含内置 PDF 和 Office 解析。

并发验收使用原生 Messages。无排队的测试隧道初始只有 2 个空闲槽，首次同时发起 8 个请求时 6 个收到 Gateway 429。将测试隧道调整到 Gateway 的 2–8 槽配置后，间隔 25 ms 发起的 8 个请求全部成功。启用临时 Redis 对话队列后，8 个同时发起的请求也全部成功。两次复测都观察到 8 个上游请求同时在途。

本地 YAML 支持 [model_aliases](cliagent/CLAUDE_AGENT.md#模型别名)。本机 Gateway 和真实容器通过 mTLS 验证了模型目录与聊天响应中的自定义 ID，模拟上游收到真实模型名。别名功能未在生产环境验收。

新增 [claude_code_agent](cliagent/CLAUDE_AGENT.md)。本地设置页支持上游、Key 和模型，YAML 可指定镜像及回合数。默认关闭。本地工具请求使用独立容器，读取预置技能、钩子及记忆，不持久化用户修改。

本机真实 DeepSeek Flash 经 Gateway、mTLS 和 Claude Code 2.1.346 完成两次上游调用，回复匹配容器 Bash 生成的随机 UUID。此后将用量汇总移至 Agent 的 HTTPS 响应读取处，用模拟上游和真实容器复验。Agent 全包、Gateway HTTP 与端到端测试通过。未部署到生产节点。

## Claude Code 启动请求缓存（2026-12-14）

[启动请求缓存](README.md#启动请求缓存)命中后不再重发上游请求。超过 10 分钟后，由下一次匹配的 CLI 请求更新缓存。Agent 全包测试和启动缓存五轮竞态测试通过，模拟上游覆盖 `policy_limits`、`eval`、`eval-authed` 以及关闭后拒绝迟到写入。尚未在真实上游验收。

## Claude Code 额度查询日志（2026-12-14）

新增 [INFO 查询日志](claudecode/README.md#额度查询诊断)，记录触发原因、耗时、查询结果、是否使用缓存和预计下次后台查询时间。查询频率不变。Agent 全包测试及额度监视器五轮竞态测试通过，尚未更新运行中的 Agent。

## Claude Code 额度跨重启恢复（2026-12-14）

Agent 先查询实时额度。核实登录后若查询失败，可从[私有缓存](README.md#本地-cli-账户额度)恢复未重置的窗口，保留原查询时间并继续重试。[脱敏诊断](claudecode/README.md#额度查询诊断)可区分额度字段缺失、空值和解析失败。只需更新 Agent。

Agent 全包测试与额度相关竞态测试通过。模拟 CLI 覆盖重建监视器、换号和退出登录。本机 Claude CLI 实测取得一个窗口，使用临时文件模拟后续空响应，恢复读数的时间与原查询时间一致。未替换运行中的 Agent，未在生产控制台验收。

## Claude Code 额度查询重试（2026-12-14）

[额度查询](README.md#本地-cli-账户额度)按账户重试并保留上次成功的时间与额度。单个窗口解析失败不影响其他窗口。当 CLI 声明可用却没有有效窗口（[`no_valid_windows`](claudecode/README.md#额度查询诊断)）时，首次重试等待 1 分钟，后续间隔最长 10 分钟。

Agent 全包测试与额度相关竞态测试通过。本机独立监视器模拟首轮空窗口，1 分钟后自动从真实 Claude CLI 取得有效窗口。另用模拟数据验证了同一条隧道上的 Gateway 能收到恢复后的额度。未替换线上 Agent，未验证生产控制台。

## Claude Code 隐私设置（2026-12-13）

[隐私设置](README.md#claude-code-隐私设置)覆盖后台运行时、额度查询和本机 `-pty claude`。额度查询不再刷新功能开关缓存。`install.sh` 在新装与升级后提示账户隐私设置入口。

Agent 全包、共享运行时、24 项安装脚本测试和 Claude Code 2.1.346 回环契约测试通过。额度查询和交互终端用替身进程检查启动环境。尚未用生产账户验证额度查询、长期缓存和实际提示内容，也未对外网流量抓包。

## Codex 健康检查诊断（2026-12-12）

[健康检查失败排查](codexcli/README.md#健康检查失败排查)说明如何区分 CLI 提前退出、协议应答无效和账户读取错误。失败时保留适配器报告的耗时。macOS arm64 本机已用 Codex CLI 0.177.3 验证正常登录检查，并在 PATH 缺少 Node.js 时复现并识别 `node_missing`。模拟 CLI 覆盖错误分类与脱敏。相关包测试和针对性竞态测试通过，未在报障节点验收，未执行真实推理。

## 本机交互终端（2026-12-12）

新增 [`-pty` 独立命令](README.md#本机交互终端)和 [Go 会话接口](internal/cliterminal/README.md)。全仓 Go 测试和终端包竞态检查通过。macOS 使用真实 PTY 与临时 CLI 替身验证了三个入口、交互输入、重绘、尺寸同步、终端查询、退出恢复和会话隔离。Linux amd64 和 Windows amd64 交叉构建通过，尚未在这两个系统原生运行或用真实账号验收。

## CLI 协议核对与事件处理（2026-12-12）

[官方文档与代码入口](../../docs/cli-reference.md)覆盖三套 CLI。全仓默认测试通过，三个适配包和 Gateway 端到端测试均通过竞态检查。未使用真实账号验收。

- Claude Code 2.1.346 配合回环模拟上游验证了 MCP 工具续接、调用方工具隔离和 8 轮原生请求。模拟事件覆盖意外子代理与宽松权限模式。
- Codex CLI 0.177.3 导出的实验协议确认完成事件含完整正文。模拟 app-server 经本机 mTLS 隧道验证调用方工具结果续接后，JSON 与 SSE 均补齐未发送的后缀。
- Antigravity CLI 1.5.25 用临时空登录目录确认了未认证诊断。模拟事件覆盖严格权限、子代理中止、会话 ID 冲突和清理目标限制。

## Claude Code 程序化调用（2026-12-12）

支持协商无人值守权限、校验 MCP 初始化、区分纯文本管道与上下文超限、上报 CLI 重试。默认与竞态用例通过。Claude Code 2.1.346 配合模拟上游验证了工具续接、原生 31 MiB 历史、工具隔离与 8 轮带 safeguards 的请求。旧版参数回退仅由模拟 CLI 覆盖，未连接生产账号。见[程序化调用与重试](claudecode/README.md#程序化调用与重试)。

## Codex CLI 与 Antigravity CLI 单账号并发（2026-12-12）

两种 CLI 的运行时默认并发和上限均为 8。同一登录目录下的多个运行时、推理和后台检查共享名额。模拟 CLI 已验证第 9 个请求被拒、名额回收和满载时跳过健康检查。目录别名并发测试与竞态检查通过，未连接真实账号。详见[单账号并发](README.md#单账号并发)。

## 整机等待队列（2026-12-12）

本机准入等待默认 30 秒，CLI 仍共享 8 个执行名额，最多 32 个等待请求。配置项和显式覆盖规则见[整机准入与负载上报](README.md#整机准入与负载上报)。已验证默认值和覆盖行为，未使用生产流量验收。

## Claude Code 账号保护（2026-12-12）

单 Agent 内同一登录目录的推理、探测和额度查询共用 8 个 CLI 名额。Go 适配器可通过 `runtime.Config.MaxConcurrent` 调低会话并发。明确限制后取消该登录的并发任务并落盘停用，使用现有 `cli_usage` 上报 `restricted` 并在本地设置页提示申诉。整机 CLI 准入恢复文档规定的默认 8，显式 0 仍可关闭整机限制。模拟账号、重启与手动恢复、回环 HTTP/SSE、并发和竞态检查通过，真实受限账号未验收。详见[保护与恢复](README.md#claude-账号保护与恢复)。

## Gemini Nano Banana 3（2026-12-12，代码已交付，未连接真实付费上游）

APIMart 运行时固定官方地址与模型，支持基础图像调用和 Studio 高级编辑。节点配置沿用已有密钥下发机制。默认任务超时 10 分钟，健康检查不发起付费生成。 [配置与验收说明](../../docs/studio-nano-banana-3.md)。

节点侧 Agent 主动出站连接 Gateway，经 mTLS 隧道执行运行时语义请求，不监听公网推理入口。本文只记录**当前交付范围、调用边界、验收状态与未做事项**；配置与后端接入步骤见 [README](README.md)，隧道协议与状态机见 [隧道 README](tunnel/README.md)，部署见 [Agent 部署指南](../../deploy/agent/README.md)。

> **状态口径**
> - **已交付（默认）**：代码已合入且默认测试通过，但**未在真实环境**（真实 CLI 登录、真实 Key、真实硬件或目标系统）验收。下文未标注「已验收」或「部分验收」的能力均属此类。
> - **部分验收 / 已验收**：明确标出实际验证范围、版本与条件；模拟上游或回环验证不等同于真实环境验收。
> - **仅一次性测试**：开发期验证过、未合入默认测试套件。
> - **未实现**：仅占位或尚未提供入口，禁止假定可用。

---

## Agent 上下文速览：硬边界与防踩坑

修改或规划 `service/aiServeWeaveAgent` 前先核对以下约束：

1. **禁止重复建设**：`workflow/` 仍是占位包，受控模板与输入绑定在 Gateway `workflow/`，不得在 Agent 侧实现。
2. **禁止假定自升级可用**：`agentupgrade/` 的 `ROLLBACK` 返回 `ReasonNotImplemented`；Gateway 与控制面目前均无升级下发入口。
3. `-model-pull-allowlist` 为空时拒绝所有 HTTP 模型拉取。
4. **配置来源隔离**：
   - **本地 YAML / 设置页**：`-config`（默认工作目录 `config.yaml`）声明运行时的本地真相；`SIGHUP` 或设置页保存仅热重载 `-config` 声明的运行时，不触及 `-ollama-url`、自动发现与远程下发实例；设置页修改非 `runtimes:` 项需重启。
   - **Gateway 运行时配置下发**：仅能作用于本地推理服务（`ollama`/`vllm`/`sglang`/`trtllm`/`tokenspeed`/`comfyui`），不能新增本机 CLI 或托管供应商。
   - **Console 加密包下发（`remoteproviders/`）**：可下发托管 API、本机 CLI（`account_dir` 在 Agent 侧展开 `~/`）与本地推理服务；解封后存为 `remote-providers.json`（0600），与本地同 ID 时本地优先并回报 `conflict`。**旧版 Agent 会把含本机 CLI 或本地推理服务的整份打包判为 `invalid`。**
   - **托管供应商本地优先**：即使同 ID 配置经隧道交互，端点、Key、Headers、TLS 始终取本地值，且 `base_url` 须与本地一致。
5. **安全与脱敏红线**：提示词、对话历史、工具参数/结果、凭据与预签名 URL 均不得进入日志或错误文本；`modelpull` 失败原因走封闭枚举 `common/modelpullstatus.FailureReason`；`claudecode` 入口仅记录 `message_path`、`safeguard_status`、`request_bytes` 等元数据；`cliusage` 不导出 token/钥匙串秘密。
6. **跨组件升级顺序**：
   - Claude 原生直通、上游响应头/错误透传、客户端升级到 `2.1.319+`：**先 Agent → 再 Gateway（→ 再客户端）**。
   - Claude 原生缓存断点保真（2026-12-04）：**只需升级 Agent**。
   - Antigravity 额度上报：**先 Gateway → 再 Agent**。
   - 按 token 计价用量明细：**控制面 → Gateway → Agent**。
   - Console 下发本机 CLI / 本地推理服务：**先升级 Agent**，再使用下发能力。

---

## 当前实现

### 核心包与交付边界

| 包 / 文件 | 当前实现与调用边界 | 验收状态 |
| --- | --- | --- |
| `main.go` | 装配运行时管理器、后端工厂、自动发现、隧道与可选指标监听；`-version` 输出构建版本；后端未就绪不阻止启动，上报 `unhealthy` 并每 10–11s 重试 | 已交付 |
| `agentconfig/` | `-config` YAML 覆盖 Gateway 与本地运行时（默认工作目录 `config.yaml`），显式 flag 优先；viper 为记录在案的依赖例外（[依赖边界](../../docs/agents/dependencies.md#agent-本地-yaml-配置例外)） | 已交付 |
| `configui/` | 随 Agent 启动（仅监听 `127.0.0.1:8899`），编辑 YAML（仅 `runtimes:` 保存后热重载）、展示连接状态/本地模型/CLI 额度；`-config-ui` 仅运行页面，首次无配置自动进入（[README](README.md#本地设置页面)） | 已交付 |
| `localdiscovery/` | 探测本机 Ollama（11434）、vLLM/TensorRT-LLM/TokenSpeed（8000，按序互斥）、SGLang（30000）；`-auto-discover=false` 关闭；`-ollama-url` 显式注册 Ollama | 已交付 |
| `clidiscovery/` | 每 2m 检查 PATH 中已登录的 `codex`（ChatGPT）、`claude`（`claude.ai` 订阅）、`agy`（另查 `~/.local/bin`），分别注册 `codex-local`、`claude-local`、`antigravity-local`（已有同 kind 运行时时跳过该 CLI）；注册后进入额度监视，热重载不移除 | 单元测试通过；未在真实 Codex、Claude Code、Antigravity 上验收 |
| `cliusage/` | 读取本地 Codex / Claude Code 订阅窗口，展示并上报；提供 `cliusage/guard.go` 本地限流防重放（[README](README.md#本地-cli-账户额度)） | 仅一次性测试；真实耗尽未验收 |
| `tunnel/` | 节点身份注册/续期、多副本连接、槽池、心跳、运行时配置应用、流式请求/产物转发；执行前查找当前注册的运行时；支持停止排空与网络直连兜底 | 槽轮换等经实机联调；细节见下 |
| `hostresources/` + `admission/` | Hello 前用 `os/exec` 探测 CPU/内存/GPU 数量与显存（不引 `gopsutil`/NVML，失败留零不阻塞，macOS 显存留空）；Gateway 仅用 `min_gpu_memory_bytes` 过滤且不排除零显存节点；`usage_*.go` 采实时 CPU/内存/负载供 `admission/` 闸门与分类信号量（[README](README.md#整机准入与负载上报)） | Linux 容器与 macOS 采样实测通过；真实负载与 Windows 未验收 |
| `comfyuimanaged/` | Shell out 到 `docker` 管理本地单容器 ComfyUI 生命周期及控制面启停/自定义节点安装（仅测试用假 `docker`） | 仅 `AISW_DOCKER_LIVE_TEST=1` 验证容器生命周期；协议与 GPU 直通未验收 |
| `modelpull/` | 本地 JSON 清单驱动下载器（HTTP + Ollama），`-model-pull-manifest` 为空时关闭；零新增依赖 | 已交付 |
| `agentupgrade/` | 本地 Ed25519 签名清单检查与自替换；Gateway/控制面无下发入口 | 仅默认测试覆盖；ROLLBACK 未实现 |
| `remoteproviders/` | 解封 `GatewayControl.remote_providers` 密文存 `remote-providers.json`（0600），在最近本地声明上调和并回报 `AgentControl.remote_providers` | 未验收 |
| `attachments/` | 兼容桥接使用的本地文件/视频转换（LibreOffice/FFmpeg/whisper.cpp/Poppler，顶层 `attachments` YAML 配置） | 真实转换器与线上未验收 |
| `workflow/` | 占位包（空实现边界） | 未实现 |

### 后端种类（[registry.go](registry.go) / `common/runtime/types.go`）

- **本地推理服务**（支持 Gateway 下发同 ID 配置）：`ollama`、`vllm`、`sglang`、`trtllm`、`tokenspeed`、`comfyui`。其中 TensorRT-LLM、TokenSpeed、ComfyUI 未接真实后端验收；ComfyUI 适配器额外复用 `GET /queue` 导出 `comfyui_queue_running`/`comfyui_queue_pending`（`runtime_id` 标签，无 `-metrics-addr` 时丢弃）并标记 `runtime.WorkflowStatus.OutOfMemory`。
- **本机 CLI**（本地声明或经 Console 加密包下发；支持 `account_dir` 多账户见 [README](README.md#同一-cli-的多个账户)）：`claude`（`claudecode/`）、`codex`（`codexcli/`）、`gemini-cli`（`geminicli/`，仅生图）、`grok`/`opencode`/`cursor`/`codebuddy`/`qoder`/`pi`/`antigravity`（`cliagent/`）。
- **托管供应商**（端点/Key/Headers/TLS 取本地值，支持 Console 加密下发）：`openai`、`gemini`、`deepseek`、`kimi`、`qwen`、`zhipu`、`minimax`、`openai_compatible`、`anthropic`、`anthropic_compatible`。

### 关键模块状态机与约束

- **`cliusage/` 限流守卫（2026-11-26）**：暂时性查询失败保留上次读数；[常规后台每 60 分钟刷新，窗口已用 80% 至不足 100% 或设置页可见时每 10 分钟刷新](README.md#本地-cli-账户额度)；CLI 额度事件经 `runtime.QuotaGuard` 触发立即刷新；窗口已满或上游指定重置时间时由 Agent 暂停派发。Claude 无有效重置时间的限流按 [5 至 30 秒退避](README.md#额度耗尽与限流)，其他 CLI 仍为 1 分钟至 1 小时。
- **`comfyuimanaged/` 约束**：一机一实例；镜像/GPU/挂载/自定义节点来源只读本地 `-comfyui-managed-*` flag，配置了 flag 但启动或校验失败会阻塞 Agent 启动；镜像须带非 `latest` 显式 tag，端口只绑 `127.0.0.1`；`WaitReady` 只检查 TCP 后接入 `manager.Add`；Control 流 `START`/`STOP`/`RESTART` 仅作用于本地实例，**RESTART 即 STOP+START，不检查在途 Job、不换镜像**（在途 Job 检查在 Gateway 按本副本 409、聚合在控制面 `/operator/comfyui-managed`）；自定义节点仅可按名字安装 `-comfyui-managed-custom-nodes`（`name=repourl@ref,...`）已声明项，经 `docker exec` git 克隆至 `-comfyui-managed-custom-nodes-dir`（默认 `/comfyui/custom_nodes`，需镜像自带 `git`、不装 pip 依赖、装完须另行 RESTART）。
- **`modelpull/` 约束**：
  - **HTTP 条目**：SHA-256 校验、Range 续传到 `<TargetPath>.part`、边下边算哈希、`fsync` 后原子改名；旁写 `<TargetPath>.sha256cache` 缓存大小与 mtime（不改大小与 mtime 的文件篡改不会被启动检查发现，删 sidecar 可强制重算）；来源受 `-model-pull-allowlist` 约束（空即全拒）。
  - **Ollama 条目**（`Kind: "ollama"`）：调用 `-ollama-url` 的 `POST /api/pull`（未配报 `ReasonOllamaUnconfigured`），**不受**白名单、配额与磁盘余量约束。
  - **触发与限额**：启动执行一次清单，运行期由 Gateway 经 Control 流按名字（非 URL）排队；进度经 `ModelPullReport` 上报，关闭时取消在途下载保留 `.part`；Console 页 `/operator/model-pulls`；`-model-pull-max-concurrency`（默认 1）、`-model-pull-quota-bytes`（会话共享预算）、`-model-pull-ledger-*`（跨重启账本按大块租约记账、崩溃按 `.part` 实际增长宁多勿少修剪，接近上限时未用租约可能让后来者提前报配额不足）、`-model-pull-disk-free-margin-bytes`（尽力而为）。
- **`agentupgrade/` 约束**：`-agent-upgrade-manifest` 指向 `{entries, signature}`（Ed25519 对整组 `(Version, SHA256)` 签名，验签失败拒整份清单；清单空或构建未注入 `-ldflags="-X main.agentUpgradePublicKeyHex=..."` 时关闭）。Control 动作：`CHECK` 比对 `main.version` 报 `HasUpdate`；`UPGRADE` 未知版本报 `ReasonUnknownVersion`，否则下载至 `-agent-upgrade-work-dir` 校验 SHA-256、`tunnel.Manager.DrainAll` 排空（`-agent-upgrade-drain-timeout` 默认 30s）、`syscall.Exec` 自替换（进行中二次触发忽略）；`ROLLBACK` 报 `ReasonNotImplemented`。

---

## Claude Code CLI 接入

`claudecode/` 注册本地 `kind: claude`，优先经原生 Messages 隧道服务 Gateway `/v1/messages`，并在必要时经隔离 MCP 兼容桥接服务 `/v1/chat/completions`、`/v1/responses` 与桥接续接。**工具在调用方电脑执行，Agent CLI 不注册本地执行工具；不代表完整 Anthropic API 兼容。**

- **前提与边界**：Gateway **必须**配置控制面 API Key 校验（静态 key 无原生路径所需身份归属）；MCP 兼容桥接续接还需共享 `-redis-addr`。兼容桥接原版工具流程仅验证过 `claude-sonnet-4-6`，Chat 兼容层仅验证过 `claude-sonnet-5-5`；目录可发现其他模型不代表客户端兼容性已验证。详情见 [README「Claude Code」](README.md#claude-code) 与 [Claude 包说明](claudecode/README.md)。

### 请求路径对比

| 路径 | 触发与适用场景 | 核心能力与限制 | 验收状态 |
| --- | --- | --- | --- |
| **原生直通** | 运行时声明 `anthropic_messages_native`，未带 `safeguards` 的 `/v1/messages` | 无状态、每轮独立调用真实上游；保留思考、缓存标记、`context_management`、延迟工具与工具 ID；Office/视频/文本附件转原生内容块（[原生直通说明](claudecode/README.md#未带-safeguards-的原生直通)） | 生产 Gateway 经真实链路完成 12 次工具读取（2026-11-05）；旧路径历史验证，直连尚未生产验收 |
| **原生 + auto 服务端安全检查** | 带 `safeguards`（`dangerous_tool_use`/`classifier_context`）的 `/v1/messages` | 传递 API 版本与 beta，原样返回 `safeguard_results`，不重写历史、不伪造判定；依赖调用方完整历史，可无状态跨副本重试；客户端须允许配套 beta 并新建会话（[兼容说明](claudecode/README.md#claude-code-auto-服务端安全检查)） | 原版客户端 + 真实 `claude-opus-5-5` 往返及生产受控长工具链通过（[2026-11-04 记录](../../docs/acceptance/claude-auto-safeguards-2026-11-04/README.md)）；实际编程效果待验收 |
| **上游 token 计数** | 需支持计数的其他上游 | 订阅 CLI 不再提供此能力 | 本地能力测试通过 |
| **MCP 兼容桥接** | Chat / Responses、旧节点、桥接工具调用续接 | 固定原节点、不自动重试；beta 按集合比较，变更时重建 CLI 并从已执行结果恢复；存活 CLI 投递结果 24h 内防重放；图片仅支持 base64 JPEG/PNG/GIF/WebP，文件/视频走 `attachments/`；Chat/Responses 不支持图片与附件（[生命周期](claudecode/README.md#生命周期与限额)、[附件](attachments/README.md)） | 真实转换器、看图、Opus 长任务与线上未验收 |

### 协议保真、工具隔离与诊断（当前生效规则）

- **请求与响应**：CLI 直接提交结构化请求。原生请求省略 `context_management` 时，Agent 不补空编辑列表，阻止 CLI 自动生成思考设置和清理策略，保留调用方指定的 `thinking`。指定上下文编辑时，Agent 在覆盖 CLI 默认 beta 列表的路径补齐缺失的上下文编辑 beta。2.1.346 和 2.1.347 默认客户端均通过了回环测试，覆盖上游拒绝上下文编辑后客户端降级重试。[生产订阅验收](../../docs/acceptance/claude-subscription-2026-12-15/README.md)通过默认请求及工具链测试，显式关闭 Opus 5.5 思考的错误分类修复待上线。见[订阅模式执行参数](../../docs/cli-reference.md#agent-订阅模式执行参数)。Agent 不再补齐身份或计费块。[工具名映射](claudecode/README.md#cli-版本与工具隔离)对明确对应的工具使用官方拼写，其余保留原名，响应还原客户端名称。只有带工具的兼容请求才监听回环 MCP 端口。错误与额度限制从 CLI 事件识别。见 [CLI 运行时](claudecode/README.md#未带-safeguards-的原生直通)。
- **工具隔离与未声明工具放行（2026-11-11）**：原生进程带 `--disallowedTools "*"` 与空内建工具/严格空 MCP/受限模式共同隔离（[契约记录](../../docs/acceptance/claude-cli-contract-2026-11-11/README.md)）。原生回合**原样转发**模型调用的未声明工具（如延迟工具 `Monitor`）交调用方答复「没有这个工具」，仍拒绝 `EndConversation`、`mcp__` 前缀等本机 CLI 自有工具；兼容桥接保持严格（已部署并经生产 Gateway 实机验证，见 [验证记录](../../docs/acceptance/claude-unsafe-tools-2026-11-11/README.md)）。
- **终止、事件与并发登录刷新（2026-11-04 / 09 / 18）**：
  - `max_tokens`、`stop_sequence`、`refusal`、`model_context_window_exceeded` 保留为终止响应并回收 CLI；成功结果后的通知不入回复。
  - 原生回合跳过未知顶层事件（计 `ignored_cli_events`），未知流事件与停止原因原样转发；`conversation_reset`、`control_request`、流内 `error` 仍失败（桥接保持严格）。取消走 `cliprocess.ConfigureGraceful`（SIGTERM → 2s → SIGKILL）；失败日志含 `cli_stderr` 与 `cli_startup_failure`（真实生产链路未验收，[故障排查](claudecode/README.md#终止原因与故障排查)）。
  - 进程固定设置 `DISABLE_AUTOUPDATER=1`、`CLAUDE_CODE_DISABLE_NONSTREAMING_FALLBACK=1`、`CLAUDE_CODE_STARTUP_FAILURE_RESULTS=1`、`CLAUDE_CODE_OAUTH_401_WAIT_MS=30000`（后者从 2.1.326 确认）。「另一个进程正在刷新登录」报可重试 `backpressure`（`reason=login_refresh_busy`），不计 502 与熔断（真实并发刷新未验收）。

### 回合延迟优化与线上基线

- **已合入能力**：`internal/cliphase` 分段计时与 `/metrics` 4 个直方图（含 `agent_cli_phase_seconds`；离线基准 `TestCLIStartupBenchmark` 设 `AISW_CLI_BENCH=1`，[字段说明](README.md#本机-cli-回合分段计时)、[P2 规格](../../.scratch/agent-cli-performance/spec.md#comments)）。直连模式不采集 HTTP 请求与连接计时。回合默认关闭遥测，额度查询始终关闭遥测且不刷新功能开关缓存（[本地开关](claudecode/README.md#cli-遥测默认关闭)）；LaunchAgent 模板 `ProcessType=Background` 已改为 `Standard`（已有节点须重建服务定义并重载）。
- **Mac mini 实测基线（2026-12-01 重启生效，约 1970 回合统计）**：`cli_ready` p50 ~860→230 ms、`request_sent` p50 ~1000→260 ms、CLI CPU p50 ~1700→750 ms（主降幅来自取消后台 CPU 节流），基本达标（p50 ~200 ms）；**长尾未查**（`cli_ready` p99 带安全检查 1055 ms、原生直通 734 ms）。

### CLI 版本实测摘要

- **2.1.319（2026-11-09）**：离线契约通过。客户端须移除 `AUTO_MODE_SERVER=0`，保留 `DISABLE_EXPERIMENTAL_BETAS=1` 时须设 `AUTO_MODE_SERVER=1`（升级顺序：Agent → Gateway → 客户端）。已知经 Agent 长工具链曾因上游 cyber refusal 与回退模型 `claude-opus-4-8` 失败（非回归，待跟进）。见 [2.1.319 记录](../../docs/acceptance/claude-code-2.1.319-2026-11-09/README.md)。
- **2.1.323（2026-11-13）**：7 组 `TestNativeCLI*` 离线契约通过；真实订阅与生产链路未验收。见 [2.1.323 记录](../../docs/acceptance/claude-code-2.1.323-2026-11-13/README.md)。
- **2.1.326 / 2.1.331 / 2.1.336**：已分别覆盖 `CLAUDE_CODE_OAUTH_401_WAIT_MS` 行为确认、`context_management` 冲突复现修复、8 轮模拟上游缓存断点保真修复（真实生产上游均待验收）。

---

## Codex CLI 接入

`codexcli/` 注册本地 `kind: codex`，经 Chat/ChatStream 隧道服务 Gateway `/v1/responses` 与 `/v1/chat/completions`。每次请求独立临时目录 + ephemeral thread，经 `thread/inject_items` 注入完整历史，首次动态工具回调处结束响应并回收进程（工具由调用方执行）。接入见 [README「Codex」](README.md#codex)、[Codex 包说明](codexcli/README.md)、[Gateway 工具循环](../aiServeWeaveGateway/STATUS.md#工具循环与-codex-cli-接入)；独立合成验证器见 [实验命令](../../experiments/codex-cli-bridge/README.md)。

- **支持**：文本、SSE、function/custom/namespace 工具循环、JSON Schema 输出（单次响应最多 1 个工具调用）；思考摘要透出为 `ReasoningContent`（思考提示映射 `effort`/`summary`）；账户可生图时发布 `codex-image`（每次 1 张）及 `image_edit`（`localImage` 参考图至多 16 张、合计 ≤ 24 MiB，尺寸只作提示词提示，2026-12-05）。
- **不支持**：对话内图片/音频/文件输入、嵌入、重排、采样参数、强制工具选择、远程压缩；生图仅返回 `fileId` 时不读取。
- **自动发现与健康检查**：自动发现见 `clidiscovery/`；Health 仅做 `initialize` + `account/read`；默认关闭 `browser_use`/`computer_use` 等宿主工具。
- **上限与失败分类（2026-11-18）**：取消每请求 10000 帧上限及消息/工具数上限，注入历史上限 32 MiB；功能开关改 `-c features.*`；关闭 `unbounded_connection_retries`（断网不再挂满总期限）；取消先 SIGTERM 后 2s SIGKILL。协议流损坏/未获准条目报 502 `upstream_error`（附 `cli_stderr` 分类）；上下文溢出/`badRequest`/内容政策报 400 `invalid_config`（不计熔断）；`serverOverloaded` 报 `backpressure`（[失败分类](codexcli/README.md#失败分类)）。
- **未验收**：真实 Codex 账户、生图与参考图、`TestLiveCallerToolRoundTrip`（确认关闭宿主工具不影响动态工具）、真实长回答/断网/上下文溢出均未验收。

---

## 编程智能体 CLI 接入（Grok / OpenCode / Cursor / CodeBuddy / Qoder / Pi / Antigravity）

`cliagent/` 注册 `grok`、`opencode`、`cursor`、`codebuddy`、`qoder`、`pi`、`antigravity`，为纯文本 `/v1/chat/completions` 推理后端（**均未用真实 CLI 实机验收**，见 [CLI 包说明](cliagent/README.md)）。

- **共性契约**：共享生命周期、期限、背压、提示词渲染与错误分类；每请求在新临时目录启动 headless 进程，按能力关闭内建工具与 MCP，出现工具事件即终止；多轮历史以带角色 JSON 文本传入；仅发布 CLI 列出的真实模型 ID；仅 Pi 映射思考提示（`--thinking`）；**不支持**工具、图片、采样参数与结构化输出。
- **Antigravity 特例（2026-12-06）**：调用 `agy`（参数、stdin 格式、事件、用量与未登录提示已在 `agy 1.5.25` 实测确认）。提示词作 stream-json user 消息经 stdin 传入；本次运行的 `--settings` 设 strict 并拒全动作命名空间（因 `agy` 仍向模型提供工具，出现工具步骤即中止）；回合结束后按 ID 清理运维账户 `HOME` 下的记录（`agy conversations clean` + `brain/<id>/`）。端到端经 Agent+Gateway 未验收。
- **Antigravity 基础模型名（2026-12-06）**：Antigravity 应用经 Gateway 的 Gemini 前门请求时会去掉档位后缀（只请求 `gemini-4-hydrogen`，档位放在 `thinkingConfig`），而 `agy models` 只给出带后缀的 ID，因此 Gateway 回 404 `model_not_found`。Agent 现为每组 `<基础名>-<档位>` 额外发布基础名，按请求的思考档位选择变体（规则见 [CLI 包说明](cliagent/README.md)）。默认测试通过；**Antigravity 应用 → Gateway → Agent 的真实链路未验收**，应用在请求体里如何表达 `xhigh` 尚未抓包确认（Gateway 的 Gemini 前门 `thinkingLevel` 只接受 MINIMAL–HIGH）。只需升级 Agent。
- **Antigravity 账户额度（2026-12-06、2026-12-07）**：`agy usage --json` 将 `5h`/`weekly` 桶映射为 `five_hour`/`seven_day` 窗口，随 `cli_usage` 上报 Gateway。额度按分组名首词匹配模型 ID（如 `Gemini Models` 仅作用于含 `gemini` 的模型）。Agent 对适用窗口已用完的模型本地答复 `rate_limited`，并识别上游结构化的 `AGY_ERROR` 限流，触发刷新和短时退避。真实 Opus 耗尽及 Agent → Gateway → Console 的完整链路待验收。
- **Antigravity 结构化输出与工具调用（2026-12-07）**：使用 `--json-schema` 处理 JSON 对象、调用方 Schema，以及每回合一个由调用方执行的函数。完整工具历史随下一回合提交，CLI 内建与 MCP 工具仍被拦截。模拟 CLI 测试覆盖结果解析与权限保护，两副本 mTLS 测试通过 JSON 和 SSE 的工具往返，真实上游待验收。兼容文本与调用方工具可参与 [Gateway 额度回退](../aiServeWeaveGateway/STATUS.md#claude-code-与-antigravity-额度回退)。见 [CLI 包说明](cliagent/README.md#antigravity-结构化输出与工具调用)。

---

## Gemini CLI 图片生成

`geminicli/` 注册本地 `kind: gemini-cli`，经 Nano Banana 扩展发布 `gemini-image`，复用 `/v1/images/generations`：**仅单张文生图**，尺寸作提示词提示，不发布 `image_edit`、拒绝参考图；凭据只读本机环境，与 `kind: gemini` 隔离。未用有效 Key 执行付费生图，见 [Gemini CLI 包说明](geminicli/README.md)。

---

## 托管模型供应商接入

- **本地声明**：支持 `openai`、`gemini`、`deepseek`、`kimi`、`qwen`、`zhipu`、`minimax`、`openai_compatible`、`anthropic`、`anthropic_compatible`，设置页可保存 0600 Key 文件（[README](README.md#托管供应商-key)）。端点、Key、Headers、TLS 始终取本地值；Gateway 下发同 ID 时 `base_url` 须与本地一致。实现见 [托管供应商说明](../../common/runtime/hosted/README.md) 与 [Anthropic 说明](../../common/runtime/anthropic/README.md)。未用真实 Key 验收。
- **控制面远程下发（`remoteproviders/`，2026-11-02，未验收）**：用节点私钥（`-key-file`）解封 `GatewayControl.remote_providers`，校验 `node_id` 与版本后写入 `remote-providers.json`（0600）并在最近一次本地声明上调和；与本地同 ID 时跳过并回报 `conflict`；结果经 `AgentControl.remote_providers` 回报（无错误原文），无本地开关（[控制面远程下发](../../common/runtime/hosted/README.md#控制面远程下发)）。
- **下发范围扩展（2026-12-06，未验收）**：远程打包已支持携带**本机 CLI**（可带 `account_dir`，`~/` 在 Agent 侧展开）与**本地推理服务**，收到即注册；旧版 Agent 会把含这两类的整包判为 `invalid`（[README](README.md#在-console-配置运行时)）。

---

## 独立主机部署（2026-10-30）

[部署入口](../../deploy/agent/README.md) 提供 Ubuntu systemd、macOS Apple Silicon LaunchAgent 与 Windows 11 用户计划任务；维护 flag 含 `-init-config`、`-check-config`、`-control`、`-log-file`（Windows 适配见 `internal/localstate`、`internal/localcontrol`、`internal/cliprocess`）；身份与 YAML 临时文件原子替换，证书组经受保护 pending 记录恢复。

- **目标矩阵**（真实系统均未验收，见 [验收矩阵](../../deploy/agent/acceptance.md)）：Ubuntu 22.04/24.04/26.04 × amd64/arm64、Windows 11 25H2/26H2 × amd64/arm64、macOS 15/26/27 arm64。
- **安装器与服务账户（2026-11-01 / 21）**：[install.sh](../../deploy/agent/install.sh) / [install.ps1](../../deploy/agent/install.ps1) 支持一行命令校验安装（[说明](../../deploy/agent/README.md#一行命令安装)）；Ubuntu 允许 `--user root`（带警告），默认以执行安装账户运行，`--upgrade` 沿用已保存账户。真实安装未验证。

---

## 停止时先排空隧道（2026-12-01）

收到停止信号或本地 `stop` 后，Agent 先通知各 Gateway 副本停止派发并等待在途请求完成，再关闭运行时退出：

| 时限（自停止起） | 动作 |
| --- | --- |
| 18 秒 | 切断未完成的在途请求 |
| 20 秒 | 停止等待隧道关闭，开始关闭运行时 |
| 23 / 24 秒 | 放弃等待运行时 / 强制退出 |
| 25 秒 | 服务管理器强杀（`TimeoutStopSec`、`ExitTimeOut`、Windows 停止脚本） |

- 无在途请求约多 2 个 RTT；Gateway 无应答最多多等 5 秒；放宽 18 秒须同步调大常量与三平台服务停止期限。
- 等待客户端回传工具结果的 Claude 会话不算在途，停止后照旧失效。
- systemd 单元改 `KillMode=mixed`（防 `control-group` 连带杀 CLI 子进程）；`agent.sh upgrade` 重写单元，写入前当次停止仍按旧方式。
- 真实 Linux/macOS 节点与真实 CLI 会话下停止未验收；Windows 仅验证编译。

---

## 网络直连兜底（2026-12-01）

新增默认关闭的 `gateway.direct_fallback`：默认路径（如经故障 TUN 代理）不通时绑定物理网卡并用该网卡解析域名直连，覆盖隧道与 Registry；`tunnel/fallback.go` 的新流同一时刻只走一条路径（返回默认路径时的交接见[隧道自动返回默认路径](#隧道自动返回默认路径2026-12-30)）。设置页不展示、保存时保留（[README](README.md#网络直连兜底)）。临时测试已在 macOS 与 Linux 容器绑定网卡完成真实 Gateway 握手；真实 TUN 代理切换未验收，Windows 仅验证编译。

---

## 隧道重连分段耗时（2026-12-10）

Agent 记录断线清理、实际退避、Control 流建立、TLS 握手和 HelloAck 等待。隧道单测与回环 mTLS、滚动替换测试通过，真实节点尚待验收。[日志字段说明](tunnel/README.md#重连分段耗时)

---

## 用量的计量项明细（2026-11-16）

配合[按 token 计价](../../docs/billing-token-pricing.md)，Agent 经 `Usage.details`/`attributes` 分报缓存与推理用量（`PromptTokens` 仍计全部输入）：`cliagent`（Claude 风格与 Cursor）报 `input.cache_read`、`input.cache_write`、`input.cache_write.1h`；`codexcli` 报 `input.cache_read`（来自 `cachedInputTokens`）；托管供应商由 `common/runtime` 的 Anthropic/OpenAI adapter 填写；Claude 原生 Messages 仅转发原始事件，由 Gateway 解析（[Gateway STATUS](../aiServeWeaveGateway/STATUS.md#按租户模型的持久化用量账本statusmd-的-p2)）。未用真实 CLI 验收（尤其 1h 缓存字段）。

---

## 尚未交付的范围

- **资源感知调度**：GPU 实时利用率、cgroup CPU 配额换算未做。
- **Agent 自动升级**：`ROLLBACK`、Gateway 下发入口、控制面聚合与 Console 灰度未做，平台侧尚无法触发升级。
- **ComfyUI Managed**：单机多实例未做；排空检查只看本副本 Job，且不等待排空即执行。
- **托管供应商与远程下发**：设置页只读展示远程运行时、本地「忽略某个远程 ID」未做（停用须在 Console 删除或本地同 ID 覆盖）。
- **其他**：`workflow/` 仍为占位包；本机自动发现 ≠ 进程生命周期管理；隧道文件转发 ≠ 对象存储或原节点离线后文件可用。

## 真实环境待验收汇总

- **后端与额度**：TensorRT-LLM / TokenSpeed / ComfyUI 真实后端；ComfyUI Managed 真实 Linux NVIDIA GPU 直通与协议；真实 Codex 账户（含 `clidiscovery`、生图/参考图、`TestLiveCallerToolRoundTrip`、长回答/断网/上下文溢出）；`cliusage` 真实额度耗尽；`cliagent`（含 `antigravity` 端到端与有额度真实账号展示/排序）；`geminicli` 有效 Key 付费生图；托管供应商真实 Key 与远程下发；CLI 用量 1 小时缓存明细。
- **Claude Code 遗留项**：原生编程效果/自动压缩；长任务/并发登录刷新；`context_management`、`non-Claude-Code` 客户端改写（仅单测）、`1h/5m` 缓存断点保真生产复验；兼容桥接转换器/看图/Opus 长任务；关闭遥测与长尾延迟。
- **运维与平台**：Ubuntu/Windows/macOS 真实安装与全矩阵系统；Windows 仅编译验证的能力（实时采样、排空停止、直连兜底）；真实 TUN 代理断路切换；Linux/macOS 真实 CLI 会话下排空停止。

跨服务任务与验收见 [根 STATUS](../../STATUS.md)。
