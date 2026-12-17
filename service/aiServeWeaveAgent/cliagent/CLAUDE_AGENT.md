# DeepSeek 与 Claude Code Agent

`claude_code_agent` 使用本机配置的 API Key。普通 Chat 和 Responses 请求默认在 Docker 容器中运行 Claude Code。已在服务器安装 Claude Code CLI 的节点可选 `agent_mode: native`，直接使用宿主机 CLI。自定义工具请求和原生 Messages 由 Agent 直接向同一上游发起单轮请求，工具留给调用方执行。订阅登录使用独立的 `kind: claude`。

容器启动 Claude CLI 时设置 VS Code 标识（`terminal.type=vscode`、`app.entrypoint=claude-vscode`），遥测仍关闭。直连上游的请求不受影响。

## 启用

### 宿主机模式

使用支持 `agent_mode` 的 Agent，在本地设置页选择 **DeepSeek + Claude Code Agent**，运行模式选 **宿主机 CLI**。也可以在 `agent.yaml` 中修改原有的同 ID 条目。使用白名单时，在现有 `gateway.allowed_runtimes` 中加入 `deepseek-agent`，保留原有 ID。更改白名单后重启 Agent。

**以下示例要求服务账户已有 DeepSeek API 凭据。** 如果只有 Claude 订阅登录，或 Key 只在 SSH 终端中可用，请把 DeepSeek API Key 单独保存为服务账户可读的 `0600` 文件，在下方 `agent_mode` 同级添加 `api_key_file: /var/lib/7x-agent/deepseek.key`（Ubuntu 示例）。文件里只写 Key。

```yaml
runtimes:
  - id: deepseek-agent
    kind: claude_code_agent
    agent_mode: native
    models: [deepseek-flash]
    model_aliases:
      deepseek-flash: 7x-ops-Flash
```

- Agent 以服务账户查找 PATH 和 `$HOME/.local/bin` 中的 `claude`，通过 `claude --version` 探测后上报声明的模型。无需 Docker、镜像或 Claude 订阅。宿主机模式忽略旧的 `agent_image`，不自动切换运行模式。
- 已配置的 `api_key_file`、`api_key`、`api_key_env` 仍按此顺序优先使用。要复用 CLI 凭据，请删除这三项。Agent 先检查服务进程环境，再检查服务账户 `~/.claude/settings.json` 中的 `env`（设置了绝对路径 `CLAUDE_CONFIG_DIR` 时在该目录查找）。同一来源须同时包含 `ANTHROPIC_BASE_URL=https://api.deepseek.com/anthropic` 和 `ANTHROPIC_AUTH_TOKEN` 或 `ANTHROPIC_API_KEY`，优先使用前者。其他上游需显式配置自己的 Key。不会读取订阅令牌、项目配置或执行凭据脚本。
- 通过 `install.sh` 安装的 Linux 服务不会继承 SSH 终端的临时变量。使用服务账户的 Claude 设置文件可以同时供升级校验和后台服务读取。以 root 运行时默认读取 `/root/.claude/settings.json`。修改文件后重新加载运行时，修改环境变量或服务已启动失败时[重启服务](../../../deploy/agent/README.md)。
- 每次请求使用临时 HOME 和工作目录，禁用本机 Bash、文件工具、Skills、用户 Hooks、MCP 及会话持久化。CLI 通过带临时令牌的本机回环接口调用 Agent，只有 Agent 持有真实上游 Key 并按上游响应统计用量。进程仍有服务账户的系统权限，建议使用非 root 专用账户。需要在工作区执行工具时使用 Docker 模式。
- 检查 `deepseek-agent` 的状态和模型数。上例预期 `healthy`、`model_count: 1`。若日志提示 native 探测失败，检查服务账户能否执行 `claude --version`。若提示 Docker 探测失败，请确认运行版本和 `agent_mode` 是否生效。探测不发送付费请求。

### Docker 模式（默认）

1. 在部署 Agent 的主机上准备可运行 Linux 容器的 Docker，确保 **Agent 服务账户**能访问本机 Docker 引擎。Docker 管理权限很高，建议用专用节点或独立的 rootless 引擎。运行时不自动安装 Docker 或拉取镜像。
2. 在仓库根目录构建[示例镜像](../../../deploy/agent/claude-code/Dockerfile)。镜像基于 Node.js 24，固定 Claude Code 2.1.346。

```sh
docker build -t aisw-claude-code:local deploy/agent/claude-code
```

3. 在本地设置页选择 **DeepSeek + Claude Code Agent**，运行模式选 **Docker**，输入模型名和 Key。也可在 Agent 的 YAML 中合并如下声明，将 `api_key` 替换为真实 Key。使用运行时白名单时把 `deepseek-agent` 加入现有的 `gateway.allowed_runtimes`。

```yaml
runtimes:
  - id: deepseek-agent
    kind: claude_code_agent
    models: [deepseek-flash]
    model_aliases:
      deepseek-flash: 7x-ops-Flash
    api_key: sk-xxxxxxxxxxxx
    base_url: https://api.deepseek.com/anthropic
    agent_image: aisw-claude-code:local
    agent_max_turns: 64
```

只需配置一种凭据。读取顺序为 `api_key_file` > `api_key` > `api_key_env`。配置文件路径后，读取失败不会回退。直接填写 `api_key` 时无需为升级脚本设置环境变量，请将 YAML 和备份权限设为 `0600`。使用 `api_key_env: AISW_DEEPSEEK_KEY` 时，升级校验和服务进程都需要该变量。

`base_url` 和 `agent_image` 使用默认值。示例把 `agent_max_turns` 从默认的 12 调到 64。它限制单次 CLI 任务的 Claude Code 回合数，可设为 1–64，直连请求不受此项影响。文档转换限制见[附件可选配置](#附件可选配置)。

运行时只接受本地声明。自定义上游需支持 HTTPS、Bearer 认证、Anthropic Messages 的工具调用和用量字段。Agent 在根地址后追加 `/v1/messages`，不跟随重定向。Docker 模式探测只验证本机镜像、CLI 与配置，不验证 Key 余额或模型可用性。

4. 用控制面签发的 Gateway 调用凭据测试。未启用 Gateway 路由表时，上例在 `/v1/models` 中显示 `7x-ops-Flash`，请求和回复也使用这个名称。

```sh
curl "$GATEWAY_URL/v1/chat/completions" \
  -H "Authorization: Bearer $GATEWAY_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"7x-ops-Flash","messages":[{"role":"user","content":"调用 workspace-check 技能检查示例工作区。"}]}'
```

## 接口和工具执行位置

| 请求 | 执行位置 | 调用方收到的内容 |
| --- | --- | --- |
| 宿主机模式的 Chat Completions 或 Responses，使用文本、内联图片或文档 | 本机 Claude Code，禁用本机工具 | 主会话公开文本，支持流式返回，计量取自上游 |
| Docker 模式的 Chat Completions 或 Responses，使用文本、内联图片或文档 | 临时容器里的 Claude Code，可调用预置工具和技能 | 返回主会话每轮的公开文本，含工具调用前的说明，轮次之间以空行分隔。`stream: true` 逐段返回，普通请求一次返回同一份文本 |
| 请求声明 `tools`、指定 `tool_choice: "none"` 或历史含工具调用、结果 | Agent 直连上游，调用方执行自己的工具 | Chat 返回 `tool_calls`，Responses 返回 `function_call`。流式参数按调用序号拼接 |
| `/v1/messages` | Agent 原生转发，调用方执行 `tool_use` | 保留内容块顺序、工具 ID、扩展字段及用量。按 `stream` 返回 SSE 或聚合后的 JSON |
| Chat 或 Responses 使用远程图片 URL | Agent 转发给上游解析 URL | 不启动容器，Agent 不下载远程图片 |

容器使用 Claude Code 的 `stream-json` 和 `--include-partial-messages`。文本增量按 CLI 到达的粒度转发，一条 SSE 可以包含多个 token。工具参数、执行记录、思考和 Hooks 输出不作为容器文本增量转发。任务成功后汇总用量，不重复发送最终文本。CLI 未产生增量时，回退为最终结果文本。runner 拒绝非 JSON 输出行和超过 32 MiB 的单行。

调用方工具与本地工作区互斥。即使外部函数取名 `Bash`，Agent 也不会把参数交给容器。下一轮需带上原调用和匹配的结果。Chat 使用 `role: "tool"` 和 `tool_call_id`，Responses 使用 `function_call_output` 和 `call_id`，Messages 使用用户消息中的 `tool_result` 和 `tool_use_id`。原生 Messages 每轮传入完整历史，无需 Redis 会话。上游必须支持 Messages SSE。API 版未声明 `count_tokens` 或 `safeguards`。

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

`model_aliases` 是仅适用于 `claude_code_agent` 的可选 YAML 映射。左侧填 `models` 中的上游模型 ID，右侧填要发布的完整名称。Agent 保留别名的大小写，调用 Claude Code 和上游时使用左侧的真实 ID。未指定别名的模型沿用 `<上游 ID>-agent`。每个模型只发布一个名称。设置页保存时保留仍在列表中的模型别名。

- 别名需与同一运行时的其他公开名称（含默认名称）互不重复。未知上游、空名称、含空格或保留名 `default` 会导致配置校验失败。YAML 映射键忽略大小写，不能用别名区分仅大小写不同的上游 ID。
- 如已启用 Gateway 路由表，在 Console 的「模型路由」把「运行时模型」更新为 `7x-ops-Flash`。要保留同名对外 ID，「模型别名」也填 `7x-ops-Flash`。按最终对外名称检查授权和价格。未启用路由表时无需新增路由。

## Docker 模式的工具、技能和记忆

示例镜像的内容位于 [deploy/agent/claude-code](../../../deploy/agent/claude-code)。按需调整并重新构建镜像。所有能调用该运行时的用户均可能读到镜像内的文件，模型上下文会发送至上游。**不要复制个人配置目录、登录、私钥、生产代码或其他用户的记忆。**

| 镜像构建目录 | 用途 |
| --- | --- |
| `project/` | 每次复制到临时工作区，含项目说明 `CLAUDE.md`。需要的编译器和依赖可预装在镜像内 |
| `profile/skills/<名称>/SKILL.md` | Claude Code 的用户级技能，示例为 `workspace-check` |
| `profile/settings.json` | 管理员提供的可信 Hooks，示例为 SessionStart |
| `profile/memory/MEMORY.md` | 预置 Memory。CLI 开启自动记忆，运行中的写入只在本次容器内有效 |

- 允许 `Read`、`Glob`、`Grep`、`Edit`、`Write`、`Bash`、`Skill`。容器只使用预置工具，不启用外部 MCP。容器内允许执行命令。每请求创建新的工作区，结束后清理，不修改宿主机项目、不跨请求共享写入。需要保留改动时，请让模型在最终答复中给出补丁。
- 容器使用非 root 用户、只读根文件系统、512 MiB 临时目录、2 CPU、1536 MiB 内存、128 个进程上限。没有宿主机挂载、Docker 套接字或外部网络。Agent 从宿主机的 `/etc/localtime` 链接或 `/etc/timezone` 识别时区，通过 `TZ` 传入合法时区名。无法识别时沿用容器系统时区。不会从请求或 SSH 会话读取时区。容器内 HTTP 请求通过标准输入输出中继，只有 Agent 负责添加真实 Key、固定目标模型和访问上游。
- 每个运行时默认 **8 个并发请求**，所有接口共享，另受整机准入与资源限制。每次请求默认 5 分钟，空闲 60 秒。容器回合数可设 1–64，Agent 对额外上游调用再留 4 次余量。容器模式沿用[其他 CLI 的文本和采样限制](README.md)，`max_tokens` 仅作提示。直连模式会把输出上限交给上游。
- 成功请求汇总多次上游 Messages 响应的用量，包含上游报告的缓存明细。失败或取消前的请求仍可能产生上游费用。请为本运行时单独设定供应商预算。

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
