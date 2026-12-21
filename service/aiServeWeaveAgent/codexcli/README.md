# Codex CLI 后端接入

[Codex CLI 官方文档与适配代码](../../../docs/cli-reference.md#codex-cli)

账户订阅用量与余量可在 Agent 本地配置页面查看；查询使用 app-server 的 `account/rateLimits/read`，不执行推理，详见 [Agent 账户额度说明](../README.md#本地-cli-账户额度)。

`codexcli.New` 已实现 `runtime.InferenceRuntime`；Agent 通过本机已登录的 `codex app-server` 和 stdio JSON-RPC 提供共享推理。`main.go` 注册 `kind: codex`，运行时可[自动发现或通过本地 YAML 声明](../README.md#codex)。可执行文件由 Agent 的 PATH 提供，模型请求不能携带路径、命令、URL 或凭据。

登录凭据留在 Agent，客户端工具在各用户自己的电脑执行。Gateway 复用已有鉴权、模型路由、配额和 Chat/ChatStream 隧道，Responses 工具与历史在前门转换成共享 runtime 类型。

## 启用与行为

```yaml
runtimes:
  - id: codex-local
    kind: codex
```

不配置 `base_url`、API Key、Headers 或 TLS。Agent 与 `codex login` 必须使用同一系统账户及原有 CODEX_HOME；声明了 `account_dir` 时改用该目录作为 CODEX_HOME，可在同一台机器上挂多个账户（见 [Agent 多账户说明](../README.md#同一-cli-的多个账户)）。模型目录由 app-server 的 `model/list` 提供；Probe/Health/Discover 不调用模型推理，每次都冷启动一个 app-server，受 `probe_timeout`（默认 60 秒）限制。Health 每隔约 10 秒运行一次，只做 `initialize` 与 `account/read` 确认登录，不读取模型目录（2026-11-18 起；此前每次都完整读取目录）；目录由 Probe 和每 5 分钟一次的 Discover 读取。Probe 后紧接着的 Discover 在 5 秒内复用上一次成功的结果一次，不再启动第二个进程。app-server 在空的 `sqlite_home` 中启动时，会把 CODEX_HOME 下的整个 `sessions` 目录建一遍索引；会话积累到 GB 级时，这一步要耗数秒 CPU。因此每个 app-server 进程（探测、额度查询、对话与生图）仍使用新建的私有 `sqlite_home`，但启动前先从该账户的「种子」复制一份状态库（`state_*.sqlite` 及其 `-wal`），只需为此后新增的会话建索引。种子只取自成功结束的非推理进程（模型目录探测与额度查询），最多每 5 分钟更新一次；推理进程的状态库含有该请求的会话，用完即删，从不成为种子。memories、goals、queue 与 logs 不复制，始终从空开始，因此不会有内容跨请求。种子位于用户缓存目录的 `AIServeWeave/codex-state/<账户目录摘要>/`（macOS 为 `~/Library/Caches`，Linux 为 `$XDG_CACHE_HOME` 或 `~/.cache`），权限 0700，每个账户目录一份；只在进程退出后复制，先写暂存目录再原子改名发布，被取代的种子保留 1 分钟后删除。首次运行、种子复制失败或缓存目录不可用时，退回从头建索引。超时错误会写明卡在哪一步（如 `no reply to initialize after 60s`）。启动仍然很慢时，可以把旧会话移出 CODEX_HOME，或在运行时声明里调大 `probe_timeout`（见 [Agent README](../README.md#探测期限)）。

新对话在独立进程中创建临时线程，经 `thread/inject_items` 按顺序注入历史。Gateway 会将 Responses 的 instructions 和 developer 消息转换成 system。Codex CLI 0.177.3 和 0.179.0 在向上游发送请求时会忽略注入的 system 消息，因此 Codex Agent 将这类消息以 developer 角色注入。其他角色保持不变。

支持文本 Chat、ChatStream、Responses SSE、客户端工具、JSON Schema 输出，以及经 `/v1/images/generations` 的单张图像生成（见下文「图像生成」）。工具声明和历史由 Gateway 统一转换，包含 namespace/custom 工具。Gateway 合并 additional_tools，在声明[客户端工具搜索](../../../common/clienttools/README.md#客户端工具搜索)时按搜索结果加载延迟工具。工具集变化时新建线程回放历史，后续工具集稳定时可以继续复用。每次响应最多一个工具调用，不声明并行工具能力。图片/音频/文件输入、嵌入、重排、采样参数、强制工具选择，以及 Chat 回合里的原生托管工具（包括生图工具）均明确拒绝。最大输出 token 参数的兼容行为见下节。沿用 Gateway 的 store/previous_response_id 边界：需配置控制面，否则客户端必须携带完整历史。

## 进程和会话复用

Agent 仅在同一个 Codex 运行时内保留进程。客户端仍按原协议提交历史和工具定义。每次都检查模型、工具、输出格式、推理设置和完整的规范化历史前缀。命中时只提交增量，未命中、过期、重启、切换节点或分支修改时重新建进程并注入完整历史。调用限制和鉴权仍逐请求生效。

- 工具续接使用一次性随机 `call_id`。客户端应原样回传。下一次请求仅追加对应工具结果时，Agent 直接应答原进程的 `item/tool/call`，继续同一个回合，无需再次登录检查、建线程或注入历史。旧 Gateway 也支持这条路径。新版 Gateway 在取得已验证身份时还绑定租户及密钥标识。
- 普通对话仅在 Gateway 传入已鉴权会话摘要、前一条回复已完成且仅新增一条用户消息时复用线程。Agent 只注入新消息再开始下一回合。没有可信会话标识的独立对话不会按相同提示词合并。
- 每个运行时最多保留 4 个空闲进程，配置的并发上限更小时取较小值。空闲 90 秒、累计处理 64 次请求、运行时关闭或发生错误时回收。容量满时优先回收最早空闲的进程。一个进程一次只属于一个请求。空闲进程不占推理名额。复用时仅在确认写入 0 字节才允许冷启动重试，部分写入或提交后不自动重放。
- `Codex round finished` 中的 `codex_reuse` 取值为 `cold`（新建）、`tool`（原回合工具续接）、`thread`（同线程新回合）或 `restart`（失效进程回退）。`history_bytes` 仍统计完整请求历史。未执行的初始化阶段没有耗时，进程资源在请求内回收时统计，包含该进程此前各轮开销。

## 工作区工具选择

读取、搜索代码时，Agent 提示模型优先使用客户端文件和终端工具，默认沿用客户端工作目录。Agent 在 `thread/start.dynamicTools` 中按函数注册工具，显式设置 `deferLoading: false`。当后端 Codex 将工具放在 `functions.exec` 内时，提示会说明如何通过 `tools.client_exec_command` 调用。需要界面交互或用户明确要求时仍可选择客户端 Computer Use。该偏好不强制工具选择，也不增加聊天的图片输入能力。

- 客户端直接声明的 `exec_command` 在 app-server 中使用 `client_exec_command` 别名，避免同名工具被 CLI 隐藏。回调仍使用客户端原名。
- [客户端工具兼容层](../../../common/clienttools/README.md)优先选择明确声明命令执行的入口，其次是能查询 `ALL_TOOLS` 的入口，最后是仅声明标准输入的入口。能力相同时按 `functions__exec`、`functions.exec`、`exec` 排序。入口必须仅接收必填字符串 `input`，单独的 `exec` 还需要 JavaScript 说明或终端方法的类型声明。
- 当工具说明明确声明了嵌套终端方法时，Agent 按声明提供 `client_exec_command` 或 `client_write_stdin`。类型声明允许空格、换行和紧凑写法。已有工具和历史调用占用的名称不会被快捷入口覆盖。仅有用法示例或 `tool_choice=none` 时不提供终端快捷入口。
- 快捷入口回调会转换为客户端声明的原始入口名，参数作为 JSON 数据传入。命令执行、权限审批和工具结果都由客户端负责，Agent 不执行这些命令。其他代码模式工具仍可使用原入口。
- 如果客户端的代码模式入口说明列出了 `ALL_TOOLS`，但没有明确声明终端，Agent 可提供只读的 `client_workspace_tools`。模型通过它查询客户端目录中与文件读取、搜索、终端和 CodeGraph 相关的工具名。查询使用固定脚本，不插入模型参数，不执行命令。已有同名工具、历史名称冲突或禁用工具时保留原有边界。查询本身不授予权限。

如果模型提示没有源码读取工具，按请求 ID 查看 Agent 的 `Codex round finished`。其中 `client_terminal` 只表示本次请求注册的终端入口，不能证明模型已调用工具，也不反映其他文件工具的可用性。

| 值 | 含义 |
|---|---|
| `direct` | 客户端直接声明了 `exec_command`、`functions__exec_command` 或 `functions.exec_command`。 |
| `code_mode` | 从客户端的代码模式入口识别出终端并注册了快捷入口。 |
| `none` | 没有注册上述入口。检查请求的 `tools`、`input` 中的 `additional_tools`、`tool_choice` 和客户端的 `features.shell_tool`。 |

`client_exec_form` 按入口优先级记录 `namespaced`（`functions__exec`）、`dotted`（`functions.exec`）、`bare`（`exec`）或 `absent`。同一条日志的 `client_code_mode` 记录以下注册情况，不能说明目录查询已经执行。

| 值 | 含义 |
|---|---|
| `terminal` | 已注册嵌套终端快捷入口。 |
| `catalog` | 已注册客户端工具目录查询。即使 `client_terminal=none`，也可以先查客户端是否提供延迟加载的工具。 |
| `plain` / `mention` | 有代码模式入口，未注册上述两个快捷入口。后者表示说明中提到了 `exec_command`。 |
| `schema_mismatch` | 入口参数不符合单一必填字符串 `input` 的约定。 |
| `unknown_exec` / `absent` | 无法确认单独的 `exec` 支持 JavaScript，或未识别到代码模式入口。 |

`client_read_file` 标记直接声明的 `read_file` 或 `Read`。`client_shell` 标记 `shell_command`、`local_shell`、`Bash` 或 `PowerShell`。`client_codegraph` 标记 CodeGraph MCP 的 `codegraph_explore` 工具。这些字段不检查嵌套工具的实际执行结果。已有入口时，检查客户端是否收到工具调用、获准执行并回传结果。不要为此启用 Agent 宿主机的终端。

## Codex 客户端自动审核

客户端需要审批命令时，可能向同一模型发起额外的结构化审核请求。Codex CLI 0.177.3 的 `turn/start.outputSchema` 会启用严格模式。客户端的 `codex_output_schema` 若为非严格的封闭对象，仅含 `risk_level`、`user_authorization`、`outcome`、`rationale` 且只要求 `outcome`，Agent 会要求模型返回全部四个字段。字段定义和审批选项保持原样。Agent 不代填审批结果，不执行客户端命令。其他输出格式不做这项转换。

排查客户端报告的权限等待或工具超时，先按请求 ID 核对 Agent 的 `Codex round finished` 日志。聊天协议处理失败时，`output_schema` 表示是否使用了结构化输出，`cli_failure` 记录已知的 `codexErrorInfo` 分类，或 `unexpected_tool`、`stream_closed`、`protocol`、`isolation`、`rpc_error`、`other`。这两个字段不含提示词、工具参数或上游错误原文。仅凭工具数量无法判定请求用途。

## Harness 与输出上限兼容

DeepSeek Harness 可以直接使用 `http://127.0.0.1:8080/v1`、OpenAI Chat Completions 和 Agent 上报的真实模型 ID，无需切换 Responses 或关闭客户端自动添加的输出上限。Codex app-server 不提供最大输出 token 控制，AIServeWeave 因此将正数输出上限作为兼容参数接收，**不执行该上限，也不保证输出或计费 token 数不超过请求值**；零或负数仍返回 400。

Gateway 在 Codex 成功响应（JSON、SSE 或 NDJSON）的首部中明确报告：

```http
X-Gateway-Ignored-Parameters: max_completion_tokens
Warning: 299 - "output token limit is not enforced"
```

被忽略参数名称使用调用方的实际字段：Chat 的 `max_tokens` / `max_completion_tokens`（同时提供则都列出）、Responses 的 `max_output_tokens`、Anthropic Messages 的 `max_tokens`、Ollama 的 `options.num_predict`。未发送上限时不添加提示。提示取决于实际派发成功的后端，不通过模型名前缀猜测；其他后端继续收到原有上限，不添加 Codex 提示。Agent 同时记录不含请求内容的固定警告；生成的结束原因与用量保持真实后端结果，不伪造 `length` 或截断工具参数。

需要严格输出 token 上限的客户端应选择能够执行该限制的后端。本兼容不放开 `temperature`、`top_p`、`seed`、`stop` 等参数。更新此行为需要同时部署新版 Gateway（HTTP 提示）和 Agent（参数接收）；仅重启旧二进制不会生效。上游限制见 [OpenAI 官方说明](https://developers.openai.com/siwc/token-sharing-open-source/preview-limitations)。

## 流式回复

同一回合按消息 ID 关联 `item/agentMessage/delta` 与 `item/completed`。完成事件中的 `agentMessage.text` 是该条消息的完整正文。若只收到完成事件则发送全文，收到过增量则只补发缺失的后缀。已发送的前缀不一致、重复完成或完成后又收到该条目的增量时，回合以协议错误结束。只有增量的旧版流仍可正常结束。普通文本回合以 `turn/completed` 确认最终状态。

每回合最多跟踪 4096 个回复条目，单个条目 ID 最长 256 字节，防止大量空消息占用内存。该限制按条目计，同一条目的增量帧数不限。回复与摘要仍共享 1 MiB 上限。

## 思考内容

Codex 的思考以 **摘要** 形式透出：`item/reasoning/summaryTextDelta` 映射为 `ChatStream` 中独立的 `ReasoningContent` 增量，非流式 `Chat` 聚合进 `ChatMessage.ReasoningContent`，从不混进回复。同一 reasoning 条目的不同摘要段、以及不同 reasoning 条目之间以空行分隔。原始思考链 `item/reasoning/textDelta` 只在开启 `show_raw_agent_reasoning` 时发送，隔离进程从不开启；万一到达也被忽略，避免与摘要交错。`thread/tokenUsage/updated` 的 `reasoningOutputTokens` 写入 `Usage.ReasoningTokens`（它是 `outputTokens` 的一部分）。回复与摘要共用生成文本的 1 MiB 上限。

请求中的 `reasoning`（`ChatRequest.Reasoning`）是提示，映射为 `turn/start` 的 `effort` 与 `summary`：

- app-server 只接受模型声明过的 effort，所以 Agent 在发现时记下 `model/list` 的 `supportedReasoningEfforts`，把请求档位换成最接近的已声明档位（距离相同取较高者）。档位由低到高为 `none`、`minimal`、`low`、`medium`、`high`、`xhigh`、`max`、`ultra`；2026-11-19 起包含 `max` 与 `ultra`，codex-cli 0.170.0 为 gpt-6.2-sol、gpt-6.2-astra 等声明到 `ultra`，gpt-6-luna 等到 `max`，请求 `ultra` 时得到模型声明的最高档。此前 Agent 不认识这两档，最高只能用到 `xhigh`。关闭思考时取已声明的最低档位，模型提供 `none` 时即为 `none`。
- 要求思考却没给档位时不覆盖 effort（沿用模型默认），只设置 `summary: "auto"`；开启思考时都设置 `summary: "auto"`。
- 模型没有声明任何 effort、最近一次发现中没有出现该模型，或请求的档位本适配器不认识时，不做任何覆盖，请求照常执行。提示从不导致请求被拒绝。

app-server 发来的单帧最多 1 MiB，一个回合的生成文本（回复加思考摘要）最多 1 MiB。注入的历史最多 32 MiB，与 Claude Messages 请求的上限一致。消息数、工具数和 RPC 帧数都不设上限：长时间的智能体会话是常态，历史是否过长由模型上下文窗口判断。codex-cli 0.169.0 实测能接受 17 MB 的 `thread/inject_items`。2026-11-18 之前的上限是历史 1 MiB、2048 条消息、128 个工具、10000 个 RPC 帧。流式输出大约每个 token 一帧，所以长回答会在中途被截断；长会话会被拒为 400。模型目录最多 256 项/16 页。请求总期限及流空闲期限由 runtime.Clock 控制，app-server 自行重试时发出的 `willRetry` 通知不算进展，不会重置空闲期限。流不预读无限事件，关闭会取消并回收进程。所有错误只含固定类别，不输出 RPC、提示词、工具结果或认证信息。

## 回合日志与计时

每个对话回合结束时记录 INFO 级 `Codex round finished`，带 `runtime_id`、`outcome`（`completed` / `failed` / `canceled`）、请求历史的字节数 `history_bytes`，以及各阶段耗时、进程 CPU 与内存（2026-11-18 起），不记录任何内容。字段、指标与离线基准见 [Agent README「本机 CLI 回合分段计时」](../README.md#本机-cli-回合分段计时)。

## 失败分类

失败回合按 `codexErrorInfo` 分类，上游的错误文本从不读取：

| `codexErrorInfo` | 运行时错误 | Gateway 应答 | 说明 |
| --- | --- | --- | --- |
| `usageLimitExceeded`、`rateLimitExceeded` | `rate_limited`（带等待时长） | 429 | 见 [额度耗尽与限流](../README.md#额度耗尽与限流) |
| `contextWindowExceeded`、`sessionBudgetExceeded`、`badRequest`、`cyberPolicy`、`misalignmentPolicyViolation` | `invalid_config` | 400 | 针对请求本身，换节点结果相同；不计入熔断 |
| `serverOverloaded` | `upstream_error` | 503 | 本次请求停止派发 |
| `unauthorized` | `unauthorized` | 503 | 检查 CLI 登录或上游权限 |
| 其他（含断流、连接失败、`internalServerError`） | `upstream_error` | 502 | 计入熔断 |

回合之外的本机失败：协议流损坏（`ErrProtocol`）、出现未放行的条目或审批请求（`ErrUnexpectedTool`）、加载了未获准的指令文件（`ErrIsolation`），2026-11-18 起都按 `upstream_error` 报告，与 Claude 运行时对同类失败的处理一致。此前它们以 400 `protocol_error` 应答，客户端会误以为是自己的请求有问题。请求本身不合法（`ErrConfig`）仍是 400。

app-server 失败时，Agent 只保留其标准错误的最后 8 KiB，并归入固定分类，例如 `Codex operation failed: upstream_error (cli_stderr: login_required)`。健康状态可以显示固定分类，Gateway 只按错误码和状态记录推理失败，原文从不离开 Agent。分类有 `login_required`、`node_missing`、`unknown_option`、`config_invalid`、`database_locked`、`disk_full`、`out_of_memory`、`too_many_open_files`、`permission_denied`、`network`、`crashed`，无法识别时为 `other`。

2026-11-18 之前，额度以外的失败一律是 `upstream_error`。上下文过长这类调用方造成的错误也会以 502 应答并计入熔断，同一用户反复重试可能让整个节点被熔断。

### 健康检查失败排查

健康检查和目录探测在等待应答时失败，会附上调用阶段和原因。例如 `(initialize: stream_closed, exit 127)` 表示初始化还没收到应答，CLI 输出流就已关闭，进程退出码为 127。只有拿到正退出码时才显示该值。其他分类包括写入失败 `write_failed`、应答无效 `invalid_reply`、收到 RPC 错误 `rpc_error` 和意外工具或审批请求 `unexpected_tool`。原始应答和错误正文均不显示。

- `node_missing` 表示 npm 启动脚本找不到 Node.js。macOS 正式安装的 Agent 使用安装时保存的 PATH。以安装用户在故障机运行下列命令，核对后台能否启动 CLI。若终端正常、后台找不到 Node.js，按[部署指南](../../../deploy/agent/README.md)用包含 `node` 与 `codex` 所在目录的 `--path` 更新服务定义。

  ```bash
  (
    agent_path=$(/usr/bin/plutil -extract EnvironmentVariables.PATH raw -o - "$HOME/Library/LaunchAgents/7x-agent.plist") || exit 1
    export PATH="$agent_path"
    command -v node
    command -v codex
    codex --version
  )
  ```

- `account/read: rpc_error` 表示 CLI 初始化已成功，但读取账户时收到了错误。以服务用户运行 `codex login status`，配置了 `account_dir` 时将 `CODEX_HOME` 指向同一目录。页面可能保留上次查询成功的额度，应核对查询时间。
- `cli_stderr: other` 只表示标准错误未命中已知分类。结合失败阶段排查，避免仅凭此提示重置登录或清除缓存。

## 图像生成

账户能生图时（`modelProvider/capabilities/read` 返回 `imageGeneration: true`），模型目录额外发布一个图像模型 `codex-image`，显示名称为 `GPT Image`（`/v1/models` 的 `name`/`display_name` 与 Studio 模型选择器显示它，请求仍使用 ID）。它带 `image_generation` 与 `image_edit`（接受参考图）两项能力，来源都是 `modelProvider/capabilities/read`，各项聊天能力显式标为不支持；对话模型则把这两项显式标为不支持，所以 Chat 和生图路由永远不会选中对方的模型。Probe/Health/Discover 仍然不调用推理。

`Runtime.GenerateImage` 实现 `runtime.ImageRuntime`：

- 每次请求一个独立的临时进程。只有这个进程不带 `features.image_generation=false`，shell、MCP、插件、`view_image` 等其余宿主工具照旧关闭；Chat 进程的参数不变，Chat 回合里出现 `imageGeneration` 条目仍会被拒绝。
- 不注册动态工具，固定的 `baseInstructions` 要求只生成一张图，`developerInstructions` 要求把用户附带的图片当作参考，并遵守用户写的输出尺寸要求。出现工具回调、审批请求或未声明的指令文件即失败。
- `turn/start` 的 `input`：先按顺序放参考图（`{"type":"localImage","path":<绝对路径>}`），最后是一段文本。图片放在引用它们的文字之前，与 `codex exec --image` 的回合顺序一致。没有参考图时，文本就是唯一输入。
- 参考图（`ImageRequest.Images`，至多 16 张、合计至多 24 MiB，PNG/JPEG/WebP/GIF，类型按字节判定）写入该进程私有临时目录下的 `reference-images/`，文件名只由序号与类型扩展名组成（如 `reference-01.png`），不采用调用方给的任何名字，权限 0600，以绝对路径传给 app-server。临时目录在进程回收后整个删除，参考图随之删除。
- 尺寸（`ImageRequest.Size`，`<宽>x<高>`）只是提示：Codex 的 app-server 协议没有尺寸参数，Agent 把 `runtime.ImageSizeHint` 生成的英文句子另起一段追加到文本末尾，模型未必照做，实际尺寸可能不同。
- 入口校验：提示词、尺寸、参考图任一超出契约（`runtime.ValidImageSize` / `runtime.ValidImageInputs`），不启动进程，直接返回 `protocol_error`。
- `codex-cli 0.174` 起，`imageGeneration` 完成条目带 `inputImages: [{path, sha256}]`，即生图工具实际读取的本地文件。字段存在时按内容比对：每一项的 `sha256`（64 位小写十六进制）都必须等于本次请求写入的某张参考图字节的 SHA-256，`path` 只要求非空，不与我们的路径比对（CLI 回报的路径形式未经真实验证）。内容不同的文件摘要必然不同，字节完全相同的文件则不泄露任何内容。摘要缺失、格式不对或不匹配都按隔离失败处理（`upstream_error`）；没有参考图时任何一项都算失败。只报告了部分参考图不算失败；旧版 CLI 不带该字段，跳过这项检查。
- 收到第一个完成的 `imageGeneration` 条目就停止并回收进程组，一次请求不会产出两张图。图像取自 `result` 的 base64，按魔数判定格式，只接受 PNG/JPEG/WebP/GIF，解码后不超过 32 MiB。`codex-cli 0.174` 的协议里，成品也可能只以 `fileId`（附件存储标识）给出、不带 `result`；目前不读取 `fileId`，这种条目按「回合结束仍没有图」处理。
- 只有生图进程的 `imageGeneration` 完成帧可以放宽到 48 MiB（一张 1024² PNG 的 base64 就约 2.2 MB），其余帧仍受 1 MiB 限制。
- Codex 会另存一份到 `CODEX_HOME/generated_images/<thread_id>/`。进程回收后，Agent 删除这个目录。目录由校验过的线程 ID（只允许 `[A-Za-z0-9_-]`）拼出来，不使用 app-server 报回的 `savedPath`，因此不可能删到别处。
- 生图期间 app-server 可能静默二三十秒，所以只受 `RequestTimeout`（默认 5 分钟）和 Gateway 下发的期限约束，不使用流空闲期限。与 Chat 共用并发限额。
- 每个生图请求冷启动一个独立的 app-server 进程。Go 适配器的 `runtime.Config.MaxConcurrent` 默认 8，可设为 1～7 调低。同一 Agent 进程内，同一 Codex 登录目录的聊天、生图、探测、版本和额度查询合计最多占用 8 个名额，详见[单账号并发](../README.md#单账号并发)。
- 账户生图额度耗尽（`usageLimitExceeded`）映射为仅暂停 `codex-image` 的 `rate_limited`，对话回合的额度耗尽同样如此，并附带额度恢复时长（见 [额度耗尽与限流](../README.md#额度耗尽与限流)）；回合结束仍没有图映射为 `upstream_error`；超限输入返回 413，损坏的返回帧或关联错误返回 502。错误文本不含提示词。

Codex 内置生图工具不允许调用方选择上游图像模型。`codex-cli 0.162.1` 的 `thread/start`、`turn/start` 都没有相关字段，`image_generation.model`、`tools.image_generation.model` 等候选配置键也都被 CLI 判为无法识别。所以这里只发布一个不标版本的 ID，不发布 `gpt-image-2.5-flare` / `gpt-image-2.5-sunburst` 这类 API 模型 ID，也不要在 Gateway 路由里把它们设成指向 `codex-image` 的别名。质量、背景、输出格式等参数同理，没有协议字段，由 Gateway 按名字拒绝；尺寸是例外，只作为提示词提示（见上）。

## 验证

```bash
go test ./service/aiServeWeaveAgent/codexcli ./service/aiServeWeaveGateway/e2e
go test -race ./service/aiServeWeaveAgent/codexcli ./service/aiServeWeaveGateway/e2e
# 仅查询模型目录，不执行推理
AISW_CODEX_LIVE=1 go test ./service/aiServeWeaveAgent/codexcli -run '^TestLiveModelDiscovery$' -v -count=1
# 其余显式真实测试会使用本机账户额度
AISW_CODEX_LIVE=1 go test ./service/aiServeWeaveAgent/codexcli -run '^TestLive(CallerToolRoundTrip|ThreadReuse)$' -v -count=1
AISW_CODEX_LIVE=1 go test ./service/aiServeWeaveGateway/e2e -run TestLiveCodexClientThroughTunnel -v
# Harness 原始 Chat 参数与真实 Codex 推理，验证输出上限兼容提示
AISW_CODEX_LIVE=1 go test ./service/aiServeWeaveGateway/e2e -run '^TestLiveCodexOutputLimitCompatibility$' -v -count=1
```

生图没有自动化的真实测试，因为每跑一次都会消耗账户的生图额度。真实验收记录在已删除的设计文档第五节，见提交 b810671 之前历史中的 `docs/superpowers/specs/2026-10-16-codex-image-generation-design.md`。

离线测试覆盖有界 stdio、跨线程/回合拒绝、禁止本机工具与审批、文本 SSE、工具结果续接、Gateway 鉴权、真实回环 mTLS、并发用户隔离、注入时钟期限、并发限额及进程回收。旧实验记录只证明其合成场景。

2026-10-03 本机验收（macOS，`codex-cli 0.159.2`，实际模型 `gpt-6.1-sol`）：

- `TestLiveCallerToolRoundTrip` 通过：适配器返回调用方工具，下一轮模型消费随机工具结果。
- `TestLiveCodexClientThroughTunnel` 通过：原版 CLI → Gateway HTTP/SSE → 真实 mTLS → Agent CLI；随机文件仅位于客户端目录，最终回答包含其内容。测试隔离客户端用户配置和会话环境，保留 `code_mode_host` 来执行客户端工具。
- `go test ./...`、`go vet ./...`、`go build ./...`、格式与 proto 生成一致性检查通过；本次修改涉及的包竞态测试通过。
- 初次全量竞态检查出现两项既有间歇断言失败：`TestManagerDrainAllStopsDispatchAndWaitsForInFlight` 和 `TestSlotOccupancyMetrics`，均在未修改的 HEAD 临时基线上复现。完成本地后端未就绪启动策略后，串行全量普通与竞态复跑均通过；这两项测试及其隧道实现未在本次接入中修改，复跑通过不代表间歇问题已修复。

## 原有合成实验接口

```go
report, err := codexcli.Probe(ctx, codexcli.Config{
    Executable: "/absolute/path/to/codex",
    Timeout:    90 * time.Second,
})
```

`Model` 留空保留本机 CLI 模型配置，显式设置才覆盖；实际模型记录在 `Report.Model`。超时默认 90 秒、最多两分钟。macOS/Linux 支持进程组回收，其他平台当前返回 `ErrProcess`。

运行入口及真实验证记录见 [独立实验命令](../../../experiments/codex-cli-bridge/README.md)。

## 协议与隔离边界

- 使用 `initialize` → `initialized` → `account/read` → `config/read` → `thread/start` → `turn/start`；开启 `experimentalApi` 后接收 `item/tool/call` 并按请求 ID 返回结果。
- 只接受 ChatGPT 登录，不读取、复制或转发 `auth.json`/token；保留原有认证目录环境变量，过滤 API Key 与网关地址覆盖。
- 每个会话使用独立进程、0700 临时工作目录、ephemeral thread、只读 sandbox；关闭 shell、MCP/插件/Hook 自动加载等非实验能力。收到未允许的 item 或审批请求即失败，不自动批准。
- 宿主 MCP 服务按线程关闭：`thread/start` 前用 `config/read`（带本次临时工作目录）读出合并后的系统、用户、profile 与项目各层 `mcp_servers`，在 `thread/start` 的 `config` 中逐个设为 `enabled=false`；Chat、生图与健康检查都如此。空表（`-c mcp_servers={}` 或线程配置 `{"mcp_servers":{}}`）会与宿主 `config.toml` 合并，什么也删不掉：codex-cli 0.179.0 实测宿主服务仍在每次请求和健康检查时启动，一个不应答的 `required` 服务会让 `thread/start` 在 30 秒后失败。`config/read` 失败时请求失败，不退回启动宿主服务。
- 功能开关统一用 `-c features.<名称>=false/true` 设置。`--disable` 遇到未知功能会让 CLI 在启动时退出，`-c` 也可能拒绝未知配置。聊天和生图均使用 `-c features.view_image=false` 关闭宿主看图工具。旧参数 `-c tools.view_image=false` 在 codex-cli 0.177.3 中被忽略，0.179.0 会因此在初始化前退出，导致健康检查失败、模型数为 0。遇到此问题时升级 Agent 即可，无需调整 Gateway 或客户端配置。
- 另外关闭 0.169.0 默认开启的宿主工具 `browser_use`、`browser_use_external`、`computer_use`、`in_app_browser`、`sleep_tool`。模型一旦调用它们，回合会因条目未获放行而失败。这一项尚未用真实账户跑工具往返（`TestLiveCallerToolRoundTrip`）复验，需要确认它们不会像 `code_mode_host` 那样连带隐藏客户端动态工具。条目白名单另外放行 `functionCallOutput`：它只记录工具结果，不在本机执行任何操作。
- 请求被取消（客户端断开、超时、运行时关闭）时，先向进程组发送 SIGTERM，2 秒后再发 SIGKILL，让正在刷新登录的进程有机会保存新令牌。0.169.0 收到 SIGTERM 后约 0.08 秒退出。隔离失败或会话回收时立即终止。
- 关闭 `unbounded_connection_retries`（0.169.0 默认开启）。开启时，断网后 app-server 每隔 5 秒到 60 秒重连一次、永不停止，请求只能等到总期限才结束。关闭后改用 CLI 的有限重试，Agent 在 `cli_retry_notices` 中记录内部重试通知次数。已经投递的失败回合不会由 Gateway 再派发。
- 保留本机 Codex 账户目录中原生的 `AGENTS.md` / `AGENTS.override.md`，并报告来源数量；项目和其他来源的指令一律拒绝。账户通用指令会参与实验推理，这不等于空白账户环境。
- 每帧最多 1 MiB，帧数不设上限（由实验期限约束），每会话仅允许两个指定工具调用。错误仅暴露固定类别；报告不含模型正文、指令内容、文件路径或凭据。
- 核对线程、turn、工具名、参数与调用 ID；重复或跨会话调用失败。CLI 终态、两个实际回调以及调用方随机结果均满足时才报告通过。
- 取消和会话退出时清理 app-server 进程组。默认测试使用假子进程，不访问模型服务。

**工具名与 schema**：`wireToolName` 把客户端工具名映射成 app-server 接受的名字（`^[A-Za-z_][A-Za-z0-9_-]{0,63}$`，且不在保留命名空间里），对话历史中的工具调用按同一规则改写；app-server 回调别名时换回客户端原名再输出。
- app-server 把 `mcp` 与 `mcp__` 前缀（区分大小写）留给自己的 MCP 工具，`dynamicTools` 里出现这类名字时整个回合失败，Gateway 只能看到 `upstream_error`。Claude Code 的 MCP 工具一律命名为 `mcp__<服务>__<工具>`。放得下时别名为 `c_` + 原名。2026-11-03 在 open7x 上实测：`mcp__x__t`、`mcp__t`、`mcp` 失败，`x__t`、`mcp_x_t`、`MCP__x__t`、`xmcp__t` 正常。
- 客户端名字按 `^[A-Za-z0-9_.:-]{1,256}$` 校验。超过 64 字符、或含 app-server 拒绝的字符时，别名为 `c_` + 可读主干 + `_` + 完整名字 SHA-256 的前 8 位十六进制；`mcp__<服务>__<工具>` 的主干保留工具名、优先截短服务名，长服务名下的各个工具对模型仍可区分。不合法字符替换为 `_`。若别名与另一声明的原名冲突，保留原名，按 64 字节上限缩短别名并加数字后缀。历史中无法确定身份的别名冲突仍按 `ErrConfig` 拒绝。
- `normalizeToolSchema`：缺失的 schema 视为无参数；缺少或为 null 的 `type` 补成 `"object"`，包含 `"object"` 的类型列表收敛为 `"object"`；其他类型、显式 `null`、非对象 schema 按 `ErrConfig` 拒绝；其余已合规的 schema 逐字节保留。注册时只对已知终端工具的指定字段把 `number` 收紧为 `integer`，例如 `exec_command.yield_time_ms` 和 `write_stdin.session_id`。不转换调用值。2026-11-03 实测 `$schema`、`$id`/`$defs`、`\p{L}` 正则、`additionalProperties`、`anyOf`、`propertyNames` 在 app-server 上均正常，因此不改写。

合成 Probe 的限制与正式 Runtime 的范围分别以上文为准；不声明完整 Responses API 对等。`dynamicTools` 是实验接口，CLI 更新后必须重新验证；不能仅凭 schema 出现某字段就假定该版本已实现对应能力。

## 官方依据

- [Codex app-server](https://learn.chatgpt.com/docs/app-server)
- [Codex 配置说明](https://learn.chatgpt.com/docs/config-file/config-reference)

初版核对了 `codex-cli 0.159.2` 生成的协议。本次用 `codex-cli 0.177.3` 的 `generate-json-schema --experimental` 复核了回复增量与条目完成通知。没有采用标记为内部用途的 `thread/resume.history` 拼接历史。
