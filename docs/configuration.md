# 配置索引

[Claude Code Agent 的 DeepSeek 缓存优化、诊断与平台采购价](claude-agent-usage.md)

先按部署方式找文件，再按要调整的功能找分组。**已有部署保留自己的配置和密钥**，只从示例复制需要的字段。

| 要做什么 | 实际修改位置 | 示例与说明 |
| --- | --- | --- |
| 安装或升级整套服务 | `deploy/.env` | [部署模板](../deploy/.env.example) · [安装与更新](../deploy/README.md) |
| 调整认证、节点、运维、计费与数据保留 | `deploy/controlplane.yaml` | [控制面部署模板](../deploy/controlplane.example.yaml) |
| 调整对话违规检查 | Gateway 可选的 `-moderation-config` YAML，未配置时默认拦截 | [默认配置](../service/aiServeWeaveGateway/moderation.example.yaml) · [检查范围和限制](../service/aiServeWeaveGateway/README.md#对话违规检查) |
| 开启多 Agent 协作 | `deploy/.env` 的 `AISW_STUDIO_COLLAB`（Gateway 的 `-studio-collab`）、Agent 的 `agent_collab`、控制面的 `StudioCollabRetention`，默认关闭 | [前提与升级顺序](agent-collaboration.md#升级与开启) · [配置](agent-collaboration.md#配置) |
| 调整节点、运行时、并发或附件转换 | Agent 启动时 `-config` 指向的文件 | [开发示例](../service/aiServeWeaveAgent/config.yaml) · [独立部署路径](../deploy/agent/README.md) |
| 改公网入口与证书分流 | 宿主机 Nginx 配置 | [网站与 API](../deploy/nginx.example.conf) · [节点隧道与 Registry](../deploy/nginx.stream.example.conf) |
| 单独运行控制面 | `-f` 指定的 YAML | [本机开发模板](../service/aiServeWeaveControlPlane/etc/controlplane.yaml) |
| 单独运行前端 | 在相应服务目录复制为 `.env.local` | [Console](../service/aiServeWeaveConsole/.env.example) · [Studio](../service/aiServeWeaveStudio/.env.example) |
| 直接启动 Go 服务 | 对应可执行文件的启动参数 | [查看按功能分组的命令行帮助](#命令行帮助) |

## 并发与排队

同一请求会依次经过不同的限制。排队时长只约束该阶段，调用方取消或请求期限先到会提前结束等待。

| 位置 | 设置 | 默认行为 |
| --- | --- | --- |
| 租户配额 | 租户限额 `max_concurrent` | 新租户并发 16，同一租户的 Key 共享，已有配额保留 |
| Gateway 租户入口 | `GATEWAY_TENANT_QUEUE_MAX_WAIT`、`GATEWAY_TENANT_QUEUE_MAX_WAITERS` | 等 10 秒。每副本每租户最多 8 个等待者，所有租户合计最多 128 个 |
| Gateway 对话调度 | `GATEWAY_CHAT_QUEUE_MAX_WAIT`、`GATEWAY_CHAT_QUEUE_MAX_WAITERS` | 配置 Redis 后等 180 秒，全体副本合计最多 128 个等待者 |
| Agent 整机执行 | `admission.cli_max`、`admission.general_max` | 本地 CLI 合计 8 个，其他本地后端默认不限 |
| Agent 整机等待 | `admission.queue_max_wait`、`admission.queue_max_waiters` | 等 30 秒，每类最多 32 个等待者 |
| CLI 账号 | 适配器按 CLI 种类和登录目录计数 | 同一 Agent 内，Claude Code、Codex 和 Antigravity 每个登录目录最多 8 个名额 |
| 附件转换 | `attachments.max_concurrent` | 默认 1 个转换任务，独立于推理 |

**只调整整机 CLI 容量时改 `admission.cli_max`。** 设为 0 关闭整机 CLI 准入，单登录目录的上限仍生效。Go 内部的 `runtime.Config.MaxConcurrent` 没有对应的 `runtimes[].max_concurrent` YAML 字段。在租户入口把等待时间设为 0 可关闭入口等待，直接启动 Gateway 且未配置 Redis 时对话队列默认关闭。

详见 [Gateway 并发与排队](../service/aiServeWeaveGateway/README.md#并发与排队)、[Agent 整机准入](../service/aiServeWeaveAgent/README.md#整机准入与负载上报)和[账号并发](../service/aiServeWeaveAgent/README.md#单账号并发)。

## Docker Compose 部署

[部署模板](../deploy/.env.example)按以下顺序分组。安装脚本在首次部署时创建 `deploy/.env` 和 `deploy/controlplane.yaml`，升级时保留已有文件。启动终端中同名的环境变量可能覆盖 Compose 的 `.env` 取值。

| 分组 | 调整内容 |
| --- | --- |
| 01 镜像与升级 | 固定版本、跟随最新发布、仓库与 Agent 构建平台 |
| 02 公网入口与安装 | Gateway 和 Registry 对外地址、Agent 一行命令安装地址 |
| 03 首次建号 | 默认租户、租户所有者与平台运维账号。已有账号不会因修改这里的密码而重置 |
| 04 服务密钥 | 脚本自动补齐空值。控制面、机群、运维、两站会话与交接使用独立密钥 |
| 05 并发与发现 | 两级 Gateway 队列，以及容器可达的 Ollama、vLLM 清单地址 |
| 06 网站 | HTTPS Cookie、人机验证、文档公开地址、Studio 入口和登录来源 |
| 07 存储与加密 | 供应商、租户存储、方舟的主密钥，平台 S3 或 WebDAV 存储 |
| 08 支付与条款 | Dodo、一人付、易支付和公开站点信息。退款天数与控制面的 `Billing.RefundWindowDays` 同步 |
| 09 数据库与缓存 | MySQL、Redis、可选 PostgreSQL。已有数据卷改密见[数据库升级与恢复](../deploy/database-recovery.md) |
| 10 端口与日志 | 宿主机绑定地址、映射端口、指标与日志级别 |
| 11 容器资源 | 容器内存、Go 软上限、Node 堆和 MySQL 缓冲池 |

改完可在 `deploy/` 运行 `docker compose config --quiet` 校验。修改环境变量后需重建受影响的容器。通过 `install.sh --signup` 显示 Console 注册入口，控制面的注册接口始终开放。旧配置中的 `Signup.MaxConcurrent` 不参与租户配额计算。

## 控制面

[部署模板](../deploy/controlplane.example.yaml)使用容器服务名和 MySQL，[本机模板](../service/aiServeWeaveControlPlane/etc/controlplane.yaml)使用回环地址和 PostgreSQL。YAML 中的 `${VAR}` 从**控制面进程环境**读取。Compose 如何传入这些值见 [docker-compose.yaml](../deploy/docker-compose.yaml)。

| 分组 | 顶层配置 |
| --- | --- |
| 服务与代理 | `Name`、`Host`、`Port`、`Log`、`Middlewares`、`TrustedProxies` |
| 数据与会话 | `Database`、`Redis`、`Auth`、`InternalToken`、`BootstrapToken` |
| 节点与运维 | `Registry`、`TenantNodes`、`AgentInstall`、`Fleet`、`ModelPull`、`ComfyUIManaged`、`RemoteProviders` |
| 租户与工作台 | `TenantStorage`、`Ark`、`ComfyEditor` |
| 监控与保留期 | `MetricsHistory`、`AlertEvaluationInterval`、各项 `*Retention` |
| 销售与支付 | `AccountSales`、`Billing`，包括支付渠道、价格目录、退款与账目时区 |

## Agent

[Claude Code Agent](../service/aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md) 使用本地声明的 `claude_code_agent`。默认 `agent_mode: docker`，选择 `agent_mode: native` 可调用本机 CLI 并使用本地 YAML 的 `api_key`，禁用本机工具。仅在确认上游所有声明模型都支持服务端安全检查后，才将 `supports_safeguards` 设为 `true`（默认关闭）。支持 `agent_image`、`agent_max_turns`、[`request_timeout`](../service/aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md#请求时限)、协作房间的 [`agent_collab`、`agent_max_workspaces`、`agent_workspace_mb`](agent-collaboration.md#配置)、`models`、[`model_aliases`](../service/aiServeWeaveAgent/cliagent/CLAUDE_AGENT.md#模型别名) 和上游地址及 Key。每个上游 ID 可映射到一个字符串或非空别名列表。运行时默认并发 8。[PDF 和 Office](../service/aiServeWeaveAgent/attachments/README.md#内置文档解析) 默认使用 Agent 内置解析器。要改用外部程序，可在 `attachments` 中明确配置路径。

[本机交互终端](../service/aiServeWeaveAgent/README.md#本机交互终端)使用独立命令 `7x-agent -pty claude`、`-pty codex` 或 `-pty antigravity`。该入口不加载服务配置，没有对应的 YAML 字段。

显式命令行参数优先，其次是 YAML 中的对应字段，最后使用程序默认值。未传 `-config` 时在当前工作目录查找 `config.yaml`。服务安装时以启动参数指定的路径为准。运行时列表可[热重载](../service/aiServeWeaveAgent/README.md#运行时热重载)，连接、准入和转换器设置变更需重启。

| 分组 | 在 [Agent 示例](../service/aiServeWeaveAgent/config.yaml) 中查找 |
| --- | --- |
| 节点接入 | `gateway` 下的地址、证书、白名单、标签、隧道数和直连兜底 |
| 后端发现 | `auto_discover`、`auto_discover_interval`、`runtimes` 的 ID、种类、端点、模型与探测参数 |
| 账号与凭据 | `account_dir` 仅用于 Claude 和 Codex。托管 API 只读取对应运行时的 `api_key` |
| 资源与排队 | `admission` 的并发、等待、CPU 与内存阈值 |
| 附件转换 | `attachments` 的工具路径、模型和限额，见[完整字段](../service/aiServeWeaveAgent/attachments/README.md#agent-本地配置) |
| 观测 | `log_level`、`metrics_addr`，后者默认监听 `127.0.0.1:9092`，设为空字符串可关闭指标端口，修改后需重启 Agent |

模型下载、托管 ComfyUI 和节点升级使用单独的启动参数或清单。开发示例使用相对路径，独立部署的 `-check-config` 还要求身份文件使用绝对路径，详见 [Agent 独立部署](../deploy/agent/README.md)。

### Claude Code VS Code 实例池

`claude_vscode` 默认关闭，只允许在 Agent 本地配置。按[Agent 示例](../service/aiServeWeaveAgent/README.md#claude-code-官方-vs-code-扩展)设置回环地址、独立的本机密钥和单个模型 ID。当前仅用于隔离的离线回显验证。

### DeepSeek 缓存与工具输出优化示例

以下示例为 Agent 的 `runtimes` 添加一个使用本机 Claude Code CLI 的实例。请替换密钥和上游模型 ID。已有实例只需合并 `deepseek` 段，它与 `base_url` 同级。保留现有的 `agent_mode`、模型别名和其他运行时，避免重复声明 `runtimes`。

```yaml
runtimes:
  - id: deepseek-agent
    kind: claude_code_agent
    agent_mode: native
    base_url: https://api.deepseek.com/anthropic
    api_key: "REPLACE_WITH_YOUR_KEY"
    models: [deepseek-flash]
    supports_safeguards: false
    deepseek:
      thinking: auto
      tool_continuity: true
      cache:
        enabled: true
        diagnostics: true
        stable_system: true
        stable_tools: true
        stable_history: true
        reuse_documents: true       # 转换结果在内存中保留 5 分钟
        compact_tool_results: true  # 完全重复的大段结果改为引用
        compact_bash: true          # 长日志保留首尾
        diff_reads: true            # 同文件、同参数的重复读取发送行差异
        compact_grep: true          # 超过 200 行时保留前 200 行
        compact_json: true          # 移除 JSON 格式空白
```

示例启用了全部优化。省略 `deepseek` 时，思考设置默认透传，工具续接和本地缓存优化默认关闭。要完整保留当前轮工具结果，请把 `compact_tool_results` 设为 `false`。其余四项工具优化只处理历史结果。其他厂商和自建代理请省略整个 `deepseek` 段。详见[各选项的适用范围和限制](claude-agent-usage.md#提高前缀复用率)。

## 命令行帮助

在仓库根目录运行以下命令可按功能查看全部已注册参数、类型与默认值。使用发布包时也可以直接给相应程序加 `-h`。

```bash
go run ./service/aiServeWeaveAgent -h
go run ./service/aiServeWeaveGateway -h
go run ./service/aiServeWeaveControlPlane -h
go run ./service/aiServeWeaveRegistry -h
```

Gateway 的工作流队列和对话队列独立。工作流、路由、冷却、产物保留等未映射为部署变量的参数，在 Gateway 启动命令中配置。Compose 部署先核对 [gateway 服务的 command 与 environment](../deploy/docker-compose.yaml)，避免把未引用的变量写进 `.env`。
