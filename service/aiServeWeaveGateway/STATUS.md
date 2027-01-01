# aiserveweave-gateway

## 百炼的 HappyWan 与万相 3.0 视频模型（2027-01-01）

- Studio 视频可在节点上使用 `happywan*` 与 `wan3.0-video*`。旧 Gateway 不认识它们，不会列出。
- `GET /studio/v1/video-models` 的 `profile` 新增 `auto_duration`、`last_frame_alone`、`frames_exclusive`、`references_optional`、`max_reference_images`、`max_reference_videos` 与 `audio_optional`，含义见 [openapi.yaml](openapi.yaml)。万相 2.7 的 `profile` 不变。
- 百炼在任务运行后才拒绝参数或链接文件时，运行以 `invalid_input` 失败，不再是 `video_generation_failed`。

须先于 Agent 与 Studio 升级。代码已交付，默认测试与竞态检查通过。未部署，真实 Key 待验收。

## 阿里云百炼的图像、视频与重排（2027-01-01）

- **自有账号优先。** 租户自有节点上的 `qwen` 能提供某个模型时，只用自有节点，失败也不转到平台节点。自有节点离线时按平台模型处理。规则只用于 `qwen`。
- **图像**：派发失败不换节点重试，以免重复付费。图像生成后即记账，端点 `image_generation`。
- **视频**：Studio 的视频模型由节点提供时在该节点运行，否则仍走火山方舟。一次运行固定在提交它的节点，每 15 秒查询一次，成功后按计费秒数记账并转存到对象存储。不支持的参数在创建任务前以 `invalid_input` 拒绝。
- **重排**：后端上报用量时记账，端点 `rerank`。自建后端不上报，仍不记账。
- **接口**：`GET /studio/v1/video-models` 合并两个来源，每个模型带 `source`、`unit`、按分辨率的单价 `second_micro_per_m` 与支持的参数 `profile`。`GET /studio/v1/image-models` 的每个模型带 `billed` 与 `image_micro_per_m`，顶层 `billed` 不再恒为 `false`。
- **隧道**：`WorkflowStatus` 与 `RerankResponse` 新增 `usage`，旧 Agent 不发送，不受影响。

先升级控制面，再升级 Gateway，最后升级 Agent。代码已交付，默认测试、竞态检查与模拟百炼的端到端测试通过。未部署，真实 Key 待验收。

## 隧道传输优化（2026-12-30）

- **对话请求只传增量。** 同一调用方在同一节点上的后续轮次只发送差异。Gateway 只保存内容哈希（最多 32 MB），不保存原文。Agent 已不持有所引用的请求时自动整份重发。默认开启，`-tunnel-request-delta=false` 关闭。
- **重连后立即清掉旧槽。** 节点重连时告知哪条链路已停用。空闲旧槽关闭，未送达的请求在新槽上重发，已被接受的请求继续等待。此前派到失效连接的请求要等 keepalive 超时。
- **刚重连的节点最多等 15 秒首批槽**，不再立即返回 `node has no idle slot`。
- **日志。** `tunnel dispatch completed` 增加 `payload_bytes`、`wire_bytes`、`payload_encoding`。`resending a request dropped by a retiring slot` 改为 `resending a request the node did not run`，带 `reason`（`slot_retired` 或 `payload_base_missing`）。

前三项需要 Agent 同时升级，顺序不限，旧 Agent 行为不变。Agent 会在内存中保留近期请求，公开的「数据安全」页已同步说明。机制见[隧道 README](../aiServeWeaveAgent/tunnel/README.md#对话请求只传增量)。代码已交付，默认测试、`tunnelserver` 竞态检查和新旧版本混跑通过。未部署，真实跨境链路待验收。

## Studio 对话的思考强度（2026-12-29）

- `POST /studio/v1/conversations/{id}/messages` 接受可选的 `reasoning_effort`，取值与 Chat Completions 相同，格式错误在写入消息前返回 400。它只作用于本轮，不存入对话。
- 带思考强度的发送被 Chat 入口以 400 拒绝且历史没有图片时，错误码为 `generation_unsupported`。
- Claude 订阅的 Chat、Responses 与 Gemini 入口：调用方开启思考而没给输出上限时，`max_tokens` 取思考预算加 4096，与托管 Anthropic 一致。此前固定 4096，`high` 及以上几乎不给正文留空间。显式上限不变。

默认测试通过，一次性用例（已删）覆盖取值、重新生成、非法值不写入、错误码与输出上限。未部署，真实上游待验收。

## 桥接接受工具变化后的历史（2026-12-29）

DeepSeek Harness 会在会话中途增减工具。此前只要历史里有一次调用的工具不在本次 `tools` 中，第三方 Messages 请求就在选路时返回 400 `native_content`，同一会话之后每次重试都会失败。现在：

- **历史工具调用**不要求在本次声明，请求不带 `tools` 时也可以。桥接把历史渲染为文本，不需要工具定义。模型本轮发起的调用仍只能使用已声明的工具。
- **`system` 轮次**按整形规则判断，接受 `tool_addition` 与 `tool_removal`。内联定义的工具与 `tools` 中的工具适用同样的限制。
- **拒绝原因**细分，见 [README](README.md#claude-cli-订阅的执行路径)。

工具回合进行中改变工具列表时，由新版 Agent 用当前列表[重开 CLI 恢复](../aiServeWeaveAgent/claudecode/README.md#生命周期与限额)。

需先升级 Agent，再升级 Gateway。旧 Agent 仍会以 400 拒绝未声明的历史工具。临时测试经真实 mTLS 隧道和模拟 CLI 覆盖 JSON 与 SSE，旧代码均返回上述 400，新代码均成功。未部署，真实 Harness 会话待验收。

## 槽退役时重发请求（2026-12-29）

Agent 会半关闭到龄或多余的空闲槽。Gateway 得知之前派发到该槽的请求会被 Agent 丢弃，慢链路上的大请求在途可达数十秒，更容易遇到。`tunnelserver` 现在区分两种结束：

- **流正常结束，且该请求没有收到过任何帧**：请求一定没有执行。在同一节点等一个新槽（最多 15s）后重发，最多 3 次。带流式请求体的操作不重放，错误带 `runtime.ErrNotDelivered`，由调度器决定是否改派。
- **其他断开**：结果未知，规则不变，订阅 Claude 不重试。

临时测试用真实 Agent 槽池经 40 ms 延迟代理复现：120 个请求中旧实现丢失 21 个，新实现丢失 0 个，没有重复执行。未部署，尚未在真实跨境链路验收。

## 多 Agent 协作（2026-12-29，代码已交付，未部署，真实上游待验收）

`-studio-collab`（默认关闭，须同时开启 `-studio`）提供 `/studio/v1/collab/*`，见 [OpenAPI](openapi.yaml) 与[使用说明](../../docs/agent-collaboration.md)。

- **调度**（`httpapi/collabrunner.go`）：任一副本可认领其节点可达的回合。租约 60 秒，每 10 秒续租。已开始的回合中断后不重跑，未开始的交回重排。每副本至多 16 个并发回合。模型与节点权限、租户并发、计费走现有路径，用量端点为 `studio_collab`。
- **接口**（`httpapi/studio_collab.go`）：观察流不计入租户并发，每用户每副本至多 20 条，10 分钟后由页面重连。实时文本只在运行该回合的副本上可见，其余内容任何副本都有。
- **文件**：`biz_type=collab_room`，部署存储按 `-studio-artifact-retention` 清理。需要对象存储。
- **清理**：每分钟清除已删除房间在可达节点上的工作区。
- **指标**：`gateway_studio_collab_turns_total{status}`。

[验收状态](../../docs/agent-collaboration.md#验收状态)。

## Claude Code VS Code 回流保护（2026-12-28）

[回流保护](README.md#claude-code-vs-code-验证) 已覆盖模型列表、路由候选和离线等待。使用本机 mTLS 隧道与官方扩展的离线回显，验证了两个入口的 JSON、SSE 和带回流头的请求。尚未部署或验证线上反向代理。

## OpenAI 图片（2026-12-27）

沿用图像调度和产物存储，按实际后端发布高级编辑选项和上游计费提示。OpenAI 生图派发失败不再换节点重放。本地模拟上游和定向竞态测试通过。未部署或使用真实 Key 验收。[OpenAI 图片配置与验收](../../docs/studio-openai-images.md)。

## Claude 5.6 兼容（2026-12-25）

[Claude 5.6](README.md#claude-56) 按实际模型保留思考档位，支持纯 5.6 路由的 Messages 档位后缀。订阅桥接需要配套新版 Agent。HTTP、调度、端到端默认测试及调度竞态检查通过。已用模拟 CLI 验证别名、JSON、SSE、签名和工具历史。未部署，真实上游待验收。

## 客户端工具注册与动态发现（2026-12-21）

多来源工具声明按身份去重。[客户端工具搜索](../../common/clienttools/README.md#客户端工具搜索) 支持 JSON、SSE 和租户内的历史续接。默认回归通过。本机双 Gateway 使用模拟 Antigravity 和内存持久化客户端验证完整历史、跨副本续接和租户隔离。真实 Codex 模型通过三轮工具搜索验证。未部署，生产控制面和真实 Antigravity 待验收。

## 客户端工具兼容层（2026-12-20）

[Responses](README.md#codex-与-responses-请求地址) 的工具声明、指定工具和历史调用共用命名空间规则，回调身份冲突时返回 400。默认测试通过。本机双 Gateway 与模拟 Antigravity 验证了 JSON、SSE 和跨实例结果续接。真实 Codex 客户端经本机隧道读取临时文件通过。本次改动尚未部署。

## Responses 缓存用量（2026-12-19）

[Responses 缓存用量](README.md#responses-缓存用量) 已补齐普通响应和流式终态的 `input_tokens_details.cached_tokens`。模拟节点上报缓存读取后，本机 VS Code 扩展随附的 Codex 客户端从读到 0 恢复为上报值。只需升级 Gateway，未更改缓存策略和计费。尚未部署到报障环境。

## Codex CLI 思考摘要（2026-12-19）

Gateway 根据实际调度的后端输出[思考摘要](README.md#codex-cli-思考摘要)。此前 Codex CLI 的摘要被放进 `reasoning_text`，客户端只收到 `item/reasoning/textDelta`，完成项摘要为空。

本地使用 VS Code 扩展附带的 Codex 0.179.0-alpha.5.1、Gateway 和模拟节点复现。修复后 `item/reasoning/summaryTextDelta` 和完成项均收到预期摘要。已覆盖普通响应、SSE、工具切换、空摘要、其他后端、流中断与并发。只需升级 Gateway，尚未部署或验证真实上游与 VS Code 界面。

## Codex 会话摘要（2026-12-19）

已验证的租户、密钥标识与显式会话头共同生成摘要，仅随 Codex Chat 和 ChatStream 的隧道请求传递。没有显式会话头时仅绑定调用方身份，不能复用已完成的普通对话。见 [接入说明](README.md#codex-与-responses-请求地址)。

Gateway 主包、HTTP、隧道和端到端测试通过。mTLS 测试验证相同对话可续接，切换租户、密钥或会话均不复用。普通多轮复用需要同时更新 Agent 和 Gateway，无数据库变更。尚未部署。

## Responses 工具结果缺少 call_id（2026-12-19）

两个 Responses 入口均支持[无关联结果与唯一配对](README.md#codex-与-responses-请求地址)。含非空用户消息的完整历史中，助手消息和已配对的调用不再阻止忽略额外的无 ID 结果。各组独立配对。仍有未完成调用、结果归属不明或依赖存储历史才能判断时，返回 400，运维日志记录计数与拒绝原因。仅更新 Gateway，无配置变更。

Gateway 全包测试、httpapi 的 Responses 定向竞态测试和文档本地化测试通过。临时用例以合成输入复现 400，覆盖 JSON、SSE、并行乱序、歧义、空输入、日志及存储续接边界。本机 VS Code 插件随附的 Codex 在空目录首轮发送“你好”未产生无 ID 结果。第二轮在测试代理中附加无 ID 结果，两轮通过模拟节点均返回 200。尚未取得报障客户端的实际请求结构，本次扩展尚未部署或在该客户端验收。

## Responses 根路径别名（2026-12-19）

Gateway 在观测和鉴权前将 `/responses` 统一为 `/v1/responses`，由现有 POST 路由处理。只需更新 Gateway，无需调整配置。Gateway 全包测试、httpapi 定向竞态测试及文档本地化测试通过。临时用例通过模拟节点验证两个入口的 JSON 与 SSE 回复、日志、指标和共享限流额度，并覆盖鉴权失败、余额不足和上下文取消。尚未部署或在生产环境用 CC Switch 验收。

## Claude Code Agent 用量（2026-12-17）

Messages 会话亲和按会话稳定选择同优先级加权目标。原生请求可用首轮用户输入摘要回退，显式会话 ID 优先。Claude Code Agent 用量可带前缀诊断，升级前先更新控制面。见[配置和升级说明](../../docs/claude-agent-usage.md)。

## Claude Code 安全检查回退（2026-12-17）

仅更新 Gateway。可用 API 节点满足原生 Messages 和协议头要求、仅缺服务端安全检查时，返回点名 `safeguards` 的 400 供客户端回退。Gateway 默认测试通过。本机 Claude Code 2.1.346 对本地 Gateway 和模拟节点的测试观察到带策略的 400 和后续不带策略的 200。未部署此修复，未验证生产 VS Code 或真实上游。

## Claude Code Agent API 安全策略（2026-12-17）

[Gateway](README.md#claude-cli-订阅的执行路径) 按同一候选的策略和扩展协议头能力选路，兼容旧订阅节点。无合适节点时返回所需能力并记录 `required_capabilities`。Agent 和 Gateway 默认测试通过。本机 Claude Code CLI 配合模拟 HTTPS 上游的隧道测试通过，覆盖 SSE 与聚合 JSON。未部署，未验证真实上游。

## 公开模型 ID 与响应过滤（2026-12-16）

Chat 响应及流式分块恢复公开 ID。隧道向 Claude Code Agent 传递公开 ID，输出上限警告移除后端名称。本地回归及本机 CLI 配合模拟上游的隧道测试通过。未部署，未验证真实上游。

## Codex、Antigravity 与 Gemini CLI（2026-12-16）

[派发规则](README.md#codexantigravity-与-gemini-cli-派发) 防止 CLI 在途断线、限流和过载后重放。新请求跳过冷却节点。Antigravity 的工具结果按运行时类型续接。本地默认回归和模拟隧道测试通过。未部署，真实账户待验收。

## Claude 原生 Messages（2026-12-16）

[订阅原生回合日志](README.md#原生回合日志)支持短时会话标签、首个有效内容耗时和可核验的缓存用量。订阅过载停止派发，SSE 只在隧道成功结束后发出 `message_stop`。Gateway 全包测试通过，覆盖响应头前、心跳后、内容输出后及结束帧后的失败。未部署，未验证生产订阅。

## Claude 桥接与限流（2026-12-16）

订阅 Claude 限流后停止本次派发。工具续接只向原节点发送，限流时按投递回执处理租约。新会话排序参考可选的 CLI 容量心跳。Gateway 全包回归通过，模拟节点覆盖新旧回执、过期混合续接、容量信号与冷却。生产未验收。见[排查说明](README.md#claude-code-订阅工具调用)。

## Claude 订阅客户端选路（2026-12-16）

[Messages 选路](README.md#claude-cli-订阅的执行路径) 要求官方 UA 与专用会话 UUID 同时有效才允许订阅原生路径。第三方只走兼容桥接，支持延迟加载工具，桥接无法表达的请求可由获授权的其他 Messages 后端处理。仅需升级 Gateway。默认测试覆盖客户端识别、混合后端、工具兼容、Redis 缺失、官方原生路径与跨副本工具续接。原版 Claude Code 2.1.348 连接本机 Gateway 和模拟 Agent 时命中原生路径，隧道与 Gateway 日志中均未发现客户端会话 UUID。模拟 CLI 已验证会话与父子 Agent 标识隔离。未部署，真实订阅和 Harness 待验收。

## 控制流退出清理（2026-12-15）

控制会话因心跳应答失败等原因提前返回时，解除接收协程向已无人读取的队列发送帧时的阻塞。已通过回包失败单测及本机断网、重连和推理阻塞测试。未部署。

## Harness 与其他客户端统一选路（2026-12-15）

[选路规则](README.md#deepseek-harness-与其他客户端) 已通过模拟隧道测试，覆盖订阅单独可用、仅 API、混合后端、标题、流式工具调用、Chat、Responses、计数和未知模型。旧工具会话即使缺少运行时类型或类型已过期，也会根据当前订阅节点过滤客户端元数据与扩展头。生产尚未验收。

## Messages 节点不可用日志（2026-12-15）

原生 Messages 无可用节点时增加 `stage=gateway_schedule` 和 `code=node_unavailable`。能力等待与 Chat 兼容路径的派发错误也记录请求编号和模型。已通过模拟无节点的 503、404 响应和脱敏测试，未部署此日志变更。见[订阅请求排查](README.md#claude-code-订阅请求排查)。

## 对话违规检查（2026-12-15）

[默认策略](README.md#对话违规检查)使用 go-swd 和 Expr。覆盖 Messages、Chat、Responses 和 Gemini，使用空配置启动时默认拦截。模拟 Agent 测试确认拒绝发生在隧道派发前。修正启动时空控制面校验器覆盖静态鉴权的问题。已在回环地址启动 Gateway 二进制，验证无 YAML 和部分配置时错误密钥返回 401，正确密钥的违规请求返回 403。Gateway 离线测试、针对性竞态测试和临时 Redis 跨副本计数、过期设置验证通过。未在生产环境验收，不能覆盖所有上游政策或推断实际训练用途。

Messages 在同一请求内复用路由字段、审核提取的纯文本和末轮工具结果 ID。单个文本片段直接复用，多个片段按总长度一次分配。模型后缀改写、原生扩展和隐私校验仍按需处理原始文档。未增加跨请求缓存。已在本机用模拟 Agent 对照验证。可用 `go test ./service/aiServeWeaveGateway/httpapi -run '^$' -bench '^BenchmarkAnthropicInput$' -benchmem` 单独测量输入解码和文本提取。

## Claude Code 客户端隐私（2026-12-15）

选择 `kind: claude` 后，Gateway 在创建隧道请求前过滤客户端身份、IP、时区、定位和扩展请求头。原生 Messages 测试覆盖隧道载荷、嵌套代理及语言字段、缓存和模型名改写前的重复键检查，以及其他上游的兼容性。Gateway 离线测试通过，未部署至生产环境。先升级 Agent，再升级 Gateway。见[客户端隐私说明](README.md#claude-code-客户端隐私)。

## Claude Code 订阅工具调用（2026-12-15）

Chat、Responses、Gemini 共用 Messages 事件解析和工具参数分片转换，修复带空格的空对象与后续分片拼接错误。Gemini 流式转换拒绝把截断参数当成空对象。HTTP API 包、Gateway 离线端到端及针对性竞态测试通过。尚未部署或进行真实订阅验收。详见[工具调用说明](README.md#claude-code-订阅工具调用)。

## Claude 订阅隧道断线（2026-12-15）

已对 `kind: claude` 停止在途请求断线换节点。离线测试模拟三个候选收到完整请求后立即断线，订阅 Claude 只派发一次，普通 Anthropic API 仍按原规则共派发两次。未部署生产节点。

## Claude Code Agent（2026-12-14）

Agent 默认内置 PDFium WebAssembly、Excelize 与 Office 内容提取，无需安装外部文档转换软件。已在 macOS 上用两个 PDF（含三页扫描件）和 DOC、DOCX、XLS、XLSX、PPT、PPTX 文件经本机 Gateway、mTLS 与真实 Claude Code 容器验证模拟上游收到的文字和图片。未用真实 DeepSeek 复验这些文档，未部署到生产节点。

API 版默认并发 8，支持主会话文本增量、内联图片和文档、无状态原生 Messages 及调用方自定义工具。本机通过真实 Docker、Gateway、mTLS 与模拟 HTTPS 上游验证了提前收到首段文本、PNG 和文本文件输入、工具参数分片与结果续接。

本机经 Gateway、mTLS 和真实 DeepSeek Flash 验收，公开模型 ID 为 `7x-ops-Flash`。容器识别了 PNG 左右两侧的颜色和文本附件中的校验码，长答复收到 409 个文本增量，首段早于上游结束。Chat 和原生 Messages 完成了自定义工具调用与结果续接，Responses 收到了函数参数增量及完成事件。该次付费验收未包含内置 PDF 和 Office 解析。

并发验收使用原生 Messages。无排队的测试隧道初始只有 2 个空闲槽，首次同时发起 8 个请求时 6 个收到 Gateway 429。将测试隧道调整到 Gateway 的 2–8 槽配置后，间隔 25 ms 发起的 8 个请求全部成功。启用临时 Redis 对话队列后，8 个同时发起的请求也全部成功。两次复测都观察到 8 个上游请求同时在途。

[容器运行时](../aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md) 使用已有 Chat 隧道，输出上限沿用 CLI 兼容提示。新增可选真实 DeepSeek 联调测试，已在本机通过。

## Claude CLI 重试计量（2026-12-12）

可选计时字段支持统计 CLI 重试事件和计划延迟。已用模拟 CLI 经真实回环 mTLS 验证失败回合的计时、400/413 错误传递和流式请求首事件前拒绝。未用线上节点验收。见[重试指标](README.md#claude-cli-重试指标)。

## 租户并发等待与对话队列（2026-12-12）

已实现[租户入口短时等待](README.md#并发与排队)，内存与 Redis 共用等待逻辑。使用临时 Redis 和模拟 Agent 验证了 8 个运行中的 Messages 请求、8 个进入对话调度队列的请求和 1 个在租户入口等待的请求，释放名额后全部成功。未使用生产流量验收。

## Claude Code 停用状态（2026-12-12）

调度器排除明确上报 `restricted` 的 Claude 运行时。已有隧道状态字段可承载此值。测试覆盖同节点其他账号、已有续接以及解除后的重新调度，生产未验收。见[调度说明](README.md#claude-code-账号停用)。

## Gemini Nano Banana 3（2026-12-12，代码已交付，未连接真实付费上游）

图像 API 与编排支持基础生成和参考图。Studio 专用生成请求支持蒙版及多文件输出，并提供个人图片工程、版本与素材接口。详见 [OpenAPI](openapi.yaml)。 [配置与验收说明](../../docs/studio-nano-banana-3.md)。

## Claude 提示词缓存设置（2026-12-10）

不带 `safeguards` 的 Claude 原生 `POST /v1/messages` 根据租户鉴权结果统一已有 `ephemeral` 缓存断点的时长。选择 `1h` 时，无断点的请求采用顶层自动缓存。默认 `5m` 时，无断点的请求照常转发。带 `safeguards` 的请求与其他候选保留各自的请求和计费行为。旧控制面未下发此字段时沿用客户端配置。应用该设置后的请求仍受 32 MiB 的 Claude 派发上限；能使用原始请求的其他候选仍可服务。Claude 实际上报的 1 小时写入进入 2 倍计价，缓存命中仍按读取收费。真实上游待验收。

数据面。对外终结 OpenAI 兼容 API（含图像生成）、Anthropic Messages v1（文本、图片、文档与调用方工具）、Ollama 原生推理 API（纯推理端点）、Gemini 原生 API（genai 协议）、音频转录/翻译、Rerank 与工作流 Job API，对内通过隧道把请求派给节点。

**当前进度：隧道服务端、调度器、各协议前门、工作流 Job 全链路（提交、状态、事件流、取消、产物列举与下载、对象存储）、控制面路由与模板同步、Job 旁路持久化与恢复、Registry 名册订阅、指标导出、只读运维清单，以及模型拉取与 ComfyUI Managed 的触发端点均已落地。** 这个二进制现在能接住 Agent、知道每个节点能服务什么、把 HTTP 请求路由过去，自己的副本身份会同步给 Registry 维护的名册，并在 `-metrics-addr` 上导出 Prometheus 文本格式的指标。

| 目录 | 状态 | 内容 |
| --- | --- | --- |
| `tunnelserver/` | 已实现 | 隧道终结：mTLS 认证、节点表、槽池、共享 Operation 的分发、`NodeRuntime` |
| `routing/` | 已实现 | 逻辑模型到部署的映射：别名、节点选择器、优先级与权重；共享 `common/modelroute` 契约，调度器按不可变快照热切换 |
| `routesync/` | 已实现 | 控制面版本的有界拉取、校验、持久化最近有效快照与生效状态（P02） |
| `scheduler/` | 已实现 | 按模型与能力从节点表选节点，处理背压与重试语义，读 Agent 上报的健康状态并维护每候选的熔断器；工作流按 runtime 层能力选节点，见 `workflow.go` |
| `httpapi/` | 已实现 | `GET /v1/models`、`POST /v1/chat/completions`（含 SSE）、`POST /v1/embeddings`、`POST /v1/responses`（含 SSE）、`POST /v1/images/generations`（P2，ComfyUI 模板或节点发布的图像模型，见「图像生成」）、`POST /v1/images/edits`（图像模型带参考图生图，见「图像生成」）、`POST /v1/messages`（P2，Anthropic Messages v1，见「Anthropic Messages」）、`POST /api/chat`/`POST /api/generate`/`POST /api/embeddings`（P2，Ollama 原生 API，纯推理端点，见「Ollama 原生 API」）、`POST /v1beta/models/{model}:generateContent`/`:streamGenerateContent`/`:embedContent`/`:batchEmbedContents`/`:countTokens` 与 `GET /v1beta/models`（Gemini 原生 API，见「Gemini 原生 API」）、`POST /v1/audio/transcriptions`/`POST /v1/audio/translations`（P2，见「音频转录与翻译」）、`POST /v1/rerank`（P2，见「Rerank」）、`POST /v1/workflows/{workflow_id}/runs`、`GET /v1/jobs/{job_id}`、`GET /v1/jobs/{job_id}/events`（SSE）、`POST /v1/jobs/{job_id}/cancel`、`GET /v1/jobs/{job_id}/artifacts`、`GET /v1/artifacts/{artifact_id}`；鉴权见下面「API Key 鉴权」，工作流见「工作流 Job」 |
| `workflow/` | 已实现 | 管理员注册的 ComfyUI 工作流模板目录：文件或控制面来源（P03）、声明式输入/输出/依赖、绑定与校验；`Handle` 原子持有当前生效目录 |
| `workflowsync/` | 已实现 | 控制面版本的有界拉取、逐模板校验、持久化最近有效整包与生效状态（P03） |
| `ratelimit/` | 已实现 | 租户配额执行：连续补充的令牌桶，`Memory`（副本内）与 `Redis`（集群级）两个实现 |
| `registryclient/` | 已实现 | 向 Registry 的 `GatewayDirectory` 报到，把收到的名册转发给 `tunnelserver.Server.SetRoster` |
| `controlplaneclient/` | 已实现 | `Verifier` 对着控制面校验 API Key，进程内缓存，发出的是哈希而不是调用方的 key；`JobsClient`（STATUS.md 的 J04）是控制面 Job 持久化内部 API 的客户端，与 `Verifier` 刻意分开——它不缓存、不重试；`GatewayPersister` 把它同时适配成 `httpapi.JobPersistClient`（J05，写入）与 `httpapi.JobRecoveryClient`（J06，重启后按路由绑定读回非终态 job），分别接入 `httpapi/jobpersist.go` 与 `httpapi/jobrecover.go` 的两个后台循环 |
| `adminapi/` | 已实现 | `-admin-addr` 上只读的运维端点：机群清单、路由与工作流目录及其生效状态、按租户的 job 列表、ComfyUI Managed 自定义节点对账，供控制面聚合；不接受写操作，见「运维清单监听器」 |
| `modelpullapi/` | 已实现 | 按名字触发节点本地模型拉取并读回状态（P2 模型分发子任务二）；独立监听器与 token，见「模型拉取触发」 |
| `comfyuimanagedapi/` | 已实现 | 对节点本地声明的唯一 Managed ComfyUI 实例触发 start/stop/restart 与按名字安装自定义节点，读回容器状态（P2 ComfyUI Managed 子任务二、四）；见「ComfyUI Managed 触发」 |
| `messagesession/` | 已实现 | 经共享 `-redis-addr` 跨副本协调调用方工具续接，供 Claude Code 原生 Messages 使用；见「Claude Code 原生 Messages」 |
| `jobqueue/` | 已实现（2026-11-14） | 工作流提交与 ComfyUI 图像生成的持久全集群队列：Redis 状态记录（意图标记、绑定、名次）+ asynq 至少一次投递，见「工作流 Job 的持久队列」 |
| `waitqueue/` | 已实现（2026-11-14） | 新对话请求的全集群 Redis FIFO 等待（票据租约、头部窗口、停滞逃逸），实现 `scheduler.WaitQueue`，见「对话请求的全集群等待队列」 |
| `common/objectstore/`（2026-11-27 由 Gateway 移入 common，控制面也用它做连通性检查） | 已实现 | 产物与输入文件字节的存储后端：`local`、`s3`、`webdav` 三个实现，由 `-artifact-storage` 选择，留空关闭（P04）；见「工作流 Job」第十二条 |
| `internal/gatewaytest/` | 测试辅助 | 内存 gRPC 流与节点证书，测试逐帧扮演 Agent，不需要监听端口 |
| `e2e/` | 已实现 | 真实 TCP + mTLS 下三副本与真实 Agent 的联调测试 |
| `main.go` | 已实现 | 装配隧道监听、HTTP 监听、Registry 名册订阅、`/metrics` 监听；`routes.go`/`workflows.go` 选择路由表与工作流模板的来源（文件或控制面），`local_inventory.go` 为运维清单发现本机后端，`docs.go` 在公开监听器上提供嵌入的 `GET /openapi.yaml` 与 Swagger UI `GET /docs/`（`docsui/`），不需要 API Key |

隧道协议本身定义在 [../aiServeWeaveAgent/tunnel/README.md](../aiServeWeaveAgent/tunnel/README.md)，改这里的代码前先读那份。两端共用 `common/runtime`（类型与接口）与 `common/tunnelwire`（proto 编解码），不允许任一侧另写一份等价转换。

## tunnelserver 的四条约束

这四条不是实现细节，是设计约束，改动时不能绕过：

1. **证书是身份的唯一来源。** `node_id` 只从 TLS 栈**验证过的**证书链里读（`VerifiedChains`，不是 `PeerCertificates`），流上声明的 `node_id` 必须与之相符，不符就断流。没开客户端校验的副本认不出任何人，而不是认可所有人。这个判断逻辑收在 `common/nodeid.FromPeer` 里，Registry 的 `RenewCertificate` 也复用同一份，避免两处各写一份而漂移。
2. **不排队。** 没有空闲槽时 `Dispatch` 立刻返回 `ErrorBackpressure`（`Retryable: true`），由调度器换节点。槽是预先 park 好的，所以"这个节点满了"是微秒级的答案。例外是绑定单个节点、换节点没有意义的两个操作（`OPERATION_ARTIFACT_OPEN`、`OPERATION_INPUT_UPLOAD`，2026-11-30）：槽都在忙时按到达顺序等待（`node.acquireWait`），空出的槽直接交给最早的等待者，后到者不能插队。等待自身没有上限，随调用方的 ctx 结束；节点 draining、被禁用或断开时立即以背压结束；槽轮换的空档继续等；节点从未提供过该类槽时仍立即背压。音频转录不等待。
3. **不缓冲。** 响应帧一帧一交给调用方，调用方不读就阻塞，背压顺着 gRPC 流控传回 Agent。没有队列可以涨，也就没有队列需要限长。
4. **不转发。** 每个副本只服务连到自己身上的节点。请求路径上没有副本间跳转，这是多副本设计的前提，不是优化。

## Studio 对话的温度与最大输出长度（2026-12-10，代码已交付，未经真实环境验收）

Studio 规格用户故事 27。控制面见 [ControlPlane STATUS](../aiServeWeaveControlPlane/STATUS.md#studio-对话的生成参数2026-12-10)，Studio 见 [Studio STATUS](../aiServeWeaveStudio/STATUS.md#温度与最大输出长度2026-12-10代码已交付未在浏览器与真实环境验收)。

- 对话 JSON 多一个总是存在的 `generation` 对象（`temperature`、`max_tokens`，未设置的省略）。`PATCH /studio/v1/conversations/{id}` 接受 `generation`，整体替换，`{}` 恢复模型默认；内层未知字段 400。范围由控制面校验：温度 0–2，`max_tokens` 至少 1、不设策略上限。
- 每一轮（含重新生成与编辑重发）把设置作为 Chat Completions 的 `temperature` 与 `max_tokens` 发出，经同一派发路径；未设置时不发送，沿用模型默认（Claude CLI 的 Chat→原生转换默认 4096）。
- 错误码：对话设置了生成参数、历史里没有图片、而 Chat 入口以 400 拒绝时，`invalid_request` 改为 `generation_unsupported`（典型是 Claude CLI 只接受 0–1 的温度）。有图片时仍为 `image_unsupported`；Agent 的能力拒绝与上游错误不改。
- `controlplaneclient`：旧版控制面不返回 `generation` 时视为未设置；PATCH 只在设置了 `generation` 时发送该字段。`openapi.yaml` 已补 `StudioGeneration` 与新错误码。

验证：Gateway 与控制面全部默认测试通过。一次性用例（已删）覆盖：派发请求体未设置时不带字段、温度 0 照样发送、两项都发、6 万以上的输出长度，并把请求体交给 Claude CLI 的 Chat→原生转换，确认温度 1 通过、1.5 被拒、未设置时 4096、设置后取设置值；经测试隧道 PATCH 设置、读回、三种非法 PATCH（未知字段、非对象、字符串温度），发送与重新生成都带上设置，`{}` 清除后不再发送；拒绝映射四种情形（有设置的 400 为 `generation_unsupported`，无设置保持 `invalid_request`，能力拒绝与上游错误不变），在 `-race` 下通过；控制面 e2e 用 Gateway 真实客户端往返设置、读取、列表、轮次应答带回、改系统提示词不丢设置、2.5 被拒、`{}` 清除。**未接真实 Claude 与其他模型验收。**

## Studio 对话附件（2026-12-10，代码已交付，未经真实环境验收）

规格：[.scratch/studio-chat-attachments/spec.md](../../.scratch/studio-chat-attachments/spec.md)。实现在 `httpapi/studio_attachments.go` 与 `httpapi/studio_conversations.go`，控制面一侧见 [ControlPlane STATUS](../aiServeWeaveControlPlane/STATUS.md#studio-对话附件2026-12-10)，Studio 一侧见 [Studio STATUS](../aiServeWeaveStudio/STATUS.md#对话附件2026-12-10代码已交付未在浏览器与真实环境验收)。没有新 flag，需要部署或租户对象存储（`-artifact-storage`）。

- **上传** `POST /studio/v1/conversations/{id}/attachments`：multipart 字段 `file`，一次一个，至多 20 MiB（超出 413 `attachment_too_large`，边读边计数，不留对象）。只收 png、jpg/jpeg、gif、webp（开头字节须与扩展名一致）与 txt、md、csv、json（不含 NUL 的 UTF-8），其余 400 `attachment_type_unsupported`。写到 `studio/{租户}/{对话}/satt_…`，登记 `files`（`biz_type = studio_conversation`，`kind = attachment`），应答 `{id, name, content_type, size, kind}`。没有存储时 503 `artifact_storage_unavailable`。
- **下载** `GET /studio/v1/conversations/{id}/attachments/{attachment_id}`：只给本人对话；图片按嗅探类型内联，其余 `application/octet-stream` 下载；`nosniff`、`sandbox`，`Cache-Control: private, max-age=86400, immutable`。
- **发送**：`POST .../messages` 多 `attachments: [{id, name}]`（至多 10 个，有附件时 `content` 可为空）。写入前重新读取每个文件开头判定类型，不信任上传时的应答；描述随用户消息存入控制面，消息 JSON 与 `message_start.user_message` 多 `attachments`。派发时带附件的用户消息改为片段数组：附件在前（图片为 data URI 的 `image_url`，文本为带文件名的围栏文字，围栏比内容里最长的反引号串更长），文字在后。**每一轮都随历史重新读取、完整发送**；超过保留期的文件发一段「已过期」说明；存储读不了时本轮以 `storage_unavailable` 失败。不新增请求大小上限。
- **错误码**：派发被拒且历史里有图片时（Chat 入口 400 或 Agent 的能力拒绝），错误码为 `image_unsupported`；没有图片时 Agent 的能力拒绝新映射为 `capability_unsupported`（原先归入 `upstream_error`）。Claude CLI 的 Chat→原生转换与通用 CLI Agent 只收文本，会落到 `image_unsupported`。
- **清理**：`fileCleaner` 对部署存储里 `studio_conversation` 的文件套用 `-studio-artifact-retention`（与 `studio_run` 相同），租户存储按租户的保留天数。删除对话不会立即删除附件。
- **不做**：PDF（运行时 `document_input` 没有适配器开放）与 Chat 前门的 `file` 片段。

验证：`go build ./...`、`go vet`、Gateway 与控制面全部默认测试通过；`openapi.yaml` 已补两个接口、`StudioAttachment` 与新错误码。一次性用例（均已删）覆盖：类型判定（五种图片、大写扩展名、扩展名与字节不符、四种文本、截断的多字节字符、NUL、非 UTF-8、短二进制、末尾坏字节、空、PDF、无扩展名）；文件名（路径、反斜杠、空白、控制字符、非法字节、`.` 与 `/`、255 字符临界）；限流读取器（未满、恰好、超一字节、空、零上限）；围栏（纯文本无语言、加长围栏、空内容、非法字节替换）；上传处理器 14 种情形（含恰好 20 MiB、超一字节、非 multipart、字段名不对、他人对话、无存储、存储故障）；下载处理器（图片内联与头、文本按下载、`name` 中的引号被去掉、未知 id、前缀错误、他人、无存储、存储故障）；发送前校验（改名、重复、超 10 个、前缀错误、空名称、文件不存在、改名为另一类型、无存储、存储故障）；片段构造（图、文本、过期、未知种类、文字在后、只有附件、无附件、存储故障、取消的 context）；经测试隧道端到端：只带附件发送、派发的 `ContentParts`、下一轮随历史重发、四种发送前拒绝、无存储时上传与发送；`capability_unsupported` 有图时为 `image_unsupported`、无图时保持、其他错误不变；控制面客户端在请求与历史中往返附件、无附件时不发该字段。发送用例在 `-race` 下通过。用例发现并修正了一个缺陷：文本判定原先会从末尾任意截掉至多 4 个字节，使短二进制文件或末尾有坏字节的文件被当成文本；现只容许末尾一个被截断的合法字符。**未接真实视觉模型与对象存储验收。**

## 修复：Studio 对话与编排无法使用 Claude Code 原生模型（2026-12-07）

现象：Studio 里选任何只经 Claude Code CLI 提供的模型（如 `claude-opus-5-5`），对话都在约 0.4 s 内以 `upstream_error` 失败，节点上没有任何调用记录；Gemini 等走普通聊天的模型正常。原因：Studio 的对话一轮与编排 llm 节点经进程内 Chat Completions 落到原生 Messages（`nativeMessagesOutput`），那里要求 `Identity.KeyID` 非空，而控制面对会话身份的 `KeyID` 恒为空，于是在派发前回 401，Studio 把它归为 `upstream_error`。

修复：原生 Messages 的 principal（Agent 区分 CLI 会话、`messagesession` 校验续接归属所用的 key）改由 `nativePrincipal` 给出：API Key 仍是自己的 key id；Studio 会话（`KeyID` 为空且 `UserID` 非空）使用 `studio:<UserID>`，同一租户的每个用户各有自己的 CLI 会话。`key_` 开头的 key id 不含 `:`，不会冲突。用量、配额、限流与计费仍读 `Identity`，不受影响。Agent 与隧道线协议无需改动；既无 key 也无用户的身份仍在派发前回 401（文案改为 "native Messages requires an authenticated API key or Studio session"）。只需升级 Gateway。

验证：Gateway 全部默认测试通过。一次性用例（已删）覆盖：Studio 会话经 Claude CLI 节点得到完整回复且 principal 为 `tnt/studio:usr`；同租户不同用户得到不同 principal；缺用户或缺租户的会话仍在派发前拒绝且请求不到节点；API Key 的 principal 仍为其 key id。编排 llm 节点走同一函数，未单独加用例。真实环境待升级后验收。

## 隧道断开：换节点与断线原因（2026-12-01）

**换节点。** 槽在响应结束前断开时（有序退役除外，见 [槽退役时重发请求](#槽退役时重发请求2026-12-29)），`tunnelserver` 仍以不带 `Retryable` 的 `connection_failed` 结束在途请求，因为它不知道调用方收到过什么；错误的 `Cause` 中带 `tunnelserver.ErrSlotClosed`，由调度器判断。订阅 Claude 的在途请求不因断线换节点。其他运行时的 `Chat`、`ChatStream` 与 `MessagesStart` 在首个事件（非流式为响应）之前遇到它时换下一个候选，首个事件之后照旧报错。

- 每轮派发只为断线换一次：会让 Agent 崩溃的请求不能依次打到整个机群。调用方已离开时不换。
- 断开的节点可能已开始生成，换节点会多消耗一次上游额度。
- Agent 自己上报的 `connection_failed`（后端连接失败）不属于隧道断开，处理不变。Embed、Rerank、图像、转录、工作流与 Messages 续接不变。

**断线原因。** `node disconnected` 日志带 `cause`；连接经 `tunnelserver.RecordDisconnects` 包装时（Gateway 主程序如此）另带 `since_last_read`，即距最近一次收到该连接数据的时长。gRPC 取消服务端流时不说明连接为何断开，所以原因在 TLS 连接层记录，只记最先发生的一个，只写封闭词表，不写错误原文。底层 TCP 连接不包装，`TCP_USER_TIMEOUT` 等套接字选项照常生效。

| `cause` | 含义 |
| --- | --- |
| `timeout` | 套接字超时，通常是已发出的数据在 keepalive 超时内没有确认 |
| `closed_by_gateway` | 本副本关闭连接：keepalive ping 无应答、对端违反 HTTP/2 规则，或进程停止；用 `since_last_read` 区分 |
| `reset` / `eof` / `tls` | 对端重置 / 关闭连接 / TLS 层失败 |
| `stream_canceled` | 连接未见错误，Agent 放弃了 Control 流，例如它的心跳无应答 |
| `drained` / `node_disabled` / `protocol_error` | 正常下线 / 节点被禁用 / Control 流违反协议 |
| `other` | 归不了类 |

默认测试已通过；真实网络断线下的表现尚未验收。

**keepalive 超时 10s → 30s（2026-12-01，此后改为间隔 60s、超时 120s）。** 隧道两端改用 `tunnelwire.KeepaliveInterval`（20s）与 `KeepaliveTimeout`（30s），Linux 上 `TCP_USER_TIMEOUT` 随之变为 30s。链路停顿 30s 以内不再断开，真正断掉的链路晚约 20s 被发现。两端取较短者生效，须 Gateway 与 Agent 都升级。说明见 [隧道 README「心跳」](../aiServeWeaveAgent/tunnel/README.md#心跳)。临时测试在 Linux 容器内用 iptables 丢包验证：10s 时 15s 与 22s 的停顿都会断开，30s 时均不断开，45s 以上仍会断开并在恢复后重连；真实跨境链路尚未验收。

## Gateway 本机 AI 服务清单

启用 `-admin-addr` 后，Gateway 默认也会发现自身运行环境内的 Ollama（`127.0.0.1:11434`）与 vLLM（`127.0.0.1:8000`），使用与 Agent 共用的 `common/localdiscovery` 和运行时适配器。启动后立即扫描，每 30 秒寻找新服务；已发现服务由 `runtime.Manager` 定期更新健康状态与模型。`-auto-discover=false` 关闭，`-auto-discover-interval` 调整扫描间隔；未启用运维监听器时不启动发现。

`GET /internal/v1/nodes` 的 `local_runtimes` 单独列出本机后端，不伪装成 Agent 节点；服务地址、健康状态、版本、模型与能力仍经 `common/nodeview.FromSnapshot` 允许列表输出，沿用运维 token 认证。控制面保留在各副本的 `local_runtimes` 中，Console `/operator/models` 在“Gateway 本机 AI 服务”区域展示，未连接任何 Agent 时也可见。这是发现清单；推理请求仍经 Agent 调度，若要通过 Gateway API 调用这些模型，需在同机运行并接入 Agent。

容器内的回环地址指容器自身。`-local-ollama-url` / `-local-vllm-url` 可显式指定容器可达的宿主机服务地址，空字符串跳过该类型；Compose 默认配置 `http://host.docker.internal:11434` 与 `http://host.docker.internal:8000`，可分别用 `GATEWAY_LOCAL_OLLAMA_URL` / `GATEWAY_LOCAL_VLLM_URL` 覆盖。只探测这两个已配置端点，不跟随 HTTP 重定向、不扫描子网，也不启用通用代理。通过 Gateway API 推理仍按 [部署说明](../../deploy/README.md#接一个-agent) 接入 Agent。

## 名册来源

`Server.SetRoster` 是名册的唯一注入点，`registryclient.Run` 是它现在的调用方：启动时向 `-registry-addr` 指定的 Registry 发起 `GatewayDirectory.Join`，上报 `-replica-id`（默认取 hostname）和 `-tunnel-advertise-addr`（未设置则退回 `-tunnel-addr`，NAT/负载均衡场景下必须显式设置成 Agent 真正能拨通的地址），把收到的每一份名册转发给 `SetRoster`；连接断开按全抖动指数退避重连；收到关闭信号时先发一条 `DRAINING` 状态再断开，让还没连上这个副本的 Agent 提前知道不用再连。`-registry-addr` 留空则完全跳过订阅，等价于旧行为（名册需要调用方手工调用 `SetRoster` 注入），方便本地单副本调试不必起 Registry。

## 运维清单监听器

`-admin-addr` 打开一组**只读**端点，供控制面聚合；不给地址就不启用。

```bash
AISW_GATEWAY_ADMIN_TOKEN=$(openssl rand -base64 32) \
go run ./service/aiServeWeaveGateway -admin-addr 127.0.0.1:8091 ...
```

几个端点，Bearer token 均来自 `AISW_GATEWAY_ADMIN_TOKEN`（常数时间比较），**都不接受写操作**：

| 端点 | 内容 |
| --- | --- |
| `GET /internal/v1/nodes` | 连到本副本的节点、运行时与能力 |
| `GET /internal/v1/routes` | 本副本生效的路由状态：来源、版本、摘要（P02） |
| `GET /internal/v1/workflows` | 本副本注册的工作流模板：id、描述、输入/输出声明、依赖、版本与可见范围（P03）、校验状态 |
| `GET /internal/v1/workflows/status` | 本副本生效的工作流模板整包状态：来源、数量、整包摘要（P03） |
| `GET /internal/v1/jobs?tenant_id=…` | 本副本 job 表中**某一个租户**的运行 |

- `tenant_id` 在 job 端点上是**必填**：这张表持有每个租户的运行，一个能返回全部的端点会让控制面的过滤成为横在两个租户之间的唯一一道东西。缺失时返回 400，而不是「乐于助人」地返回全部。
- 模板目录**不含图**。仓库把完整的工作流 JSON 与 API key 归为同一类，图从不离开本进程；输入所写入的节点与字段同样不外传（那也是图结构，调用方按名字替换）。渲染是压根没取用图，而不是事后剥掉——后者距离被打破只差一行被遗忘的代码。
- job 视图**不含运行位置**：节点 id、运行时 id 与解析后的模型都刻意缺席。节点属于运维视图，而 `scheduler.Candidate.Model` 的文档写明客户端从不得知它——那是别名解析的结果，告知调用方等于取消了别名的意义。
- job 表有条数上限且跨租户共享，逐出过内容时 `truncated` 为 true。一份短列表若没有这个标志，会被读成「这段时间很清闲」，而那恰恰是这张表最无法支撑的结论。
- **`state` 是最后观测状态，不是此刻的状态。** 前台轮询、SSE 与有界后台同步器（`httpapi/jobsync.go`）都会更新观测；调用方停止查询后，后台仍会推进非终态 Job。节点不可达时保留最后状态并退避，不编造终态。消费方应同时展示 `updated_at`，同步频率与失败边界见下方「工作流 Job」第九条。
- 它与推理监听器分处不同端口：公开监听器面对持有租户 API Key 的调用方，这一个面对持有部署密钥的控制面。放同一个端口，就意味着距离「某个租户读到整个机群」只差一条配错的路由。
- 没有 token 时**拒绝启动**而不是以未认证方式提供：一份谁连上端口就能读的机群清单不是值得保留的降级模式。这个失败会返回，不像 `-metrics-addr` 那样只记日志——要求启用它却没启用，应当在启动时就发现。
- 响应形状是 `common/nodeview`（节点）与 `common/workflowview`（模板与 job）的契约，与控制面共用一份声明。渲染采用**允许列表**：只输出该包点名的字段，而不是序列化 `NodeInfo` 或 `Descriptor` 碰巧持有的一切。运行时凭据本来就不在 `Snapshot` 里（它们在 Agent 的 `runtime.Config`，`common/tunnelwire` 过隧道前已丢弃 API key），允许列表是从这一侧保证它继续如此。
- 每个副本**只知道连到它自己身上的节点**（隧道设计第四条约束），因此文档里带 `replica_id` 与 `generated_at`；「整个机群」是控制面聚合出来的，不是任何单个副本能回答的。

## 模型拉取触发（STATUS.md 的 P2「模型分发」子任务二）

`-model-pull-addr` 打开一个独立的写入口，供运维触发一个已连接节点按名字拉取模型制品、并查询它的状态；不给地址就不启用。

```bash
AISW_GATEWAY_MODEL_PULL_TOKEN=$(openssl rand -base64 32) \
go run ./service/aiServeWeaveGateway -model-pull-addr 127.0.0.1:8092 ...
```

| 端点 | 内容 |
| --- | --- |
| `POST /internal/v1/nodes/{node_id}/model-pulls` | body `{"names":["..."]}`，触发节点按名字拉取；202 只确认已下发到隧道，不确认任何名字被接受 |
| `GET /internal/v1/nodes/{node_id}/model-pulls` | 本副本对该节点最后已知的拉取状态：名字、阶段、已下载/总字节数、失败原因（封闭枚举）、更新时间 |

- **与 `-admin-addr` 刻意分处不同监听器、不同 token。** `-admin-addr` 一节的文档明文写着它"都不接受写操作"，触发一次拉取是写操作，塞进那个监听器会让那句话变成假话；两者 token 泄漏的滥用后果也不同——一个泄漏读到机群清单，这一个泄漏能让任意已连接节点开始下载它本地清单已经批准的一切，爆炸半径更大，因此没有理由比 `-admin-addr` 更宽松。
- **触发从不携带 URL，只有名字。** Agent 对着自己本地清单（`-model-pull-manifest`）解析，Gateway 只能从 Agent 已经批准的名字集合里选——即使这个监听器的 token 被盗，能做的也只是"从节点已批准的名字里选"，不能让节点访问任意地址；协议层的完整论证见隧道 README「模型拉取的按名字触发」一节。
- **触发是异步的，HTTP 响应不携带名字级结果。** 202 只表示这次触发已经发到隧道的 Control 流上；未知名字、已在下载中等情况只能从随后的 `GET` 观察——Control 流"不设专门 ack 帧"是既有设计（`GatewayControl_Config` 同一先例），本端点不为了让响应更即时而破坏它。
- **本节点不转发。** 与推理数据面同一条边界（本文件顶部「tunnelserver 的四条约束」第四条）：一个只连着别的副本的节点，在这里表现为"未连接"。**跨副本路由已在控制面一层交付**——`internal/modelpullrouter`（并发问全部已配置副本、按结果合并）与 `ControlPlane` 挂载的 `POST`/`GET /operator/v1/nodes/:id/model-pulls`，详见 [ControlPlane STATUS「模型拉取转发（P2 模型分发子任务二的控制面转发层）」](../aiServeWeaveControlPlane/STATUS.md#模型拉取转发p2-模型分发子任务二的控制面转发层)；直接调用本节点两个端点的调用方仍需自己知道该问哪个副本，这一层的"不转发"本身没有改变。
- **没有 token 时拒绝启动**，与 `-admin-addr` 同一克制：一个能让节点开始下载的入口不该以未认证方式提供。
- **范围边界**：控制面转发层与 Console 可见性（子任务五，Console 运维端的 `app/operator/(protected)/model-pulls` 页面）均已交付；`common/modelroute.Target` 不新增"这个模型别名对应哪个制品名字"的映射，调用方（运维，无论是直接调用本节点端点还是经控制面转发）自己决定触发哪个名字。

## ComfyUI Managed 触发（STATUS.md 的 P2「ComfyUI Managed Docker 部署」子任务二）

`-comfyui-managed-addr` 打开另一个独立的写入口，供运维对一个已连接节点本地已声明的那一个 Managed ComfyUI 实例施加 start/stop/restart 生命周期动作、并查询它的容器状态；不给地址就不启用。

```bash
AISW_GATEWAY_COMFYUI_MANAGED_TOKEN=$(openssl rand -base64 32) \
go run ./service/aiServeWeaveGateway -comfyui-managed-addr 127.0.0.1:8093 ...
```

| 端点 | 内容 |
| --- | --- |
| `POST /internal/v1/nodes/{node_id}/comfyui-managed` | body `{"action":"start"\|"stop"\|"restart"}`，触发节点对其 Managed 实例施加该动作；202 只确认已下发到隧道，不确认动作是否已在 Agent 上生效；`action="restart"` 且本副本仍追踪着路由到该节点的非终态 job 时答 409，不下发 |
| `POST /internal/v1/nodes/{node_id}/comfyui-managed/custom-nodes` | body `{"name":"..."}`（STATUS.md 的 P2 ComfyUI Managed Docker 部署子任务四），触发节点安装其本地允许列表里名为 `name` 的自定义节点；不携带仓库 URL，是否已知由 Agent 自己的 `-comfyui-managed-custom-nodes` 决定；不受排空检查约束——安装只写容器文件，不触碰正在运行的 ComfyUI 进程 |
| `GET /internal/v1/nodes/{node_id}/comfyui-managed` | 本副本对该节点最后已知的 Managed ComfyUI 容器状态：容器名、生命周期状态（pending/starting/running/stopped/failed）、更新时间、`custom_nodes`（该实例上报已安装的自定义节点名+版本，子任务四新增） |

- **与 `-model-pull-addr` 刻意分处不同监听器、不同 token，尽管两者都是写操作。** 两者控制的是不同的能力、泄漏后果的爆炸半径不同——`-model-pull-addr` 泄漏的是能让节点下载它本地清单已经批准的一切，这一个泄漏的是能停止或重启一个正在运行的容器，与 `-model-pull-addr` 自己不并入 `-admin-addr` 的理由相同：没有理由共用一把 token。
- **动作从不携带镜像名、挂载路径或任何其他 spec 字段，只有一个封闭动作。** 镜像、GPU、挂载路径永远是 Agent 本地 flag 配置的（`-comfyui-managed-image` 等），运维想换镜像版本仍要先改本机 flag 再触发 RESTART，从不是把镜像名交给 Gateway 转发——即使这个监听器的 token 被盗，能做的也只是对已声明的实例喊 start/stop/restart，不能让 Agent 跑任意镜像；这是 `tunnel.proto` 头部「不得表达 run this command」红线在这一层的延续，完整论证见隧道 README「ComfyUI Managed 的生命周期动作触发」一节。
- **动作不携带容器名。** 一个 Agent 进程今天最多管理一个 Managed 实例，动作总是针对 Agent 本地已声明的那一个 Spec；一台机器上想管理多个 Managed 实例是子任务二之后仍未排期的已知缺口。
- **触发是异步的，HTTP 响应不携带执行结果。** 202 只表示这次触发已经发到隧道的 Control 流上；容器实际状态只能从随后的 `GET` 观察——Control 流"不设专门 ack 帧"是既有设计（`GatewayControl_Config`/模型拉取触发同一先例），本端点不为了让响应更即时而破坏它。
- **本节点不转发。** 与推理数据面同一条边界（本文件顶部「tunnelserver 的四条约束」第四条）：一个只连着别的副本的节点，在这里表现为"未连接"。**跨副本路由已在控制面一层交付**——`internal/comfyuimanagedrouter`（与 `internal/modelpullrouter` 形状对称：并发问全部已配置副本、按结果合并）与 `ControlPlane` 挂载的 `POST`/`GET /operator/v1/nodes/:id/comfyui-managed`，详见 [ControlPlane STATUS「ComfyUI Managed 转发（P2 ComfyUI Managed Docker 部署子任务三的控制面转发层）」](../aiServeWeaveControlPlane/STATUS.md#comfyui-managed-转发p2-comfyui-managed-docker-部署子任务三控制面转发层)；直接调用本节点两个端点的调用方仍需自己知道该问哪个副本，这一层的"不转发"本身没有改变。
- **没有 token 时拒绝启动**，与 `-admin-addr`/`-model-pull-addr` 同一克制：一个能启停容器的入口不该以未认证方式提供。
- **排空升级检查已交付，但只覆盖本副本的路由表。** `HasActiveJob`（`httpapi.Server.HasActiveJobOnNode`，注入方式与 `Trigger`/`Status` 相同）只把关 `action="restart"`：本副本仍有非终态 job 的 `Candidate.NodeID` 等于该节点时答 409，不下发到隧道；START/STOP 不受影响。这只是"本副本自己知道的 job"，不是全局真相——一个同时连到多个副本的节点，其活跃 job 可能只被另一个副本追踪，本检查看不到那种情况；也不会自动等待排空，调用方需要在 job 结束后自行重试。
- **自定义节点安装已交付（子任务四）**：`-comfyui-managed-addr` 新增 `POST .../comfyui-managed/custom-nodes`，安装源（仓库 URL + 固定 ref）100% 留在 Agent 本地 `-comfyui-managed-custom-nodes` 允许列表，本端点只传一个名字，理由与生命周期动作不携带镜像名同一条 `tunnel.proto` 红线；`GET` 响应同时携带该实例上报的已安装节点清单。`-admin-addr` 新增只读诊断 `GET /internal/v1/comfyui-managed/reconcile?node_id=&template_id=`，把工作流模板声明的自定义节点依赖与该节点实际安装的对账，纯读取、不写审计、不接入调度决策——`common/comfyuimanagedstatus.ReconcileCustomNodes` 的调用方之一。
- **范围边界**：单实例，见上文「动作不携带容器名」。Console 可见性（子任务五）已交付，见 Console 运维端的 `app/operator/(protected)/comfyui-managed` 页面。

## 托管供应商远程下发转发

`-remote-providers-addr` 打开第四个独立的写入口，供控制面把 Console 配置的托管供应商下发到已连接节点；不给地址就不启用，没有 `AISW_GATEWAY_REMOTE_PROVIDERS_TOKEN` 时拒绝启动（2026-11-02，默认测试通过，未经真实环境验收）。

| 端点 | 内容 |
| --- | --- |
| `POST /internal/v1/nodes/{node_id}/remote-providers` | body `{version, sealed}`（`sealed` 为 base64 密文），写入该节点在本副本上的 Control 流，答 202 只表示已下发；未连接答 404 |
| `GET /internal/v1/nodes/{node_id}/remote-providers` | 本副本上该节点连接所用证书的公钥（SPKI，tunnelserver 在每条 Control 流建立时从 mTLS 对端证书取得）（`node_key`）与 Agent 最近一次 `RemoteProvidersReport`（`report`）；未连接答 404 |

- **只转发密文。** 密文由控制面用 HPKE 封装给节点证书公钥，本副本读不到其中的 Key，也改不了端点；公钥由控制面对照 Registry 指纹核验，本副本无法以伪造公钥骗取明文。
- 与 `-model-pull-addr`、`-comfyui-managed-addr` 同一纪律：独立 token、不转发到其他副本、错误不带原文。跨副本路由在控制面的 `internal/remoteproviderrouter`，见 [ControlPlane STATUS「托管供应商远程下发」](../aiServeWeaveControlPlane/STATUS.md#托管供应商远程下发)。

## API Key 鉴权

鉴权有三种模式，按真实部署应当采用的优先级排列（实现在 `httpapi/auth.go`）：

1. **`-control-plane-addr`（推荐）** —— 对着控制面校验。key 以哈希存储、可吊销、携带租户。这是 README 安全设计那条「用户 API Key 只保存不可逆哈希」真正成立的路径。
2. **`-api-keys`** —— 静态明文列表，靠重启轮换。留给本地开发，以及控制面尚未部署时先把数据面跑起来。两者都配置时控制面胜出，并在启动时告警。
3. **两者皆无** —— 放行一切，仅在监听回环时才谈得上合适，启动时有告警。

`POST /v1/messages`、`POST /v1/messages/count_tokens` 和 `GET /v1/models` 同时接受 `x-api-key: <API Key>` 与 `Authorization: Bearer <API Key>`，覆盖 Anthropic 客户端的推理、计数和模型列表请求。存在 `Authorization` 时优先校验它，两种请求头共用相同的控制面校验、吊销和租户身份逻辑。

**客户端 Base URL 统一填写 `http://127.0.0.1:8080/v1`**，OpenAI Chat Completions、Anthropic Messages 与 DeepSeek Harness 均可使用这一地址。Gateway 在认证、配额和观测之前将 `/v1/v1/messages`、`/v1/v1/messages/count_tokens` 和 `/v1/v1/models` 直接归一为对应标准端点。既有 Anthropic 根地址也可用。

**Gateway 发给控制面的是哈希，不是调用方的 key。** SHA-256 在这里算完，因此用户的凭据从不进入控制面的内存、它的请求日志，或两者之间的抓包。哈希足以查到一个 key，却无法用来在别处冒充它。

**校验结果在进程内缓存 `-key-cache-ttl`（默认 30s），吊销由 generation 长轮询主动失效。** Gateway 用同一把 `InternalToken` 持续调用 `GET /internal/v1/apikeys/revocations/watch?after=<generation>`；健康链路上，Redis generation 的变化在 1 秒内清空每个副本的正向缓存。长轮询每 2 秒心跳，客户端 5 秒硬超时；传输、超时、鉴权、状态码或响应格式任何一处失败，都会同步清空并禁用本地缓存，之后每次请求直接问控制面，控制面不可达仍返回 503。漏掉的 Pub/Sub 消息与切换控制面副本由 Redis 当前 generation 补偿，generation 回退则按 Redis epoch 重置先清缓存再接管新值。

`-key-cache-ttl` 仍是纵深防御的过期边界（默认 30 秒）。控制面 P07 已把吊销与待发 outbox 同事务保存，提交后通知前崩溃会在重启或其他副本上补发；数据库/Redis 故障期间仍不承诺零秒失效。已经完成鉴权并进入推理的请求不会因吊销被强行中断，边界是副本应用新 generation 后的下一次鉴权。

控制面从数据库成功校验 API Key 时采样记录 `last_used_at`。每把 key 的数据库写入间隔至少一分钟，缓存命中沿用已有采样。Console 的「最近使用」还会采用较新的已入账用量时间。

**控制面不可达时返回 503，不是 401。** 收到 401 的调用方会跑去重新生成 key，而如果只是控制面短暂宕机，那既浪费他们的时间也解决不了问题。这个区分由 `httpapi.ErrKeyRejected` 承载：只有它代表「这个 key 不行」，其余错误一律是「我们此刻答不了」。

`InternalToken` 用 `AISW_CONTROL_PLANE_TOKEN` 环境变量传，不要用 `-control-plane-token` flag —— flag 在 `ps` 输出里可见。

## Studio 生成接口（2026-12-01）

不建编排，按表单参数生成图片或视频。实现在 `httpapi/studio_generations.go`，契约见 `openapi.yaml`。

- `POST /studio/v1/generations`：`{kind, params, inputs?}`，JSON 或 multipart。合成一份「输入 → 生成节点 → 输出」的定义（图像 `count` 1–4 张时为并行的多个节点），交给编排的执行器运行；运行的读取、事件流、取消、产物、计费与上限都沿用编排运行。提示词作为输入值传入，花括号不会被当作引用。参数问题定位到 `params.<参数>`，图片问题定位到 `inputs.<图片名>`。
- `GET /studio/v1/generations?kind=`：本人的生成记录，带输入、输出与定义，供页面重现参数。
- `GET /studio/v1/video-models` 的模型新增 `output_micro_per_m`（只在使用平台 Key 时，读不到价格不影响列表）；`GET /studio/v1/image-models` 新增 `billed`，当时恒为 `false`；2027-01-01 起平台节点上的百炼图像模型为 `true`。
- 2026-12-05：图像生成在指定图像模型时也接受 `params.size`（作为提示，见「Studio 编排的产物节点」）；参考图是名为 `ref_1`…`ref_16` 的 image 输入，与视频的参考图一样上传或复用，每个图像节点使用同一组参考图。模型不接受参考图（包括部署默认）时启动前 400 `image_reference_unsupported`，问题定位到 `params.model`。`GET /studio/v1/image-models` 的每个模型新增 `reference_images`（是否有实例以 `image_edit` 发布它）。
- 运行 JSON 新增 `kind`；生成运行没有 `flow_id`。

验证：默认测试；一次性用例（已删，`-race`）覆盖参数表（数量 0/1/4/5/-1、参考图 0/10/11 张、首尾帧组合、未知字段、缺提示词、非法种类）、问题定位、视频经假方舟端到端（multipart 首尾帧、复用、产物下载）、图片经假 ComfyUI 端到端、各种拒绝（400/401/402/429/503）、按种类列出与价格读取失败。真实 ComfyUI 和火山方舟的联调范围见 [Studio 验收记录](../../STATUS.md#studio-真实环境验收2026-12-03)。

## Studio 编排的部分运行：单节点调试与从此处运行（2026-12-01）

启动运行的 `POST /studio/v1/flows/{id}/runs` 新增可选字段 `partial` 与 `definition`，引擎新增「取值预置」。规格见 `.scratch/studio-flow-debug/spec.md` 第二节，契约见 `openapi.yaml`。实现在 `flow/partial.go`、`httpapi/studio_partial.go`，以及 `studio_flows.go`、`studio_runs.go`、`studio_media.go`、`studio_template_files.go` 的相应改动；`flowdef.ValidateNode` 在 `common/flowdef`。

- **两种模式**：`partial.mode: node` 只运行 `partial.node`，预置它引用到的上游节点；可带 `definition`（未保存的草稿，不能与 `version` 同用），此时只校验目标节点、它的引用与输入声明，草稿存入该次运行。`mode: from` 运行该节点及其下游，预置其余已落定的节点（含 `skipped`），使用已保存的版本。输入节点、输出节点不能作为目标（400 `invalid_flow`）。运行输入只绑定被引用到的，没被引用的必填输入不再必填。
- **取值来源**：`source_run_id` 必须是本人同一编排的运行（不符一律 404），其中状态为 `succeeded`/`skipped` 且节点类型未变的步骤可作为预置；`values` 只能给文本字段，指向不存在的节点或字段、产物字段，或条件结果不是 `true`/`false` 时 400 `invalid_values`。手工值覆盖来源运行的值。执行的节点缺取值时 400 `missing_values`（问题码 `missing_value`；截断过的为 `value_truncated`），只缺截断过的取值时 400 `value_truncated`。
- **产物来源**：预置步骤记下产物的最初来源运行（`source_run_id`，来源本身是预置时沿用它的来源），产物下载、ComfyUI 上传与视频参考图都按它解析存储 key，不复制文件。产物 id 仍只来自运行本身，`values` 里的文本不会被当作产物。
- **步骤与事件**：不新增步骤状态；预置节点在 `run_started` 之后立即以 `node_finished`/`node_skipped` 发出，步骤带 `source_run_id`。步骤新增 `outputs_truncated`（存储时被截断，或预置自截断过的步骤）与 `request_id`（LLM 节点模型调用的请求号；视频、ComfyUI 等没有对应请求的为空）。用量、节点指标与模型可用性检查只针对执行的节点；计费、402、限流与进行中运行数上限与普通运行相同。
- **列表**：`GET /studio/v1/flows/{id}/runs` 默认只列完整运行，`debug=true` 时一并列出；运行 JSON 新增 `mode`、`target_node`、`draft_definition`（列表中不带）。
- 运行请求体上限由 2 MiB 提高到约 3.1 MiB（输入值 2 MiB 加一份草稿定义），带文件的 multipart 仍为 200 MiB。

升级须知：先迁移并升级控制面（`studio/0009`），再升级 Gateway，最后升级 Studio。旧版 Studio 不发 `partial`，行为不变。

验证：Gateway 全部默认测试通过，`flow` 与 `httpapi` 在 `-race` 下通过；原有引擎用例未改。一次性用例（已删）覆盖：引擎三种模式、预置被跳过的分支、条件走「否」分支、失败中止、精确值覆盖截断的预置、缺值与截断、输入输出节点与非法模式、草稿的单节点运行、50 个并发运行、取消；HTTP 的手工值、来源运行、来源折叠、手工值覆盖来源值与截断值、长值保存时截断、草稿、跨用户、跨租户与跨编排的来源运行、伪造的产物 id 与非文本取值、只对执行的节点检查模型、429、`debug` 列表、经来源下载产物、multipart 的从此处运行沿用并下载产物；另做了变异检查（放开产物来源、改用当前运行解析下载）确认用例会失败。**ComfyUI 上传与视频参考图经来源解析的路径没有 HTTP 用例覆盖**，只有下载路径有。单节点调试与跨运行复用产物的真实环境验收见 [Studio 验收记录](../../STATUS.md#studio-真实环境验收2026-12-03)。

## Studio 视频生成节点（2026-11-28）

`video_generation` 节点经火山方舟执行。设计见 `.scratch/ark-video-node/spec.md`。代码与默认测试已通过，真实方舟的后续联调范围见 [Studio 验收记录](../../STATUS.md#studio-真实环境验收2026-12-03)。

- **引擎**（`flow/`）：`Dispatcher.GenerateVideo`；`Config.VideoNodeTimeout`（默认 60 分钟）代替单节点超时，含视频节点的计划改用 `VideoRunTimeout`（默认 2 小时，只在比 `RunTimeout` 长时生效）。输出 `video` 与 `last_frame`，没有视频时以 `no_video_produced` 失败。步骤输入记录 prompt、各图片槽位（`first_frame`、`last_frame`、`reference_images.<i>`）与参数。
- **Key**（`httpapi/ark.go`、`controlplaneclient/ark.go`）：设置了 `-control-plane-addr` 即从控制面内部接口读取，没有新 flag。每租户缓存 30 秒，读不到时沿用 10 分钟内的旧值；旧控制面的 404 视为未配置。平台 Key 只允许其模型白名单中的模型。
- **派发**（`httpapi/studio_video.go`）：
  1. 取 Key；没有时 `video_generation_unavailable`，模型不在平台白名单时 `model_unavailable`。
  2. 先确认有可写的对象存储（否则 `artifact_storage_unavailable`），再把图片槽位读成 data URL（图片缺失 `image_missing`）。
  3. 在租户限流内创建任务（SDK 不重试），`return_last_frame=true`，`execution_expires_after=3600`；节点或生成参数的 `output_format`（flowdef 封闭列表 `mp4`、`mov`，2026-12-03 起）原样传给方舟，省略时方舟取 mp4，模型是否支持由方舟检查。节点或生成参数的参考链接 `reference_image_urls`、`reference_video_urls`、`reference_audio_urls`（2026-12-03 起；http(s) 或方舟 `asset://`，flowdef 校验格式与数量：参考图引用与链接合计 ≤10，视频、音频各 ≤10，每个 ≤4096 字节）分别以 `image_url`/`reference_image`（排在运行内图片之后）、`video_url`/`reference_video`、`audio_url`/`reference_audio` 原样传给方舟，由方舟获取，Gateway 不访问；模型是否支持、实际个数上限与带参考视频时的计价由方舟决定。步骤输入记为 `reference_<kind>_urls.<i>`。
  4. 每 5 秒查询一次；连续失败 5 次、404 或 401 时放弃（`upstream_error`）。失败按方舟错误码映射为 `content_rejected` 或 `video_generation_failed`，过期为 `video_task_expired`，被取消为 `job_cancelled`。
  5. 节点被停止或超时，用独立的 10 秒上下文调用方舟取消。
  6. 成功后先记账（端点 `video_generation`，`Attributes.credential` 为 `tenant` 或 `platform`，不计入 TPM 限流），再把视频与尾帧从方舟地址流式写入对象存储（文件类别 `video`/`image`）；尾帧失败不影响节点。下载地址失效时 `video_task_expired`。
- **端点**：`GET /studio/v1/video-models` 返回 `{data, available, source, free_form}`；启动运行前对视频节点做同样的 Key 与模型检查，读不到 Key 时不拦截，留给节点报错。产物下载接受 `video` 与 `last_frame`，视频按嗅探类型命名为 `video.mp4` 等（`video/quicktime` 直接映射为 `.mov`，不依赖主机的 mime.types）。
- **新配置字段**（`httpapi.Config`）：`Ark`、`ArkHTTPClient`、`ArkFetchClient`（默认拒绝内网地址）。
- 已知限制见根 [STATUS](../../STATUS.md)。

## 文件登记表 files（2026-11-27）

Gateway 写进对象存储的每个文件（job 产物、Studio 运行输入的上传与复用副本、推理生图，部署存储与租户存储都算）都在控制面的 `files` 表登记一行，保留期清理改为按这张表进行，不再按前缀列举对象存储。设计见 `.scratch/file-registry/spec.md`，控制面一侧见 [ControlPlane STATUS](../aiServeWeaveControlPlane/STATUS.md#文件登记表-files2026-11-27)。没有新 flag：设置了 `-control-plane-addr` 即生效。

- **写入**（`httpapi/files.go` 的 `fileStore.put`）：
  - 顺序：先登记为 `pending`，再 Put，再登记为 `ready`，同时记下大小、sha256 与内容类型。
  - 大小与摘要在写入时边读边算，不额外读一遍。S3 SDK 会把可寻址的 body 跳到末尾测长度再倒回开头，倒回开头时摘要重新计算；最后一遍不是从头连续读完时摘要留空，不给错值。
  - 任一步失败都会删除对象，再删除记录。对象删不掉时保留 `pending` 记录，由清理在 24 小时后回收。
  - 登记失败时写入失败，不写没有记录的对象：jobPersister 本轮记失败、下轮重试；Studio 上传回 503 `storage_unavailable`；推理生图节点失败。
  - 文件 id 用文件自己的公开 id（产物 id、`sart_…`），重试同一产物时登记是幂等的。文件名超过 512 字节时按 UTF-8 截断，只影响记录。
- **job 产物**：`CreateJobArtifact` 带上 `file_id`（与产物 id 相同），只有登记成功时才发送，值为空时字段省略。
- **清理**（`httpapi/filecleanup.go` 的 `fileCleaner`，替代原来的 `studio_cleanup.go` 与 `tenantstorage_cleanup.go`）：
  - 每 `-artifact-cleanup-interval`（默认 1 小时）运行一次，每轮以间隔为期限，Gateway 关闭时中止。按 `created_at` 分页（每页 500）读取记录，逐个先删对象、再删 job_artifacts 行（job 文件）、最后删 files 行。
  - 部署存储：job `output` 按 `-artifact-retention`，job `temp` 按 `-artifact-preview-retention`，其他类型的 job 产物不删；`studio_run` 与对话附件 `studio_conversation`（2026-12-10 起）按 `-studio-artifact-retention`。部署存储的保留期规则与以前相同。
  - 租户存储：按租户的 `retention_days`，0 表示不删。
  - `pending` 超过 24 小时：不论存储与保留期，一律删除。
  - 租户已不再有自有存储时，只删记录，文件按既有约定留在旧存储里。本副本没有部署存储时，部署存储的行不动。
  - 对象或记录删除失败只记日志，下一轮重试。整页都删不动时本轮停止，避免反复读同一页。
  - 原有的 artifactcleanup 只处理 `file_id` 为空的 job_artifacts 行，即只有元数据的行和升级前写入的行。
- **升级前写入的文件**：没有 files 记录。
  - 部署存储里的 job 产物（`file_id` 为空的 job_artifacts 行）仍由 artifactcleanup 按原规则清理。
  - Studio 文件与租户存储里的文件不再被清理：按前缀扫描的两个清理器已删除。这两项功能都在 v3.3.1 之后才加入、尚未发布，只有跑过此后 main 分支的部署才会有这类文件，需要手工清理 `studio/` 前缀与租户存储。
- **控制面客户端**（`controlplaneclient/files.go`）：`FilesClient` 调用四个 `/internal/v1/files` 接口。旧版控制面的 404：登记视为「不支持」，照常写入、不登记；列举视为空列表；删除视为已删除。
- **objectstore**：`Backend.List` 不再被生产代码使用，本期保留。

升级须知：先迁移并升级控制面，再升级 Gateway。Gateway 先升级时，写入照常进行但不登记，清理也列不出任何文件（等于暂停清理），直到控制面升级。

验证：
- Gateway 与控制面的默认测试、`go vet` 通过。临时用例（已删除）覆盖：
  - `put` 的 10 种情形：登记失败与「不支持」、写入失败、完成登记失败、对象删不掉时保留记录、目标存储记录。
  - 摘要包装：倒回、SDK 的「测长再倒回」、从中间读取时摘要为空、不可寻址的 body。
  - 清理的各条规则、失败与分页、`Stop`。
  - Studio 输入的写入与 `discard`；jobPersister 登记并发送 `file_id`、旧控制面时不发送、登记不可达时不写入。
  - 客户端对旧控制面 404 的处理、空 `file_id` 不发送、查询参数编码。
- 以上 httpapi 用例在 `-race` 下通过。
- 在 Cloudflare R2 上（`deploy/.env` 的部署存储凭据，测试对象已清空）：1 MiB 可寻址、流式、9 MiB 大小未知（分片上传）、空文件的大小与摘要都与内容一致；过长的 body 被拒，不留对象和记录；清理按记录从 R2 删除全部文件。这一过程发现并修正了一个问题：S3 SDK 跳到 body 末尾测长度时，摘要包装原先拒绝这次跳转，S3 上的 Studio 文件因此写不进去。
- 推理生图的写入路径（`inferenceImage`）没有专门用例，因为没有可用的生图模型测试替身。它走的是同一个 `put`。
- 未在运行中的容器里验收。

## 租户自有对象存储（2026-11-27）

租户在 Console 配置了自己的 S3 或 WebDAV 后，该租户的 job 产物、Studio 运行输入文件与推理生图都写进租户的存储，不再写进 `-artifact-storage`。设计见 `.scratch/tenant-object-storage/spec.md`，控制面一侧见 [ControlPlane STATUS](../aiServeWeaveControlPlane/STATUS.md#租户自有对象存储2026-11-27)。没有新 flag：设置了 `-control-plane-addr` 时自动向控制面读取设置（令牌同 `-control-plane-token` / `AISW_CONTROL_PLANE_TOKEN`）。

- **`common/objectstore`**：`objectstore` 包从 Gateway 移到 `common/`，控制面与 Gateway 共用。
  - `NewTenant(cfg, allowPrivate)`：只接受 s3 与 webdav，使用共享的受限 HTTP 客户端。`GuardedHTTPClient` 在拨号时检查解析后的 IP（因此同样拦下 DNS 重绑定与跳转），不使用环境代理；`CheckEndpoint` 在保存时拒绝落在受限地址段的 IP 字面量，未放行时也拒绝 `http://`。部署自己的 `-artifact-storage` 不受这些限制。
  - 错误分类：`ErrUnreachable`、`ErrAuth`、`ErrPermission`、`ErrContainerNotFound`、`ErrAddressNotAllowed`，S3 按错误码与 HTTP 状态、WebDAV 按 HTTP 状态归类，错误文本不含密钥。
  - `Probe`：写 16 字节到 `.aisw-probe/`，读回比对后删除。
  - `Put` 的 body 可寻址时，限长包装同样可寻址，S3 SDK 重试时能倒回 body。此前重试报「request stream is not seekable」，真实的网络错误因此丢失。
  - S3 `Put` 在大小未知（`size < 0`，节点未给 Content-Length 时的 job 产物）时，不足 8 MiB 用一次 PutObject，否则用 8 MiB 一片的分片上传；中途失败会中止分片上传，不留下对象或未完成的上传。此前不带长度直接 PutObject，R2 与 AWS 都回 411 `MissingContentLength`，这类产物在 S3 上一直写不进去（部署存储同样受影响）。
  - 限长包装在交出最后一段数据前先多读一个字节：body 比声明的长时，`Put` 失败且不留下对象。此前 HTTP 客户端按 Content-Length 读满即停，多出的部分被忽略，对象以截断的内容写成功。
- **读写位置**（`httpapi/tenantstorage.go` 的 `fileStore`）：
  - 写：租户有自有存储时写它，否则写部署存储，两者都没有时与以前相同。读不到租户设置时写入失败，从不回退到部署存储：jobPersister 本轮记失败、下轮重试；Studio 上传回 503 `storage_unavailable`；推理生图节点以 `artifact_storage_unavailable` 失败。
  - 读：依次尝试租户存储与部署存储（覆盖配置自有存储之前写入的文件），job 产物之后照旧从节点实时拉取。读不到设置时仍会读部署存储。
  - 设置按租户缓存 30 秒；控制面暂时不可达时，已读到的设置最多再用 10 分钟。只有后端字段或 `allow_private_endpoints` 变化时才重建后端。
  - 涉及的调用点：jobPersister、`/v1/artifacts/{id}` 下载、Studio 运行输入的上传与复用、推理生图、运行产物下载、模板节点读取文件。
- **保留期清理**（`httpapi/tenantstorage_cleanup.go`，已由按 files 表的清理替代，见[文件登记表 files](#文件登记表-files2026-11-27)）：每小时向控制面分页取设了保留期的租户，在其存储的 `<租户>/` 与 `studio/<租户>/` 两个前缀下删除修改时间超过 `retention_days` 的对象；保留期为 0 的租户从不扫描。每轮以间隔为期限，构建失败或列举失败的租户跳过到下一轮，Gateway 关闭时中止进行中的扫描。`-studio-artifact-retention` 与 artifactcleanup 只作用于部署存储。
- **控制面客户端**（`controlplaneclient/tenantstorage.go`）：`TenantStorageClient` 读取 `GET /internal/v1/tenants/:id/storage` 与 `GET /internal/v1/tenant-storage/retained`。404 视为旧版控制面（未配置、空列表），不认识的 kind 视为读不到设置。

- **部署存储改由 `.env` 开启**：`deploy/docker-compose.yaml` 把 `-artifact-storage` 及其 s3/webdav 参数接到 `AISW_ARTIFACT_STORAGE*`（留空即关闭）。没有给出对应的 `-…-file` flag 时，`main.go` 从 `AISW_ARTIFACT_STORAGE_S3_ACCESS_KEY_ID`、`AISW_ARTIFACT_STORAGE_S3_SECRET_ACCESS_KEY`、`AISW_ARTIFACT_STORAGE_WEBDAV_USERNAME`、`AISW_ARTIFACT_STORAGE_WEBDAV_PASSWORD` 读取凭据；给了文件时文件优先，读不到文件仍是启动错误。见 [deploy README「对象存储」](../../deploy/README.md#对象存储)。

升级须知：先升级控制面再升级 Gateway；顺序反过来时 Gateway 把 404 当作未配置，行为与以前相同。已有部署要开启部署存储，需要同步新的 `docker-compose.yaml` 并在 `.env` 填写 `AISW_ARTIFACT_STORAGE*`。

验证：objectstore、httpapi、controlplaneclient、Gateway 根包、flowdef 与 flow 的默认测试通过。临时用例（已删除）覆盖：
- 受限地址段的 29 个边界地址（含 IPv4 映射）、18 种端点写法、拨号拦截 IP 与 localhost、环境代理不生效。
- 构建 tenant 后端时替换调用方自带的 HTTP 客户端；S3 的 8 种与 WebDAV 的 5 种错误归类、密钥不出现在错误里、连不上时归为 `ErrUnreachable`（修正前为「not seekable」）。
- `Probe` 的成功、各步失败与残留清理；限长包装的倒回与长短校验。
- 在进程内的真实 WebDAV 服务器上探测成功、密码错误归为 `auth`、内网地址被拒。
- `fileStore` 的写入选择、不回退、TTL、10 分钟陈旧上限、只在变化时重建、读取顺序与错误。
- jobPersister 写进租户存储且部署存储为空、读不到设置时不登记产物；下载依次读租户与部署存储；Studio 上传写进租户存储、读不到设置时 503、两者都没有时的问题码、`discard` 清理。
- 清理器的保留期、两个前缀、不碰其他前缀、跳过保留期 0、未配置与构建失败、分页与倒退游标、删除失败与列举失败、`Stop` 中止阻塞的扫描。
- 控制面客户端的 10 种响应与分页游标转义。

`fileStore` 并发、清理器 `Stop` 与共享客户端在 `-race` 下稳定。

在 Cloudflare R2（region `auto`、path-style）上用 `deploy/.env` 的凭据跑过临时用例（已删除，测试对象已清空）：
- objectstore：探测、读写、覆盖、删除与缺失、中文与空格键名、0 字节、1 MiB 可寻址、64 MiB 流式；大小未知的 0、1 MiB、恰好 8 MiB、恰好 16 MiB、20 MiB；分片上传中途失败后无对象、无未完成上传；长度过短与过长都不留对象；1005 个对象的分页列举与边列边删；已取消的 context。
- 租户后端的错误归类：密钥错与 key id 错归为 `auth`，桶不存在归为 `not_found`，账号域名错与域名不可解析归为 `network`，错误里不含密钥。
- Gateway 启动路径：`buildArtifactStorage` 只靠环境变量里的凭据构建出部署存储并读写成功。
- 端到端：jobPersister 把已知与未知大小（16 MiB）的产物写进租户的 R2，部署存储为空；经 `/v1/artifacts/{id}` 下载内容一致；保留期清理只删 `<租户>/` 与 `studio/<租户>/`，不碰其他前缀。
- 控制面保存：真实探测下错误密钥、不存在的桶与 http 端点被拒，保存成功后不重填密钥再次保存也通过。

这些用例在进程内运行，未重启 Gateway 容器，也未经 Console 页面操作。

## Studio 的指标与请求检索（2026-11-30）

- **指标**（`httpapi/studio_metrics.go`，并入 `httpapi.Descriptions()`）。标签只取封闭的值，不含租户、用户、编排、模型或错误文本：
  - `gateway_studio_flow_runs_total{status}` 与 `gateway_studio_flow_run_duration_seconds{status}`：本副本执行的运行，`status` 为 `succeeded`、`failed`、`canceled`、`interrupted`（租约被收回或进程关闭）。
  - `gateway_studio_flow_runs_active`：本副本正在执行的运行数。
  - `gateway_studio_flow_steps_total{node_type,status}`：已结束的节点，`status` 另有 `skipped`。
  - `gateway_studio_flow_persist_failed_total{write}`：最终失败的控制面写入，`write` 为 `step`（重试之后）、`finish`（重试满一个租约之后）、`lease`（每次续租失败）。
  - `gateway_studio_messages_total{status}`：对话回复，`status` 为 `complete`、`incomplete`、`error`。
- **请求检索**：Studio 在进程内经前门 handler 发起的调用，各记一条请求记录（不带 key 展示形式）：对话回复的模型调用记为 `studio_chat`；编排的 LLM 调用、部署默认生图与 ComfyUI 模板的提交记为 `studio_flow`。每条带各自的 request id，与用量账本一致。编排 LLM 调用因节点繁忙而退避重试时只记一条，计时从第一次尝试起算。不记录的：Studio 自身的 `/studio/v1/*` 请求（列表、保存、事件流等）、ComfyUI job 的状态轮询与产物列举、直接调用调度器的推理生图模型，以及火山方舟视频节点（不经前门 handler）。实现上把 `requestLogMiddleware` 的记录逻辑抽成 `serveLogged`，前门与 Studio 共用。控制面与 Console 无需改动：`endpoint` 列宽 16 足够，Console 原样显示取值。

验证（一次性用例，已删除）：编排成功、节点失败（记录带状态码、错误码与模型）、停止、步骤写入失败、3 个并发运行后在用数回到 0；对话完成与失败；未配置请求日志推送时照常运行；`serveLogged` 的提交与不提交（退避重试）、无身份、无接收端、失败字段；包装后 `Flusher` 与状态码透传；前门中间件行为不变；记录器并发。相关用例在 `-race -count=3` 下稳定；Gateway 全部默认测试通过（`metrics_test.go` 的指标清单登记了新指标）。

## Studio 编排的文件输入、保留期清理与 OpenAPI（2026-11-27）

- **文件类运行输入**（`common/flowdef`、`httpapi/studio_inputs.go`）：编排输入新增类型 `image` 与 `file`，取值为 `{artifact_id, filename}`，不能有默认值。
  - `POST /studio/v1/flows/{id}/runs` 另接受 `multipart/form-data`：`request` 字段是原来的 JSON（`{inputs, version?}`，未知字段报错），每个文件一个以输入名命名的分片。上限与工作流上传相同（`MaxWorkflowUploadBytes`，200 MiB），超出时 413 `too_large`。不带文件的 JSON 请求不变。
  - 文件名与内容的检查复用工作流上传的 `validateUploadFilename`、`validateUploadContent`；`image` 输入只接受图片扩展名，否则问题码 `unsupported_file_type`。
  - 重跑复用：`inputs` 中写 `{"run_id","artifact_id"}`。运行必须属于本成员，且其输入中有这个产物，否则问题码 `not_found`；文件在本运行下复制一份，原运行被清理不影响新运行。
  - 字节写入 `-artifact-storage`，key 为 `studio/<租户>/<运行>/<产物 id>`，id 前缀 `sart_`。未配置对象存储时问题码 `artifact_storage_unavailable`；写入失败时 503 `storage_unavailable`。以上问题都以 400 `invalid_inputs` 附 `issues` 返回。运行最终未能启动时，已写入的文件被删除。
  - 运行输入中的文件可经 `GET /studio/v1/runs/{id}/artifacts/{artifact_id}` 下载，文件名取上传时的名字。类型由开头字节嗅探，只声明图片、音频与视频，其余（含 SVG 与文本）为 `application/octet-stream`。
- **引用规则**（`flowdef` 的 `artifact_reference`）：文件类引用（image/file 输入、节点的 `image`、`artifacts`）可以作为输出 ref 的全部内容；comfyui_template 的模板输入也可以整个引用**单个**文件（image/file 输入或节点的 `image`，不含 `artifacts`）。其余位置一律报 `artifact_reference`。
- **模板节点带文件**（`httpapi/studio_template_files.go`）：引擎把这类输入放进 `TemplateCall.Files`。Gateway 读出文件（`sart_` 从对象存储读，其余按 job 产物读），经 `io.Pipe` 流式构造 multipart，在进程内调用 `submitRun`，不在内存中整体缓冲。文件在节点运行前已被清理时，节点以 `not_found` 失败。步骤输入中记录的是产物 id。原先的 `unsupported_input` 已删除。
- **保留期清理**（`httpapi/studio_cleanup.go`，已由按 files 表的清理替代，见[文件登记表 files](#文件登记表-files2026-11-27)）：同时开启 `-studio` 与 `-artifact-storage` 时，每小时扫描一次 `studio/` 前缀，删除超过 `-studio-artifact-retention`（新 flag，默认 30 天）的对象，覆盖推理生图与上传的运行输入。每轮以扫描间隔为期限，单个对象删除失败只记日志，Gateway 关闭时中止进行中的扫描。运行记录本身不受影响，已删除的文件下载时回 404。
- **objectstore**：`Backend` 新增 `List(ctx, prefix, fn)`，按前缀列出对象（键、大小、修改时间），Local、S3（`ListObjectsV2` 分页）与 WebDAV（逐层 PROPFIND）都已实现。Local 的 `Delete` 会顺带删除变空的父目录，`List` 跳过 `.upload-` 临时文件；`Put` 在父目录被并发删除时重试。WebDAV 不删除变空的集合。
- **`openapi.yaml`**：收录全部 `/studio/v1` 端点（`studio` tag、`studioSession` 安全方案），包括上面的 multipart 启动运行与下载说明。新增的 Studio 文本暂不进入 docsui 本地化。2026-11-30：docsui 中 7 条随规格近期改动（`/v1/responses` 的 `store`/`previous_response_id`、工作流持久队列与 job 查询、事件、取消）过时的说明已更新源文与 8 种语言译文，`SPEC_SHA256` 对齐当前 `openapi.yaml`，`node --test i18n.test.mjs` 通过。

验证：flowdef、flow、objectstore、httpapi、Gateway 根包与控制面的默认测试通过。临时用例（已删除）覆盖：三种后端的 `List` 一致性（含 S3 前缀与分页、WebDAV 子目录）、Local 清空目录、跳过临时文件与符号链接，以及并发 `Put` 与清理（`-race`）；flowdef 的新校验与引用规则；引擎的文件拆分；清理器的扫描、按间隔运行与关闭（`-race`）；上传与复用的成功路径、18 种拒绝（拒绝后无残留对象）、413、无存储、存储故障、控制面启动失败后的清理；下载的类型降级；模板节点经假 ComfyUI 上传运行输入、上游 job 产物与音频，以及 5 种绑定失败与文件消失。上述 httpapi 用例在 `-race -count=5` 下稳定。未接真实 ComfyUI、S3/WebDAV 与 Studio 前端联调。

## Studio 编排的产物节点（2026-11-27）

`image_generation` 与 `comfyui_template` 两类编排节点在 `httpapi/studio_media.go` 中实现，是 `studioFlowDispatcher` 的 `GenerateImage` 与 `RunTemplate`。两者都在进程内调用 API Key 前门的处理器，不另走一套调度：

- **部署默认生图**（节点不指定模型）：调用 `imagesGenerations`，`response_format` 为 `url`，结果是普通 job 产物。部署未配置 `-images-workflow-id` 时节点以 `image_generation_unavailable` 失败。
- **推理生图模型**（指定模型）：直接调用 `Scheduler.GenerateImage`，字节经有界流式写入 `-artifact-storage`，key 为 `studio/<租户>/<运行>/<产物 id>`，产物 id 前缀 `sart_`。不配置对象存储时以 `artifact_storage_unavailable` 失败；尺寸作为提示交给运行时（2026-12-05 起；此前设置尺寸以 `size_unsupported` 失败）。节点的 `reference_images` 渲染为本次运行图片的产物 id，经有界读取（合计 ≤ `runtime.MaxImageInputBytes`，24 MiB，按字节判定须为 PNG/JPEG/WebP/GIF，否则 `image_reference_too_large`；图片已被清理时 `image_missing`）作为 `runtime.ImageRequest.Images` 派发，只选以 `image_edit` 发布模型的实例；没有这样的实例或节点没有模型时以 `image_reference_unsupported` 失败，启动运行前的检查已会拦下这种节点。
- **ComfyUI 模板**：调用 `submitRun`，然后每秒调用一次 `jobStatus`，直到 job 结束（连续 5 次询问失败才放弃），最后调用 `listArtifacts`，只保留 `output` 分区。节点渲染出的文本按模板声明的类型转换；渲染为空白的输入不传，由模板默认值或 `Bind` 的必填检查处理。文件型模板输入取自整个引用单个文件的绑定，以 multipart 上传（见上一节）；文本绑给文件型输入、文件绑给文本型输入都以 `invalid_input` 失败。节点被停止（取消、超时、兄弟节点失败）时调用 `cancelJob` 撤回该 job。
- 每次调用使用新的 request id，提交前经 `withQuota` 走租户限流，与模型调用相同。上游的 OpenAI 形状错误由 `openAIFailure` 映射为节点失败码：`template_unavailable`、`no_capable_node`、`queue_timeout`、`generation_failed`、`out_of_memory`、`job_cancelled`、`no_image_produced`、`invalid_input`、`rate_limited`，其余为 `upstream_error`。

新端点（挂在编排端点旁）：

- `GET /studio/v1/image-models`：`{data:[{id,name}], default_available}`。`data` 是本成员可调用、且有节点以生图能力发布的模型；`default_available` 表示部署默认生图已配置并已注册。
- `GET /studio/v1/workflow-templates`：本租户可见、且通过校验的模板，带输入（名称、类型、必填、默认值、长度与数值范围）与输出声明，不含图，也不含输入写入的节点与字段。
- `GET /studio/v1/runs/{id}/artifacts/{artifact_id}`：运行必须属于本成员，产物 id 必须出现在该运行某个产物节点的步骤输出里，否则 404 `not_found`，即使同租户拥有该产物。`sart_` 产物从对象存储读出，类型由开头字节嗅探，只声明图片、音频与视频类型；产物 id 也可以是该运行输入中的文件（见上一节）；其余经 `serveJobArtifact`（`downloadArtifact` 的主体）读出。响应固定带 `X-Content-Type-Options: nosniff`、`Content-Security-Policy: sandbox`、`Cache-Control: private, no-store`。

`POST /studio/v1/flows/{id}/runs` 的事前检查从 llm 节点扩展到这两类节点：问题码分别为 `model_unavailable`、`image_generation_unavailable`、`template_unavailable`，整体仍回 400 `model_unavailable`。

推理生图写入对象存储的图片与上传的运行输入一样，由 Studio 保留期清理删除（见上一节）。

## Studio 编排与运行（2026-11-26）

`-studio` 下新增编排与运行端点，实现在 `httpapi/studio_flows.go`（端点）、`httpapi/studio_runs.go`（本副本上的运行执行、续租、步骤持久化与实时订阅）、`httpapi/studio_dispatch.go`（模型调用）、`flow/`（执行引擎），存储经 `controlplaneclient/studioflows.go` 调控制面 `/internal/v1/studio/flows*`、`/internal/v1/studio/runs*`。编排定义与校验在 `common/flowdef`。

- **端点**：
  - `GET`、`POST /studio/v1/flows`；`GET`、`PATCH`、`DELETE /studio/v1/flows/{id}`（`PATCH` 改名和/或保存新定义，可带 `base_version`，过期时 409 `flow_changed`）；`GET /studio/v1/flows/{id}/versions/{version}`；`GET /studio/v1/flows/{id}/runs`。
  - `POST /studio/v1/flows/{id}/runs`：body `{inputs, version?}`，默认运行最新版本。输入值不合法时 400 `invalid_inputs`，引用的模型对该用户不可用（LLM 节点按 `/studio/v1/models` 的列表判断）或生图节点带参考图而模型不接受参考图（问题码 `image_reference_unsupported`；2026-12-05 前指定了图像模型又设置尺寸时为 `size_unsupported`）时 400 `model_unavailable`，两者都附 `issues`（节点 id、字段路径、错误码），且都发生在存储运行之前。成功时 202 并返回运行。同时进行的运行超出上限时 429 `run_limit`。
  - `GET /studio/v1/runs/{id}`：运行及其步骤。在本副本执行的运行从内存读，其余从控制面读。
  - `GET /studio/v1/runs/{id}/events`（SSE）：先发 `run_snapshot`（运行、已结束的步骤、进行中节点迄今的文本），再发 `node_started`、`node_delta`、`node_finished`、`node_skipped`，最后 `run_finished`。已结束的运行立即发快照与 `run_finished`。在其他副本执行的运行只发快照，客户端改为轮询。每 15 秒一行 SSE 注释保活。跟不上的观察者被断开，重连后从新快照开始。
  - `POST /studio/v1/runs/{id}/cancel`：只有执行该运行的副本能取消（202）；在其他副本上 409 `run_elsewhere`，已结束时 409 `run_finished`。
  - 定义不合法时 400 `invalid_flow` 附 `issues`（由控制面校验后带回）。只有启动运行会触发 402 余额判断。
- **执行**：运行在接收请求的副本上于后台执行，关闭页面不影响。每个 LLM 节点在进程内走 `/v1/chat/completions` 的同一路径（等待模型、原生 CLI 对话、调度、用量与计费），`X-Session-Id` 取运行 id。**每次模型调用**都单独经过租户限流（各自的配额租约与 token 计数），并使用新的 request id，使按 request id 去重的用量账本记下每一次调用。用量以会话的 `user_id` 归属。模型调用被以 `backpressure` 拒绝（所有候选节点都没有空闲槽，此时还没有任何内容流出）时，在同一个配额租约内按 50ms 起、每次翻倍、封顶 1s 的间隔重试，直到成功、以其他原因失败、节点超时或运行被停止（2026-11-30 起，`httpapi/studio_dispatch.go`）。原先这种拒绝直接令节点以 `rate_limited` 失败：刚连上的 Agent 只预留 2 个推理槽，3 个及以上并行 LLM 节点的首次运行必然失败。租户限流与节点自身的 `rate_limited` 不重试；`/v1` 前门照旧立即回 429。
- **引擎的调度**（2026-12-01 起）：拓扑调度由 Eino `compose` 承担，只在 `flow/graph.go` 接触；判断运行或跳过、取值、并发上限、超时、取消与事件仍由引擎自己负责，公开接口与事件契约不变。不用 Eino 的分支（被跳过的节点没有事件，输出被跳过时整次运行报错）与检查点（只在主动中断时写，崩溃后无法续跑）。与此前的差别：互不依赖的节点没有固定的启动顺序；并发上限用满时，不进行调用的节点（模板、条件、输出）不再一起等待；模型调用中的 panic 不再令 Gateway 进程退出，节点以 `internal_error` 失败，调用栈记入日志（不含 panic 的值）。
- **租约与持久化**：运行以 `-replica-id` 加进程级随机后缀持有，租约 60 秒、每 20 秒续一次。每个节点结束后按顺序写入步骤（旁路、最多 3 次，输入与输出截断到每项 256 KiB 以内）。全部步骤写完后写终态，重试到成功、被拒或租约到期。控制面以 409 拒绝续租或写入（运行已结束、租约已过、编排已删除）、或连续一个租约周期续租失败时，本地立即停止该运行，且不写终态。Gateway 关闭时（`Server.Close`）取消本副本上的运行、不写终态，它们在租约过期后读作 `interrupted`。
- **身份**：运行沿用启动请求时的会话身份、模型授权与节点策略。会话在运行中途登出或吊销时，已开始的运行继续执行完毕。运行中途余额耗尽不会中止已开始的运行（与一次长回复相同）。

验证：`flow` 引擎单测（`-race`，覆盖率 93.5%）；`httpapi` 新增用例经进程内聊天路径与假节点走通执行、SSE 快照与实时帧、步骤与终态持久化、两次调用各自计入用量账本（request id 不同）、输入与模型的事前拒绝、402、429、取消、失去运行时停止且不写终态、其他副本的运行只给快照，在 `-race` 下重复 20 次稳定；Gateway 全部默认测试通过；控制面 e2e 用本客户端对真实控制面走通全部内部接口。未接真实模型与真实 Studio 前端联调。`openapi.yaml` 已于 2026-11-27 收录全部 `/studio/v1`。

## Studio API 与会话鉴权（2026-11-16）

`-studio`（默认关闭，须同时配置 `-control-plane-addr`）挂载 `/studio/v1/*`，供 [Studio](../aiServeWeaveStudio/README.md) 使用。实现在 `httpapi/studio.go` 与 `controlplaneclient/session.go`。

- **凭据互不通用**：`/studio/` 下的路径只接受 `Authorization: Bearer <控制面会话令牌>`，`/v1/*` 只接受 API Key。形如 API Key 的令牌在 Studio 前门直接 401，不发往控制面，避免明文 key 离开 Gateway。
- **校验**：调用控制面 `POST /internal/v1/sessions/verify`（凭 `InternalToken`）。返回与 API Key 校验同形的租户授权（限额、模型授权、节点访问、账号策略、余额状态），另附 `user_id`、`role`。
  - 拒绝时返回 401。
  - 控制面不可达时返回 503，不会把用户登出。
  - 平台运维会话、已登出会话、已暂停租户的会话都被拒绝。
- **缓存**：按令牌的 SHA-256 缓存最多 5 秒（`SessionCacheTTL`，且不超过 `-key-cache-ttl`），与 key 缓存共用同一张表和吊销监听。登出与会话吊销不推进吊销 generation，因此**已登出的令牌在单个副本上最多仍可用 5 秒**。
- **复用现有约束**：会话身份经过与 API Key 相同的模型授权、节点访问、402 余额与账号到期判断，以及租户限流。
- **端点**：
  - `GET /studio/v1/me`：返回 `tenant_id`、`user_id`、`role`。
  - `GET /studio/v1/models`：同租户 key 读 `/v1/models` 的列表中能流式对话（ChatStream）或走 Messages 的模型，形状为 `{data:[{id,name}]}`；纯图像模型不在其中（2026-11-30 起），由 `/studio/v1/image-models` 列出。
  - 未知路径返回 404。
  - 错误体统一为 `{"error":{"code","message"}}`，所有响应都带 `Cache-Control: no-store`。
- **对话**（`httpapi/studio_conversations.go`，存储经 `controlplaneclient/studio.go` 调控制面 `/internal/v1/studio/conversations/*`）：
  - `GET`、`POST /studio/v1/conversations`；`GET`、`PATCH`、`DELETE /studio/v1/conversations/{id}`；`GET /studio/v1/conversations/{id}/messages`。
  - `POST /studio/v1/conversations/{id}/messages`：body 为 `{content, model}` 或 `{regenerate: true, model}`。先校验模型在本租户可用、写入轮次，再以 SSE 返回帧 `message_start`、`thinking_delta`、`text_delta`、`usage`、`error`、`message_stop`。生成在进程内走 `/v1/chat/completions` 的同一调度路径，`X-Session-Id` 取对话 id。结束后 Gateway 用独立 context 写回回答（最多 3 次），状态为 `complete`、`incomplete`（客户端断开）或 `error`。错误帧只带固定文案，不转发上游原文。
  - 只有发送会触发计费判断（402），读写对话不受余额影响。用量以会话的 `user_id` 归属，不带 `key_id`。
  - 未配置存储时不挂载对话端点。`-studio` 下 `main.go` 用 `-control-plane-token`（或 `AISW_CONTROL_PLANE_TOKEN`）构建客户端。
- **请求检索**（2026-11-30）：见「Studio 的指标与请求检索」。**尚未接入**：没有服务端停止接口（停止靠断开连接）。附件见「Studio 对话附件（2026-12-10）」。编排端点见上一节「Studio 编排与运行」。

升级顺序：先迁移并升级控制面（新增内部接口与 `studio` 表），再以 `-studio` 启动 Gateway。

## 工作流 Job

三个端点已落地，实现在 `httpapi/jobs.go`、`httpapi/jobevents.go`、`httpapi/jobstore.go` 与 `workflow/`：

| 端点 | 行为 |
| --- | --- |
| `POST /v1/workflows/{workflow_id}/runs` | 按 `-workflow-templates` 里注册的模板绑定输入，选一个具备工作流能力的节点提交，返回 202 与本 Gateway 铸造的 `job_id` |
| `GET /v1/jobs/{job_id}` | 未结束的 job 去问运行它的那个节点，已结束的直接由存储作答 |
| `GET /v1/jobs/{job_id}/events` | SSE 进度事件流，帧带 `event:` 名，供浏览器按类型注册监听器；已结束的 job 直接回一帧终态而不去订阅 |
| `POST /v1/jobs/{job_id}/cancel` | 向运行该 job 的节点发中断请求，返回 202 与最后已知的 job 视图 |
| `GET /v1/jobs/{job_id}/artifacts` | 列举该次运行产出了什么，并为每个产物铸造公开 `artifact_id` |
| `GET /v1/artifacts/{artifact_id}` | 直通转发产物字节，边读边送 |

事件流的每一帧形如：

```text
event: progress
data: {"job_id":"job_…","type":"progress","node":"3","data":{"value":5,"max":20},"received_at":"…"}
```

`data` 里嵌的是后端自己的载荷（大小已由 ComfyUI 适配器限制）：进度数字与节点输出只存在于那里，丢掉它的流只会报告「有事在发生」，却说不出进行到哪一步。终态帧额外带 `status`，随后流结束。

设计上有十三条约束，改这里的代码时不能绕过：

1. **调用方给不出图。** 请求体只有 `inputs`，图来自已注册的模板。模板把每个可替换输入声明为「节点 + 字段 + 类型 + 范围」，且该字段必须已存在于图中——输入只覆盖模板作者放好的值，从不创建字段。声明错误的模板在 `workflow.Load` 时就失败，挂在运维的终端上而不是某个调用方的请求上。这是 README 顶层「平台不应允许普通 API 调用者随意修改整个节点图」的落实。
2. **`prompt_id` 不外泄。** 公开 id 是 Gateway 自己铸的 `job_...`，后端的 `prompt_id` 只存在 job 记录里。它不是我们该派发的东西，而且只在单个 ComfyUI 内部唯一。
3. **提交只在「后端确定没见过它」时才换节点。** `scheduler.submitRetryable` 比通用的 `retryable()` 窄：只有 `backpressure`、`rate_limited`、`connection_failed`、`runtime_closed` 才重试。上游错误与超时会让这次提交的下场变成未知，重试它就是又生成一张没人要的图。这是 README「ComfyUI 作业一旦开始执行，不应自动迁移到其他节点」在调度侧的一半。
4. **事件流是「运行如何结束」的权威。** `succeeded`/`failed`/`cancelled` 三种事件一到，job 状态就地写入存储并结束该流；此后状态查询由存储作答，不再为一次早已结束的运行去打扰节点。断连由 `tunnelserver.Response.Recv` 自己 select 请求 context 处理（`call.go`），取消让它立即返回，被 defer 的 `Close` 再把取消经隧道送给 Agent——前门这边不需要额外的看门狗协程。
5. **取消是请求，不是结论。** ComfyUI 的中断是异步的，因此 `cancel` 返回 202 后 job 仍是后端最后报告的那个状态，直到状态查询或事件流带回真正的结果——在这里就把它标成 `cancelled`，是 Gateway 在编造一个没人告诉过它的结果。已结束的 job 返回 409（请求与状态冲突），节点不具备中断能力时返回 501（`cancel_unsupported`），而不是笼统的 500——后者会让调用方跑到我们这边找问题。
6. **产物的公开 id 与后端路径无关。** 后端用 `filename`+`subfolder`+`type` 三元组定位产物，那是通往它自己磁盘布局的一条路径。这个三元组绝不作为标识符抵达调用方：`artifact_id` 在列举时铸造、经由存储解回，因此调用方无法伪造一个指向本次运行没有产出的文件的 id。id 在多次列举之间稳定——每次调用铸一套新的，会让每轮轮询都把存储撑大一点。
7. **产物下载走批量槽，且不落地。**批量槽忙时下载会等待，不再立即 429。 `OPERATION_ARTIFACT_LIST` 是有界回复，走推理槽；`OPERATION_ARTIFACT_OPEN` 流出整个响应体，走批量槽，两类槽在隧道里物理隔离，一次大的下载挤不掉推理。前门用 `io.Copy` 直通转发，本进程从不完整持有一个产物，背压经由同一次读取抵达 Agent。回显进 `Content-Disposition` 的文件名先被清洗：目录部分、CR、LF、引号与控制字符一律移除而不是转义——那个名字来自后端，并经由工作流自己的保存节点前缀最终来自调用方。
8. **job 表在内存里，且有界。** 上限 `httpapi.DefaultMaxJobs`（10000），超出逐出最旧的一条；内存条目在副本重启时丢失，内存表不跨副本共享；配置控制面持久化后，已落库历史保留，非终态路由绑定可由后台恢复器读回（第十一条）。持久化属于控制面的 `jobs` 表，写入时机、失败语义与状态机的设计见 [ControlPlane STATUS 的「Job 持久化契约」](../aiServeWeaveControlPlane/STATUS.md#job-持久化契约j01j08-实现与边界)——核心原则是这条持久化链路是旁路记录，不能让控制面变成推理请求路径上的同步依赖，第十条约束是这条原则的具体落实。job 按租户隔离：不属于本租户的 job id 与不存在的 job id 得到同一个 404，产物 id 同理——产物就是生成出来的图像本身，那是这整个界面里最要紧的一处泄露。逐出一个 job 时，解析到它的产物 id 一并删除，否则被逐出的 job 的产物会留在一张不再受任何东西约束的表里继续可下载。
9. **后台同步器代替不再轮询的调用方推进 job。** `httpapi/jobsync.go` 的 `jobSyncer` 周期性向每个非终态 job 的节点问一次状态，实现在 `jobStore.dueForSync`/`syncSucceeded`/`syncFailed` 上；没有它，一次没人继续轮询、也没人挂着 SSE 的运行会永远停在最后被观测到的状态，即便后端早已跑完。它在三个维度上同时有界：`SyncBatchSize`（默认 200）限定一轮问多少个 job，`SyncConcurrency`（默认 8）限定同时问多少个，`SyncCallTimeout`（默认 10s）限定单次询问能挂多久；一轮必须跑完才安排下一轮的计时器（默认间隔 `SyncInterval` 5s），因此从不重叠、慢一轮只会推迟下一轮而不会堆积。节点消失时 `NodeRuntime.snapshot` 返回 `*runtime.RuntimeError{Code: ErrorConnection}`，这是预期内的失败，不当错误记日志、也不改 job 状态——README「state 是最后观测状态」在这里必须继续成立，一个节点短暂不可达不是运行本身发生变化的证据；连续失败会按 `syncFailures` 翻倍退避（上限 `SyncMaxBackoff`，默认 5 分钟），一个持续消失的节点因此被越问越少，而不是每轮都问。任何一次前台观测（状态轮询或 SSE 事件，两者共用 `jobStore.update`）都会清空这份退避：既然确实有什么触达到了它，此前的惩罚期就不再成立。`Server.Close` 停止这个后台循环并等待正在进行的一轮跑完——本身已被批次、并发与超时三重限定，因此这个等待有界，main.go 在 HTTP 监听器停止、隧道被拆除之前调用它，避免对着一条正在有意关闭的隧道打出一串「node is not connected」告警。
10. **后台持久化器把 job 记录写进控制面，且从不与推理路径同步。** `httpapi/jobpersist.go` 的 `jobPersister`（STATUS.md 的 J05）在 `submitRun`、`jobStatus` 轮询与 SSE 终态写入这三处观测点之后被非阻塞地 `nudge()` 提醒，但它自己的写入永远在另一个协程里进行——202、轮询响应、SSE 帧都在持久化调用返回之前就已经发给调用方。一个 job 需要持久化的条件是 `job.needsPersist()`：`persisted` 为 false（从未确认过 `CreateJob`），或 `persistedSeq < ObservedSeq`（已确认的落后于本副本最新的观测）；`ObservedSeq` 只在 `jobStore.update()` 里因 State 或 ErrorSummary 真正变化才自增，一次只确认同一状态的轮询不会触发一次白白的持久化写入。**结果不明时的重试只会针对同一个 job id 与同一份路由绑定再问一次控制面，绝不重新提交给节点、也绝不铸造新 job id**——`jobPersister` 唯一一个形似 `scheduler` 的依赖是 `artifactOpener`（P04 起为把产物字节复制进对象存储而存在），已经收窄到 `OpenArtifact` 这一个方法，类型里没有任何地方能发起 `Submit` 或派发，架构上就做不到重新提交，这正是 STATUS.md「结果未知时不盲目重提」在代码里的落实。批次、并发与超时的三重有界与退避机制与 `jobSyncer`同构，但用独立的 `persistFailures`/`nextPersistAt` 记账：控制面不可达与节点不可达是两个互不相关的故障域，合用一套退避会让一处故障拖住另一处本该继续的重试。`dueForPersist` 刻意不排除终态 job——一次运行的最终状态恰恰是最不该丢失的记录，也是 `jobSyncer` 自己的轮询在 job 到达终态那一刻起就不再覆盖的情形。**这是尽力而为的旁路，不是可靠队列**：重试状态存在 `jobStore` 自己的记账里，与内存 job 表其余部分同样在进程重启时丢失、同样受 `DefaultMaxJobs` 逐出上限约束——一个还没来得及持久化就被逐出的 job，这次持久化机会随之消失，这是已知且如实记录的限制，不是靠着承诺"不会丢"蒙混过去的隐患。
11. **后台恢复器在重启后找回非终态 job 的路由绑定，且从不发明结果。** `httpapi/jobrecover.go` 的 `jobRecoverer`（STATUS.md 的 J06）周期性地就 `scheduler.WorkflowCapableCandidates()` 报告的每一个当前已连接节点/runtime，向控制面问一句「我欠这个路由绑定什么」（`JobRecoveryClient.ListActiveJobsForRoute`），并用 `jobStore.recoverIfMissing` 把本副本尚不知道的 job 补回内存表——这正是重启后 `job.Candidate`（节点/运行时标识）与 `job.RunID`（后端运行标识）失而复得的地方，且从不序列化任何连接对象：`NodeRuntime` 本就在每次调用时重新按 (nodeID, runtimeID) 解析节点（见隧道那边的 `node_runtime.go`），恢复回来的 `Candidate` 不过是它一直以来的那两个字符串。恢复到的 job 会把 `ObservedSeq`/`persisted`/`persistedSeq` 播种为控制面已有的值，而不是从零开始——否则 `jobPersister` 头几次真实观测会因为本地序号"看起来更旧"而被控制面无声丢弃。**恢复的执行权刻意不是排他的**：这个节点/runtime 连接到的任何副本都可以恢复并操作同一个 job，多个副本各自独立同步或持久化同一个 job 在构造上就是安全的——控制面的 `observed_seq` 单调门槛（见 ControlPlane README「Job 持久化契约」）本就无需协调即可化解并发写入，这里没有锁要拿，因为没有什么需要锁来保护。**一个再也没有重新连接到任何副本的节点不会被当作失败处理**：本恢复器从不主动为一个够不着的 job 编造状态，该 job 只会停在最后观测到的记录上，与本 README 一贯反对"编造一个没人告诉过它的结果"的立场一致。
12. **产物字节可选地被复制进对象存储，下载优先读它。** `objectstore` 包（STATUS.md 的 P04）是一个 `Backend` 接口加三个实现——`local`（单机磁盘）、`s3`（S3-compatible，含 MinIO/Ceph RGW 等自建网关）、`webdav`（群晖/QNAP/TrueNAS 等只有 WebDAV、没有 S3 网关的 NAS）——由 `-artifact-storage=local|s3|webdav` 选择，留空则完全关闭这条路径，产物仍旧只能从产出它的节点实时拉取，与 P04 之前的行为完全一致。开启后，`jobpersist.go` 的 `jobPersister.persistArtifacts` 在上报产物元数据之前先经 `persistArtifactBytes` 把字节从节点拉到配置的后端：`countingReader` 包着 `io.TeeReader` 在 `objectstore.Backend.Put` 读取的同一遍里完成 SHA-256 与字节计数，不多读第二遍；存储 key 由 `path.Join(tenantID, jobID, artifactID)` 派生——用 `path.Join` 而不是字符串拼接，是因为未配置鉴权的部署（`-api-keys` 与 `-control-plane-addr` 都留空）请求不带租户，空 `tenantID` 直接拼接会产出一个开头的 `/`，被 `objectstore` 的 key 校验当绝对路径拒绝，这是一次真实撞上过的 bug，由端到端集成测试抓到。字节复制失败时**完全不发起 `CreateJobArtifact` 调用**，而不是退化成仅报元数据——控制面绝不能记一个尚不存在的 `StorageKey`；失败与产物元数据上报共用同一套按 `artifactPersistFailed` 计数的退避重试。哈希、大小、内容类型与存储 key 随 `CreateJobArtifact` 一起上报（详见 ControlPlane README 对应小节），但 `StorageKey` 从不出现在任何租户可见的响应里——一个 `types.JobArtifactResponse` 被 `getJobHistory`（租户侧）与内部列举接口共用，因此只携带 SHA256/SizeBytes/ContentType 这些描述租户自己文件的字段，存储后端的内部寻址与节点 id 一样不该被租户看到。`downloadArtifact` 只在 `jobStore` 的产物记录已经带有 `StorageKey` 时才尝试 `Backend.Open`，任何失败（含未找到）都直接回退到一贯的节点实时拉取，而不是把一次存储故障变成一次调用方无计可施的错误。字节复制用独立的 `ArtifactCopyTimeout`（默认 5 分钟）而不是 `CallTimeout`（默认 3 秒）：后者是为一次 JSON 往返设计的，套用在搬运真实文件字节上会把大产物的复制提前掐断。S3 一侧默认关闭 SDK 较新的 `aws-chunked` 结尾校验和并改用 `UNSIGNED-PAYLOAD` 签名——前者是 AWS 专有扩展、不是每个 S3-compatible 服务端都支持，后者是让流式上传不必先整体缓冲来算载荷哈希的代价，两者都是为了兼容本包真正瞄准的非 AWS 服务端而做的取舍。新增的两个依赖——`aws-sdk-go-v2`（S3-compatible 客户端）与 `studio-b12/gowebdav`（WebDAV 客户端）——仅被这个包引用，不影响 Agent/Registry 的最小依赖线；S3 与 WebDAV 的凭据一律经 `-artifact-storage-s3-access-key-id-file` 等 `-xxx-file` flag 从文件读取，不作为明文 flag 值出现在进程列表里，任何可能泄漏它们的错误文本都先经 `runtime.Redact` 清洗。保留期清理见第十四条；输入上传的隧道协议层与 HTTP 前门见第十三条。
13. **输入文件在同一次 HTTP 请求内原子完成上传与提交，不做跨节点重试。** `common/workflowtemplate` 新增 `InputFile` 输入类型（STATUS.md 的 P04），值不是 JSON——调用方带外提供字节，因此不可能像字符串输入那样夹带图结构；`Input.Default` 对 `InputFile` 类型直接被 `Validate` 拒绝，因为一个静态默认文件引用没有实际上传与之对应。`workflow.Template.Bind` 的签名相应拆成 `(values, files) (graph, pending, err)`：标量输入照旧当场写进图，`InputFile` 输入既不写图也不报错，而是作为 `PendingFile`（携带 Name/Node/Field/Filename/Size）回报——它对应哪个节点字段，在选定节点、字节真正上传过去之前根本无从知道。`httpapi.submitRun` 因此按请求的 `Content-Type` 分叉：不含文件的 `application/json` 走法与 P04 之前完全一致；含文件的 `multipart/form-data`（`inputs` 表单字段携带同样的 JSON、其余具名分片是文件本身）由 `parseRunRequest` 经标准库 `ParseMultipartForm` 解析——大分片按阈值溢写临时磁盘而不是无界驻留内存，这是在"纯流式解析 multipart 会禁止先收集完整的 headers 再决定上传目标节点"与"绝不无界缓冲"这两条约束之间选的折衷，注释里写明了取舍。有 `pending` 文件时，`submitWithFiles` 挑选 `scheduler.WorkflowCapableCandidates()` 的第一个候选，经新增的 `scheduler.UploadInput`（复用 `OpenArtifact` 的流式纪律，边读边送）逐个把文件推给它，用返回的 `InputRef` 经 `workflow.SetGraphField` 补全图，再用新增的 `scheduler.SubmitWorkflowTo` 提交给这同一个候选——**全程不重试**：`SubmitWorkflow` 原有的跨候选重试循环在这里不安全复用，换一个候选意味着刚上传到前一个候选的文件根本不在它会去找的地方，对每个可能重试到的候选都重新上传一遍，是这个 API 主动放弃、而不是悄悄掩盖的取舍，其代价与"单次请求原子提交"的设计选择直接对应。这条链路的隧道协议层——`OPERATION_INPUT_UPLOAD`（复用既有帧结构，见隧道 README「payload 编码约定」一节）、`tunnelserver.NodeRuntime.UploadInput`（走批量槽，边读边送）、Agent 侧 `dispatch.go` 的 `chanReader` 流式转发、`comfyui.Runtime.UploadInput` 经 `POST /upload/image` 落盘——已在更早一轮落地；本轮补上的是 `workflow`/`httpapi` 这一层，使其从"Gateway 能把字节送进 ComfyUI"变成客户端真正可用的端点。
14. **产物按类型区分保留期，到期由第四个后台循环清理，字节先于元数据行消失。** `httpapi/artifactcleanup.go` 的 `artifactCleaner`（STATUS.md 的 P04）是继 `jobSyncer`（J02）、`jobPersister`（J05）、`jobRecoverer`（J06）之后的第四个 `run()`/`tick()`/`Stop()` 后台循环，仅在 `Config.ArtifactCleanupClient` 非空（即控制面持久化已启用）时启动，与前三者同一条"未配置就整体不跑"的规则。它按 `Config.ArtifactRetention`（output 类型，默认 30 天）与 `ArtifactPreviewRetention`（temp 类型，默认 24 小时）两条各自独立的保留期分别向控制面新增的 `GET /internal/v1/job-artifacts/expired` 发问——这正是"预览图单独处理"的落实方式：不是给预览产物另开一条持久化或存储路径，只是给它一条短得多的到期线，P04 Stage 2 已有的持久化写入路径完全不变。`tick()` 逐类型调用 `sweepType`，对每一条到期记录调用 `reap()`：**先删对象存储里的字节（`objectstore.Backend.Delete`），只有这一步成功才继续删控制面那一行元数据**——顺序反过来会在删除失败时留下一行指向已经消失的字节的记录，而现在的顺序失败时最坏情况是留下一份没人再指向的孤儿字节，两者中显然是后者代价更小；`StorageKey` 为空（产物从未被复制进对象存储，或复制发生在启用对象存储之前）时跳过存储删除、只删行，这与 `downloadArtifact` 遇到空 `StorageKey` 时的处理是同一条判断。一条产物删除失败（无论是存储侧还是控制面侧）不影响同一轮里其余产物的清理，失败的那条留给下一轮 `Interval`（默认 10 分钟）自然重试，不是一次显式退避——到期产物的清理本就不是时间敏感操作，下一轮自然重试与专门实现一套退避策略相比是同等有效但更简单的选择。`main.go` 新增的 `-artifact-cleanup-interval`/`-artifact-retention`/`-artifact-preview-retention` 三个 flag 留空时各自退回上述默认值。`controlplaneclient.GatewayPersister` 同时满足 `httpapi.ArtifactCleanupClient`（新增）——与它已经满足的 `JobPersistClient`/`JobRecoveryClient` 是同一个适配器上追加的第三个接口，理由不变：`httpapi` 不能反向导入 `controlplaneclient`。`controlplaneclient.call()` 相应新增对 `http.StatusNoContent` 的识别——`DeleteJobArtifact` 是这条客户端目前唯一一个成功时不带响应体的调用，之前的 switch 只认 200/201，会把它的 204 错判成 `ErrOutcomeUnknown`。**已知边界**：输入上传的字节从不落盘到控制面或对象存储（P04 Stage 3 选择的"单次请求原子提交"架构决定了这一点），因此本条清理逻辑只覆盖已持久化的输出产物。上传文件的格式/内容类型校验见第十五条。
15. **上传文件校验分两层：文件名扩展名先过滤，再嗅探真实字节。** `httpapi/uploadformat.go`（STATUS.md 的 P04，补上"格式与大小限制"里大小限制之外、此前一直留白的格式那一半）在 `parseRunRequest` 解析 multipart 分片时先用 `validateUploadFilename` 按扩展名（大小写不敏感，`Config.AllowedUploadExtensions`，为空退回 `DefaultAllowedUploadExtensions` 的图片/视频/音频常见格式，没有关闭这项检查的开关，与几行之外的 `MaxWorkflowUploadBytes` 一样）拒绝明显不对的文件——这一步不读文件的一个字节，因为此刻甚至还不知道会不会选中一个能处理工作流的节点。第二层在 `submitWithFiles` 真正开始转发字节之前：`validateUploadContent` 用 `net/http.DetectContentType` 嗅探最多 512 字节（与该函数自己文档声明的窗口一致，因此无论文件大小如何都是一次有界读取，符合"任何一跳都不得无界缓冲"），核对结果是否落在这个扩展名该有的类别前缀里（`image/`、`video/`、`audio/`）——**这张"扩展名→类别前缀"表刻意不放进 `Config`：它编码的是格式本身长什么样，不是部署策略**，一个改名成 `.png` 的可执行文件即使通过了第一层的文件名检查，也会在这里因为嗅探结果不是 `image/*` 而被拦下。一个部署往 `Config.AllowedUploadExtensions` 加进这张类别表里没有的扩展名（比如某种不透明的二进制模型格式）时，第二层对它直接跳过，只凭扩展名放行——不透明的二进制格式本就没有一个统一的字节特征可供比对，强行套一个错误的类别只会制造假阳性。嗅探不消耗字节：`validateUploadContent` 返回的 reader 用 `io.MultiReader` 把已经读出的探测窗口接回原始流的前面，下游收到的仍是完整、逐字节不变的文件。两层校验的失败都会在 `errUnsupportedUploadFormat` 上打上标记，`submitRun` 据此在 `submitWithFiles` 返回的错误进入通用的 `handleDispatchError`（会把未识别错误一律映射成 500）之前拦下它，改答 400——这是调用方的输入问题，不是节点或后端的错。`main.go` 新增的 `-workflow-upload-allowed-extensions`（逗号分隔）留空时退回默认列表。

`-workflow-source=file`（默认）下，`-workflow-templates` 接受逗号分隔的文件或目录（目录下取 `*.json`，其余忽略），留空则不注册任何模板，此时提交一律 404。清单形如：

```json
{
  "id": "text-to-image",
  "inputs": [
    {"name": "prompt", "node": "6", "field": "text", "type": "string", "required": true, "max_length": 2000},
    {"name": "width", "node": "5", "field": "width", "type": "integer", "default": 1024, "min": 64, "max": 2048}
  ],
  "graph": { "…": "ComfyUI 导出的 API Format 工作流" }
}
```

`-workflow-source=controlplane`（P03）下改由控制面管理版本，见下一节；两种来源构建的是同一个 `workflow.Registry`，走同一条 `workflow.Handle` 读取路径，`submitRun` 与目录渲染都不需要知道背后是哪一种。文件模式加载的模板 `Version` 字段恒为空字符串，`job.WorkflowVersion` 相应记录为空——它从未被版本化，不该在 job 记录里声称一个自己没有的版本。

README 顶层「ComfyUI 任务 API」列出的六个端点已全部落地。产物列表这一步顺带扩了隧道契约：新增 `OPERATION_ARTIFACT_LIST`（`RunRef` 进、`ArtifactList` 出，走推理槽），`runtime.WorkflowRuntime` 相应新增 `Artifacts` 方法——ComfyUI 适配器早有这个实现，此前停在适配器里过不了隧道。

16. **任务时长/成功率/OOM/产物传输四项指标各只有一个记录点，不在多个调用方重复统计（STATUS.md 的 A06）。** `jobStore.update` 是 `jobSyncer`、`jobStatus` 轮询与 SSE 终态写入三条路径共用的唯一写入口，且早已用 `ObservedSeq`（第十条）分辨"真实变化"与"重复轮询"——`gateway_workflow_jobs_total`/`gateway_workflow_job_duration_seconds`/`gateway_workflow_job_oom_total` 就利用这同一个判断，只在一个 job **从非终态第一次转入终态**的那一次 `update` 调用里记录，此前所有非终态 `update` 与此后所有重复报告同一终态的 `update` 都不再记。时长取 `now - job.CreatedAt`（提交到终态的墙钟时间），不是后端自己上报的 `StartedAt`/`FinishedAt`——ComfyUI 适配器目前从不填充这两个字段，取 Gateway 自己记录的提交时间是唯一可靠的起点。OOM 计数完全依赖 `runtime.WorkflowStatus.OutOfMemory`，该字段由 ComfyUI 适配器对 history 的 `exception_type`/`exception_message` 做文本匹配设置（`common/runtime/workflow/comfyui/runtime.go` 的 `looksLikeOutOfMemory`），Gateway 侧只负责在终态转换时读取、从不重新判断。产物传输的两个指标记在 `jobpersist.go` 的 `persistArtifactBytes` 里，与它本就在做的 `countingReader` 字节计数共用同一次读取，不为指标多读一遍产物。三者的记录器都通过 `*recorder`（`jobPersistConfig.Metrics`/`jobStore.metrics`）注入，为 `nil` 时安全退化为不记录——多数测试与任何未接入 `-metrics-addr` 的部署都是这个状态。
17. **ComfyUI 队列深度记在 Agent 侧，不在 Gateway 这份目录里；对象存储用量记在控制面。** 队列深度只有持有真实隧道连接、能直接问 ComfyUI `GET /queue` 的那一侧才知道，因此 `comfyui_queue_running`/`comfyui_queue_pending`（`runtime_id` 标签）由 `common/runtime/workflow/comfyui` 适配器记录，复用 `Status`/`Cancel` 本就会发起的 `GET /queue`，不为指标新增任何请求——见 [Agent STATUS](../aiServeWeaveAgent/STATUS.md#当前实现)。对象存储用量故意不做成 Gateway 侧的运行时累加计数器：Gateway 的 job/产物状态是有界内存、副本重启即丢（第八条），一个"上传 +size、清理 -size"的计数器会在每次重启后静默归零，却不影响对象存储里真实躺着的字节——因此改为控制面按 STATUS.md 的 A06 定期对 `job_artifacts` 表做 `SUM(size_bytes)`（只算 `storage_key` 非空的行），产物元数据本就持久化在那里，是这个数字唯一权威的来源；见 [ControlPlane STATUS](../aiServeWeaveControlPlane/STATUS.md)。
18. **`listArtifacts`/`downloadArtifact` 在本地未命中时回退到控制面（STATUS.md 的「Gateway 故障切换收尾」）。** J06 的 `jobRecoverer`（第十一条）只恢复非终态 job 的路由绑定，从不触及产物；一个终态 job 从跑它之外的副本被访问，或本副本重启后被问起，此前会直接 404——即使控制面早已持久化了这个 job 与它的产物。`httpapi/artifacts.go` 新增的回退不改变本地命中路径的任何行为，只在 `h.jobs.get`/`h.jobs.artifact` 未命中、且配置了 `Config.ArtifactRecoveryClient` 时才生效：`downloadArtifact` 按产物的裸公开 id（下载请求携带的唯一标识符，没有 job id）向控制面新增的 `GET /internal/v1/artifacts/{artifact_id}` 发问（`ArtifactRoute`），拿回 `StorageKey` 与所属 job 的 `NodeID`/`RuntimeID` 后照旧走"先试对象存储、失败再实时拉取"的既有逻辑；`listArtifacts` 先用 `JobExists` 确认 job 存在（用于把"job 不存在"与"job 存在但零产物"分开），再用既有的 `ListJobArtifacts`/`GetJob` 读回此前某次列举已经铸造、控制面已确认的产物 id——**绝不重新铸造一套新 id**，也绝不为此直接联系节点，因为这条路径存在的意义正是本副本可能压根没有通向该节点的活路由。恢复到的记录**不缓存进 `h.jobs`**：它在 `h.jobs.byID` 里没有可供一同逐出的所属条目，缓存会让它无边界地活得比这张表自己的逐出机制所能追踪的任何东西都久，代价是同一个"外来"产物每次下载都会再问一次控制面。一次从未被 `listArtifacts` 列举过的 job（异步 Job API 的调用方从未主动列举过产物）在任何副本上都无法恢复——这不是本条修的缺口，产物 id 本就只在列举那一刻铸造。`controlplaneclient.GatewayPersister` 新增第四个接口 `httpapi.ArtifactRecoveryClient`，与它已经满足的 `JobPersistClient`/`JobRecoveryClient`/`ArtifactCleanupClient` 是同一个适配器上追加的第四个。**已知边界**：终态 job 的产物下载依赖它此前确实被某个副本列举并成功持久化过（`persistArtifacts`，第十条/十二条）；一个刚完成、尚未轮到下一轮 `jobPersister.tick` 或复制仍在失败重试窗口内的产物，切换副本后依旧会短暂拿不到。

## 请求日志中间件与推送（P09/C28）

Gateway 进程的 JSON 日志输出到标准输出。Compose 将容器输出同时写入宿主机日志文件，见 [部署日志说明](../../deploy/README.md#服务日志文件)。Console 请求检索使用下述控制面记录。

`withLogging` 为 Nginx 入口关联额外记录 `edge_request_id`。它接受单个 32 位十六进制 `X-Edge-Request-Id`，仅用于和 Gateway 铸造的 `request_id` 一起写入进程日志。客户端继续通过 `X-Request-Id` 获得 Gateway ID。入口 ID 的查找方式见 [Nginx 和 Gateway 日志关联](../../deploy/README.md#关联-nginx-api-入口和-gateway-日志)。

`httpapi/requestlog.go` 与 `httpapi/requestlogpush.go` 是 Gateway 一侧对 STATUS.md P09/C28（请求与错误检索）的实现：把一次已完成、已鉴权的前门请求，采集成可检索的脱敏元数据，异步批量推送给控制面。

1. **中间件插在鉴权之后、限流之前。** 完整链路是 `observe → withLogging → auth.middleware → requestLogMiddleware → rateLimit → mux`。放在 `auth.middleware` 之后，使 `IdentityFrom(ctx)` 已经就绪，不需要跨中间件共享指针；中间件包裹 `rateLimit` 与 `mux`，因此限流拒绝与业务 handler 的最终状态码都能被捕获。只对推理前门生效，`requestLogEndpoint` 把路径映射成封闭短名：`/v1/models`→`models`、`/v1/chat/completions`→`chat`、`/v1/embeddings`→`embeddings`、`/v1/responses`→`responses`、`/v1/images/generations` 与 `/v1/images/edits`→`images`、`/v1/messages`→`messages`、`/v1/messages/count_tokens`→`messages_count`、`/v1/audio/transcriptions`→`transcriptions`、`/v1/audio/translations`→`translations`、`/v1/rerank`→`rerank`、`/api/chat`→`ollama_chat`、`/api/generate`→`ollama_generate`、`/api/embeddings`→`ollama_embed`、Gemini 的 `generateContent`/`streamGenerateContent`→`gemini_generate`、`embedContent`/`batchEmbedContents`→`gemini_embed`、`GET /v1beta/models`→`models`（Gemini 路径带模型名，按形状匹配；`countTokens` 不派发，不记录）。取值刻意不照搬指标或用量账本的名字：控制面 `request_logs.endpoint` 是 `VARCHAR(16)`，`anthropic_messages` 放不下，用短名就不需要迁移。其余路径（工作流 Job、产物下载、从不派发的 Ollama 模型管理路由等）直接跳过，不占用缓冲区容量。key 的展示形式与鉴权取同一把 key（`requestKey`），因此 `/v1/messages` 与 `GET /v1/models` 经 `x-api-key` 认证、Gemini 路由经 `x-goog-api-key` 或 `?key=` 认证的请求同样带展示形式。`h.requestLogs` 为 `nil`（未配置控制面推送）时中间件是纯粹透传。
2. **状态码到 outcome 的封闭映射。** `outcomeForStatus` 是只依赖状态码的纯函数，不读取、不拼接任何业务错误文本，因此 `chat.go`/`responses.go`/`embeddings.go`/`models.go` 都不需要为支持请求检索而改动：

   | 状态码 | Outcome |
   | --- | --- |
   | 2xx | `ok` |
   | 400 | `invalid_request` |
   | 401 | `unauthorized` |
   | 403 | `forbidden` |
   | 404 | `not_found` |
   | 429 | `rate_limited` |
   | 500 | `internal` |
   | 502/503/504 | `upstream_unavailable` |
   | 其他（含客户端提前断开、状态码未写出） | `error` |

3. **有界缓冲、批量异步推送，从不重试。** `requestLogPusher` 用一个容量 10000（`DefaultRequestLogBufferSize`）的有界 channel 承接中间件产生的记录；后台协程按攒够 500 条（`DefaultRequestLogBatchSize`）或每 5 秒（`DefaultRequestLogFlushInterval`）——以先到者为准——把一批推给控制面的 `POST /internal/v1/requestlogs`（`controlplaneclient.RequestLogsClient`）。**channel 满时丢弃新记录，同时对指标 `gateway_request_log_dropped_total` 自增，不阻塞正在处理的推理请求**——这是「任何一跳都不得无界缓冲」这条安全要求的落实，请求记录是诊断性数据，允许极端负载下的少量丢失。推送失败时丢弃该批中尚未送达的记录，不重试。Gateway 优雅停止时对现有缓冲做一次尽力而为的 flush，不保证清空。
4. **上报字段。** 每条记录都有 `request_id`（`common/reqid` 铸造，同时是控制面 `request_logs` 表的主键，天然防重）、`tenant_id`、`apikey.Display(key)` 的展示形式（前缀 + 明文前 8 位，不存完整 key 或哈希）、封闭 `endpoint` 枚举、原始状态码、`Outcome`、耗时毫秒数与创建时间。不记录请求体、响应体、Prompt 片段或鉴权头。
5. **请求模型和排错信息。** 解析出模型时，无论请求成功或失败，都上报客户端指定的 `model`（≤128 字节）。`prepareRequest`（Messages、Chat、Responses）和 embeddings、rerank、images、音频、Ollama、Gemini 的处理器通过 `noteRequestModel` 记录该值。模型名或错误信息经 JSON 编码后让批次超过控制面的 256 KiB 请求体上限时，客户端会拆分批次。状态码 ≥ 400 的请求另记下列排错信息。
   - `error_code`、`error_message`：答复客户端的错误码与错误信息（≤64、≤512 字节）。中间件用 `requestLogWriter` 保留错误响应的前 4KB，按 OpenAI、Anthropic、Ollama、Gemini 四种错误体形状解析，因此任何写出错误体的路径都不用改。错误码优先取派发分类给出的码（`model_not_found`、`model_unavailable`、`internal_error`、运行时错误码等）；没有时取错误体里的 `code`，再没有就取 `type`。
   - `error_detail`：派发失败背后的服务端错误，也就是 `dispatchErrorDetails` 写进日志的那个 `err.Error()`（≤1024 字节）。客户端只看到 "internal error" 这类泛化信息，排错需要这一项。`handleDispatchError`、`handleAnthropicDispatchError`、`handleOllamaDispatchError`、原生 Messages 的派发错误和上游错误透传都会调用 `noteDispatchError`，以第一次记下的为准。

   所有截断都在 rune 边界上进行。对话推理流在发出 HTTP 200 后失败时，请求检索保留 `status_code=200`，并按流终态写入 `outcome`、请求模型、固定 `stream_*` 错误码与文案。上游异常和超时归为 `upstream_unavailable`，上游限流归为 `rate_limited`，客户端取消、写出失败、开流后拒绝及 Responses `response.incomplete` 归为 `error`。流输出和上游错误正文不入请求检索。原生 Messages 的详细诊断仍可按 `request_id` 查询 Gateway 的 `native Messages relay failed` 日志。控制面沿用现有字段和检索筛选。

6. **Messages 请求体解析（2026-11-24）。** `POST /v1/messages` 在运维检索的 `error_detail` 中记录脱敏原因：空请求体、提前结束、JSON 语法或类型错误及字节位置、多个 JSON 值、读取失败或超过大小上限。声明 gzip 时记录固定的 gzip 标记，不记录请求正文或解析器原始错误。校验首个 JSON 值后的内容时若触发大小上限，也返回 413 `request_too_large`。其余 JSON 解析失败继续返回 400 `invalid_request_error`。Gateway 默认测试通过，生产部署待验收，已有请求记录无法补写此次解析详情。

   `POST /v1/messages` 和 `POST /v1/messages/count_tokens` 的提前结束详情区分 HTTP 请求体读取中断与 JSON 文档不完整，并记录实际读取的字节数及已知的 `Content-Length`。判断基于 Gateway 这一跳收到的 HTTP 请求，客户端仍收到原有的 400 错误。生产部署待验收。

请求日志另外记录两项毫秒耗时。`queue_wait_ms` 累加请求在 Gateway 共享队列和 Agent 本地准入队列中的等待，覆盖成功、排队超时及收到计时的失败请求。`claude_cli_ms` 累加 Agent 回报的 Claude Code CLI 回合经过时间，包含 CLI 启动和上游响应等待。两项都按实际观测上报，Agent 断线或请求取消时可能收不到最后一段计时。

控制面侧的表结构、内部推送端点幂等性、两个检索端点与保留期见 [ControlPlane STATUS「请求日志检索（P09/C28）」](../aiServeWeaveControlPlane/STATUS.md#请求日志检索p09c28)。

## 按租户/模型的持久化用量账本（STATUS.md 的 P2）

`httpapi/usageledger.go`、`httpapi/usageledgerpush.go` 与 `httpapi/ratelimit.go` 的 `recordUsage`/`ledgerUsage`，是 Gateway 一侧对 STATUS.md「按租户/模型的持久化用量账本」的实现：取代 `gateway_tokens_total`（每次副本重启即归零、且不带模型维度）成为供结算流程读取的依据。

1. **单一入账点。** 各协议前门（OpenAI Chat、Embeddings、Responses、Anthropic Messages、Ollama 原生 chat/generate/embeddings、Gemini 原生 generate/embed，账本取值 `gemini_generate`、`gemini_embed`）在得知一次请求的 `runtime.Usage` 后，都调用同一个 `h.recordUsage(ctx, usage, elapsed, endpoint, model)`——与它已经承担的「记指标、扣配额」职责相同的那一个函数，新增的 `endpoint`/`model` 只流向账本，从不进入 Prometheus 标签（原因见 `metrics.go` 关于模型基数的说明）。`model` 从不是客户端自由文本：这两个参数只在派发成功路径上被传入，此时调度器早已把请求解析到一个 `modelroute` 别名上。音频转录不计量，账本里没有它的 `endpoint` 取值。rerank 与图像生成（`rerank`、`image_generation`）只在后端上报用量时记账，目前只有百炼。
2. **两个条件跳过入账，而不是写入一条空记录。** 既没有 token 也没有图像张数、视频秒数的用量（部分后端在中间 chunk 上不上报用量）与没有解析出租户身份的请求（未启用鉴权的部署没有可记账的租户）都直接返回，不占用推送缓冲。
3. **Redis 持久暂存与补报。** 同时配置控制面与 `-redis-addr` 时，Gateway 最多等待 250 毫秒将完成的用量写入 Redis Stream `aisw:{usage-ledger}:pending`。使用 Redis 6.2+ 并开启持久化，Compose 已配置 AOF `appendfsync always`。任一副本可领走超过一分钟未确认的记录，控制面成功处理后才确认并删除。临时推送失败按退避重试，不因重试次数丢弃已暂存的记录。控制面持续拒绝的单条记录移入 `aisw:{usage-ledger}:rejected`（最多 5000 条），其余记录继续入账。
   - 待推送 Stream 最多保留 10 万条，已入列的记录不淘汰。Redis 写入失败或队列满时退回原有有界内存推送器，并增加 `gateway_usage_outbox_stage_failed_total`。内存最多接收 10,000 条，另有最多同量级等待重试，失败有界重试。无 Redis 配置时直接使用该内存路径。
   - `gateway_usage_ledger_push_failed_total` 统计控制面推送失败，`gateway_usage_ledger_dropped_total` 统计隔离或丢失导致未入账的记录。Prometheus 可加载 [用量账本告警规则](../../deploy/usage-ledger-alerts.yml)。
4. **按 `request_id` 去重。** `RequestID`（`common/reqid` 铸造）是控制面 `usage_records` 的去重依据：一次被重试的批量推送第二次到达时被跳过，不会让同一次请求的用量被计两次。重发沿用首次的 `CreatedAt`；控制面开启计费时另外按 `id` 跨分区查找，见控制面文档。
5. **复用与请求日志相同的控制面连接。** `-control-plane-addr`/`-control-plane-token`（或 `AISW_CONTROLPLANE_TOKEN` 环境变量）驱动 `controlplaneclient.UsageLedgerClient` 推送到 `POST /internal/v1/usagerecords`；未配置控制面的部署，账本整体关闭（`h.usageLedger` 为 `nil`），不新增独立的地址/令牌配置项。
6. **带上 key。** 记录附身份里的 `KeyID`（线上字段 `key_id`，为空时省略），控制面据此归属到 key 与其创建者。旧控制面拒绝未知字段，会把整批当内容错误丢弃，因此**须先升级控制面，再升级 Gateway**。
7. **计量项明细（2026-11-16）。** 记录带 `Details`（计量项名称 → 数量，规则在 `common/pricing`）与 `Attributes`（包含请求使用的凭据归属或 Claude 缓存时长等计费属性），线上字段 `details`、`attributes`，为空时省略；控制面据此按缓存读取、缓存写入（含 1 小时）与推理分别计价，见[按 token 计价](../../docs/billing-token-pricing.md)。来源：`runtime.Usage.Details`（Anthropic `cache_read_input_tokens`、`cache_creation_input_tokens`、`cache_creation.ephemeral_1h_input_tokens`；OpenAI Chat `prompt_tokens_details.cached_tokens`；隧道 `Usage` 的 `details = 5`、`attributes = 6`），`ReasoningTokens` 并入 `output.reasoning`。推送前用 `pricing.SanitizeDetails` / `SanitizeAttributes` 过滤：不合规的项丢弃并计入 `gateway_usage_details_dropped_total`，记录本身照常推送，避免一个后端的异常让控制面拒绝整批。同第 6 点，**须先升级控制面**；控制面认识这两个字段之后，新增计量项不再需要改协议。
8. **原生 Messages 的缓存 token（2026-11-16 修正）。** Claude CLI 桥接的原生 Messages 路径原本只把 `input_tokens` 计为输入，而 Messages API 的 `input_tokens` 不含缓存读取与写入，因此这条路径的缓存 token 从未计入用量、配额与费用。现在 `nativeMessagesUsage` 把三项都计入 `PromptTokens` 并记为明细；透传路径照旧计入每次采样（`iterations`），公开返回的 usage 不变。升级后这条路径的用量会明显增加。

控制面侧的表结构、内部推送端点幂等性、两个结算查询端点（`/admin/v1/usage/summary`、`/operator/v1/usage/summary`）与保留期见 [ControlPlane STATUS「用量账本（STATUS.md 的 P2）」](../aiServeWeaveControlPlane/STATUS.md#用量账本statusmd-的-p2)。控制面开启 `Billing` 后，同一批推送会按「官方价 × 倍率」计价并在入账事务内从预付余额扣费，见 [ControlPlane STATUS「计费与充值」](../aiServeWeaveControlPlane/STATUS.md#计费与充值)。发票不在本服务范围内，由 Dodo Payments 的客户门户提供。

### 余额耗尽返回 402

控制面开启计费后，`POST /internal/v1/apikeys/verify` 的响应对余额已耗尽的 prepaid 租户带 `billing_blocked: true`，`controlplaneclient.Verifier` 把它解码进 `httpapi.Identity.BillingBlocked`。鉴权中间件写入身份之后立即检查它。命中且请求会发起新工作时返回 **402**（GET/HEAD/DELETE 与 `POST /v1/jobs/{id}/cancel` 放行，余额在 job 中途耗尽的租户仍能查看、取消 job 并取回已生成的产物），错误体为 OpenAI 形状，`type` 为 `insufficient_quota`、`code` 为 `insufficient_balance`；与鉴权中间件既有的 401/503 一样，所有前门（含 Anthropic、Ollama 路径）都使用这一种错误形状。检查放在鉴权中间件而不是 `rateLimit`：后者对配额不限的租户整个跳过，而余额耗尽必须拦住每一个租户。key 本身仍然有效，因此是 402 而不是 401——调用方该去充值，而不是去换 key。

生效延迟：余额翻转时控制面在扣费/入账的同一事务里推进吊销 outbox 的 generation，本副本经 `RunRevocationWatch` 在约 1 秒内清空校验缓存；通知通道不健康时退回 `-key-cache-ttl`（默认 30 秒）。从余额耗尽到请求被拒之间，进行中的请求、最长一个 `FlushInterval` 的攒批与这段缓存窗口里的请求仍会被扣费，余额因此可以短暂为负，这是已接受的超额，见控制面文档。

## 工作流模板版本与发布（P03）

`-workflow-source=controlplane` 下，由 `workflowsync` 从 `GET /internal/v1/workflow-templates/current` 拉取整套已发布模板；使用已有 `-control-plane-addr` 和 `AISW_CONTROL_PLANE_TOKEN`（或 `-control-plane-token`），与 P02 路由共用同一套控制面凭据，不增加数据库依赖。结构与 P02 路由完全同构（见下方「控制面管理路由」一节），区别只在发布的形状：路由是单一全局表，模板是多份各自独立版本化的文档，因此这里的回归防护按模板 id 分别追踪版本，整包状态用 `BundleDigest`（对已排序的 `(template_id, revision, digest)` 三元组取指纹）取代路由单一的 `revision`/`digest`。

```bash
mkdir -p ./data/gateway-1
aiserveweave-gateway \
  -workflow-source controlplane \
  -control-plane-addr http://controlplane:8090 \
  -workflow-state-file ./data/gateway-1/workflow-templates.json \
  -workflow-sync-interval 30s \
  -admin-addr 127.0.0.1:8091
```

此模式必须指定可写的状态文件，且不能同时设置 `-workflow-templates`。落盘缓存存放整份 `[]workflowtemplate.Snapshot`；启用整包大小上限 `workflowtemplate.MaxContentBytes * workflowtemplate.MaxTemplates`。校验规则与文件模式完全相同——两边都调用 `common/workflowtemplate.Validate`，不允许各自判断分叉（见该函数文档注释）。

`GET /internal/v1/workflows/status` 由运维监听器现有 Token 守卫，返回 `replica_id`、`generated_at`、`mode`、`template_count`、`bundle_digest`、`applied_at`、`checked_at` 与固定错误代号，供控制面的 `/operator/v1/workflow-templates/status` 聚合比对；现有 `GET /internal/v1/workflows` 端点不变，仍返回 `workflowview.TemplateCatalog`（不含图的目录），只是其元素现在多了 `version`、`visible_tenant_ids`、`outputs`、`dependencies` 四个字段。

**租户可见范围在提交路径强制执行，不只是目录过滤。** 每个模板版本携带一份 `VisibleTenantIDs`（空 = 对所有租户可见）；`POST /v1/workflows/{workflow_id}/runs` 对不在允许列表上的租户返回与「模板不存在」相同的 404，不泄露存在性——这是数据面的真实授权边界；控制面聚合出的 `/admin/v1/workflows` 菜单按同一份 `VisibleTenantIDs` 过滤只是给租户看的便利视图，两者独立生效。

**依赖检查仅做结构性声明校验，不核对节点实际能力。** 模板作者可以声明 `Dependencies{CustomNodes, Models}`（自定义节点包与模型 checkpoint 及其版本），发布时只检查非空、去重与数量上限，从不与任何已连接节点实际上报的已装列表交叉核对——因为目前没有节点上报这类信息，跨这条边界属于超出本轮范围的新协议设计。`Outputs` 同理：声明的是产出该结果的节点与种类，仅结构性校验该节点存在于图中，不核实运行后是否真的产出了声明种类的产物。

公开契约见 `common/workflowtemplate`；限额、控制面存储与 CAS 语义见 [ControlPlane STATUS「工作流模板发布契约（P03）」](../aiServeWeaveControlPlane/STATUS.md#工作流模板发布契约p03)。

## Responses API

`POST /v1/responses` **在前门转换成内部 canonical 请求**，不新增隧道操作——这是 README「外部协议只存在于系统边界」的字面落实，并且换来一件具体的好处：只会 Chat Completions 的后端（Ollama 就是）在不知道这个 API 存在的情况下也能服务 Responses 请求。vLLM 自己的 `/v1/responses` 因此没有被使用。

转换规则：`instructions` → 打头的 system 消息；`input` 的三种形式（裸字符串、`{role, content}` 数组、带 `input_text`/`output_text`/`input_image`/`input_file` 部件的数组）→ 同一份消息列表；`max_output_tokens` → `MaxTokens`；`text.format` → `ResponseFormat`；工具定义从 Responses 的扁平形状转成 Chat 的嵌套形状。**`input_image` 部件已支持**（STATUS.md 的 P2 ChatMessage.Content 结构化改造，`inputItemContent`）：`image_url`（裸字符串，不像 Chat Completions 那样嵌套在对象里）与可选 `detail` 映射进 `runtime.ChatMessage.ContentParts`；一个纯文本部件数组仍然收敛成普通字符串 `Content`，与加入这项之前逐字节一致。**`input_file` 部件也已支持**（STATUS.md 的 P2 多模态输入，紧接图片支持之后交付）：内联的 `file_data`（data: URI）与可选 `filename` 映射进 `runtime.ContentPart` 的 `"file"` 部件（`runtime.ContentFile`）；指名 `file_id`（引用 OpenAI 自己 Files API 已上传的文件）而非内联携带 `file_data` 的按名字拒绝，本 Gateway 没有那个 Files API 可用来解析这个引用。

**不支持的字段被指名拒绝（400），不是静默忽略**，对应 README「不能静默丢弃参数」：

| 字段 | 为什么不行 |
| --- | --- |
| `previous_response_id` / `store` | 仅在配置了持久化会话历史的控制面时才被兑现（STATUS.md 的 P2「Responses 持久会话」，见下一节）；未配置控制面、或调用方未认证到真实租户时仍被指名拒绝——续接一段对话既需要 Gateway 持有它，又需要一个可供限定范围的租户 |
| `background` | 需要跨请求的服务端异步任务，本 Gateway 没有近似的东西 |
| 内置工具（`file_search`、`code_interpreter`、`mcp`） | 由 OpenAI 自己的服务执行。本 Gateway 只把请求转给模型、不运行任何东西。唯一的例外是 `web_search`：见下一节「工具循环与 Codex CLI 接入」 |
| 无法映射的输入项类型（`compaction`、`web_search_call` 等） | 属于本端点没有实现的那一部分 API，指名拒绝而不是翻译一半 |
| 音频输入部件（`input_audio`） | Responses API 的标准多模态输入部件里没有这个形状（`input_text`/`input_image`/`input_file` 三种，不含音频）；`POST /v1/chat/completions`（`chat.go`）已支持同名部件——见下一段 |
| 指名 `file_id` 的 `input_file` | 需要一个 OpenAI Files API，本 Gateway 没有 |

**`POST /v1/chat/completions`（`chat.go`）额外支持 `input_audio` 部件**（STATUS.md 的 P2 多模态输入）：内联的 `input_audio.data`（base64）与 `input_audio.format` 映射进 `runtime.ContentPart` 的 `"input_audio"` 部件（`runtime.ContentAudio`），与该端点已有的 `image_url` 支持同一形状；Chat Completions 本身未定义文件/文档块，因此这个前门不接受 `input_file`（见 Responses 与 Anthropic Messages 两节）。

**思考内容**（`runtime.ChatMessage.ReasoningContent`，由 `common/runtime/openai` 从后端的 `reasoning_content` 或 `reasoning` 字段解析，Anthropic 后端从 `thinking` 块解析）：Chat Completions 在 `message.reasoning_content`/`delta.reasoning_content` 输出，沿用 DeepSeek 首创、vLLM 与 SGLang 跟随的字段名；Responses 输出 `reasoning` 项。Codex CLI 的摘要放在 `summary` 的 `summary_text` 部件里，流式事件是 `response.reasoning_summary_text.delta`/`.done`。其他后端的思考原文放在 `content` 的 `reasoning_text` 部件里、`summary` 为空数组，流式事件是 `response.reasoning_text.delta`/`.done`，同一时间 reasoning 项与 message 项至多打开一个。后端报告了思考 token 时，Chat 的 `usage.completion_tokens_details.reasoning_tokens` 与 Responses 的 `usage.output_tokens_details.reasoning_tokens` 才会出现。客户端回传的思考（Chat 消息上的 `reasoning_content`、Responses 的 `reasoning` 输入项）一律不转发给后端，`store: true` 持久化的轮次也不保存思考。

**请求侧开启思考**：四个前门各自的开关统一转成 `runtime.ChatRequest.Reasoning`（`reasoning.go`）——Chat 的 `reasoning_effort`（`none` 关闭，`minimal`/`low`/`medium`/`high`/`xhigh`/`max`/`ultra` 开启；`max`、`ultra` 自 2026-11-19 起接受，此前返回 400）、Responses 的 `reasoning.effort`（不带 `effort` 的 `reasoning` 对象视为开启、档位由后端默认；`summary` 被接受但不起作用）、Anthropic 的 `thinking`（`enabled` 必须带正的 `budget_tokens`，`adaptive` 开启，档位取 `output_config.effort`——`low`/`medium`/`high`/`xhigh` 同名，`max` 仍取 `xhigh`（不随 runtime 新增的 `max` 改变，避免不认识 `max` 的后端开始拒绝），缺失或无法识别时由后端默认；`disabled` 关闭）、Ollama 的 `think`（布尔值或 `low`/`medium`/`high`）。格式错误的值返回 400 并点名参数；合法值是**提示**而非要求：发现结果明确报告模型不支持思考时适配器去掉它，未知时照发，从不因为后端可能不兑现而拒绝请求。各后端的映射见 [runtime README「思考开关与兜底解析器」](../../common/runtime/README.md#思考开关与兜底解析器)。

**模型名后缀**（`httpapi/requestprep.go`）：只能设置模型名的客户端可以把思考档位写进模型名，`gpt-5(high)`、`claude-sonnet-4-6(16384)`。括号里可以是 `none`、七个档位之一（大小写不敏感，含 `max`、`ultra`）或 0–1000000 的整数思考预算（`0` 等于 `none`），取最后一对括号；其他写法（不认识的词、前导零、模型名为空、括号前有空格）都不算后缀，模型名按原样使用，所以真实名字以括号结尾的模型照常可用——除非括号里恰好是上述取值（例如一个真名就叫 `foo(high)` 的模型会被拆成 `foo` 加后缀，这类模型名需改用别名路由）。后缀在各前门自己的解码之前改写请求体，**覆盖**请求体里原有的思考字段，其余字段原样保留：Chat 写 `reasoning_effort`（数字预算换算成不低于它的最近档位）；Responses 写 `reasoning.effort`，`reasoning` 对象的其他字段（如 `summary`）保留；Anthropic 写 `thinking`，预算提到 1024 下限并收敛到 `max_tokens - 1`，`max_tokens` ≤ 1024 时返回 400 而不是悄悄关闭思考；Ollama 原生写 `think`（`minimal` 记为 `low`，`xhigh`、`max`、`ultra` 记为 `high`，`none` 记为 `false`）。带非空 `safeguards` 的 Messages 请求只解析上述路由模型名，保留请求体原始 `thinking`，不按后缀生成思考配置；其余请求在原生透传前应用后缀。未带 `safeguards` 的 Claude CLI 模型走原生路径（`native_*.go`）时，`reasoning_effort`、Responses `reasoning` 与 Messages `thinking` 由 `nativeThinking` 转成 Agent 桥接唯一接受的 `{"type":"enabled","budget_tokens":N}`（收敛到 `max_tokens` 以下；带 `temperature` 或放不下 1024 token 时去掉），CLI 透出的 `thinking_delta` 在 Chat 渲染为 `reasoning_content`、在 Responses 渲染为 `reasoning` 项、在 Messages 原样转发（含签名），见 [Claude 包说明「思考内容」](../aiServeWeaveAgent/claudecode/README.md#思考内容)。

**上下文窗口标记**（`httpapi/requestprep.go` 的 `stripContextWindowSuffix`）：Chat、Responses、Messages 三个前门先去掉模型名末尾的一个 `[1m]`/`[2m]`（不区分大小写），再解析上面的思考后缀，因此 `gpt-6.1-terra[1m]`、`m(high)[1m]` 都能路由到对应模型。Claude Code 用这个后缀标记按 1M/2M 上下文窗口对待的模型，但只对 `claude-*` 名字自行去掉；在 CC Switch 里给网关模型勾选「1M」，请求就会带着它到达。标记只影响客户端何时压缩对话，Gateway 不据此改变任何行为；后端的实际上下文小于客户端以为的窗口时，超长对话仍会被后端拒绝。整个模型名只有标记时按原样处理。Ollama 原生前门不处理这个标记。

**多模态部件的能力门禁**：`image_url`/`input_audio`/`file` 部件分别要求 `runtime.CapabilityVision`/`CapabilityAudioInput`/`CapabilityDocumentInput`（`oaibase.ChatCapabilities`，三个前门共用同一份判定），本仓库当前没有任何适配器发布后两项——协议已经在三个前门、隧道 proto（`ContentAudio`/`ContentFile` 消息）与 `common/runtime/openai` 的出站 DTO（`input_audio`/`file` 内容部件）之间全程打通，但在真正支持音频输入或文档理解的后端接入之前，携带这两种部件的请求会被本地拒绝为能力不支持而不是假定可行——与音频转录、Rerank 同一先例。

### 工具循环与 Codex CLI 接入

**本机 Codex 作为推理后端：** Agent 已支持本地声明 `kind: codex`，凭据留在 Agent，客户端工具仍由调用方执行，见 [Agent Codex 接入](../aiServeWeaveAgent/STATUS.md#codex-cli-接入)。新版 Codex 的 developer-role `additional_tools` 输入项也可声明工具，前门把这些定义与顶层 tools 合并并转换为同一套客户端工具。声明客户端搜索时，延迟工具在匹配的搜索结果返回后可用。其他声明在当前生成中即可使用。内置托管工具仍按既有允许/拒绝规则处理。


Codex CLI 只走 Responses（新版已弃用 `wire_api = "chat"`），并把整个 agent 循环建立在工具调用之上，所以这个前门除了文本还要完整承载工具循环。以下行为由 `httpapi/responses_tools.go`（工具定义与输入项翻译）与 `httpapi/responses_stream.go`（流式事件状态机）实现，已用 codex-cli 0.156.1 对着真实 Gateway 联调过：模型调用 `exec_command`、Codex 本地执行、结果以 `function_call_output` 回传、模型据此收尾。

| 方向 | Responses 一侧 | 后端（Chat）看到的 |
| --- | --- | --- |
| 工具定义 | `function` | 原样 function 工具 |
| 工具定义 | `custom`（自由文本，如 `apply_patch`） | 只有一个字符串参数 `input` 的 function；模型的调用被拆开外壳，以 `custom_tool_call` 项、`input` 为原文返回 |
| 工具定义 | `local_shell` | 名为 `local_shell`、带 `command` 数组的 function；返回 `local_shell_call` 项（`action.type = "exec"`）。单个字符串形式的 `command` 交给 `bash -lc` |
| 工具定义 | `namespace`（内含若干 function） | 展平成 `<namespace>__<name>` 的 function（namespace 末尾下划线被裁掉，所以 MCP 的 `mcp__srv__` 仍是 `mcp__srv__tool`）；返回时还原本名并带上 `namespace` 字段。namespace 属于标识的一部分，不同 namespace 的同名工具不会冲突 |
| 工具定义 | `web_search*` | **被略去而不是拒绝**：Codex 默认每个请求都带 `{"type":"web_search"}`，拒绝它等于拒绝 Codex。模型不会被告知这个工具存在，被略去的类型在响应头 `X-Gateway-Ignored-Tools` 里列出 |
| 工具定义 | `tool_search` 且 `execution=client` | 转成函数，回调恢复为带对象参数的 `tool_search_call`。按 ID 匹配的 `tool_search_output` 将发现的定义加入当前工具集 |
| `tool_choice` | `{"type":"function","name":"x"}` | 转成 Chat 的指定函数选择。`custom`、`local_shell` 和客户端 `tool_search` 同样指向对应函数。后端仍须支持指定调用 |
| 输入项 | `function_call` / `custom_tool_call` / `local_shell_call` | assistant 消息的 `tool_calls`；紧接的连续调用、以及紧跟在 assistant 文本之后的调用共用同一条 assistant 消息 |
| 输入项 | `function_call_output` / `custom_tool_call_output` / `local_shell_call_output` | `role: "tool"` 消息，`tool_call_id` 取 `call_id`；`output` 可以是字符串、内容部件数组（返回图片的工具）或旧版的 `{content, success}` 对象 |
| 输入项 | `reasoning` | **不转发**：那是模型自己此前的思考链，往往已加密，只对写下它的 OpenAI 模型有意义，聊天后端没有地方接收 |
| 消息角色 | `developer` | `system`：极少有聊天模板认得 `developer` |

流式输出里，文本消息与每个工具调用各是一个带自己 `output_index` 的输出项：打开着的 message 会在第一个工具调用被宣告之前关闭；调用在名字已知时才宣告（更早到的参数先扣住）；所有调用在流末尾一并关闭，因为后端会交错发出并行调用的片段。客户端搜索会等到收到 `call_id` 才宣告，缺失 ID 的搜索调用按失败处理。普通函数缺失 `call_id` 时由 Gateway 生成一个（客户端要靠它把结果配对回来）；同一下标上出现不同 id 视为新调用（有些后端把每个调用都编号为 0）。截断的回复（`finish_reason = length`）以 `response.incomplete` 收尾而不是 `response.completed`，Codex 据此停下，而不是把半截工具调用当成一个完成的回合。

**接入 Codex CLI**：在 `~/.codex/config.toml` 里声明一个 provider，Key 走环境变量，`base_url` 指向 Gateway 的 `/v1`：

```toml
model = "qwen3-coder"          # 必须是路由里存在的模型别名
model_provider = "aiserveweave"

[model_providers.aiserveweave]
name = "AIServeWeave"
base_url = "http://gateway.example:8080/v1"
env_key = "AISERVEWEAVE_API_KEY"   # 控制面铸造的 API Key
wire_api = "responses"
```

**再生成一份模型目录（推荐）。** Codex 按名字在自己的目录里查模型，不认识的名字会走通用兜底元数据：打印 `Model metadata for … not found`，并假定一个不是该模型真实的上下文窗口，自动压缩因此在错误的时点触发。Codex 不会为此去问 provider 的 `/v1/models`，所以这件事只能在运行 Codex 的机器上解决——用 [`scripts/codex-model-catalog.sh`](../../scripts/codex-model-catalog.sh) 生成一份目录文件：

```bash
# 第二个参数是后端实际提供的上下文窗口（token 数），默认 128000
scripts/codex-model-catalog.sh qwen3-coder 65536 > ~/.codex/aiserveweave-models.json
```

```toml
model_catalog_json = "/Users/you/.codex/aiserveweave-models.json"
```

脚本取的是已安装 Codex 自带的目录（`codex debug models --bundled`），而不是手写一份，因为目录 schema 随 Codex 版本变化；它去掉了所有专属于 OpenAI 托管模型的字段（推理档位、服务档位、升级提示、verbosity、托管 web search、图片输入）。换了模型别名或升级 Codex 后重新生成即可。它还有一个附带效果：目录里 `apply_patch_tool_type` 为 `freeform`，Codex 会把 `apply_patch` 声明成 `custom` 工具，即上表 `custom` 那一行的真实用例——已用真实 Codex 验证过完整往返（模型产出补丁、Codex 应用、结果回传）。

`web_search` 不由目录控制，要关掉它在 `config.toml` 里设 `web_search = "disabled"`；不设也能用，只是每个请求都会带上一个被 Gateway 略去的工具。

已知限制（都是 Codex 一侧的现象，Gateway 没有可以修补的地方）：

- 不生成模型目录时，Codex 会打印 `Model metadata for <model> not found` 并使用通用元数据（见上）；功能不受影响，但上下文窗口是猜的。
- 模型看不到 `web_search`，且 `reasoning` 项不会回传给后端，所以 Codex 的「联网搜索」和跨回合推理链不可用。
- Codex 的远程压缩会发送 `compaction` 项，本端点不实现，会被指名拒绝；上下文超限时应换更长上下文的模型，或缩短会话。
- Codex 每个请求都带工具，因此目标模型必须被 Agent 探测为支持工具调用（`tools` 能力），否则请求会被能力门禁拒绝为「不支持」，而不是让模型对着它用不了的工具作答。
- 工具调用质量取决于后端模型：Codex 的 `instructions` 约 17 KB，加上十余个工具定义，小模型可能无法稳定产出合法的工具参数。这一层 Gateway 不做修复，畸形参数会原样交给 Codex，由它把错误反馈给模型。

**流式的事件嵌套是自己造出来的。** 下游隧道递上来的始终是一串扁平 delta，而 Responses 客户端的状态机建立在 `response` → `output_item` → `content_part` 的边界上，因此前门按那个顺序发：`response.created` → `in_progress` → `output_item.added` → `content_part.added` → `output_text.delta`×N → `output_text.done` → `content_part.done` → `output_item.done` → `completed`；有工具调用时，每个调用在其后追加 `output_item.added` → `function_call_arguments.delta`×N → `function_call_arguments.done` → `output_item.done`（`custom`/`local_shell` 调用没有 arguments 事件，因为它们的项里携带的是由完整参数派生的值）。`sequence_number` 在整条流上严格递增，那是客户端用来发现丢帧的东西。中途断流发 `response.failed`——响应头已经出去了，失败无法再表现为状态码。

**后端没上报 usage 时 `usage` 字段被省略，不发 `0/0/0`。**「这次不花钱」与「没人说过它花了多少」是两个不同的断言，而前者正是那种会出现在成本看板上的数字。

调度按 `CapabilityChat` 过滤而不是 `CapabilityResponses`：转换之后它就是一次 chat 请求。能力矩阵里的 `responses` 表示「后端原生支持 `/v1/responses`」，那条路径目前没有被使用。

### Responses 持久会话（P2）

`-control-plane-addr` 配置了控制面时，`store`/`previous_response_id` 从「指名拒绝」变成生效，沿用 Job 持久化（J01–J08）已确立的控制面表 + 内部 API + Gateway 客户端形状；控制面一侧的存储契约见 [ControlPlane STATUS「Responses 持久会话（P2）」](../aiServeWeaveControlPlane/STATUS.md#responses-持久会话p2)。

- **写入侧是有界异步的（`httpapi/responsespersist.go` 的 `responsePersister`）**：`store:true` 时，这一轮自己的输入加上 assistant 的回复被编码成不透明 JSON，交给一个信号量限流的后台写入（默认并发 8，`-control-plane-addr`/`-control-plane-token` 复用），绝不阻塞调用方正在等待的响应——并发已满时丢弃并计入 `gateway_response_persist_dropped_total`，写入失败计入 `gateway_response_persist_failed_total`，均不重试、不入持久队列，与请求日志推送同一纪律。
- **读取侧是同步的**：`previous_response_id` 非空时，Gateway 在派发请求之前先沿它逐跳调用控制面的 `GetResponseTurn` 走到根轮次，按时间顺序拼接每一跳自己的消息，作为前缀拼在这一轮自己的输入之前再发给后端——这一步是调用方请求路径的一部分，因为调用方点名了一段具体对话，需要一个确切答案而不是一段可能残缺的历史。链路深度有界（默认 50 跳，`maxResponseChainDepth`），超出时拒绝（503）而不是静默截断；未知或不属于该租户的 `previous_response_id` 答 400，不是编造一段更短的历史，也不是看起来像本 Gateway 自身故障的 500。
- **一轮只存自己的贡献**：持久化的 `messages` 是这一轮自己的 system 指示/用户输入加上 assistant 回复，不是从根到这一轮的完整对话——存储量与对话轮数成正比而非平方，代价是续接一段长对话需要多次控制面往返而非一次（已被 `maxResponseChainDepth` 有界，并由上面的副本本地缓存摊薄）。
- **读取侧带副本本地的有界缓存（`httpapi/responsescache.go`）**：续接时每一跳先查 `(租户, response id)` 缓存，未命中才调用控制面；本副本成功写入控制面的轮次也会放入缓存（被丢弃或写入失败的不放），因此同一副本上的连续追问通常整条链零往返。缓存只存「已找到」的轮次，「未找到」从不缓存。依据：控制面对 `response_turns` 只有创建与读取，重复创建返回已有行而不覆盖，没有更新、删除接口，也没有保留期清理（见上文已知缺口）——轮次一经存在即不可变。键含租户，跨租户不会命中。容量按字节计（32 MiB，单轮单独超过预算 1/4 的不缓存，LRU 淘汰），并有 10 分钟 TTL：将来若控制面增加删除或保留期清理，各副本最多继续提供已被移除的轮次 10 分钟；若新增删除接口，须同时让本副本缓存失效。未提供配置项。
- **Claude CLI 模型同样适用（2026-11-05）**：走「Claude Code 原生 Messages」兼容层的 `/v1/responses` 共用同一套写入/读取与租户校验。`previous_response_id` 重建出的完整输入再经 Chat 转换交给 Agent，Agent 看到的历史与客户端重发全部 `input` 时相同，原有的身份、完整历史等价校验与原节点绑定照常生效；续接时其余配置（工具、`max_output_tokens`、本轮 `instructions` 等）须与上一轮一致，否则与重发完整历史时一样被 Agent 拒绝。此路径上 `instructions` 只属于本次请求：置于重建输入最前且不随轮次存储，与 OpenAI「上一轮的 instructions 不会被沿用」一致——Claude CLI 只接受前置的 system，存下来再回放会落在历史中间而被拒绝。
- **`store`/`previous_response_id` 都需要一个真实租户**：未配置 `Verifier`（静态 key 列表或完全不鉴权）意味着没有可供限定范围的租户，两个字段依旧被拒绝，即便控制面本身已经配置。
- 请求本身照常以 `responses` 记入 P09/C28 请求检索；持久化的轮次内容（`response_turns`）不与请求检索关联。

## 模型授权

商户可见/可调用的模型白名单（契约 `common/modelaccess`，由控制面运维配置）随 API Key 校验结果下发到 `Identity.Models`，鉴权中间件用 `scheduler.WithModelAccess` 把它挂到请求 context 上；没有限制、静态 key 或免认证模式下不挂。

- **在调度器入口执行**：`Chat`、`ChatStream`、`Embed`、`Rerank`、`MessagesStart`、`Messages`（续接）、`GenerateImage`、`Transcribe` 在解析候选之前检查请求的模型名（即调用方发送的别名），被排除时返回 `ErrModelNotAllowed`。它包装 `ErrNoCapableNode`，因此各前门一律按「模型不存在」回答 `404 model_not_found`——拒绝本身不泄露部署了什么。原生 Messages 路径单独区分它与「缺少原生节点」的 503。
- **商户自有节点不受授权限制**（2026-11-02）：被排除的模型对有租户身份的调用方不直接拒绝，`scheduler.admitModel` 改为把这次请求的候选限定在该租户自己的 `tnode.` 节点（`nodeAllowed` 只认 `nodeaccess.OwnerOf` 等于调用方的节点）；没有自有节点提供时仍返回 `ErrModelNotAllowed`，前门回答不变。`ImageCandidates`、`MessagesCandidates`、`TranscriptionCandidates` 套用同一收窄，预选候选不会先落到共享节点。共享与专属节点仍完全按授权列表。静态 key 与免认证模式没有租户身份，行为不变。
- **模型列表**：`GET /v1/models` 由 `Scheduler.Models(ctx)` 产出，有路由表时列别名、没有时列节点上报的模型，两种情况都过滤掉被排除的项（调用方自有节点上的模型除外）。有路由表时，调用方自有节点上的模型另按原 id 列出（与别名同名的不重复），因为没有匹配别名的请求按原名派发。
- **生效**：控制面写入后推进 generation，本副本的校验缓存随吊销监听一起清空；控制面 Redis 不可用时按 `-key-cache-ttl` 自然过期。工作流（`/v1/runs`、`/v1/jobs`）按模板而不是模型提交，不受此约束。

## 专属节点

控制面把一台节点绑定给某些商户后（契约 `common/nodeaccess`，见 [ControlPlane STATUS「专属节点」](../aiServeWeaveControlPlane/STATUS.md#专属节点租户节点池)），对某个租户关闭的节点集合会随 API Key 校验结果下发到 `Identity.Nodes`。鉴权中间件用 `scheduler.WithNodeAccess` 把它挂到请求 context 上。没有关闭的节点、静态 key 模式或免认证模式下不挂，行为与以前一样。

- **在选节点时过滤**：`pickBy` 在节点选择器之后、能力判断之前跳过被关闭的节点。这是一道独立的检查：选择器读的是 Agent 自报的标签，这里读的是控制面按 node_id 建立的绑定，两者不能互相替代。推理（含未配置路由的模型名）、Messages 新会话、生图、转写、工作流提交、`/v1/models` 都经过这里。对外的候选查询 `MessagesCandidates`、`ImageCandidates`、`TranscriptionCandidates`、`WorkflowCapableCandidates` 都改成接收 `ctx`。
- **派发给既定候选时再查一次**：`Messages`（工具续接）、`Transcribe`、`SubmitWorkflowTo`、`UploadInput` 发现节点已对调用方关闭时，返回 `ErrNodeNotAllowed`。它包装 `ErrNoCapableNode`，前门统一按「不存在」回答 404。续接遇到这种情况时会消费租约，会话结束，客户端需要重新开一个会话。
- **不受约束的路径**：已提交 Job 的状态、事件、取消与产物读取，以及 J06 后台恢复（传入不带授权的 context）。run 已经在那台节点上，不算对节点的新使用；所以绑定变更前提交的 Job 仍能取回结果。
- **升级顺序**：旧版 Gateway 会忽略校验响应里的 `nodes` 字段，绑定在它那里不生效。**先升级全部 Gateway，再在控制面绑定节点。**新版 Gateway 对接旧控制面时，没有这个字段，等于不限制。
- **商户自有节点**：node_id 为 `tnode.<tenant_id>.<hex>` 的节点只给所有者商户用（见 [ControlPlane STATUS「商户自有节点」](../aiServeWeaveControlPlane/STATUS.md#商户自有节点)）。鉴权中间件只要有租户身份就用 `scheduler.WithNodeAccess(ctx, tenantID, policy)` 挂上访问判断，即使该租户没有被关闭的专属节点；节点初筛执行所有者与专属绑定硬限制，运行时检查再组合显式共享授权与账号购买期限，上面列出的选节点与派发检查对自有节点同样生效。归属从 id 本身解析，不依赖控制面下发。用量记录对所有节点附带 `node_id`，控制面据此对自有节点及运维设为免费的平台节点免扣费（2026-11-21 起；此前只对自有节点附带）。旧版 Gateway 会把自有节点当作共享节点，所以控制面要在全部 Gateway 升级后才能开启该功能。

**运维共享控制（2026-11-09）**：新控制面下发 `nodes.default_deny` 与 `allowed`，未明确共享/绑定的 Agent 对普通租户关闭。`accountaccess.Policy.Permits` 在每个运行时合并节点授权和账号租约，使非共享 Agent 的已购账号仍可使用，其他同机资源继续关闭。模型目录、候选选择、重试与固定运行时请求同步检查；后台恢复与既有任务读取不受新共享准入限制。默认测试及竞态检查覆盖默认拒绝、显式共享、同 Agent 的 Claude/Codex 独享和到期拒绝。无控制面的独立 Gateway 保持原策略。升级必须先更新全部 Gateway，详见[Agent 共享设置](../../docs/agent-sharing.md)。

## 配额与限流

三个维度，刻意是三个不同的问题（定义在 `common/quota`，由 `ratelimit/` 执行）：

| 维度 | 限制什么 | 何时扣减 |
| --- | --- | --- |
| `requests_per_minute` | 调用频率 | 入口 |
| `tokens_per_minute` | 工作量——一次 10 万 token 上下文的请求，代价远超一百次短请求 | **响应完成后**，因为后端上报之前无从得知代价 |
| `max_concurrent` | 同时性。它是三者中唯一保护容量而非公平性的维度 | 入口占用、出口归还 |

**零表示不限制**。控制面新租户的默认值为每分钟 1200 次请求、每分钟 1 亿 Token、并发 16。已有租户沿用存储的值。

**限制值随 API Key 校验结果下发**，不单独拉取——执行因此不给请求路径增加任何往返。P06 的 generation 通知由 Key 吊销、用户禁用与模型授权变更触发，单纯修改限制不会主动推送；旧限制仍按控制面 Redis TTL 与 Gateway `-key-cache-ttl` 自然过期。

**桶是连续补充的，不是每分钟计数器。** 固定窗口允许调用方在 0:59 花掉一整分钟的额度、在 1:01 再花掉下一分钟的，两秒之内跑出两倍于配置的速率。token 维度允许透支：一次超大的响应把它后面的请求恰好延迟它所耗费的那么多，欠账靠补充偿还而不是一笔勾销。

**每分钟配额超限**立即返回 429，`Retry-After` 由桶的补充速率计算。**租户并发满**时，`-tenant-queue-max-wait` 默认 10 秒，`-tenant-queue-max-waiters` 默认每租户 8 个等待者，每个副本总计最多 128 个。任一设为 0 会关闭这层等待。只有队首重试准入，本副本释放时立即唤醒，其他副本的释放通过 250 毫秒轮询发现。等待期间不扣请求额度。队满或等待超时返回 429 `max_concurrent`，带 `Retry-After: 1`。客户端取消时退出等待。等待时间计入请求日志。

### 两个实现，一套测试

| 实现 | 精确性 | 代价 |
| --- | --- | --- |
| `Memory` | 单副本内精确；**N 个副本各放行一份完整额度**，限 60/分钟的租户实际拿到 60N | 无 |
| `Redis` | 整个集群精确 | 每请求一次 Redis 往返 |

由 `-redis-addr` 选择，留空用 `Memory` 并在启动时告警。**令牌桶因此存在两份**——`bucket.go` 一份 Go，`redis.go` 的 Lua 脚本一份——这正是本仓库视为「迟早要出事」的形状，缓解手段是结构性的：`contract_test.go` 是两个实现共同运行的同一套测试，一次分歧会让测试失败。改补充规则意味着两处都要改，而那套测试就是「你确实改了」的证明。

Redis 那一半默认不跑（`go test ./...` 保持自足），设 `AISW_REDIS_ADDR` 后加入同一套断言。

**限流器自身无法作答时请求被放行**，并记入 `gateway_rate_limiter_unavailable_total`。让请求失败会在 Redis 一眨眼的工夫里给每个调用方一个 5xx——配额短暂失去执行，比一次服务中断危害更小。该指标斜率非零意味着配额正在悄悄失效，那正是「直到有人收到账单才被发现」的那种退化。

**并发槽有 TTL 兜底**（`DefaultLeaseTTL`，30 分钟）。Gateway 副本可能在请求中途死掉，只靠显式释放腾出的槽此后会被一个已不存在的进程永久占着。该值必须长于最长的合法请求。

## 模型别名与节点标签

客户端请求逻辑模型名，调度器把它解析成一列有序的 target：

```json
[{
  "model": "qwen-coder",
  "targets": [
    {"runtime_model": "qwen3-coder:30b", "priority": 1, "node_selector": {"region": "local"}},
    {"runtime_model": "Qwen/Qwen3-Coder-FP8", "priority": 2}
  ]
}]
```

由 `-model-routes` 加载（逗号分隔的文件或目录，取 `*.json`）。**留空时模型 id 按节点声明的原样透传**，从不编写路由表的部署行为与此前完全一致。

三条规则：

1. **排序有两层，外层属于运维。** target 按 priority 依次尝试（数值小的在前，与 Kubernetes 一致），同优先级的可用 target 按权重随机排列（0 等同 1），再在各 target 内部按「空闲槽最多、上报队列占用最低、在途最少」三级选择候选，三级都相同时再按链路 RTT 档位（Gateway 每 15s 经 Control 流 Ping 测得，20ms 一档，未测得视同最近）先试更近的节点（第二级见下方第 5 条；这是默认的 `least_load` 策略，可换成其他目标内排序策略，见下方第 6 条）。这正是「先用本地那台 Mac，再用租来的 GPU」名副其实的原因：一个声明的偏好，不会被一台一时更空闲的机器推翻。优先级是排序不是排除——首选匹配不到节点时会落到次选。
2. **节点选择器是「与」。** 声明的每个标签都必须匹配；空选择器匹配所有节点。一条意为「其中任意一个」的规则根本无法表达「本地那台 4090」，而那正是运维实际会写的规则。
3. **别名在离开 Gateway 之前被改写成真实模型名**，客户端始终不会得知后者。`GET /v1/models` 因此在有路由表时只列别名——两者都公布等于邀请客户端绑定到某个运行时模型，而那正是别名要防止的事。没有活节点能服务的别名会被略去：一个用起来就 404 的目录条目，比一个缺失的条目更糟。
4. **`min_gpu_memory_bytes` 是准入门槛，不是排序维度**（STATUS.md 的 P2）。target 可选声明一个最小 GPU 显存总量；候选节点声明的显存（Agent 在 Hello 握手时上报的 `NodeResources.GpuMemoryBytes`，见 [Agent STATUS](../aiServeWeaveAgent/STATUS.md#当前实现) 的 `hostresources/`）低于这个值就在候选阶段被整体排除，不参与后续任何排序。零值（默认）不做任何过滤。**未上报硬件、或上报零显存的节点永远不被此字段排除**——未声明的容量不是容量不足的证据，这样才能保证某个 target 第一次设置这个字段的那天，不会把所有还没升级 Agent 版本的节点一并挡在外面。
5. **队列占用是排序维度，不是准入门槛，且只对 ComfyUI 有意义**（STATUS.md 的 P2 实时利用率子任务）。ComfyUI 同一时间只渲染一个任务，但它的软件并发上限与其他运行时共用同一个默认值——这意味着一个正在渲染的 ComfyUI 实例，空闲槽读数照样可以很高，「空闲槽最多」这一级排序因此分不清它和一个真正空闲的实例。`common/runtime/workflow/comfyui.Runtime.Health` 在存活性检查之外顺带查一次 `GET /queue`，写进 `HealthReport.QueueRunning`/`QueuePending`（`tunnel.proto` 的 `HealthReport` 消息新增字段，随 `RuntimeSnapshot` 一起到达 Gateway）；`pickBy` 在「空闲槽」相同的候选之间，优先选这两个数之和更低的一个，再退回「在途最少」。其余运行时种类这两个字段恒为 0，排序上等同于「确认空闲」——不上报这件事本身从不被当作惩罚，也不影响 Ollama/vLLM/SGLang 现有的排序结果。查询失败不影响健康检查本身，只是把这两个字段留在零值。
6. **目标内排序策略由 `-scheduler-policy` 选择，只作用于同一个 target 内部**（`scheduler/policy.go`）。优先级与权重仍先生效，策略只决定同等偏好的候选先试哪个；其余候选按最少负载顺序排在后面，作为重试回退。可选值：
   - `least_load`（默认）：即第 1 条的三级排序（外加 RTT 档位作为最后的平局裁决），负载始终优先于距离。
   - `power_of_two`：随机抽两个候选，先试负载较低的那个。单副本下空闲槽是实时数（槽在派发时被占用），`least_load` 已经足够准确，这个策略的价值主要在多副本：各副本只看到自己的槽和滞后的心跳 inflight，空闲槽打平时会一致认定同一个「最空闲」节点。代价是小机群里有时选不到唯一最优的节点。
   - `prefix_hash`：共享同一段提示前缀的请求发往同一个候选，复用后端的提示/前缀缓存（Ollama 的按槽缓存、vLLM/SGLang 的 prefix caching）。前缀取「直到并包括第一条 user 消息为止的所有消息」，最多 `-scheduler-prefix-bytes`（默认 4096）字节。因此同一段对话的各轮哈希相同；只共享一段短于上限的系统提示的不同对话会分散开；系统提示本身超过上限时，所有对话会集中到同一组节点（对 vLLM 的共享前缀缓存有利，但会形成热点）。工具定义不计入。候选按 rendezvous 哈希排序：节点加入或离开时，只有原本把它排第一的前缀会迁移。没有空闲推理槽的候选排到有空闲槽的之后，所以热门前缀会依次填满它的节点，而不是一直回答背压。哈希用 FNV，各 Gateway 副本得出同一个排序。只有 Chat/ChatStream 路径（OpenAI Chat、Responses、Anthropic 转换路径、Ollama 原生 chat/generate、Gemini 原生 generate）带前缀；Embeddings、Rerank、图像、转录和原生 Messages 没有前缀，退回 `least_load`。提示文本只在计算哈希的函数里出现，不进日志也不保存。
   - **工作流提交始终用 `least_load`**，不受此 flag 影响：ComfyUI 任务会独占唯一的 GPU 很久，背后的机群也小，精确排序比分散更重要；工作流也没有前缀可用。
   - 这是基于内容的亲和，不是基于会话标识的亲和：它不需要客户端提供会话 ID，也不发明会话 ID。代价是对话开头被改写（例如客户端裁剪了历史）时亲和就会失效。目前没有命中率指标；vLLM 自己的 prefix cache 命中率指标可以作为效果依据。

**节点标签由 Agent 的 `-labels` 声明**（`region=local,gpu=4090`），随 Hello 上报，重连即重新读取——它们描述的是机器而不是负载。畸形条目被丢弃而不是让 Agent 拒绝启动：为一个只影响「请求偏好去哪」的笔误让节点下线，代价不对等。

**标签是偏好，不是权限。** Gateway 原样采信 Agent 的声明，因此标签绝不能参与授权判断——被攻破的 Agent 可以声称任何标签。要让标签可信，需要 Registry 在签发证书时绑定它们，那是独立的一步。

## 健康过滤与熔断

`scheduler.candidates()` 现在有两层排除，都在 `service/aiServeWeaveGateway/scheduler/scheduler.go` 与 `breaker.go`：

1. **读 Agent 已经算好的健康状态。** `runtime.Snapshot.State` 是 `unhealthy`/`closed` 的 runtime 实例直接被过滤——这是 Agent 侧 `runtime.Manager` 探测出来的结论，Gateway 只是消费它，不重新判断一遍。被过滤或熔断掉的唯一候选会让请求得到 503 `model_unavailable` 而不是 404，见「节点暂时不可用返回 503」。
2. **Gateway 侧的熔断器。** 按 `(node_id, runtime_id)` 维护一个失败计数：`connection_failed`/`timeout`/`upstream_error` 三种错误计入连续失败，达到 `FailureThreshold`（默认 5）后该候选被排除一段冷却时间（默认 5s，翻倍退避到 2m 封顶），冷却结束后下一次请求本身就是一次探测，成功即整体复位。`ErrorBackpressure`/`ErrorRateLimited` 明确不计入——它们是"这一刻满了"，不是"坏了"。没有做教科书式的三态 half-open + 单飞探测：Gateway 本来就是零排队、失败立即换节点的模型，冷却期内多个请求同时探测同一个候选，最坏情况也只是各自快速失败再换节点。

`FailureThreshold`/`BaseCooldown`/`MaxCooldown` 是未经真实流量验证的初始默认值，`scheduler.New` 的 `Config` 参数可以覆盖；`main.go` 把它们暴露为三个 CLI flag（`-breaker-failure-threshold`、`-breaker-base-cooldown`、`-breaker-max-cooldown`，均默认 `0`，表示沿用 `scheduler` 包内的内置默认值 5 / 5s / 2m），便于在不同候选参数之间对比而不用重新编译。

P10 的合成后端长稳与同版逐副本替换不能校准这些值，因此默认值保持不变。真实流量校准的记录要求、长稳 CSV/JSON 归档方法与测试覆盖范围见 [P10 验收手册](../../deploy/p10-acceptance.md)；2026-09-12 的短时实测见 [验收记录](../../docs/acceptance/p10-2026-09-12/README.md)；2026-09-13 使用上述三个新 flag 对比候选参数的真实流量熔断校准见 [验收记录](../../docs/acceptance/p10-breaker-calibration-2026-09-13/README.md)。

## Claude Code 与 Antigravity 额度回退

两个运行时的模型目录都包含同一个模型时，可以直接请求这个模型。两端公布的 ID 不同时，可在同一条模型路由里把真实 ID 都映射到同一个公开模型名。配置里的优先级、节点授权、冷却和会话排序照常生效。只有两个账户都具备目标模型和租户访问权限时，才能一起参与调度。购买的独享账号仍受原授权范围限制。

Antigravity 或订阅 Claude 返回额度拒绝时，本次请求不再派发。发出模型事件后，限流会结束本轮，并让后续请求跳过进入冷却的账户。两端额度都不足时返回限流答复。Antigravity 的输出在 Gateway 转为当前前门协议，公开模型名与请求一致。Antigravity 的工具结果须随完整历史交由 Antigravity 续接，已绑定的 Claude Code 工具回合遇到限流时保留原节点。

适用范围为两边都能表达的文本及调用方工具请求，包含 Anthropic Messages 和复用其桥接的 Chat Completions、Responses、Gemini 生成请求。带 Anthropic `safeguards`、签名思考、多媒体或其他仅原生支持的字段时，继续使用支持这些能力的 Messages 候选。Chat 兼容前门对 Claude Code 的现有 Redis 会话要求照常适用。

运维可在控制面「模型路由」或 Gateway `-model-routes` 中配置。实际模型 ID 从对应 Agent 的目录取值。若两端同名且需要明确优先级，可以用不同节点的标签指定 target。

已用模拟 Claude 和模拟 `agy` 通过真实 mTLS 测试，覆盖双向额度拒绝、冷却、流开始后的拒绝和阻止 Antigravity 工具结果交给 Claude。真实账号的 Opus 额度耗尽和恢复待验收。限流停止派发需更新 Gateway，工具投递回执另需更新 Claude Agent。

## 后端限流冷却

后端答复 `rate_limited` 时（本地 CLI 账户订阅额度耗尽、OpenAI 兼容后端返回 429，`claude_code_agent` 的上游返回 429），熔断器把该候选（`(node_id, runtime_id, 模型)`）**搁置**到额度恢复：时长取错误携带的 `RetryAfter`（Agent 经隧道 `TunnelError.retry_after` 上报，来源见 [Agent README「额度耗尽与限流」](../aiServeWeaveAgent/README.md#额度耗尽与限流)），没有时用 `-rate-limit-cooldown`（默认 30s），且不超过 `-max-rate-limit-cooldown`（默认 1h）。新版 Claude Agent 会传递估算的短暂等待时间，Gateway 不用它匹配其他模型的窗口。CLI 订阅账户连续被拒且每次都没有传递 `RetryAfter` 时，冷却逐次翻倍（30s、1m、2m……至多 1h），一次成功后复位（2026-11-26 起）：这类拒绝多半是读不到重置时间的额度耗尽，固定每 30 秒再试一次会持续给服务商发去只能被拒绝的请求。其他后端的 429 通常只是一时负载，仍用固定时长。两个 flag 留 `0` 表示沿用默认值。

- 冷却与熔断相互独立：`rate_limited` 说明节点能正常应答，它照旧不计入连续失败，并会复位失败连击、关闭已打开的熔断；之后任何一次成功都立即解除冷却。
- 冷却中的候选在**派发时跳过**，而不是从候选集删除。同一模型的其他候选（另一个账户、另一个节点）照常服务；所有候选都在冷却时，请求得到合成的 `rate_limited`，`Retry-After` 取最早恢复的那个候选的剩余时间（向上取整到秒），而不是「没有节点能服务这个模型」。有候选实际派发失败时，返回的是真实失败。
- 各前门（OpenAI、Anthropic、Ollama、原生 Messages）对带 `RetryAfter` 的 `rate_limited` 都写 `Retry-After` 响应头。
- 转录不是多候选重试循环，只派发给第一个候选，因此 `TranscriptionCandidates` 把冷却中的候选排到最后；全部在冷却时仍派发给第一个。
- 订阅 Claude 的 Messages 首轮与续接遇到 `rate_limited` 都不再换候选。
- **额度快照延续或结束冷却**（`scheduler/quota.go` 的 `reconcileQuota`）：冷却只能由真实的 `rate_limited` 开启，之后由 Agent 上报的额度快照（`cli_usage`，Agent 用不跑推理的用量查询获取）接管：
  - 冷却期间，若一份**在拒绝之后**获取的快照不再判定该候选用完（窗口已重置、套餐变化），冷却立即解除，不必等到冷却结束。为此冷却记录带开始时刻（`scheduler.Cooldown.Since`）。快照时刻取 Agent 上报的 `CheckedAt`（Agent 时钟）与本副本收到上报的时刻中较早者，偏快的 Agent 时钟不会让一份旧快照被当成拒绝之后的快照。
  - 若一份 15 分钟内的快照仍判定用完，冷却在剩余不足 `-max-rate-limit-cooldown` 一半时延长一步（至多 `-max-rate-limit-cooldown`，不超过窗口重置时刻）。按周的额度因此不再每小时用一次真实请求去试，而是一直搁置到重置或快照显示恢复。每一步都需要一份足够新的快照担保；冷却期间一直没有请求而自然到期时，下一次请求仍会去试一次；对 CLI 账户，这次请求到达 Agent 后，只要 Agent 仍知道该账户已用完，就由 Agent 在本地答复，不会发往服务商（见 [Agent README「额度耗尽与限流」](../aiServeWeaveAgent/README.md#额度耗尽与限流)）。
  - 延长或解除各记一条 Info 日志。没有快照（旧版 Agent、非 CLI 后端、额度查询失败）的候选行为不变。
- **账户级窗口一并搁置同账户的其他模型**（2026-11-26，`scheduler/quotarefusal.go`）：冷却按模型记录，但 Claude 的 `five_hour`、`seven_day` 与 Codex 的通用计量桶覆盖账户的所有模型。以前主模型被拒之后，同一对话里较轻的模型（Claude Code 会混用）仍会在下一份快照到来前派到这个已用完的账户，每个模型、每个副本各被拒一次。现在 CLI 账户答复 `rate_limited` 时，调度器依据该账户的快照推断是哪个窗口拒绝的，让这个窗口覆盖的同一运行时其他模型与被拒模型冷却到同一时刻：
  - 带 `RetryAfter` 时，取重置时刻与「现在 + `RetryAfter`」相差不超过 5 分钟的适用窗口，多个符合时取已用最多的（Claude 的几个周窗口可能同时重置）；匹配不到或没有 `RetryAfter` 时，取快照已显示用完的适用窗口。都找不到、快照不可用或不是 CLI 后端时不扩散，行为与此前相同。
  - 按模型系列的窗口（`seven_day_opus`）只扩散到同系列模型。一次至多扩散 32 个模型；已经冷却得更久的模型保持不变。
  - 扩散出的冷却同样以拒绝时刻为开始时刻，因此推断错了也会很快纠正：之后的快照显示某个模型并未用完时，`reconcileQuota` 立即解除它。
  - 扩散时记一条 Info 日志（窗口名、模型数）。
- 每次进入冷却记一条 Info 日志（节点、运行时、冷却时长）。CLI 账户的拒绝另计入 `gateway_scheduler_quota_rate_limited_total`（见下一节）。
- **跨副本共享**：配置了 `-redis-addr` 时，冷却记录在 Redis 有序集合 `aisw:sched:ratelimit-cooldown` 中（成员是候选，分值是结束时刻；开始时刻在哈希 `aisw:sched:ratelimit-cooldown:since` 中，由 Lua 脚本与集合一起写入和清理。代码在 `scheduler/sharedcooldown.go` 与 `scheduler/rediscooldown/`）。快照对冷却的延长与解除同样写入共享存储。副本收到 `rate_limited` 时立即写入，任何副本的一次成功会为所有副本清除该条目；每个副本每 `-shared-cooldown-interval`（默认 2s）拉取一次全集，因此一个副本得知某账户已用完后，其他副本最迟一个间隔后也会跳过它。读写都在一个后台协程里完成，不在请求路径上；Redis 不可用时各副本保留最近一次拉到的集合和自己的冷却，只记录一次状态变化日志。`-shared-cooldown-interval=0` 或未配置 Redis 时，冷却只在副本内存中，其他副本要各自碰到一次 `rate_limited` 才会搁置同一候选。

## 按订阅额度主动降级

上面的冷却是被动的：要先有一次请求失败。Agent 上报的 CLI 账户额度快照（`cli_usage`，此前只在控制台展示）现在也参与调度排序，代码在 `scheduler/quota.go`。Agent 通常每 60 分钟刷新一次，有可用账户的有效窗口已用至少 80% 且不足 100% 时改为每 10 分钟一次，本地设置页可见时每 10 分钟刷新，CLI 发出接近上限的警告或拒绝时立即刷新（仍受每分钟一批的下限约束），见 [Agent README「本地 CLI 账户额度」](../aiServeWeaveAgent/README.md#本地-cli-账户额度)。

排序同时看已用比例和距重置的时间（2026-11-26 起）。对每个窗口比较「剩余额度占比」与「剩余时间占比」：额度少于时间，说明它比恰好用到重置的均匀速度消耗得快；额度多于时间，说明有一部分到重置时会作废。Claude 的窗口不上报时长，按窗口名取 5 小时或 7 天；Codex 与 Antigravity 用 Agent 上报的时长；时长未知的窗口不参与这项比较。Antigravity（2026-12-06 起）按模型分组上报窗口，一个分组只覆盖 ID 含分组名第一个词的模型（`Gemini Models` → 含 `gemini`）。2026-12-07 起，已知用完的 Antigravity 模型在 Agent 本地答复 `rate_limited`。

- **用完**：某个尚未重置的适用窗口已到 100% 的账户总是排到最后。排到最后但不跳过：其他候选都失败时请求仍会到达它的 Agent，Agent 依据自己的同一份读数在本地答复 `rate_limited`（`Retry-After` 到重置为止），不启动 CLI、不联系服务商，Gateway 随即像对真实拒绝一样冷却它（2026-11-26 起）。
- **紧张**：某个适用窗口已用到 `-quota-low-percent`（默认 `0`，表示内置的 90%；负值关闭这一档），并且按均匀速度会在重置前用完的账户，排在额度更多的账户之后。剩余额度足以撑到重置的窗口不算紧张，因为它马上就会恢复（例如五小时窗口用了 92%、3 分钟后重置）。时长未知的窗口只按阈值判断。多个账户都紧张时，有空闲槽的优先，其次会话钉选的账户，再次已用比例低的优先；钉选排在已用比例之前，所有账户都紧张时对话不会随各账户已用比例交叉而来回切换。
- **快到期**：某个适用窗口进入最后 `-quota-expiring-percent`（默认 `0`，表示内置的 10%，即五小时窗口的最后 30 分钟、周窗口的最后约 17 小时；负值关闭这一档）的时间，且剩余额度比剩余时间占比多出 10 个百分点以上（按均匀速度会有额度作废）的账户排在最前，因为它在重置前没用掉的额度会作废，而其他账户此刻没用掉的额度仍然留着。前提是：账户不紧张也没用完；其他适用窗口都没有比均匀速度快出 10 个百分点以上（例如周窗口刚开周就用了 85% 时不提前）；节点有空闲推理槽（已满的节点提前只会多一次背压应答）。这一档排在会话哈希之前，但不排在会话钉选之前：被钉选的账户只要额度充足、有空闲槽且无资源紧张，就与快到期账户同档并排在最前，进行中的对话不会为此迁走而重建提示缓存。快到期的额度由新对话、不带会话 key 的请求，以及原账户紧张、用完、已满或资源紧张而本就要离开的对话用掉。
- 档位排在节点资源紧张（`Pressure`）之前，三种排序策略和会话亲和都遵守。
- 适用的窗口：Claude 的 `five_hour`、`seven_day` 覆盖所有模型，`seven_day_sonnet`、`seven_day_opus` 只覆盖模型名含 `sonnet`、`opus` 的请求；Codex 只使用通用的 `codex` 计量桶（旧版 Agent 不带桶名的窗口也算），其他桶与模型的对应关系未知，不参与排序。已过重置时间的窗口忽略。
- 只调整顺序，从不跳过：快照是不受信任的 Agent 输入，常规轮询间隔长于排序有效期。其他候选都失败时，请求仍会到达被降级的账户，由它自己的应答（以及上面的冷却）决定。账户状态不是 `ready`、快照超过 15 分钟未刷新、或找不到对应账户时，按额度充足处理。
- 账户按 `runtime_id` 对应到候选；旧版 Agent 上报空的 `runtime_id`、每种 kind 至多一个账户，此时属于该 kind 的运行时。不是有限数的已用比例按无效输入忽略，负值按 0 处理。
- **指标**（标签只有 `tier`，取值 `expiring`/`ok`/`low`/`spent`，另有 `unknown`）：
  - `gateway_scheduler_quota_first_choice_total{tier}`：在一个路由 target 内排序、首位候选是带可用快照的 CLI 账户的次数，按它的额度档位分类（快到期只在节点有空闲槽时计入；因钉选排在首位的额度充足账户计为 `ok`）。`low`、`spent` 占比上升说明额度充足的账户正在耗尽，`expiring` 说明快到期的额度正在被用掉。
  - `gateway_scheduler_quota_rate_limited_total{tier}`：CLI 账户答复的 `rate_limited`，按此刻快照给它的档位分类，没有可用快照时为 `unknown`。在 `ok`、`expiring` 档被拒说明快照落后于实际用量；在 `spent` 档被拒说明已无处可派。
  - `gateway_scheduler_quota_cooldown_spread_total`：因账户级窗口被一并搁置的模型数（见上一节）。
  - 每个账户的已用比例与重置时间在控制台已有展示，这里不按账户出指标：`runtime_id` 与窗口名来自线上，`tunnelserver` 的规则是线上来的值不进标签。
- 验证情况：开发时用一次性测试（未提交）验证了档位判断（含速度、快到期、未知时长、非有限数与过期快照）、各排序比较器满足严格弱序、会话钉选与快到期及紧张档的先后（含多轮对话不迁走、所有账户紧张时不来回切换）、拒绝窗口推断、扩散与解除、指标，以及经隧道的端到端派发（`-race`）；**默认测试套件尚未覆盖这些新逻辑**。现有默认测试全部通过，热路径基准的分配次数不变（`BenchmarkPickCandidates` 7 allocs/op）。尚未在真实账户接近耗尽或临近重置的场景下验收，10% 与 10 个百分点这两个值也未经真实流量校准。

## 节点暂时不可用返回 503（2026-11-13）

以前，一个模型只要此刻没有候选，各前门一律答 `404 model_not_found`。这里面有两种情况被混在一起：模型确实不存在；或者模型存在，只是节点暂时用不了，比如 Agent 隧道断线重连、runtime 不健康、唯一候选正在熔断。后一种在单节点机群里很常见。客户端把 404 当成「模型不存在」，不会重试，于是用户看到的是偶发的 404。现在把两种情况分开处理：

- **记住刚离开的节点**：节点从副本上被遗忘时，`tunnelserver` 把它最后的调度视图保留 `Config.DepartedRetention`（默认 2m，即 `DefaultDepartedRetention`），通过 `Server.AppendRecentSchedNodes` 与当前节点一起读取。已吊销或维护中的节点不返回旧清单。没有上报过清单的节点不记录。
- **区分「不存在」与「暂时不可用」**：调度器找不到候选时，会看调用方可用的节点（包括上面那些刚离开的）是否以所需能力声明过该模型。这一步忽略存活、draining、runtime 健康和熔断，但节点授权、模型授权、账户、节点选择器和容量过滤照常生效，维护中的节点也排除。声明过的，返回 `scheduler.ErrModelUnavailable`。它不包装 `ErrNoCapableNode`，前门答 `503`，`type` 为 `api_error`，`code` 为 `model_unavailable`，并带 `Retry-After: 5`。没声明过的，仍是原来的 404 或 `ErrModelNotAllowed`。因为只查调用方本来就能在 `/v1/models` 看到的节点和模型，这不会泄露额外的部署信息。代码在 `scheduler/unavailable.go`。
- **对话类前门先等节点回来**：`/v1/messages`、`/v1/chat/completions`、`/v1/responses` 在选择原生路径或转换路径之前，先调用 `Scheduler.AwaitModel`。如果模型此刻既没有 Messages 候选，也没有所需的聊天候选，但最近有节点服务过它，就每 500ms 检查一次，最多等 `-model-unavailable-wait`（默认 `0`，表示内置的 15s；负值表示不等、直接返回 503）。节点在等待期间回来，请求照常派发，走它从未离开时本该走的路径；超时则返回 503。客户端断开时立即停止等待。其他前门（embeddings、rerank、图像等）不等待，直接按上面的规则返回 503 或 404。
- 熔断冷却期和 runtime 不健康期间，唯一候选的请求现在也返回 503，以前是 404。

默认测试覆盖：分类规则（从未服务、未知模型、保留期内外、维护、吊销、其他租户的节点、自有节点、模型被排除）、各派发路径、重连清除记录、等待期间节点回来、等待超时、context 取消、并发断线重连（`-race`），以及三个对话前门与 embeddings 的 503 响应体和 `Retry-After`。真实环境尚未验收。

**2026-12-08 修复重连期间误报 404**：Agent 重连后，Gateway 等当前登记的节点对象上报完整运行时清单才丢弃旧清单。已移除节点对象的迟到上报不会清理保留记录。收到完整空清单即确认撤下该节点的模型。等候期间，仍获授权的模型走现有的短暂等待与 503 重试流程。

`/v1/messages` 沿用结束等待时在同一份节点视图中选出的协议。如果唯一的 Messages 节点在选路后、派发前断开，由 Messages 路径按最近服务过的模型返回 503，携带 `Retry-After: 5`。回归测试覆盖 JSON、SSE、旧版桥接、迟到的完整上报、撤下后的 404 和重新上报后的成功应答。仅需更新 Gateway，真实环境尚未验收。

## 客户端连接超时（2026-11-10）

前门与各运维监听器（`-admin-addr` 等）的 `http.Server` 都设置 `ReadHeaderTimeout` 10s 与 `IdleTimeout` 120s，缓慢发送请求头或空闲不关的 keep-alive 连接不再无限占用协程与文件描述符；指标监听器（`common/metrics`）同样设置。刻意不设 `WriteTimeout`，因为它限定整个响应，会切断长时间的流式生成。

响应改为按次限定：前门对每一次写出与 flush 重新设置写截止时间（`httpapi.Config.WriteStallTimeout`，默认 `DefaultWriteStallTimeout` 60s，负值关闭，目前没有 CLI flag）。客户端保持连接却停止读取时，TCP 窗口填满后的那次写出超过该时长即失败，net/http 取消请求 context，处理函数返回并经隧道把 Cancel 送给 Agent，释放该请求占用的节点槽。chunk 之间的长停顿（模型思考）期间没有正在进行的写出，不受影响。默认测试覆盖不读取的慢客户端；真实负载均衡器后的表现尚未验收。

## 调度热路径的节点视图（2026-11-10）

调度器每个请求、每个路由 target 都要遍历一遍节点，此前经 `Server.Nodes()` 取得完整 `NodeInfo`：对每个节点加锁、克隆标签与 CLI 额度、构造并排序 runtime 清单，再按 node_id 排序整体，成本随「节点数 × runtime 数」增长，并与 `applyStatus` 等写路径争用 `node.mu`。现在热路径改用 `Server.AppendSchedNodes`（`tunnelserver/schedview.go`）：

- **不变部分发布为不可变快照。** Hello 声明的标签、硬件与按 runtime_id 排序的 runtime 清单由节点持有的 `atomic.Pointer`（`node.static`）发布，仅在 Hello 与 `RuntimeStatus` 上报时于 `node.mu` 下整份重建，读者共享、不拷贝、不排序。节点列表本身也是不可变副本，仅在节点连入或被遗忘时重发，读取不拿 `Server.mu`。
- **每请求都在变的字段仍实时读取。** 空闲推理槽数、在途数、存活（含心跳超时）、draining、maintenance 在构造视图时于 `node.mu` 下读取，一个节点只占一次很短的临界区，新鲜度与原先 `Nodes()` 相同；因此「无空闲槽者靠后」、least-load 排序、会话亲和的空闲槽优先等语义不变。熔断、限流冷却、优先级与权重的代码路径未改动。
- **`Models()` 一次调用内复用同一份视图**，并用不构造候选列表的 `hasCandidate` 判断别名可用性（仍经过同样的过滤与熔断检查）。目录因此在一致的机群状态上计算，而不是每个别名、每次能力探测各遍历一遍。
- 同一轮还去掉了几处与规模成比例的分配：能力判断不再为每个 runtime 模型构造 `runtime.Intersect` 的整张 map（`modelServes` 对单个能力给出等价结果）、排序不再经 `sort.SliceStable` 的反射交换器、单 target 时不再对候选去重。
- `Nodes()`/`Node()` 仍是管理接口的完整视图，语义不变。`SchedNode` 的 `Labels`、`Resources`、`Runtimes` 与节点共享，必须视作只读。

基准见 `scheduler/hotpath_bench_test.go`（200 节点 × 每节点 4 个 runtime，每个 6 个模型；Apple M4，`go test -run '^$' -bench . -benchmem ./service/aiServeWeaveGateway/scheduler/`）：

| 基准 | 修改前 | 修改后 |
|---|---|---|
| 路由别名（2 个 target）候选计算 | 1.13 ms/op，2.4 MB/op，3675 allocs | 0.24 ms/op，0.23 MB/op，7 allocs |
| 单 target 候选计算 | 0.54 ms/op，1.2 MB/op，1847 allocs | 0.11 ms/op，61 KB/op，3 allocs |
| `Models()`（20 个别名） | 23.9 ms/op，49 MB/op，75319 allocs | 1.8 ms/op，6.6 KB/op，34 allocs |
| `Models()`（无路由表） | 0.72 ms/op，618 KB/op，1810 allocs | 0.15 ms/op，411 B/op，5 allocs |

这是进程内微基准，只测候选计算，不含隧道往返；没有在真实几百节点的集群上验收。

## 会话亲和

`-session-affinity`（默认开启）让同一段对话持续落在同一个节点与运行时上——对本地 CLI 后端就是同一个账户，它的上游提示缓存已被这段对话预热。会话 key 依次取请求头 `X-Session-Id`、`Session_id`（Codex 发送）、`X-Claude-Code-Session-Id`（Claude Code 发送）、`Conversation_id`，再取请求体 `prompt_cache_key`，最后取 Anthropic 的 `metadata.user_id`；超过 512 字节的值忽略。Ollama 与 Gemini 原生前门只看请求头。key 按租户限定（租户 ID 拼在前面），只以 FNV 哈希的形式进入调度器，不写日志。

带会话 key 的 Chat/ChatStream 与原生 Messages 请求，无论 `-scheduler-policy` 是什么，目标内都按会话 key 的 rendezvous 哈希排序（与 `prefix_hash` 同一套排序与「无空闲槽者靠后」规则），会话 key 优先于提示前缀。优先级、权重、熔断与限流冷却照常先生效：首选候选被熔断或冷却时，对话换到排名第二的候选。额度紧张或用完的账户（见「按订阅额度主动降级」）同样排到后面，对话会在首选账户用完之前换走；有空闲槽的快到期账户排到哈希首选之前；已有钉选的对话不为它迁走（见下）。

**会话钉选**（`scheduler/sessionpin.go`）：成功服务带会话 key 的 Chat/ChatStream 与原生 Messages 首轮后，调度器记住这次的账户（节点与运行时，不区分模型：同一对话会混用主模型与较轻的模型，按模型钉选会被每次切换覆盖），下次排序时该账户的候选排在哈希首选之前。这样对话离开首选（额度用完、冷却、额度紧张）后会留在迁去的账户上，首选恢复后也不迁回去，提示缓存只重建一次。钉选只是排序偏好：被钉选的候选没有空闲槽、额度或资源紧张、冷却或熔断时照常让位，之后服务的候选成为新的钉选。它不为快到期的其他账户让位；所有账户都紧张时，它在紧张账户之间也排在已用比例更低的账户之前（`scheduler/policy.go` 的 `orderRank` 与 `compareInTier`）。

- 钉选在最后一次刷新后保留 `-session-pin-ttl`（默认 1h）。只在钉选变化、或已过 TTL 四分之一时写入；每个带会话 key 的请求读取一次，读写各有 250ms 超时，失败时这次请求按哈希排序。
- 配置了 `-redis-addr` 时存放在 Redis 键 `aisw:sched:session-pin:<哈希>` 中，所有副本共享（代码在 `scheduler/redissessionpin/`）；只保存按租户限定的会话 key 的 64 位哈希与候选，不保存 key 本身。未配置 Redis 时每个副本各自保存在内存中（至多 65536 条）。Claude CLI 兼容桥接自 2026-12-17 起保留 CLI 默认的提示缓存，但常驻 CLI 已被续接绑定在原节点，亲和带来的额外缓存收益主要体现在 Codex 与支持前缀缓存的 HTTP 后端上。关闭 flag 后会话 key 被忽略，行为与此前相同。

## 工作流 Job 的持久队列（asynq，2026-11-14）

「tunnelserver 的四条约束」第二条"不排队"说的是隧道数据面：`Dispatch` 没有空闲槽就立刻返回 `ErrorBackpressure`，这一点没有变。本节是它上面的一层：`jobqueue/` 把 JSON 工作流提交（`POST /v1/workflows/{id}/runs`）与 ComfyUI 图像生成放进一个存放在 Redis、由所有副本共享的持久队列，也就是 [架构说明](../../docs/architecture.md) 所写的「AIServeWeave 队列」。

- **开启方式与默认值。** `-workflow-queue-max-wait > 0` 开启，并且**必须同时配置 `-redis-addr`**，否则拒绝启动。默认 `0` 表示不排队：所有节点都忙时提交立即失败，与以前的默认行为一致。旧版的进程内轮询等待（`scheduler.QueueMaxWait` 等）已删除，`scheduler.SubmitWorkflow` 现在只派发一轮。
- **提交立即作答。** 开启后，每个 JSON 提交都直接入队，不先尝试派发，避免长时间的 GPU 任务被不断抢到空槽的新请求饿死。响应是 202 `{status: queued, durability: shared_queue, queue_position}`。本副本完全看不到具备工作流能力的节点时，仍立即答 404 `workflow_backend_not_found`。带文件的 multipart 提交保持同步，因为文件字节只存在于本次请求中。
- **由任意副本的 worker 派发。** 每个副本运行 `-workflow-queue-concurrency`（默认 8）个 asynq worker。worker 取到任务后会持有最多 10 秒，期间按 `-workflow-queue-retry-interval`（默认 1s）重试派发。持有到期后把任务交还队列，让其他副本接手；本副本可能缺少通往空闲节点的隧道，交还就是为了绕开这种情况，同时也限定了一个卡在忙碌节点上的任务能挡住后面任务多久。交还不计为失败。单次提交最长 30 秒；副本关停时最多等 35 秒让在途提交完成并写入绑定。
- **至少一次投递、至多一次提交。** worker 提交前先在共享记录中写入意图（`queued → dispatching`）。写入意图对同一次投递是幂等的，回复丢失时重试不会误判。之后的投递若发现只有意图、没有绑定，说明上一个 worker 死在提交途中，于是把 job 标为 `failed/submit_outcome_unknown`，绝不重新提交。
  - **会重试的失败**，只限能确定后端从未见过的：背压、限流、`runtime_closed`、本副本没有可用节点，以及带 `runtime.ErrNotDelivered` 标记的连接失败。这个标记只打在两种情况上：隧道请求在 `RequestEnd` 之前就失败；Agent 到 ComfyUI 的拨号从未连通。标记作为隧道哨兵原因 `ErrNotDelivered` 跨隧道传递。
  - **按「结果未知」处理的失败**：其他连接失败（slot 在 Agent 收到请求后断开、ComfyUI 在 prompt 发出后断线）、上游错误、超时。
  - **同步派发同样适用**：`scheduler.SubmitWorkflow` 换候选重试时用的是同一规则，同步路径也不会因为这类断线而生成两次。
- **界限**（「任何一跳都不得无界缓冲」）：
  - `-workflow-queue-max-waiters`（默认 64）是**全集群**的已准入 job 上限，超出返回 429 `queue_full`，并带 `Retry-After: 5`；
  - 每个 job 的等待期限是 `-workflow-queue-max-wait`，到期以 `queue_timeout` 失败；
  - 超过 4 MiB 的载荷不入队，直接同步派发；
  - 绑定好的图（含提示词）只在任务完成前留在 Redis，且从不写入日志。
- **任意副本都能查询。** 本地查不到时，状态、事件流、取消、产物列举会去读共享记录，租户不符一律答 404：
  - 排队中：返回名次。事件流先推送 `queue_changed {position}` 帧，派发后接上节点自己的事件。
  - 已派发：先把绑定恢复到本地 job 表，再走原有流程。
  - 被队列判为失败或取消：返回终态，带 `error_code`（`queue_timeout`、`submit_outcome_unknown`、`node_not_allowed`、`cancelled`），产物为空列表。
  - 取消排队中的 job 会立即得到 `cancelled`，因为没有后端见过它。取消请求如果落在某次提交尝试期间，会被记下；该次尝试若因节点忙而交还，job 直接变为 `cancelled`，不会再提交；若节点已接单，运行会被立刻中断。
  - 事件流排队期间每 15 秒发一行 SSE 注释保活，名次变化时才发 `queue_changed`。
- **Redis 不可用时。**
  - **单次调用有界**：每次 Redis 调用最长 2 秒；共享客户端读写超时 1 秒，只重试 1 次。
  - **入队失败**：退回同步派发。这样做是安全的，因为没有 asynq 任务的记录永远不会被派发。只有 asynq 投递失败、而且无法撤回准入记录时，才答 503 `queue_unavailable`。
  - **查询失败**：本副本查不到、又读不到共享记录时，状态、取消和产物都答 503 `queue_unavailable`，而不是 404，避免客户端以为 job 不存在而重复提交。
  - **最终写入失败**：worker 写入结果失败时会交还任务，由下一次投递重新判定。等待中的 job 超过「最长等待 + 持有 + 提交 + 1 分钟」仍未结束（例如入队在交给 asynq 之前崩溃），下次读取时以 `queue_timeout` 收尾。
  - **图像等待**：轮询能容忍短暂的读取失败；放弃等待时，会尽力撤回仍在排队的任务。
- **Redis 要求：** Redis 7+（脚本用 `TIME` 后写入），`maxmemory-policy noeviction`；Compose 的 Redis 已开启 AOF。`-workflow-queue-name`（默认 `aisw-workflow`）是共用同一个 Redis 时的隔离单位，同一机群的所有副本必须一致。asynq 自己的键前缀固定为 `asynq:`。
- **升级顺序。** 所有副本都升级后才能打开队列。旧副本读不到共享记录，会对排队中的 job 答 404。
- **已知限制。**
  - 访问策略在入队时冻结，受最长等待时长约束。
  - FIFO 只是近似的：worker 手上持有的任务和交还后的任务，顺序会变化。
  - worker 在节点已接单、但绑定还没写入时崩溃，job 会显示为 `submit_outcome_unknown`，而节点上的运行仍在继续（孤儿运行）。不会重复生成。
  - 从未派发的 job 不写入控制面，因此不会出现在控制面的 Job 历史和运维实时视图里。
- **可观测**：`gateway_workflow_queue_depth`、`gateway_workflow_queue_wait_seconds{outcome}`、`gateway_workflow_queue_rejected_total{reason}`、`gateway_workflow_queue_store_errors_total{op}`、`gateway_workflow_queue_held`，见下方「指标」。旧的 `gateway_scheduler_queue_*` 已移除。

## 对话请求的全集群等待队列（Redis，2026-11-14）

新的 Chat Completions、Responses（`Chat`/`ChatStream`）与原生 Messages 会话（`MessagesStart`）在一轮派发里尝试过的每个候选都繁忙时，会进入 `waitqueue/` 中由所有副本共享的 Redis FIFO 等待，而不是立即返回 429。**派发始终留在持有客户端连接的副本上**：队列只决定何时可以再试，不决定请求去哪里，因此隧道「不转发」的约束不变。

- **开启方式与默认值。** 配置 `-redis-addr` 时默认最长等待 180 秒。未配置 Redis 时默认关闭。显式设置 `-chat-queue-max-wait > 0` 必须同时配置 Redis，显式设为 `0` 会关闭队列。Compose 可用 `GATEWAY_CHAT_QUEUE_MAX_WAIT` 和 `GATEWAY_CHAT_QUEUE_MAX_WAITERS` 覆盖等待时长和容量。
- **只等「繁忙」。** 只有每个被尝试的候选都返回 `ErrorBackpressure` 时才排队，包括 Gateway 找不到空闲隧道槽，以及 Agent 的运行时并发上限、整机准入或 CLI 会话池已满。以下情况都立即返回，因为等几秒改变不了结果：
  - 限流（`rate_limited`）
  - 连接故障
  - 不可重试的失败
  - 没有候选
  - Messages 续接（必须回到原节点）
- **按模型分通道的 FIFO。** 每个请求的模型各有一个 FIFO 通道，饱和的模型不会挡住其他模型的等待者；全集群的等待数上限仍按所有通道合计。每张票的序号由 Redis `INCR` 产生。只有名次在本通道 `-chat-queue-head-window`（默认 8）以内的票，才会按 `-chat-queue-retry-interval`（默认 250ms，最小 50ms）重跑派发。
- **领票与放回。** 获得资格的票在这一轮派发期间被原子地领走，不再占用头部窗口，也不计入等待数。非流式 Chat 在这一轮里跑完整个推理，所以这一点很重要。如果这一轮仍发现全部繁忙，票会用原来的序号放回，排队位置不变。
- **停滞逃逸。** 队首的票可能属于连不到空闲节点的副本。若本通道的排队请求在 4 个轮询间隔内都没有成功派发，每个副本在本通道里最早的那张票也获得资格。这样常态下保持 FIFO，又不会因队头阻塞卡死。
- **界限**：
  - `-chat-queue-max-waiters`（默认 128，最大 1024）是**全集群上限**，超出的请求立即得到 429，并带 `Retry-After: 1`；
  - `-chat-queue-max-wait` 限定单个请求的等待时长；
  - 每张票带一个租约（max(10×间隔, 5s)），每次轮询都会续期；崩溃副本的票过期后，由下一次脚本清除。
  - 时间一律取 Redis `TIME`，不依赖各副本时钟一致。
- **热路径不变。** 只有第一轮发现全部繁忙的请求才会进入 Redis，未饱和时请求路径上没有 Redis 调用。新请求仍可能抢在等待者之前拿到空出的容量（插队）。
- **Redis 故障。** 进入、轮询或放回队列时出错，会立即返回最近一次繁忙错误，也就是 429（fail-open，与限流器一致），同时累加 `store_errors` 指标，日志按间隔限频。每次调用最长 min(max(2×间隔, 250ms), 1s)，Redis 无响应时请求不会被扣住。客户端在等待中断开时，按取消计，不算存储错误。
- **隔离。** `-chat-queue-name`（默认 `aisw-chat`）是共用同一个 Redis 时的隔离单位。
- **不按租户公平。** 租户并发配额（`ratelimit`）在进入调度器之前生效。
- **可观测**：
  - `gateway_scheduler_chat_queue_depth` 现在表示**本副本**的等待数，集群总数需跨副本求和；
  - `gateway_scheduler_chat_queue_wait_seconds{outcome}`，`outcome` 新增 `lost`、`store_error`；
  - `gateway_scheduler_chat_queue_rejected_total`；
  - 新增 `gateway_scheduler_chat_queue_store_errors_total{op}`。

## 节点资源压力降级（2026-11-14）

Agent 在心跳中上报实时 CPU、内存与准入判断（`Heartbeat.load`，见 [Agent README](../aiServeWeaveAgent/README.md#整机准入与负载上报)）。

- **降级，不跳过。** Gateway 把它保存在节点状态中（`NodeInfo.Load`）。处于资源紧张的节点在所有调度策略（least_load、power_of_two、prefix_hash、会话亲和）中都排到最后，但不会被跳过：Agent 自己的准入才是硬闸门，资源紧张的节点也可能是唯一能服务的节点。
- **未上报不算紧张。** 节点不再 Live 时，它报告的压力会被忽略。没有上报负载的旧版 Agent 显示为「未上报」，永远不视为资源紧张。
- **对外展示。** `GET /internal/v1/nodes` 的节点视图带 `load`（经 `common/nodeview` 允许列表渲染）；指标为 `tunnel_server_node_pressure{node_id}`。
- **断线与重连。** 节点断线时，压力指标复位为 0；重连后、首次心跳之前，负载为「未上报」，不沿用上一条流的数据。超出 JSON 可表示范围的时间戳在解码时视为未上报。

## 图像生成

`POST /v1/images/generations` 有两条路径，按请求的 `model` 分流（`images_handler.go`）；`POST /v1/images/edits` 只走推理路径（见下）：

| 请求 | 走向 |
| --- | --- |
| `model` 精确等于某个节点发布的图像模型（带 `runtime.CapabilityImageGeneration`），或经模型路由别名解析到这样的模型 | 推理路径（`images_inference.go`） |
| `model` 为空，或不是任何已发布的图像模型 | 下面的 ComfyUI 模板路径，行为不变；未配置 `-images-workflow-id` 时仍答 404 `endpoint_not_configured` |

按模型 ID 调度，不同图像模型互不替代。请求里的模型没有就绪节点时，落到 ComfyUI 路径或 404，不会悄悄换成另一个模型。`GET /v1/models` 会列出图像模型。

**推理路径**目前唯一的后端是 Agent 的 Codex CLI 运行时（模型 `codex-image`，见 [Codex 包说明「图像生成」](../aiServeWeaveAgent/codexcli/README.md#图像生成)）：

- 经 `Scheduler.GenerateImage` 派发隧道操作 `OPERATION_IMAGE_GENERATE`。读到元数据之前的可重试失败换下一个候选；读到元数据之后不再重试，因为节点已经消耗了账户的生图额度。
- 后端接受提示词、尺寸提示与参考图：`n` 只能是 1，`response_format` 只能是 `b64_json`，`quality`、`background` 只接受 `auto`，`style`、`output_format`、`output_compression`、`moderation`、`partial_images`、`stream` 一律按名字拒绝。
- `size` 接受 `auto` 或 `<宽>x<高>`（每边 1–16384），作为**提示**经隧道交给运行时（`runtime.ImageRequest.Size`）。Codex 无法选择输出尺寸，只能写进提示词让模型尽量照做，实际尺寸可能不同；格式不对答 400 `invalid_request`。
- **参考图**走 `POST /v1/images/edits`（`images_edits.go`）：只接受 `multipart/form-data`，`image` 或 `image[]` 分片（可混用，按出现顺序）1–16 张，按字节判定须为 PNG/JPEG/WebP/GIF，合计 ≤ 24 MiB（`runtime.MaxImageInputBytes`），请求体 ≤ 25 MiB（超出 413 `request_too_large`）；其余文本字段与 generations 的推理路径同一套规则，`user` 忽略，`mask`、`input_fidelity` 及不认识的字段按名字拒绝。请求体逐片有界读取。参考图作为 `runtime.ImageRequest.Images` 过隧道，整条消息远低于隧道 33 MiB 的消息上限。
- 带参考图的请求只派发给以 `runtime.CapabilityImageEdit`（`image_edit`）发布该模型的实例（`Scheduler.ImageEditCandidates`），因此不认识参考图字段的旧 Agent 与 Gemini CLI 不会被选中而静默丢图。模型是图像模型但没有这项能力时答 400 `unsupported_parameter`（`image is not supported for model …`）；模型不存在时与 generations 一样按派发错误答复。
- 图像经有界缓冲读取（`MaxImageResponseBytes`，32 MiB），字节数必须与元数据完全一致，再以 `b64_json` 返回；`data[0].revised_prompt` 带回后端实际使用的提示词。
- 超时沿用 `-images-generation-timeout`（默认 120s），超时答 504；账户生图额度耗尽答 429。
- 不需要 API Key 也能用；有 Key 时把 `tenant_id`/`key_id` 作为归属标识带过隧道，它们不是凭据。提示词不写日志。
- 不要在模型路由里把 `gpt-image-2.5-flare` 之类的 OpenAI API 模型 ID 设成指向 `codex-image` 的别名：Codex 无法指定上游图像模型，这样做等于给输出标错型号。

**ComfyUI 模板路径**（STATUS.md 的 P2）把 OpenAI-compatible 图像生成请求映射到管理员指定的单一 ComfyUI 工作流模板。

- **`-images-workflow-id` 未配置时该路由照常挂载但答 404**，与其余工作流路由「路由总是挂载、由配置决定行为」的既有模式一致。配置了但对应模板在启动期缺少必填 `prompt` 字符串输入、或没有至少一个 `Type == "image"` 的 `Output`，进程直接启动失败（`main.go` 的 `validateImagesWorkflow`）——这是一次性静态检查，**不会**在 `-workflow-source=controlplane` 热替换目录时重新触发；一次剥离了所需字段的重新发布，只会在下一次请求时表现为 400/500，不是启动失败。
- **约定优于配置**：调用方的 `prompt` 绑定到模板声明的 `prompt` 输入，`size`（`"WIDTHxHEIGHT"`）仅在模板同时声明了 `width`/`height` 整数输入时才被接受，`quality`/`style` 同理仅在模板分别声明了同名字符串输入时才被接受，否则均按名字拒绝。没有单独的输入名映射配置——这样模板经控制面热替换时，映射关系不会与它的 `Inputs` 声明脱节。
- **全程同步**：内部经 `scheduler.SubmitWorkflow`（与 `/v1/workflows/{id}/runs` 共用同一个入口）提交后，以注入的 `runtime.Clock` 驱动的 500ms 固定间隔轮询 `WorkflowStatus` 直到终态或 `-images-generation-timeout`（默认 120s）超时；超时答 504，运行本身在节点上继续、不被取消，job 记录早于轮询循环写入，因此仍可用 `GET /v1/jobs/{job_id}` 查询。开启工作流持久队列时，生成任务与普通工作流 Job 进入同一个队列（`kind=image`）公平竞争，本处理器在同一个 `-images-generation-timeout` 预算内等待任一副本派发，再从本副本轮询结果：
  - 预算内仍未派发：撤回任务，答 429 `queue_timeout`；
  - 结果未知：答 502 `submit_outcome_unknown`；
  - 客户端断开时任务仍在排队：撤回任务。
- **产物筛选是运行期的扩展名约定，不是结构化的图判定**：`runtime.ArtifactRef` 不携带节点身份，因此无法把一次产物与模板声明的哪个 `Output.Node` 关联；实现上，`WorkflowArtifacts()` 结果里 `Type == "output"` 且文件名后缀属于已知图片扩展名（`.png .jpg .jpeg .webp .gif .bmp`）的才被当作生成图像，其余（包括模板作者自己保存的非图像调试产物）静默跳过。零个合格产物答 500。
- **`response_format=b64_json`（默认）** 经 `OpenArtifact` 有界读取（`MaxImageResponseBytes` 32 MiB，刻意远小于产物传输本身的 512 MiB 上限——把一个足尺寸产物 base64 膨胀进一个 JSON 响应体不是同步处理器该做的事）后 base64 编码；**`response_format=url`** 直接返回既有的 `GET /v1/artifacts/{artifact_id}` 路径，不新增同步持久化，靠该路径本就有的「优先读持久副本、失败回退实时节点拉取」覆盖异步持久化器还没赶上的窗口。
- **`n` 目前只接受 1**，按名字拒绝而不是静默忽略。
- **`quality`/`style` 与 `size` 同一约定**：调用方给出的 `quality`/`style` 只有在已配置模板同时声明了名为 `quality`/`style` 的输入时才会被兑现，否则按名字拒绝；本端点不解析或校验它们的取值（OpenAI 自己的 `"standard"/"hd"`、`"vivid"/"natural"` 枚举是 DALL-E-3 专属的，而这里的模板是任意一张 ComfyUI 图），原始字符串直接绑定给模板，与 `prompt` 相同。
- 本项实现过程中发现并修复了一处独立于本功能之外的既有缺陷：`runtime.WorkflowStatus.OutOfMemory` 此前从未真正跨隧道传输（`tunnel.proto`/`common/tunnelwire` 都缺这个字段），意味着 A06 的 `gateway_workflow_job_oom_total` 指标在生产环境里从未被真正观测到过 true。
- 本机无真实 ComfyUI/GPU 环境验证，与 A06 同一先例，默认测试套件（假节点）作为交付依据。

## Anthropic Messages

`POST /v1/messages`（STATUS.md 的 P2）是 Anthropic Messages 协议的文本+图片+工具调用子集；图片与工具调用支持来自后续的 `ChatMessage.Content` 结构化改造。实现见 `httpapi/anthropic.go`。

- **架构与 Responses 相同：在边界处转换，不新增调度路径。** 请求在 `toRuntime()` 里被转换成与 `chat.go`/`responses.go` 完全同一个 canonical `runtime.ChatRequest`，经同一个 `Scheduler.Chat`/`ChatStream` 派发，因此一个只会 Chat Completions 的后端在不知道 Anthropic 协议存在的情况下就能服务这个端点；不改动 `common/runtime` 核心类型或调度逻辑。
- **`image` 内容块已支持**（STATUS.md 的 P2 ChatMessage.Content 结构化改造，`anthropicContentRun`）：`source.type` 为 `"base64"`（`media_type`+`data`）转换成 `data:` URI，`"url"` 直接透传，两者都落进 `runtime.ChatMessage.ContentParts` 的 `image_url` 部件——与 `common/runtime/openai` 后端 DTO 及 Chat Completions 前门共用同一个 `runtime.ContentPart`/`ContentImageURL` 类型，三个前门（Chat Completions、Responses、Anthropic Messages）产出的候选消息在到达调度器时已经是同一个形状。一条消息的 `content` 若全部由 `"text"` 块组成（或本身是裸字符串），仍然收敛成普通字符串 `Content`，与加入这项之前逐字节一致——只有真的出现非文本块时才会用到 `ContentParts`/`ToolCalls`。
- **对话中途的 `{role:"system"}` 轮次与延迟工具**（`httpapi/anthropic_system.go`）：新版 Claude Code 会在 `messages` 里插入 `role:"system"` 轮次，用来传提醒和工具变更。转换路径的处理：
  - 文本块（或裸字符串）合并成一条 **user** 消息。不转成 system，因为不少后端的聊天模板不接受首位之后的 system 轮次。如果这条消息出现在 assistant 的工具调用和工具结果之间，就挪到工具结果之后，让每个工具调用后面紧跟它的 tool 消息。块上的 `cache_control`、消息上的 `clear_at`/`output_config` 忽略。
  - 工具集合由 `anthropicActiveTools` 一次算出：带 `defer_loading: true` 的已声明工具先隐藏；`tool_addition`（`tool_reference` 引用已声明工具，或 `tool_definition` 给出新定义、可覆盖同名）激活工具，`tool_removal` 停用工具；`tool_result` 里的 `tool_reference`（`tool_name`，客户端 ToolSearch 的结果）同样激活工具，并在结果文本中渲染为 `Tool loaded and now callable: <name>`。引用未声明的工具忽略。最终顺序：未延迟的工具按声明顺序，其余按首次激活顺序。
  - system 轮次里出现不认识的块类型、点不出工具名的工具块、`tool_removal` 带定义、内容不是字符串也不是块数组，都返回 400，`error.message` 末尾带 `capability_rejected: mid_conv_system`；Claude Code 匹配到这个标记会去掉 system 轮次重发并在本次对话保持关闭，作为兜底。`tool`、`developer` 等其他角色仍然只点名报错。
  - 原生 Messages 路径（Claude CLI 模型）不经过这里，但复用同一套 system 轮次解析与 `anthropicActiveTools`，见「Claude Code 原生 Messages」的请求整形。
- **工具调用（`tools`/`tool_choice`/`tool_use`/`tool_result`）已支持，复用既有 `ToolCalls`/`ToolCallID` 字段，不新增核心类型**：这层交互形状原本被列为独立缺口，核实后发现今天的 `runtime.ChatMessage.ToolCalls`/`ToolCallID`——OpenAI 前门早已使用的同一对字段——足够表达它。`tools`（Anthropic 扁平的 `{name, description, input_schema}` 形状，无 `"function"` 包装）映射成 `runtime.Tool{Type:"function", ...}`；`tool_choice` 的 `"auto"`/`"none"` 原样传递，`"any"`（至少调用一个工具）映射到 OpenAI 词汇里最接近的 `"required"`，`"tool"`（指名一个工具）重新编码成 OpenAI 具名工具选择的对象形状；`disable_parallel_tool_use` 没有对应的逐请求旋钮，被静默忽略——与 `ollama.go` 对 `keep_alive` 的处理同一先例。一条 assistant 消息里的 `"tool_use"` 块变成该消息的 `ToolCalls`（可以与同一回合的文本块共存，就像 OpenAI 的 assistant 消息能同时携带 `Content` 和 `ToolCalls` 一样）；一条 user 消息里的 `"tool_result"` 块被拆分成一条独立的合成 `"tool"` 角色消息（`ToolCallID` + 结果文本），因为 Anthropic 把工具结果嵌在 user 回合的内容块里，而其余每个前门的 canonical 形状都要求它是一条独立消息——原始块顺序在拆分后的消息切片里保持不变。`tool_result.content` 里的图片块目前按名字拒绝：还没有任何前门的 `"tool"` 角色消息携带 `ContentParts`。
- **流式响应里的工具调用遵循 Anthropic 自己的顺序纪律**：内容块严格顺序化，一次只开一个——收到第一个工具调用增量时，若开头的文本块（index 0）尚未关闭就先关闭它，再为该工具调用开一个新的 `tool_use` 块（`content_block_start` 携带 `id`/`name`，`input` 先给空对象）；后续参数片段以 `input_json_delta.partial_json` 逐段追加，从不在服务端拼接解析。这依赖一个未强制校验的假设：本仓库目前对接的 OpenAI 兼容后端都是把一次工具调用完整流完再开始下一次，不会把两个调用的参数片段交替发送——真交替到达时，本实现会在收到新索引时把上一个块关闭、开一个新块，仍能产出合法但更琐碎的分块序列，而不是缓冲重排（「任何一跳都不得无界缓冲」）。
- **`system` 字段的归约规则不变，仍是纯文本**：顶层 `system`（字符串，或全为 `"text"` 块的数组）映射成一条前置的 `Role: "system"` 消息——Anthropic 协议本身把 `system` 定义为纯文本，从不携带图片或工具块，因此它复用的是更窄的 `anthropicText`，与 `messages[i].content` 走的 `anthropicMessageToRuntime` 分开维护。`messages[i].role` 只接受 `"user"`/`"assistant"`，其余角色（含 Anthropic 协议里不存在于 `messages` 数组的 `"system"`）按名字拒绝。
- **`document` 内容块已支持**（STATUS.md 的 P2 多模态输入，紧接图片支持之后交付）：`source.type` 为 `"base64"`（`media_type`+`data`）转换成 `data:` URI、`"url"` 直接透传——与 `image` 块共用同一个来源归约逻辑（`anthropicImageSourceJSON.toURL`），只是落进 `runtime.ContentPart` 的 `"file"` 部件（`runtime.ContentFile{URL, Filename}`）而不是 `image_url`；可选的 `title` 字段透传为 `Filename`。一个含 `document`（与含 `image` 同理）的内容块运行不再把 `text` 块收敛成纯字符串，而是各自渲染成 `ContentPart`。
- **思考内容渲染为 `thinking` 块**：后端返回的 `runtime.ChatMessage.ReasoningContent` 在非流式响应里成为打头的 `thinking` 块，流式响应里先开 `thinking` 块、逐段发 `thinking_delta`，再开 `text` 块。后端是 Anthropic（`kind: anthropic`/`anthropic_compatible`）时，上游签过名的 `thinking` 块与 `redacted_thinking` 块原样输出：非流式按原顺序渲染、带 `signature`/`data`，流式在 thinking 块内发 `signature_delta` 后结束该块，`redacted_thinking` 整块开始即结束。其他后端产出的思考没有签名，`signature` 为空字符串。客户端在后续请求的 assistant 回合里回传的块：带非空 `signature` 的 `thinking` 与带 `data` 的 `redacted_thinking` 被保留并经隧道送回 Anthropic 适配器原样回放（工具循环里 Anthropic 要求如此；伪造的签名由上游拒绝），其余适配器忽略它们；没有签名的块是本前门为其他后端渲染的思考，被**丢弃**。user 回合里的 `thinking` 块仍按名字拒绝。请求参数 `thinking` 见上文「请求侧开启思考」；最后一个 assistant 回合调用了工具却没有带回签名块时，Anthropic 适配器不开启思考，以免上游 400。
- **仍按名字拒绝的来源**：`document`/`image` 来源里指名 `"file"`（引用 Anthropic 自己 Files API 已上传的文件）同样按名字拒绝，本 Gateway 没有那个 Files API 可用来解析这个引用。
- **`max_tokens` 是必填字段**，Anthropic 协议本身如此要求；缺失或非正数答 400，不像 OpenAI 前门那样是可选参数。
- **流式响应是 Anthropic 自己的具名 SSE 帧**（`event: <name>\ndata: <json>\n\n`），不是 OpenAI 前门 `chat.go` 用的裸 `data:` 帧；两者共用底层 `runtime.Stream[runtime.ChatEvent]`，只是 `httpapi/anthropic.go` 另有一套 `writeAnthropicSSE`。`message_start` 在第一次 `Recv` 之前就无条件写出；内容块则随内容到达再打开（`anthropicBlocks`），因为 `thinking` 块必须排在 `text` 块之前，而会不会有思考只有后端知道。为保持此前的块形状，第一个 `tool_use` 块之前总有一个 `text` 块，流结束时也必定至少有一个 `text` 块（哪怕为空），因此一次完全没有产出内容的生成依然有完整的事件序列；结束时依次写出 `content_block_stop`/`message_delta`（携带 `stop_reason` 与 `usage`）/`message_stop`。工具调用之后再到达的文本会开一个新的 `text` 块，而不是写回已关闭的开头块。
- **`stop_reason` 由后端不透明的 finish reason（OpenAI 风格：`"stop"`/`"length"`/`"tool_calls"`……）映射到 Anthropic 封闭词汇**（`anthropicStopReason`）：`"length"` → `"max_tokens"`，`"tool_calls"` → `"tool_use"`，其余（含空字符串）→ `"end_turn"`。
- **已接入 P09/C28 请求检索**，取值 `messages`；经 `x-api-key` 认证的请求同样记录 key 展示形式。
- 错误体是 Anthropic 自己的 `{"type":"error","error":{"type":...,"message":...}}` 形状（`writeAnthropicError`），与 OpenAI 前门的 `openAIErrorBody` 分开；调度失败的分类逻辑（`errors.go` 的 `dispatchErrorDetails`）两边共用，同一次失败在两个协议下报告一致的状态码。

## Ollama 原生 API

`POST /api/chat`、`POST /api/generate`、`POST /api/embeddings`（STATUS.md 的 P2）是 Gateway 对客户端的第二套原生推理前门。实现见 `httpapi/ollama.go`。**与 Agent 怎么连后端 Ollama 实例无关**：`common/runtime/ollama` 对那个后端刻意选择 OpenAI 兼容协议（见该包的包文档），这里只是在 Gateway 对客户端的一侧再开一扇门。

- **架构与 Anthropic 相同：边界处转换，不新增调度路径。** `toRuntime()` 把请求转换成与其他每个前门同一个 canonical `runtime.ChatRequest`/`runtime.EmbeddingRequest`，经同一个 `Scheduler.Chat`/`ChatStream`/`Embed` 派发；不改动 `common/runtime` 核心类型或调度逻辑。
- **范围是「纯推理端点」**：`tools`、`format` 与每条消息的 `images` 一旦出现即按名字拒绝（400），不静默忽略——今天的 `runtime.ChatMessage.Content` 单一字符串没有地方安放它们；`/api/generate` 额外拒绝 `images`/`context`/`raw`/`template`/`suffix`，理由相同（`context` 尤其如此：这里没有可供延续的每请求状态）。`keep_alive` 与 `options` 里除采样参数外的其余旋钮（`num_ctx`、`num_gpu`、`mirostat`……）被静默忽略而非拒绝——这个 Gateway 不管理单个后端进程的内存驻留或上下文窗口大小，没有什么可供遵从或拒绝。
- **`stream` 的默认值与 OpenAI 前门相反**：Ollama 自己的协议里字段整体缺失即视为 `true`，因此 wire 结构体用 `*bool` 区分「缺失」与「显式 false」（`wantsStream()`）。
- **流式响应是换行分隔的 JSON（`application/x-ndjson`）**，不是 SSE：每行一个对象，末尾一行 `"done":true`，与 OpenAI/Anthropic 前门的 SSE 帧完全不同的协议形状。
- **`/api/generate` 把 `prompt`/`system` 归约成两条消息**：`system`（如果非空）映射成前置的 `Role: "system"` 消息，`prompt` 映射成一条 `Role: "user"` 消息，与 Anthropic 前门对 `system` 字段的归约方式一致。
- **思考内容输出为 `thinking` 字段**：`/api/chat` 放在 `message.thinking`，`/api/generate` 放在顶层 `thinking`，与 Ollama 自己的形状一致；流式时思考片段与文本片段各自成行。客户端在请求消息里回传的 `thinking` 被接受但不转发。请求参数 `think`（布尔值或 `low`/`medium`/`high`）转成思考提示，见上文「请求侧开启思考」。
- **不编造未测量的计时字段**：真实 Ollama 的响应还带 `total_duration`/`load_duration`/`prompt_eval_duration`/`eval_duration` 这类计时字段，本 Gateway 不追踪，因此整体不输出（而不是发送一个有误导性的零值）；`prompt_eval_count`/`eval_count` 映射到后端真实上报的 `resp.Usage.PromptTokens`/`CompletionTokens`，是可信数字。
- **模型管理端点明确答「不支持」，不是 404 或误导性的成功**：`/api/create`、`/api/pull`、`/api/push`、`/api/delete`、`/api/copy`、`/api/show`、`/api/tags`、`/api/ps` 统一挂载到 `ollamaUnsupported`，答 501 与 `{"error": "..."}` 说明——Gateway 从不管理任何节点上的本地模型文件，那是每个节点与自己后端之间的事。
- **`/api/embeddings` 是单条 prompt 的旧版端点**，不是批量输入的新版 `/api/embed`——本 v1 前门不实现后者。
- **已接入 P09/C28 请求检索**：三个推理端点分别记为 `ollama_chat`、`ollama_generate`、`ollama_embed`；上面的模型管理路由不派发，不记录。
- 错误体是 Ollama 自己的 `{"error": "..."}` 形状（`writeOllamaError`），调度失败的分类逻辑（`errors.go` 的 `dispatchErrorDetails`）与其余前门共用。

## Gemini 原生 API

`/v1beta/models/...` 是 Gateway 对客户端的 Gemini 原生前门（Google genai SDK、Gemini CLI、CC Switch「Gemini 原生（genai）」使用的协议），实现见 `httpapi/gemini.go`。与 Anthropic、Ollama 前门相同，**在边界处转换成 canonical `runtime.ChatRequest`/`EmbeddingRequest`，不新增调度路径、隧道操作或核心类型**。

- **端点**：`POST /v1beta/models/{model}:generateContent`、`:streamGenerateContent`、`:embedContent`、`:batchEmbedContents`；`GET /v1beta/models` 与 `GET /v1beta/models/{model}` 返回与 `GET /v1/models` 同一份目录（`name` 为 `models/{id}`，一页返回）。模型名按最后一个冒号与动作拆开，`qwen3:8b:generateContent` 可用；带 `/` 的模型名（`Qwen/Qwen3-8B`）同样可用。只服务 `v1beta`：genai SDK 与 Gemini CLI 默认用它，`/v1/models` 已归 OpenAI 前门。`:countTokens` 答 **501**：Gateway 没有所路由模型的分词器，不编造数字。
- **鉴权**：除 `Authorization: Bearer` 外，Gemini 路由接受 `x-goog-api-key` 头（genai SDK 的方式）或 `?key=` 查询参数，只在 Gemini 路由上读取。请求日志不记录查询串。
- **字段名**：Gemini REST 同时接受 snake_case 与 camelCase（官方示例就混用 `system_instruction` 与 `generationConfig`），请求先统一改成 camelCase 再解码；函数参数、函数结果与 JSON Schema 内部的键不改名，数字保持原文。
- **内容**：`text`；`inlineData` 中图片转 `image_url`、音频转 `input_audio`、其他（PDF 等）转 `file`，均为 data URI；`fileData` 按 MIME 转 `image_url` 或 `file`。`role` 为 `model` 的回合是 assistant，其他为 user。请求里的 `thought` 片段（上一轮思考）与只带 `thoughtSignature` 的片段不回放。`executableCode`/`codeExecutionResult` 与没有任何可用数据的片段按名字拒绝（400）。
- **函数调用**：`functionDeclarations` 转为工具；`parameters`（Gemini 的 OpenAPI 子集）里的大写类型名（`OBJECT`/`STRING`）在 schema 位置改成小写，`parametersJsonSchema` 原样使用。`functionCall` 没有 `id` 时补 `call_gemini_N`；没有 `id` 的 `functionResponse` 配对同名函数中最早未回答的调用，配不上返回 400。`functionResponse.response` 只有一个字符串字段 `output`/`result`/`content` 时（Gemini CLI 的形状）取该字符串作为工具结果，否则取 JSON 文本；`functionResponse.parts` 拒绝。`toolConfig.functionCallingConfig.mode`：`AUTO`/`VALIDATED`→`auto`，`NONE`→`none`，`ANY`→`required`，`ANY` 只允许一个函数时指定该函数，允许多个时工具列表收窄到它们。`googleSearch`、`codeExecution`、`urlContext` 等内置工具运行在 Google 一侧，按名字拒绝。
- **生成参数**：`temperature`、`topP`、`maxOutputTokens`、`stopSequences`、`seed` 直接映射；`responseMimeType: application/json` 转 `json_object`，带 `responseJsonSchema` 或 `responseSchema`（同样转小写类型名）时转 `json_schema`；`thinkingConfig.thinkingBudget`（`0` 关闭、`-1` 开启由后端默认、正数为预算）或 `thinkingLevel`（`MINIMAL`…`HIGH`）转思考提示，两者同时给出返回 400。模型名思考后缀与 `[1m]` 标记同样适用（`qwen3:8b(high):generateContent`），后缀覆盖 `thinkingConfig`。`candidateCount > 1`、非 `TEXT` 的 `responseModalities`、`speechConfig`、`imageConfig`、`cachedContent` 拒绝；`topK`、`presencePenalty`、`frequencyPenalty`、logprobs、`safetySettings` 在 canonical 请求上没有字段，被接受并忽略。
- **响应**：`candidates[0].content.parts` 依次为思考（仅当 `thinkingConfig.includeThoughts` 为 true，`thought: true`）、文本、每次工具调用一个 `functionCall`；`finishReason` 为 `STOP`（含工具调用）、`MAX_TOKENS` 或 `SAFETY`；`usageMetadata` 的 `candidatesTokenCount` 不含思考，思考计入 `thoughtsTokenCount`。
- **流式**：`?alt=sse` 时为 SSE（`data: {...}`），否则是逐元素写出的 JSON 数组，与 Gemini 相同。文本与思考片段随到随发；函数调用在 Gemini 里是整个发送、参数为对象，而后端流出的是参数片段，因此调用留到最后一块，与 `finishReason`、`usageMetadata` 一起发出。中途出错时写一个 Gemini 形状的错误元素。
- **嵌入**：`embedContent`、`batchEmbedContents` 合成一次 `Embed` 调用；批量请求里的 `model` 必须与路径一致（或省略），`outputDimensionality` 必须相同。`taskType`、`title` 忽略。
- **错误体**为 Gemini 的 `{"error":{"code","message","status"}}`（`writeGeminiError`），派发失败分类与其他前门共用 `dispatchErrorDetails`；鉴权中间件的 401/402/503 仍是 OpenAI 形状，与其他前门一致。
- **Claude CLI 模型（2026-12-06 起）**：只发布 Messages 能力的模型（Claude CLI）以及以 `toolu_aisw_` 开头的工具续接，与 Chat、Responses 一样走原生 Messages 兼容桥接（`native_gemini.go`）：Gemini 请求先转成 canonical，再改写为 Chat 形式交给 `toNativeMessages`，因此与 Chat、Responses 共用 CLI 会话、续接校验与容量限制。选路径之前与其他对话前门一样经 `awaitConversationModel` 等过一次节点重连。CLI 无法兑现的参数按 Gemini 字段名拒绝（400）：`topP`（1 除外，Gemini CLI 每次都发这个无效果取值）、`seed`、`stopSequences`、`responseMimeType`/`responseSchema`、`mode` 非 `AUTO` 的 `functionCallingConfig`、`temperature` 超出 0..1、非文本片段。函数调用 id 是 CLI 自己的 `toolu_aisw_*`，客户端必须在 `functionResponse.id` 上带回，工具循环才能续接；不带 id 的结果会被配上合成 id，续接校验失败。流式时文本与（`includeThoughts` 时的）思考随到随发，函数调用在最后一块整个发出；心跳是一个不含片段的空候选块而不是 SSE 注释，因为 genai SDK 只按 `data:` 行解析流。用量记入 `gemini_generate`。
- **已知范围**：模型列表与 `GET /v1/models` 同源。指标 `endpoint` 标签新增 `gemini_generate`、`gemini_embed`、`gemini_models`、`gemini_count_tokens`。
- **验收状态**：默认测试通过（`httpapi/gemini_test.go`、`httpapi/native_gemini_test.go`）。**真实 Gemini CLI、genai SDK 与 CC Switch 未验收。** 租户 API 参考（Console 文档种子）尚未收录这些端点。

## 音频转录与翻译

`POST /v1/audio/transcriptions`、`POST /v1/audio/translations`（STATUS.md 的 P2）是 OpenAI 兼容的音频转录/翻译端点。实现见 `httpapi/audio.go`；不同于 Anthropic/Ollama 两个前门，这是唯一需要给 `common/runtime.InferenceRuntime` 新增方法（`Transcribe`）的一次破坏性接口变更，而不是纯粹在边界处转换。

- **`InferenceRuntime` 新增 `Transcribe(ctx, req AudioTranscriptionRequest, audio io.Reader) (AudioTranscriptionResponse, error)`**，转录与翻译共用一个方法与一个 `CapabilityAudioTranscription`：两者的 wire 与后端契约只在请求的 `Task` 字段上不同。`oaibase.Base.Transcribe` 是三个 OpenAI 兼容适配器（ollama、vllm、sglang）共享的实现，调用 `common/runtime/openai.Transcribe` 打 `/v1/audio/transcriptions` 或 `/v1/audio/translations`。
- **没有任何适配器的 `Discover` 会发布这项能力**：三个适配器都只是把调用委托给 `oaibase.Base.Transcribe`，而 `Base` 的能力门禁（`CapabilitiesFor` + `CapabilitySet.Require`）只认从 `Discover` 收到的证据，因此在真正为某个部署接入语音探测之前，每一次调用都会被本地拒绝为不支持，而不是被假定可行——「绝不假设后端支持」原则在这里第一次没有适配器把门打开。
- **音频体从不整体缓冲**：Gateway 收到的是 `multipart/form-data`（`r.ParseMultipartForm` 把过大的分片溢写到磁盘临时文件，与 `submitWithFiles` 对工作流 InputFile 分片的处理相同），文件部分随隧道消费而读取；隧道上新增的 `OPERATION_AUDIO_TRANSCRIBE` 复用 `OPERATION_INPUT_UPLOAD` 的「headers 之后跟 DataChunk」框架，并同样跑在 `SLOT_CLASS_BULK`（`tunnelserver.classFor`），与产物下载、输入上传物理隔离于推理之外。
- **不是 Chat/Embed 那样的多候选重试循环**：`Scheduler.Transcribe` 只接受调用方已经选定的一个 `Candidate`，`httpapi.audioTranscriptions`/`audioTranslations` 经 `Scheduler.TranscriptionCandidates(model)` 取候选、只用第一个——字节一旦开始流向某个节点，换节点重试就需要调用方从头重新读一遍整个文件，与 `UploadInput` 不跨节点重试的既有理由相同。
- **v1 范围**：`response_format` 只接受 `"text"`/`"json"`（默认 `"json"`，只含 `text` 字段），OpenAI 的 `srt`/`vtt`/`verbose_json` 按名字拒绝而非静默降级；`language` 字段只对转录有意义，翻译请求携带它会被拒绝（翻译的输出语言恒为英文）；固定、不可配置的扩展名允许列表（`.mp3`/`.wav`/`.ogg`/`.flac`）叠加与工作流上传共用的字节嗅探（`uploadformat.go` 的 `validateUploadContent`），拦下扩展名与实际字节不符的上传。
- **已接入 P09/C28 请求检索**，分别记为 `transcriptions`、`translations`；指标的 `endpoint` 标签相应为 `audio_transcriptions`、`audio_translations`，此前两者都落在 `other`。
- 错误体是 OpenAI 前门共用的 `openAIErrorBody` 形状，调度失败的分类逻辑（`errors.go` 的 `dispatchErrorDetails`）与其余前门共用。

## Rerank

`POST /v1/rerank`（STATUS.md 的 P2）把文档相对一个查询打分并按相关性排序。实现见 `httpapi/rerank.go`；这是「新增 `InferenceRuntime` 方法」这套破坏性变更模式的试点，音频转录随后复用了同一套模式（见上一节）。

- **`InferenceRuntime` 新增 `Rerank(ctx, req RerankRequest) (RerankResponse, error)`**，新增 `CapabilityRerank` 门禁。`oaibase.Base.Rerank` 是三个 OpenAI 兼容适配器（ollama、vllm、sglang）共享的实现，调用 `common/runtime/openai.Rerank` 打 `POST /v1/rerank`——这不是 OpenAI 自家定义的端点，而是 vLLM、TEI 等自托管 OpenAI 生态服务器沿用 Cohere/Jina rerank 契约形成的事实约定，与 `/v1/embeddings` 有 OpenAI 自己的定义不同。
- **没有任何适配器的 `Discover` 会发布这项能力**：三个适配器都只是把调用委托给 `oaibase.Base.Rerank`，而 `Base` 的能力门禁只认从 `Discover` 收到的证据（或运维经 `Config.CapabilityOverrides` 手工声明），因此在为某个部署确认后端支持之前，每一次调用都会被本地拒绝为不支持——与音频转录同一先例。
- **请求体是纯文本 JSON，不涉及二进制流**：`RerankRequest{Model, Query, Documents, TopN}`/`RerankResponse{Model, Results []RerankResult{Index, Score}}` 走与 Chat/Embed 同款的「wire 解析 → runtime 类型 → `Scheduler.Rerank` → 适配器」路径；隧道上新增的 `OPERATION_RERANK` 与 `OPERATION_EMBED` 同形状（`ShapeSingle`，无 `RequestBody`），跑在 `SLOT_CLASS_INFERENCE`，不是 `OPERATION_AUDIO_TRANSCRIBE` 那种 bulk 槽。
- **是 Chat/Embed 那样的多候选重试循环**：`Scheduler.Rerank` 与 `Scheduler.Embed` 同构，对可重试失败换下一个候选——与音频转录的单候选、不换节点重试不同，因为这里没有已经开始流向某个节点的字节需要担心。
- **已接入 P09/C28 请求检索**，取值 `rerank`；指标的 `endpoint` 标签同为 `rerank`，此前落在 `other`。
- 错误体是 OpenAI 前门共用的 `openAIErrorBody` 形状，调度失败的分类逻辑与其余前门共用。

## 指标

进程里只有一个 `metrics.Registry`（`common/metrics`），隧道服务端、调度器与前门都记录进它，由 `-metrics-addr`（默认 `127.0.0.1:9090`，留空则关闭）上的 `GET /metrics` 以 Prometheus 文本格式导出。**默认只绑回环**：导出内容会点出连到本副本的每一个 `node_id`，那是一份公网监听器没理由对外派发的资产清单；要让集群外的 Prometheus 抓取，前面必须先有鉴权。

三个包各自持有自己的目录（`tunnelserver.Descriptions()`、`scheduler.Descriptions()`、`httpapi.Descriptions()`），help 文本与分桶跟指标定义写在同一个文件里，`main.go` 只负责把它们并起来。

| 指标 | 标签 | 说明 |
| --- | --- | --- |
| `tunnel_server_connected_nodes` | `replica_id` | 与本副本保持可用隧道的节点数 |
| `tunnel_server_roster_version` | `replica_id` | 本副本最后广播的名册版本 |
| `tunnel_server_node_state` | `+node_id` | 0 gone / 1 connected / 2 draining |
| `tunnel_server_control_streams` | `+node_id` | 该节点存活的 Control 流数，长期为 2 说明没察觉死流 |
| `tunnel_server_heartbeats_total` | `+node_id` | 收到的心跳数 |
| `tunnel_server_heartbeat_interval_seconds` | `+node_id` | 相邻心跳间隔，长尾即"心跳迟到" |
| `tunnel_server_node_rtt_seconds` | `+node_id` | 本副本经 Control 流 Ping 测得的链路往返时间，每 15s 一次 |
| `tunnel_server_node_pressure` | `+node_id` | 节点最近一次心跳报告资源紧张时为 1，否则为 0 |
| `tunnel_server_slots_total` | `+node_id,class,state` | `state`: idle\|busy |
| `tunnel_server_slot_faults_total` | `+node_id,reason` | Agent 违反帧契约导致关槽 |
| `tunnel_server_dispatch_total` | `+node_id,operation,result` | `result` 沿用六值约定，无空闲槽记 `backpressure` |
| `tunnel_server_dispatch_duration_seconds` | `+node_id,operation` | 分发到响应释放的整段时间 |
| `tunnel_server_stream_first_event_seconds` | `+node_id,operation` | 只统计渐进式响应，与 Agent 侧同名指标之差即隧道占的那份 TTFT |
| `tunnel_server_frame_bytes` | `+node_id,direction` | 数据面帧大小 |
| `tunnel_server_cancels_total` | `+node_id` | 调用方先走导致的取消 |
| `gateway_rate_limited_total` | `reason` | 被租户配额拒掉的请求。`reason` 取自封闭集合，**租户 id 不进标签**——那会让指标每多一个客户就多一条序列 |
| `gateway_rate_limiter_unavailable_total` | — | 因限流器无法作答而被放行的请求。斜率非零 = 配额正在悄悄失效 |
| `gateway_request_log_dropped_total` | — | 因有界推送缓冲已满而被丢弃的请求记录（P09/C28）。斜率非零 = 检索表正悄悄丢失最近的请求，不代表服务这些请求本身出了问题 |
| `gateway_scheduler_dispatches_total` | `node_id,runtime_id,result` | 与 `tunnel_server_dispatch_total` 之差 = 调度器根本没派出去的请求 |
| `gateway_scheduler_no_candidate_total` | `capability` | 完全找不到可用节点 |
| `gateway_scheduler_retries_total` | `capability` | 可重试失败后换候选 |
| `gateway_scheduler_candidates` | `capability` | 每次选择的候选数，向 1 收拢即失去冗余 |
| `gateway_scheduler_breaker_open` | `node_id,runtime_id` | 候选当前是否被熔断排除 |
| `gateway_scheduler_breaker_trips_total` | `node_id,runtime_id` | 熔断跳闸次数 |
| `gateway_workflow_queue_depth` | 无 | 全集群已准入的工作流 job 数，各副本每 10s 采样一次，跨副本取 `max()` |
| `gateway_workflow_queue_wait_seconds` | `outcome` | 从入队到离开队列的时长，`outcome`∈`dispatched`/`timeout`/`cancelled`/`failed`/`unknown` |
| `gateway_workflow_queue_rejected_total` | `reason` | 队列未接收的提交，`reason`∈`full`/`unavailable` |
| `gateway_workflow_queue_store_errors_total` | `op` | Redis 或 asynq 调用失败 |
| `gateway_workflow_queue_held` | 无 | 本副本 worker 正持有、等待容量的任务数 |
| `gateway_scheduler_chat_queue_depth` | 无 | 本副本当前在全集群等待队列中的对话与 Messages 请求数，集群总数跨副本求和 |
| `gateway_scheduler_chat_queue_wait_seconds` | `outcome` | 排队对话请求的等待时长，`outcome`∈`resolved`/`canceled`/`timeout`/`lost`/`store_error` |
| `gateway_scheduler_chat_queue_rejected_total` | 无 | 因全集群等待队列已满（`-chat-queue-max-waiters`）被立即返回 429 的次数 |
| `gateway_scheduler_chat_queue_store_errors_total` | `op` | 等待队列的 Redis 调用失败；进入或轮询失败的请求立即得到 429 |
| `gateway_http_requests_total` | `endpoint,status` | `endpoint` 是本包十条路由加 `other`；带标识符的六条按形状匹配，工作流 id 与 job id 都不进标签。`job_events` 与 `jobs` 分开：一次 SSE 旁观持续整个生成过程，与毫秒级的状态查询共用直方图，哪个都描述不了 |
| `gateway_http_request_duration_seconds` | `endpoint` | 总响应时间 |
| `gateway_http_inflight_requests` | `endpoint` | 并发数 |
| `gateway_http_ttft_seconds` | `endpoint` | 首字节实际到达客户端（在 `Flush` 之后计量），只有流式会记 |
| `gateway_tokens_total` | `direction` | `prompt`\|`completion`，取后端上报值 |
| `gateway_output_tokens_per_second` | — | 输出 token 数除以请求耗时 |
| `gateway_workflow_jobs_total` | `result` | 工作流 job 按终态结果计数，`jobStore.update` 在一个 job**首次**到达终态那一刻记录（STATUS.md 的 A06）——`ObservedSeq` 已经把这一刻从后续重复轮询里分离出来，因此这里不是「调用方问了几次」的倍数，而是真实的完成量 |
| `gateway_workflow_job_duration_seconds` | `result` | 与上一行同一个记录点观测的墙钟时间：从 job 提交（`CreatedAt`）到首次到达终态 |
| `gateway_workflow_job_oom_total` | — | `gateway_workflow_jobs_total{result=failed}` 的子集：后端适配器（目前只有 ComfyUI）把这次失败分类为显存/内存耗尽（`runtime.WorkflowStatus.OutOfMemory`），依据 ComfyUI history 的 `exception_type`/`exception_message` 做尽力而为的文本匹配，不是稳定契约 |
| `gateway_artifact_transfers_total` | `result` | 一次产物「节点到存储」字节复制的结果，`jobpersist.go` 的 `persistArtifactBytes` 记录 |
| `gateway_artifact_transfer_bytes_total` | — | 已成功复制进对象存储的产物字节数，与上一行同一次调用产生，只在成功时累加 |
| `gateway_artifact_transfer_duration_seconds` | — | 单次产物字节复制耗时，无论成败 |

ComfyUI 适配器自身的队列深度指标（`comfyui_queue_running`/`comfyui_queue_pending`，`runtime_id` 标签）记在 Agent 侧，不在这份表里——见 [Agent STATUS](../aiServeWeaveAgent/STATUS.md#当前实现) 的对应小节；控制面侦测的存储用量指标（`controlplane_artifact_storage_bytes`）同理，见 [ControlPlane STATUS](../aiServeWeaveControlPlane/STATUS.md)。三者合起来是 STATUS.md A06 要求的"队列长度、任务时长、成功率、OOM、产物传输与存储用量"六项观测。

请求路径和自由填写的模型名不进入指标标签。新流式指标的 `route` 只接受运维配置的路由别名。其他指标沿用各自的标签集合，`scheduler` 与 `tunnelserver` 的标签基数测试继续约束模型维度。按模型记账使用用量记录。

排查要点：

- `tunnel_server_stream_first_event_seconds` 与 `gateway_http_ttft_seconds` 之差是前门自己的开销；前者与 Agent 侧 `tunnel_stream_first_event_seconds` 之差是隧道那一跳的开销。三个数字放在一起，"慢在哪一段"就不再需要猜。
- `gateway_scheduler_breaker_open` 持续为 1 而 `gateway_scheduler_breaker_trips_total` 不再增长，说明该候选是持续损坏而不是抖动；反过来跳闸计数斜率高而 gauge 反复归零，就是抖动。
- `aisw_metric_conflicts_total` 应当永远为 0。不为 0 说明某个包用与声明不符的类型记录了某个指标，那条序列的数据正在被丢弃。

### 有效首内容与流终态

覆盖 Chat Completions、Responses、Anthropic Messages、Ollama Chat/Generate 和 Gemini 流式生成（SSE 与 JSON 数组），含通过原生 Messages 转接的路径。从相应处理器开始计时，含解析和调度等待。有效内容是写出并成功 `Flush` 的非空文本、思考文本或工具调用。角色、心跳、空增量、签名、用量和结束元数据均跳过。Gemini 在输出完整函数调用时才计时。

| 指标 | 标签 | 说明 |
| --- | --- | --- |
| `gateway_http_stream_first_content_seconds` | `endpoint,route` | 每条流至多一个有效首内容耗时样本，首内容发出后失败的请求仍有样本 |
| `gateway_http_stream_results_total` | `endpoint,route,result,content` | 每个进入流式处理的请求记一次终态。`content` 为 `flushed` 或 `missing`，可区分首内容前的超时和流中超时 |

`route` 取请求开始派发前的已配置路由别名。未配置路由时的直通模型和未知别名统一记为 `route=""`。`result` 取 `completed`、`incomplete`（Responses 明确返回截断）、`upstream_error`、`timeout`、`rate_limited`、`rejected`、`client_cancelled` 或 `write_error`。兼容推理运行时通过隧道报告的正常 EOF 仍代表上游结束。原生 Messages 另外检查 `message_stop`。进入流式处理前被鉴权或租户配额拒绝的请求由 HTTP 指标记录。旧的 `gateway_http_ttft_seconds` 沿用各协议自己的计时口径。

按路由查看一小时的有效首内容 p95，p99 将 `0.95` 换成 `0.99`。

```promql
histogram_quantile(0.95, sum by (le, endpoint, route) (
  rate(gateway_http_stream_first_content_seconds_bucket[1h])
))
```

同一窗口查看终态样本数。用 `result="timeout",content="missing"` 识别首内容前超时，用 `result="completed",content="flushed"` 统计有有效内容且完整结束的请求。

```promql
sum by (endpoint, route, result, content) (
  increase(gateway_http_stream_results_total[1h])
)
```

仅需更新 Gateway。Prometheus 抓取更新后的 Gateway `/metrics` 可开始采集。生产流量的 p95、p99 和完整成功率待采集。

## Agent 公开安装入口（`/agent/*`）

一行命令安装 Agent 的公开入口（任务见 [.scratch/agent-one-line-install](../../.scratch/agent-one-line-install/spec.md)），实现在 `agentdist` 包。与 `/docs` 一样挂在 `topMux` 上，不经 API Key 中间件。

| Flag | 含义 |
| --- | --- |
| `-agent-dist-dir` | 按版本分目录的制品目录，只服务 `<dir>/<Gateway 版本>/` |
| `-agent-public-url` | 平台公开 HTTPS 源（无路径、用户信息、查询），替换进脚本占位符 `__AISW_PLATFORM_URL__` |
| `-agent-github-repo` | `owner/name`；仅当版本是正式 `vX.Y.Z` 时在 manifest 中给出 GitHub 下载基址 |

两个必填 flag 缺一个、`-agent-public-url` 不是 HTTPS 源、未配置 `-control-plane-addr`（需带 scheme）或控制面 token 时，Gateway 拒绝启动；都不给则不挂载任何 `/agent/*` 路由，现有路由不变。版本目录或 `SHA256SUMS.txt` 缺失时 Gateway 仍启动并记一条警告，manifest 回答 `503`。

| 路由 | 说明 |
| --- | --- |
| `GET /agent/install.sh`、`/agent/uninstall.sh`、`/agent/install.ps1` | 目录中的引导脚本，占位符已替换；`no-store` |
| `GET /agent/v1/manifest` | `{version, platform_url, github?, assets:[{os, arch, name, sha256}], installable, reason?}`；`installable` 为 `false`（`dev`、`-dirty` 或既非发布 tag 也非小写提交号）表示安装脚本会拒绝该版本，启动时同样记一条警告；资产取自 `SHA256SUMS.txt` 中存在于磁盘且符合 `7x-agent_<版本>_<os>_<arch>[.exe]` 命名的文件 |
| `GET /agent/download/<版本>/<文件>` | 只提供当前版本的制品与 `agent.sh`、`agent.ps1`、`SHA256SUMS.txt`；其他版本、其他文件名、含路径分隔符的一律 `404`（支持 Range） |
| `POST /agent/v1/redeem` | 请求体至多 1 KiB，转发控制面 `/internal/v1/agent-install/redeem`（共享密钥 `AISW_CONTROL_PLANE_TOKEN`） |
| `GET /agent/v1/ca` | 转发控制面 `/internal/v1/agent-install/ca` |

转发只转述四类结果：`200` 原样返回（至多 64 KiB）、`404 invalid_code`、`429`（带 `Retry-After`），其余包括控制面 `401/5xx` 与不可达一律不透明的 `503`。请求体、响应体、兑换码与令牌从不写日志；日志里的错误文本经 `runtime.Redact` 去掉令牌。单次转发超时 10 秒。

- **制品与脚本**：`scripts/build-go.sh` 在 Docker 之外生成 `-agent-dist-dir` 所需的版本目录，Gateway 镜像直接拷贝，内容为（Agent 二进制、`agent.sh`、`agent.ps1`、`install.sh`、`uninstall.sh`、`install.ps1`、`SHA256SUMS.txt`），引导脚本为 [install.sh](../../deploy/agent/install.sh) 与 [install.ps1](../../deploy/agent/install.ps1)。反代（Nginx）需把 `/agent/` 前缀转到本监听器，见 [部署说明「已有部署启用一行命令安装」](../../deploy/README.md#已有部署启用一行命令安装)。
- **验证范围**：配置拒绝、manifest（正式版/提交号版本/目录缺失）、占位符替换、下载允许列表与路径穿越/跨版本拒绝、转发的状态映射/鉴权头/请求体上限/不可达、日志不含码与令牌、方法限制都有默认测试。没有对真实控制面与真实 Nginx 的端到端验收，真实环境验收见 [Agent 验收矩阵](../../deploy/agent/acceptance.md)。

## 下一步

1. **OpenTelemetry**：`runtime.Metrics` 这层抽象足以再接一个 OTel 导出器。P08 已经把 Gateway 前门铸造的 `request_id`（`common/reqid`）一路带到 Scheduler 派发决策、Tunnel 分发/完成与 Agent 后端调用，落地为可按 `request_id` 关联的结构化日志，但仍是日志而非独立的 trace 存储——接入真正的 span/trace 后端是独立的一步，见 STATUS.md 的 P08。
2. **Gateway↔Registry 双向认证**：目前 Gateway 只校验 Registry 的服务端证书，不向 Registry 出示客户端证书；要不要让 Gateway 也进入 Registry 签发的 mTLS 体系，等控制面需要更强隔离时再评估。

Registry 侧指标已在 P08 落地，见 [Registry STATUS](../aiServeWeaveRegistry/STATUS.md#指标)。

## 质量门禁

```bash
gofmt -l ./service
go vet ./service/aiServeWeaveGateway/...
go test -race ./service/aiServeWeaveGateway/...
```

`e2e` 包会真的监听回环端口、真的做 TLS 握手、真的跑 Agent 的隧道客户端。它不依赖 GPU、外部网络或真实后端——后端是脚本化的 `runtime.InferenceRuntime`，因为这个包测的是 Agent 与 Gateway 之间发生的事。

## 持久化与访问的现有限制

对照 `httpapi/jobs.go`、`jobevents.go`、`jobrecover.go` 与 `artifacts.go` 核实（R04 初次核实之后，「Gateway 故障切换收尾」补上了产物回退，本节已按现状改写）：

- 公开 Job 响应（提交、状态、取消）输出 J01 设计的 `durability`：
  - `shared_queue`：job 在全集群工作流队列中尚未派发，或被队列判为失败/取消，任一副本都能作答；
  - `memory_only`：只在本副本内存里（未配置控制面，或 `CreateJob` 尚未确认）；
  - `persisted`：控制面已确认落库。

  变化依次为 `shared_queue → memory_only → persisted`，单向。同步派发的 202 总是 `memory_only`，因为提交从不等待持久化。从未派发的排队 job 不写入控制面。Console 的实时 Job 视图经 `adminapi` 的 `workflowview.Job` 契约渲染，尚未携带这个字段。
- `GET /v1/jobs/{job_id}` 与 `GET /v1/jobs/{job_id}/events` 查本副本内存表；开启工作流队列时，未命中再查共享队列记录（保留 24 小时）。后台恢复器只找回非终态 Job 的路由绑定（「工作流 Job」第十一条），因此终态 Job 在副本重启或切换后从数据面查询得到 404，历史只能经控制面的 Job 历史接口查看。
- 产物列举与下载在本地未命中时回退到控制面（第十八条），有 `StorageKey` 时优先从对象存储读取（第十二条）。仍有三处缺口：产物 ID 只在调用方列举时铸造，从未被列举过的 Job 没有可恢复的产物 ID；刚完成、尚未被下一轮 `jobPersister` 持久化的产物，切换副本后会短暂拿不到；未配置 `-artifact-storage` 时下载只能从原节点实时拉取，原节点离线即不可用。

## 控制面管理路由（P02）

`-route-source=file` 是默认值，继续通过 `-model-routes` 读取文件/目录。显式选择 `-route-source=controlplane` 后，由 `routesync` 从 `GET /internal/v1/routes/current` 拉取整套不可变路由；使用已有 `-control-plane-addr` 和 `AISW_CONTROL_PLANE_TOKEN`（或 `-control-plane-token`），不增加数据库依赖。

```bash
mkdir -p ./data/gateway-1
# AISW_CONTROL_PLANE_TOKEN 与 AISW_GATEWAY_ADMIN_TOKEN 由部署环境注入。
aiserveweave-gateway \
  -route-source controlplane \
  -control-plane-addr http://controlplane:8090 \
  -route-state-file ./data/gateway-1/routes.json \
  -route-sync-interval 30s \
  -admin-addr 127.0.0.1:8091
```

此模式必须指定可写的状态文件，且不能同时设置 `-model-routes`。单次拉取超时 5s，默认每轮结束后等待 30s，不重叠；时钟与轮询间隔可注入测试。响应与缓存都限制为 1 MiB 路由正文加 64 KiB 元数据，拒绝空缺的 routes、无效摘要、版本倒退及同版本不同内容。每个副本使用自己的缓存文件，文件所属控制面环境不能混用。

新配置先完整校验，再写临时文件、fsync、原子替换及目录同步，成功后原子切换调度器快照。每个请求及一次模型列表读取只使用一份路由快照；在途请求和已有流不改目的地。控制面故障、无效新配置或缓存写入失败时保留最近有效配置。启动时先检查缓存并尝试拉取；两者均无有效版本则拒绝启动，绝不隐式退回透传。缓存回退后仍报告同步失败，恢复拉取才清除该状态。

`GET /internal/v1/routes` 由运维监听器现有 Token 守卫，返回 `replica_id`、`generated_at`、`mode`、`revision`、`digest`、`applied_at`、`checked_at` 与固定错误代号。文件模式也返回状态，但不算应用了控制面版本。控制面只对 `Fleet.Gateways` 明确配置的端点确认；副本丢失/重复身份、超过一分钟的时间偏差或版本/摘要不匹配均不能成为“全部应用”。这是一轮观测，不是全局原子发布协议。

路由仍是模型映射而非权限：没有匹配别名时保留原名请求语义，标签仍为 Agent 自述的筛选条件。P02 同时修复此前 Weight 只存储却未参与调度的缺口，同优先级权重现在实际影响首选目标；优先级、能力/健康过滤、每目标负载顺序与有限重试保持原职责。选择器也修正了空值边界：声明空标签值要求节点实际携带该标签，缺失标签不再被 map 零值误判为匹配。

### 从文件配置迁移

1. 在控制面受控启用一次 `Database.AutoMigrate`，创建带版本记录的路由表；完成后按部署策略关闭。
2. 平台运维在 Console `/operator/routes` 导入现有 JSON 文件，核对别名、目标模型、标签、优先级和权重，验证后发布第一版。多文件合并后同样限制 1 MiB，重复别名被拒绝。
3. 逐个将 Gateway 改为控制面模式，移除 `-model-routes`，为每个副本挂载独立持久缓存；在 Console 逐个检查实际版本与摘要。滚动接管期间新旧模式可能并存，显示未完成。
4. 配置内容回滚应在 Console 选择历史版本并发布为新版本。若需退出控制面模式，先导出选定版本的 `routes` 数组到文件、校验后显式切回 file 并重启；不得把包含 revision 等元数据的缓存文件直接当作旧路由数组使用。

公开契约见 `common/modelroute`；带宽/内存/历史容量上限和控制面 API 见 [ControlPlane STATUS](../aiServeWeaveControlPlane/STATUS.md#模型路由发布p02)。

## Codex CLI 输出上限兼容

Harness 自动发送的正数 `max_tokens` / `max_completion_tokens`，以及 Responses 的 `max_output_tokens` 会被接收，但 Codex 不执行该上限（Agent `cliagent` 的 Grok、OpenCode、Cursor、CodeBuddy、Qoder、Pi、Antigravity 后端同理，提示文本中的后端名为对应 CLI 名称）。成功响应通过 `X-Gateway-Ignored-Parameters` 和 `Warning` 首部明确提示；JSON 与流式响应一致，未提供上限或实际选中其他后端时不添加提示。其他后端的上限照常传递，采样参数仍按后端能力校验。完整范围、其他前门字段及升级要求见 [Codex 输出上限兼容](../aiServeWeaveAgent/codexcli/README.md#harness-与输出上限兼容)。

## Claude Code 原生 Messages

### DeepSeek Harness 的浏览器访问头兼容（2026-12-10）

Gateway 在原生 Messages 和 token 计数请求中忽略 pi-ai 等客户端附带的 `anthropic-dangerous-direct-browser-access`。原生 Messages 可以继续派给只声明 `anthropic_messages_native` 的 Agent，其余扩展推理头仍要求对应能力。回归覆盖旧 Agent 的流式工具调用和新 Agent 的推理头透传。这项兼容修复只需更新 Gateway，生产请求待验收。

### 原生协议扩展和 token 计数（2026-12-09）

- 原生 SSE 保留上游新增的事件和 `ping`，JSON 聚合跳过未知事件，已知事件和结束帧仍按原规则校验。上游 `Retry-After` 的 HTTP 日期按剩余时间向上取整为秒。
- `kind: claude` 自 2026-12-15 起按[客户端隐私规则](README.md#claude-code-客户端隐私)限制扩展字段和头。其他原生后端保留 `inference_geo` 及后续新增推理字段，由上游校验。追加的 `anthropic-*` 推理头随请求派给声明 `anthropic_messages_protocol_headers` 的 Agent，保留调用方 beta 和 Agent 登录所需的 beta。URL、鉴权和 CLI 控制由平台配置，扩展字段和头不能改写这些配置。
- `POST /v1/messages/count_tokens` 支持 `Authorization: Bearer` 和 `x-api-key`，也接受 `/v1/v1/messages/count_tokens`。请求需要 `model` 和 `messages`，遵循模型、节点和账户访问权限，只派给声明 `anthropic_messages_count_tokens` 的运行时。成功返回上游 `{"input_tokens": N}`。计数使用独立操作，按请求执行限流，不生成模型回复或写入生成 token 账本。模型没有计数后端时返回 404，Claude Code 可继续使用本地估算。
- 升级顺序为 Agent、Gateway。回归覆盖真 mTLS 隧道上的计数、原生 SSE 和 Claude Code `2.1.340` 经模拟上游的计数。生产部署及真实订阅账户的计数资格待验收。参见 [Claude Agent 的计数说明](../aiServeWeaveAgent/claudecode/README.md#上游-token-计数) 和 [Anthropic 计数 API](https://platform.claude.com/docs/en/api/messages/count_tokens)。

连续工具回合的 Agent 修复（2026-11-04）：Agent 按本轮公开 ID 集合校验工具结果，旧的已投递 MCP 邮箱不再污染新一轮数量；等价 beta 列表可继续复用会话，实际增删 beta 在完整归属、历史、工具结果及其他配置匹配时于原节点重建 CLI，从已执行结果恢复。Gateway 的租约、路由和一次性消费规则保持不变，修复已有节点的推理链路只需更新并重启 Agent；平台通过 Gateway 内置制品提供一行命令安装时，还要重建并部署 Gateway 镜像以分发新版 Agent，见 [分发与升级说明](../../deploy/agent/README.md#claude-code-长工具链-400-修复)。跨两个 Gateway、真实 mTLS 与模拟 CLI 的连续回合测试通过；线上真实长任务尚待验收，见 [Agent 续接规则](../aiServeWeaveAgent/claudecode/README.md#生命周期与限额)。

Claude CLI 模型同时支持 OpenAI `/v1/chat/completions`（JSON 与 SSE）：Gateway 将文本、前置 system/developer 和 function 工具转换为 Messages 语义，沿用下述身份校验、Redis 认领与原节点绑定。`finish_reason` 映射为 `stop`、`length` 或 `tool_calls`；流式包含工具索引与参数增量，成功结束发送 `[DONE]`，`stream_options.include_usage` 可请求末尾用量帧。其他 Chat 后端（包括 Codex）仍走原来的 Chat 隧道。

普通多轮 Chat 历史以带角色标记的 JSON 文本提供给新 CLI 回合，当前工具链保持原进程；不重新执行历史工具。`max_tokens` / `max_completion_tokens` 默认 4096、必须为正整数，同时提供必须一致；Gateway 与 Agent 不设置固定输出 token 上限，客户端指定值原样传给 CLI，实际支持范围由 CLI、模型和账户能力决定；支持 0–1 的 `temperature` 和自动工具选择。接受 SDK 默认的 `store: false`（不持久化保存 Chat 回复），`store: true` 明确返回 400。接受 OpenCode 等客户端的 `tools[].function.strict: false`（或省略/null），保留工具定义与 schema；`strict: true` 要求严格 schema 保证，明确返回 400。图片、音频、强制工具选择、`top_p`、`seed`、`stop`、输出 schema 和未知参数明确返回 400。Chat 的转换前后请求均限制为 32 MiB，用量记为 `chat`。完整客户端设置与限制见 [Chat 兼容说明](../aiServeWeaveAgent/claudecode/README.md#openai-chat-completions-兼容)。此兼容层需要更新 Gateway 并重启新版 Agent。

Claude CLI 模型同样支持 `/v1/responses`（JSON 与 SSE）。Gateway 先按普通 Responses 的规则把 `input` 还原为 canonical 消息，再交给上面的 Chat 转换，因此续接沿用 Chat 的身份、完整历史与原节点绑定校验，Agent 无需升级。同一回合的 assistant 文本和工具调用在 Responses 中是独立的项，转换时合并回一条，与 Agent 对 Chat 历史的等价校验保持一致。`function`、`custom`、`local_shell`、`namespace` 工具按普通 Responses 的规则还原类型；`web_search` 类工具照旧略去，并在 `X-Gateway-Ignored-Tools` 中列出。流式按 Responses 生命周期从 `response.created` 输出到 `response.completed`：`max_tokens` 截断以 `response.incomplete` 收尾，会话或上游在发出响应头后失败则以 `response.failed` 收尾。

`max_output_tokens` 默认 4096，必须为正整数，不设置固定上限，客户端指定值经 Chat 转换原样传给 CLI；`temperature` 范围 0–1。以下情况明确返回 400：`top_p`、`text` 以外的 `text.format`、非 `auto` 的 `tool_choice`、`strict: true` 的工具，以及图片或文件内容。默认每轮须在 `input` 中携带完整对话；配置了控制面且调用方认证到真实租户时，也可用 `store: true` 存储轮次、以 `previous_response_id` 续接（含工具续接，只需在 `input` 中提交新的 `function_call_output`），规则见「Responses 持久会话（P2）」；未配置时这两个字段仍按普通 Responses 指名拒绝。与普通 Responses 一样，Codex 等客户端附带的其他字段不会被拒绝，但也不生效。转换前后的请求均限制为 32 MiB，用量账本与指标都记为 `responses`。目前只做过离线端到端验证（真实 Agent 加模拟 CLI，跨副本 JSON/SSE 工具续接；`store`/`previous_response_id` 跨副本续接只做过临时测试验证，默认测试未覆盖），尚未用真实 Claude CLI 或 Codex 客户端联调。

模型目标具有 `anthropic_messages` 能力时，`/v1/messages` 使用独立原生隧道操作，保留文本、附件、工具块顺序与实际用量。兼容桥接路径上，以 user 文本或附件结尾的多轮追问会开启新 CLI 会话，此前回合由 Agent 折叠为带角色的文本记录，图片和 PDF 以编号对应独立内容块。2026-11-04 的 Agent 支持 user 及工具结果中的 base64 图片、PDF/文本、Office 文件与本平台扩展的 `video` 内容块。Office、视频及工具 PDF 需在实际 Agent 配置本地转换依赖，视频音轨由本地 whisper.cpp 识别。URL、文件 ID 和独立音频仍拒绝；OpenAI Chat/Responses 未开放这些附件。Gateway 的原生转发路径无需修改，需更新并重启实际承载 Claude 的 Agent。跨副本真实 mTLS JSON/SSE 与附件工具续接已有模拟转换进程测试；真实 CLI 的 PDF 传输契约已通过，实际转换、模型理解和线上仍未验收，见 [附件协议、配置与验收](../aiServeWeaveAgent/attachments/README.md)。其他模型仍使用既有 Chat 转换。

**未带 safeguards 的原生直通（2026-11-05）**：模型至少有一个可用节点声明 `anthropic_messages_native`（新版 Claude Agent 默认声明）时，未带 `safeguards` 的 `/v1/messages` 经原生协议隧道交给 Agent（`MessagesRequest.native = 7`）。除上方所述的租户 Claude 提示词缓存设置外，推理参数保留原样：adaptive 思考、`output_config`、`context_management`、`defer_loading` 工具与 `tool_reference`、对话中途 `role:"system"`、结构化历史与思考签名、上游工具 ID 都由上游执行；JSON 聚合保留内容块与 delta 扩展，按 `usage.iterations` 计量。每轮无状态：不认领或发布 Redis 续接记录、不要求 `-redis-addr`、允许跨副本重试，仍要求已认证的 `TenantID` / `KeyID`、模型权限和既有并发/大小限制。`Scheduler.MessagesStart` 只把这类请求派给声明能力的节点，混合版本集群中旧节点继续接收桥接请求；模型后缀生成的 `thinking` 照旧写入请求体后原样转发。Office、视频与文本文件附件由 Agent 在发送前转换为原生内容块（见 [Agent 原生直通](../aiServeWeaveAgent/claudecode/README.md#未带-safeguards-的原生直通)）。

**上游响应头与错误透传（2026-11-05）**：原生直通与带 `safeguards` 的回合中，`nativeMessagesOutput` 在首个事件到达、尚未发出响应头时写入该事件携带的上游响应头（`MessagesEvent.Header`），不覆盖 Gateway 已设置的头；`runtime.SanitizeUpstreamHeader` 在隧道两端各过滤一次，名称、取值和边界规则见 [Agent 透传说明](../aiServeWeaveAgent/claudecode/README.md#上游响应头与错误透传)。错误带 `RuntimeError.Upstream`（隧道 `TunnelError.upstream`）且其中是有效的上游错误文档时，原生 `/v1/messages` 以上游状态码返回原样文档，SSE 已开始时作为 `event: error` 发出；Chat/Responses 兼容层按各自格式渲染上游 `error.type` 与 `message`。`Retry-After` 优先取上游值，没有时才由 `setRetryAfter` 依 `RetryAfter` 设置。能力拒绝（`MessagesRejectionMessage` 非空）仍返回固定分类文案。心跳已先发出响应头的 SSE 无法再追加上游头。

以下情形仍走下面的兼容桥接整形：模型没有声明该能力的可用节点（旧版 Agent）；最后一条消息含 `toolu_aisw_` 前缀的工具结果，即答复桥接 CLI 发起的工具调用，同一对话的下一个提问转为原生；Chat/Responses 兼容层。需先升级 Agent，再重建并重启 Gateway；只升级 Gateway 时旧 Agent 不声明能力，行为不变。默认测试覆盖双 Gateway 真实 mTLS 隧道下 JSON/SSE 的首轮工具调用与跨副本无状态续接、不配置 Redis、旧节点回退和桥接续接保留；真实 CLI 与上游的未带 `safeguards` 原生直通、线上部署尚未验收。

兼容桥接路径上，转发前 Gateway 只整形 Claude Code 等客户端附带、Agent 严格解码会拒绝的部分（`httpapi/native_messages_shape.go`），改变模型所见内容的字段仍原样交给 Agent 判断：

- `thinking` 按 [Claude 运行时说明「思考内容」](../aiServeWeaveAgent/claudecode/README.md#思考内容) 改写。
- 去掉 `context_management`：保留的 CLI 自行管理上下文，也不回放此前的思考。
- 去掉 system、消息、嵌套 `tool_result` 与工具上的 `cache_control`：CLI 用文本记录重建提示，按自己的提示布局放置缓存断点（Agent 自 2026-12-17 起保留 CLI 默认的提示缓存），调用方断点无法对应。
- `tools` 换成 `anthropicBridgeTools` 的结果，只保留 `name`/`description`/`input_schema`。与其他后端不同，`defer_loading` 工具从一开始就按声明顺序下发（`tool_removal` 仍会停用工具）：Claude Code 会在提示里按名称列出延迟工具，模型可能未经 ToolSearch 直接调用；只下发已激活工具时，这类调用会因未声明而让整轮失败（`undeclared_upstream_tool`），且每加载一个工具都会改变工具列表、迫使保留的 CLI 会话重建。`tool_result` 里的 `tool_reference` 仍渲染为 `Tool loaded and now callable: <name>` 文本。
- 对话中途 `role:"system"` 轮次的文本空一行后追加到紧邻其前、且不含 `tool_result` 的 user 消息（Claude Code 的环境轮次就在第一条 user 之后），单个提问因此仍是一条提问；否则自成一条 user 消息，落在工具调用与结果之间时挪到结果之后。无法理解的 system 轮次返回带 `capability_rejected: mid_conv_system` 的 400。

整形只取决于消息本身，同一对话各轮折叠结果一致，续接的历史比对不受影响。已用 Claude Code 2.1.317 实际发出的首轮与工具续接请求离线核对：整形前被 Agent 拒绝，整形后通过 Agent 严格校验，续接的历史哈希与会话配置一致；尚未用真实 CLI 端到端验收。

**Claude Code auto 模式**：

- **三项兼容修复（2026-11-05）**：带非空 `safeguards` 时模型后缀只规范化路由名称，保留原始 `thinking`；支持阈值/按需压缩的摘要、签名、加密内容及 `compaction` 停止，内部用量按非空 `usage.iterations` 汇总、公开响应不变；对 Agent 从 CLI API 错误中提取的固定能力拒绝保留可识别文案及 400/413/422 状态。默认测试覆盖双副本 mTLS JSON/SSE，真实 CLI 加回环模拟上游通过压缩及四类拒绝契约。需先升级 Agent，再升级 Gateway，无新增隧道字段；真实模型自动压缩与生产部署仍待验收，见[记录](../../docs/acceptance/claude-native-preservation-2026-11-05/README.md)。

- **Agent 原生路径完善（2026-11-05）**：Agent 跳过原生请求不需要的旧附件/历史/思考参数处理，生产回合日志区分 `native_safeguards` / `mcp_bridge` 与上游判定状态。真实 CLI 加模拟上游已通过原始字段、8 轮历史及客户端压缩摘要契约，以及原版客户端 12 次工具读取的直连/Agent 对照；现有生产 `api.open7x.com` 的真实 12 次工具读取任务已通过，16 个原生请求中 15 轮确认 available；Agent 主机直连基线、自动压缩、真实编程质量及本次修改部署后结果仍待验收。此次只需更新并重启 Agent，Gateway 协议不变；详见[验收记录](../../docs/acceptance/claude-native-preservation-2026-11-05/README.md)。

- 主请求带非空 `safeguards`（一个 `dangerous_tool_use` 与对象形式 `classifier_context`）时，选择原生路径，跳过上述整形；原始结构化历史、system、工具名/ID、思考及策略上下文原样传给 Agent。新增隧道字段携带 `anthropic-version` / `anthropic-beta`，两端验证大小及可打印 ASCII。Agent 使用本机已登录 CLI 调用真实上游，原样透传 `safeguard_results`，不合成安全判定。JSON 聚合保留内容块扩展、delta 扩展与上下文管理结果。`null` 或空数组视为未开启；不支持的安全请求明确返回点名 `safeguards` 的 400。
- 安全上下文路径每轮携带完整原始历史，工具仅在调用方执行，Agent CLI 本地工具/MCP 注册表为空；每轮结束停止 CLI，不认领或发布旧 MCP 续接记录、不要求 Redis 会话存储，允许无状态重试与跨副本调用。仍要求已认证的 `TenantID` / `KeyID`、模型权限以及既有并发/大小限制。上游 `unsupported` / `unavailable` / 缺少判定交由客户端按官方规则处理，升级不保证账户的免费 classifier 资格。
- 需要先升级 Agent，再重建并重启 Gateway。客户端移除旧的 `CLAUDE_CODE_AUTO_MODE_SERVER=0` 和 `CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS=1`，然后新建会话。默认测试覆盖双 Gateway 的真实 mTLS 隧道、JSON/SSE、原始工具及策略上下文、上游状态模拟转发；真实 CLI `2.1.318` 已实测工具本地禁用，原版客户端经新 Agent 与真实 Opus 5.5 以两轮原生请求完成一次工具往返，收到真实 `available` / `evaluated/not_flagged`（非生产 Gateway 实测，见 [验收记录](../../docs/acceptance/claude-auto-safeguards-2026-11-04/README.md)）；生产 open7x.com 的受控长工具链已在 2026-11-05 验证，Agent 主机直连对照和实际编程效果仍待验收。详见 [Agent 安全检查说明](../aiServeWeaveAgent/claudecode/README.md#claude-code-auto-服务端安全检查)。
- 客户端回退判断仍是单独的非流式请求，带 `stop_sequences: ["</severity>"]`：原生直通时由上游处理，只有落到兼容桥接时才由 Agent 模拟（见 [Claude 运行时说明「停止序列」](../aiServeWeaveAgent/claudecode/README.md#停止序列)）；Gateway 非流式聚合与流式透传都带上 `stop_sequence`。
- 客户端回退判断的第一阶段固定请求 `claude-sonnet-5`，它不在 CLI 目录里（目录是 `claude-opus-5-5`、`claude-fable-5-1`、`claude-sonnet-5-5`、`claude-haiku-5-5`），会得到 404；Claude Code 随后用当前主模型重发同一请求，判断照常完成。想省掉这次 404，可配置 `claude-sonnet-5` → `claude-sonnet-5-5` 的别名路由，但有路由表时 `GET /v1/models` 只列别名（见「模型别名与节点标签」），需同时为仍要公布的每个模型写一条同名路由。

以下节点续接与 Redis 规则只适用于兼容桥接路径。新会话经 `Scheduler.MessagesStart` 派发：首个事件到达之前，`backpressure`、`runtime_closed` 或带 `Retryable` 的失败换下一个候选，订阅 Claude 的在途请求遇到限流或隧道断开直接报错（见「[隧道断开](#隧道断开换节点与断线原因2026-12-01)」），其余错误原样返回。Claude 适配器报告会话名额已满时不带 `Retryable`，所以这里按错误码判断，也兼容旧版 Agent。候选排序参考心跳中的 CLI 名额，实际准入仍由 Agent 判定。续接经 `Scheduler.MessagesContinue` 只发往绑定的节点（它与 `MessagesStart` 一样等到首个事件，并把结果记入熔断与限流冷却；绑定账户已在限流冷却中时不发送，直接按 `rate_limited` 处理）。兼容桥接路径要求控制面校验提供 `TenantID`、`KeyID`，以及所有 Gateway 副本共享 `-redis-addr`；未配置分别返回 401、503（原生直通与带安全上下文的请求只要求前者）。Messages 和 `GET /v1/models` 接受 `x-api-key` 或既有 Bearer 认证（优先级见「API Key 鉴权」），其他端点仍要求 Bearer；凭据不进入隧道。

Redis 仅保存工具 ID 到归属、公共模型名及原节点/runtime/目标模型的绑定，不保存提示词或工具结果。每个工具 ID 的 key 都保存整份记录（含该回合完整的 ID 列表），存储量随回合内调用数的平方增长，因此每回合最多 64 个工具调用（`messagesession.maxRoundIDs`）。每回合的全部结果原子认领，绑定 1 小时到期（与 Agent 等待工具时限一致），续接成功后保留已使用标记 24 小时，已投递或结果不确定时拒绝重放（409 `continuation_unavailable`）。续接限流不改投其他账户。只有确认未投递才释放限流续接的租约。带附加用户文本的续接若缺失绑定则返回 409。仅含工具结果且绑定已过期（Redis 中完全没有记录，`messagesession.ErrExpired`）时，请求按新会话经 `MessagesStart` 调度，由 Agent 以文本记录恢复该回合；租约有效但原节点的 CLI 已不存在时，新版 Agent 在原节点就地开新会话恢复（旧版 Agent 仍答复 `runtime_closed`，Gateway 返回 409）。节点失联时返回 503，消费绑定。

原生流式响应（Messages、Chat、Responses 三种输出）静默 15 秒即写一次心跳，避免 Nginx `proxy_read_timeout`（默认 60 秒）等代理在 CLI 启动或首个 token 较慢时断开：Messages 发官方 `event: ping`，Chat 与 Responses 发 SSE 注释 `: keep-alive`（Responses 首次心跳会先发出 `response.created`/`in_progress`）。2026-11-30 起，Messages 在 `text`、`thinking`、`tool_use` 块打开期间的心跳改为该块的空增量（`text_delta` 的 `text:""`、`thinking_delta` 的 `thinking:""`、`input_json_delta` 的 `partial_json:""`），不改变块的文本、参数或签名；首个块之前、块与块之间及其他块类型仍发 `ping`。原因是有的客户端按解析后的内容事件计算空闲超时并丢弃 `ping`：DeepSeek Harness 的 `@huahao/dsh-llm-claude` 插件（pi-ai）默认 5 分钟无内容事件即报 `llm-claude stream idle for more than 300000ms`，而 Agent 允许 CLI 静默 10 分钟。首个块之前的静默（排队、CLI 内部重试、首 token 慢）Gateway 无法在不伪造内容块的前提下覆盖，此类客户端仍需把空闲超时设为不低于 10 分钟（该插件为路由的 `streamIdleTimeoutMs`）。心跳可能在首个事件之前发出响应头，此后的失败只能以 SSE 错误事件返回，不再带 HTTP 状态码和 `Retry-After`；15 秒内完成的派发失败不受影响。非流式请求不发心跳。心跳按「最后一个事件之后的静默」计时。转发循环用一个常驻协程读取上游流并经无缓冲 channel 交付（至多比循环多读一个事件，慢客户端仍向隧道一侧产生背压），不再为每个事件起协程；结束时先取消流的 context 让阻塞中的 `Recv` 返回，再由该协程自己 `Close`——`tunnelserver.Response` 的 `Recv`/`Close` 是单消费者的，二者绝不并行。纯流式响应不累积块内容（只保留块头、用量与 `message_stop` 校验所需状态），非流式聚合用 `strings.Builder`，不再 O(n²) 拼接；20000 事件的长流在基准里每请求分配从约 686 MB 降到约 37 MB（`TestNativeMessagesStreamCost`，`AISW_STREAM_BENCH=1` 开启）。工具名称和参数相同的同轮并行调用无法通过公开 MCP 回调消歧，会明确失败。

Claude CLI 后端通过 `initialize` 动态发布 `resolvedModel` 中去重后的真实模型 ID，并保留首次出现的顺序，`/v1/models` 汇总健康运行时的目录；启用别名路由时只展示具有可用目标的公共别名。

`GET /v1/models` 保留 OpenAI 形状的 `id`、`object`、`owned_by`，增加相同内容的 `name` / `display_name` 显示名称字段，Claude 模型的三个名称字段均为真实 ID，例如 `{"id":"claude-haiku-5-5","object":"model","owned_by":"aiserveweave","name":"claude-haiku-5-5","display_name":"claude-haiku-5-5"}`，请求中的 `model` 直接使用这个 ID。`default`、`opus`、`haiku` 等 CLI 简称不发布、不接受，也不做简称到真实 ID 的映射。无名称时两字段均回退为 ID。未启用别名路由时，有后端目录位置的模型先按位置排序，同位置按 ID 排序，未指定位置的模型随后按 ID 排序；同一 ID 去重时优先采用更早的目录位置，同位置优先非空名称，再按名称字典序选择，避免节点遍历顺序影响结果。Claude 列表按真实 ID 去重，保留 CLI 首次返回该 ID 的顺序。别名路由仍按公共别名排序并用别名作显示名称，不暴露目标模型的元数据。客户端需重新获取/导入模型并移除旧简称条目，才能采用新的真实 ID 目录。真实工具流程验收过的 `claude-sonnet-4-6` 可用以下路由（要求 CLI 目录包含该 ID；文件格式，或在控制面发布同样的路由）：

```json
[{"model":"claude-sonnet-4-6","targets":[{"runtime_model":"claude-sonnet-4-6"}]}]
```

Agent 与 Gateway 必须同时升级到支持 `OPERATION_MESSAGES` 的版本。客户端配置、支持范围和真实联调见 [Claude 运行时说明](../aiServeWeaveAgent/claudecode/README.md)。原生请求最多 32 MiB（与 Messages API 自身上限一致，`tunnelwire.MaxMessagesJSONBytes`；请求内联在一个隧道帧里，隧道两端的 gRPC 消息上限相应设为 33 MiB；Messages 事件帧同样按 33 MiB 收发，不受其他操作 4 MiB 单帧上限的约束）、单回合响应最多 64 MiB（节点可能由第三方运行，Gateway 不缓冲无界数据）。超过 1 MiB 的请求需要 Agent 先升级到同一版本：旧 Agent 的隧道帧上限仍是 gRPC 默认的 4 MiB、文档上限仍是 1 MiB，所以要先升级 Agent 再升级 Gateway；流中失败发送明确错误，非流式只在完整成功结束后返回结果。

## Agent 账号独享包月授权（2026-11-09）

支持同一 Agent 的 Claude Code / Codex 运行时分别独享售卖。补充真实隧道加模拟后端测试及竞态检查：Claude 买家经原生 Messages 只使用自己的 Claude 运行时，Codex 买家经 Chat 只使用自己的 Codex 运行时，双方不能跨用，模型目录也不交叉。该测试不代替真实 CLI 登录与真实上游验收。

校验响应的 `accounts` 按 `(node_id, runtime_id)` 限制目录、候选、派发重试及固定运行时的续接；每次使用都检查绝对到期时间，缓存不能延长有效期。`only: true` 的包月商户只可使用已购有效账号，没有有效账号时发起新工作返回 `402 account_subscription_expired`；已有历史、产物与取消操作不因到期被余额守卫阻断。受管账号即使未售出、到期或下架也不会成为共享候选。不会回退借用未购买的账号。

相关默认测试及 scheduler 竞态测试通过，覆盖同一 Agent 三个运行时的隔离、缓存到期、目录、固定续接和失败重试。尚未在真实部署验证账号售卖链路。升级要求和完整语义见[账号包月说明](../../docs/billing-accounts.md)；必须先更新所有 Gateway，再上架库存。
