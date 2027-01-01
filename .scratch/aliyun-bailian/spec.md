# Agent 接入阿里云百炼：平台 Key 收费，租户 Key 自付

Status: ready-for-agent

状态：代码已交付，默认测试与模拟百炼的端到端测试通过，未部署，**未用真实 Key 验收**（2027-01-01）

## 实施结果

与方案的偏离：

- 下载防护放在 `common/mediafetch`，不在 `common/runtime/internal`。`apimart` 位于 `service/` 下，不能引用后者。
- 计量项另有不带分辨率的 `video_second`，作为分辨率子项的父项。百炼没有返回分辨率时用它记账。
- 控制面的 Studio 单价查询原本不返回没有路由别名的模型，已补上。
- 编译进 Agent 的只有 SDK 与 tidwall 四个模块。Azure 与 AWS 适配在 SDK 的独立子包中，没有链接。

端到端测试用真实的 Gateway 与 Agent 进程、HTTP 接口与 mTLS 隧道。替换的部分有三处：控制面使用内存存储；百炼由本机 HTTP 服务模拟；测试用 Agent 放开了只连公网地址的下载限制，以便从本机取结果文件。测试脚本没有提交。结果：

| 场景 | 结果 |
|---|---|
| 只有平台节点，各类请求共 7 次 | 扣费 564400 micro 点，与单价计算一致 |
| 租户自有节点上线，同样 7 次请求 | 只用租户 Key，余额不变，原价照常记录 |
| 自有账号返回 500 | 请求失败，没有使用平台 Key，图像没有重复提交 |
| 自有节点离线 | 转到平台节点，正常扣费 |
| 进程日志 | 没有 Key 与下载签名，设置的 `OPENAI_*` 没有发给上游 |

## 后续：HappyWan 与万相 3.0（2027-01-01）

首次交付只覆盖万相 2.7。用户在节点上配置 `happywan` 与 `wan3.0-video-prime` 后，Studio 没有可选模型：前者被误当作聊天模型，后者不发布。已补上两个系列，并新增计量项 `video_second.480p`。当前支持范围以[百炼说明](../../common/runtime/qwen/README.md#视频)为准，下文方案保留原样。

## Context

目标：Agent 能调用阿里云百炼的对话、图像、视频、向量与重排模型。平台 Key 由平台共享并向租户收费；租户自己的 Key 只给该租户用，费用由其阿里云账号承担，平台不扣费。

**能否用 SDK**：可以，但只覆盖一部分。百炼给 Go 的官方方式是 OpenAI 官方 SDK `openai-go/v3`，能用于对话、向量和模型列表。阿里云没有 Go 版 DashScope SDK，图像、视频、重排须自写 HTTP 客户端。

**已确认的决定**

| 项 | 决定 |
|---|---|
| 执行位置 | 沿用现有 Agent：平台 Key 在平台节点，租户 Key 在租户自己的节点（`tnode.`），租户须自己运行 Agent |
| 能力 | 对话、图像生成、视频生成、向量与重排 |
| SDK | 百炼改用 `openai-go` |

**现状**：`qwen` 供应商已支持对话，Console 也能向两类节点加密下发 Key，租户自有节点已免扣费。但从未用真实 Key 验收，并且缺以下几项：

- 图像、视频适配；向量和重排默认不开放。
- 图像、视频、重排不记账，平台 Key 目前收不到这些费用。
- 平台与租户节点提供同名模型时，调度不优先租户自己的节点，可能误扣平台余额。

## 方案

### 1. 新适配器 `common/runtime/qwen`

- kind 仍为 `qwen`，旧配置不用改。从 `common/runtime/hosted` 移出 `KindQwen` 与 `qwenNonChat`，在 `service/aiServeWeaveAgent/registry.go` 单独注册，沿用 `hostedLocal`。
- **SDK 部分**：对话、流式、向量、模型列表。
  - 用 `NewChatCompletionService` 等单项服务，不用 `openai.NewClient`，后者会读取 `OPENAI_*` 环境变量，可能把别的 Key 带给阿里云。
  - `WithMaxRetries(0)`（重试归 Gateway）；HTTP 客户端拒绝重定向；自行实现流空闲超时。
  - `enable_thinking`、`thinking_budget` 用 `WithJSONSet` 写入，`reasoning_content` 从响应额外字段读取。
  - 工具调用、缓存与思考 token 明细、错误分类与现有 `common/runtime/openai` 保持一致。
- **自写 HTTP 部分**：图像、视频、重排。原生地址由 `base_url` 推导；`base_url` 不以 `/compatible-mode/v1` 结尾时只开放对话和向量。
- **按模型发布能力**

| 类别 | 模型 | 能力 |
|---|---|---|
| 对话 | 其余文本、视觉模型 | 沿用现有规则 |
| 向量 | `text-embedding-*` | `embeddings`，超过 10 条自动分批并按原序合并 |
| 重排 | `qwen3-rerank`、`qwen3.7-text-rerank` | `rerank` |
| 图像 | `qwen-image-2.0*`、`wan2.7-image*` | `image_generation`、`image_edit` |
| 视频 | `wan2.7-t2v*`、`wan2.7-i2v*`、`wan2.7-r2v*` | 新增 `video_generation` |

- 图像和视频模型**必须写进供应商的 `models` 列表才开放**，避免升级后现有平台节点突然开放高价模型。

### 2. 图像

- 实现 `runtime.ImageRuntime`：同步生成，下载结果，分块返回。下载防护（仅 https、拒绝内网、限大小）取自 `service/aiServeWeaveAgent/apimart/download.go`，抽到 `common/runtime/internal` 共用。
- 在 `scheduler/image.go` 的“不跨节点重放”条件中加入 `KindQwen`，防止重复付费。

### 3. 视频

- **Agent**：复用现有隧道工作流操作（提交、状态、取消、取产物），不新增 Operation。任务号即百炼 `task_id`；创建任务不重试。不发布 `workflow_execution`，以免接到 ComfyUI 任务。
- **协议**：`WorkflowStatus` 增加 `Usage usage = 7`，`RerankResponse` 增加 `Usage usage = 3`，同步 `common/tunnelwire`。
- **Gateway** `httpapi/studio_video.go`：模型由具备 `video_generation` 的节点提供时走 Agent，否则走现有火山方舟。一次运行固定在提交它的节点；轮询 15 秒；成功后转存租户对象存储并记账。
- `GET /studio/v1/video-models` 合并两个来源，并返回每个模型的计价单位与支持的参数。Studio 据此限制分辨率、比例、时长，并按秒估价；不支持的参数在建单前拒绝。

### 4. 计费与租户优先

- **优先租户自己的 Key**：在 `scheduler.candidatesOn` 的结果上增加一条规则。模型有租户自有的 `qwen` 节点可用时，只用自有节点，失败也不转到平台节点。自有节点离线时按平台模型处理并正常扣费；不想用平台的租户可通过现有模型授权排除。规则仅限 `qwen`，不改变其他后端。
- **计量项**：`common/pricing` 新增 `image`（张）、`video_second.720p`、`video_second.1080p`（秒）。图像按成功张数，视频按百炼返回的计费秒数。
- **记账**（`httpapi/ratelimit.go`、`usageledger.go`）：`ledgerUsage` 放行只有明细、没有 token 的记录；端点集合增加 `image_generation`、`rerank`；记录带节点 ID，由控制面现有的 `chargeUsage` 判定自有节点免扣费。
- **定价**：价目表没有这些图像和视频模型，运维须填写单价。未填时按现有规则标为“未定价”且不扣费。Studio 与运维页面会标出未定价模型。

### 5. Console 与文档

- **定价页**：可填每张、每秒单价（`lib/console/pricing.ts` 的 `EDITED_METERS`、`token-pricing.tsx`）；图像和视频模型不再强制填写输入、输出单价。用量明细与租户价格页显示新计量项名称。8 种语言同步。
- **供应商表单**：选 `qwen` 时提供地域地址选择（北京、新加坡、美国、香港、业务空间专属域名），仍可手填；提示 Key 不能跨地域，Coding Plan / Token Plan 的 Key 不得用于后端服务。
- **文档**：`docs/agents/dependencies.md` 登记 `openai-go` 的理由与传递依赖（含 Azure、AWS SDK）；更新 hosted README、计费文档、`openapi.yaml`、GLOSSARY、相关 STATUS；规格写入 `.scratch/aliyun-bailian/spec.md`。

## 实施顺序

1. 规格与依赖登记。保留 `go.mod`、`go.sum` 中你已有的未提交改动，把 `openai-go` 转为直接依赖后 `go mod tidy`。
2. 适配器的对话、向量、重排，以及租户优先规则。
3. 计量项、记账、Console 定价。
4. 图像。
5. 视频（Agent、协议、Gateway、Studio）。
6. 文档与 STATUS 收尾。

**部署顺序**：控制面与 Console → Gateway → Agent → Studio。预计不需要数据库迁移。旧 Agent 不发布新能力，不会被选中。

## 验证

- **适配器**：用 `httptest` TLS 假百炼服务覆盖对话、流式、思考、工具调用、429 与超时、向量分批、重排、图像下载、视频轮询与取消。确认不读取 `OPENAI_*`、不跟随重定向、错误和日志中没有 Key。
- **计费**：同一请求在平台节点扣费、在自有节点为 0；两类节点同名模型只走自有节点，且失败不转平台；图像和视频提交失败不重复建单。
- **命令**：`go build ./...`、`go vet ./...`、`go test ./...`，相关包加 `-race`；Console 与 Studio 执行 `pnpm lint`、`typecheck`、`test`、`build`。
- **端到端**：本地启动控制面、Gateway 和两个 Agent（平台、租户各一），连接假百炼服务，核对用量明细与余额。
- **真实验收**：需要你提供百炼 Key，会产生费用。完成前 STATUS 标为“未用真实 Key 验收”。

## 已知限制（本次不改）

- 预付费租户余额耗尽时，Gateway 会在入口返回 402，使用自己的 Key 也会被拦。这是现有规则。
- 视频只通过 Studio 使用，不新增公开视频 API。
- 百炼只允许取消排队中的视频任务；已开始的任务会继续运行，阿里云仍可能收费，平台不向租户记账。
- OpenAI、APIMart、CLI 生图目前也不扣费，本次只补百炼。
