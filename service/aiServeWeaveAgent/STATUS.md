# aiserveweave-agent

节点侧 Agent 主动出站连接 Gateway，通过 mTLS 隧道执行运行时语义请求，不监听公网推理入口。本文只记录交付范围、验收状态与未做事项；配置、设置页面与各后端接入步骤见 [README](README.md)，协议、连接状态机与配置下发见 [隧道 README](tunnel/README.md)，部署见 [Agent 部署指南](../../deploy/agent/README.md)。

状态用语：「已交付」指代码已合入且默认测试通过；「未验收」指没有在真实环境（真实 CLI 登录、真实 Key、真实硬件或目标系统）验证过。下文没有特别说明的能力都只到「已交付」。「一次性测试」指开发时运行、未提交的测试，默认测试套件不覆盖。

## 当前实现

- `main.go` 装配运行时管理器、后端工厂、自动发现、隧道和可选指标监听；`-version` 输出构建版本。
- `agentconfig/`：`-config` YAML 覆盖 Gateway 连接与本地运行时声明，显式 flag 优先；不传时读取工作目录下的 `config.yaml`。viper 是记录在案的依赖例外，见 [依赖边界](../../docs/agents/dependencies.md#agent-本地-yaml-配置例外)、[README「配置文件」](README.md#配置文件)。
- `configui/`：本地设置页面随 Agent 启动（`http://127.0.0.1:8899`，只监听回环），编辑 YAML，`runtimes:` 保存后热重载，其余设置需重启；展示连接状态、本地模型与 CLI 额度。`-config-ui` 只运行页面，首次启动无配置时自动进入。见 [README](README.md#本地设置页面)。
- 运行时热重载：`SIGHUP` 或设置页面保存时只调和 `-config` 声明的运行时，不影响 `-ollama-url`、自动发现与 Gateway 下发的实例。见 [README](README.md#运行时热重载)。
- 后端未就绪不阻止启动：上报 `unhealthy`，每 10～11 秒重试，成功后发布模型。见 [README](README.md#后端未就绪时的启动行为)。
- `localdiscovery/` 默认探测本机 Ollama（11434）、vLLM/TensorRT-LLM/TokenSpeed（均为 8000，按序互斥）、SGLang（30000）；`-auto-discover=false` 关闭，`-ollama-url` 显式注册 Ollama。
- `clidiscovery/`（2026-11-01）：每 2 分钟检查 PATH 中已登录（ChatGPT）的 `codex`，以 `codex-local` 注册，失败下一轮重试；已有 `kind: codex` 或 `allowed_runtimes` 不含 `codex-local` 时不注册。注册后进入 CLI 额度监视，热重载不移除。Claude Code 不自动发现。未在真实 Codex 上验收。
- `cliusage/`：读取本地 Codex 与 Claude Code 的订阅窗口，在设置页面展示并经隧道上报；额度耗尽时以可重试的 `rate_limited` 加 `retry_after` 报告，Gateway 据此搁置该运行时。2026-11-26 起：暂时性查询失败保留上次读数；窗口到 80% 时每分钟刷新；CLI 的额度事件触发立即刷新（`runtime.QuotaGuard`）；已知用完（窗口 100% 或带重置时间的拒绝）时在本地答复 `rate_limited`，不启动 CLI（`cliusage/guard.go`）；无重置时间的拒绝按 1 分钟起翻倍、至多 1 小时退避。只有一次性测试；未在真实账户耗尽场景验收。见 [README「本地 CLI 账户额度」](README.md#本地-cli-账户额度)、[「额度耗尽与限流」](README.md#额度耗尽与限流)。
- `tunnel/`：身份注册/续期、多副本连接、槽池、心跳、运行时配置应用和流式请求/产物转发。执行的 runtime 必须命中本地白名单。
- 后端适配：[registry.go](registry.go) 注册以下种类（常量见 `common/runtime/types.go`）。
  - 本地推理服务（Gateway 可下发同 ID 配置）：`ollama`、`vllm`、`sglang`、`trtllm`、`tokenspeed`、`comfyui`。TensorRT-LLM、TokenSpeed、ComfyUI 未接真实后端验收。
  - 本机 CLI（只能本地声明）：`claude`（`claudecode/`）、`codex`（`codexcli/`）、`gemini-cli`（`geminicli/`，仅生图）、`grok`/`opencode`/`cursor`/`codebuddy`/`qoder`/`pi`/`antigravity`（`cliagent/`）。
  - 托管供应商（只能本地声明，端点与 Key 取本地值）：`openai`、`gemini`、`deepseek`、`kimi`、`qwen`、`zhipu`、`minimax`、`openai_compatible`、`anthropic`、`anthropic_compatible`。
  - 同一 CLI 可经 `account_dir` 以多个订阅账户服务，见 [README](README.md#同一-cli-的多个账户)。
- ComfyUI 适配器提供 `comfyui_queue_running`/`comfyui_queue_pending`（`runtime_id` 标签）队列深度量表，复用 `Status`/`Cancel` 已有的 `GET /queue`，不增加请求；未配置 `-metrics-addr` 时丢弃。失败历史按是否显存/内存耗尽分类（`runtime.WorkflowStatus.OutOfMemory`），供 Gateway 统计。
- `workflow/` 仍是占位包；受控模板与输入绑定在 Gateway 的 `workflow/`，不要在这里重复建设。
- `hostresources/`：Hello 握手前尽力探测 CPU 核数、内存、GPU 数量与显存，写入 `ClientConfig.Resources`；经 `os/exec` 调用系统工具，不引入 `gopsutil`/NVML，失败字段留零、不阻塞启动（macOS GPU 显存留空）。Gateway 只用显存做准入过滤（`min_gpu_memory_bytes`，零显存节点不被排除），其余仅展示。2026-11-14 起 `usage_*.go` 另采实时 CPU、内存与负载，由 `admission/` 经心跳上报并驱动可选的资源闸门与分类信号量，见 [README「整机准入与负载上报」](README.md#整机准入与负载上报)。
- `comfyuimanaged/`：本地单容器 ComfyUI 的 Docker 生命周期管理（shell out 到 `docker`）。镜像、GPU、挂载与自定义节点来源只来自本地 `-comfyui-managed-*` flag，不接受下发。
  - 启动幂等：接管运行中的同名容器，否则创建/重建，缺镜像先 pull；镜像须带非 `latest` 的显式 tag，端口只绑 `127.0.0.1`。`WaitReady` 只检查 TCP，随后与 External 模式一样 `manager.Add`。配置了该 flag 但启动或校验失败会让 Agent 启动失败。
  - 远程动作（`supervisor.go`）：Gateway 经 Control 流触发 START/STOP/RESTART，只作用于本地唯一实例并回报容器状态。RESTART 即 STOP+START，不检查在途 Job、不换镜像。在途 Job 检查在 Gateway（本副本有非终态 Job 时答 409），跨副本聚合在控制面，Console 页面为 `/operator/comfyui-managed`。
  - 自定义节点（`customnodes.go`）：Gateway 只能按名字安装 `-comfyui-managed-custom-nodes`（`name=repourl@ref,...`）已声明的节点，经 `docker exec` 执行 git 到 `-comfyui-managed-custom-nodes-dir`（默认 `/comfyui/custom_nodes`）。镜像须自带 `git`，不装 pip 依赖，装完需另行 RESTART。
  - 限制：一机一个实例；审计由控制面写入 `audit_logs`。默认测试用假 `docker`；`AISW_DOCKER_LIVE_TEST=1` 只验证容器生命周期，ComfyUI 协议与 GPU 直通未在真实 Linux NVIDIA 环境验收。
- `modelpull/`：本地清单驱动的模型下载器（不新增依赖）。`-model-pull-manifest` 指向本地 JSON 清单，为空时关闭；相关 flag 都只在本地配置。
  - HTTP 条目：SHA-256 校验，Range 续传到 `<TargetPath>.part`，边下边算哈希，`fsync` 后原子改名。已就位文件旁写 `<TargetPath>.sha256cache`，大小与 mtime 都匹配时跳过整文件哈希；因此「改内容不改大小与 mtime」不会被启动检查发现，删掉 sidecar 可强制重新校验。来源白名单 `-model-pull-allowlist` 空即拒绝全部（与 `allowed_runtimes` 空即放行刻意相反）。
  - Ollama 条目（`Kind: "ollama"`）：调用 `-ollama-url` 的 `POST /api/pull`；未配置时报 `ReasonOllamaUnconfigured`。不受白名单、配额与磁盘余量约束。
  - 触发：启动时执行一次整份清单；运行期 Gateway 经 Control 流按名字（不是 URL）排队。进度经 `ModelPullReport` 回报，失败原因是封闭枚举 `common/modelpullstatus.FailureReason`，不带原始错误文本（防止预签名 URL 泄漏）。关闭时取消在途下载，`.part` 可续传。Console 页面为 `/operator/model-pulls`。
  - 限额：`-model-pull-max-concurrency`（默认 1）；`-model-pull-quota-bytes` 为一次队列会话的共享预算；`-model-pull-ledger-*` 把预算持久化为跨重启账本，按大块租约记账、崩溃后按 `.part` 实际增长修剪（宁多算不少算），接近上限时其他下载持有的未用租约可能让后来者提前报配额不足；`-model-pull-disk-free-margin-bytes` 在剩余空间不足时中止，尽力而为。
- `agentupgrade/`：本地签名的已知版本清单与 `Checker`。`-agent-upgrade-manifest` 指向本地 JSON（`{entries, signature}`），不接受下发；清单为空或构建时未带 `-ldflags="-X main.agentUpgradePublicKeyHex=..."` 时关闭。签名是对整组 `(Version, SHA256)` 的一次 Ed25519 签名，验签失败拒绝整份清单。动作经 Control 流到达（见 [隧道 README](tunnel/README.md)）：
  - CHECK：比较清单与 `main.version`，报告 `HasUpdate`。
  - UPGRADE：版本不在清单报 `ReasonUnknownVersion`；否则下载到 `-agent-upgrade-work-dir`、校验 SHA256、`tunnel.Manager.DrainAll` 排空（`-agent-upgrade-drain-timeout`，默认 30s）、`syscall.Exec` 自替换。进行中的第二次触发被忽略。
  - ROLLBACK 未实现，报 `ReasonNotImplemented`。
  - **当前没有发送方**：Gateway 与控制面都没有下发入口，只由默认测试覆盖。二进制托管在 GitHub Releases，签名私钥由维护者离线保管。

## Claude Code CLI 接入

`claudecode/` 注册本地 `kind: claude`，通过原生 Messages 隧道服务 Gateway `/v1/messages`，并经 Gateway 转换服务 `/v1/chat/completions` 与 `/v1/responses`。工具在调用方电脑执行，Agent 的 CLI 不注册本地执行工具。`/v1/messages` 默认原样直通、每轮独立调用真实上游；旧节点、桥接工具调用的续接及 Chat/Responses 走隔离 MCP 兼容桥接。支持文本、图片/文档/本平台视频附件与调用方工具循环，不代表完整 Anthropic API 兼容。接入步骤见 [README「Claude Code」](README.md#claude-code)，参数与限制见 [Claude 包说明](claudecode/README.md)。

**前提与验收范围**：Gateway 必须配置控制面 API Key 校验（静态 key 没有原生路径需要的身份归属）；兼容桥接的 MCP 续接还要求共享 `-redis-addr`。兼容桥接下原版客户端工具流程只验收过 `claude-sonnet-4-6`，Chat 兼容层验证过 `claude-sonnet-5-5`；其他模型能被发现不代表客户端兼容性已验证。

### 请求路径

- **原生直通（2026-11-05）**：Claude 运行时声明 `anthropic_messages_native`，Gateway 把未带 `safeguards` 的 `/v1/messages` 原样、无状态交给 Agent，思考、缓存标记、`context_management`、延迟工具与工具 ID 不被改写；Office/视频/文本附件转为原生内容块。能力覆盖可关闭该能力但没有下发入口，回退需保留旧版 Agent。真实 CLI 与上游未验收。须先升级 Agent 再升级 Gateway。见 [原生直通](claudecode/README.md#未带-safeguards-的原生直通)。
- **auto 服务端安全检查（2026-11-04）**：支持 `dangerous_tool_use`/`classifier_context`，传递 API 版本与 beta，原样返回上游 `safeguard_results`，不重写历史、不伪造判定。原版客户端经 Agent 与真实 `claude-opus-5-5` 完成过工具往返；生产受控长工具链 2026-11-05 验证通过，实际编程效果待验收。客户端需允许配套 beta 并新建会话。见 [验收记录](../../docs/acceptance/claude-auto-safeguards-2026-11-04/README.md)、[兼容说明](claudecode/README.md#claude-code-auto-服务端安全检查)。
- **原生路径保真与诊断（2026-11-05）**：原生请求跳过旧附件转换、历史渲染与参数映射；入口按回合记录 `message_path`、`safeguard_status` 与结束状态，不记录载荷。生产 Gateway 经真实链路完成 12 次工具读取；真实编程效果与模型自动压缩待验收。见 [验收记录](../../docs/acceptance/claude-native-preservation-2026-11-05/README.md)。
- **原生兼容修复（2026-11-05）**：补齐压缩请求、增量、摘要/签名与压缩停止；从 CLI 错误元数据提取固定能力拒绝分类；Gateway 保留原始 `thinking` 并按 `usage.iterations` 计量。回环模拟上游已验证，真实自动压缩未验收。
- **上游响应头与错误透传（2026-11-05）**：CLI 经每进程带口令的回环代理访问上游，代理只解密 `api.anthropic.com`（名称受限的临时 CA）。成功响应头随首个事件传回；上游失败连同状态码、响应头与原始错误文档原样返回，401/403/407 不透传。真实上游错误未验收。须先升级 Agent 再升级 Gateway。见 [透传说明](claudecode/README.md#上游响应头与错误透传)。
- **大请求（2026-11-09）**：完整请求超过 CLI 设置文件 2 MiB 上限时，经每进程代理补入主请求；回合日志带 `request_bytes`。真实 CLI 2.1.319 回环验证到 31 MiB 历史与 4 MiB safeguards；原生请求最多 32 MiB。见 [验收记录](../../docs/acceptance/claude-settings-limit-2026-11-09/README.md)。
- **非 Claude Code 客户端身份补齐（2026-11-15）**：原生直通时调用方 `system` 缺少 Claude Code 身份块、`metadata` 缺少 `user_id` 时由代理补上，自定义工具名在上游改为 Claude Code 形式、返回前改回（带 `safeguards` 的请求不改名），修复 DeepSeek Harness 等经订阅登录被 429 拒绝。只有离线单元测试。
- **上下文策略（2026-11-24）**：调用方省略 `context_management` 时移除 CLI 自行生成的策略，修复 `clear_thinking_20251015` 与思考模式冲突的 400。VS Code 内置 CLI 2.1.331 回环复现并验证修复；生产与真实上游待验收。
- **原生缓存断点保真（2026-12-04）**：Agent 的代理在大小请求上都以调用方的完整文档覆盖 CLI 组装的请求，保留原始缓存断点、工具定义和 `safeguards`。修复内部 CLI 将 `1h` 断点放在 `5m` 之后导致的上游 400。Agent 和 Gateway 默认测试通过。Claude Code 2.1.336 配合模拟上游复现并验证了修复，覆盖八轮原生请求。只需升级 Agent，生产修复待验收。见 [原生请求说明](claudecode/README.md#原生大请求与-cli-设置文件上限)。
- **兼容桥接**：图片（2026-11-04，base64 JPEG/PNG/GIF/WebP，URL 与音频拒绝）与文件/视频（2026-11-04，`attachments/`，本地 LibreOffice/FFmpeg/whisper.cpp/Poppler 转换，设置在顶层 `attachments` YAML）。Chat/Responses 不支持图片与附件。真实转换器、看图与线上未验收。见 [图片说明](claudecode/README.md#messages-图片输入)、[附件说明](attachments/README.md)。
- **续接与边界（2026-11-04）**：兼容桥接的续接固定原节点、不自动重试，区分入口/历史/配置/归属/工具结果等拒绝原因；beta 按集合比较，实际增删时重建 CLI 并从已执行结果恢复；投递给存活 CLI 的结果 24 小时内拒绝重放。原生与安全检查请求依靠调用方完整历史，可无状态重试与跨副本。真实 Opus 长任务未验收。见 [续接规则](claudecode/README.md#生命周期与限额)。

### 工具隔离与诊断

- **CLI 契约加固（2026-11-11）**：原生进程加 `--disallowedTools "*"`，与空内建工具、严格空 MCP 和受限模式共同隔离；本机 CLI 协议、隔离与启动失败按后端错误（502）报告，上游 400/429/529 保留。CLI 2.1.322 通过工具隔离、大历史、PDF 与压缩契约。见 [契约记录](../../docs/acceptance/claude-cli-contract-2026-11-11/README.md)。
- **放行未声明工具（2026-11-11）**：生产 16:28–16:29 连续 400 的根因是原生回合模型调用了本轮未声明的工具（推断为延迟工具 `Monitor`），Agent 以 `unsafe_tools` 中止整轮、客户端重试时重复失败。先补了三类 `cli_event_error` 诊断（[验证记录](../../docs/acceptance/claude-unsafe-tools-2026-11-11/README.md)），确认后改为原样转发未声明的工具调用、由调用方答复「没有这个工具」；本机 CLI 自有工具（`EndConversation`、`mcp__` 前缀）仍拒绝，兼容桥接保持严格。已部署并经生产 Gateway 实机验证，重启后 `unsafe_tools` 为 0。
- **终止原因（2026-11-04 起）**：`max_tokens`、`stop_sequence`、`refusal`、`model_context_window_exceeded` 保留为终止响应并回收 CLI；成功结果后的 CLI 通知不进入回复；失败日志只含固定分类与事件行号，不记录原始内容。
- **原生链路加固（2026-11-09）**：父代理 CONNECT 可及时取消，多行 SSE 错误可捕获，接受 `GZip` 编码名；会话与空闲到期按 `timeout` 报告。生产长任务与真实父代理待验收。见 [验证记录](../../docs/acceptance/claude-native-robustness-2026-11-09/README.md)。
- **未知事件与终止（2026-11-18）**：原生回合跳过未知顶层事件（计入 `ignored_cli_events`），未知流事件与停止原因原样转发；`conversation_reset`、`control_request`、流内 `error` 仍失败，兼容桥接保持严格。取消时先 SIGTERM、2 秒后 SIGKILL（`cliprocess.ConfigureGraceful`）。失败日志新增 `cli_stderr` 与 `cli_startup_failure`。每个 CLI 进程设置 `CLAUDE_CODE_DISABLE_NONSTREAMING_FALLBACK=1`、`CLAUDE_CODE_STARTUP_FAILURE_RESULTS=1`。真实生产链路未验收。见 [故障排查](claudecode/README.md#终止原因与故障排查)。
- **自动更新与并发登录刷新（2026-11-18）**：每个 CLI 进程设置 `DISABLE_AUTOUPDATER=1`、`CLAUDE_CODE_OAUTH_401_WAIT_MS=30000`（后者未见于官方文档，从 2.1.326 程序确认）。「另一个进程正在刷新登录」改按可重试的 `backpressure`（`reason=login_refresh_busy`）报告，不再 502 并计入熔断。真实并发刷新未验收；生产主机固定 CLI 版本的做法见 [README](README.md#claude-code)。

### 回合延迟

- **分段计时（2026-11-18）**：`internal/cliphase` 让 Claude 原生回合与 Codex 回合的结束日志记录各阶段时刻、上游连接等待、进程 CPU 与峰值内存，`/metrics` 新增 `agent_cli_phase_seconds` 等四个直方图；离线基准 `TestCLIStartupBenchmark`（`AISW_CLI_BENCH=1`）不联网。发现 Claude CLI 每回合在模型请求前要等完 3–5 个启动请求，上游不可达时重试约 18 秒。线上分布的结论见 [P2 规格](../../.scratch/agent-cli-performance/spec.md#comments)，字段见 [README](README.md#本机-cli-回合分段计时)。
- **共用上游连接（2026-11-19）**：同一运行时的回合共用到 `api.anthropic.com` 的连接池（HTTP/2），不同运行时不共用；复用连接在响应前出错时经新连接重发一次。本地字段 `share_upstream_connections: false` 关闭。见 [README](README.md#共用上游连接)。
- **启动请求缓存（2026-11-27）**：缓存 `policy_limits` 与功能开关求值的答复，命中即答并后台刷新，10 分钟未刷新成功即失效；日志带 `startup_cache_hits`/`startup_cache_misses`。本地字段 `cache_startup_requests: false` 关闭。只有一次性测试。见 [README](README.md#启动请求缓存)。
- **CLI 遥测默认关闭（2026-11-28）**：回合进程设置 `DISABLE_TELEMETRY=1` 与 `CLAUDE_CODE_GB_DISK_CACHE_WHEN_TELEMETRY_OFF=1`，额度查询不设置（借此保持功能开关缓存更新）；本地字段 `cli_telemetry: true` 恢复。Mac mini 真实上游对照：模型请求发出 0.6–1.1 s → 约 0.18 s，上游收到的模型请求除每进程 ID 与计费头外不变。只有一次性测试；兼容桥接回合未做对照。见 [README](README.md#cli-遥测默认关闭)。
- **macOS LaunchAgent 后台节流（2026-11-30）**：两份 LaunchAgent 模板（`deploy/agent/agent.sh`、本目录 `Makefile`）的 `ProcessType=Background` 让 launchd 对 Agent 及 CLI 做后台 CPU 节流，已改为 `Standard`；已有节点要重新生成服务定义并重载（会重启 Agent）。见 [部署指南](../../deploy/agent/README.md)。

以上各项均已部署到 Mac mini（2026-12-03 核对源码为 `f99e113`，三个本地字段均未设置），并于 12-01 12:21 同次重启生效，效果无法逐项拆分。按日志统计（修复前 11-29 至 12-01 约 1000 个回合，修复后至 12-03 约 1970 个回合）：`cli_ready` p50 约 860 → 230 ms、`request_sent` p50 约 1000 → 260 ms，CLI CPU p50 约 1700 → 750 ms；降幅与节流复现（`taskpolicy -b` 下 930 ms，不加时 178 ms）吻合，主要来自节流修复。验收标准 p50 约 200 ms，基本达标；长尾未查（`cli_ready` p99 带安全检查 1055 ms、原生直通 734 ms）。

### CLI 版本复验

- **2.1.319（2026-11-09）**：Agent 无需修改，离线契约通过。客户端须移除 `AUTO_MODE_SERVER=0`，保留 `DISABLE_EXPERIMENTAL_BETAS=1` 时须设 `AUTO_MODE_SERVER=1`；经网关时判定缺失直接拒绝，因此客户端升级前 Agent 和 Gateway 必须已升级。经 Agent 的长工具链因上游 cyber refusal 与回退模型 `claude-opus-4-8` 失败（2.1.318 同样失败，非回归），原因与回退模型能否路由待跟进。见 [验收记录](../../docs/acceptance/claude-code-2.1.319-2026-11-09/README.md)。
- **2.1.323（2026-11-13）**：Agent 无需修改，changelog 变更不影响无头进程，7 组 `TestNativeCLI*` 离线契约通过；真实订阅与生产链路未验收。见 [验收记录](../../docs/acceptance/claude-code-2.1.323-2026-11-13/README.md)。

## Codex CLI 接入

`codexcli/` 注册本地 `kind: codex`，经 Chat/ChatStream 隧道为 Gateway `/v1/responses` 与 `/v1/chat/completions` 提供推理；工具调用返回给调用方执行。每次请求使用独立临时目录和 ephemeral thread，经 `thread/inject_items` 注入完整历史，在首次工具回调处结束响应并回收进程。

- **支持**：文本、SSE、function/custom/namespace 工具循环、JSON Schema 输出（一次响应最多一个工具调用）；思考摘要作为 `ReasoningContent` 透出，思考提示映射为 `effort`/`summary`；账户能生图时额外发布 `codex-image`（每次一张），并发布 `image_edit`：参考图以 `localImage` 输入传入（至多 16 张、合计 24 MiB），尺寸只作为提示词提示（2026-12-05，默认测试覆盖，真实账户未验收）。
- **不支持**：对话中的图片/音频/文件输入、嵌入、重排、采样参数、强制工具选择、远程压缩；生图结果只以 `fileId` 给出时不读取。
- **自动发现**：见上方 `clidiscovery/`。
- **健康检查与诊断（2026-11-18）**：Health 只做 `initialize` 与 `account/read`；协议流损坏与未获准条目改为 502 `upstream_error`；失败信息附 `cli_stderr` 分类；取消时先 SIGTERM、2 秒后 SIGKILL；关闭 `browser_use`、`computer_use` 等默认开启的宿主工具。尚未用真实账户确认这些关闭不影响客户端动态工具（`TestLiveCallerToolRoundTrip`）。
- **放宽上限与失败分类（2026-11-18）**：去掉每请求 10000 帧上限（长回答曾被截断成 400）；注入历史上限提到 32 MiB，取消消息数与工具数上限；功能开关改用 `-c features.*`；关闭 `unbounded_connection_retries`，断网不再挂到总期限。上下文溢出、`badRequest` 与内容政策失败改为 400 `invalid_config`（不计熔断），`serverOverloaded` 改为 `backpressure`。真实长回答、断网与上下文溢出未验收。见 [失败分类](codexcli/README.md#失败分类)。

接入步骤见 [README「Codex」](README.md#codex)，上限与验收见 [Codex 包说明](codexcli/README.md) 与 [Gateway 工具循环](../aiServeWeaveGateway/STATUS.md#工具循环与-codex-cli-接入)。[实验命令](../../experiments/codex-cli-bridge/README.md) 保留为独立合成验证器。

## 编程智能体 CLI 接入（Grok / OpenCode / Cursor / CodeBuddy / Qoder / Pi / Antigravity）

`cliagent/` 注册本地 `kind: grok`、`opencode`、`cursor`、`codebuddy`、`qoder`、`pi`、`antigravity`，以本机已登录的 CLI 为纯文本推理后端，服务 Gateway `/v1/chat/completions`。进程生命周期、期限、背压、提示词渲染与错误类别共用一套实现，每种 CLI 只提供命令行、环境、输出方言与模型发现。每个请求在新临时目录启动一次 headless 进程，内建工具与 MCP 按能力关闭，出现工具事件即终止；多轮历史以带角色的 JSON 文本传入。模型目录只发布 CLI 列出的真实 ID；思考提示只有 Pi 映射为 `--thinking`。不支持工具、图片、采样参数与结构化输出。

未用真实 CLI 实机验收，见 [CLI 包说明](cliagent/README.md)。

**Antigravity（2026-12-06）**：`kind: antigravity` 调用 Google Antigravity CLI（`agy`）。命令行参数、stdin 消息格式、事件格式、用量字段和未登录提示都在 agy 1.5.25 上实测确认。提示词作为 stream-json user 消息经 stdin 传入。权限用仅对本次运行生效的 `--settings` 设为 strict，并拒绝全部动作命名空间。agy 仍会向模型提供工具，所以出现工具步骤即中止回合。agy 把每个回合保存到运维账户 `HOME` 下，回合结束后由 Agent 按会话 ID 删除（`agy conversations clean` 加 `brain/<id>/`）。默认测试使用假 CLI；还没有经 Agent 和 Gateway 的端到端验收。

**Antigravity 账户额度（2026-12-06）**：Agent 用 `agy usage --json` 读取额度，显示在本地配置页「CLI 账户额度」，并随 `cli_usage` 上报 Gateway 参与调度排序。解析按 agy 1.5.25 的真实输出编写：`5h`、`weekly` 两类桶分别映射为 `five_hour`、`seven_day` 窗口，桶名为模型分组。Gateway 把一个分组的窗口只用于 ID 含分组名第一个词的模型（`Gemini Models` 只覆盖 ID 含 `gemini` 的模型），因此 Claude 等其他分组的模型不受 Gemini 额度影响。与 Codex、Claude Code 不同，Antigravity 运行时不读取这份额度：额度用完时 Agent 不会在本地答复 `rate_limited`，回合仍会启动 agy，由 agy 自己拒绝；CLI 的额度警告也不会触发立即刷新。默认测试通过；本机 agy 1.5.25 的账户没有额度摘要，已确认走「暂不可用」路径；**有额度的真实账户经 Agent → Gateway → Console 的展示与排序尚未验收。**

## Gemini CLI 图片生成

`geminicli/` 注册本地 `kind: gemini-cli`，经官方 Nano Banana 扩展发布 `gemini-image`，复用 Gateway `/v1/images/generations`；只支持单张文生图，尺寸只作为提示词提示，不发布 `image_edit`、拒绝参考图；凭据只读本机环境，与 `kind: gemini` 互不影响。

未用有效 Key 执行付费生图，见 [Gemini CLI 包说明](geminicli/README.md)。

## 托管模型供应商接入

本地 YAML 可声明 `kind: openai` / `gemini` / `deepseek` / `kimi` / `qwen` / `zhipu` / `minimax` / `openai_compatible` / `anthropic` / `anthropic_compatible`，设置页面可填写 Key 并保存为 0600 文件（2026-11-02），见 [README「托管供应商 Key」](README.md#托管供应商-key)。这些 ID 只能本地声明；Gateway 下发同 ID 配置时 `base_url` 必须与本地一致，端点、Key、Headers、TLS 始终取本地值。实现见 [托管供应商说明](../../common/runtime/hosted/README.md) 与 [Anthropic 说明](../../common/runtime/anthropic/README.md)。未用真实 Key 验收。

**控制面远程下发（2026-11-02，未验收）**：`remoteproviders/` 接收 `GatewayControl.remote_providers` 密文，用节点私钥（`-key-file`）解封，校验 node_id 与版本后保存为 `remote-providers.json`（0600），在最近一次本地声明之上调和；与本地同 ID 的远程项跳过并回报 `conflict`。结果经 `AgentControl.remote_providers` 回报，不含错误原文。托管 API 没有本地开关（旧的 `gateway.remote_providers` 已移除，YAML 残留被忽略）。见 [控制面远程下发](../../common/runtime/hosted/README.md#控制面远程下发)。

**下发本机 CLI 与本地推理服务（2026-12-06，代码已交付，默认测试通过，未验收）**：打包可携带本机 CLI（可带 `account_dir`，`~/` 在 Agent 侧展开）与本地推理服务，收到即注册，不需要本地开关。旧版 Agent 会把含这两类的整份打包判为 `invalid`。见 [README「在 Console 配置运行时」](README.md#在-console-配置运行时)。

## 独立主机部署（2026-10-30）

[部署入口](../../deploy/agent/README.md) 提供 Ubuntu systemd、macOS Apple Silicon LaunchAgent 与 Windows 11 用户计划任务。Windows 适配见 `internal/localstate`、`internal/localcontrol`、`internal/cliprocess`；`-init-config`、`-check-config`、`-control`、`-log-file` 供部署维护。身份与 YAML 用临时文件替换写入，证书组经受保护 pending 记录恢复。停止流程见「[停止时先排空隧道](#停止时先排空隧道2026-12-01)」。

- 目标：Ubuntu 22.04/24.04/26.04 × amd64/arm64、Windows 11 25H2/26H2 × amd64/arm64、macOS 15/26/27 arm64。真实系统均未验收，见 [矩阵](../../deploy/agent/acceptance.md)。
- 一行命令安装（2026-11-01）：[install.sh](../../deploy/agent/install.sh)/[install.ps1](../../deploy/agent/install.ps1) 下载校验制品、兑换一次性码后安装，见 [一行命令安装](../../deploy/agent/README.md#一行命令安装)。真实系统未验收。
- Ubuntu 服务账户：允许 `--user root`（2026-11-01，安装时警告，Agent 与 CLI 拥有 root 权限）；未指定时以执行安装的账户运行（2026-11-21，`--upgrade` 沿用已保存账户）。真实安装未验证。

## 停止时先排空隧道（2026-12-01）

收到停止信号或本地 `stop` 后，Agent 先通知各 Gateway 副本不再派发、等在途请求完成，再关闭运行时退出（此前两者同时进行，在途请求被切断）。

| 时限（从停止开始算） | 动作 |
| --- | --- |
| 18 秒 | 切断仍未完成的在途请求 |
| 20 秒 | 不再等隧道关闭，开始关闭运行时 |
| 23 秒 / 24 秒 | 放弃等待运行时 / 强制退出 |
| 25 秒 | 服务管理器强杀（`TimeoutStopSec`、`ExitTimeOut`；Windows 脚本停止等待） |

- 无在途请求时只多约两个往返；Gateway 无应答时最多多等 5 秒。放宽 18 秒须同时调大常量与三个平台的服务停止期限。
- 等待客户端回传工具结果的 Claude 会话不算在途，停止后照旧失效。
- systemd 单元改为 `KillMode=mixed`（`control-group` 会同时给 CLI 子进程发信号）；`agent.sh upgrade` 重写单元，写入前的那次停止仍按旧方式。

真实 Linux、macOS 节点与真实 CLI 会话下的停止未验收；Windows 只验证编译。

## 网络直连兜底（2026-12-01）

起因：一台节点的隧道经 Clash TUN 连接 Gateway，代理出口不通，离线 29 分钟。新增默认关闭的 `gateway.direct_fallback`：默认路径不通时绑定物理网卡、用该网卡解析域名后直连，覆盖隧道与 Registry；`tunnel/fallback.go` 同一时刻只保持一条路径。设置页面不展示、保存时保留。见 [README](README.md#网络直连兜底)。

临时测试在 macOS 与 Linux 容器上绑定网卡完成到真实 Gateway 的握手。带 TUN 代理节点上的真实切换未验收；Windows 只验证编译。

## 用量的计量项明细（2026-11-16）

为配合[按 token 计价](../../docs/billing-token-pricing.md)，Agent 把缓存与推理用量经隧道 `Usage.details`/`attributes` 分开上报；`PromptTokens` 仍计全部输入。

- `cliagent`（Claude 风格与 Cursor 输出）：缓存读记为 `input.cache_read`，缓存写记为 `input.cache_write`，其中 1 小时缓存记为 `input.cache_write.1h`。
- `codexcli`：`cachedInputTokens` 记为 `input.cache_read`。
- 托管供应商：经 `common/runtime` 的 Anthropic 与 OpenAI adapter 填写。
- Claude Code 原生 Messages 只转发原始事件，用量由 Gateway 解析，见 [Gateway STATUS](../aiServeWeaveGateway/STATUS.md#按租户模型的持久化用量账本statusmd-的-p2)。

旧版 Agent 不上报明细，缓存按普通输入价收费；升级顺序是控制面、Gateway、Agent。未用真实 CLI 验收（尤其是 1 小时缓存字段）。

## 尚未交付的范围

- **资源感知调度**：静态显存准入、实时 CPU/内存上报、本机准入与 Gateway 降级已交付（2026-11-14），Linux 容器与 macOS 实测采样通过；真实负载与 Windows 未验收。GPU 实时利用率、cgroup CPU 配额换算未做。
- **Agent 自动升级**：ROLLBACK、Gateway 下发入口、控制面聚合与 Console 灰度未做，目前无法从平台侧触发升级。
- **ComfyUI Managed**：单机多实例未做；排空检查只看本副本的 Job，且不会等排空完成再执行。
- **托管供应商远程下发**：设置页只读展示远程运行时、本地「忽略某个远程 ID」未做；停用须在 Console 删除，或本地声明同 ID 覆盖。
- **其他**：`workflow/` 是占位包；Claude Code 不自动发现；本机自动发现不等于进程生命周期管理；隧道文件转发不等于对象存储或原节点离线后的文件可用性。

跨服务任务与验收见 [根 STATUS](../../STATUS.md)。
