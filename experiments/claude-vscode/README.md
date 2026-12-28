# Go 控制 Claude Code 官方 VS Code 扩展

2026-12-28，**独立 Gateway、Agent 和 Claude Code 官方扩展已在 macOS 桌面登录下完成两轮真实模型调用和一次取消。** 真实验证使用独立的 code-server 工作台。另有两工作区的 Docker 离线并发验证。

```text
Go 控制器 ── JSON 行 ── Playwright / 无头 Chromium
                                  │ 工作区页面
                                  ▼
                         OpenVSCode Server
                                  │
                         Claude Code 官方扩展
                                  │ POST /v1/messages
                                  ▼
                       容器内 Go 回环端点
                         ├─ pool / serve → 只访问容器内的模拟回显模型
                         ├─ single / pair → 本地模拟 SSE
                         └─ live → 经宿主机发一次真实请求
```

上图为 Docker 路径。控制器操作官方界面，扩展自行启动随附的 Claude Code 进程。无需自研 VS Code 扩展。`live` 使用已部署的兼容网关。下方 `native` 走官方桌面登录，独立于 Docker 和现有网关配置。两个模式均可能消耗额度。

## 第五阶段 · 真实上游

```text
本机测试客户端 → Gateway /v1/messages → gRPC mTLS → 独立 Agent
  → claude_vscode → 单工作区控制器 → 无头 Chromium → code-server
  → Claude Code 官方扩展 → Claude 官方订阅登录 → Claude Opus 5.6
```

**验收范围**。macOS ARM64、code-server 4.151.0（Code 1.151.0）、官方扩展 2.1.358、Playwright Core 1.63.0。Docker 引擎未运行。使用现有桌面用户的官方登录，`claude auth status --json` 报告 `claude.ai` 和 `firstParty`。SSH 登录状态与桌面会话不同。没有导出登录凭据，也没有使用其他 Agent 的节点证书。未验证 Microsoft 发行的 VS Code Server、Anthropic API Key 模式或 Studio。

测试 Gateway 使用仓库 HTTP 处理器、调度器、真实 gRPC 监听器、测试鉴权器与临时 CA。单独启动当前代码构建的 Agent，禁用自动发现和指标监听，设置页绑定 `127.0.0.1:0`。Gateway、隧道、控制器和 Web 工作台也使用系统分配的回环端口。原有 Agent 的进程号、设置页和指标端口在验证前后保持不变。临时节点和测试证书均已移除。

| 最终复测 | 结果 | 客户端耗时 | 输入 | 缓存读取 | 缓存写入 | 输出 |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| JSON | `42 kiwi` | 2.61 秒 | 2 | 2975 | 386 | 8 |
| SSE | `31 plum`，6 个事件 | 2.14 秒 | 2 | 3096 | 386 | 6 |
| 客户端取消 | 已观察到插件停止，无完整助手回复 | 约 1.00 秒 | — | — | — | — |

- 两条响应都经 UI 和 Stop 钩子原文校验，用量取自主会话记录。输入、缓存读、缓存写、输出分列，未核对订阅扣费或辅助请求。SSE 在校验完成后发出一个文本增量，耗时为整轮时间，不能视为逐 token 延迟。
- 首轮联调中两次模型请求均有结果，第二次因解析器把 `/clear` 计为用户输入而返回 502。修正后离线重放两份记录，再用同一个工作区完成上表两次请求。仅排除本地清空命令及其提示。前后会话 ID 必须不同，每个会话恰好包含一条匹配输入及一条匹配回复。共计四次获得模型回复，另有一次取消。
- 取消在收到 UserPromptSubmit 后触发，经 HTTP 断开、隧道取消、控制器操作插件停止按钮，并确认该按钮消失。不能据此判定 Anthropic 服务端停止计费。取消或其他异常后该测试工作区退出可用目录，不会自动重放。
- 这是限量验证。仅开放 `aisw-vscode-live`，同一时间只运行一项。只允许 [livePrompt](live.go)、[secondPrompt 和 cancelPrompt](native.go) 三条固定探针，每条每次启动只提交一次，要求 `max_tokens: 128`。该值用于校验测试请求，插件 UI 不提供按请求设置输出上限的能力。不要将个人订阅暴露为共享推理服务。

### 复现实机工作台

在已登录 Claude 的 macOS 桌面会话运行。准备独立安装的 [code-server](https://github.com/coder/code-server/releases/tag/v4.151.0)、官方扩展、Node 和 Console 的 Playwright 依赖。测试使用的 macOS ARM64 发行包 SHA-256 为 `8c52d4e66586bd2ba4c5d29ebd013d9a6a6f0e66f4d7ce65f56c9d09aa78cdc5`。下面从仓库根目录启动，工作台就绪后才会创建私有端点文件。

```bash
export AISW_CODE_SERVER=/absolute/path/to/code-server/bin/code-server
export AISW_EXTENSION="$HOME/.vscode-server/extensions/anthropic.claude-code-2.1.358-darwin-arm64"
export AISW_PLAYWRIGHT_CORE="$PWD/service/aiServeWeaveConsole/node_modules/.pnpm/playwright-core@1.63.0/node_modules/playwright-core"
# 若要指定已安装的 Chromium，可将 AISW_CHROMIUM 设为其可执行文件的绝对路径。
stage=$(mktemp -d)
go build -o "$stage/probe" ./experiments/claude-vscode
cp experiments/claude-vscode/{browser.cjs,run-native.sh} "$stage/"
(cd "$stage" && bash run-native.sh)
```

启动器为本次运行创建全新工作区、Web 密码和用户数据目录。使用官方扩展的 `claudeProcessWrapper`，仅对聊天进程加入受限模式和禁用工具的参数。通过 [Claude Code 钩子](https://code.claude.com/docs/en/hooks) 核对提交和结束事件。工作台仅信任本次空目录。

将 `$stage/native-endpoint.json` 中的 `base_url`、`api_key` 和 `model` 分别用于[隔离 Agent 配置](../../service/aiServeWeaveAgent/README.md#claude-code-官方-vs-code-扩展)的同名地址、密钥与单元素 `models` 列表。文件权限为 0600，不能输出到共享日志。不要改在线 Agent 配置。通过独立网关的 `/v1/messages` 先后发送上面两条算术提示，第二条设置 `stream: true`。取消探针放在最后一轮。

控制器限时 15 分钟。Ctrl+C 停止后会删除端点文件和临时 Web 工作区。构建目录及 Claude 默认保存的测试会话记录不随工作台删除。本次验收已单独清理这些产物。

## 复现

需要仓库所用的 Go、Docker（Linux ARM64）、Node、OpenSSL、shasum 和 Console 已安装的 `@playwright/test`（实测 1.63.0）及其 Chromium。缺失时按 [Console](../../service/aiServeWeaveConsole/README.md) 安装依赖，在 Console 目录执行 `pnpm exec playwright install chromium`。没有新增 Go 或 npm 依赖。

在仓库根目录执行。下载的两个发行包合计约 248 MiB，首次运行 Docker 还需要基础镜像。脚本按固定 SHA-256 校验发行包，保留传入的文件以便多次复测。

```bash
assets=$(mktemp -d)
curl -fLsS --retry 3 -C - -o "$assets/server.tar.gz" \
  https://github.com/gitpod-io/openvscode-server/releases/download/openvscode-server-v1.109.5/openvscode-server-v1.109.5-linux-arm64.tar.gz
curl -fLsS --retry 3 -C - -o "$assets/claude.vsix" \
  https://open-vsx.org/api/Anthropic/claude-code/linux-arm64/2.1.358/file/Anthropic.claude-code-2.1.358@linux-arm64.vsix
bash experiments/claude-vscode/run.sh "$assets" single
bash experiments/claude-vscode/run.sh "$assets" pair
```

默认 `single`。每条会话有单独的 Chromium、非 root 容器、连接令牌、空工作区和配置目录。只读挂载发行包、启动脚本和实验二进制。容器使用 `--network none`。宿主 Go 在随机回环端口监听，经 `docker exec -i` 将浏览器连接转到容器内固定的 3000 端口。只信任本次创建的 `/home/ubuntu/work`。脚本退出时删除容器和编译产物。

## 第四阶段 · Agent 运行时与 Gateway 联调

```text
客户端 → Gateway HTTP / SSE → gRPC mTLS → Agent (claude_vscode)
     → 本机实例池 → 无头 Chromium → OpenVSCode Server → Claude Code 官方扩展
     → 容器内离线回显
```

1. 在隔离测试机按上文准备发行包，再按下文用 `serve` 启动实例池。等待两个工作区就绪。保留前台进程。
2. 在同机 [Agent 配置](../../service/aiServeWeaveAgent/README.md#claude-code-官方-vs-code-扩展) 中声明一个 `claude_vscode`，填入启动实例池时生成的本机密钥。复用测试节点的 Gateway、证书和调度配置，重载 Agent。运行时默认关闭，不能通过控制面远程开通。
3. 在客户端将 `GATEWAY_URL` 设为隔离测试网关的根地址，`GATEWAY_KEY` 设为获准访问该模型的测试密钥。请勿把实例池密钥作为客户端凭据。

```bash
curl -fsS "$GATEWAY_URL/v1/models" -H "Authorization: Bearer $GATEWAY_KEY"
curl -fsS "$GATEWAY_URL/v1/chat/completions" \
  -H "Authorization: Bearer $GATEWAY_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"aisw-vscode-echo","messages":[{"role":"user","content":"你好"}]}'
curl -fsSN "$GATEWAY_URL/v1/messages" \
  -H "x-api-key: $GATEWAY_KEY" -H 'anthropic-version: 2023-06-01' \
  -H 'Content-Type: application/json' \
  -d '{"model":"aisw-vscode-echo","max_tokens":128,"stream":true,"messages":[{"role":"user","content":"你好"}]}'
```

预期目录含 `aisw-vscode-echo`，JSON 和拼接后的流式文本均为 `Echo: 你好`。只支持一个 user 文本，不支持系统提示、多轮、图片、工具、推理或采样参数。Agent 默认输出上限 4096。该池只用来验证链路，模拟的 token 数不能作为计费用量。结束时先移除本机声明并重载 Agent，再用 Ctrl+C 关闭实例池。

实例池的 `GET /v1/models` 与 `POST /v1/messages` 使用相同的版本头、本机密钥和回流检查。目录请求不占工作区，也不触发推理。两个工作区忙时仍可探测，全部处于恢复状态时返回 503。Agent 仅接受 `aisw_runtime=claude_vscode` 且唯一模型与本地声明一致的目录。不要把测试模型映射到线上模型名。

**2026-12-28 本机验证**使用测试鉴权器和临时证书，运行真实 Gateway HTTP 处理器、调度器、双向认证的 gRPC 隧道、Agent 适配器以及两个断网工作区。两个入口的 JSON 和 SSE 均通过，覆盖中文、换行、尾部空格、按码点截断和 4096 字节输入。错误客户端密钥返回 401，多条用户消息、超长输出限制和温度参数返回 400。带回流标记时模型从目录消失，仅有该池的两条路由均直接返回 404。另用真实插件验证了从本地 YAML 加载和注册运行时。未接入生产控制面、Studio 或真实 Anthropic 推理。

## 第三阶段 · 常驻实例池与 Messages 接口

```bash
# 自动完成冷启动、热请求、空闲采样和故障恢复，完成后关闭
bash experiments/claude-vscode/run.sh "$assets" pool

# 手动验证。保持前台运行，用 Ctrl+C 停止
export AISW_PROBE_KEY=$(openssl rand -hex 24)
bash experiments/claude-vscode/run.sh "$assets" serve
```

两种模式均为断网实验。每个工作区常驻一个浏览器和 OpenVSCode Server。服务等待两个官方插件面板就绪才监听。第二次使用同一工作区前，在侧边栏发送 `/clear`，要求旧回复消失。模拟上游拒绝携带前一轮历史的请求，控制器要求本轮 Stop 返回新的会话 ID 和对应内容。会话清理不保证磁盘数据删除，也不构成多租户安全边界。

### 本机调用

`serve` 仅绑定 `127.0.0.1:18081`，本机实验密钥至少 16 个可见 ASCII 字符，不含空格。在已设置同一密钥的终端调用。

```bash
curl -N http://127.0.0.1:18081/v1/messages \
  -H "x-api-key: $AISW_PROBE_KEY" \
  -H 'anthropic-version: 2023-06-01' \
  -H 'content-type: application/json' \
  -d '{"model":"aisw-vscode-echo","max_tokens":128,"stream":true,"messages":[{"role":"user","content":"你好"}]}'
```

这是 [Messages 文本流](https://platform.claude.com/docs/en/build-with-claude/streaming) 的子集，唯一模型 `aisw-vscode-echo` 返回 `Echo: 你好`。只接受单条 user 文本或单个 text 块，正文最多 64 KiB，文本 1 至 4096 字节。模拟模型将每个 Unicode 码点计作一个 token，`max_tokens` 范围为 1 至 4096。`X-Probe-Usage: simulated` 和 `X-Probe-Worker` 标明模拟用量与工作区。用量不可用于计费。

- 省略 `stream` 或设为 `false` 返回 JSON。流式响应先从 UI 确认不可变的 `Echo` 前缀，向客户端发送首段后才放行上游剩余内容。回显载荷以 JSON 字符串保护尾部空格，Stop 返回后解码、校验并发送余下文本。通用 Markdown 仍需使用下文的快照语义。
- 无可用实例立即返回 429 和 `Retry-After: 1`。单次操作上限 30 秒。故障发生在响应开始之前返回 503，开始之后发 SSE error。失败或请求中断会淘汰当前驱动并重启独立容器，重建临时目录和浏览器。请求不会自动重放。
- 插件和 `live` 转发器发送 `X-AISW-VSCode-Hop: 1`。模拟上游检查标记，实例池入口对携带该头的请求返回 508。新版 Gateway 会排除所有同类实例，跨服务代理须保留标记。

### 测量口径

`pool` 使用两个工作区。分别预热后保持两条 SSE 在途，确认第三个请求收到 429。随后按 30 组、每组并行一个 JSON 和一个 SSE 请求，核对 HTTP 结果及事件顺序。测量完等待 30 秒，再关闭一个浏览器，让下一请求触发恢复。验证另一工作区仍能返回、旧进程树已退出、新工作区能再次响应。资源测量依赖容器的 cgroup v2、宿主机的 `ps`。容器内存含文件缓存，浏览器进程树 RSS 可能重复计算共享页。CPU 以进程 CPU 时间增量除以采样间隔估算，不含 Docker 引擎和宿主控制器。

### 2026-12-28 实测

以下为一次完整验收，使用本地模拟上游。冷启动从创建容器前开始计时，包含解包、安装、工作区初始化，排除下载和编译。热请求延迟从 HTTP 客户端发起到完整读取并校验结束。

| 项目 | 结果 |
| --- | --- |
| 首次就绪 | 约 14 秒，其中浏览器接入 5.84 秒。此前运行受主机负载影响，冷启动曾达 34 秒。 |
| 并发 2，热请求 60 次 | 30 次 JSON、30 次 SSE，60 次均通过。中位 316 ms，P95 389 ms，最大 395 ms，5.90 请求/秒。 |
| 热请求阶段平均 CPU | 两个容器合计约 0.85 核，两个浏览器进程树合计约 0.91 核。 |
| 压测结束 | 容器分别 1057、1169 MiB，含文件缓存 671、779 MiB。两个浏览器进程树合计 RSS 1264 MiB。 |
| 空闲 30 秒 | 容器分别 960、1070 MiB，浏览器合计 RSS 912 MiB。两个容器各 1 个 Claude 进程。 |
| 故障注入 | 主动关闭 B 的浏览器。B 下一请求收到 503，A 能继续响应。B 用 5.43 秒恢复，原驱动及子进程共 5 个均已退出，两个工作区均再次完成请求。 |

最初用 New session 按钮时，每个工作区执行 32 轮后仍各有 32 个 Claude 进程，空闲 30 秒也未减少。改用侧边栏 `/clear` 后，同一负载下各保留 1 个进程。驱动等待停止按钮消失，必要时只重试清理命令。压测结束和空闲采样均检查进程数。

手动服务验证覆盖鉴权失败、508、最长 4096 字节文本、超限拒绝、中文、emoji、换行、尾部空格、重复输入和按码点截断。没有运行长时间耐久测试、真实模型并发压测或生产路由环路测试。浏览器断开由下一次操作发现，恢复后开启新会话，不恢复未完成的上下文。

## 前两阶段 · 单会话与并行隔离

### 离线回传

标准输出为每行一个 JSON 对象，诊断信息走标准错误。按 `session` 和 `turn` 区分回复。成功运行后再判定通过，部分输出不能代表完整结果。

| event | 如何处理 text |
| --- | --- |
| `snapshot` | 用当前界面文本替换该轮预览。浏览器按新增的助手消息行采样，排除时间戳。渲染可能合并多个增量。 |
| `final` | 用 [Stop Hook](https://code.claude.com/docs/en/hooks#stop) 的最终文本替换预览。保留原始 Markdown 和代码缩进。 |
| `cancelled` | 清除等待状态。只在本地模拟上游观察到请求取消后发送。 |

一次双会话运行的第三轮节选如下。

```jsonl
{"event":"snapshot","session":"A","text":"等待中 A-f94ea645aef4","turn":3}
{"event":"snapshot","session":"B","text":"等待中 B-f94ea645aef4","turn":3}
{"event":"cancelled","session":"A","text":"","turn":3}
{"event":"snapshot","session":"B","text":"等待中 B-f94ea645aef4，已完成。","turn":3}
{"event":"final","session":"B","text":"等待中 B-f94ea645aef4，已完成。","turn":3}
```

### 真实网关验证（可产生费用）

仅在有权使用对应网关和模型时运行。每次显式运行最多向网关发送一个固定算术题主请求，连同官方插件为容器空工作区生成的上下文。请求的 `max_tokens` 设为 512，输入另计。标题等辅助请求留在本地。此模式仅打印校验结果，不输出会话正文。

```bash
bash experiments/claude-vscode/run.sh "$assets" live
```

`live` 从宿主机 `~/.claude/settings.json` 的 `env` 读取 `ANTHROPIC_BASE_URL`、`ANTHROPIC_AUTH_TOKEN` 和 `ANTHROPIC_MODEL`。仅允许本次验收的精确地址 `https://api.open7x.com`，插件请求模型必须与配置一致。容器内[网关环境变量](https://code.claude.com/docs/en/llm-gateway-connect)指向 `127.0.0.1:9090` 并使用实验令牌。宿主机通过标准输入输出转发一次请求和响应，只在宿主机添加真实鉴权头，拒绝重定向。不会挂载登录目录或转发订阅凭据文件。

## 实测结果

| 场景 | 通过条件和结果 |
| --- | --- |
| 单独启动 Server | 开始监听后每秒采样一次，10 次均未发现扩展宿主或 Claude 进程。浏览器接入后，首轮对话期间两者均存在。未实现纯 Go 无浏览器调用。 |
| `single` | 3 轮共 8 条事件，验证中文、emoji、标点、Markdown 标题、行内代码、带制表符的代码块及中断。第一阶段的固定标识测试也曾连续冷启动通过 3 次。 |
| `pair` | 两个工作区各 3 轮，共 17 条事件。两条流的首段都显示后才允许继续。两次 Stop 分别校验会话 ID、完整文本和所属工作区。不同工作区 ID 不同，同一工作区续接时 ID 不变。下一轮模型请求须带回本工作区的完整历史回复。 |
| 取消隔离 | 第三轮两条流都在等待时点击 A 的 Stop 并保持页面打开。10 秒内模拟上游确认 A 连接中断，随后才释放 B 的后半段。B 收到完整回复。 |
| `live` | 一次主请求，模型 `claude-opus-5-6`，HTTP 200，两个 `text_delta` 拼接为 `42 kiwi`。浏览器可见文本和 Stop 原文均匹配。一个标题请求本地处理。 |

实测末尾可能追加 system 消息，标题请求也包含首轮提示。实验以去掉尾部 system 消息后的完整用户文本识别探针。该匹配规则仅适用于本实验。

## 限制

- 已验证英文工作台及中、英文插件输入框。界面选择器依赖扩展版本。渲染快照不可当作逐 token、逐字节的原生 Messages 流。当前 Stop 输入读取上限为 1 MiB。
- 真实上游只验证固定短提示的串行执行、会话隔离和插件停止。两个工作区的并发测试仍使用模拟上游。未验证真实并发、服务端停止计费、工具审批或生产容量。
- 第一阶段尝试 Escape 后立即关闭页面，未确认上游取消。最终改为点击 Stop 并等待上游确认。断网环境可能记录无法获取 MAC 地址，第一阶段一次退出时记录过 `ECONNRESET`。
