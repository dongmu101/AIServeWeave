# 项目状态

## 百炼的 HappyWan 与万相 3.0 视频模型（2027-01-01）

Studio 现在可以使用 `happywan`、`happywan-prime`、`wan3.0-video` 与 `wan3.0-video-prime`，支持文生视频、首尾帧、参考素材、自动时长与关闭声音。此前只支持万相 2.7：`wan3.0-video-prime` 不发布，`happywan` 被误当作聊天模型。

- **HappyWan 只能用业务空间专属域名**，默认的北京地址不提供它。此时节点不发布该模型，并在 Console 提示原因。
- 新增 480p 视频的单价 `video_second.480p`，运维须为新模型定价，未填时不收费。

升级顺序为 Console、Gateway、Agent、Studio，无数据库迁移。默认测试与相关包竞态检查通过，未部署，**未用真实 Key 验收**。参数依据阿里云文档，见[百炼说明](common/runtime/qwen/README.md#视频)。

## 阿里云百炼的图像、视频与重排（2027-01-01）

Agent 的 `qwen` 供应商现在支持百炼的对话、向量、重排、图像与视频，对话与向量改用 OpenAI 官方 Go SDK。

- **平台 Key**：放在平台节点，向租户收费。图像按张、视频按秒、重排按 token 计价，运维须自行填写图像与视频单价，未填时不收费。
- **租户 Key**：放在租户自有节点，只给该租户用，平台记录用量但不扣费。同一模型两边都有时只用自有节点，失败也不转到平台。

升级顺序为控制面与 Console、Gateway、Agent、Studio，无数据库迁移。升级 Agent 前先定价。图像与视频模型写进供应商的模型列表后才开放。

默认测试与相关包竞态检查通过。控制面、Gateway、平台与租户两个 Agent 连接模拟百炼的端到端测试通过，用量明细与余额一致，其中控制面使用内存存储。未部署，**未用真实 Key 验收**，模型名与参数上限依据阿里云文档。配置见[百炼说明](common/runtime/qwen/README.md)，计费见[计价说明](docs/billing-token-pricing.md#图像与视频)。

已知限制：

- 余额用完的预付费租户在 Gateway 入口收到 402，使用自己的 Key 也一样。
- 视频只通过 Studio 使用，没有公开 API。
- 百炼只能取消排队中的视频任务。已开始的任务继续运行，阿里云仍可能收费，平台不向租户记账。
- OpenAI、APIMart 与本机 CLI 的图像生成仍不计费。

## Claude Code Agent 的上下文窗口与压缩点（2026-12-30）

使用 DeepSeek 时，CLI 任务明确按 1M 上下文运行，并在约 75 万 token 时压缩，避免压缩请求超限后丢失任务。只需升级 Agent。默认测试与真实 CLI 配合模拟上游的测试通过，未部署，真实 DeepSeek 待验收。见 [Agent 状态](service/aiServeWeaveAgent/STATUS.md)。

## Claude Code Agent 长任务的时限与限流等待（2026-12-30）

Docker 模式的任务时限可用 `request_timeout` 配置，默认 5 分钟，最长 30 分钟。工具静默运行超过 1 分钟不再导致任务终止，任务中途遇到限流会等待后继续。只需升级 Agent，放宽时限需修改节点配置。默认测试与本机真实容器配合模拟上游的测试通过，未部署，真实上游待验收。见 [Agent 状态](service/aiServeWeaveAgent/STATUS.md)。

## Claude Code Agent 带工具请求的输出上限与思考强度（2026-12-30）

使用 DeepSeek 且带调用方工具的 Chat 与 Responses，默认输出上限由 4096 提高到 65536，所选思考强度开始生效。没设置上限的请求用量可能增加。只需升级 Agent。默认测试与模拟上游的隧道测试通过，未部署，真实 DeepSeek 待验收。见 [Agent 状态](service/aiServeWeaveAgent/STATUS.md)。

## Claude Code Agent 上游限流分类（2026-12-30）

上游限流不再被当成后端故障：调用方收到 429 和等待时间，Gateway 改用其他候选。只需升级 Agent。默认测试与模拟上游的隧道测试通过，未部署，真实上游待验收。行为变化见 [Agent 状态](service/aiServeWeaveAgent/STATUS.md)。

## Gateway 与 Agent 通信优化（2026-12-30）

- 对话请求只传与上一轮的差异。真实会话离线测量，169 轮的传输量由 133.67 MB 降到 1.20 MB。
- 控制连接断开不再切断运行中的请求。
- 重连后立即停用旧连接，未送达的请求自动重发。

依次升级 Agent、Gateway、Console，无数据库变更。Agent 会在内存中保留近期对话请求，最多 10 分钟，公开的「数据安全」页已改写，部署前请确认；不接受时设置 Gateway 的 `-tunnel-request-delta=false`。见 [Agent](service/aiServeWeaveAgent/STATUS.md) 与 [Gateway](service/aiServeWeaveGateway/STATUS.md) 状态。默认测试与本机 mTLS 联调通过，未部署，真实链路待验收。

## 隧道自动返回默认路径（2026-12-30）

启用[网络直连兜底](service/aiServeWeaveAgent/README.md#网络直连兜底)的节点切到直连后，默认路径恢复即自动返回，不中断请求。此前会停在直连，链路慢时请求可能耗时数分钟。仅需更新 Agent，Gateway 需为 v5.3.6 或更高版本。默认测试与本机真实 Gateway 联调通过，未部署，真实链路待验收。

## Studio 思考强度（2026-12-29）

[Studio](service/aiServeWeaveStudio/STATUS.md#对话的思考强度2026-12-29代码已交付未部署) 对话可按模型选择思考强度，[Claude Code Agent](service/aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md#思考强度) 会执行它。依次升级 Agent、Gateway、Studio，无数据库变更。默认测试与浏览器模拟验证通过，未部署，真实上游待验收。

## 多 Agent 协作（2026-12-29，代码已交付，未部署，真实上游待验收）

[协作房间](docs/agent-collaboration.md)让平台节点上的多个 Claude Code 担任不同角色，共用任务板、传文件和代码、交接任务。涉及 `common/collab`、控制面五张新表、Gateway 调度、四个隧道操作、Agent 持久工作区和 Studio 协作页，两端开关默认关闭。已验证的范围与未验收项见[验收状态](docs/agent-collaboration.md#验收状态)。默认镜像需重新发布后才能启用。

## Claude Code VS Code 运行时（2026-12-28）

[第四阶段](experiments/claude-vscode/README.md#第四阶段--agent-运行时与-gateway-联调) 已接入默认关闭的 `claude_vscode`。本机 Gateway、gRPC mTLS 隧道、Agent 和真实官方扩展完成 Chat Completions 与 Messages 的单轮 JSON、SSE 验证。上游为断网回显，未部署，尚未验证真实 Anthropic 推理或 Studio。

## Studio 接入 OpenAI 图片（2026-12-27）

[接入说明](docs/studio-openai-images.md)涵盖本地 Key、模型授权、参考图、画布蒙版和计费。进程内模拟上游验证了 Studio 接口经 Gateway、Agent 生图及产物下载。定向竞态测试通过。需配套更新三端，未部署，真实上游和浏览器待验收。

## Claude 5.6 兼容（2026-12-25）

[Agent](service/aiServeWeaveAgent/claudecode/README.md#思考内容)、[Gateway](service/aiServeWeaveGateway/README.md#claude-56) 和 [Anthropic API](common/runtime/anthropic/README.md) 支持 Opus 与 Sonnet 5.6 的自适应思考。控制面内置[价目表](docs/billing-token-pricing.md#价目表与审核)包含两个新 ID。相关包默认测试、调度包竞态检查和模拟 CLI 的 mTLS 隧道验证通过。先更新服务账户的 CLI 和 Agent，再更新 Gateway。已有路由未切换，无数据库或隧道变更。尚未部署，真实 5.6 上游待验收。

## 客户端工具注册与动态发现（2026-12-21）

[客户端工具兼容层](common/clienttools/README.md) 支持声明去重、双向别名、后端能力与终端参数适配。Responses 支持客户端执行的 Tool Search。本机真实 Codex 已完成搜索、调用新工具和结果续接，原版客户端读取随机文件通过。默认回归和共享包竞态检查通过。完整升级需更新 Gateway 和 Agent，不改隧道、配置或数据库。尚未部署。

## 客户端工具兼容层（2026-12-20）

Gateway 和 Agent 共用[客户端工具兼容层](common/clienttools/README.md)。Codex 和 Antigravity 按客户端声明识别工作区工具，回调时保留原名。默认测试和本机真实 Codex 读文件验证通过。Antigravity 使用模拟 CLI 验证。完整功能需更新 Gateway 和 Agent，无需修改配置。本次改动尚未部署。

## Codex 客户端源码读取（2026-12-20）

[Agent](service/aiServeWeaveAgent/STATUS.md#codex-客户端源码读取2026-12-20) 已兼容三种代码模式入口名。真实 Codex 客户端经本机 Gateway、Agent 和真实模型读取随机文件并回传成功。报障节点更新后，用户已确认 VS Code 扩展可读取项目文件和项目外的 macOS 系统版本文件。

## Responses 缓存用量（2026-12-19）

Gateway 已向 Responses 客户端返回[缓存读取明细](service/aiServeWeaveGateway/README.md#responses-缓存用量)。本地模拟节点和扩展随附的 Codex 客户端验证通过，仅需更新 Gateway，实际部署待验收。

## Codex CLI 思考摘要（2026-12-19）

[Gateway](service/aiServeWeaveGateway/STATUS.md#codex-cli-思考摘要2026-12-19) 已修复 Responses 流式及普通响应中的摘要格式。本地模拟节点与 VS Code 扩展附带的 Codex 客户端验证通过。修复只需升级 Gateway。未部署，真实上游与 VS Code 界面待验收。

## Codex CLI 进程和会话复用（2026-12-19）

Agent 可在工具结果回传时继续原进程和回合。普通对话复用还需要 Gateway 传递已验证的会话摘要。真实 Codex 客户端经本机临时 Gateway 读文件，记录到一次冷启动和一次工具续接。普通两轮真实模型对话、模拟连续十次工具调用、跨租户与密钥隔离测试通过。代码尚未部署，未在公网链路验收。见 [复用条件](service/aiServeWeaveAgent/codexcli/README.md#进程和会话复用)。

## Codex 工作区工具选择（2026-12-19）

Codex Agent 已修复客户端指令在历史注入时丢失的问题，并为客户端终端增加直接调用入口。Mac mini 已更新，真实模型选用终端和本机临时 Gateway 读文件测试通过。另一台电脑的 VS Code 到公网 Gateway 尚未复验。见 [工作区工具选择](service/aiServeWeaveAgent/codexcli/README.md#工作区工具选择)。

## Codex 客户端自动审核（2026-12-19）

Agent 已适配 Codex 自动审核的严格输出格式，并增加脱敏失败分类。仅需更新 Agent。Mac mini 独立 CLI 与模拟上游验证通过，尚未完成真实上游验收。见 [Agent 说明](service/aiServeWeaveAgent/codexcli/README.md#codex-客户端自动审核)。

## Responses 工具结果兼容（2026-12-19）

Gateway 已将无关联函数结果的兼容范围从首轮扩展到含助手消息或完整工具历史的请求，仍只在同组能唯一配对时补齐 `call_id`。只需更新 Gateway。模拟节点测试和定向竞态测试通过，本次扩展尚未部署到报障环境。见 [Gateway 说明](service/aiServeWeaveGateway/README.md#codex-与-responses-请求地址)。

## Codex 根地址兼容（2026-12-19）

Gateway 支持 `POST /responses`，已将 API 请求地址填为域名根地址的 Codex 客户端可沿用原配置发消息。只需更新 Gateway。默认测试与定向竞态测试通过，尚未部署。见 [Gateway 接入说明](service/aiServeWeaveGateway/README.md#codex-与-responses-请求地址)。

## Claude Code Agent 长任务自主执行（2026-12-18）

[长任务专项验收](docs/acceptance/claude-code-agent-long-task-2026-12-18/README.md)中，生产原生 Messages 在 38 轮内自主调用工具 37 次，完成 15 份合成配置迁移，保留并发更改且未重复写入。本机 Docker 配合模拟上游验证默认 12 回合限制和 64 回合完成。未验证生产 Docker 自主长任务或跨进程续跑。

## Claude Code Agent 跨文件修改（2026-12-18）

已加入通用编程指导，提示模型检查接口和调用方、分步实施并验证失败路径。客户端注入通用提示后，用原始任务预演 1 次，7 轮完成，独立检查 70/70。首次写文件使用 7,634 / 8,192 个输出 token，仍有耗尽风险。只需升级 Agent，无需调整 YAML，尚未部署。

[生产 Messages 合成 Go 项目验收](docs/acceptance/claude-code-agent-refactor-2026-12-18/README.md)中，明确分阶段顺序和接口原子性后，模型 9 轮完成三个源码文件及测试，独立复验 70/70。原提示开启思考时两次未产出修改，关闭思考时生成的备用路径在库存不足时部分扣减。尚未验证大型真实仓库。

## Claude Code Agent 错误恢复与自主纠错（2026-12-18）

新增工具错误恢复提示，适用于 Docker 工作区和声明可用工具的直连请求。Agent 全包、Gateway 端到端、DeepSeek 默认测试和定向竞态测试通过。客户端通过生产网关预演最终提示，10/10 通过，其中临时只读故障 3/3 恢复。仅需升级 Agent，无需修改配置，尚未部署。

[生产 Messages 调用方工具基线验收](docs/acceptance/claude-code-agent-deepseek-2026-12-17/README.md#错误恢复与自主纠错2026-12-18)改动前通过 6/7。模型能根据 Go 测试失败和编辑冲突纠错，提交超时后查询状态，权限不足时停止。临时只读错误未提示时 3 次均未重试，明确允许一次重试后 2 次均成功。宿主机与 Docker 取消测试在模拟上游通过。

## Claude Code Agent 私有思考续接（2026-12-18）

[专项验证](docs/acceptance/claude-code-agent-deepseek-2026-12-17/README.md#私有思考续接专项验证2026-12-18)通过本地 mTLS 隧道直接检查模拟上游请求，确认两轮思考块和签名按原位置补回，跨会话不补回。生产四条原始工具链均正确，改写末轮工具 ID 且开启思考仍返回 502。公开响应无法确认生产节点的私有缓存命中。

## Claude Code Agent 工具续接错误分类（2026-12-18）

原生透传 Messages 收到上游 HTTP 400 或 422 时，Agent 将其标记为请求错误，Gateway 返回 400。模拟上游、流式与非流式 mTLS 隧道回归通过。只需升级 Agent，尚未部署。生产改写工具 ID 的 502 仍需核对上游状态并复测。

## Claude Code Agent 生产验收（2026-12-17）

Agent、Gateway 与控制面已部署。生产 Gateway 上的宿主机模式 Claude Code Agent 通过三种接口、一对多别名、调用方工具、多轮思考工具链、七类附件、并发与原版 Claude Code 验收。前缀诊断已在生产开启，运维用量页按类计数与脚本构造一致。见[验收记录](docs/acceptance/claude-code-agent-deepseek-2026-12-17/README.md)。

生产复验中，auto、四组多轮工具链与三种等价前缀改写符合预期。五组合成工具输出总输入从 49,862 降至 24,932 token。改写工具 ID 曾返回 502。私有思考块是否补回、Docker 模式及采购成本与缓存收益估算仍待核实。

## Claude Code Agent 用量与成本（2026-12-17）

DeepSeek [历史工具输出优化](docs/claude-agent-usage.md#历史工具输出)支持 Bash、Read、Grep 及 JSON，四项默认关闭。模拟上游和生产合成样本均已验证。

已实现 [DeepSeek 前缀优化与诊断、会话路由、重复工具结果压缩、附件复用与缓存收益估算](docs/claude-agent-usage.md)。本地 Go 回归与运维页模拟浏览器测试通过。真实上游多轮工具链已通过，私有续接命中与账单仍待核对。

## Claude Code VS Code 安全策略兼容（2026-12-28）

Gateway 与 Agent 都需升级。保留安全策略中的 `artifacts.session` 对象，修复 VS Code 入口下 auto mode 请求被隐私过滤误拒。修复前在生产网关复现 400 与客户端回退。修复后相关包的默认测试通过，Claude Code 2.1.358 配合本地过滤器和模拟上游完成 3 次工具调用。未部署，生产链路待验收。

## Claude Code 安全检查回退（2026-12-17）

仅更新 Gateway。可用 API 节点满足原生 Messages 和协议头要求、仅缺服务端安全检查时，返回点名 `safeguards` 的 400 供客户端回退。Gateway 默认测试通过。本机 Claude Code 2.1.346 对本地 Gateway 和模拟节点的测试观察到带策略的 400 和后续不带策略的 200。未部署此修复，未验证生产 VS Code 或真实上游。

## Claude Code Agent API 安全策略（2026-12-17）

先升级 Gateway，再升级 Agent。确认 API 上游支持后按[Agent 说明](service/aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md)设置 `supports_safeguards: true`。默认关闭。Gateway 在无合适节点的 503 中列出所需能力。Agent 和 Gateway 默认测试通过。本机 Claude Code CLI 配合模拟 HTTPS 上游的隧道测试通过，覆盖 SSE 与聚合 JSON。未部署，未验证真实上游。

发布记录见 [CHANGELOG.md](CHANGELOG.md)，部署与升级见 [发布说明](RELEASING.md) 和 [数据库升级与恢复](deploy/database-recovery.md)。

## 公开模型 ID 与响应过滤（2026-12-16）

Gateway 与 Claude Code Agent 支持二次别名，过滤上游思考和响应头。先升级 Gateway，再升级 Agent。本地回归及本机 CLI 配合模拟上游的隧道测试通过。未部署，未验证真实上游。

## Claude Code Agent 一对多别名（2026-12-16）

[模型别名](service/aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md#模型别名) 支持字符串及非空列表。仅需升级 Agent。配置读写、设置页保存、本机 Claude Code CLI 与模拟上游的 Gateway 隧道测试已通过，覆盖模型列表、Chat 和原生 Messages。未部署，未调用真实上游。

## Claude Code Agent 模型自我介绍（2026-12-16）

[模型自我介绍](service/aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md#模型自我介绍) 使用公开别名，保留实际上游模型。仅需升级 Agent。本机 Claude Code 与模拟 TLS 上游已验证提示词和模型映射。未部署，真实模型回复待验收。

## Agent 运行时自动检查（2026-12-16）

[Agent](service/aiServeWeaveAgent/README.md#运行时热重载) 按当前注册实例处理派发，移除重复的 ID 名单。升级前检查自动发现的本机账号，仅需更新 Agent。Agent 默认测试、核心包竞态测试和 Gateway 端到端测试通过，尚未部署。

## Codex、Antigravity 与 Gemini CLI（2026-12-16）

[Gateway](service/aiServeWeaveGateway/README.md#codexantigravity-与-gemini-cli-派发) 和 [Agent](service/aiServeWeaveAgent/README.md#额度耗尽与限流) 已调整 CLI 限流、工具续接、大小检查及脱敏诊断。Gemini 仅涉及生图。先升级 Gateway 再升级 Agent，无需迁移。本地默认回归和模拟隧道测试通过。未部署，真实账户待验收。

## Claude 原生 Messages（2026-12-16）

[Gateway](service/aiServeWeaveGateway/README.md#原生回合日志) 与 [Agent](service/aiServeWeaveAgent/claudecode/README.md#订阅请求的关联日志) 增加订阅原生错误分类、流式终态保护、大小诊断和短时会话关联。本地全包回归和 CLI 2.1.346 模拟上游契约通过。先更新 Gateway，再更新 Agent，无需数据库迁移。未部署，真实订阅的限流恢复与缓存表现待验收。

## Claude 桥接与限流（2026-12-16）

[Gateway](service/aiServeWeaveGateway/README.md#claude-code-订阅工具调用) 收到订阅 Claude 限流后停止本次派发。[Agent](service/aiServeWeaveAgent/claudecode/README.md#生命周期与限额) 支持完整工具结果后附加用户文本、同参并行工具的可靠关联及 CLI 名额上报。完整功能需更新两端，建议先更新 Gateway。相关包本地回归通过，原版 CLI 已用隔离配置和本机模拟上游验证。未部署，真实订阅待验收。

## Claude 订阅的 Messages 兼容性（2026-12-16）

[Gateway](service/aiServeWeaveGateway/README.md#claude-cli-订阅的执行路径) 按官方 UA 和专用会话 UUID 识别 Claude 订阅原生请求。第三方订阅请求使用 `mcp_bridge`，需要共享 Redis。仅需更新 Gateway。默认测试通过，原版 Claude Code 2.1.348 已在本机模拟隧道验证会话 ID 隔离。未部署，真实订阅与 Harness 待验收。

## 隧道心跳与推理分开建连（2026-12-15）

更新 [Agent](service/aiServeWeaveAgent/README.md#隧道连接) 即可拆分控制和推理连接。Gateway 另修复控制会话退出时的接收协程泄漏。已通过本机 mTLS 故障注入，未部署，生产 VS Code 多图请求待验收。

## Agent 隧道控制流无应答（2026-12-15）

修复启用[网络直连兜底](service/aiServeWeaveAgent/README.md#网络直连兜底)后，心跳或 HelloAck 超时仍反复使用原路径的问题。仅需更新 Agent。已本地验证重连行为，生产大请求传输尚未验收。

## DeepSeek Harness 与其他客户端的 Claude 选路（2026-12-15）

[Gateway](service/aiServeWeaveGateway/README.md#deepseek-harness-与其他客户端) 恢复按权限和模型能力选择订阅或 API 后端，补齐旧工具会话的隐私过滤。更新 Gateway 可解除先前的 Harness 400。更新 [Agent](service/aiServeWeaveAgent/claudecode/README.md#cli-版本与工具隔离) 增加 `subagent` 工具名映射。保留 [Claude 5.5 API 自适应思考](common/runtime/anthropic/README.md) 和订阅限流退避。模拟隧道和本机 CLI 回环测试通过，尚未部署此次修复，真实订阅 429 仍待验收。

## Claude Code 订阅 429（2026-12-15）

[Agent](service/aiServeWeaveAgent/README.md#额度耗尽与限流) 对无有效重置时间的拒绝采用 5 至 30 秒退避，恢复成功后清除该模型的计数。[Gateway](service/aiServeWeaveGateway/README.md#claude-code-订阅请求排查) 区分上游限流、暂停派发和容量不足，并返回等待秒数。需要更新 Agent 和 Gateway。相关包回归与针对性竞态测试通过，本次修复尚未部署或生产验收。

## Gateway 对话违规检查（2026-12-15）

四类对话入口默认执行[文本规则检查](service/aiServeWeaveGateway/README.md#对话违规检查)。无需添加 YAML 或启动 Redis。已修复未接控制面时的静态密钥鉴权。公网运行需配置控制面或静态密钥，两者都省略会允许匿名访问。Gateway 离线测试、针对性竞态测试和临时 Redis 跨副本验证通过。未使用真实用户流量评估误判率和漏判率。

## Claude Code 客户端信息隔离（2026-12-15）

Gateway 与 Agent 分别过滤传给 `kind: claude` 的客户端元数据、IP、时区、语言和地区信息。复查覆盖了 JSON 中嵌套的代理来源地址，Gateway 在 Claude 派发前按原始请求校验重复键。后台进程与本机 PTY 使用宿主机系统时区。共享运行时、Agent、Gateway 离线测试和 Claude Code 2.1.346 本机回环测试通过。生产已验证请求可用性，未采集订阅上游的隐私字段。升级顺序为先 Agent 后 Gateway。详见 [Agent 隐私设置](service/aiServeWeaveAgent/README.md#claude-code-隐私设置)。

## Claude Code 订阅直连（2026-12-15）

订阅推理仍统计实际用量。Agent 从已有 CLI 输出中补齐单回合缺失的 [Token 用量](service/aiServeWeaveAgent/claudecode/README.md#推理-token-用量)，无需额外请求。补计已通过离线测试，未做真实订阅验收。

Agent 的 `kind: claude` 默认每 60 分钟验证登录并刷新目录。已移除本地 HTTPS 截获和断线重发。订阅节点不再提供精确 token 计数或原始 HTTP 响应透传，原生 CLI 设置文件上限为 2 MiB。真实 CLI 与模拟上游、离线回归通过。[生产订阅验收](docs/acceptance/claude-subscription-2026-12-15/README.md)覆盖原生请求、附件和工具链，Opus 关闭思考的错误分类修复尚未上线。Agent 按登录目录复用 60 分钟的登录结果，[工具名](service/aiServeWeaveAgent/claudecode/README.md#cli-版本与工具隔离)有对应项时使用官方拼写，其余保留原名，回复还原客户端名称。只有带工具的兼容请求才启动本地 MCP 服务。Gateway 不再因隧道断开改投已派发的订阅请求。需升级 Gateway 并升级、重启 Agent。详见 [Agent 状态](service/aiServeWeaveAgent/STATUS.md#claude-code-订阅直连2026-12-15)。

## DeepSeek 与 Claude Code Agent（2026-12-14）

Agent 默认内置 PDFium WebAssembly、Excelize 与 Office 内容提取，无需安装外部文档转换软件。已在 macOS 上用两个 PDF（含三页扫描件）和 DOC、DOCX、XLS、XLSX、PPT、PPTX 文件经本机 Gateway、mTLS 与真实 Claude Code 容器验证模拟上游收到的文字和图片。未用真实 DeepSeek 复验这些文档，未部署到生产节点。

API 版默认并发 8，支持主会话文本增量、内联图片和文档、无状态原生 Messages 及调用方自定义工具。本机通过真实 Docker、Gateway、mTLS 与模拟 HTTPS 上游验证了提前收到首段文本、PNG 和文本文件输入、工具参数分片与结果续接。

本机经 Gateway、mTLS 和真实 DeepSeek Flash 验收，公开模型 ID 为 `7x-ops-Flash`。容器识别了 PNG 左右两侧的颜色和文本附件中的校验码，长答复收到 409 个文本增量，首段早于上游结束。Chat 和原生 Messages 完成了自定义工具调用与结果续接，Responses 收到了函数参数增量及完成事件。该次付费验收未包含内置 PDF 和 Office 解析。

并发验收使用原生 Messages。无排队的测试隧道初始只有 2 个空闲槽，首次同时发起 8 个请求时 6 个收到 Gateway 429。将测试隧道调整到 Gateway 的 2–8 槽配置后，间隔 25 ms 发起的 8 个请求全部成功。启用临时 Redis 对话队列后，8 个同时发起的请求也全部成功。两次复测都观察到 8 个上游请求同时在途。

Agent 支持 [model_aliases](service/aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md#模型别名) 指定发布名称。已有 Gateway 路由需同步更新目标。已通过本机容器与模拟上游验证。

新增显式启用的 [Claude Code Agent](service/aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md)。本机 Gateway 经 mTLS 连接 Agent，Claude Code 2.1.346 在临时容器执行 Bash，DeepSeek Flash 根据结果完成回复。生产环境未部署。需要升级 Agent 并构建镜像，Gateway 更新支持 Chat 文件输入和按路径提示输出上限，隧道和数据库无需迁移。

## 自助注册邮箱验证码与运维邮件发送（2026-12-13）

运维平台新增「邮件发送」页（`/operator/email`），可配置 Brevo API 或 SMTP 服务器（STARTTLS、TLS 直连，或不登录的内网中继），支持发送测试邮件、启用开关与删除配置。启用后，自助注册须先收取 6 位邮箱验证码：10 分钟有效，错 5 次作废，同一邮箱 60 秒冷却，全部署每小时 100 封。人机验证改在发码时进行。Console 每次向控制面查询是否需要验证码，不需要环境变量。

- **配置方式**：上一版的 YAML `Email.Brevo` 与环境变量 `AISW_BREVO_API_KEY`、`AISW_CONSOLE_SIGNUP_EMAIL_VERIFICATION` 已移除。残留的 YAML 块会被忽略，不报错。
- **升级**：须执行数据库迁移 base `0028_email_settings`。先升级控制面，再升级 Console。
- **密钥**：Brevo Key 或 SMTP 密码以 `Auth.AccessSecret` 派生的密钥加密存库。轮换 `AccessSecret` 后须在运维页重新填写密钥，否则已启用的注册会因发不出验证码而失败。
- **验证**：默认测试、两种数据库的真实迁移与读写、临时 Redis，以及假 Brevo / 假 SMTP 的端到端用例均已通过。**尚未用真实 Brevo 账号或真实 SMTP 服务器验收，运维页也未在浏览器中走通。**

详见 [ControlPlane STATUS](service/aiServeWeaveControlPlane/STATUS.md#租户自助注册)。

## Agent 的 Claude Code 隐私设置（2026-12-13）

额度查询关闭 CLI 遥测，Agent 启动的 Claude Code 关闭错误报告和反馈调查。已有节点需升级并重启 Agent。训练授权和可选位置使用需在账户设置中修改。已通过本机回环测试，尚未使用生产账户验收。见 [Agent 状态](service/aiServeWeaveAgent/STATUS.md#claude-code-隐私设置2026-12-13)。

## Agent 健康检查诊断（2026-12-12）

Codex 健康检查可报告失败阶段和 CLI 提前退出的状态码，运行时管理器保留失败检查的耗时。仅需更新 Agent。已通过本机登录检查和模拟故障测试，报障节点待验证。见 [Agent 状态](service/aiServeWeaveAgent/STATUS.md#codex-健康检查诊断2026-12-12)。

## Agent 本机交互终端（2026-12-12）

新增 [独立 PTY 命令](service/aiServeWeaveAgent/README.md#本机交互终端)，可在节点本地操作 Claude Code、Codex 和 Antigravity。更新 Agent 二进制即可，不改变生产推理协议、服务配置或 Gateway。macOS 已用真实终端与模拟 CLI 验证，Linux 和 Windows 已交叉构建。

## Agent CLI 官方文档与流式回复（2026-12-12）

新增 [Claude Code、Codex 和 Antigravity 文档索引](docs/cli-reference.md)。Agent 可补齐 Codex 完成事件中的回复，拒绝 Claude 意外子代理消息，检查 Antigravity 权限与会话归属。仅需更新 Agent，无需调整配置或迁移数据库。本机测试范围见 [Agent 状态](service/aiServeWeaveAgent/STATUS.md)，未连接生产账号。

## Claude Code 程序化调用（2026-12-12）

Agent 增加 CLI 启动兼容性与 MCP 状态检查、纯文本输入超限分类和重试诊断。查看全机群重试历史需升级 Gateway、控制面与 Console，并启用现有指标采集。各服务可滚动升级，无需数据库迁移。Claude Code 2.1.346 与模拟上游、本机隧道和模拟指标页验收通过，未使用生产账号。详见 [Agent 说明](service/aiServeWeaveAgent/claudecode/README.md#程序化调用与重试)。

## Codex CLI 与 Antigravity CLI 单账号并发（2026-12-12）

同一 Agent 进程内，两种 CLI 各自按登录目录共享 8 个并发名额。整机 CLI 准入默认仍为 8。模拟 CLI 和竞态测试通过，未连接真实账号。见 [Agent 单账号并发](service/aiServeWeaveAgent/README.md#单账号并发)。

## 对话并发与等待（2026-12-12）

新租户默认并发 16。Gateway 的租户入口最多等 10 秒，启用 Redis 的对话队列默认等 180 秒、全局最多 128 个等待请求。Agent 本机等待默认 30 秒。已有租户配额与显式配置保留。使用临时 Redis 和模拟 Agent 验证了 17 个并发请求，未用生产流量验收。见 [Gateway 并发与排队](service/aiServeWeaveGateway/README.md#并发与排队)。

## Claude Code 账号保护（2026-12-12）

同一 Agent 下，每个 Claude 登录目录默认最多同时运行 8 个 CLI。明确的账号限制提示会触发持久停用。Gateway 排除相应运行时，Console 和本地设置页提供官方复核入口。建议先升级 Gateway 和 Console，再重启升级后的 Agent。无需数据库迁移。模拟 CLI、隧道测试与模拟节点的浏览器验收通过，未连接真实受限账号。见 [Agent 恢复步骤](service/aiServeWeaveAgent/README.md#claude-账号保护与恢复)。

## Studio 图片编辑与 APIMart（2026-12-12）

[配置与验收说明](docs/studio-nano-banana-3.md)。平台运维可向节点下发 APIMart 配置。Studio 新增基于 Konva 的图层编辑、AI 蒙版、拆层、分层 SVG、超分与个人云端工程，保留 PhotoCraft。部署需先执行控制面迁移。已验证本机模拟上游、浏览器蒙版与保存重载、MySQL 8.0.43 和 PostgreSQL 18 工程迁移与读写。Agent 默认测试中原有的 CLI 并发默认值断言失败。线上配置、实际费用及真实上游画质待验收。

## Gateway 流终态与有效首内容（2026-12-11）

推理请求检索能识别 HTTP 200 开流后的失败，并保留实际 HTTP 状态。Gateway 新增按配置路由别名统计的有效首内容耗时与流终态指标，覆盖 Chat Completions、Responses、Anthropic Messages、Ollama Chat/Generate 和 Gemini 流式生成。全仓 Go 默认测试及新增流式用例的竞态检查通过。仅需更新 Gateway，生产基线待采集。指标与查询见 [Gateway](service/aiServeWeaveGateway/STATUS.md#有效首内容与流终态)。

## Claude 提示词缓存设置（2026-12-10）

租户所有者和管理员可在 Console「配额」页为不带 `safeguards` 的原生 Claude Messages 选择 5 分钟（默认）或 1 小时。实际报告的 1 小时写入按普通输入单价的 2 倍计费，命中沿用缓存读取单价。先确认 Claude Agent 包含 2026-12-04 的原生缓存断点保真修复，再迁移并升级控制面，最后依次升级 Gateway 和 Console。生产部署与真实 Claude 上游待验收。见 [计费说明](docs/billing-token-pricing.md#计量项)。

本地已在 MySQL 9.7 与 PostgreSQL 18 验证迁移、旧租户默认值、切换与重复保存。Gateway 回归覆盖空缓存标记、大请求、带 `safeguards` 的请求与其他运行时。已安装的 Claude CLI 对本机模拟上游通过 8 轮带 `safeguards` 的原生请求测试。

## Studio 对话附件与对话体验（2026-12-10）

Studio 对话可以发送图片（png、jpg、gif、webp）与文本文件（txt、md、csv、json），每条至多 10 个、单个 20 MiB，先上传到对象存储再随消息发送，之后每一轮随历史重新发给模型；PDF 暂不开放。同日还交付了按对话设置温度与最大输出长度（`studio/0012`）、编辑提问后重发、系统提示词、回复的模型与用量、代码高亮与复制、回到底部、模型搜索、首页示例、思考计时与快捷键。默认测试通过，浏览器与真实视觉模型尚未验收。先迁移并升级控制面（`studio/0011`、`0012`），再升级 Gateway 与 Studio；需要配置对象存储。Claude CLI、Codex 等只收文本的模型收到图片时提示「当前模型不支持图片」。详见 [Studio](service/aiServeWeaveStudio/STATUS.md#对话附件2026-12-10代码已交付未在浏览器与真实环境验收) 和 [Gateway](service/aiServeWeaveGateway/STATUS.md#studio-对话附件2026-12-10代码已交付未经真实环境验收)。

## DeepSeek Harness 与旧版 Claude Agent 兼容（2026-12-10）

Gateway 忽略浏览器访问头，使 DeepSeek Harness 的 Claude Messages 工具调用可继续使用旧版原生 Agent。流式工具调用和推理扩展头选路回归通过。这项修复只需更新 Gateway，生产请求待验收。详见 [Gateway](service/aiServeWeaveGateway/STATUS.md#deepseek-harness-的浏览器访问头兼容2026-12-10)。

## Claude Code 原生协议扩展与计数（2026-12-09）

Gateway 的原生 Messages 支持 SSE 新事件、扩展推理字段与 `anthropic-*` 推理头。`kind: claude` 的当前限制见[客户端信息隔离](#claude-code-客户端信息隔离2026-12-15)。`/v1/messages/count_tokens` 使用支持该能力的 Claude CLI 或 Anthropic API 上游计数，返回 `input_tokens`。需先更新 Agent，再更新 Gateway。Claude Code `2.1.340` 加模拟上游及本地隧道回归通过，生产计数待验收。详见 [Gateway](service/aiServeWeaveGateway/STATUS.md#原生协议扩展和-token-计数2026-12-09)。

## Agent 重连期间的模型可用性（2026-12-08）

Gateway 在 Agent 重连后收到完整运行时清单前保留旧清单，迟到的旧流上报不会清理这份记录。Claude Code 的 Messages 请求沿用同一次节点检查选出的协议，节点在选路后断开时可收到 503 和 `Retry-After`。回归测试覆盖重连、选路时掉线、旧流上报和模型撤下。仅需更新 Gateway，真实环境尚未验收。见 [Gateway](service/aiServeWeaveGateway/STATUS.md#节点暂时不可用返回-5032026-11-13)。

## Studio 图片编辑（PhotoCraft，2026-12-06）

Studio 新增「图片编辑」页 `/media/edit`：同源 iframe 承载 PhotoCraft 网页版（源码快照在 `third_party/photocraft/`，加了 postMessage 宿主桥，并修复了上游网页版启动即 panic 的缺陷）。目前能打开本地图片或运行产物、编辑、导出下载。编辑器需先用 `scripts/build-photocraft.sh` 构建进 Studio 的 `public/photocraft/`（Rust + trunk）。最小原型，默认测试与无头浏览器验证通过；**生产构建与真实部署未验收**。存回 Studio、结果页入口、AI 操作编辑器与 AI 生成回填尚未做。详见 [Studio](service/aiServeWeaveStudio/STATUS.md) 与 [规格](.scratch/photocraft-editor/spec.md)。

## Antigravity 结构化输出与工具调用（2026-12-07）

Antigravity 的 Chat 兼容路径支持通过 `agy --json-schema` 输出 JSON 对象或按 Schema 生成结果，也可请求调用方执行单个函数并用工具结果续接。真实 Antigravity 上游仍待验收。见 [Agent STATUS](service/aiServeWeaveAgent/STATUS.md#编程智能体-cli-接入grok--opencode--cursor--codebuddy--qoder--pi--antigravity)。

## Claude Code 与 Antigravity 额度回退（2026-12-07）

两种运行时同时服务同一个公开模型时，Gateway 对可转换的请求按现有调度优先级选择上游。自 2026-12-16 起，任一端上游限流后停止本轮派发，独立新请求跳过冷却节点。Antigravity Agent 也用额度快照和 CLI 的结构化限流错误参与现有冷却机制。需升级 Gateway 和运行 Antigravity 的 Agent。模拟上游的双向隧道验收通过，真实 Opus 额度耗尽场景待验收。见 [Gateway 路由说明](service/aiServeWeaveGateway/STATUS.md#claude-code-与-antigravity-额度回退)。

## Antigravity 账户额度（2026-12-06）

Agent 用 `agy usage --json` 查询 Antigravity 账户的 5 小时与周额度，显示在本地配置页，随心跳上报 Gateway，Console 节点视图展示，Gateway 据此参与排序；窗口按模型分组只作用于该组的模型。默认测试通过，解析依据 agy 1.5.25 的真实输出；**有额度的真实账户经 Agent → Gateway → Console 的链路尚未验收**。旧 Gateway 会丢弃 Antigravity 的额度条目，需先升级 Gateway。详见 [Agent STATUS](service/aiServeWeaveAgent/STATUS.md) 与 [Agent README「本地 CLI 账户额度」](service/aiServeWeaveAgent/README.md#本地-cli-账户额度)。

## Gemini 原生 API（2026-12-06）

Gateway 新增 Gemini 原生前门（genai 协议）：`POST /v1beta/models/{model}:generateContent`、`:streamGenerateContent`（SSE 或 JSON 数组）、`:embedContent`、`:batchEmbedContents`，以及 `GET /v1beta/models`。Gemini CLI、genai SDK 与 CC Switch「Gemini 原生（genai）」可把基础地址指向 Gateway，用 `x-goog-api-key` 或 `?key=` 传 API Key。文本、图片/音频/文件、函数调用与思考均在边界转换；内置工具（googleSearch 等）、`cachedContent`、多候选、非文本输出按名字拒绝，`countTokens` 答 501。默认测试通过；**真实客户端未验收**，Claude CLI 模型经原生 Messages 桥接服务（工具循环要求客户端带回函数调用 id），Console 租户 API 参考尚未收录。只需升级 Gateway。详见 [Gateway「Gemini 原生 API」](service/aiServeWeaveGateway/STATUS.md#gemini-原生-api)。

## GPT Image 的尺寸提示与参考图（2026-12-05）

`codex-image` 的显示名改为 GPT Image（模型 ID 不变）。Studio 生图页与编排的图像节点在指定图像模型时也能设分辨率与宽高比，但这只是写进提示词的要求，Codex 无法精确控制输出尺寸。接受参考图的图像模型可带 1–16 张参考图（合计 ≤ 24 MiB）；OpenAI 兼容接口新增 `POST /v1/images/edits`，`/v1/images/generations` 对图像模型接受 `size` 提示。新能力 `image_edit` 由 Agent 发布，带参考图的请求只派给它，旧 Agent 与 Gemini CLI 不会被选中。代码已交付，默认测试通过；**真实 Codex 账户未验收**（Codex 是否真正参考图片、尺寸提示效果、0.174 回报的 `inputImages` 格式均待确认）。升级顺序：先 Gateway，再 Studio；要用参考图须升级 Agent。详见 [Gateway「图像生成」](service/aiServeWeaveGateway/STATUS.md#图像生成)、[Codex 包说明](service/aiServeWeaveAgent/codexcli/README.md#图像生成) 与 [Studio](service/aiServeWeaveStudio/STATUS.md)。

## Studio 真实环境验收（2026-12-03）

用户确认 Studio 验收完成，范围包括真实 ComfyUI 生图与产物下载、真实火山方舟带参考图生成视频与播放，以及编排的单节点调试和「从此处运行」跨运行复用产物。详见 [Studio 验收记录](service/aiServeWeaveStudio/STATUS.md#studio-真实环境验收2026-12-03)。

## Studio 图像、视频与音频页（2026-12-01）

图像和视频可直接填表生成。音频只有页面，标为「即将上线」。默认测试、Studio 检查与生产构建通过，迁移和存储在 MySQL 9.7 与 PostgreSQL 18 上验证。12 月 1 日的浏览器验证使用桩 Gateway，真实生成路径的后续验收见上节。

升级顺序为控制面（迁移 `studio/0010`）、Gateway、Studio。详见 [Studio](service/aiServeWeaveStudio/STATUS.md#图像视频与音频页2026-12-01)、[Gateway](service/aiServeWeaveGateway/STATUS.md#studio-生成接口2026-12-01) 和 [控制面](service/aiServeWeaveControlPlane/STATUS.md#studio-生成运行的存储2026-12-01)。

## Studio 编排的单节点调试、变量选择器、运行追踪与画布操作（2026-12-01）

已交付单节点调试、从此处运行、变量选择与修改、运行追踪和画布操作。默认测试、相关竞态检查及 Studio 检查与构建通过，迁移在 MySQL 9.7 与 PostgreSQL 18 上验证。调试与跨运行复用产物的真实环境验收见 [12 月 3 日记录](#studio-真实环境验收2026-12-03)。跨运行复用产物的 ComfyUI 上传与视频参考图缺少 HTTP 用例。

升级顺序为控制面（迁移 `studio/0009`）、Gateway、Studio。详见 [Studio](service/aiServeWeaveStudio/STATUS.md#编排的调试变量选择器运行追踪与画布操作2026-12-01)、[Gateway](service/aiServeWeaveGateway/STATUS.md#studio-编排的部分运行单节点调试与从此处运行2026-12-01) 和 [控制面](service/aiServeWeaveControlPlane/STATUS.md#studio-调试运行的存储2026-12-01)。

## Studio 编排引擎改用 Eino 调度（2026-12-01）

默认测试通过。单节点调试与从此处运行的真实环境验收见 [12 月 3 日记录](#studio-真实环境验收2026-12-03)。升级 Gateway 即可启用，更新 Studio 可显示新增错误码 `internal_error` 的文案。详见 [Gateway](service/aiServeWeaveGateway/STATUS.md#studio-编排与运行2026-11-26) 和 [依赖说明](docs/agents/dependencies.md)。

## Studio 编排「运行成功却没有结果」（2026-12-01）

Studio 连接输出节点时自动添加结果字段，并提示缺少结果字段或未使用的节点结果。单元测试通过，lint、类型检查和浏览器复验尚未执行。详见 [Studio](service/aiServeWeaveStudio/STATUS.md#编排运行成功却没有结果2026-12-01)。

## 注册 IP（2026-11-30）

自助注册的来源 IP 已入库。默认测试和 MySQL 9.7、PostgreSQL 18 迁移验证通过，真实部署尚未验收。先迁移并升级控制面，将 Console 网段加入 `TrustedProxies`，再升级 Console。详见 [控制面](service/aiServeWeaveControlPlane/STATUS.md#注册-ip2026-11-30)。

## Studio 编排小修与 PostgreSQL schema 检查（2026-11-30）

Studio 已修复新增节点重叠并更新文件引用和上传提示，相关测试与构建通过，修复后尚未在浏览器复验。控制面已修复 `tenant_nodes` 索引误报。后续检查发现的 PostgreSQL `files` 分区缺注释问题由 `base/0025` 修复。详见 [Studio](service/aiServeWeaveStudio/STATUS.md#编排验收2026-11-30) 和 [数据库升级说明](deploy/database-recovery.md#表和字段的中文注释)。

## Studio 数据保留期、编排指标与请求检索（2026-11-30）

控制面已支持清理过期运行、过期对话及已删除用户的 Studio 数据。默认测试和 MySQL 9.7、PostgreSQL 18 清理用例通过，运行中的部署尚未验收。迁移 `studio/0008` 并升级控制面后，约一小时执行首轮清理。运行记录默认保留 30 天，需保留更久时在升级前调整 `StudioRunRetention`。对话按最后活跃时间整段清理，默认关闭。详见 [控制面](service/aiServeWeaveControlPlane/STATUS.md#studio-数据的保留期与已删除用户的清理2026-11-30)。

Gateway 已提供 Studio 指标与请求检索。推理生图和火山方舟视频节点尚未进入请求检索，Studio 指标尚未接入 Console 指标页。详见 [Gateway](service/aiServeWeaveGateway/STATUS.md#studio-的指标与请求检索2026-11-30)。

## Studio 编排验收（2026-11-30）

使用真实控制面（MySQL 9.7）、Registry、Gateway、Agent（mTLS 隧道）、MinIO 和 Studio 生产构建，在无头 Chromium 中走通当时全部节点类型。模型、ComfyUI、推理生图和火山方舟均使用本地桩服务。这次验收覆盖编辑与校验、运行与停止、产物预览与下载、文件复用、150 MiB 上传下载、Gateway 退出后的中断提示、手机布局和用量归属。编排和对话存储契约在 MySQL 9.7 与 PostgreSQL 18 上通过。

发现的批量槽争用、LLM 冷启动背压、产物预览误报、模型与尺寸选择、取消和槽轮换截断问题均已修复。槽轮换已在真实 Agent 和 mTLS 隧道上复验。音频转录仍会在批量槽忙时返回 429。详见 [Studio](service/aiServeWeaveStudio/STATUS.md#编排验收2026-11-30)、[Gateway](service/aiServeWeaveGateway/STATUS.md#tunnelserver-的四条约束)、[隧道说明](service/aiServeWeaveAgent/tunnel/README.md) 和 [运行时说明](common/runtime/README.md)。

ComfyUI 与火山方舟的后续验收范围见 [12 月 3 日记录](#studio-真实环境验收2026-12-03)。待验收项包括真实对话模型，S3 云服务和 WebDAV 的运行中部署，nginx 与 Cloudflare，多节点与多副本，Safari 与 Firefox，以及 Console 的方舟设置和视频任务页。

## Studio 编排「视频生成」节点（火山方舟，2026-11-28）

视频节点、方舟 Key 设置和任务管理已交付。默认测试、Studio 与 Console 的检查和构建通过，迁移在 MySQL 9.7 执行，PostgreSQL 18 单独验证了 `base/0023`。编排节点的浏览器验证见 11 月 30 日记录，Studio 的真实方舟验收见 [12 月 3 日记录](#studio-真实环境验收2026-12-03)。Console 页面仍待验收。

先升级控制面，再升级 Gateway，最后升级 Studio 与 Console。生成结果需要部署存储或租户自有存储。执行中的方舟任务无法取消，Gateway 重启后也不会接回轮询。详见 [部署说明](deploy/README.md#火山方舟视频生成)、[Gateway](service/aiServeWeaveGateway/STATUS.md#studio-视频生成节点2026-11-28) 和 [Console](service/aiServeWeaveConsole/STATUS.md#火山方舟-key-与视频任务2026-11-28)。

## 文件登记表 files（2026-11-27）

对象存储的产物和输入文件已改为按登记表清理。默认测试通过，临时 MySQL、PostgreSQL 与 Cloudflare R2 的进程内验证通过，运行中的容器尚未验收。先迁移控制面（`base/0022`、`jobs/0008`），再升级 Gateway。升级前未登记的 Studio 文件与租户存储文件不会自动清理，部署存储中的旧 job 产物仍按原规则清理。详见 [控制面](service/aiServeWeaveControlPlane/STATUS.md#文件登记表-files2026-11-27) 和 [Gateway](service/aiServeWeaveGateway/STATUS.md#文件登记表-files2026-11-27)。

## 租户自有对象存储（2026-11-27）

租户可配置 S3 或 WebDAV，功能默认关闭。默认测试和临时数据库用例通过，Cloudflare R2 写入、下载和清理已在进程内验证，WebDAV 已验证连通性探测。运行中的部署及 Console 与真实控制面的浏览器联调尚未验收。先升级控制面，再升级 Gateway 与 Console。更换或删除存储配置时，旧文件留在原存储。详见 [部署说明](deploy/README.md#对象存储)、[Gateway](service/aiServeWeaveGateway/STATUS.md#租户自有对象存储2026-11-27) 和 [Console](service/aiServeWeaveConsole/STATUS.md#租户自有对象存储2026-11-27)。

## Studio 编排的文件输入、保留期清理与 OpenAPI（2026-11-27）

编排支持图片与文件输入、重跑复用和 ComfyUI 模板文件上传。`/studio/v1` 已录入 OpenAPI，文件保留期现由登记表清理。默认测试通过，浏览器验证见 11 月 30 日记录。先升级控制面，再升级 Gateway 与 Studio。已有 nginx 部署需同步上传路径的 200 MiB 限制与缓冲配置。详见 [Gateway](service/aiServeWeaveGateway/STATUS.md#studio-编排的文件输入保留期清理与-openapi2026-11-27) 和 [Studio](service/aiServeWeaveStudio/STATUS.md#编排的图片与文件输入2026-11-27)。

## Studio 编排第二期节点（2026-11-27）

图像生成与 ComfyUI 模板节点已交付，支持查看和下载产物。默认测试通过，浏览器验证见 11 月 30 日记录。推理生图模型需要可用的对象存储。详见 [Gateway 的节点说明](service/aiServeWeaveGateway/STATUS.md#studio-编排的产物节点2026-11-27)。

## CLI 订阅额度调度优化（2026-11-26）

Gateway 按剩余额度与重置时间调度 Claude Code 和 Codex 账户，Agent 在临近上限时加快刷新。默认测试通过，新逻辑由临时用例验证，默认测试套件尚未覆盖。真实账户接近耗尽或临近重置的场景尚未验收。两侧可独立升级。详见 [Gateway](service/aiServeWeaveGateway/STATUS.md#按订阅额度主动降级) 和 [Agent](service/aiServeWeaveAgent/README.md#本地-cli-账户额度)。

## Studio 编排（2026-11-26）

画布编辑、版本保存、执行、实时事件和运行记录已交付。默认测试通过，数据库与浏览器验证见 11 月 30 日记录。先迁移并升级控制面（`studio/0004`–`0007`），再升级 Gateway。详见 [Gateway](service/aiServeWeaveGateway/STATUS.md#studio-编排与运行2026-11-26) 和 [控制面](service/aiServeWeaveControlPlane/STATUS.md#studio-编排存储2026-11-25)。

## 购买与赠送美元、注册赠送入库（2026-11-24）

余额已区分购买与赠送美元，注册赠送由运维配置。默认测试和 Console 浏览器专项通过，`billing/0016` 的实库用例与真实控制面、Console 的端到端联调尚未验收。先迁移并升级控制面，再升级 Console。已有余额全部计为购买美元，回退需恢复迁移前备份。详见 [计价说明](docs/billing-token-pricing.md#购买美元与赠送美元) 和 [Console](service/aiServeWeaveConsole/STATUS.md#购买与赠送美元注册赠送设置2026-11-24)。

## Studio 对话（2026-11-16）

会话鉴权、流式对话、重新生成和历史管理已交付。默认测试、MySQL 与 PostgreSQL 存储用例以及桩上游浏览器验证通过，真实模型全链路尚未验收。服务端停止接口和自动生成标题尚未交付；附件发送与编辑后重发见上文 2026-12-10。详见 [Studio](service/aiServeWeaveStudio/STATUS.md#对话2026-11-16) 和 [Gateway](service/aiServeWeaveGateway/STATUS.md#studio-api-与会话鉴权2026-11-16)。

## 按 token 计价：官方价 × 倍率（2026-11-16）

美元按基础价、模型倍率与方案系数计价。默认测试、两种数据库的 live 用例和 Console 计费专项通过。真实计价全链路、CLI 实际缓存字段、上游价目表同步和生产规模索引耗时尚未验收。

先升级控制面与 Console，再升级 Gateway，最后升级 Agent。PostgreSQL 的 `usage_records/0006` 建索引期间会阻塞用量写入。Claude CLI 桥接开始计入缓存用量，回退控制面需恢复备份。详见 [按 token 计价](docs/billing-token-pricing.md#升级)。

## 用量按用户与 API Key 归属（2026-11-15）

用量已支持按用户和 API Key 查看。默认测试和两种数据库的 live 用例通过，真实环境的推送到展示链路尚未验收。先升级控制面，再升级 Gateway，历史用量显示为「未归属」。详见 [控制面用量账本](service/aiServeWeaveControlPlane/STATUS.md#用量账本statusmd-的-p2)。

## 增长表按时间分区（2026-11-14）

控制面五张增长表已按时间分区。默认测试、MySQL 9.7 与 PostgreSQL 16 的 live 用例及备份恢复演练通过。生产规模迁移耗时、真实多副本维护及长期清理尚未验收。迁移期间相关表不可写，回退需恢复备份。首轮清理会按保留期删除过期分区，需要长期留存时须在升级前调整配置。详见 [数据库升级与恢复](deploy/database-recovery.md#按时间分区base-0017--request_logs-0004--usage_records-0002--metrics_history-0002--response_turns-0002)。

## Gateway Redis 队列与 Agent 整机准入（2026-11-14）

工作流和对话支持跨副本排队，Agent 支持实时负载上报与整机准入。默认测试、竞态检查和 Redis 7 的 live 用例通过。Gateway 配置 Redis 时默认开启对话队列，最长等待 20 秒。工作流队列按需开启。真实多副本部署、真实 ComfyUI 的排队与崩溃恢复、负载阈值校准和 Windows 实机采样尚未验收。节点已接单但绑定未写入的孤儿运行仍缺对账。详见 [工作流队列](service/aiServeWeaveGateway/STATUS.md#工作流-job-的持久队列asynq2026-11-14)、[对话队列](service/aiServeWeaveGateway/STATUS.md#对话请求的全集群等待队列redis2026-11-14) 和 [Agent](service/aiServeWeaveAgent/README.md#整机准入与负载上报)。

## 商户订单删除（2026-11-13）

订单可从商户列表隐藏，付款、发货、退款和运维历史仍使用原订单。默认测试和 Console 浏览器回归通过，实库迁移、真实付款与生产部署尚未验收。详见 [商户订单删除](docs/billing-orders.md)。

## 易支付（EZFP）人民币收款（2026-11-12）

人民币结账与退款已接入。默认测试、实库迁移、模拟支付联调和 Console 浏览器专项通过。真实商户号的微信跳转、退款幂等和通知重投尚未验收。详见 [易支付说明](docs/billing-ezfp.md)。

## 公开首页与法律条款（2026-11-12）

公开首页与条款页已交付，Console 检查与本机浏览器验证通过。营运方信息仍待配置，条款尚未审阅，正式部署和 Antom 审核尚未完成。详见 [Console README](service/aiServeWeaveConsole/README.md#公开首页与法律条款)。

## 支付宝（一人付）美元兑换（2026-11-11）

美元兑换已交付，默认测试、实库用例与 Console 浏览器专项通过。真实套餐查询、购买、核销与部署尚未验收。详见 [支付宝说明](docs/billing-alipay.md)。

## 账号预售（2026-11-11）

已支持 Dodo 与支付宝额度付款后由运维分配账号。默认测试和 Console 浏览器专项通过，Dodo 预售路径的实库用例通过。支付宝预售路径的实库用例、真实支付与 CLI 账号发货尚未验收。详见 [账号预售](docs/billing-accounts.md#账号预售)。

## 账号包月改为法币标价（2026-11-11）

账号包月已支持法币在线购买和续费。默认测试、MySQL 迁移及交易用例、Console 浏览器专项通过，PostgreSQL live 用例、真实付款和生产部署尚未验收。迁移会下架现有商品并清零价格，已售期限保留。详见 [账号包月说明](docs/billing-accounts.md)。

## Agent 按租户合租（2026-12-13）

机群页可为单台平台 Agent 选择多个租户，按用户名、邮箱和租户 ID 核对。沿用专属节点策略，审批保留名单。控制面授权测试和 Console 本机模拟接口浏览器测试通过，尚未做生产验收。详见 [Agent 共享设置](docs/agent-sharing.md)。

## Agent 默认不共享与运维控制（2026-11-09）

平台注册节点默认关闭共享，运维可在机群页控制。默认测试、MySQL 迁移与本地真实登录验证通过。PostgreSQL live 用例、生产升级和真实 CLI 联调尚未验收。独享包月的授权已通过逻辑测试和真实隧道加模拟后端验证，两种真实 CLI 账号的售卖联调仍待验收。详见 [Agent 共享设置](docs/agent-sharing.md) 和 [账号包月说明](docs/billing-accounts.md)。
