# DeepSeek 与 Claude Code Agent

DeepSeek 官方端点可选启用前缀诊断、系统提示和工具稳定化、历史格式统一、文档复用及工具结果压缩。默认关闭，思考设置默认透传。见[配置和升级说明](../../docs/claude-agent-usage.md)。

可独立配置[历史工具输出](../../docs/claude-agent-usage.md#历史工具输出)的 Bash 首尾截取、Read 行差异、Grep 限行和 JSON 空白精简。

`kind: claude_code_agent` 默认在独立 Docker 容器内运行 Claude Code，支持内建文件工具、Bash、Skills、Hooks 与 Memory。配置 [`agent_mode: native`](cliagent/CLAUDE_AGENT.md#宿主机模式) 可直接运行本机 CLI，使用 `agent.yaml` 中的 `api_key`，禁用本机工具。支持流式文本、图片、文档和原生 Messages。[PDF 与 Office 解析](attachments/README.md#内置文档解析)已随 Agent 打包，默认无需安装转换程序。自定义工具通过 API 直连上游，由客户端执行。默认并发 8。需显式配置，使用 DeepSeek API Key。现有 `kind: claude` 继续使用订阅登录并隔离本机工具。见[启用步骤与隔离范围](cliagent/CLAUDE_AGENT.md)。

Docker 工作区和声明可用工具的直连请求默认加入[工具错误恢复提示](cliagent/CLAUDE_AGENT.md#工具错误恢复)，引导模型区分临时只读故障与结果不明的写操作。[复杂代码修改指导](cliagent/CLAUDE_AGENT.md#复杂代码修改)提示模型分步实施，并通过公开接口验证失败路径和兼容性。

[Docker 健康检查](cliagent/CLAUDE_AGENT.md#docker-健康检查)与模型发现共用容器验证结果。镜像不变且验证成功时，每个运行时每小时只需启动一次探测容器。

## Claude Code 官方 VS Code 扩展

`kind: claude_vscode` 是独立的本机 HTTP 运行时，默认关闭，不参与自动发现，也不使用本机 Claude CLI 登录。仅在隔离测试节点显式添加到现有 `runtimes` 列表。按[实例池复现步骤](../../experiments/claude-vscode/README.md#复现)启动同机 `serve` 后，替换下方占位符并保护配置文件权限。需要给 Gateway 和 Agent 同时更新代码才能使用回流保护。

```yaml
runtimes:
  - id: vscode-local
    kind: claude_vscode
    base_url: http://127.0.0.1:18081
    api_key: "REPLACE_WITH_AISW_PROBE_KEY"
    models: [aisw-vscode-echo]
```

- `api_key` 填本机 `AISW_PROBE_KEY` 的实际值，至少 16 个可见 ASCII 字符，不含空格。请单独生成，不要填 Gateway 或 Anthropic 密钥。本地设置页也可选择 **Claude Code (VS Code)**。
- 地址可省略，默认如上。仅允许 `http://127.0.0.1:<端口>`。Agent 固定本机声明，拒绝远程开通、重定向、自定义请求头和能力覆盖。工作区由独立控制器维护，Agent 不负责启动 Docker 或浏览器。
- 只发布经实例池确认的一个模型，支持单轮纯文本 Chat 和流式 Chat，并发上限为 2。当前池仅提供离线回显，模拟用量不可用于计费。详见[第四阶段验证](../../experiments/claude-vscode/README.md#第四阶段--agent-运行时与-gateway-联调)。

## 客户端工具

Codex 和 Antigravity 使用[客户端工具兼容层](../../common/clienttools/README.md)识别当前请求的工作区工具。工具调用交回客户端审批、执行和回传结果。无需在 Agent 挂载客户端项目或启用宿主终端。Gateway 可将客户端工具搜索转换为普通函数，搜索结果在下一轮加入工具集。Codex 在工具集变化时重建线程。Antigravity 按加载后的实际工具数校验上限。Claude Code Agent 的自定义工具仍走原有直连路径。

## 运行时热重载

Agent 向 Gateway 上报已注册运行时的模型、能力和健康状态。Gateway 按这些信息及节点和账号权限选路。请求到达时，Agent 按 ID 查询当前实例，拒绝空 ID 和未注册的实例。通过设置页保存运行时或发送 `SIGHUP` 后，新增和移除的实例随状态上报生效。

升级后旧 YAML 中的 `gateway.allowed_runtimes` 会被忽略，下次保存时移除。若启动脚本传入了 `-allowed-runtimes`，升级前删除该参数。升级只需重启 Agent。

**升级前请核对服务账户。** 默认开启的 `auto_discover` 会探测本机推理服务及已登录的 Codex、Claude Code 和 Antigravity。以前被名单排除的实例也可能接收请求、消耗订阅额度。要限定本机发现范围，可设置 `auto_discover: false`，仅在 `runtimes` 中声明需要使用的本机实例，修改发现开关后重启。需要 API Key 的 `claude_code_agent` 仍需显式配置。

# install.sh 安装目录

通过部署脚本启动的 Agent 主进程名为 `code-<哈希>`，例如 `code-a1b2c3d4e5`。哈希取二进制文件 SHA-256 的前 10 位小写十六进制字符，Windows 文件名带 `.exe`。macOS 开发用的 `make run` 和 `make install` 也采用此规则。直接运行自行编译的文件时，进程名由文件名决定。服务名和下表中的维护入口不变。

Agent 服务和 `-pty` 启动时在进程内设置 `TERM_PROGRAM=vscode`，并在 `OTEL_RESOURCE_ATTRIBUTES` 中固定 `terminal.type=vscode` 和 `app.entrypoint=claude-vscode`。其他资源属性保留。直接继承环境的子进程也会收到这些值。

| 系统 | 维护入口 | 主配置 |
| --- | --- | --- |
| macOS | `~/Library/Application Support/7x-agent/bin/7x-agent` | `~/Library/Application Support/7x-agent/state/agent.yaml` |
| Ubuntu | `/usr/local/bin/7x-agent` | `/var/lib/7x-agent/agent.yaml` |
| Windows（install.ps1） | `%LOCALAPPDATA%\7x-agent\bin\7x-agent.exe` | `%LOCALAPPDATA%\7x-agent\state\agent.yaml` |

节点证书和私钥保存在主配置同级的 `identity/` 目录。环境变量、日志和旧版迁移步骤见 [Agent 部署指南](../../deploy/agent/README.md)。

Agent 默认在 `http://127.0.0.1:9092/metrics` 提供 Prometheus 指标，避开同机 Registry 使用的 9091 端口。`install.sh --upgrade` 会保留原配置。未指定 `metrics_addr` 或 `-metrics-addr` 的节点升级后会使用 9092，原来抓取默认端口的监控任务也需改为 9092。显式指定的地址或空字符串（关闭指标）继续生效。

## 本地 CLI 账户额度

配置 Gateway 且有受支持的 CLI 账户时，Agent 启动监视器后立即查询一次。Claude Code、Codex 和 Antigravity 共用同一批查询。

| 条件 | 自动查询间隔 |
| --- | --- |
| 常规后台查询 | 60 分钟 |
| 任一可用账户有未重置的窗口已用至少 80% 且低于 100% | 10 分钟 |
| 本地设置页保持可见 | 10 分钟 |
| Claude Code 声明额度可用，但没有有效窗口（`no_valid_windows`） | 仅该账户依次间隔 1、2、5、10 分钟重试，此后每 10 分钟一次 |
| Claude Code 其他查询失败或未声明额度可用 | 仅失败账户按 5、10、20、60 分钟重试，此后每 60 分钟一次 |

所有模型共用的窗口已耗尽时，该账户不触发加速。受限的 Claude 账户暂停查询。打开[本地设置页](http://127.0.0.1:8899)会尝试刷新，切到后台时页面暂停轮询，返回时若已到期则立即刷新。手动点击刷新或收到 CLI 限额告警、拒绝时可以提前查询。所有入口每分钟合计最多查询一批。

Claude Code 每次优先查询实时额度。Agent 重启后，如果登录验证通过但额度查询失败，会尝试恢复同一登录上次成功的读数。只恢复尚未重置的窗口，保留原查询时间，本地设置页立即标为过期，后台继续重试。没有匹配的读数时显示不可用或查询失败。成功后恢复正常周期。

缓存位于服务用户的 `~/.aiserveweave/claude-usage/`，每个登录目录对应一个私有文件。文件只含登录摘要、原查询时间、窗口名称、使用比例和重置时间。摘要绑定登录目录、邮箱和组织，文件中不保存邮箱、组织明文、凭据或 CLI 原始输出。CLI 未提供邮箱或组织时不持久化、不从磁盘恢复。确认退出登录时清除对应缓存。可在停机后删除该目录清空全部 Claude 额度缓存，无需修改安装脚本。诊断方法见 [Claude Code 额度查询](claudecode/README.md#额度查询诊断)。

页面超过 15 分钟未取得新读数时提示数据已过期。Gateway 仍只用 15 分钟内的快照给账户排序，常规后台查询之间可能有约 45 分钟不按额度排序。Agent 已知的耗尽窗口仍在本机按重置时间拦截。

## 额度耗尽与限流

`kind: claude` 的订阅请求按运行时、登录目录和模型跟踪限流。已识别的账户级窗口影响整个账户，未知窗口只暂停当前模型。查询额度的间隔与推理退避分别计算。

- CLI 拒绝请求且没有可用的未来重置时间时，首次等待 5 秒。前一次等待结束后一小时内连续被拒，依次等待 10、20、30 秒，随后保持 30 秒。暂停期间的并发拒绝不累加。新回合在暂停到期后启动并成功完成，清除该模型的退避计数。先前已在运行的回合不能解开后来的暂停。
- 上游给出明确重置时间时，Agent 按该时间暂停，沿用最多 8 天的保护上限。部分额度快照可能缺少对应窗口，不能提前解除这一暂停。适用窗口已用 100% 且尚未重置时同样暂停。多个条件叠加时按最晚的有效时间恢复。
- [关联日志](claudecode/README.md#订阅请求的关联日志)区分上游拒绝和 Agent 本地暂停。建议等待时间通过现有隧道传递给 Gateway。Codex 和 Antigravity 的退避策略保持不变。

Gateway 在订阅 Claude 限流后结束本次派发。Agent 在启动或续接前因额度暂停时明确回报工具结果未投递，已交给会话的结果则标记为已应用。旧节点缺少回执时，Gateway 对限流续接按状态未知处理，阻止自动重放。

控制心跳按运行时上报[CLI 会话占用](claudecode/README.md#生命周期与限额)。共享登录目录的空位不能跨运行时相加。所有者、登录标识、提示词、工具名和参数都不进入容量心跳。

### Codex、Antigravity 与 Gemini CLI

| 运行时 | 生效范围 | 诊断 |
| --- | --- | --- |
| [Codex](codexcli/README.md) | 通用限制覆盖账户，图片工具自身的额度仅暂停 `codex-image` | `cli_retry_notices` 只计 CLI 内部重试通知。`input_tokens` 已含 `cache_read_tokens` |
| [Antigravity](cliagent/README.md#antigravity-结构化输出与工具调用) | 失败回合的实际模型及适用的用量组 | `AGY_ERROR` 按结构化状态分类。原始输入、缓存读取和写入分列 |
| [Gemini CLI](geminicli/README.md) | 当前运行时的 `gemini-image` | 每轮只调用一次固定工具。独立聊天 API 不变 |

可信重置或额度快照优先。重置未知时，从 60 秒开始退避，连续拒绝时加倍，最长一小时。并发中的成功不会撤销仍生效的退避。冷却期间不启动推理进程，429 带剩余等待时间。

按 `request_id` 关联派发与回合。回合日志记录运行时、模型、作用范围、编码后字节数、工具和图片数、启动和首事件耗时。未上报的用量字段省略。错误日志只使用固定分类和等待时间，省略对话、参数、密钥、文件路径及原始诊断文本。

## 隧道连接

每个 Gateway 副本最多用三条 mTLS TCP 连接，分别传输心跳与控制消息、推理请求、大文件。沿用现有端口和证书。每个副本的端点须让三条连接到达同一副本。拆分可以隔离单条连接上的重传等待，同一副本的推理请求仍共享推理连接。详见[隧道设计](tunnel/README.md)。

控制连接断开时，运行中的请求在原连接上继续，隧道另建新连接接收新请求，见 [Control 断开时的在途请求](tunnel/README.md#control-断开时的在途请求)。

对话请求默认只传与上一轮的差异。Agent 为此在内存中保留最近的请求，最多 64 MB，最后一次用到后 10 分钟内清除，不写入磁盘。可在 Gateway 用 `-tunnel-request-delta=false` 关闭，见[对话请求只传增量](tunnel/README.md#对话请求只传增量)。

## 网络直连兜底

`gateway.direct_fallback` 默认关闭。开启后，Agent 首先使用默认网络路径。当前路径拨号不可用、gRPC 保活超时、等待 HelloAck 超时或连续心跳未获应答达到阈值时，Agent 在下一次重连尝试另一条路径。直连路径通过物理网卡连接，可能不经过系统代理，请按部署的网络要求启用。两条路径都使用相同的节点身份与 mTLS。

走直连期间，Agent 每分钟探测一次默认路径，完成 mTLS 与 HTTP/2 握手才算成功。连续成功 3 次后自动返回，一般在默认路径恢复后 3 到 4 分钟。返回后 30 分钟内默认路径再次失败时，下一次返回所需的次数加倍，最多 24 次。

返回不中断请求：Agent 先在默认路径上建好新连接，再停用直连上的空闲槽。运行中的请求在直连上完成，尚未到达 Agent 的请求由 Gateway 经新连接重发，需要 Gateway v5.3.6 或更高版本。细节见[返回默认路径](tunnel/README.md#返回默认路径)。

切换按 Gateway 副本独立进行。路径失败时的切换沿用原有退避，旧路径上运行中的请求不会被切断，也不会由 Agent 重发。排查时按时间对照 [隧道重连日志](tunnel/README.md#重连分段耗时) 中的 `connect_timing.path`、`hello_ack` 和心跳错误。

## Claude Code 订阅直连

`kind: claude` 注册时检查登录并发现模型，之后默认每 60 分钟执行一轮。同一登录目录的所有运行时及额度查询共享 60 分钟登录缓存。额度查询频率仍见上表。切换登录后可能需要等到缓存到期，重启 Agent 可立即刷新。Agent 不再启动本地 HTTPS 代理或重发断线的推理请求。工具名有明确对应时使用 Claude Code 官方拼写，其余保留原名，返回时还原客户端名称。只有带工具的兼容请求才启动本地 MCP 服务。Gateway 也需升级才能阻止在途订阅请求因隧道断线改投其他节点。原生回合的完整 CLI 设置文件上限为 2 MiB，超限在本地返回 413。订阅模式不再支持精确 token 计数或原始 HTTP 响应透传。详见 [CLI 运行时](claudecode/README.md#程序化调用与重试)。

排查原生回合时，按 `request_id` 查看 [Agent 结束日志](claudecode/README.md#订阅请求的关联日志)的 `settings_bytes`、媒体数量和 CLI 重试，再核对 [Gateway 调度与流式错误](../aiServeWeaveGateway/README.md#claude-code-订阅请求排查)。完整诊断需更新两端，建议先升级 Gateway。

## 启动请求缓存

旧版 `cache_startup_requests` 与 `share_upstream_connections` 仅为读取旧配置而保留。连接与启动查询由 CLI 自行管理。

## Claude Code 隐私设置

`kind: claude` 在 Gateway 选路后和 Agent 启动 CLI 前各过滤一次客户端信息。调用方的 `metadata`、搜索工具的 `user_location`、IP、时区、定位和自定义请求头不会作为客户端元数据传入 CLI。额外的协议字段需经审核才能加入[允许列表](../../common/runtime/claude_privacy.go)。详细规则见[客户端信息隔离](claudecode/README.md#客户端信息隔离)。

后台进程和本机 `7x-agent -pty claude` 使用宿主机系统时区。Agent 不设置 `TZ`，不继承 SSH 连接信息，也不使用客户端时区。语言环境统一为 `C.UTF-8`。这项隔离始终生效，即使节点开启了遥测。

保护范围限于平台转交的客户端信息。正文、系统提示、工具参数与结果、附件内容及其中的 EXIF 数据仍可能包含位置或身份信息。客户端应在提交前清理这些内容。CLI 可访问运行它的主机允许的资源，上游能看到 Agent 的网络出口 IP。若客户端与 Agent 共享出口，上游看到的地址可能相同。

升级并重启 Agent 后，后台 Claude Code 默认关闭遥测、错误报告、反馈调查和非必要流量。额度查询始终关闭遥测。已有节点如设置了 `cli_telemetry: true`，请删除该行或改成 `false`，让推理进程也使用默认设置。详见 [CLI 遥测](claudecode/README.md#cli-遥测默认关闭)。

后台使用非交互模式。本机 `7x-agent -pty claude` 关闭非必要流量和加载提示。Claude Code 没有公开的好友邀请或全部推广提示总开关，仍可能出现内置提示。直接启动的 `claude` 和 IDE 扩展不受影响。

请在每个 Claude 账户的[隐私设置](https://claude.ai/settings/data-privacy-controls)中关闭模型改进和可选位置使用。安装器不会修改账户授权。参见 [Claude Code 数据使用](https://code.claude.com/docs/en/data-usage)和[位置使用说明](https://privacy.claude.com/en/articles/11186740-does-claude-use-my-location)。平台为安全和防滥用而通过 IP 推断国家或地区的功能无法关闭。

## 卸载 7x-agent

在安装 Agent 的机器上执行，使用自建平台时将域名换成安装时的域名。

```bash
# macOS，使用安装时的用户
curl -fsSL --proto '=https' https://www.open7x.com/agent/uninstall.sh | bash

# Ubuntu
curl -fsSL --proto '=https' https://www.open7x.com/agent/uninstall.sh | sudo bash
```

从仓库根目录离线卸载可执行 `bash deploy/agent/agent.sh uninstall`，Ubuntu 在命令前加 `sudo`。macOS 自定义安装目录在线卸载时，将管道右侧改成 `bash -s -- --root "/原安装目录"`。离线卸载时追加相同的 `--root` 参数。

卸载会停止服务、取消自启动并删除程序入口，保留配置、证书、日志、历史版本和 CLI 登录。平台上的节点记录也会保留。

## OpenAI 图片

本机 `kind: openai` 复用已有 Key，支持图像模型发现、文生图、参考图和局部重绘。[OpenAI 图片配置与验收](../../docs/studio-openai-images.md)。

## 多 Agent 协作

Docker 模式的 Claude Code Agent 可承载 Studio [协作房间](../../docs/agent-collaboration.md)的成员，默认关闭。配置和工作区说明见 [Claude Code Agent](cliagent/CLAUDE_AGENT.md#协作房间成员)。
