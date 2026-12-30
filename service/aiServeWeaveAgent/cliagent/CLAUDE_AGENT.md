# DeepSeek 与 Claude Code Agent

`claude_code_agent` 使用本机配置的 API Key。普通 Chat 和 Responses 请求默认在 Docker 容器中运行 Claude Code。已在服务器安装 Claude Code CLI 的节点可选 `agent_mode: native`，直接使用宿主机 CLI。自定义工具请求和原生 Messages 由 Agent 直接向同一上游发起单轮请求，工具留给调用方执行。订阅登录使用独立的 `kind: claude`。

容器启动 Claude CLI 时设置 VS Code 标识（`terminal.type=vscode`、`app.entrypoint=claude-vscode`），遥测仍关闭。直连上游的请求不受影响。

## 选择用法

各用法使用同一个上游模型，能力差别在于模型能否操作代码并验证结果。

| 需求 | 建议用法 |
| --- | --- |
| 在自己的仓库里改代码、跑测试、多轮推进 | [本机 Claude Code 连接 Gateway](#本机-claude-code-连接-gateway) |
| 一次性计算、写一段代码并运行验证、分析附件 | Chat 或 Responses，节点使用 Docker 模式 |
| 简单问答、写作 | 任意接口。宿主机模式不提供工具，只增加 Claude Code 系统提示的输入量 |

### 本机 Claude Code 连接 Gateway

客户端在本机执行全部工具，包括文件读写、终端、子代理、MCP 和 Hooks，再通过 Gateway 的 `/v1/messages` 调用本运行时的模型。Agent 走[原生 Messages](#接口和工具执行位置)，只转发模型调用，不启动容器。与 Docker 模式相比，客户端能操作真实仓库，保留会话与记忆，也不受容器的单次时限和回合数限制。

```bash
export ANTHROPIC_BASE_URL="https://your-gateway.example/v1"
# ANTHROPIC_API_KEY 设置为控制面签发的调用方 Key。
export ANTHROPIC_MODEL=7x-ops-Flash
# 后台小任务和子代理也使用同一个公开 ID，否则客户端会请求 Gateway 上不存在的 Claude 默认模型。
export ANTHROPIC_DEFAULT_OPUS_MODEL=7x-ops-Flash ANTHROPIC_DEFAULT_SONNET_MODEL=7x-ops-Flash \
  ANTHROPIC_DEFAULT_HAIKU_MODEL=7x-ops-Flash CLAUDE_CODE_SUBAGENT_MODEL=7x-ops-Flash
claude
```

- 示例中的 `7x-ops-Flash` 换成 `/v1/models` 中该 Key 可用的公开 ID。启用 Gateway 路由表时，按路由后的公开名称填写。
- 工具在客户端本机执行，权限由客户端的权限模式管理。Gateway 和 Agent 不代为执行工具。
- 本机同时使用 Claude 订阅登录时，用独立的 `CLAUDE_CONFIG_DIR` 隔离客户端配置，避免与 Gateway Key 混用。
- 上游报告上下文超长时，Agent 返回 `prompt is too long`，客户端据此压缩后重试，见[上下文超长与压缩](#上下文超长与压缩)。
- 上游限流时客户端收到 429，见[上游限流与过载](#上游限流与过载)。
- 2026-12-17 已用原版 Claude Code 2.1.351 经生产 Gateway 验收，在本机依次执行 Bash、Bash、Read，4 轮完成，见[验收记录](../../../docs/acceptance/claude-code-agent-deepseek-2026-12-17/README.md#结果)。子代理、MCP 和 Hooks 未覆盖。

## 启用

### 宿主机模式

使用支持 `agent_mode` 的 Agent，在本地设置页选择 **DeepSeek + Claude Code Agent**，运行模式选 **宿主机 CLI**。也可以在 `agent.yaml` 中修改原有的同 ID 条目。

```yaml
runtimes:
  - id: deepseek-agent
    kind: claude_code_agent
    agent_mode: native
    api_key: "sk-REPLACE-ME"
    models: [deepseek-flash]
    model_aliases:
      deepseek-flash: 7x-ops-Flash
```

- Agent 以服务账户查找 PATH 和 `$HOME/.local/bin` 中的 `claude`，通过 `claude --version` 探测后上报声明的模型。无需 Docker、镜像或 Claude 订阅。宿主机模式忽略旧的 `agent_image`，不自动切换运行模式。
- 在设置页输入 DeepSeek Key，或将示例中的 `api_key` 替换为真实值。升级前请确认目标上游。Agent 不从 Claude 设置或服务环境导入密钥。
- 每次请求使用临时 HOME 和工作目录，禁用本机 Bash、文件工具、Skills、用户 Hooks、MCP 及会话持久化。CLI 通过带临时令牌的本机回环接口调用 Agent，只有 Agent 持有真实上游 Key 并按上游响应统计用量。进程仍有服务账户的系统权限，建议使用非 root 专用账户。需要在工作区执行工具时使用 Docker 模式。
- 检查 `deepseek-agent` 的状态和模型数。上例预期 `healthy`、`model_count: 1`。若日志提示 native 探测失败，检查服务账户能否执行 `claude --version`。若提示 Docker 探测失败，请确认运行版本和 `agent_mode` 是否生效。探测不发送付费请求。

### Docker 模式（默认）

1. 在部署 Agent 的主机上准备可运行 Linux 容器的 Docker，确保 **Agent 服务账户**能访问本机 Docker 引擎。Docker 管理权限很高，建议用专用节点或独立的 rootless 引擎。运行时不自动安装 Docker。
2. 准备镜像。[示例镜像](../../../deploy/agent/claude-code/Dockerfile)基于 Node.js 26，预装 Go、C/C++、Python 3、git 等离线工具链（见[工具、技能和记忆](#docker-模式的工具技能和记忆)），安装构建时的 Claude Code 最新版，之后由 Agent [每天更新](#claude-code-自动更新)。

   - **自动拉取（默认）**：本地没有 `agent_image` 时，Agent 在运行时启动后于后台拉取。默认的 `aisw-claude-code:local` 从 Docker Hub 拉取 `docker.io/dongmu101/aisw-claude-code:latest` 并在本地标为 `:local`。自定义 `agent_image` 按原名拉取。镜像有数百 MB，拉取完成前探测会失败。拉取完成后，运行时在[探测退避期](#docker-健康检查)结束并验证成功后恢复。拉取失败时 5 分钟后重试，之后每天检查一次镜像是否仍在。需要 Agent 主机能访问镜像仓库。私有仓库请先以服务账户执行 `docker login`。也可手动预拉：

     ```sh
     docker pull dongmu101/aisw-claude-code:latest
     docker tag dongmu101/aisw-claude-code:latest aisw-claude-code:local
     ```

   - **手动构建**：在仓库根目录执行下面的命令，需要访问 Docker Hub 和 Debian 软件源。本地已有的镜像不会被拉取覆盖。后三条命令供维护者推送到 Hub，`make publish-claude-code` 推送多架构镜像。

     ```sh
     docker build -t aisw-claude-code:local deploy/agent/claude-code

     docker tag aisw-claude-code:local dongmu101/aisw-claude-code:latest
     docker push dongmu101/aisw-claude-code:latest

     docker buildx build --platform linux/amd64 \
       -t dongmu101/aisw-claude-code:latest --push \
       deploy/agent/claude-code
     ```

Dockerfile 用 BuildKit 缓存挂载保存 apt 的索引和已下载的包，重新构建时只下载有变化的部分。需要 Docker 23 及以上版本，或启用了 BuildKit 的 Docker。Debian 软件源慢时，可加 `--build-arg APT_MIRROR=mirrors.aliyun.com` 换成镜像站，`make publish-claude-code` 和 `make release` 则传 `APT_MIRROR=mirrors.aliyun.com`。

3. 在本地设置页选择 **DeepSeek + Claude Code Agent**，运行模式选 **Docker**，输入模型名和 Key。也可在 Agent 的 YAML 中合并如下声明，将 `api_key` 替换为真实 Key。

```yaml
runtimes:
  - id: deepseek-agent
    kind: claude_code_agent
    models: [deepseek-flash]
    model_aliases:
      deepseek-flash: 7x-ops-Flash
    api_key: sk-xxxxxxxxxxxx
    base_url: https://api.deepseek.com/anthropic
    agent_max_turns: 64
    request_timeout: 30m
```

配置与备份文件包含明文 Key，请将权限设为 `0600`。

`base_url` 和 `agent_image` 使用默认值，`agent_image` 省略即为 `aisw-claude-code:local`。示例把 `agent_max_turns` 从默认的 12 调到 64。它限制单次 CLI 任务中主会话的 Claude Code 回合数，可设为 1–64。子代理的回合另计，直连请求不受此项影响。回合数调高后，默认的 5 分钟往往不够，因此同时设置 [`request_timeout`](#请求时限)。文档转换限制见[附件可选配置](#附件可选配置)。

### 请求时限

`request_timeout` 限制一次请求从开始到结束的总时长，默认 `5m`，最长 `30m`（隧道对单个请求的上限）。写成 `20m`、`90s` 这样的时长，与 `agent_max_turns` 同级。超出范围时 Agent 拒绝加载配置。修改后[热重载](../README.md#运行时热重载)即可生效。

- 两种运行模式的 CLI 任务和直连请求都受它限制。CLI 任务的时长包含所有回合、工具运行、子代理和[等待上游](#上游限流与过载)的时间。协作房间的回合固定为 30 分钟。
- 上游响应中途 60 秒没有数据，或容器启动后 60 秒没有发出首次请求时，任务提前结束。Docker 任务运行工具和等待限流期间不计入这 60 秒，因此可以执行耗时较长的编译和测试。
- 任务运行期间一直占用一个并发名额，Docker 模式还占用一个容器。调大时限前请确认节点内存足够。
- 建议长任务使用 `stream: true`。工具运行时流中没有数据，Gateway 前的反向代理要允许足够长的静默，[Nginx 示例](../../../deploy/nginx.example.conf)的 API 站点为 3600 秒。
- Studio 另有限制：对话单次回复 15 分钟，工作流的模型节点 5 分钟。

### 思考强度

CLI 任务按 Chat 的 `reasoning_effort` 或 Responses 的 `reasoning.effort` 设置 Claude Code 的思考强度，由 CLI 写入上游请求的 `output_config.effort`。`low`、`medium`、`high`、`xhigh`、`max` 原样使用，`minimal` 按 `low`，`ultra` 按 `max`。没给档位或传 `none` 时沿用 CLI 默认值，`none` 不会关闭思考。

Agent 通过环境变量 `CLAUDE_CODE_EFFORT_LEVEL` 传递，不识别它的旧版 CLI 会忽略。上游是否支持各档位由提供方决定。`deepseek.thinking: disabled` 优先，会移除思考强度。

#### 带调用方工具时的思考强度与输出上限

调用方自带工具的 Chat、Responses 等请求由 Agent 直连上游。`base_url` 为 DeepSeek 官方地址 `https://api.deepseek.com/anthropic` 时：

| 调用方设置 | 发给 DeepSeek |
| --- | --- |
| 思考强度 | 写入 `output_config.effort`，档位对应关系与 CLI 任务相同。DeepSeek 不读取 `thinking.budget_tokens` |
| 只给思考预算（Gemini 接口的 `thinkingBudget`） | 换算成预算不低于它的最低档位，最高 `xhigh` |
| 思考强度 `none` | 关闭思考 |
| 没给思考强度 | 不写入，由 DeepSeek 决定，目前默认开启思考，强度为 `high` |
| 没给输出上限 | `max_tokens` 为 65536，思考强度为 `max` 时为 131072 |
| `max_tokens` 或 `max_output_tokens` | 原样使用 |

DeepSeek 的 `max_tokens` 包含思考。上限过小时，思考可能用完额度，返回空内容或不完整的工具调用，结束原因为 `length`。需要控制单次费用或耗时，请显式设置上限。较长的输出仍受[请求时限](#请求时限)约束，超时按错误结束。

其他上游不做这些调整，因为它们的输出上限可能更小，或不接受 `output_config.effort`。没给输出上限时从 4096 起，建议调用方显式设置。原生 `/v1/messages` 始终使用请求中的 `max_tokens` 和 `output_config`。

### Docker 健康检查

每个 Docker 运行时的启动探测、健康检查和模型发现共用一份内存记录。常规检查用 `docker image inspect` 确认 Docker 可达并读取本地镜像 ID。首次检查、镜像 ID 变化或距离上次验证成功已满一小时，才按该 ID 启动临时容器执行 `claude --version`。相同镜像的并发检查共用验证结果。实际推理仍使用独立容器。

镜像检查失败时，运行时返回探测错误，等待 30 秒后再检查，连续失败时等待时间翻倍，最长 5 分钟。若只有容器验证失败，退避期间仍检查镜像 ID，发现新 ID 后立即验证。调用方取消不会记录为探测失败。镜像自动更新在切换标签前仍会独立验证新镜像。

### Claude Code 自动更新

`agent_image` 为默认的 `aisw-claude-code:local` 时，Agent 在运行时启动时检查一次，之后每 24 小时检查一次：向 npm 查询 `@anthropic-ai/claude-code` 的 `latest` 版本，镜像里不是这个版本时在后台更新。检查或构建失败时，一小时后重试，原镜像继续使用。

- 镜像缺失时先按上文自动拉取，再检查版本。Hub 镜像不带版本标签，首次检查会在其上叠加一次安装。
- 首次更新时，把手动构建或拉取的镜像标记为 `aisw-claude-code:base`。每次更新都在 `:base` 上叠加一层 `npm install`，层数不随版本累积，镜像中 profile、project 的内容保持不变。
- 新镜像带标签 `ai.aiserveweave.claude-code.version`，通过隔离容器中的 `claude --version` 检查后才移动 `:local` 标签。之后的新请求使用新版，运行中的容器不受影响。旧镜像仍被容器占用时会保留，可用 `docker image prune` 清理。
- 重新手动构建 `:local`（例如修改了 profile）后，下次检查会把它作为新的 `:base`。
- 构建时 Agent 主机需要能访问 npm registry。Agent 环境中设置了 `HTTP_PROXY`、`HTTPS_PROXY`、`NO_PROXY` 时，会以 Docker 预定义构建参数传入，不写入镜像历史。
- 新版本不经回归测试就会生效。需要固定版本时，用其他镜像名构建并设置 `agent_image`，Agent 只在缺失时拉取自定义镜像，不更新它。宿主机模式不受影响。

日志中的 `pulling Claude Code image`、`Claude Code image pulled` 和 `Claude Code image pull failed` 记录拉取，`updating Claude Code image`、`Claude Code image updated` 和 `Claude Code image build failed` 分别记录开始、完成和失败。失败时附带构建输出的末尾部分。

运行时只接受本地声明。自定义上游需支持 HTTPS、Bearer 认证、Anthropic Messages 的工具调用和用量字段。Agent 在根地址后追加 `/v1/messages`，不跟随重定向。Docker 模式探测只验证本机镜像、CLI 与配置，不验证 Key 余额或模型可用性。

4. 用控制面签发的 Gateway 调用凭据测试。未启用 Gateway 路由表时，上例在 `/v1/models` 中显示 `7x-ops-Flash`，请求和回复也使用这个名称。

```sh
curl "$GATEWAY_URL/v1/chat/completions" \
  -H "Authorization: Bearer $GATEWAY_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"7x-ops-Flash","messages":[{"role":"user","content":"调用 workspace-check 技能检查示例工作区。"}]}'
```

## 模型自我介绍

询问“你的模型 ID 是什么”时，Agent 提示模型只用一句话介绍本次请求选中的公开 ID。例如选择 `7x-ops-Flash` 时，建议回复“当前会话的模型 ID 是 **7x-ops-Flash**。”同一上游有多个别名时，提示词只使用本次选中的名称。

普通 Chat 和 Responses 在 CLI 提示词中加入这条说明。原生 Messages、调用方工具等直连请求配置了 `model_aliases` 或 Gateway 改写模型名时，在原有 `system` 文本或内容块后追加说明，保留原始内容和缓存标记。

公开 ID 仅用于标识服务对外发布的模型。别名不改变实际推理模型。提示词引导模型省略实现细节，回复仍由模型生成，无法保证固定措辞或隐藏所有上游信息。

当 Gateway 再次映射别名时，客户端选中的 ID 优先于 Agent 的本地别名。Gateway 通过隧道的 `public_model` 单独传递它，推理仍使用原有路由。包含换行等不安全字符的公开名称不会插入提示词。模型生成的正文、用户引用和工具参数不做字符串替换。

### 思考内容与响应头

`claude_code_agent` 的 Chat、Responses 和原生 Messages 不返回上游的 `reasoning_content`、思考块或签名增量。Messages 保留可见内容块的相对顺序，索引从 0 连续编号，跳过未知事件，过滤已知的上游模型和提供方元数据。上游 HTTP 响应头（包括请求 ID 和限流信息）不透传，只有限流时的 `Retry-After` 秒数会用于[计算等待时间](#上游限流与过载)。排查请求时使用 Gateway 的请求 ID。

如果上游要求工具续接时回传签名思考块，调用方无法从过滤后的响应重建这些块。DeepSeek 官方端点可显式开启 [原生 Messages 私有工具续接](../../../docs/claude-agent-usage.md)，由同一运行时短暂保留并按会话匹配。可通过 [deepseek.cache](../../../docs/claude-agent-usage.md#提高前缀复用率) 单独启用前缀诊断与各项优化。上线前请用目标上游验证开启思考后的多轮工具调用。

## 工具错误恢复

Docker 工作区任务和声明了可用工具的直连请求默认加入固定的错误恢复提示。直连请求包括 Chat、Responses 和原生 Messages，无需模型别名。原有系统提示、工具定义和缓存标记保留。宿主机禁用工具的普通 CLI 请求、未提供工具、禁用工具选择和带有效 `safeguards` 的直连请求不添加恢复提示。

- 调用方允许时，安全的只读工具临时不可用，使用相同参数再试一次。再次失败后停止重复调用。
- 写操作超时先核对状态，结果不明时不重复写入。编辑冲突先重新读取最新文件，保留他人的更改。
- 根据报错调整做法，修复后在允许时重跑失败的检查。权限不足或无可行方案时报告阻塞，遵守调用方规定的输出格式。

这些提示影响模型选择下一步。Agent 不会因此重放 HTTP 请求、代替调用方执行工具或提高回合上限。调用方仍应对写操作做幂等控制并限制执行次数。首次升级会改变相关请求的提示前缀，可能影响缓存命中和输入量。

## 复杂代码修改

在与[工具错误恢复](#工具错误恢复)相同的请求范围内，Agent 追加一段固定的编程指导，仅针对复杂代码修改。模型应先检查接口、调用方和测试，简短规划后每轮完成一个可验证的步骤。检查所有实现和备用路径是否满足兼容性、原子性、幂等性等任务要求。通过公开接口覆盖失败与边界情况，保留已有断言，执行相关回归并说明未验证的部分。

这段提示与错误恢复指导共用稳定的系统前缀，不根据历史内容切换。它会增加工具请求的输入量，不改变思考设置、输出预算、工具权限或回合上限。提示不能保证避免 token 耗尽。部署后可用[跨文件修改验收](../../../docs/acceptance/claude-code-agent-refactor-2026-12-18/README.md)复测。

## 接口和工具执行位置

| 请求 | 执行位置 | 调用方收到的内容 |
| --- | --- | --- |
| 宿主机模式的 Chat Completions 或 Responses，使用文本、内联图片或文档 | 本机 Claude Code，禁用本机工具 | 主会话公开文本，支持流式返回，计量取自上游 |
| Docker 模式的 Chat Completions 或 Responses，使用文本、内联图片或文档 | 临时容器里的 Claude Code，可调用预置工具和技能 | 返回主会话每轮的公开文本，含工具调用前的说明，轮次之间以空行分隔。`stream: true` 逐段返回，普通请求一次返回同一份文本 |
| 请求声明 `tools`、指定 `tool_choice: "none"` 或历史含工具调用、结果 | Agent 直连上游，调用方执行自己的工具 | Chat 返回 `tool_calls`，Responses 返回 `function_call`。流式参数按调用序号拼接 |
| `/v1/messages` | Agent 原生转发，调用方执行 `tool_use` | 保留可见内容块顺序、工具 ID 及用量。按 `stream` 返回 SSE 或聚合后的 JSON |
| Chat 或 Responses 使用远程图片 URL | Agent 转发给上游解析 URL | 不启动容器，Agent 不下载远程图片 |

容器使用 Claude Code 的 `stream-json` 和 `--include-partial-messages`。文本增量按 CLI 到达的粒度转发，一条 SSE 可以包含多个 token。工具参数、执行记录、思考和 Hooks 输出不作为容器文本增量转发。任务成功后汇总用量，不重复发送最终文本。CLI 未产生增量时，回退为最终结果文本。runner 拒绝非 JSON 输出行和超过 32 MiB 的单行。

调用方工具与本地工作区互斥。即使外部函数取名 `Bash`，Agent 也不会把参数交给容器。下一轮需带上原调用和匹配的结果。Chat 使用 `role: "tool"` 和 `tool_call_id`，Responses 使用 `function_call_output` 和 `call_id`，Messages 使用用户消息中的 `tool_result` 和 `tool_use_id`。原生 Messages 每轮传入完整历史，无需 Redis 会话。上游必须支持 Messages SSE。API 版未声明 `count_tokens`。

### 上下文超长与压缩

Agent 不截断历史，也不调用摘要模型。压缩由 Claude Code 执行：

- **Docker 与宿主机 CLI 任务**：上游返回 400、413 或 422 时，Agent 把状态码和原始错误文档交给本轮 CLI，不再立即中止任务。CLI 可以在任务内主动压缩，也可以在上游报告超长后压缩并重试。压缩请求同样经过 Agent 并计入用量。Docker 模式不按次数限制上游调用，宿主机模式计入单次任务 `agent_max_turns + 4` 次的上游调用上限。CLI 最终仍失败时，调用方收到 400 `invalid_config`，不再是 502，Gateway 不会换节点重试。只有一条消息的请求无法压缩，宿主机模式的每个请求都属于这种情况，此时应由调用方缩短历史或附件。
  - 使用 DeepSeek 官方地址时，Agent 按 [DeepSeek 的 Claude Code 指南](https://api-docs.deepseek.com/quick_start/agent_integrations/claude_code)声明 1M 上下文，约在 75 万 token 时压缩（`CLAUDE_CODE_AUTO_COMPACT_WINDOW=786432`）。CLI 自身的压缩点约为 97 万，摘要请求可能放不下，被上游拒绝后 CLI 会丢弃最早的消息，其中包括任务本身。
  - 其他上游的窗口由 CLI 判断。Claude Code 2.1.323 起把不认识的模型按 1M 处理，此前为 200K。上游实际窗口更小时，只能在它报告超长后压缩。
- **原生 `/v1/messages`**：上游报告输入超出上下文窗口时，Agent 返回固定的 Anthropic 错误 `prompt is too long`（能识别到时附带 `N tokens > M maximum`），状态码与上游一致，经 Gateway 原样返回。Claude Code 客户端据此压缩对话后重试。不透传上游原文和响应头。其他 400、422 仍返回通用的 `invalid_request_error`。
- 带调用方工具的 Chat 和 Responses 行为不变。

2026-12-18 用 Claude Code 2.1.351 对回环模拟上游实测：Anthropic 的 `prompt is too long` 和 OpenAI 风格的 `maximum context length` 都能触发 CLI 压缩。本机 node 运行容器 runner 时，任务在一次工具调用后遇到超长，压缩后重试成功。同日在本机 Docker 中，用自动更新后的 2.1.352 镜像复验了这一流程。没有用真实 DeepSeek 超长请求验证。

### 上游限流与过载

| 上游状态码 | 调用方收到 | Gateway 的处理 |
| --- | --- | --- |
| 429 | 429。上游给出 `Retry-After` 秒数时一并返回 | 改用其他候选，并暂停向该节点的这个模型派发。时长取 `Retry-After`，没有时用 `-rate-limit-cooldown`（默认 30 秒）。不计入熔断 |
| 503、529 | 502 | 改用其他候选，计入熔断 |
| 402、其他 5xx | 502 | 不换候选，计入熔断 |

- 没有其他候选时，暂停期间对该模型的请求由 Gateway 直接返回 429，不再到达上游。上游的限流很短且不带 `Retry-After` 时，可调低 `-rate-limit-cooldown`。
- 上表针对直连请求和 CLI 任务的首次上游调用，此时还没有产生用量，可以换节点。
- Docker 任务中途收到 429、503 或 529 时，Agent 等待后重发同一次调用，已完成的工作保留。等待时间取 `Retry-After`，没有时从 2 秒起逐次加倍，最长约 1 分钟。单次调用累计等待超过 5 分钟，或会超过[请求时限](#请求时限)时，任务失败并返回上表的状态码。已产生用量的任务不换节点重跑，避免重复计费。协作房间的回合从首次调用起就会等待，仍失败时由用户重试。
- 等待时 Agent 日志出现 `Claude Code Agent upstream is busy, waiting`，带上运行时、状态码和等待时长。被拒绝的调用不计用量。
- 已开始返回内容的响应中途出错时不重试。宿主机 CLI 任务中途被限流时仍直接失败。
- 上游的错误正文不返回给调用方。暂停派发时，Gateway 日志会出现 `candidate rate limited; cooling down until its quota resets`，并带上节点、运行时和时长。

**服务端安全检查**默认关闭。先升级 Gateway，再升级 Agent。确认目标上游和该运行时的所有模型均接受 `dangerous_tool_use` 并返回 `safeguard_results` 后，在 `agent.yaml` 对应的 `kind: claude_code_agent` 条目中加入 `supports_safeguards: true`，与 `models` 同级。重新加载运行时后，在模型详情确认 `anthropic_messages_safeguards` 已上报。更换上游需重新确认支持情况。不同模型支持情况不同时，请拆分运行时。

非空策略随原始历史、系统提示、工具及协议选择发送至配置的 API 上游，`classifier_context` 可能包含客户端的本地路径。此时不转换附件、不追加别名身份提示，仅按路由映射上游模型并请求 SSE。Agent 透传上游实际返回的判定，不生成判定。未开启时拒绝非空策略，`null` 和 `[]` 按未启用处理。

例如通过原生 Messages 请求调用方工具。请使用带租户和密钥身份的 Gateway 凭据。

```sh
curl -N "$GATEWAY_URL/v1/messages" \
  -H "Authorization: Bearer $GATEWAY_KEY" -H "Content-Type: application/json" \
  -H "anthropic-version: 2023-06-01" \
  -d '{"model":"7x-ops-Flash","stream":true,"max_tokens":512,"messages":[{"role":"user","content":"查询订单 42"}],"tools":[{"name":"lookup_order","input_schema":{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}}]}'
```

## 图片与文档

- Chat 的用户消息示例见下方。Responses 使用 `input_image.image_url` 和 `input_file.file_data`。内联数据使用带 MIME 类型的 base64 data URL。图片支持 PNG、JPEG、GIF、WebP。请选用具备视觉能力的上游模型。
- 文本按 UTF-8 读取。**PDF 和 Office 默认由 Agent 内置解析，不需安装转换软件。** PDF 提取文字并生成页图，扫描件依赖视觉模型。Word、Excel 和 PowerPoint 提供正文、单元格或幻灯片文字，DOCX、PPTX 还会提取支持的内嵌图片。需要 Office 打印版式时可选配 LibreOffice。见[内置文档解析](../attachments/README.md#内置文档解析)。文件转换槽默认 1，与推理并发独立。
- 原生 Messages 可传 `image`、`document` 块。默认 `api.deepseek.com` 的 base64 文档也使用上述转换器，包括工具结果中的文档。其他上游收到原生文档块。上游具体支持的格式、工具选择、协议头和限额以供应商为准。
- Chat 和 Responses 的文件输入仅接受内联数据。Agent 不打开用户提交的宿主机文件路径。单个转换文件默认上限 20 MiB，默认最多 30 页。上游请求总量限制为 32 MiB，还受 Gateway、隧道及模型上下文限制。

```json
{"model":"7x-ops-Flash","stream":true,"messages":[{"role":"user","content":[{"type":"text","text":"读取附件并复述内容"},{"type":"file","file":{"filename":"sample.txt","file_data":"data:text/plain;base64,SGVsbG8="}}]}]}
```

### 附件可选配置

PDF 和 Office 解析默认启用。只有需要调整限制时，才需要在 Agent 的 `agent.yaml` 中添加 `attachments`。它与 `runtimes` **同级**，整台 Agent 共用一份。已有该段时直接修改对应字段，保存后重启 Agent。

下例把同时转换的附件数从 1 提高到 2，其余三项沿用默认值。只改并发时可以省略其余三项。

```yaml
attachments:
  max_file_bytes: 20971520
  max_document_pages: 30
  max_concurrent: 2
  timeout: 180s
```

| 字段 | 默认值 | 取值和作用 |
| --- | --- | --- |
| `max_file_bytes` | `20971520`（20 MiB） | 单个文档解码后的字节数上限，可设为 1–33554432（32 MiB） |
| `max_document_pages` | `30` | 可设为 1–100。PDF 按页、演示文稿按幻灯片、工作簿按工作表计数，Word 按分页标记估算。内嵌图片数量也受此限制 |
| `max_concurrent` | `1` | 同时执行的附件转换任务数，可设为 1–32。名额占满时返回 `backpressure`，不排队 |
| `timeout` | `180s` | 单次附件转换的超时时间，须大于 0 且不超过 1 小时，例如 `90s` 或 `5m` |

`attachments.max_concurrent` 只控制附件转换。每个 `claude_code_agent` 运行时的推理并发仍默认为 **8**。纯文本和无需转换的原生 PDF 不占转换名额。外部转换程序的可选路径见[附件配置说明](../attachments/README.md#agent-本地配置)。

## 模型别名

`claude_code_agent` 支持将一个上游模型发布为多个名称。在 `model_aliases` 中，每个上游 ID 只写一次。单个别名可继续写成字符串，多个别名写成 YAML 列表。同一运行时的不同上游可以分别使用字符串和列表。

```yaml
runtimes:
  - id: claude
    kind: claude_code_agent
    agent_mode: native
    api_key: "REPLACE_WITH_YOUR_KEY"
    models: [deepseek-flash]
    model_aliases:
      deepseek-flash:
        - claude-opus-5-5
        - claude-sonnet-5-5
```

以上两个名称都是 `deepseek-flash` 的公开别名。它们使用同一个上游、API Key 和运行时并发额度。Agent 按本次请求选中的名称返回模型 ID 并生成自我介绍提示，调用 Claude Code 和上游时使用真实 ID。别名不会改变模型能力。

- **单个名称**可写为 `deepseek-flash: 7x-ops-Flash`。未指定别名时发布 `<上游 ID>-agent`。指定别名后只发布列出的名称。如需保留原来的默认名称，也要把它写入列表。
- **校验**要求上游 ID 已列在 `models` 中，且能忽略大小写唯一匹配。公开名称保留大小写，同一运行时内不能重复，包括与其他模型默认名称冲突。列表不能为空，名称必须是非空字符串，不能含空格或使用保留名 `default`。展开后每个运行时最多发布 256 个名称。
- **配置与升级**只需更新 Agent。旧版 Agent 无法解析列表，请先升级再修改 YAML。设置页保存时会保留仍在模型列表中的全部别名。修改配置文件后可发送 `SIGHUP` 热重载运行时。
- **Gateway 路由**未启用路由表时，用有权限的调用凭据查询 `/v1/models` 即可核对两个名称。启用路由表时，在 Console 的「模型路由」为每个名称分别配置对应的「运行时模型」。若希望客户端看到同名 ID，将「模型别名」也设为对应名称。按最终对外名称检查授权和价格。

## Docker 模式的工具、技能和记忆

示例镜像的内容位于 [deploy/agent/claude-code](../../../deploy/agent/claude-code)。按需调整并重新构建镜像。所有能调用该运行时的用户均可能读到镜像内的文件，模型上下文会发送至上游。**不要复制个人配置目录、登录、私钥、生产代码或其他用户的记忆。**

| 镜像构建目录 | 用途 |
| --- | --- |
| `project/` | 每次复制到临时工作区，含项目说明 `CLAUDE.md`，说明运行环境、任务拆分、子代理和验证方式 |
| `profile/skills/<名称>/SKILL.md` | Claude Code 的用户级技能：`verify-code` 先运行验证再作答，`deliver-patch` 以 `git diff` 补丁交付修改，`workspace-check` 检查安装 |
| `profile/settings.json` | 管理员提供的可信 Hooks，示例为 SessionStart |
| `profile/memory/MEMORY.md` | 预置 Memory。CLI 开启自动记忆，运行中的写入只在本次容器内有效 |

- 允许 `Read`、`Glob`、`Grep`、`Edit`、`Write`、`Bash`、`Skill`，以及子代理 `Agent` 和任务清单 `TaskCreate`、`TaskGet`、`TaskList`、`TaskUpdate`。旧版 CLI 的同类工具名为 `Task` 和 `TodoWrite`，也一并放行。容器只使用预置工具，不启用外部 MCP。容器内允许执行命令。每请求创建新的工作区，结束后清理，不修改宿主机项目、不跨请求共享写入。需要保留改动时，请让模型在最终答复中给出补丁。
- 子代理在同一容器内运行，可以并行启动，输出不转发给调用方，结果交回主会话汇总。子代理的上游调用同样经 Agent 中继并计入用量，按到达顺序逐个转发。Agent 不按次数截断上游调用，单次任务由主会话回合数和请求时限约束。2026-12-18 用模拟上游实测：Claude Code 2.1.352 下主会话并行启动 5 个子代理，每个在容器内运行 `go test`，共 18 次上游调用，结果全部回到主会话。
- 示例镜像预装 Go（与仓库相同的主版本）、gcc/g++/make、Python 3、git、jq、ripgrep、sqlite3 等，只能使用标准库和镜像内已有的依赖。Go 设置了 `GOPROXY=off` 和 `GOTOOLCHAIN=local`，需要下载模块时会立即报错，不会等待网络超时。已有部署需要按[构建步骤](#docker-模式默认)重新构建 `:local`，自动更新只叠加新版 Claude Code，不会加入这些工具链。
- 容器使用非 root 用户、只读根文件系统、512 MiB 可执行临时目录（编译产物和测试二进制需要执行）、2 CPU、1536 MiB 内存、128 个进程上限。没有宿主机挂载、Docker 套接字或外部网络。Agent 从宿主机的 `/etc/localtime` 链接或 `/etc/timezone` 识别时区，通过 `TZ` 传入合法时区名。无法识别时沿用容器系统时区。不会从请求或 SSH 会话读取时区。容器内 HTTP 请求通过标准输入输出中继，只有 Agent 负责添加真实 Key、固定目标模型和访问上游。
- 每个运行时默认 **8 个并发请求**，所有接口共享，另受整机准入与资源限制。每次请求默认 5 分钟，可用 [`request_timeout`](#请求时限) 调到最长 30 分钟。主会话回合数可设 1–64。使用子代理的长任务耗时更长。容器模式沿用[其他 CLI 的文本和采样限制](README.md)，`max_tokens` 仅作提示。直连模式会把输出上限交给上游，没给时见[默认值](#带调用方工具时的思考强度与输出上限)。
- 成功请求汇总多次上游 Messages 响应的用量，包含上游报告的缓存明细。失败或取消前的请求仍可能产生上游费用。请为本运行时单独设定供应商预算。

## 协作房间成员

Docker 模式可承载[协作房间](../../../docs/agent-collaboration.md)的成员，默认关闭。在运行时条目中设置 `agent_collab: true`，并使用含 `/workspace` 目录的镜像。`agent_max_workspaces`、`agent_workspace_mb` 限制工作区的数量和大小，见[配置表](../../../docs/agent-collaboration.md#配置)。

与上文普通请求的区别：

- 工作区跨回合保留。每个成员使用一个 Docker 卷，挂在 `/workspace`：`repo/` 为代码，`inbox/` 为收到的文件。镜像 `project/` 目录不会复制进去，用户级技能、Hooks 和预置 Memory 照常可用。
- 启用一个容器内的 stdio MCP 服务，提供 `send`、`add_task`、`take`、`handoff`、`done`、`drop`、`attach`、`ask_human`。仍不接入外部 MCP。
- 单回合最长 30 分钟，主会话至多 200 次模型调用，不受 `agent_max_turns` 和 `request_timeout` 约束。与其他请求共用并发名额。
- 容器与卷带标签 `ai.aiserveweave.collab`，Agent 只删除带该标签且房间已删除的卷。离线期间错过的清理会在重新连接后补上，已删除的房间最多等待节点 30 天，之后需手动清理：

  ```bash
  docker volume ls --filter label=ai.aiserveweave.collab
  ```

## 验证

安装本机 Claude Code CLI 后，可用模拟 HTTPS 上游验证宿主机模式的探测、模型上报、流式回复、附件、工具和取消。测试不读取真实 DeepSeek 凭据。

```sh
AISW_NATIVE_CLAUDE_TEST=1 go test -count=1 ./service/aiServeWeaveAgent/cliagent ./service/aiServeWeaveGateway/e2e -run 'TestNative(Claude)?Agent'
```

构建示例镜像后，在仓库根目录执行以下测试。第一条使用模拟上游，不消耗真实额度。第二条在 macOS 或 Linux 使用临时 `AISW_DEEPSEEK_KEY` 访问真实 DeepSeek，产生费用。测试启动本地 Gateway 和 mTLS 隧道，核对 Bash 生成的随机 UUID 与最后答复。

```sh
AISW_CLAUDE_AGENT_TEST=1 go test -count=1 ./service/aiServeWeaveAgent/cliagent ./service/aiServeWeaveGateway/e2e -run 'TestAgent|TestClaudeAgent'
AISW_DEEPSEEK_LIVE=1 go test -count=1 ./service/aiServeWeaveGateway/e2e -run TestLiveClaudeCodeAgentThroughTunnel -v
```
