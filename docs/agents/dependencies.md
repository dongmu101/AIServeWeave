# 依赖边界与选型理由

新增或调整第三方依赖前读取本文件。`go.mod` 是全仓库的模块清单，不代表每个服务都可以使用其中的所有依赖；同时检查目标服务与它引入的 `common/` 包。

## 通用规则

- 标准库能满足需求时不增加第三方依赖。
- 新增依赖说明解决的问题、标准库方案不足之处、服务归属与新增传递依赖成本。
- 既有例外限定在对应功能内，不据此扩大其他服务或包的依赖边界。
- 版本以 `go.mod` / Console `package.json` 和锁文件为准，本文件不维护版本副本。

## Agent 与 Registry

基础依赖边界为 gRPC、protobuf 与 `github.com/coder/websocket`；WebSocket 用于共享的 ComfyUI 适配器。控制面的框架、ORM、JWT 与密码哈希库不进入 Agent/Registry。

### Agent 本机交互终端

仅 [internal/cliterminal](../../service/aiServeWeaveAgent/internal/cliterminal/README.md) 使用 [xpty](https://pkg.go.dev/github.com/charmbracelet/x/xpty) 分配 Unix PTY 或 Windows ConPTY，用 [Charm VT](https://pkg.go.dev/charm.land/cvt) 解析终端重绘、光标与模式切换。原 `github.com/charmbracelet/x/vt` 的模块声明已指向 `charm.land/cvt`。标准库的进程管道无法提供控制终端和虚拟屏幕。`golang.org/x/term` 用于切换与恢复终端模式，`github.com/muesli/cancelreader` 用于在 CLI 自行退出时打断本机阻塞输入。

这些功能随 Agent 二进制构建，带入 creack/pty、ConPTY、Ultraviolet、ANSI、颜色、字宽、字素和 terminfo 等模块。此次根模块新增 4 个直接声明和 15 个间接声明，并提升已有的 `golang.org/x/exp` 最低版本。Windows 复用 `internal/cliprocess` 的 Job 启动与回收策略。其他服务和共享推理接口不依赖终端包。

### Agent 附件转换程序

仅 `service/aiServeWeaveAgent/attachments` 引入文档解析依赖。Go 标准库可以解压并读取 DOCX、PPTX 中的 XML，但不提供 PDF 渲染、Excel 格式解释或旧版复合文档读取。

- `github.com/klippa-app/go-pdfium/webassembly` 内嵌 PDFium，`github.com/tetratelabs/wazero` 负责执行、内存上限、取消与文件系统隔离。PDFium 的 WebAssembly 文件约 5.7 MiB，首次渲染时编译。跨请求只复用编译缓存。
- `github.com/xuri/excelize/v2` 读取 XLSX 格式化单元格。`github.com/richardlehane/mscfb` 解析 DOC、XLS、PPT 容器，附件包按记录类型提取内容。已有 `golang.org/x/text` 改为直接依赖，供旧版 Word 解码。
- 根模块新增 4 个直接依赖、5 个间接依赖，间接依赖为 go-commons-pool、msoleps、go-deepcopy、efp、nfp。Agent 可关闭 CGO 构建。共享运行时、Registry 和 Gateway 服务二进制不引入这些解析器。

保留显式配置的 LibreOffice、Poppler 兼容路径。视频与语音仍调用 FFprobe、FFmpeg、whisper.cpp 和本地模型。程序及模型路径只取 Agent 本地配置，运行时不自动下载安装。进程组、取消、临时目录和输出限制见[附件说明](../../service/aiServeWeaveAgent/attachments/README.md)。

### 阿里云百炼的 OpenAI SDK

仅 [common/runtime/qwen](../../common/runtime/qwen/README.md) 使用 `github.com/openai/openai-go/v3`，用于对话、向量与模型列表，只由 Agent 注册。这是团队明确要求的选择，也是阿里云为 Go 给出的官方方式。标准库能完成同样的调用，其他 OpenAI 兼容供应商仍走仓库自有的客户端，不因此改用 SDK。

- 阿里云没有 Go 版 DashScope SDK，因此重排、图像与视频用 `net/http` 调用原生接口。
- 只用 `NewChatCompletionService` 等单项服务，不用 `openai.NewClient`：后者会读取 `OPENAI_*` 环境变量，可能把别的 Key 发给阿里云。SDK 自带的重试必须关闭。
- 编译进 Agent 的模块新增 5 个：SDK 本身与 tidwall 的 gjson、sjson、match、pretty。SDK 的 Azure 与 AWS Bedrock 适配在独立子包中，没有引入，也不会链接；它们的模块仍会出现在依赖图里，并影响 AWS SDK 等模块选定的版本。
- Gateway、Registry 与控制面的二进制不链接它。

### Agent 本地 YAML 配置例外

`service/aiServeWeaveAgent/agentconfig/` 使用 `github.com/spf13/viper` 读写本地 YAML，并直接使用 `github.com/go-viper/mapstructure/v2` 配置 YAML 标签和模型列表解码钩子。

viper 是团队明确要求的选择。当前只用它完成本地文件读写与解码，不使用 flag 绑定、环境变量绑定或文件热监听；Agent 仍用标准库 `flag`，运行时热重载由既有调和逻辑负责。viper 带入 afero、pflag、cast、fsnotify 等额外模块，这些成本应如实保留在选型说明中；它不是实现本地配置的唯一技术方案，也不因本次整理更换解析库或配置格式。

这项例外只适用于本地文件，不能用于隧道解码，也不改变 `common/tunnelwire` 的转换边界。

### Agent 系统接口

Agent 的 `internal/localstate`、`internal/localcontrol`、`internal/cliprocess` 和 `hostresources` 复用既有 `golang.org/x/sys/windows`，用于 DACL/受限文件创建、同用户 named pipe、Job Object 与磁盘余量。标准库没有这些完整接口；依赖由 indirect 改为 direct，版本不变，不增加 Windows 服务框架或 shell 执行依赖。系统专用实现由 build tag 隔离。

`hostresources/usage_*.go` 的实时 CPU/内存采样同样不引入 gopsutil：Linux 读 `/proc` 与 cgroup v2 文件；macOS 用既有 `golang.org/x/sys/unix` 的 `SysctlRaw`/`SysctlUint32`/`SysctlUint64`（不使用 cgo，CPU 由负载均值估算）；Windows 的 `GetSystemTimes` 与 `GlobalMemoryStatusEx` 在 `x/sys/windows` 中没有封装，经 `windows.NewLazySystemDLL("kernel32.dll")` 绑定（只从 System32 加载）。

`admission/` 的本机分类信号量使用 `golang.org/x/sync/semaphore`（根 `go.mod` 已有，Gateway 的 `scheduler` 早已使用，不新增模块）：需要带上下文的有界等待，标准库的 channel 信号量无法在等待者计数与取消之间提供同样清晰的语义。

## Gateway

除上述数据面基础依赖外，当前例外为：

| 依赖 | 使用范围与理由 |
| --- | --- |
| `github.com/kirklin/go-swd` | 仅 Gateway 的 `moderation/` 使用。标准库没有支持多短语、类别与覆盖式白名单的 Aho-Corasick 匹配器。只加载项目词库，按匹配迭代，不收集全部命中。新增 1 个直接模块，无新增间接模块 |
| `github.com/expr-lang/expr` | 仅 `moderation/` 编译运维提供的布尔策略。标准库缺少带类型检查的表达式求值器。禁用内置函数，输入只含风险标志、次数与阈值。新增 1 个直接模块，无新增间接模块 |
| `go.yaml.in/yaml/v3` | 仅用于 `moderation/` 启动时对可选 YAML 做严格字段校验。标准库不提供 YAML 解析。由已有间接模块改为直接依赖，无新增传递模块 |
| `github.com/redis/go-redis/v9` | 共享违规行为计数、租户限流计数、Redis 会话存储与两个跨副本队列（对话等待队列 `waitqueue/` 的 Lua 票据脚本、工作流队列 `jobqueue/` 的状态记录）；跨副本额度与排队顺序不能靠各副本独立计数保证 |
| `github.com/hibiken/asynq` | 仅由 `jobqueue/transport.go` import：工作流提交与 ComfyUI 图像生成的持久、至少一次投递队列，含租约、崩溃后重新投递、延迟重试与按 id 检视/删除任务。只用 go-redis 自写需要重新实现租约回收与转发器，风险更高。新增传递依赖 `robfig/cron/v3` 与 `golang.org/x/time`；`google/uuid`、protobuf 与 go-redis 已在仓库中。asynq 的键前缀固定为 `asynq:`，队列名是唯一隔离单位 |
| AWS SDK for Go v2（含 credentials、service/s3）与 `github.com/aws/smithy-go` | `common/objectstore/` 的 S3 兼容存储与错误处理 |
| `github.com/cloudwego/eino`（`compose`） | 仅由 `flow/graph.go` import，承担编排的拓扑调度；团队明确要求的选择，为后续人工审批、循环与子图准备，当前没有标准库做不到的功能。模型调用仍走 `flow.Dispatcher`，不使用 eino-ext 的模型组件，否则会绕过调度、限流、计费与脱敏。新增编译进 Gateway 的模块 22 个（darwin/arm64 实测，含 Eino 自身、sonic、gonja、logrus、json-iterator、pkg/errors 等），二进制 65.0 → 73.7 MB；Agent、Registry、控制面不引入。`bytedance/sonic` 不得低于 v1.15.5：Eino 默认带的 v1.15.0 不支持 Go 1.27，会在启动时打印警告并退回 `encoding/json`。只用正式版，不用 `v0.10.0-alpha` |
| `github.com/studio-b12/gowebdav` | `common/objectstore/` 的 WebDAV 存储，支持仅提供 WebDAV 的 NAS |

Redis 与对象存储是按配置启用的能力；未配置时的退回行为和副本边界见 [Gateway STATUS](../../service/aiServeWeaveGateway/STATUS.md)。`controlplaneclient/` 继续使用标准库 `net/http`，不引入控制面框架或 ORM。

## ControlPlane

go-zero、gorm 及数据库驱动、golang-jwt、`golang.org/x/crypto` 归控制面。其 Admin API、数据库事务、JWT/Redis 可吊销会话与密码哈希需求，不适用于数据面热路径；详细取舍见 [ControlPlane STATUS「为什么这个服务用 go-zero，而数据面不用」](../../service/aiServeWeaveControlPlane/STATUS.md#为什么这个服务用-go-zero而数据面不用)。

平台邮件（注册验证码）由 `internal/mailer` 发送，有两种方式，都只用标准库：

- **Brevo**：事务邮件接口只需一个 HTTP 调用，直接用 `net/http`，不引入 Brevo SDK。
- **SMTP**：用 `net/smtp` 与 `crypto/tls`，邮件正文用 `mime/quotedprintable` 编码，不引入第三方邮件库。

`github.com/dodopayments/dodopayments-go` 归控制面，且只由 `internal/billing/dodo` import：结账、客户门户与 Standard Webhooks 验签由官方 SDK 维护，随之带入 standard-webhooks 与 tidwall/gjson、sjson、match、pretty。Console 不引入 npm `dodopayments`、不持有 Dodo 凭据。理由见 [ControlPlane STATUS「计费与充值」](../../service/aiServeWeaveControlPlane/STATUS.md#计费与充值)。

## Studio

前端栈与 Console 对齐（见 [Studio README](../../service/aiServeWeaveStudio/README.md#约定)），以下为 Studio 自有的依赖：

- `rehype-highlight`：对话回答中围栏代码的语法高亮，作为 `react-markdown` 的 rehype 插件。同步执行，流式输出时每段都能直接重新渲染；只注册 lowlight 的常用语言、不做语言猜测，新增 4 个包（rehype-highlight、lowlight、highlight.js 及其依赖）。没选 Shiki：它异步加载语法与主题，体积更大，与逐段渲染配合也更复杂。颜色由 `app/globals.css` 定义，不引入 highlight.js 的主题 CSS。

## Console

前端依赖、TypeScript 双版本、Node 内置单元测试与独立 Playwright 验收遵守 [Console AGENTS](../../service/aiServeWeaveConsole/AGENTS.md)。不要把后端的依赖允许列表套用到前端，也不要以升级名义移除其已有兼容安排。
