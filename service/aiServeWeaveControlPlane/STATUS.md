## 阿里云百炼的图像、视频与重排（2027-01-01）

- 计价支持按张的 `image` 与按秒的 `video_second`、`video_second.720p`、`video_second.1080p`。端点新增 `image_generation` 与 `rerank`。
- 租户自有节点的记录照常计价，但不扣费。
- Studio 查询单价时，也返回没有路由别名的节点直连模型的单价。此前这些模型会被误显示为未定价。

无数据库迁移，须先于 Gateway 升级。规则见[计价说明](../../docs/billing-token-pricing.md#图像与视频)。代码已交付，默认测试、竞态检查与模拟百炼的端到端测试（内存存储）通过。未部署，未在真实数据库上验收。

## 多 Agent 协作（2026-12-29，代码已交付，未部署，真实上游待验收）

迁移 `studio/0014`–`0018` 在 MySQL 与 PostgreSQL 上新增 `collab_rooms`、`collab_members`、`collab_tasks`、`collab_events`、`collab_turns`，`sql/init.sql` 已同步。只新增表。

- 内部接口位于 `/internal/v1/studio/collab/*`，沿用 Studio 的共享密钥。每次改动在房间行锁下装载、套用 `common/collab` 规则、写回。
- 回合认领使用条件更新和租约，结果按回合 ID 幂等提交。
- 每用户至多 100 个房间。运行中的回合约束为每用户 8 个、每租户 20 个，并发认领时可能短暂超出。
- `StudioCollabRetention`（默认 30 天）按闲置时间整间清理。已删除的房间保留到各节点清除工作区，最多 30 天。

使用与升级见[多 Agent 协作](../../docs/agent-collaboration.md)，[验收状态](../../docs/agent-collaboration.md#验收状态)。

## Claude 5.6 价目表（2026-12-25）

[内置快照](../../docs/billing-token-pricing.md#价目表与审核)新增 `claude-opus-5-6`、`claude-sonnet-5-6`。解析测试通过，两个模型的单价分别与对应 5.5 条目一致。未变更线上价目表或别名。

## Claude Code Agent 用量（2026-12-17）

用量库迁移 0009–0011 支持独立采购价、缓存净节省、普通输入成本及运维前缀诊断，租户扣费不变。见[配置和升级说明](../../docs/claude-agent-usage.md)。

## 平台邮件发送与注册邮箱验证码（2026-12-13）

平台运维在 `/operator/v1/email` 配置 Brevo 或 SMTP。启用后，自助注册须先收取 6 位邮箱验证码。

迁移 `base/0028_email_settings` 在 MySQL 与 PostgreSQL 上新建单行表 `email_settings`，`sql/init.sql` 已同步。已在临时 MySQL 8.4 和 PostgreSQL 18 上验证基础迁移、既有数据升级、结构漂移检查与读写往返。

**尚未用真实 Brevo 或 SMTP 账号验收。** 端点、规则与上限见「租户自助注册」的「邮箱验证码与平台邮件发送」。


## Claude CLI 重试历史（2026-12-12）

指标采集和运维历史查询增加两项 Gateway 计数器。模拟抓取和标签聚合测试通过，未接生产采集器。无需迁移。见[配置说明](README.md#claude-cli-重试历史)。

## Gemini Nano Banana 3（2026-12-12，代码已交付，未连接真实付费上游）

仅平台运维可为平台节点写入 APIMart 配置。个人工程使用 studio/0013 迁移，素材按工程登记，删除工程后进入待清理状态。 [配置与验收说明](../../docs/studio-nano-banana-3.md)。

## Claude 提示词缓存设置（2026-12-10）

`GET /admin/v1/tenants/current` 返回 `claude_prompt_cache_ttl`。租户 owner/admin 可用 `PUT /admin/v1/tenants/claude-prompt-cache` 提交 `{"ttl":"5m"}` 或 `{"ttl":"1h"}`，成功返回保存值并记审计。迁移 `base/0027` 为 MySQL 和 PostgreSQL 的租户表加列，默认 `5m`。API Key 与 Studio 会话校验一并下发此值，保存时推动现有校验缓存失效机制。按用量计费规则见 [计费说明](../../docs/billing-token-pricing.md#计量项)。

已在临时 MySQL 9.7 和 PostgreSQL 18 上验证基础迁移、既有租户的默认值、来回切换设置及重复保存的失效代际。

## Studio 对话的生成参数（2026-12-10）

Studio 规格用户故事 27。Gateway 一侧见 [Gateway STATUS](../aiServeWeaveGateway/STATUS.md#studio-对话的温度与最大输出长度2026-12-10代码已交付未经真实环境验收)。

- 迁移 `studio/0012`（MySQL 与 PostgreSQL，`sql/init.sql` 已同步）：`studio_conversations.generation`，TEXT，非空，默认空串；内容为 `{temperature?, max_tokens?}` 的 JSON（`model.EncodeStudioGeneration`），什么都没设置时为空，读到无法解析的值视为未设置。
- `PATCH /internal/v1/studio/conversations/{id}` 接受 `generation`，整体替换，空对象即清除；只带 `generation` 的补丁也有效。校验：温度为 0–2 的有限数（`MaxStudioTemperature`），`max_tokens` 为 1 到 int32 上限（只是类型宽度，不是策略上限）。不合法时 400。
- 对话应答（读取、列表、新建、修改、轮次）总带 `generation` 对象，未设置的字段省略。

升级须知：先迁移并升级控制面，再升级 Gateway 与 Studio。

验证：`go test ./service/aiServeWeaveControlPlane/...` 全部通过，含迁移与 `init.sql` 一致性检查。一次性用例（已删，memstore 与 e2e）覆盖：校验 15 种情形（未设置、温度 0、2、0.7、略超 2、负数、NaN、正无穷、1 token、0、负数、int32 上限与上限加一、两项都有、一好一坏）；编解码（温度 0 保留、只有 token、两项、空），以及非 JSON、数组、null、类型错误；补丁设置、改标题保留设置、整体替换、清除并读回、两种非法值、空补丁、他人对话；e2e 见 Gateway 一节。未在 MySQL 与 PostgreSQL 实库上跑这次的一次性用例。

## Studio 对话附件（2026-12-10）

规格：[.scratch/studio-chat-attachments/spec.md](../../.scratch/studio-chat-attachments/spec.md)。Gateway 一侧见 [Gateway STATUS](../aiServeWeaveGateway/STATUS.md#studio-对话附件2026-12-10代码已交付未经真实环境验收)。

- 迁移 `studio/0011`（MySQL 与 PostgreSQL，`sql/init.sql` 已同步）：`studio_messages.attachments`，TEXT，非空，默认空串；内容为附件描述 `{id, name, content_type, size, kind}` 的 JSON 数组（`model.EncodeStudioAttachments`），读到无法解析的值视为没有附件，不让整段历史失败。
- 发送轮次的内部接口 `POST /internal/v1/studio/conversations/{id}/turns` 接受 `attachments`：至多 10 个；id 以 `satt_` 开头且符合文件 id 格式；名称非空、至多 255 个字符；类型至多 128 字节；大小非负；`kind` 为 `image`、`pdf`（为日后开放预留）或 `text`。有附件时 `content` 可以为空，此时自动标题取第一个附件名的首行。重新生成不能带附件。
- 消息列表与轮次应答的消息多 `attachments` 字段，没有时省略。
- `files` 登记与列举接受 `biz_type = studio_conversation`（`model.FileBizStudioConversation`）。

升级须知：先迁移并升级控制面，再升级 Gateway 与 Studio。旧 Gateway 不发送该字段，不受影响。

验证：`go test ./service/aiServeWeaveControlPlane/...` 全部通过，含迁移与 `init.sql` 一致性检查。一次性用例（已删，memstore）覆盖：附件校验的 22 种情形（nil、空、1 个、10 个、11 个、三种 kind、未知与空 kind、前缀错误、非法字符、id 超长、空白名称、名称 255/256 字符、非 UTF-8 名称、类型 128/129 字节、非 UTF-8 类型、空类型、负数与零大小）；编解码往返（含引号与中文）、空串、非 JSON、对象、空数组、null；只带附件的轮次与标题取附件名首行、文字优先作标题、四种拒绝；`studio_conversation` 文件的登记、未知 biz type 被拒与按类型列举。未在 MySQL 与 PostgreSQL 实库上跑这次的一次性用例。

## PostgreSQL 文件分区注释与吊销恢复检查（2026-12-03）

增量迁移 `base/0025_files_partition_comments.sql` 将 `files` 父表及其列的注释同步到现有分区。升级 PostgreSQL 部署时执行 `-migrate up`。之后新建的分区由定时维护同步注释。见 [数据库升级说明](../../deploy/database-recovery.md#表和字段的中文注释)。

双数据库的吊销恢复用例先观察 Redis 发布，再等数据库确认 outbox 代际，随后验证已确认的项不会再次发送。

验证覆盖 PostgreSQL 18、MySQL 9.7 与 Redis 8 的集中回归和原生备份恢复。使用旧二进制初始化 PostgreSQL 实库并插入一条 `files` 记录后，升级验证了分区注释补齐、原记录保留和迁移状态通过。

## Studio 生成运行的存储（2026-12-01）

生成运行是不属于任何编排的运行，与编排运行共用 `studio_flow_runs`、租约、步骤与上限。

- 迁移 `studio/0010`（MySQL 与 PostgreSQL，`sql/init.sql` 已同步）：`kind`（默认空串，`image`/`video` 为生成运行）与索引 `idx_studio_flow_runs_kind (tenant_id, user_id, kind, created_at)`。
- 登记运行接受 `kind`：非空时必须没有编排、版本为 0、`mode` 为 `full`，并带一份通过 `flowdef.Validate` 的定义（存入 `draft_definition`）。
- `GET /internal/v1/studio/generations?kind=&cursor=&limit=`：按种类列出本人的生成运行，带输入、输出与定义，不带步骤。编排的运行列表不含生成运行。
- `GET /internal/v1/studio/prices?models=a,b`：本租户对这些模型的单价；计费未开启或模型没有定价时不返回。
- 保留期清理照常覆盖生成运行；已删除用户的清理也删除其生成运行（日志 `generations_deleted`）。

升级须知：先迁移并升级控制面，再升级 Gateway 与 Studio。

验证：默认测试；一次性用例（已删）在 memstore、MySQL 9.7、PostgreSQL 18 上覆盖迁移与结构自检、登记的各种拒绝、重试幂等、与编排运行共用上限、按种类和所有者隔离、分页、删除编排不影响生成运行、孤儿与保留期清理；logic 用例覆盖定义校验、租约过期、游标与单价过滤。

## Studio 调试运行的存储（2026-12-01）

为编排的单节点调试与「从此处运行」加列（迁移 `studio/0009`，MySQL 与 PostgreSQL，带中文注释，`sql/init.sql` 已同步），实现沿用 `internal/logic/studioflows.go` 与两个 store。

- `studio_flow_runs`：`mode`（`full`/`node`/`from`，默认 `full`）、`target_node`、`draft_definition`（单节点调试的未保存定义；MySQL `MEDIUMTEXT`，PostgreSQL `TEXT`）。登记运行时校验三者的组合（`full` 不带目标与草稿，`from` 不带草稿），草稿经 `flowdef.Decode` 与 `ValidateNode`（只查目标节点）后按规范形式存储。
- `studio_flow_run_steps`：`outputs_truncated`（保存时有输出被截断）、`source_run_id`（沿用自哪次运行，即产物的最初来源）、`request_id`（模型调用的请求号，至多 64 字节）。
- `GET /internal/v1/studio/flows/:id/runs` 默认只列完整运行，`debug=true` 时一并列出调试运行；列表不读 `draft_definition`。

升级须知：先迁移并升级控制面，再升级 Gateway 与 Studio。只加带默认值的列，旧行读作完整运行。

验证：默认测试；共享存储契约在 memstore 上通过；一次性用例（已删）在 MySQL 9.7 与 PostgreSQL 18 上验证迁移、新列往返、约 300 KB 的中文草稿、列表筛选与分页、旧行的默认值，`TestLiveStudioFlows` 与迁移用例在两种数据库上通过。当时 `TestLiveSchemaComments` 发现的 `files` 分区注释缺失由后续 `base/0025` 修复。

## 注册 IP（2026-11-30）

自助注册的来源 IP 写入 `users.signup_ip`（迁移 `base/0024`，`sql/init.sql` 已同步），新配置 `TrustedProxies` 决定是否采信 `X-Forwarded-For`。规则见「租户自助注册」的「注册 IP」。

升级：先迁移并升级控制面，把 Console 所在网段加进 `controlplane.yaml` 的 `TrustedProxies`（见 `deploy/controlplane.example.yaml`），再升级 Console。只升级其中一个、或没配 `TrustedProxies` 时不会出错，只是记下的仍是 Console 的地址。已有用户不回填：旧的注册审计里也只有 Console 的地址。

验证：一次性用例（已删）覆盖来源解析、配置校验、注册写入与并发（`-race`）；迁移与读写在临时 MySQL 9.7 与 PostgreSQL 18 上通过，gormstore 全部 live 用例通过；真实 Console 开发服务器对着桩控制面确认转发了该头。**未在真实的 nginx、Cloudflare 与 Compose 部署上验收。**

## PostgreSQL schema 检查的索引误报（2026-11-30，已修）

干净的 PostgreSQL 上，`Migrate` 在迁移后的 schema 检查处误报 `tenant_nodes.idx_tenant_nodes_tenant_created is missing or incompatible` 并返回错误。原因：GORM postgres 驱动的 `GetIndexes` 不给复合索引的列排序，列按目录连接产出的顺序返回，正确的索引也会被判成列顺序不对。现在 `gormstore/schemacheck.go` 的 `readIndexes` 对所有 PostgreSQL 表都用它原有的按 `indkey` 排序的查询（此前只用于分区父表）；MySQL 仍用驱动的实现。

验证：临时 PostgreSQL 18 容器上 gormstore 全部 live 用例通过（54 项；另 8 项是 MySQL 专用或需要 Redis，跳过），包括此前失败的 `TestLiveRoutes`、`TestLiveSchemaComments`、`TestLiveStudioFlows`、`TestLiveStudioConversations`；控制面默认测试通过。本节取代下文各处「PostgreSQL 上被既有的 `tenant_nodes` 索引误报挡住」的说法。

## Studio 数据的保留期与已删除用户的清理（2026-11-30）

代码已交付，默认测试通过；清理逻辑用一次性用例（已删）在 memstore、临时 MySQL 9.7 与 PostgreSQL 18 上验证。**未在运行中的部署上观察过清理节奏。**

- **清理协程**（`internal/studioretention`）：每小时一轮，与其他保留期清理一同挂在存储维护的生命周期里。每轮依次：
  - 删除创建早于 `StudioRunRetention`（新配置，默认 30 天，与 Gateway 的 `-studio-artifact-retention` 一致）的编排运行及其步骤。仍标记 `running`、且租约到期时间不早于截止时间的运行保留。
  - `StudioConversationRetention`（新配置，默认 0 = 不清理）大于 0 时，删除最后更新早于截止时间的对话及其消息。对话整段删除，不会只删一部分消息。
  - 删除所有者已不是其租户用户的对话与编排（连同消息、版本、运行与步骤）。删除用户的请求本身不做这件事，因此不会因数据多而变慢；最迟一小时后清理。
- **存储**（`store.StudioRetention`，gormstore 与 memstore 各一份）：分小批删除，每批一个短事务（运行 200 个、对话 100 个、孤儿编排 50 个），中途失败由下一轮接着做；一项失败不影响其他项。孤儿判定先读出 Studio 数据的所有者，再按值查 `users`，不做联表：MySQL 上 `users` 可能是服务器默认排序规则，与 Studio 表的 `utf8mb4_unicode_ci` 直接比较会报错 1267（验证时实际遇到）。
- **不分区**：步骤必须随运行删除、消息必须随对话删除，按时间整段删除分区会把一次运行或一段对话切开；运行有并发上限，量级用分批删除即可。规格原先「`studio_messages` 与 `studio_flow_run_steps` 按时间分区」的计划不再执行。
- **迁移** `studio/0008`：新增 `idx_studio_flow_runs_created (created_at, id)` 与 `idx_studio_conversations_updated (updated_at, id)`，供清理按时间取批（MySQL 为 `ALGORITHM=INPLACE, LOCK=NONE`）；`sql/init.sql` 已重新生成。

升级须知：只需升级控制面并执行迁移。升级后约一小时的第一轮清理会删除超过 30 天的编排运行，以及已删除用户留下的 Studio 数据；需要保留更久的部署先调大 `StudioRunRetention`。被删除的运行在 Studio 中打开时为 404。

验证（一次性用例，已删除）：同一份契约在 memstore、MySQL 9.7、PostgreSQL 18 上覆盖：空表；早于、等于、刚早于截止时间的运行；租约已过与租约仍有效的旧运行；步骤随运行删除、保留的运行步骤完整；对话的截止边界与消息随删；已删除用户、用户 id 存在但租户不符两种孤儿，活着的用户（含其他租户）的数据保留；第二轮无事可做；批量调小到 2/3 后多批删除；取消的 context 报错；两个副本同时清理同一批数据（`-race`，每库 3 轮，无报错、无残留）；新索引存在且 schema 检查通过。另有清理协程的单测（截止时间计算、对话清理关闭时不调用、一项失败其余照常且错误合并、取消即停）与配置校验（负值拒绝）。现有 `TestLiveStudioFlows`、`TestLiveStudioConversations`、`TestLiveSchemaComments` 在 MySQL 9.7 上通过；PostgreSQL 18 上仍只被既有的 `tenant_nodes` 索引误报挡住。

## 火山方舟凭据（2026-11-28）

Studio 视频节点所用的火山方舟 API Key 的保存、读取与任务管理。设计见 `.scratch/ark-video-node/spec.md`。代码与默认测试已通过，**未与真实火山方舟联调**。

- **表**：`ark_credentials`（base `0023`，MySQL 与 PostgreSQL 各一份，列带中文注释）。主键 `scope` 取租户 id 或 `platform`；`key_ciphertext` 为 AES-256-GCM 密文（复用 `ProviderSecrets`，AAD 为 `aisw-ark-credential/v1\x00`+scope），另存 `key_last4`、`base_url`（只有平台行能设）、`models`（JSON 数组）与每次保存加一的 `version`。
- **配置**：始终开启。`Ark.MasterKey` 或 `Ark.MasterKeyFile`（至多设一个，32 字节，十六进制或 base64）；都不设时用 HKDF-SHA256 从 `Auth.AccessSecret` 派生（info `aisw-ark-master-key/v1`，见 `internal/svc/featuresecrets.go`），此时更换 `AccessSecret` 会让已保存的 Key 打不开。只有更早的控制面会报告 `enabled:false`（写入 404），Console 此时不显示表单。
- **接口**（`logic/arkcredentials.go`、`handler/ark.go`）：
  - 租户 owner/admin：`GET/PUT/DELETE /admin/v1/ark`、`GET /admin/v1/ark/tasks`（`page_num`、`page_size` ≤100、`status`、`model`）、`DELETE /admin/v1/ark/tasks/{task_id}`。
  - 运维：`/operator/v1/ark` 下同样一套，作用于平台 Key。
  - 内部：`GET /internal/v1/tenants/{tenant_id}/ark`（共享密钥），返回该租户实际使用的 Key：有自己的用自己的（`source:tenant`），否则用平台的（`source:platform`，附模型白名单）；都没有时 `configured:false`。Key 解不开时返回 503，不回退到另一把。
- **保存规则**：`api_key` 只写不读，省略表示保留已保存的 Key，前提是 `base_url` 不变（否则 `key_required`，防止把已保存的 Key 发往新主机）；租户不能设置 `base_url`（`invalid_ark`）；模型最多 100 个，每个 ≤256 字节、不含空白与 `{{`。保存前用 `List(page_size=1)` 检查 Key（20 秒），失败时返回 503 `ark_unreachable` 与 `reason`（`network`/`auth`/`rate_limited`/`other`）。审计 `ark.credential.update`/`ark.credential.delete`/`ark.task.delete`，详情只记 host、末四位与模型数。
- **任务**：列表与取消/删除只用 actor 所在 scope 自己的 Key；租户没有自己的 Key 时返回 404，因为平台 Key 下的任务属于所有租户。方舟拒绝取消执行中的任务时返回 400 `task_not_cancelable`。
- **计费**（`logic/usagepricing.go`）：用量记录 `Attributes.credential=tenant` 时照常计价但费用为 0，明细 `own_key:true`。平台 Key 的模型加入「未定价别名」报告。

## 文件登记表 files（2026-11-27）

Gateway 写进对象存储的每个文件在这里登记一行，供按表清理和按业务对象查找文件。设计见 `.scratch/file-registry/spec.md`，Gateway 一侧见 [Gateway STATUS](../aiServeWeaveGateway/STATUS.md#文件登记表-files2026-11-27)。实现在 `internal/logic/files.go`、`internal/store/*/files.go`、`internal/handler/files.go`。

- **数据**：
  - 新表 `files`（base 命名空间 `0022`，MySQL 与 PostgreSQL，`CREATE TABLE IF NOT EXISTS`，表与列带中文注释）。列为 id、tenant_id、storage（`deployment`/`tenant`）、object_key、biz_type（`job`/`studio_run`）、biz_id、kind、filename、content_type、size_bytes、sha256、status（`pending`/`ready`）、created_at、updated_at。
  - 按 `created_at` 按月分区，预建 2 个月，由 `partitionmaint` 维护。主键 `(id, created_at)`。这张表不配保留期，从不整段删除分区：行只由 Gateway 的清理逐个删除。
  - 四个索引：`(storage, biz_type, kind, created_at)`、`(tenant_id, storage, created_at)`、`(status, created_at)`、`(biz_type, biz_id)`。
  - `job_artifacts` 新增 `file_id`（jobs 命名空间 `0008`，仅 MySQL，默认空串）。`ListJobArtifactsBefore`（artifactcleanup 的数据源）只返回 `file_id` 为空的行，其余产物随文件一起清理。
  - `sql/init.sql` 已同步。
- **内部接口**（`InternalToken`）：
  - `PUT /internal/v1/files/:id`：登记或重新登记为 `pending`，返回该行。重新登记沿用首次的 `created_at`。
  - `POST /internal/v1/files/:id/complete`：`{size_bytes, sha256, content_type}`，标记为 `ready`，204；行不存在时 404。
  - `DELETE /internal/v1/files/:id`：幂等，204。
  - `GET /internal/v1/files?before=&storage=&tenant_id=&biz_type=&kind=&status=&limit=`：`before`（RFC3339）必填，`limit` 必须为正，至多 500。按 `created_at, id` 升序返回 `{items}`。
  - 字段校验：id 为 1–64 位字母、数字、`_`、`-`；各字段不超过列宽；租户存储必须带 tenant_id；sha256 为空或 64 位十六进制。未知字段 400。
- `POST /internal/v1/jobs/:id/artifacts` 新增可选字段 `file_id`。
- **并发**：登记不用事务与锁定读（按 id 更新 → 读回 `created_at` → 不存在时插入，冲突时再更新），避免 MySQL 间隙锁引起的死锁。

升级须知：先迁移并升级控制面，再升级 Gateway。Gateway 对旧控制面的 404 有兜底（写入不登记，清理暂停），所以顺序反过来不会出错。只新增表和列；旧版控制面会以「unknown database migration」拒绝启动，回退须恢复迁移前的备份。见[数据库升级与恢复](../../deploy/database-recovery.md#文件登记表base-0022--jobs-0008)。

验证：
- 控制面默认测试通过。临时用例（已删除）覆盖：logic 的字段校验表（长度临界、非法 id、枚举、sha256 格式、`before` 必填、负 limit）。
- e2e 契约：经真实路由与 Gateway 的 `FilesClient` 覆盖登记、重新登记、完成与 404、按条件列举、重复删除、401、各种 400，以及带 `file_id` 的产物不出现在过期列表里。
- 在临时 MySQL 9.7 与 PostgreSQL 18 容器上：
  - 分区布局正确，维护能续建分区。
  - 重新登记保留 `created_at`，包括落在历史分区的行。
  - 完成登记幂等，列举的条件、跨分区排序、严格的 `before` 与 500 上限都正确。
  - 40 路并发登记无错，删除幂等。
  - MySQL 上 `file_id` 往返正确，过期列表排除带文件的产物。
- MySQL 上全部既有 gormstore 与 e2e live 用例通过。
- 这一过程发现并修正了 MySQL 并发登记死锁（1213）。
- PostgreSQL 上 `MigrateAll` 仍被下文既有的 `tenant_nodes` 索引误报挡住，files 的 schema 检查是单独调用验证的。

## 租户自有对象存储（2026-11-27）

租户的 owner 或 admin 可以为本租户保存一套 S3 或 WebDAV 存储，Gateway 随后把该租户的 job 产物与 Studio 文件写进去。设计见 `.scratch/tenant-object-storage/spec.md`。实现在 `internal/logic/tenantstorage.go`、`internal/store/*/tenantstorage.go`、`internal/handler/tenantstorage.go`。

- **配置** `TenantStorage`（始终开启）：
  - `MasterKey`（通常写成 `"${AISW_TENANT_STORAGE_MASTER_KEY}"`）或 `MasterKeyFile`，32 字节，hex 或 base64，两者至多设一个。都不设时用 HKDF-SHA256 从 `Auth.AccessSecret` 派生（info `aisw-tenant-storage-master-key/v1`），此时更换 `AccessSecret` 会让已保存的凭据打不开。
  - `AllowPrivateEndpoints`：放行本机、私网、链路本地（含云元数据）地址与明文 http。
  - 密钥格式不对时控制面拒绝启动。
- **数据**：新表 `tenant_storage`（base 命名空间 `0021`，MySQL 与 PostgreSQL，`CREATE TABLE IF NOT EXISTS`，表与列带中文注释），`sql/init.sql` 已同步。凭据只以 AES-256-GCM 密文保存，附加数据绑定租户 id，换到别的租户行上无法解密。
- **租户接口**（会话，只有 owner 与 admin，其他角色 403；`Cache-Control: no-store`）：
  - `GET /admin/v1/storage`：`{enabled, allow_private_endpoints, storage}`，从不含密钥，S3 只给 access key 末四位。
  - `PUT /admin/v1/storage`：校验后先做连通性检查（写 16 字节、读回比对、删除，限时 20 秒），通过才保存。拒绝时 400 `{error, code, reason?}`，`code` 为 `invalid_storage`、`credentials_required`、`endpoint_not_allowed` 或 `storage_unreachable`（`reason`：network、auth、not_found、permission、endpoint_not_allowed、other），不回显上游原文。检查失败时已有配置不变。
  - `DELETE /admin/v1/storage`：204；没有配置时 404。未开启时写接口都回 404。
  - 密钥字段省略或为 null 表示保留：S3 在 kind、endpoint、region、bucket 都不变时两个 Key 可各自保留；WebDAV 在 url 与用户名都不变时保留密码。位置变化或主密钥更换导致已存密钥打不开时必须重填。
  - 审计动作 `tenant.storage.update`（detail 含 kind、主机名、bucket、保留天数，不含密钥）与 `tenant.storage.delete`。
- **内部接口**（`InternalToken`）：
  - `GET /internal/v1/tenants/:tenant_id/storage`：带明文凭据的配置；没有配置或未开启时 `{"configured": false, …}`；密钥打不开时 503。
  - `GET /internal/v1/tenant-storage/retained?after=&limit=`：保留天数为正的租户，按 tenant_id 升序分页，每页至多 500；打不开的跳过并记日志。
- **并发**：保存是一条 upsert，在数据库里递增 version，同一租户的并发保存串行、各得一个 version，最后一次生效。

升级须知：先迁移并升级控制面，再升级 Gateway（旧控制面对 Gateway 的新内部请求回 404，Gateway 视为未配置，因此顺序反过来也不会出错，只是功能不生效）。只新增表；旧版控制面会以「unknown database migration」拒绝启动，回退须恢复迁移前的备份。功能始终开启；主密钥（未设置时为派生它的 `Auth.AccessSecret`）丢失或更换后，租户需要重新填写凭据。

验证：控制面全部默认测试通过。临时用例（已删除）覆盖：角色与未开启；36 种字段校验（长度临界、控制字符、前缀穿越、内网与 http、保留期 0/36500/36501）；15 种保留与重填密钥的组合；主密钥更换后的读取 503、只能整套重填、密文换租户无法解密；7 种连通性失败的 reason 且不泄露原文；审计内容；分页与跳过坏密钥；handler 的状态码、400 只带 code/reason、内部令牌、`limit` 校验；配置校验与示例 yaml 解析；并发保存在 `-race` 下稳定。gormstore 在临时 PostgreSQL 18 与 MySQL 9.7 容器上跑了租户存储 live 用例（字段上限、version 与 created_at、16 路并发保存、8 路并发首次保存、分页），MySQL 上全部既有 live 用例通过。这一过程发现并修正了三处问题：`retention_days` 列类型与模型不符、GORM 保存时用真实时间覆盖 `updated_at`、MySQL 上并发首次保存因间隙锁死锁（改为 upsert）。

已知问题（与本次改动无关；2026-11-30 已修，见本文件开头）：在干净的 PostgreSQL（16/17/18）上，schema 检查误报 `tenant_nodes.idx_tenant_nodes_tenant_created is missing or incompatible`，原因是 GORM postgres 驱动的 `GetIndexes` 查询没有按索引列顺序排序。`Migrate` 因此返回错误，已确认既有的 `TestLiveRoutes` 与 `TestLiveSchemaComments` 在 PostgreSQL 上失败（HEAD 上同样复现）；索引本身在数据库里是正确的。`readIndexes` 对所有 PostgreSQL 表改用它已有的按 `indkey` 排序的查询即可修复。

## Studio 编排存储（2026-11-25）

新增 `studio_flows`、`studio_flow_versions`、`studio_flow_runs`、`studio_flow_run_steps`（迁移命名空间 `studio`，`0004`–`0007`，MySQL 与 PostgreSQL，均为 `CREATE TABLE IF NOT EXISTS`，表与列带注释），`sql/init.sql` 已同步。实现在 `internal/logic/studioflows.go`、`internal/store/*/studioflows.go`、`internal/handler/studioflows.go`。Gateway 侧还没有调用方。

- **内部接口**（凭 `InternalToken`，归属由查询参数 `tenant_id`、`user_id` 指定，跨归属一律 404）：
  - `POST`、`GET /internal/v1/studio/flows`：保存新编排（版本 1）；按 `updated_at` 倒序分页，列表不含定义。
  - `GET`、`PATCH`、`DELETE /internal/v1/studio/flows/:id`：读取（含最新定义）；改名和/或保存新定义；删除（连带其版本、运行与步骤）。
  - `GET …/flows/:id/versions/:version`：某个历史版本的定义。
  - `GET …/flows/:id/runs`：运行记录，按创建时间倒序分页，不含输入、输出与步骤。
  - `POST /internal/v1/studio/runs`：Gateway 开始执行前登记运行（id 由 Gateway 铸造，`frn_` 前缀，重试幂等），附 `replica_id` 与 `lease_seconds`。
  - `GET /internal/v1/studio/runs/:id`：运行及其全部步骤（按结束时间排序）。
  - `POST …/runs/:id/lease`、`…/steps`、`…/finish`：续租；写入一个节点的步骤（按节点幂等）；写入终态（`succeeded`、`failed`、`canceled`，相同终态重复写入幂等）。
- **保存时校验**：定义经 `common/flowdef` 的 `Decode` 与 `Validate`，不通过时 400 `{"code":"invalid_flow","issues":[…]}`，每条问题带节点 id、字段路径和错误码。通过后按规范形式重新编码存储，因此与最新版本相同的定义（无论排版）不产生新版本。`PATCH` 可带 `base_version`，编排已被别处保存时 409 `studio_flow_changed`。
- **租约**：租约到期时间由控制面按自己的时钟计算（`lease_seconds` 取 10–600）。状态为 `running` 而租约已过的运行读作 `interrupted`，结束时间取租约到期时间；数据库里不改写这一行，也没有后台扫描器。之后该副本的续租、步骤与终态写入都以 409 `studio_run_finished` 拒绝；其他副本的写入同样拒绝。
- **上限**：每用户 200 个编排、每个编排 500 个版本（超出 409 `studio_limit`）；同时进行的运行每用户 3 个、每租户 20 个（超出 429 `studio_run_limit`，租约已过的不计入）；运行输入 2 MiB、运行输出 1 MiB、每个步骤的输入与输出各 256 KiB（截断由 Gateway 负责，超出 400）。

升级须知：先迁移并升级控制面。只新增表，不影响已有数据；旧版控制面会以「unknown database migration」拒绝启动，回退须恢复迁移前的备份。

保留期与已删除用户的清理已于 2026-11-30 交付（不分区），见上文。控制面没有删除租户的操作，因此不涉及租户。

验证：控制面全部默认测试；共享 store 契约 `storetest.StudioFlows` 在 memstore 上通过（覆盖归属隔离、分页、版本规则、运行准入与上限、租约隔离、幂等、删除连带）；logic 用例（假时钟下的租约过期、校验问题定位、版本冲突、上限）；e2e 用原始 HTTP 走通内部接口全流程与内部令牌校验。2026-11-30 补跑：`TestLiveStudioFlows`、`TestLiveStudioConversations` 与 schema 注释检查在 MySQL 9.7 上通过；PostgreSQL 18 上存储契约通过（`-race`），但这三个 live 用例本身仍被既有的 `tenant_nodes` 索引误报挡住。

## Studio 免密码登录：会话交接（2026-11-17）

新增 `POST /admin/v1/auth/session/handoff`（租户会话）：为同一账户另签一个独立会话，以登录响应形状返回。账户须仍为启用、角色与会话一致；平台运维会话与已登出会话返回 401（停用或角色变化为 403）。按登录记审计（detail `session handoff`），不更新最近登录时间。实现在 `internal/handler/handlers.go` 的 `handoffSession`、`internal/logic/sessions.go` 的 `SessionHandoffUser`。e2e `TestSessionHandoffIssuesAnIndependentSession` 覆盖：新令牌指向同一用户、原会话登出后仍有效、能在 Gateway 校验通过、拒绝平台运维/缺失/已登出会话。

## Studio 对话存储（2026-11-16）

新增 `studio_conversations`、`studio_messages`（迁移命名空间 `studio`，`0001`、`0002`，MySQL 与 PostgreSQL），`sql/init.sql` 已同步。实现在 `internal/logic/studio.go`、`internal/store/*/studio.go`、`internal/handler/studio.go`。

- **内部接口**（凭 `InternalToken`，归属由查询参数 `tenant_id`、`user_id` 指定，跨归属一律 404）：
  - `POST`、`GET /internal/v1/studio/conversations`：新建；按 `updated_at` 倒序分页，`q` 按标题搜索（不区分大小写）。
  - `GET`、`PATCH`、`DELETE /internal/v1/studio/conversations/:id`。
  - `GET …/:id/messages`：按 `seq` 递增分页。
  - `POST …/:id/turns`：写入用户消息，或重新生成（删除最后一条用户消息之后的内容）。`replace_from_id` 必须指向用户消息，否则 409。
  - `POST …/:id/replies`：写入回答，按 id 幂等；轮次已被新轮次取代时 409 `studio_stale_turn`。
- **上限**：每用户 1000 个对话、每对话 200 条消息（超出 409 `studio_limit`）；标题 200 字符、系统提示 16 KiB、用户消息 128 KiB、回答 1 MiB。首条消息自动取首行前 40 字作标题。
- **用量**：`usage_records` 入账请求新增可选 `user_id`，只在 `key_id` 为空时采用。

尚未交付：对话表分区与保留期；删除用户或租户时清理对话。

验证：默认测试、共享 store 契约（memstore 与 gormstore）、e2e（真实 Gateway 客户端往返与内部令牌校验）；临时 MySQL 9.7 与 PostgreSQL 16 上 live 用例通过。

## 标识符改为 UUIDv7（2026-11-15）

控制面实体 ID（`model.NewID`）改为前缀加 `common/idgen` 铸造的 UUIDv7（32 位十六进制，不带连字符），共 36 字符，原来是前缀加 28 位随机十六进制。同一实体的 ID 按创建顺序排序，新行追加在主键索引右端。所有保存这类 ID 的列（主键、`tenant_id`、`key_id`、`user_id`，以及 `created_by`/`updated_by`/`actor_id`/`requested_by`/`reviewed_by`/`revoked_by`/`acknowledged_by` 这类操作人列）由 `VARCHAR(32)` 加宽到 `VARCHAR(40)`，宽度定义在 `model.IDSize`。model 标签按它写成 `size:40`；`schemacheck` 里 `actor_id` 的默认宽度和 `usageledger` 的长度上限直接引用这个常量。节点 ID（`agentenrollment.NewNodeID`）与 Gateway 推送来的 `request_logs.id` 也是 UUIDv7，长度不变。

迁移：`base/0018`、`billing/0011`、`request_logs/0005`、`usage_records/0004`、`response_turns/0003`、`alerting/0003`、`routes/0003`、`workflowtemplates/0004`（两种方言），以及只支持 MySQL 的 `jobs/0006`。只加宽列，旧 ID 继续有效；`sql/init.sql` 已同步。必须先迁移再启动新控制面。升级与锁的影响见[数据库升级与恢复](../../deploy/database-recovery.md#id-列加宽base-0018--billing-0011--request_logs-0005--usage_records-0004--response_turns-0003--alerting-0003--routes-0003--workflowtemplates-0004--jobs-0006)。

验证：控制面默认测试通过；临时 MySQL 9.7.2 与 PostgreSQL 16 上 gormstore 的 live 用例全部通过，包括 `CheckSchema` 对加宽后列宽的检查；另在 MySQL 9.7.2 上确认分区表、主键列和带默认值的列加宽都能以 `ALGORITHM=INPLACE, LOCK=NONE` 执行。live 夹具改动两处：API key 的 hash 改用 `sha256(id)`，原来把两个 ID 拼接，ID 变长后超出 64 字符；分区用例迁移后换用新连接，避免 PostgreSQL 拒绝迁移前缓存的执行计划。MySQL resume 用例在把 0004 标为 dirty 时，同时删掉其后迁移的账本行。

## 增长表按时间分区（2026-11-14）

`request_logs`（按天）、`usage_records`（按月）、`metrics_history_points`（按天，按 `bucket_at`）、`response_turns`（按天）、`audit_logs`（按月）在 MySQL 9.7 与 PostgreSQL 上统一改为按时间 RANGE 分区。保留期改为「至少保留 N 天」：清理每小时运行，只整段删除过期分区，截止时间所在的分区整段保留（最多多留一个分区周期），零散迟到行分批删除（每批 5000 行）；分区 DDL 失败时退回分批逐行删除。新增 `ResponseTurnRetention`（默认 30 天）、`AuditLogRetention`（默认 400 天）、`Database.MigrationTimeout`（默认 5 分钟）、`Database.MaintenanceDSN`（运行账号没有 DDL 权限时执行分区 DDL 的账号）；按天分区的表保留期上限 3650 天。启动时及之后每小时预建未来分区（`internal/partitionmaint`），与迁移共用非阻塞会话锁；每张表有兜底分区，维护落后时写入不会失败；积压超过 20 万行时交给 `-migrate up`。

不兼容：保留期改为「至少保留 N 天」；五张表的主键改为 `(id, 分区列)`；`audit_logs.created_at` 改为 `NOT NULL`（NULL 回填为迁移时间）；升级后会清理超过 30 天的对话轮次和超过 400 天的审计记录；`CreateResponseTurn` 改为先按 id 查找再插入（并发重试可能留下内容相同的两行，读取结果不变）。迁移为 `base/0017`、`request_logs/0004`、`usage_records/0002`、`metrics_history/0002`、`response_turns/0002`，原地转换已有数据（整表复制，期间不可写）；`sql/init.sql` 已同步。只需升级控制面，Gateway 无需改动。升级步骤、耗时与回退见[数据库升级与恢复](../../deploy/database-recovery.md#按时间分区base-0017--request_logs-0004--usage_records-0002--metrics_history-0002--response_turns-0002)。

验证：控制面默认测试与竞态检查；临时 MySQL 9.7.4 与 PostgreSQL 16 上的 gormstore live 用例全部通过，新增 12 组分区用例覆盖升级保留数据与索引、PG 失败回滚与 MySQL resume、迁移超时、复合主键下的写入与扣费幂等、多副本维护与兜底分区搬移、「至少保留」的清理与多副本清理、查询回归、schema 检查按表名拒绝、没有 DDL 权限时退回逐行删除、受限运行账号配合维护账号、积压交给迁移命令、MySQL 会话锁等待恢复；带分区表的原生备份恢复演练通过。100 万行转换耗时 MySQL 22.4 秒、PostgreSQL 16 为 5.6 秒（本机 Docker）。PostgreSQL 18 上 gormstore live 用例在未改动的 HEAD 上同样因 `tenant_nodes` 索引检查失败（既有问题，与本次无关）；`TestLiveServiceStartupRelaysRecoveredRevocations` 在 HEAD 上同样失败。生产规模的转换耗时与真实部署尚未验收。

## 商户订单删除（2026-11-13）

商户计费页「订单」新增删除与确认框，owner/admin 可删除任意状态的本商户订单；member 只读。删除持久化为 `checkout_orders.tenant_deleted_at`，仅商户列表隐藏，运维历史、付款恢复、去重、发货、退款与库存占用继续使用原订单。新接口为 `DELETE /admin/v1/billing/orders/:id`，成功 `204`，跨商户、未知与已删除统一 `404`，审计动作 `billing.order.delete`。Console 白名单、八语言提示、失败保留确认框与末页回退已接入。迁移为 PostgreSQL/MySQL `billing/0010_order_deletion.sql`，`sql/init.sql` 已同步；控制面与 Console 须一起更新。行为与升级说明见[商户订单删除](../../docs/billing-orders.md)。

验证：控制面默认测试及 logic/handler/store 竞态检查、Console 375 项单元测试、lint（仅既有 alerts 页警告）、类型检查与生产构建、Chrome 计费回归 29 项通过。新增共享 store 场景覆盖所有订单状态、租户隔离、分页前过滤、删除后的迟到付款与重放去重；新增 HTTP/logic 用例覆盖授权与审计。真实 PostgreSQL/MySQL 迁移、真实付款与生产部署尚未验收。

# aiserveweave-controlplane

控制面的 Admin API：Console 背后的租户、用户、API Key 与审计线索，以及供 Gateway 校验 API Key 的内部端点。

**当前进度：租户、用户生命周期、Redis 可吊销会话、API Key、配额、发布与只读聚合均已落地。** 这个二进制现在能创建租户、管理租户用户与平台运维、立即撤销 JWT 会话、签发与吊销 API Key、记录管理操作审计，并且 Gateway 已经改成对着它校验 key —— `-api-keys` 明文列表退化为无控制面时的回退路径。

| 目录 | 状态 | 内容 |
| --- | --- | --- |
| `internal/model/` | 已实现 | 五张基础表的 gorm 映射：`tenants`、`users`、`platform_operators`、`api_keys`、`audit_logs`。租户配额是 `tenants` 上的三个标量列；Job 与发布相关的版本化表见对应章节 |
| `internal/store/` | 已实现 | 六个窄接口（含 `Jobs`、`JobArtifacts`）+ `gormstore/`（PostgreSQL / MySQL；`jobs`/`job_artifacts` 走独立的带版本迁移，仅 MySQL）+ `memstore/`（测试用内存实现） |
| `internal/logic/` | 已实现 | 业务层：权限、审计、key 生命周期。不依赖 HTTP，也不依赖数据库 |
| `internal/token/` | 已实现 | 会话令牌的签发与校验（HS256，强制 `session_id`） |
| `internal/session/` | 已实现 | Redis 权威会话、每账户 20 个上限、单个/批量撤销与生命周期登录门；内存实现供默认测试 |
| `internal/cache/` | 已实现 | key 校验的 Redis 代际缓存，吊销以常数时间令整代失效 |
| `internal/handler/` | 已实现 | go-zero rest 路由、认证中间件、JSON 翻译 |
| `internal/svc/` | 已实现 | 启动时装配：数据库、缓存、签发器 |
| `e2e/` | 已实现 | 真实 HTTP + 真实 JWT + Gateway 真实客户端的闭环测试 |

`common/apikey` 是 key 的格式与哈希算法，Gateway 与本服务共用一份 —— 那是两者之间的契约，不是本服务的内部实现。

## 为什么这个服务用 go-zero，而数据面不用

这是一次有意的分叉，不是不一致：

- **控制面是 CRUD**：路由、参数解析、配置加载、中间件链，go-zero 的 `rest` 把这些做完了。
- **数据面不是**：Gateway 与 Agent 之间是自定义的双向流隧道 + 预热槽池，`zrpc` 的服务发现与按 endpoint 熔断都对不上，而 OpenAI 兼容的 SSE 前门要绕开框架的响应封装才能逐帧 flush。

具体到用了什么、没用什么：

- **只用 `rest`，不用 `zrpc`** —— README 写明「初期模块化单体」，控制面内部不需要 RPC。
- **不用 goctl 生成代码** —— `.api` DSL 会成为对同一批结构体的第二份描述，与仓库「一份契约只有一个来源」冲突，且重新生成会覆盖双语 doc comment。goctl 换来的路由样板就是 `internal/handler/routes.go` 那一页。
- **不用 go-zero 内置的 JWT 中间件** —— 它绑定 `jwt/v4`，而签发端用 `jwt/v5`；它还把每个 claim 以裸字符串为键塞进 context。`internal/token` 加 `requireSession` 一共不到两百行，换来自定义 context key 与单一 jwt 版本。产出的仍是普通 HS256 JWT，客户端看不出区别。
- **用 gorm，不用 go-zero 的 `sqlx`/`sqlc`** —— 按用户选型。
- **用 go-redis，不套 go-zero 的 `core/stores/redis`** —— 那层的主要增值是它自己的 metrics/trace 钩子，而本仓库已有 `common/metrics`，套上去等于引入第二套指标口径。

## 凭据是怎么存的

三种凭据，三种处理方式，区别是有意的：

| 凭据 | 存储形式 | 为什么 |
| --- | --- | --- |
| 用户密码 | bcrypt（长密码先取 SHA-256 十六进制摘要） | 人自己选的，一定活在某人已有的字典里，慢哈希是对的 |
| API Key | SHA-256 | 256 位均匀随机，不存在字典；而校验在每次推理请求上发生，逐请求 bcrypt 等于给每个 token 垫几十毫秒 |
| JWT 会话 | JWT 只带随机 `session_id`，服务端状态在 Redis | 每次管理请求同时验签与查会话，才能立即撤销 |
| 共享密钥（Internal/Bootstrap） | 配置文件明文 | 它们是部署配置而非用户凭据；比较走常数时间，长度不足 32 字符时启动直接失败 |

初始密码不限制最小长度、最大密码长度或字符组成，也允许空字符串；创建租户与创建用户采用相同规则，登录按原样校验，不裁剪空格。HTTP 请求体仍有 64 KiB 上限。

既有账号继续使用原 bcrypt 哈希。新密码超过 bcrypt 的 72 字节边界时，先对完整 UTF-8 内容取 SHA-256 十六进制摘要，再做 bcrypt，并以 `bcrypt-sha256:` 标记存储格式；登录根据该标记选择校验方式，不截断长密码。此格式仍保存在已有 `password_hash` 列，无需更改表结构。旧版控制面无法校验新增长密码格式，部署了此类账号后不能直接回退旧二进制。

**API Key 的明文只在创建响应里出现一次**，之后没有任何读取路径能重建它。列表只给 `display`（前缀 + 8 个字符），足以区分、不足以重建。

**Gateway 发给本服务的是哈希，不是 key** —— Gateway 自己算 SHA-256，因此用户的凭据从不进入本服务的内存、请求日志或两者之间的抓包。

## 吊销的生效路径

```text
DELETE /admin/v1/apikeys/:id
  → 同一数据库事务：置为 revoked + 递增 outbox generation
  → outbox 发送者持有行锁，Redis Lua 原子推进并发布校验 generation
  → 成功后确认 delivered_generation，失败保留待发送状态
  → Gateway 长轮询收到新 generation，1s 内清空进程内正向缓存
```

顺序是「先写库再推进 generation」。缓存 miss 会连同当前 generation 一起读取；回填时 Lua 只允许仍匹配该代际的写入，因此一次在吊销前开始的数据库读取，无法在吊销后把旧正向结果填进新代际。

`GET /internal/v1/apikeys/revocations/watch?after=<generation>` 与校验端点共用 `InternalToken`。处理器先确认 Redis Pub/Sub 订阅，再读当前 generation，并最多等待 2 秒；Pub/Sub 只负责即时唤醒，持久 generation 才负责断线、漏通知、重连和控制面副本切换后的补偿。Gateway 侧 5 秒检测静默断线；通知不健康时清空并停用本地缓存，逐请求调用本服务，无法验证就保持既有 503 语义。

永久删除（`DELETE /admin/v1/apikeys/:id/permanent`）走同一条路径：任意状态的 key 都可删除，行在事务内被移除；若删除时该 key 仍是 active，同一事务内同样递增 outbox generation，对 Gateway 等同一次吊销。已吊销的 key 在吊销时已经递增过，不再重复递增。删除之后只剩审计记录（`apikey.delete`，用 `display` 指代）；第二次删除与跨租户、他人 key 同样返回 404。

P07 使用 `key_revocation_outbox` 的一行合并待发通知：Key 吊销或用户禁用与 `generation + 1` 同事务提交；请求随后同步尝试发布，后台启动时立即补发并每秒重试，单次尝试最多 5 秒。发送者不加锁读取该行，在事务外发布，Redis 成功后才以只增条件（`delivered_generation < ?`）确认 `delivered_generation`，因此 Redis 缓慢时不会让吊销、扣费、支付和账号购买事务在该行上排队（2026-11-10）；并发发送可能对同一代际重复发布，同样无害。提交后通知前崩溃会留下持久待发状态，重启或其他控制面副本继续发送；发布后确认前崩溃可能重复通知，语义为至少一次，重复清缓存无害。该行不保存凭据或哈希，存储容量恒定。数据库与 Redis 故障期间仍依赖 TTL 作为纵深防御，不承诺零秒失效或已鉴权推理中断。

## 数据库

PostgreSQL 与 MySQL 都支持，由 `Database.Driver` 选择，PostgreSQL 是首要目标——但这仅对 `tenants`/`users`/`platform_operators`/`api_keys`/`audit_logs` 五张基础表成立。`jobs`/`job_artifacts` 两张新表是 STATUS.md 对 Job 持久化的既有决定，只支持 MySQL 9.7/InnoDB，见下方「Job 持久化契约」一节。

当前这五张基础表只用标量列，两种引擎表达一致，因此双支持的代价很低。**这在某个 JSON 列落地的那天就不再成立** —— 后续表里的 JSON 数据仍应按各自版本化迁移与查询需求评估，而不是悄悄糊过去。

MySQL 的 DSN 必须带 `parseTime=True`，否则每个 `time.Time` 列都会扫描失败。

**P07 已用固定版本 SQL 替换基础表 AutoMigrate。** `migrations/base/{postgres,mysql}` 包含基础五表、历史配额/登录时间增量、索引与吊销 outbox；所有命名空间共用专用连接锁、校验和与 dirty 状态检查。已有路由、模板与 Job 的 SQL 和版本号保持不变，旧账本升级时补记校验和。MySQL 失败需显式 `resume`，不会伪装成 DDL 可回滚。

`-migrate up|status|resume` 使用 Database 配置独立执行，不要求 Redis 或会话密钥。默认服务启动只校验版本、映射列、声明索引和 outbox；缺失、未知、不兼容或 dirty schema 均拒绝服务。旧配置 `Database.AutoMigrate: true` 仍兼容，但它也只执行已内嵌的版本 SQL；生产先用迁移账号执行命令，再以 `AutoMigrate: false` 和受限运行账号启动。

升级顺序、失败恢复、备份命令、恢复后的安全状态核对与可复现双引擎演练见 [数据库升级与恢复](../../deploy/database-recovery.md)。无破坏性 down 迁移；数据库恢复也不等于 Registry/Redis/对象存储的全平台灾备。

**列表分页索引（2026-11-10）。** `ListUsers`、`ListAPIKeys`、`ListAudit` 经 `readPage` 以 `WHERE tenant_id = ? ORDER BY created_at DESC, id DESC`（可再叠加状态/角色/动作/时间范围过滤）做游标分页，原先只有单列 `tenant_id` 索引，每页都要对该租户的全部行排序。新增基础迁移 `base/{postgres,mysql}/0016_list_pagination_indexes.sql`：`idx_users_tenant_created`、`idx_api_keys_tenant_created`、`idx_audit_logs_tenant_created`，均为 `(tenant_id, created_at, id)`。`ListJobArtifactsBefore`（`WHERE type = ? AND created_at < ? ORDER BY created_at, id LIMIT n`，产物保留期清理使用）原先没有可用索引，新增 MySQL 专用的 `jobs/0005_add_job_artifacts_type_created_index.sql`：`idx_job_artifacts_type_created (type, created_at, id)`。`jobs` 表的 `(tenant_id, created_at, id)`、`request_logs`、`billing` 各表本来就有对应的复合索引。旧的单列 `idx_users_tenant_id`、`idx_api_keys_tenant_id`、`idx_audit_logs_tenant_id` **保留**：它们由 `model` 的 `index` 标签声明，启动时的 `CheckSchema` 要求它们存在，删掉会让服务拒绝启动；它们已被新索引的最左前缀覆盖，要清理必须先改模型标签并发版，本次不做。升级步骤与锁表影响见[数据库升级与恢复](../../deploy/database-recovery.md#列表分页索引迁移base-0016--jobs-0005)。`sql/init.sql` 现由 `gormstore.TestInitSQLMatchesMigrations` 约束，新增迁移后用 `UPDATE_INIT_SQL=1 go test ./service/aiServeWeaveControlPlane/internal/store/gormstore -run TestInitSQLMatchesMigrations` 重新生成。这两份迁移没有在真实 PostgreSQL 或 MySQL 上执行过（默认测试只验证 SQL 文件的方言一致、版本连续和 `init.sql` 同步）。

**增长表按时间分区（2026-11-14）。** `request_logs`、`usage_records`、`metrics_history_points`、`response_turns`、`audit_logs` 按时间 RANGE 分区，分区清单只有一份（`gormstore/partitions.go` 的 `partitionedTables`），迁移展开、维护、清理和 schema 检查都读它。转换迁移里的 `/*aisw:partitions table=…*/` 占位在执行时按最旧一行与当前日期展开，校验和覆盖的是模板，所以账本稳定；MySQL 上表已分区时跳过 ALTER，保证 `resume` 可以重复执行。主键必须包含分区列（MySQL 9.7 仍有这一限制），因此是 `(id, 分区列)`：用量记录的去重依赖 Gateway 重发时沿用原 `created_at`（`usageledger_createdat_test.go` 固定了这一点），扣费去重原本由不分区的 `usage_charges.request_id` 保证，2026-11-16 起改为扣费事务在租户行锁下按 `id` 跨分区查找 `usage_records`（见「计费与充值 / 扣费」）；`response_turns` 的 `created_at` 取控制面时钟，写入前先在最近 24 小时内按 id 查找。分区 DDL 在 `WithMaintenanceDB` 指定的连接池上执行（`Database.MaintenanceDSN`），锁按数据库区分，所以与迁移互斥；保留期清理最多等锁 2 分钟，锁忙就跳过，元数据锁超时就重试，其它 DDL 失败退回分批逐行删除。schema 检查会校验分区列与兜底分区；PostgreSQL 分区父表的索引由 `readIndexes` 自行读取（GORM 驱动只看普通表）。审计删除放在独立的 `store.AuditRetention` 接口里，`store.Audit` 仍然没有删除方法。

## 本地起一套

```bash
# 数据库与缓存
docker compose -f deploy/docker-compose.yaml up -d postgres redis

# 三个密钥，各自独立生成后 export —— 配置文件里写的是 ${VAR}，没有任何取值
export AISW_ACCESS_SECRET=$(openssl rand -base64 32)
export AISW_INTERNAL_TOKEN=$(openssl rand -base64 32)
export AISW_BOOTSTRAP_TOKEN=$(openssl rand -base64 32)

go run ./service/aiServeWeaveControlPlane -f service/aiServeWeaveControlPlane/etc/controlplane.yaml
```

密钥从环境变量注入（`conf.Load` 带 `conf.UseEnv()`）。**未注入时展开为空串，而 `Validate` 要求至少 32 字符，因此会带着一条可操作的报错启动失败**——这比此前那个 44 字符的 `REPLACE-ME-...` 占位符要好：那个长度足以通过校验，服务可以带着一个仓库里人人可见的密钥跑起来。

注意 `conf.UseEnv` 展开 `${VAR}` 但**不支持** `${VAR:-default}`——写成后者时整个表达式变成空串，而不是退回默认值。整套编排见 [deploy/README.md](../../deploy/README.md)。

创建第一个租户（`BootstrapToken` 是这个操作唯一的凭据，因为此时还没有可登录的用户）：

```bash
curl -X POST http://127.0.0.1:8090/admin/v1/tenants \
  -H "Authorization: Bearer $BOOTSTRAP_TOKEN" \
  -d '{"name":"Acme","owner_email":"owner@example.com","owner_password":"a-long-enough-password"}'
```

登录、签发 key，然后让 Gateway 用上它：

```bash
go run ./service/aiServeWeaveGateway \
  -control-plane-addr http://127.0.0.1:8090 \
  -addr 127.0.0.1:8080
# InternalToken 通过 AISW_CONTROL_PLANE_TOKEN 传，不要用 flag —— flag 在 ps 里可见
```

## 路由与守卫

这几组守卫就是本服务全部的授权面，都在 `internal/handler/routes.go` 一屏之内：

| 守卫 | 路由 |
| --- | --- |
| 公开 | `POST /admin/v1/auth/login`、`POST /admin/v1/platform/auth/login`、只读 `GET /admin/v1/api-docs*`（仅已发布页面）；始终另有 `POST /admin/v1/auth/signup`、`POST /admin/v1/auth/signup/code`（运维未启用邮件发送时 404）与 `GET /admin/v1/auth/signup/options`（见「租户自助注册」）；`Billing.Enabled` 且配置了 Dodo 时另有 `POST /billing/v1/dodo/webhook`（靠 Standard Webhooks 签名而不是会话鉴权，见「计费与充值」）；`Billing.Enabled` 时另有只读 `GET /billing/v1/plan-prices`（无需会话，全部价格方案的名称与售价，见「计费与充值 / 接口」）；`Billing.Enabled` 或 `AccountSales.Enabled` 时另有只读 `GET /billing/v1/catalog`（无需会话，返回上架充值包、模型售价（默认方案下，见「计费与充值 / 接口」）、当前可买的包月账号与上架的账号预售，只含名称与价格（账号为 `price_minor` + `currency` 法币月价，未设法币价格的旧商品不列出；预售另带 `kind`、`available` 与剩余名额数 `remaining`），不含 `dodo_product_id`、节点与租户信息；`Cache-Control: public, max-age=60`；只开账号包月时因无法结账，三个列表都为空） |
| 会话（JWT，租户） | `/admin/v1/users`、`/admin/v1/apikeys`、`/admin/v1/audit`、`/admin/v1/tenants/current`、`/admin/v1/tenants/limits`、`/admin/v1/workflows`、`/admin/v1/jobs*`；`Billing.Enabled` 时另有全部 `/admin/v1/billing*`（含账号法币结账；结账、门户、退款只在配置 Dodo 时挂载，`/admin/v1/billing/alipay*` 只在 `Billing.Alipay.Enabled` 时挂载），`AccountSales.Enabled` 可独立开启账号、概览与账目读取 |
| 会话（JWT，平台运维，STATUS.md 的 P01） | `/operator/v1/*`（机群清单只读 + 节点写路径 + 租户列表与模型授权；`Billing.Enabled` 时另有全部 `/operator/v1/billing/*`，`AccountSales.Enabled` 可独立开启账号、商户余额管理与账目读取），见「机群清单」「节点写路径」「模型授权」「计费与充值」各节 |
| BootstrapToken | `POST /admin/v1/tenants`、`POST /admin/v1/platform/operators`（P01 引导创建平台运维账户，复用同一把密钥，理由见「平台运维身份」一节） |
| InternalToken | `POST /internal/v1/apikeys/verify`、`GET /internal/v1/apikeys/revocations/watch`、`/internal/v1/jobs*`（STATUS.md 的 P06/J04/J06，见「吊销的生效路径」与「Job 持久化契约」） |

租户会话（`requireSession`）与平台会话（`requirePlatformSession`）虽然共用同一个 `token.Issuer`，却互相拒绝对方的令牌——见「平台运维身份」一节 `Claims.TenantID` 哨兵值的说明；一次路由配置失误不会让某个会话跨界生效。

`GET /admin/v1/tenants/current` 返回调用方自己所属的租户及其配额，任何已登录角色都可读；`PUT /admin/v1/tenants/limits` 设置该配额，仅 owner 与 admin 可写。两者的请求里都没有租户 id：租户来自会话，因此管理员无法通过改请求体把它指向别人的租户。读写权限刻意不对称——member 无法调高限制，但一个正在被限流的 member 需要看得到是哪条限制在起作用；而能调高自己租户限制的角色，绕过限制最省事的办法就是调高它。

### 模型授权

控制商户能看到和调用哪些模型，契约在 `common/modelaccess`，只由平台运维配置——能编辑自己列表的租户可以给自己开放任何模型。

| 接口 | 说明 |
| --- | --- |
| `GET /operator/v1/tenants` | 全部租户（`limit`、`cursor`、`status`、`q` 不区分大小写地按租户 id/名称或该租户任一用户的邮箱/用户名子串匹配），供运维挑选。可选 `contact=1` 返回匹配用户或所有者的 `user_name`、`email`，`ids` 按逗号分隔的租户 ID 精确过滤，最多 64 个不同 ID。游标分页信封同其他列表 |
| `GET /operator/v1/model-access/:scope` | 读一份列表。`scope` 为 `platform` 或租户 id；未知租户 `404`；从未设置时返回 `models: []` 且不带 `updated_*` |
| `PUT /operator/v1/model-access/:scope` | 整体替换，请求体 `{"models": [...]}`（`null` 或缺字段为 `400`）；空数组解除这一级限制。单独路由组，请求体上限 `modelaccess.MaxDocumentBytes`（同路由文档 1 MiB + 64 KiB） |

- **商户自有节点例外**：商户自有节点（`tnode.`）上的模型不受两级列表限制，只供节点所有者使用，见下方「商户自有节点」。
- **两级求交**：平台列表是上限，租户列表只能在其内收窄，永远不能放宽；任一级空列表表示这一级不限制。名字是 `common/modelroute` 的别名；没有路由表时节点上报的模型 ID 即别名。列表经 `modelaccess.Normalize` 去空白、去重、排序，最多 1000 项、每项 256 字节。
- **存储**：`model_access` 表（基础迁移 `0010_model_access.sql`），每个 scope 一行，`scope` 为 `platform` 或租户 id（租户 id 恒以 `tnt_` 开头，不会相撞）。清空即删行，「不限制」只有一种写法。损坏的行在读取与 Key 校验时报错而不是放开。
- **下发**：`POST /internal/v1/apikeys/verify` 的响应新增 `models: {platform, tenant}`，两级都不限制时两份列表缺席。写入后调用 `InvalidateAll` 推进 generation，Gateway 立即清空校验缓存，不必等 TTL；Redis 不可用时退化为按 TTL 过期。
- **租户模型页**：`GET /admin/v1/models` 按调用方租户的授权过滤 Agent 清单。清单列的是节点上报的模型 ID，而授权按别名给出，因此一个上报模型在「本身被允许」或「是某个被允许别名在当前路由发布中的目标」时可见；过滤后一个模型都不剩的服务整体隐藏。
- **审计**：`model_access.update`，`TenantID` 为 `platform`，目标为被修改的 scope，详情只记数量 `models=N`。

### 专属节点（租户节点池）

平台运维决定 Agent 的访问方式：`private` 不共享、`shared` 共享、`dedicated` 绑定指定租户、`shared_except` 共享但排除指定租户（2026-12-05 新增；被排除租户进入 Key 校验的 `excluded` 硬排除，账号购买权益也不能绕过，Gateway 无需改动）。**没有配置的平台 Agent 默认不共享**；添加及审批页面的共享选项默认关闭。商户自有节点继续只服务其所有者。非共享 Agent 上的有效账号购买权益只开放对应运行时，不能开放同机其他账号，也不能绕过其他租户的专属绑定。

- **接口**：`GET /operator/v1/node-access` 返回全部显式配置（含 `mode`）；`PUT /operator/v1/node-access/:node_id` 整体设置 `{mode, tenants}`。私有/共享要求空列表，专属与 `shared_except` 要求非空列表；审批和接入保留已有的 `dedicated` 合租名单，选择共享也不会覆盖已有的 `shared_except` 排除名单；模式省略时保留旧客户端「非空专属、空数组显式共享」语义。新增安装凭据、ZIP 接入包和审批请求支持可选 `shared`，缺省为 false。
- **合租**（2026-12-13）：按租户授权整台 Agent，覆盖每个入选租户的全部有效 Key。审批和接入写入在存储层检查当前模式，防止与合租设置同时提交时覆盖名单。使用原有存储和 Gateway 协议。
- **存储与迁移**：`node_access` 增加基础迁移 `0015_node_sharing.sql`（PostgreSQL/MySQL），现有专属绑定默认 `dedicated`；私有和共享均保存行，没有行时默认不共享。配置上限 1000 条、每节点最多 64 个租户。损坏模式和不合法列表拒绝读取。
- **授权**：Key 校验携带 `nodes: {default_deny: true, allowed?, excluded?}`，写入后推进 generation；不复用缺少新规则的旧 Redis 校验缓存。租户模型目录同步过滤。
- **审计**：`node_access.update` 记录 `mode` 和租户数量；不含凭据。添加、审批与独立修改均只允许平台运维。
- **升级**：先更新全部 Gateway，再迁移/升级控制面和 Console。旧 Gateway 不执行默认不共享。未明确开放共享的既有 Agent 也会变为非共享，需运维按意图配置。
- **验证**：控制面默认及相关竞态测试通过；隔离 MySQL 通过新迁移、模式持久化与账号事务，PostgreSQL live 和真实 CLI 尚未验收。

### 节点免费 / 收费（2026-11-21）

平台运维可把单台平台 Agent 设为**免费**：它服务的用量照常计价（明细保留本应产生的费用），但 `cost_micro` 为 0、不扣租户余额，明细标记 `free`，用量查询返回 `free_node: true`。**没有配置的节点收费**。商户自有节点仍始终对所有者免费，不能设置（`409`）。

- **接口**：`GET /operator/v1/node-billing` 返回全部免费节点 `{items: [{node_id, free: true, updated_by, updated_at}]}`；`PUT /operator/v1/node-billing/:node_id` 请求体 `{free: bool}`，`free` 必填。上限 1000 台。
- **生效时间**：按**扣费时**的设置决定，而不是请求发生时；变更前发出、变更后入账的用量按新设置。设置不保留历史。
- **存储与迁移**：基础迁移 `0019_node_billing.sql`（PostgreSQL/MySQL）新建 `node_billing`，有行即免费。删除节点时一并删除。
- **审计**：`node_billing.update`，详情 `free=true|false`。
- **升级**：先升级控制面，再升级 Gateway。新 Gateway 对所有节点上报 `node_id`（旧版只上报商户自有节点），旧 Gateway 下平台节点免费不生效。
- **验证**：控制面默认测试（含免费 / 恢复收费 / 自有节点拒绝）通过；MySQL / PostgreSQL live 与真实环境尚未验收。

完整操作与 HTTP 契约见[Agent 共享设置](../../docs/agent-sharing.md)。

### 商户自有节点

商户的 owner/admin 可以在租户控制台自助生成 Agent 接入包，装到自己的机器上。这台节点只服务这个商户：其他商户的请求调度不到它，在 `/v1/models` 和租户模型页里也看不到它。商户可以随时删除自己的节点。出售给其他商户、分成结算不在本期。

**归属写在 node_id 里**：控制面生成 `tnode.<tenant_id>.<32 位小写十六进制>`，并经 Registry `MintToken` 铸造只对这个 id 有效的一次性令牌。node_id 由 Registry 写进证书，Agent 改不了；Registry 拒绝用未绑定令牌注册 `tnode.` id。Gateway 与控制面用 `nodeaccess.OwnerOf` 直接从 id 判断归属，`nodeaccess.Permits(tenant, policy, node)` 的规则是：自有节点只允许所有者使用；其他节点按专属节点的排除名单判断。判断不依赖任何同步数据，所以不用把「其他商户的自有节点」塞进每个 Key 的排除名单，新节点在缓存刷新前连上来也不会被别人用到。`tnode.` 开头但格式不对的 id 无人可用。

| 配置 `TenantNodes` | 默认 | 含义 |
| --- | --- | --- |
| `Enabled` | `true` | 总开关，默认开启；设为 `false` 关闭。所有商户（含自助注册商户）都能使用 |
| `RegistryAddr`、`GatewayAddr` | 空 | 写进接入包的外部 `host:port`，只用于包内说明，不作为服务端网络目标 |
| `MaxPerTenant` | `10` | 每个商户同时有效（未删除）的自有节点数，1–100 |
| `MaxCreatesPerDay` | `10` | 每个商户滚动 24 小时内可生成的接入包数（已删除的也计入），1–1000，限制反复建删把 Registry 停用名单刷大 |

**生效条件**（`TenantNodesConf.Active`）：`Enabled`、两个地址都已填写、`Registry.Addr`/`AdminToken`/`CACertFile` 都已配置。不满足时三个接口不挂载、回答 `404`，启动日志说明原因；因此没有 Registry、或还没填对外地址的部署照常启动。只配了一半（填了地址但 Registry 不全，或只填了一个地址、地址不是 `host:port`）时拒绝启动。`TenantNodes` 字段刻意不标 `optional`：go-zero 只在配置块存在时才给 optional 块填默认值，标了会让省略该块的配置文件全部关闭本功能。参考部署的 `controlplane.example.yaml` 从环境变量 `AISW_TENANT_NODE_REGISTRY_ADDR`、`AISW_TENANT_NODE_GATEWAY_ADDR` 读两个地址，compose 由 `.env` 的 `REGISTRY_ADVERTISE_ADDR`、`GATEWAY_ADVERTISE_ADDR` 传入；`install.sh`/`upgrade.sh` 会给缺少该块的 `controlplane.yaml` 补上。

| 接口（租户会话） | 说明 |
| --- | --- |
| `GET /admin/v1/nodes` | 所有角色可读。本商户的自有节点，最新在前，最多 200 条：`{items: [{node_id, created_by, created_at, enroll_by, revoked_at?, status, agent_version?, last_heartbeat?, draining?, maintenance?, inflight_requests?, resources?, load?, runtimes?, cli_usage?}], max_per_tenant, max_creates_per_day}`。已删除的节点不列出（行保留给每日上限计数）。`status` 为 `online`/`offline`；机群读取失败或只拿到部分副本时为 `unknown`。`agent_version` 起的观测字段仅在有副本报告该节点时出现：`resources`/`load`/`cli_usage` 与 `common/nodeview` 同形，`runtimes` 每项只含 `{id, kind?, state, version?, latency_millis?, checked_at?, error_summary?, models?: [id]}`。只输出这些字段，不透出标签、副本 id、运行时 base URL、能力与警告 |
| `POST /admin/v1/nodes` | owner/admin。请求体 `{"ttl_minutes": 15..1440}`，不接受其他字段；成功 `201`，响应与运维接入包相同（ZIP 以 base64 返回，只返回一次）。超过任一上限 `409`，签发失败 `503` |
| `DELETE /admin/v1/nodes/:node_id` | owner/admin。先调 Registry `DisableNode`（同时经名册断开现有连接），成功后标记删除并返回 `204`；Registry 失败返回 `503`，行保持不变。已删除、非本商户或不存在的返回 `404` |

- **存储**：`tenant_nodes` 表（基础迁移 `0012_tenant_nodes.sql`，PostgreSQL 与 MySQL 各一份），索引 `(tenant_id, created_at)`。删除只标记 `revoked_at`/`revoked_by`，行保留给每日上限计数。归属以 node_id 为准，这张表只用于列表、计数与审计。
- **生成顺序**：检查两个上限 → 写行 → 签发令牌并打包；签发失败时删除这一行（用不随请求取消的 context）。上限是先计数再写入，并发生成时可能超出并发数量，与专属节点上限的取舍相同。
- **计费**：Gateway 只在请求跑在 `tnode.` 节点上时给用量记录附 `node_id`；`POST /internal/v1/usagerecords` 接受可选的 `node_id`，节点所有者等于记录所属商户时费用记为 0（仍写扣费行，重放仍为 0）。只附自有节点的 id，未使用本功能的部署推送内容不变。余额耗尽（`402`）的预付商户仍被拦在 Gateway 前门，不能改为只用自有节点继续服务。
- **运维权限**：平台运维可以在节点管理里停用、设维护，但不能把商户自有节点绑定给其他商户（见上一节）。Console 专属节点页把它们显示为只读。
- **审计**（租户范围）：`node.tenant.create`（详情为 `expires_at`）、`node.tenant.revoke`，不记令牌与接入包。
- **租户模型页**：`GET /admin/v1/models` 按 `Permits` 过滤，其他商户的自有节点上的服务不出现；本商户自有节点上的服务不受模型授权收窄（`TenantModelCatalog.FilterExcept`）。
- **模型授权**（2026-11-02）：商户在自有节点上提供的模型不受平台/租户模型授权列表限制，Gateway 把这类请求限定派发到该商户自己的节点，见 [Gateway STATUS「模型授权」](../aiServeWeaveGateway/STATUS.md#模型授权)。授权列表只约束共享与专属节点。
- **升级顺序**：本功能默认开启，地址一填就生效。Registry（保留前缀检查）、控制面、全部 Gateway 都升级之后，才能让它生效（填地址）；分批升级时先把 `Enabled` 设为 `false`。旧版 Gateway 不认识 `tnode.` 归属，会把自有节点当作共享节点派给所有商户。
- **验证范围**：权限矩阵、上限与 24 小时窗口、签发失败回滚、删除（含 Registry 故障、重复删除、跨商户）、`Permits` 判断、Registry 前缀拒绝、Gateway 调度与 `/v1/models` 隔离、计费免扣、e2e 接口形状与配置校验都有默认测试。`0012` 迁移还没有在真实 PostgreSQL 或 MySQL 上跑过，真实 Agent 用商户接入包注册也还没有验收。

### Agent 安装兑换码

一行命令安装 Agent 用的一次性兑换码（任务见 [.scratch/agent-one-line-install](../../.scratch/agent-one-line-install/spec.md)）。控制面只负责签发与兑换；引导脚本与公开下载入口由 Gateway 提供（见 [Gateway STATUS](../aiServeWeaveGateway/STATUS.md#agent-公开安装入口agent)），Console 的「添加节点」面板（运维 `/operator/agent-enrollment`、商户 `/console/nodes`）调用上面两条签发接口。部署与启用步骤见 [部署说明](../../deploy/README.md#已有部署启用一行命令安装)。

**兑换码**：20 位 Crockford Base32（100 bit，`crypto/rand`），显示为 `XXXX-XXXX-XXXX-XXXX-XXXX`；规范化为去 `-`、转大写，其他字符拒绝。数据库只存规范化后的 SHA-256，不存明文码，也不存任何 Registry 令牌：令牌在兑换时才铸造，库泄露得不到可用于接入节点的东西。

| 配置 `AgentInstall` | 默认 | 含义 |
| --- | --- | --- |
| `PublicURL` | 空 | 平台站点 HTTPS 根地址（无路径、用户信息、查询），随签发响应返回为 `install_base_url`。为空时两条签发接口不挂载；非空要求 Registry 配置齐全，否则拒绝启动 |
| `RedeemPerMinute` | `60` | 兑换与 CA 两条接口的部署级每分钟上限，0 视为默认值，上限 10000 |

兑换与 CA 两条内部接口只要求 `Registry.Addr`/`AdminToken`/`CACertFile` 配置齐全即挂载，与 `PublicURL` 无关。字段刻意不标 `optional`，理由同 `TenantNodes`。

| 接口 | 守卫 | 说明 |
| --- | --- | --- |
| `POST /operator/v1/agent-install-codes` | 平台会话 | `{registry_addr, gateway_addr, ttl_minutes: 15..1440, credential}`；`credential` 为 `code`（默认）或 `token` |
| `POST /admin/v1/nodes/install-codes` | 租户会话 owner/admin | `{ttl_minutes, credential}`；仅在 `TenantNodes` 生效时挂载，先写 `tenant_nodes` 行并计入 `MaxPerTenant`/`MaxCreatesPerDay`，签发失败再删除该行；地址取自 `TenantNodes` |
| `POST /internal/v1/agent-install/redeem` | `InternalToken` | `{code}` → `{node_id, registry_addr, gateway_addr, ca_pem, ca_sha256, bootstrap_token, token_expires_at}` |
| `GET /internal/v1/agent-install/ca` | `InternalToken` | `{ca_pem, ca_sha256}`，供令牌直写方式核对 CA 指纹 |

- **签发响应**（`201`，`Cache-Control: no-store`，只返回一次）：`code` 方式含 `code`、`node_id`、`expires_at`、`install_base_url`；`token` 方式不写兑换码行，直接铸造令牌并返回 `bootstrap_token`、`ca_sha256`、两个地址。
- **兑换**：先用一次条件更新（`redeemed_at IS NULL AND expires_at > now`）占有这个码，因此并发兑换只成功一次；商户码再检查 `tenant_nodes` 未删除；然后铸造 15 分钟令牌，失败时用不随请求取消的 context 复位 `redeemed_at` 并返回 `503`，持有者可在过期前重试。未知、格式错误、已兑换、已过期、节点已删除统一回答 `404 invalid_code`，不区分原因。
- **限流**：`redeemgate` 与 `signupgate` 同构（部署级 Redis 固定窗口，窗口一分钟）；超限 `429` 加 `Retry-After`，Redis 故障 `503`（fail-closed）。不按 IP 限流：Gateway 之前的代理没有可信代理配置。
- **存储**：`agent_install_codes` 表（基础迁移 `0013_agent_install_codes.sql`，PostgreSQL 与 MySQL 各一份），主键 `code_hash`。过期的行目前不清理。
- **审计**：`node.install_code.create`（详情为 `credential` 与 `expires_at`）、`node.install_code.redeem`；商户码记在对应租户，运维码记在 `platform`。不记兑换码与令牌。
- **验证范围**：生成与规范化、兑换成功/重复/过期/未知/节点已删除、铸造失败复位、并发兑换只成功一次（`-race`）、限流 `429`/`503`、审计不含码与令牌、商户限额与签发失败回滚、两种方言迁移 SQL 的列检查、配置校验都有默认测试。`0013` 迁移还没有在真实 PostgreSQL 或 MySQL 上跑过，没有 Gateway 转发与真实 Agent 的端到端验收。

### 租户自助注册

`POST /admin/v1/auth/signup` 让任何人创建一个租户及其 owner，请求体 `{"tenant_name","email","password"}`，成功返回 `201` 与 `CreateTenantResponse`（不含会话，调用方随后用同一组凭据登录）。该路由始终挂载、完全开放：新租户立即为 active，没有审批也没有邀请码。注册相关的取值都写在代码里，不可配置：

| 常量 | 值 | 含义 |
| --- | --- | --- |
| `signupgate.MaxPerHour` | `30` | 全部署每个整点小时的注册尝试上限，在共享 Redis 中计数（`aisw:signup:window:<小时序号>`），成功与否都计入 |
| `logic.DefaultTenantLimits` | `1200` / `100000000` / `16` | 新租户的起步配额（请求/分钟、token/分钟、并发，含义同 `common/quota`），与 BootstrapToken 路径相同。已有租户保留原配额，之后 owner/admin 可自行调整 |

可配置的只有 `TrustedProxies`（默认空）：可采信其 `X-Forwarded-For` 的对端（IP 或 CIDR），见「注册 IP」。

比 BootstrapToken 路径多出的校验：租户名 1–128 字符；邮箱必须是不带显示名的单个地址（`net/mail`），不超过 255 字节；密码至少 8 个字符（`logic.MinSignupPasswordLength`，只约束自助注册）。邮箱已被占用时在写租户行**之前**返回 `409`，陌生人无法靠重放别人的地址堆出无 owner 的租户；检查与插入不是原子的，同一地址的并发注册仍可能留下一个惰性的孤立租户。审计动作为 `tenant.signup`，行为人是新 owner。

状态码：`201` 成功、`400` 输入不合法或请求体有未知字段、`409` 邮箱已注册、`429` 超过每小时上限（带 `Retry-After: 3600`）、`503` 连不上 Redis（拒绝而不是放行）。

**注册 IP。** 自助注册的来源 IP 写入 `users.signup_ip`（base `0024`），注册审计 `tenant.signup` 的 `ip` 是同一个值；BootstrapToken 与 owner 添加的用户、以及升级前的用户为空。该列只存库，任何接口都不返回。Console 的 `/api/signup` 把收到的 `X-Forwarded-For` 原样带给控制面，控制面只在 TCP 对端属于 `TrustedProxies` 时采信：从链的右端往左，取第一个不属于可信代理的地址。未配置 `TrustedProxies` 时行为不变，经 Console 注册记下的是 Console 的地址。Console 直接暴露（前面没有会追加该头的反向代理）时，访客可以伪造它。

**邮箱验证码与平台邮件发送（2026-12-13）。**

**配置。** 发信设置由平台运维在 Console `/operator/email` 配置，不在 YAML 中，存于单行表 `email_settings`（base `0028_email_settings`，`id` 固定为 1）。

运维端点只允许平台会话访问：

- `GET /operator/v1/email`：返回 `{available, settings}`，其中 `settings` 不含密钥，只有 `has_secret`。Brevo 另带 `secret_last4`；SMTP 密码不保存末四位。
- `PUT /operator/v1/email`：保存设置，见下文。
- `DELETE /operator/v1/email`
- `POST /operator/v1/email/test`：请求体 `{"to"}`，用已保存的设置发信，无论是否启用。服务商接受时返回 `204`，未保存时 `404`，服务商拒绝或连不上时 `503`。

`PUT` 的请求体为：

```
{enabled, provider, sender_email, sender_name, secret?, smtp_host, smtp_port, smtp_username, smtp_security}
```

`provider` 取 `brevo` 或 `smtp`；`smtp_security` 取 `starttls`、`tls` 或 `none`。填写了 `smtp_username` 时，`smtp_security` 不能是 `none`。不登录的 SMTP 中继不需要密钥。

**留空密钥的规则。** 省略 `secret` 时，只有服务商相同（SMTP 还要求主机与登录名都相同）才保留原密钥。否则返回 `secret_required`，防止一次保存把已存的密钥发往新主机。

**保存失败的响应**为 `400`，请求体 `{code, field}`：`code` 是 `invalid_email_settings` 或 `secret_required`，`field` 是第一个出问题的字段。Console 只把这两个字段转交浏览器。

保存、删除与测试发送都写平台审计：`email_settings.update`、`email_settings.delete`、`email_test.send`。审计详情只记服务商、主机与发件人。

**密钥存储。** 密钥用 `featureSecrets` 从 `Auth.AccessSecret` 派生的主密钥（用途 `aisw-email-master-key/v1`）以 AES-GCM 加密，AAD 为 `aisw-email-settings/v1`。轮换 `AccessSecret` 后已保存的密钥无法解密，后果有三：

- 测试发送与发码返回 `503`；
- 已启用时注册会因发不出验证码而失败；
- 保存时也不能留空，须重新填写密钥。

**注册流程。** 已保存且已启用时，注册必须先经 `POST /admin/v1/auth/signup/code`（公开，请求体 `{"email"}`）收到 6 位验证码，再在注册请求体中带 `verification_code`。公开的 `GET /admin/v1/auth/signup/options` 返回 `{"email_verification": bool}`，并带 `Cache-Control: no-store`，Console 每次渲染注册页和每次注册时都会查询它。未保存或未启用时，发码路由返回 `404`，注册忽略该字段，行为与之前一致。

**发信实现**（`internal/mailer`，只用标准库）：

- **Brevo**：调用 `POST https://api.brevo.com/v3/smtp/email`，超时 7 秒。
- **SMTP**：用 `net/smtp`。设为 `starttls` 时，服务器不支持 STARTTLS 就拒绝发送，不降级为明文；仅在填写了登录名时使用 PLAIN 认证。邮件为 multipart/alternative，quoted-printable 编码，并检查头注入。

两者的错误都只保留服务商的状态码或应答码，不包含收件人与密钥。正文为代码内置的中英双语 HTML 与纯文本。

**验证码存储**（`internal/signupcode`，共享 Redis）：键 `aisw:signup:code:<sha256(邮箱)>` 保存 `sha256(邮箱 + 验证码)` 与剩余次数，邮箱和验证码都不以明文落库。比对与扣次在同一个 Lua 脚本内完成。

| 常量 | 值 | 含义 |
| --- | --- | --- |
| `signupcode.TTL` | 10 分钟 | 验证码有效期；重新发送会替换旧码 |
| `signupcode.MaxAttempts` | `5` | 同一验证码最多容忍的错误次数，用完即作废 |
| `signupcode.Cooldown` | 60 秒 | 同一邮箱两次发码的最短间隔（`aisw:signup:cooldown:<sha256>`，`SET NX`） |
| `signupcode.MaxSendsPerWindow` | `100` | 全部署每个整点小时最多发码数（`aisw:signup:send:window:<小时序号>`） |

**发码状态码：**

| 状态码 | 含义 |
| --- | --- |
| `204` | 已交给服务商 |
| `400` | 邮箱不合法 |
| `404` | 未启用邮件发送 |
| `409` | 邮箱已注册，不发信 |
| `429` | 冷却中（`Retry-After: 60`），或超过每小时发送上限（`Retry-After: 3600`） |
| `503` | Redis 或服务商失败。服务商拒绝时撤销该验证码与冷却，可立即重试 |

**注册新增 `422`**：验证码缺失、错误、过期或已用。验证码在租户名、邮箱、密码与邮箱占用检查都通过之后才消耗；如果之后建租户失败，验证码同样已经用掉，需要重新获取。每小时注册上限 `signupgate` 仍在验证码检查之前计数。

**验证情况：**

- `mailer`：httptest 假 Brevo，以及进程内自签名证书的假 SMTP（STARTTLS、TLS 直连、拒绝降级、`550` 只留应答码、头注入）。
- `signupcode`：内存实现，以及临时 Redis 7 上的 live 用例（`AISW_REDIS_TEST_ADDR`）。
- `logic`：密钥保留规则、校验、仅平台、测试发送失败。
- `gormstore`：临时 MySQL 8.4 与 PostgreSQL 18 上的迁移、结构漂移检查，以及 `email_settings` 读写的 live 用例。
- e2e：「运维保存 Brevo → 发码 → 从假 Brevo 取码 → 注册 → 登录」。

以上全部通过。**尚未用真实 Brevo 账号、发件域名或真实 SMTP 服务器验收。**

**已知取舍。** 上限是全部署范围而不是按来源地址：未配置 `TrustedProxies` 时，经 Console 注册的对端永远是 Console 自己，按地址限流只会是同一个全局上限换个名字。代价是攻击者可以用垃圾注册耗尽当小时的额度，让真实用户暂时注册不了。`409` 会告诉调用方该邮箱已注册，这是注册表单说明失败原因的代价，用它枚举账户的速度同样受每小时上限约束。BootstrapToken 路径（`POST /admin/v1/tenants`）不受上限影响，起步配额同样是 `logic.DefaultTenantLimits`。

### 角色能做什么

以代码为准（`logic.Service` 的各方法），不是概括：

| 操作 | owner | admin | member |
| --- | --- | --- | --- |
| 创建用户 | 可以 | 否（403） | 否（403） |
| 读用户列表 | 可以 | 可以 | 可以 |
| 重置他人密码、改角色、禁用/启用、撤销他人会话 | 可以（不能作用于自己） | 否（403） | 否（403） |
| 修改自己密码、撤销自己全部会话、退出当前会话 | 可以 | 可以 | 可以 |
| 创建 API Key | 可以 | 可以 | 否（403） |
| 吊销 API Key | 本租户任意 | 本租户任意 | 仅自己创建的（其余 404） |
| 永久删除 API Key（`DELETE /admin/v1/apikeys/:id/permanent`） | 本租户任意 | 本租户任意 | 仅自己创建的（其余 404） |
| 读 Key 列表 | 可以 | 可以 | 可以（本租户全部的展示信息） |
| 读配额 | 可以 | 可以 | 可以 |
| 写配额 | 可以 | 可以 | 否（403） |
| 读审计 | 可以 | 可以 | 可以 |

**角色不允许的操作返回 403，资源不存在或跨租户返回 404。** 两者不是同一件事：403 说的是「你这个角色不能做这件事」，404 说的是「没有这个东西，或者它不属于你」。跨租户、不存在的 id、以及 member 吊销他人 key，都收敛到 404 —— 能分辨「存在但不属于你」与「不存在」的调用方，可以据此枚举出别人的 id。

**吊销不是幂等的。** `RevokeAPIKey` 匹配的是一行仍处于 active 的记录，因此对一个已被吊销的 key 再吊销一次会得到 404，与「别人租户的 key」「从不存在的 id」同码。调用方无法区分这三者，正确的应对是重新读取列表。

### 列表分页

`/admin/v1/users`、`/admin/v1/apikeys`、`/admin/v1/audit` 都返回信封而不是裸数组：

```json
{ "items": [ ... ], "next_cursor": "eyJ..." }
```

- `next_cursor` 缺席即表示这是最后一页。**没有总数**：每页都统计整张表是最先变慢的那种查询，而总数在渲染出来时本就已经过期。
- 分页是 keyset 而不是 offset，游标基于 `(created_at, id)`，排序固定为两者的倒序。这些列表在被读取的同时也在被写入（审计尤其如此），用 offset 会随着新行插入而跳过并重复一些行，且悄无声息。
- `limit` 默认 50、上限 200，超过按上限截断而不是报错；非数字按默认值处理。游标无法解码时返回 400。
- 筛选参数：用户接受 `role` 与 `q`（匹配 email 或姓名）；Key 接受 `status` 与 `q`（匹配名称或 display，**绝不匹配哈希**）；审计接受 `action`、`actor_id`、`since`、`until`（RFC 3339，含左端不含右端，颠倒或为空的窗口返回 400）。
- 游标未签名，这是刻意的：它指出的位置属于一份调用方本来就有权读取的列表，且每个查询依然按租户限定范围。改动它至多把读取者移到自己租户的另一些行上。

## 机群清单（运维视图）

`GET /operator/v1/nodes` 与 `GET /operator/v1/models` 返回整个机群的节点与模型部署。它们**只在配置了 `Fleet` 时才挂载**——没有配置的部署是根本没有这两条路由，而不是有两条回答「未配置」的路由。

`GET /operator/v1/nodes?gateway=default` 仅读取 `Fleet.Gateways` 中第一个 Gateway 的节点、运行时与模型观测，供 Console 当前 Gateway 模型页使用；也可将 `gateway` 设置为清单中的一个完整地址。选择值严格匹配已配置地址，未知值返回 404，不请求任意 URL。`replicas` 只含所选 Gateway，并在各副本的 `local_runtimes` 中保留该 Gateway 本机发现的服务、健康状态与模型，不并入 Agent 节点；未支持此字段的旧 Gateway 仍可读取。读取失败时 `partial=true`，节点列表为空，不能当作“没有连接”。省略参数仍合并整个机群，其他接口不变。

```yaml
Fleet:
  Gateways: ["http://gateway-1:8091", "http://gateway-2:8091"]
  GatewayToken: "${AISW_GATEWAY_ADMIN_TOKEN}"   # 与各 Gateway 的同名变量一致
  Timeout: 3s
```

**为什么不放在租户会话组里。** 节点是所有租户共用的基础设施：任何租户的请求都可能被路由到任何节点，而节点身上没有租户维度可供过滤。放进租户会话组，就意味着每个租户的管理员都能读到整个机群的节点 ID、标签、GPU 型号与已加载模型。因此它用自己的路径前缀，无论将来租户角色如何调整都够不到。

**守卫是 `requirePlatformSession`，不是共享密钥（STATUS.md 的 P01）。** 此前这里还有第三把共享密钥 `Fleet.OperatorToken`（`InternalToken` 授权 Gateway 问 key，复用它会让任何 Gateway 也能读到整个机群，因此另起一把）；P01 引入平台运维身份后，这把密钥已移除——「谁能读机群」现在由一名登录的平台运维决定，且能记入审计，不再是「谁拿到了这份密钥」。升级到本版本的部署需要改为先创建平台运维账户（见下）。

**聚合是局部的，且明说这一点。** 每个 Gateway 副本只知道连到它自己身上的节点，所以「有哪些节点」有 N 个局部答案、没有权威答案。本服务向全部副本并发发问并合并结果：

- 同一个 Agent 连到多个副本时只出现一次；展示的视图取自「认为它在线」的那份，同等条件下取心跳更新的那份，而 `replicas` 保留所有报告过它的副本。
- 响应里有三个时间与状态字段：`collected_at`（本服务发问的时刻）、每个副本各自的 `generated_at`（它查看自己节点表的时刻），以及 `partial`。**某个副本没作答不会让列表悄悄变短**——它会成为 `replicas` 里一条具名的失败，错误取自封闭集合 `unreachable` / `timeout` / `unauthorized` / `malformed`，绝不透传传输层文本（那会点出内部网络的主机与端口，而这份文档正在前往浏览器）。
- 模型目录由同一次读取推导，不额外往返：一个机群的第二个视图若单独再读一次，两者就会彼此矛盾。目录里的是**后端上报的模型 id**，不是调用方可用的名字——别名由独立路由版本 API 管理（P02）；机群模型目录仍只表示后端观测，不能代替路由期望状态。

## 节点写路径：审批、禁用、维护（P01）


### Agent 接入材料下载

新增平台会话保护的 `GET /operator/v1/agent-enrollment`（公开 CA PEM 与文件 SHA256）和 `POST /operator/v1/agent-enrollment`（新节点接入包，201 JSON，ZIP 以 base64 返回）。POST 只接受 `registry_addr`、`gateway_addr`、`ttl_minutes`（15–1440）；外部地址仅用于包内说明，不作为服务端网络目标。随机生成新 node ID 后调用已有 Registry `TokenAdmin.MintToken` 签发绑定令牌，不允许请求指定既有 node ID。包内仅有公共 CA、一次性令牌、连接元数据与跨平台安装说明，程序与安装脚本由匹配版本发行包另行提供。

复用已有 Registry 客户端与 `CACertFile`，最多读取 64 KiB、仅接受有效 CA CERTIFICATE PEM，拒绝私钥和其他内容；不读取 CA 私钥。未配置证书时接口返回不可用。成功生成后沿用平台审计语义，记录 `node.enrollment.create`、node ID 与到期时间，不记录令牌或压缩包；读操作不写审计。下载不持久化，不提供历史包查询；请求丢失不会自动重发，令牌至到期或消费前仍有效。默认测试覆盖权限拒绝、审计脱敏、令牌绑定、文件权限、摘要与非法 CA/地址/TTL 拒绝；真实外部节点接入仍需部署后验收。


节点身份的账本权威在 Registry（`internal/identitystore`），本服务不复制一份，只做转发加审计：

```yaml
Registry:
  Addr: "registry:9090"
  CACertFile: "/etc/aiserveweave/registry-ca.pem"   # 留空则信任宿主机根证书库，自签 CA 通常需要设置
  AdminToken: "${AISW_REGISTRY_ADMIN_TOKEN}"        # 与 Registry 的 -admin-token-file 一致
  Timeout: 5s
```

`Registry` 独立于 `Fleet` 配置——审批/禁用/维护不依赖任何 Gateway 读取路径，只在 `Registry.Addr`/`AdminToken` 都配置时才挂载：

| 端点 | 对应 Registry `TokenAdmin` 方法 |
| --- | --- |
| `GET /operator/v1/nodes/states` | `ListNodeStates` |
| `POST /operator/v1/nodes/:id/approve` | `ApproveNode` |
| `POST /operator/v1/nodes/:id/disable` | `DisableNode` |
| `POST /operator/v1/nodes/:id/enable` | `EnableNode` |
| `POST /operator/v1/nodes/:id/maintenance` | `SetMaintenance` |
| `DELETE /operator/v1/nodes/:id/maintenance` | `ClearMaintenance` |
| `DELETE /operator/v1/nodes/:id` | `DeleteNode`；`tnode.` 商户自有节点的数据行同时标记删除，审计动作 `node.delete` |

全部由 `requirePlatformSession` 守卫，且只在 Registry 调用成功后才写一条 `audit_logs`（`TenantID=model.PlatformScope`，`ActorID` 是平台运维的 id）——失败的调用不留痕迹，理由与 `Service.audit` 的既有约定相同：一个没发生的动作不该被记成发生过。`internal/registryclient` 是本服务第一个说 gRPC 的包，鉴权方式（纯 TLS + metadata 里的 Bearer admin token）照抄 Registry 自己 CLI 客户端已经在用的写法，不引入 mTLS。

## 模型拉取转发（P2 模型分发子任务二的控制面转发层）

按名字触发/查询一个节点模型拉取的两个 Gateway 端点（`-model-pull-addr`）只在触发到达它连接的那个 Gateway 副本时才有效——隧道设计"每个副本只服务连到自己身上的节点"的既有约束同样适用于它。运维不该需要事先知道某个 `node_id` 连在哪个副本上，因此本服务在此基础上加了一层转发：

```yaml
ModelPull:
  Gateways: ["http://gateway-1:8092", "http://gateway-2:8092"]
  GatewayToken: "${AISW_GATEWAY_MODEL_PULL_TOKEN}"   # 与各 Gateway 的同名变量一致
  Timeout: 3s
```

`ModelPull` 独立于 `Fleet` 与 `Registry`：它指向的是 Gateway 另一个独立的写监听器（不是 `Fleet.Gateways` 指向的只读 `-admin-addr`），只在 `ModelPull.Gateways`/`GatewayToken` 都配置时才挂载：

| 端点 | 行为 |
| --- | --- |
| `POST /operator/v1/nodes/:id/model-pulls` | 并发向每个已配置副本的 `-model-pull-addr` 下发一次按名字触发；只要有一个副本报告该 `node_id` 已连接就算下发成功（202），Agent 的 `Puller.Trigger` 对同一个名字是幂等的，所以一个连到多个副本的节点收到两次触发是无害的——这也是本层选择"并发下发给全部副本"而不是"先找出是哪个副本再单独下发"的原因：前者不需要一次额外的查找往返 |
| `GET /operator/v1/nodes/:id/model-pulls` | 并发向每个已配置副本读取状态；节点连到多个副本时，取其中更新时间最新的那一份回复——与机群清单"心跳更新的胜出"是同一条"最新证据胜出"规则，见下 |

两个端点在没有任何已配置副本报告该 `node_id` 已连接时都答 404；未配置 `ModelPull` 的部署根本没有这两条路由，不是有两条回答"未配置"的路由——与机群清单、节点写路径同一先例。触发端点由 `requirePlatformSession` 守卫，且只在确有副本报告已连接、成功下发后才写一条 `audit_logs`（`TenantID=model.PlatformScope`，`Detail` 记录本次触发的名字列表）；状态查询端点是纯读取，直接调用 `ctx.ModelPullRouter`、不经过 `logic.Service`、不写审计——与机群清单的 `listFleetNodes` 是同一种切分，一次读取除了路由自身已带的会话守卫之外没有更多需要记录的东西。

**实现在 `internal/modelpullrouter`，不是 `internal/fleet` 的扩展。** 机群清单聚合器解决的是"合并 N 个副本各自的完整清单"；这里要解决的是"一个具体 `node_id` 归哪个副本管"，且答案可能同时是好几个副本（Agent 为冗余同时维持到多个副本的连接）。与其为此在 `fleet.Aggregator` 现有的按 `-admin-addr` 索引的账本之外，再穿一份按 `-model-pull-addr` 索引的映射，不如让每个副本在同一次往返里各自回答"我这里有没有这个节点"（404 表示没有）——`modelpullrouter.Router` 就是做这件事的一个独立、结构对称的小组件，`Trigger`/`Status` 都是"并发问全部副本、按结果合并"的同一种形状。副本级失败（不可达/超时/未授权/响应畸形）同样收敛成固定代号，从不透传传输层文本，与机群清单的 `ReplicaStatus.Error` 同一纪律。

## ComfyUI Managed 转发（P2 ComfyUI Managed Docker 部署子任务三，控制面转发层）

对一个节点本地已声明的那一个 Managed ComfyUI 实例施加 start/stop/restart 生命周期动作、并读回其容器状态的两个 Gateway 端点（`-comfyui-managed-addr`），与模型拉取的 `-model-pull-addr` 同一约束：只在触发到达它连接的那个 Gateway 副本时才有效。这里补的是与模型拉取完全对称的一层转发：

```yaml
ComfyUIManaged:
  Gateways: ["http://gateway-1:8093", "http://gateway-2:8093"]
  GatewayToken: "${AISW_GATEWAY_COMFYUI_MANAGED_TOKEN}"   # 与各 Gateway 的同名变量一致
  Timeout: 3s
```

`ComfyUIManaged` 独立于 `Fleet`、`Registry` 与 `ModelPull`：它指向的是 Gateway 第四个独立的写监听器，只在 `ComfyUIManaged.Gateways`/`GatewayToken` 都配置时才挂载：

| 端点 | 行为 |
| --- | --- |
| `POST /operator/v1/nodes/:id/comfyui-managed` | 并发向每个已配置副本的 `-comfyui-managed-addr` 下发一次动作触发（`{"action": "start"\|"stop"\|"restart"}`）；只要有一个副本报告该 `node_id` 已连接就算下发成功（202）——一个 Agent 进程今天最多管理一个 Managed 实例，因此这里同样选择"并发下发给全部副本"而不是"先找出是哪个副本再单独下发" |
| `POST /operator/v1/nodes/:id/comfyui-managed/custom-nodes` | 并发向每个已配置副本下发一次按名字的自定义节点安装触发（`{"name": "..."}`，STATUS.md 的 P2 ComfyUI Managed Docker 部署子任务四）；同一"任一副本报告已连接即算下发"规则，不携带仓库 URL |
| `GET /operator/v1/nodes/:id/comfyui-managed` | 并发向每个已配置副本读取状态；节点连到多个副本时，取其中更新时间最新的那一份回复——与模型拉取、机群清单同一条"最新证据胜出"规则；响应的每个实例新增 `custom_nodes`（该实例上报已安装的自定义节点名+版本） |

三个端点在没有任何已配置副本报告该 `node_id` 已连接时都答 404；未配置 `ComfyUIManaged` 的部署根本没有这几条路由，不是有几条回答"未配置"的路由——与模型拉取、机群清单、节点写路径同一先例。两个写端点均由 `requirePlatformSession` 守卫，且只在确有副本报告已连接、成功下发后才写一条 `audit_logs`（`TenantID=model.PlatformScope`，`Detail` 分别记录本次触发的动作名或安装的节点名，审计代号分别为 `model.ActionComfyUIManagedTrigger`、`model.ActionComfyUIManagedCustomNodeInstall`）；状态查询端点是纯读取，直接调用 `ctx.ComfyUIManagedRouter`、不经过 `logic.Service`、不写审计——与模型拉取的读取端点同一种切分。

**实现在 `internal/comfyuimanagedrouter`，与 `internal/modelpullrouter` 形状对称但不共用代码。** 两者要解决的问题相同（一个具体 `node_id` 归哪个副本管），但线上请求/响应格式不同——一个是封闭的 `Action` 字符串，另一个是名字列表；一个报告容器实例，另一个报告命名拉取——这层差异让共用代码的收益小于维护一层泛化抽象的代价，因此按仓库一贯的"重复优于早熟抽象"选择独立实现。

## 托管供应商远程下发

商户与平台运维在 Console 为节点填写托管接口（`openai`、`deepseek`、`openai_compatible`、`anthropic` 等）与 Key，本服务加密保存并经 Gateway 下发到 Agent（2026-11-02，代码已交付，默认测试通过，未经真实环境验收）。安全模型见 [托管供应商说明「控制面远程下发」](../../common/runtime/hosted/README.md#控制面远程下发)。

```yaml
RemoteProviders:
  Gateways: ["http://gateway-1:8094", "http://gateway-2:8094"]   # 各副本的 -remote-providers-addr
  GatewayToken: "${AISW_GATEWAY_REMOTE_PROVIDERS_TOKEN}"         # 与各 Gateway 的同名变量一致，至少 32 字符
  MasterKey: "${AISW_PROVIDER_MASTER_KEY}"                      # 32 字节，十六进制或 base64；也可改用 MasterKeyFile 指向文件，二选一
  Timeout: 3s
  ReconcileInterval: 1m
```

任一字段出现即视为开启，此时 `Gateways`、`GatewayToken`、`Registry` 配置与 `MasterKey`/`MasterKeyFile` 二者之一都必须齐全，否则拒绝启动；未配置时下列路由都不挂载。Docker 部署默认开启：`deploy/install.sh` 与 `upgrade.sh` 生成两个密钥并补上配置块（见 [部署说明](../../deploy/README.md#托管供应商远程下发)）。主密钥用 AES-256-GCM 静态加密 Key，AAD 绑定 node_id 与运行时 ID，密文挪到别的行就解不开；**主密钥丢失后已保存的 Key 全部不可读，本期不提供轮换**。

| 端点 | 守卫与范围 |
| --- | --- |
| `GET /admin/v1/nodes/:node_id/providers` | 租户会话（owner/admin/member），只限本商户未删除的 `tnode.` 节点；挂在 `TenantNodes` 开启时 |
| `PUT`/`DELETE /admin/v1/nodes/:node_id/providers/:runtime_id` | 同上，仅 owner/admin |
| `GET`/`PUT`/`DELETE /operator/v1/nodes/:id/providers[/:runtime_id]` | `requirePlatformSession`，只限非 `tnode.` 的平台节点 |

- **本机 CLI 与本地推理服务（2026-12-06，代码已交付，默认测试通过，未验收）。** 同一组端点也接受 `claude`、`codex` 等本机 CLI 与 `ollama`、`vllm` 等本地推理服务，规则见 [控制面远程下发「本机 CLI 与本地推理服务」](../../common/runtime/hosted/README.md#本机-cli-与本地推理服务)。`PUT` 体新增 `account_dir`（仅 codex/claude）；这两类可以不带 `api_key`，此时 `key_ciphertext` 存空串；列表项新增 `account_dir`、`has_key`。迁移 `0026_node_provider_account_dir.sql`（两套数据库）新增 `account_dir` 列；尚未在真实数据库上执行。审计 `host=` 对 CLI 记为 `local`。
- **请求与响应。** `PUT` 体为 `{kind, base_url, api_key?, models}`。`api_key` 只写不读：省略表示保留原值，但 `kind` 或 `base_url` 变化时必须重填（防止把旧 Key 发往新端点）。列表返回 `{version, connected, report?, items:[{id, kind, base_url, models, key_last4, updated_by, updated_at, state}]}`，`key_last4` 对短于 12 字符的 Key 为空；写入返回 `{item?, version, delivered}`。校验复用 `common/remoteprovider.ValidateProvider`（`remote-` 前缀、托管种类、https 公网端点）；每节点最多 32 个，超出答 409。
- **整份、带版本。** 表 `node_providers`（主键 node_id + runtime_id）保存配置与密文，`node_provider_versions` 为每节点保存单调递增版本；每次写入在同一事务内加锁递增版本。写入成功后同步尝试下发，`delivered=false` 只表示节点当前不在线或下发失败，由对账补齐。
- **封装给谁。** `internal/remoteproviderrouter` 并发询问各副本，取得该节点连接所用证书的公钥（Gateway 从 mTLS 对端取得）；本服务只采用指纹与 Registry `ListNodeStates.key_fingerprint` 一致的那一把，节点被禁用或待审批时不下发。随后整份打包、HPKE 封装并推送到所有报告已连接的副本，Agent 对重复的同一版本不做处理。
- **对账。** 每 `ReconcileInterval` 遍历有版本的节点：节点回报的 `applied_version` 已追上，或在当前版本上回报 `disabled`（仍带开关且未开启的旧版 Agent，升级重启后回报重置）时跳过，其余重发。证书续期后的 `open_failed` 也由这一步用新公钥重发。
- **审计。** 写入与删除分别记 `node.provider.update`、`node.provider.delete`，`Detail` 只有 `kind=` 与端点主机名，从不包含 Key、完整 URL 或模型列表；平台写入记在 `model.PlatformScope` 下。

迁移为 `0014_node_providers.sql`，PostgreSQL 与 MySQL 两套都有（MySQL 的 `models_json` 用 `MEDIUMTEXT`）；尚未在真实数据库上执行。

## 平台运维身份（P01）

平台运维与租户用户是两张分开的表（`platform_operators`，不是 `TenantID` 留空的 `users`）与两条分开的登录入口：

- `POST /admin/v1/platform/operators`：引导创建账户，复用与 `POST /admin/v1/tenants` 相同的 `BootstrapToken`——两者都是背后尚无已登录用户的操作，没有理由再引入一把含义相同的密钥。
- `POST /admin/v1/platform/auth/login`：签发一个会话令牌，`Claims.TenantID` 固定为哨兵值 `"platform"`（`model.PlatformScope`）、`Claims.Role` 固定为 `"platform_operator"`。之所以能用同一个 `token.Issuer`、不必新起一套签发器：真实租户 id 永远以 `NewID(PrefixTenant)` 生成、必定带 `tnt_` 前缀，字面量 `"platform"` 永不会与之相撞，因此这两个字符串已经足够把两种会话彼此分开，也彼此隔离——`requireSession` 会拒绝一个携带 `PlatformScope` 的令牌，`requirePlatformSession` 只接受它，双向都不允许对方蒙混过关。

## 用户与会话生命周期（P05）

Redis 现在是会话的权威来源而不是可选缓存：JWT 必须带随机 `sid`，每个受保护请求既验 JWT，也要求 Redis 中存在身份、租户/范围和角色完全一致的记录。旧版无 `sid` JWT 在升级时统一失效。每账户最多 20 个会话，第 21 个挤掉最早到期者；退出只撤销当前会话，改密、重置密码、改角色与禁用会先关闭短期登录门并撤销全部会话，再写数据库，避免并发登录穿过变更窗口。Redis 不可用时登录与管理请求 fail closed 为 `503`，不降级成只验 JWT。

租户 owner 可管理其他用户；不能禁用/降级自己，数据库事务与行锁保证并发操作也不会留下零个有效 owner。禁用用户在同一数据库事务里把其全部 active API Key 置为 revoked；重新启用不会恢复 Key。owner 也可硬删除其他用户（`DELETE /admin/v1/users/:id`）：与禁用相同地先关门撤销全部会话，再在同一事务里吊销其 active API Key、删除 `users` 行并写入 `user.delete` 审计（detail 记录被删 email）；删除后 email 可重新注册，审计中原有的 actor/target id 保留为悬空引用；同样不能删除自己或最后一个有效 owner。密码与角色变化不影响 Key。Key 校验缓存以 generation 命名，吊销推进并发布 generation；一个早先开始的数据库读取只能尝试写回旧代际，不能在吊销后重新填脏新缓存，Gateway 也通过同一 generation 清空进程内正向缓存。

平台运维可在始终保留一名有效运维的前提下创建和管理其他运维；账户管理不依赖 Fleet 或 Registry 配置。BootstrapToken 入口保留作首次创建与带外恢复。

租户端点：`DELETE /admin/v1/auth/session`、`POST /admin/v1/auth/{password,sessions/revoke}`、`PUT /admin/v1/users/:id/{password,role}`、`POST /admin/v1/users/:id/{disable,enable}`、`DELETE /admin/v1/users/:id` 与 `POST /admin/v1/users/:id/sessions/revoke`。平台端点为对应的 `/operator/v1/auth/*` 与 `/operator/v1/operators*`，并包含分页列表和会话内创建。

## 工作流菜单与运行（租户）

配置了 `Fleet` 之后，除运维端点外还会挂载两条**会话守卫**的租户路由：

| 端点 | 内容 |
| --- | --- |
| `GET /admin/v1/workflows` | 可提交的工作流模板与输入声明；按 P03 的租户可见范围过滤 |
| `GET /admin/v1/jobs` | 本租户当前的运行 |

它们挂在这里而不是常规会话组，只是因为需要一条已配置的 Gateway 读取路径——没有它，本服务根本看不到任何模板或 job，而一条回答「未配置」的路由比没有路由更糟。

**租户响应里没有基础设施身份。** 聚合过程会拿到副本 id 与配置的 endpoint（内部主机名与端口），这两样在返回租户之前一律清空：模板不带 `replicas`、job 不带 `replica`、响应不带逐副本状态列表。留下来的是 `partial` 与 `truncated`——那是租户能据以行动的部分。运维面 `GET /operator/v1/workflows` 返回同一份目录且保留副本信息，因为「发布推到了哪几个副本」正是运维要问的。e2e 测试 `TestTenantWorkflowAndJobViewsCarryNoInfrastructureIdentity` 守着这条线。

**同一模板在副本间可能不同。** 各副本从自己的文件配置或控制面同步（P03）加载模板，发布推到一半是正常状态。合并因此不选出胜者：目录记录注册了它的副本，并用 `divergent` 说明它们是否一致——只有部分副本拥有的模板同样算不一致，因为落在其余副本上的请求会得到 404。比较的是调用方可观察的部分（描述、输入/输出声明、依赖、版本与可见范围）；图不离开 Gateway，因此「同一个 id 下图不同」是本视图看不见的一种不一致。

**租户可见范围过滤（P03）只在这条聚合菜单上生效，是便利视图不是安全边界。** `listWorkflows` 在清空副本身份之前，先按会话租户 id 与每个模板的 `VisibleTenantIDs` 过滤——空列表即对所有租户可见。真正的授权边界在 Gateway 自己的数据面：`POST /v1/workflows/{workflow_id}/runs` 对不在允许列表上的租户返回与「模板不存在」相同的 404，与这份菜单是否一致无关；`GET /operator/v1/workflows`（运维面）不做此过滤，因为运维需要看到完整可见范围本身。

**`/admin/v1/jobs` 是实时视图，不是历史。** Gateway 的 job 表在进程内存、有上限、每副本各自持有：运行会随副本重启消失、被上限挤出，且从不跨副本可见。因此它能回答「现在在跑什么」，回答不了「上周跑过什么」——回答后者的是 `GET /admin/v1/jobs/history` 与 `GET /admin/v1/jobs/history/:id`（STATUS.md 的 J07，见下面「Job 持久化契约」一节的「已实现的持久化历史查询」小节），两者直接读 `jobs` 表，与 `Fleet` 是否配置无关，因此不挂在这两条实时端点旁边，而在常规会话组里无条件挂载。

## Job 持久化契约（J01–J08 实现与边界）

本节是 [STATUS.md](../../STATUS.md) J01 的交付物：定义 Gateway 内存 job 表之外那份持久化记录的写入时机、失败语义与状态机，供 J03（建表）、J04（内部 API）、J05（故障窗口）、J06（重启恢复）、J07（历史查询）、J08（真实 MySQL 验证）落地时对齐，不是它们的替代。以下到「与后续任务的关系」为止是 J01 的契约本身，只定义、不引入数据库代码；「已实现的存储层」「已实现的内部 API 与 Gateway 客户端」「已接入持久化」「已实现的重启恢复」「已实现的持久化历史查询」「真实 MySQL 9.7 上的集成与故障验证」六小节分别记录 J03、J04、J05、J06、J07、J08 在这份契约上落地了什么。

### 为什么是两个事实，不是一次写入

一次工作流提交实际发生两件独立的事：

1. **后端已接收**——Gateway 把图交给 ComfyUI（或其他工作流后端），换回 `run_id`。这件事发生在 `service/aiServeWeaveGateway/httpapi/jobs.go` 的 `sched.SubmitWorkflow` 里，早于本节讨论的任何持久化。
2. **控制面已记录**——Gateway 把这次运行的元数据写进控制面的 `jobs` 表。

这两件事的失败模式不同，因此不能合并成一次写入去谈"成功/失败"：后端接收失败，这次提交从未发生，调用方应该收到错误，无需谈持久化；后端接收成功但控制面记录失败，运行已经在物理世界发生，只是暂时没有历史记录——这是完全不同的故障，需要不同的语义。

### 三态：未提交 / 已确认 / 提交结果未知

| 状态 | 含义 | 触发条件 |
| --- | --- | --- |
| **未提交** | 后端从未接收这次运行 | `SubmitWorkflow` 本身失败；不产生 job，不写控制面，调用方直接收到错误 |
| **已确认** | 后端已接收，且控制面已成功记录 | `SubmitWorkflow` 成功，且随后对控制面的 create-job 调用在超时内收到确认 |
| **提交结果未知** | 后端已接收，但控制面这次写入的结果不明 | create-job 调用超时或连接中断——不知道控制面到底收没收到，重复发送有把同一次运行记两遍的风险，放弃发送则记录彻底丢失 |

"提交结果未知"不是第四个 job 状态，不出现在 `runtime.WorkflowState` 或对外的 `queued/running/succeeded/failed/cancelled` 词汇表里——它是持久化记录这一层的元状态，用一个独立的 `durability` 字段承载（见下）。job 本身该是什么运行状态，仍由后端汇报决定，与这次记录有没有落库是两条正交的轴。

**设计与实现差异（R04 核对，此后已部分补齐）：** 下述公开 `durability` 字段现已由 Gateway 的 `renderJob` 输出（提交、状态、取消三个响应；取值由本副本 `CreateJob` 是否已获确认决定，单向）。Console 的实时 Job 视图走 `workflowview.Job` 契约，尚未携带它。J03–J08 的存储、同步和页面实现已落地，但不代表 J01 每项设计均已交付。恢复器只读非终态 Job，因此 `persisted` 意味着记录在控制面历史里查得到，不意味着终态 Job 能从任意副本的数据面查到；产物下载在本地未命中时会回退控制面，限制见 [Gateway STATUS「持久化与访问的现有限制」](../aiServeWeaveGateway/STATUS.md#持久化与访问的现有限制)。

### 何时向客户端确认持久化受理

**客户端拿到 202 与 `job_id` 的时机，是"后端已接收"达成的那一刻，不等待"控制面已记录"。** 现状（`jobs.go:73-155`）已经是这样，本设计延续而非改变它：

- 若改成等控制面确认后才回 202，控制面就从"旁路记录"变成推理请求路径上的同步依赖——控制面一次抖动，所有工作流提交都会失败，这正是要避免的耦合。
- 对外 job 视图上补一个 `durability` 字段，取值 `memory_only`（目前只在发起提交的那个 Gateway 副本内存里，控制面尚未确认收到）或 `persisted`（控制面已确认落库，任一副本、重启后都能查到）。这个字段让 Console 与调用方能判断"如果现在这个 Gateway 副本挂了，这条记录还找得到吗"，而不必猜测控制面写入的内部时序。
- `durability` 从 `memory_only` 变成 `persisted` 是单向的：一旦确认落库就不会退回去，即使后续对该 job 的状态更新写入失败——那只影响状态是否最新，不影响这条记录本身是否存在。

### 状态更新：幂等、单调，拒绝无条件覆盖

Gateway 内存 store（`jobstore.go` 的 `update`）会在状态或错误摘要变化时递增 `ObservedSeq`，但没有持久化层的终态保护：重复或乱序观测仍可能覆盖本地状态。这对纯内存、单副本内的临时记录可以接受，但持久化记录要跨副本、跨重启共享，必须补上内存表没有的两条约束：

1. **终态不可被覆盖。** job 一旦落 `succeeded`/`failed`/`cancelled`，后续任何状态更新写入对该 job 都是空操作（返回成功，但不改任何列），不产生新的 `updated_at`，也不覆盖 `error_summary`。这保证了"谁先把终态写进去，谁的结果就是最终结果"，不依赖写入方到达的顺序。
2. **非终态更新按 `observed_seq` 单调递增,而不是按墙钟时间。** 多副本、多次重连的场景下，各方时钟不可信；`observed_seq` 由发起写入的 Gateway 副本在自己观测到状态变化时自增并带上，控制面只接受 `observed_seq` 严格大于当前记录值的更新，更旧的直接丢弃。重复事件（同一 `observed_seq`）视为幂等空操作，不报错、不产生第二条历史记录。

这两条与现有内存 store 的行为不一致，是刻意的：内存表服务于"单副本内的实时轮询"，持久化表服务于"跨副本、跨重启的最终一致历史"，两者的一致性要求不同，J04 实现内部 API 时用这两条校验，不能照搬内存 store 的覆盖逻辑。

### 数据库故障不拖垮普通推理链路

推理请求的成功与否，不能依赖控制面这次写入是否成功。具体到每个操作：

| 操作 | 控制面不可达时的行为 |
| --- | --- |
| 提交（create-job） | 推理请求**不失败**。已经拿到的 `run_id` 和 job 视图照常返回给调用方；这次记录标记为"提交结果未知"，交给 J05 的补写机制处理，不能在请求路径上重试到用户等不及 |
| 状态更新（update-job） | 不影响正在进行的推理。轮询与 SSE 事件流继续由 Gateway 内存/节点直连回答（现状不变），只是这次状态变化暂时没有写进历史 |
| 取消 / 产物访问 | 完全不经过控制面——取消直连节点，产物直连节点转发，现状已经如此，且应当保持，不应该在这两条路径上新增对控制面的依赖 |

也就是说，本节定义的整条持久化链路是**推理请求的旁路记录，不是前置关卡**：create-job / update-job 调用必须带独立的超时与熔断，且失败不得向上抛成推理请求的 5xx。这条原则是 J01 的验收核心，J02～J06 的实现只要违反它（比如让推理路径同步等待控制面写入），就是偏离了本设计。

### 持久化记录需要、但对外 job 视图不暴露的字段

延续 Gateway README「工作流 Job」一节已经确立的口径——job 视图刻意不含运行位置：`node_id`、`runtime_id`、后端 `run_id` 不进入任何面向调用方或 Console 的响应。但持久化记录本身必须存这些字段，否则 J06（重启恢复）与取消/产物访问在副本重启后无从谈起。也就是说"存储层需要"和"对外可见"是两层独立的决定，J03 建表时两者都要满足，不能因为对外视图不显示就干脆不存。

### 已实现的存储层（J03）

`internal/model/job.go` 定义 `Job`、`JobArtifact` 两张表，`internal/store/store.go` 的 `Jobs`、`JobArtifacts` 接口是 logic 层使用的窄接口，`memstore`（测试用）与 `gormstore`（生产）各有一份实现，`internal/store/gormstore/jobmigrate.go` 是建表本身。几处对齐上面契约的地方：

- **`Job` 只存路由绑定，不存判断。** `NodeID`、`RuntimeID`、`BackendRunID` 三列就是「持久化记录需要、但对外不暴露的字段」一节点名的东西；本表本身不产出任何 HTTP 响应，字段是否对外可见是 J04 的事，这里只保证需要的都在。
- **`UpdateJobState` 是契约里「终态不可覆盖 + `observed_seq` 单调」的唯一实现入口。** `gormstore` 版本把两个条件一起写进一条 `UPDATE ... WHERE state NOT IN (...) AND observed_seq < ?` 的 `WHERE` 子句，由数据库自己的行锁裁定谁先落地，不是本进程里的先读后写再比较；`RowsAffected=0` 时才补一次存在性查询，只用来分清「job 不存在」（`ErrNotFound`）与「job 存在但这次更新陈旧或已终态」（`applied=false, err=nil`）——契约明确后者必须是无声的幂等成功，不能与前者共用一个错误。`memstore` 版本用一次锁内的读改写实现相同的判定，供 logic 层测试。
- **建表用固定版本 SQL。** `MigrateJobs` 与基础/路由/模板迁移共用 P07 执行器，文件名仍记录在 `schema_migrations_jobs`，并新增 checksum/dirty 元数据。MySQL DDL 隐式提交：执行前持久置 dirty，全部成功后才确认完成。已有建表、索引和产物存储字段的增量步骤支持检查后重放，故障处置见上方「数据库」与部署恢复说明。
- **`jobs`/`job_artifacts` 目前只支持 MySQL。** 这是 STATUS.md 对 Job 持久化目标数据库的既有决定（MySQL 9.7/InnoDB）。对 PostgreSQL 调用 `MigrateJobs` 返回明确错误；完整迁移命令只在 MySQL 上包含 Job 命名空间，不扩大其支持范围。
- **索引对应验收目标「按租户与时间/状态建立查询索引」。** `jobs` 表有 `(tenant_id, created_at, id)`（供 `ListJobs` 的 keyset 分页与时间窗筛选）与 `(tenant_id, state)`（供按状态筛选）两个复合索引；`job_artifacts` 按 `job_id` 与 `tenant_id` 分别建索引。
- **真实 MySQL 上的验证由 J08 完成，见下方「Job 持久化契约」小节。** 与 `gormstore` 里其余基础表的既有测试划分一致（业务规则在 `memstore` 上测，SQL 本身对着真实引擎测），这里为 `pendingJobMigrations` 的顺序与跳过逻辑写了不依赖数据库的单元测试；迁移 SQL 本身、并发更新、跨租户隔离与故障行为在真实 MySQL 9.7 上的验证见 `internal/store/gormstore/mysql_live_test.go`。

### 已实现的内部 API 与 Gateway 客户端（J04）

`internal/handler` 新增五个端点，与 `/internal/v1/apikeys/verify` 共用 `InternalToken` 这同一把共享密钥守卫（见上面「路由与守卫」）：

| 端点 | 对应契约动作 |
| --- | --- |
| `POST /internal/v1/jobs` | 「已确认」：记录一次提交 |
| `GET /internal/v1/jobs/:id?tenant_id=…` | 读取一个 job 当前的持久化行 |
| `PATCH /internal/v1/jobs/:id/state` | 状态更新，走 J03 的 `UpdateJobState`（终态不可覆盖 + `observed_seq` 单调） |
| `POST /internal/v1/jobs/:id/artifacts` | 记录一个产物 |
| `GET /internal/v1/jobs/:id/artifacts?tenant_id=…` | 列举一个 job 的产物 |

几处对齐上面契约、且不是随手做出的选择：

- **鉴权是「Gateway 这个服务是谁」，不是「哪个租户的会话」。** `tenant_id` 在 `POST`/`PATCH` 里是请求体字段、在 `GET` 里是查询参数，而不是从会话推导——这条内部通道上没有会话，`tenant_id` 是 Gateway 对自己调用方所做的断言，与 `verifyKey` 对哈希的信任边界相同。
- **幂等写入在 `internal/logic/jobs.go` 里落实，而不是要求调用方自己去重。** `CreateJob` 遇到重复 id 时不返回冲突，而是读回并返回已有的那一行——但仅当那一行确实属于同一租户；不同租户抢占同一个 id 时仍然是真实的 `ErrConflict`（409）。`CreateJobArtifact` 同理，且更简单：不重新读取，直接把调用方本就知道的内容当作已生效返回，因为重试者发来的字段本该与它第一次发的相同。
- **`PATCH .../state` 返回的 job 与 `applied` 是两件独立的事。** 一次陈旧或已在终态之后到达的更新，`applied=false` 且 `err=nil`——这是 J01 明确要求的「无声成功」，不是需要调用方特殊处理的错误路径；返回体里的 job 永远是数据库当前那一行，即便这次调用没能改动它，调用方也能看到真正落地的是什么。
- **错误与日志不携带凭据、Prompt 或工作流 JSON。** 这五个端点的请求体/响应体只有 id、状态词汇、时间戳与路由标识（node/runtime/backend run id），没有字段能装下这些东西；`respondErr` 沿用既有的粗粒度错误映射（`ErrNotFound`→404、`ErrConflict`→409、`ErrInvalidInput`→400、其余→500 且不回显原始错误文本），与本服务其余端点一致。

Gateway 侧的客户端是 `service/aiServeWeaveGateway/controlplaneclient/jobs.go` 的 `JobsClient`，与既有的 `Verifier` 分属两个类型而不是合并成一个：`Verifier` 坐在每次推理请求上、必须靠缓存摊薄延迟；`JobsClient` 的调用是 Gateway 内存 job 表的一条旁路，绝不能被推理响应等待，混进 `Verifier` 会让人在不该等待的地方顺手写出一次阻塞调用。`JobsClient` 把契约的「提交结果未知」态显式命名为 `ErrOutcomeUnknown`——包住超时、连接失败、本 Gateway 自己的 token 被拒绝，或任何未识别的状态码——`ErrConflict`/`ErrNotFound`/`ErrInvalidRequest` 才是控制面给出的确定答案。

### 已接入持久化（J05）

`JobsClient` 现在有真正的调用方：`service/aiServeWeaveGateway/httpapi/jobpersist.go` 的 `jobPersister`，一个与 `jobSyncer`（J02）同构的后台循环，把 Gateway 内存 job 表持续追平到控制面。它覆盖 J05 点名的那个故障窗口——「后端已接收但映射尚未落库」——以及随之而来的两条要求：

- **结果未知时不盲目重提。** `jobPersister` 结构体本身没有 `scheduler` 依赖，架构上就不可能把工作流重新提交给节点或铸造新 job id；一次持久化调用失败后，唯一的动作是就同一个 job id 与同一份路由绑定再问一次控制面。这把「后端提交」与「持久化写入」锁定成两个绝不会被混淆的故障域——含糊的持久化结果，绝不会变成生成第二次没人要的 ComfyUI 运行的理由。
- **补写有容量上限，且不靠承诺「不丢」蒙混过去。** 每一轮由 `dueForPersist` 限定考虑多少个 job、一个信号量限定并发、`PersistCallTimeout` 限定单次调用时长；连续失败按 `persistFailures` 翻倍退避（独立于 `jobSyncer` 自己的 `syncFailures`——控制面不可达与节点不可达是两个不相关的故障域，合用一套退避会让一处故障压制住另一处本该继续的重试）。**这是尽力而为的旁路，不是可靠队列**：重试状态就存在 `jobStore` 自己的记账里，进程重启即丢、且受 `DefaultMaxJobs` 逐出上限约束——一个还没来得及持久化就被逐出的 job，这次机会就没有了。这一点如实写在 Gateway README 里，不是等真出问题才被发现的缺口。

哪个 job 需要写、写多少，由 Gateway 一侧的 `job.ObservedSeq`（在 `jobStore.update()` 里只在 State 或 ErrorSummary 真正变化时才自增）与 `job.persisted`/`persistedSeq`（记录控制面已确认到哪）驱动，而不是本服务这边猜测。`dueForPersist` 刻意不排除终态 job：一次运行的最终状态恰恰是最不该丢失的记录，也是 `jobSyncer` 自己的轮询在 job 到达终态那一刻起就不再覆盖的情形——若持久化也照抄「跳过终态」这条规则，终态记录就会永远没有第二次机会补写。

三处观测点各自在应用完本地状态后非阻塞地提醒（`nudge`）持久化器：`submitRun`（提交）、`jobStatus`（前台轮询）、`jobevents.go` 的 SSE 终态写入。提醒不是等待——202、轮询响应、SSE 帧都在持久化调用真正发生之前就已经发给调用方，这正是「数据库故障不拖垮普通推理链路」在代码里的样子。

### 已实现的重启恢复（J06）

`internal/handler` 新增第六个内部 Job 端点，同样由 `InternalToken` 守卫：`GET /internal/v1/jobs/active?node_id=…&runtime_id=…`。它是这六个端点里唯一不按租户限定范围的——`internal/logic/jobs.go` 的 `ListActiveJobsForRoute` 直接转发到 `store.Jobs` 同名方法——理由与 `GetAPIKeyByHash` 不按租户限定范围相同：一个重启后正在恢复的 Gateway 副本，知道的是此刻连接到自己的是哪些节点与 runtime，不知道是哪些租户把工作提交到了它们身上，因此恢复必须能在没有租户可供限定范围的情况下发问「我欠这个路由绑定什么」。响应上限 `store.MaxActiveJobsForRoute`（500，非终态、按 `created_at` 最旧优先）不是分页——一个真实并发运行数超过它的路由需要一次容量方面的讨论，而不是把常量调大；超出的记录仍保存在数据库，但没有分页游标；只有更早的记录退出非终态集合后才可能进入下一轮结果，不能保证下一轮就覆盖到。

**路由顺序是刻意的。** `/internal/v1/jobs/active` 在 `routes.go` 里注册在 `/internal/v1/jobs/:id` 之前，依赖 go-zero 的路由器在同一深度上优先选择字面路径段而非参数段——`e2e/jobs_e2e_test.go` 的 `TestListActiveJobsForRouteRoutesAheadOfTheParameterizedGetJobRoute` 把这条行为钉住，不带 `tenant_id` 调用 `/jobs/active` 若落进了 `getJob`（`:id` 捕获成字面量 `"active"`），会得到那个 400 而不是本端点的 200，测试据此分辨两者。

Gateway 侧的消费者是 `httpapi/jobrecover.go` 的 `jobRecoverer`，与 `jobPersister`（J05）、`jobSyncer`（J02）同构的第三个后台循环：周期性地就 `scheduler.WorkflowCapableCandidates()` 报告的每一个当前已连接节点/runtime 发问，把本副本尚不知道的非终态 job 用 `jobStore.recoverIfMissing` 补回内存表——精确找回 `job.Candidate`（`NodeID`/`RuntimeID`）与 `job.RunID`（`BackendRunID`），取消、产物访问与状态查询所需要的正是这份路由绑定，且从不序列化任何连接对象：Gateway 的 `NodeRuntime` 本就在每次调用时按 `(nodeID, runtimeID)` 重新解析节点，恢复回来的 `Candidate` 不过是它一直以来的那两个字符串。恢复时会把 `ObservedSeq`/`persisted`/`persistedSeq` 播种为控制面已有的值而不是从零开始——否则 `jobPersister` 对一个刚恢复的 job 做出的头几次真实观测，会因本地序号"看起来更旧"而被这里的 `observed_seq` 单调门槛无声拒绝。

**恢复的执行权刻意不是排他的。** 一个节点/runtime 可能同时连接到不止一个 Gateway 副本（STATUS.md 的 P2 就提到这一点），此设计不为它们选出一个"负责"的副本，也没有认领或租约机制。多个副本各自独立地同步、持久化同一个 job，在构造上就是安全的：本节前面「状态更新：幂等、单调，拒绝无条件覆盖」定义的 `observed_seq` 门槛，无需协调即可化解并发写入——这与它已经化解单个副本上一次前台轮询与一次后台同步的竞争，是同一条机制。**一个再也没有重新连接到任何副本的节点不被当作失败处理**：没有任何东西会为一个够不着的 job 主动编造终态，它的持久化记录只会停在最后观测到的状态，与 Gateway README 一贯的立场一致。

### 已实现的跨副本产物恢复（Gateway 故障切换收尾）

J06 的 `GET /internal/v1/jobs/active` 只回答非终态 job，且按路由绑定（node/runtime）批量恢复，从不涉及产物——一个已完成的 job 从跑它之外的 Gateway 副本被访问，或原副本自己重启后被问起，此前无法恢复它的产物列表与下载路由。`internal/handler` 新增第七个内部端点，同样由 `InternalToken` 守卫：`GET /internal/v1/artifacts/:artifact_id?tenant_id=…`。它与 J06 的端点、`/internal/v1/job-artifacts/expired`（P04）是同一类"内部 API 不为常规按 job 查询而设计"——一次下载请求携带的唯一标识符是产物自己的裸公开 id，没有 job id 可供 `ListJobArtifacts` 限定范围，因此新增 `store.JobArtifacts.GetJobArtifact(ctx, id)` 按主键裸读一整行（不限定租户，像读取版的 `DeleteJobArtifact`），`internal/logic/jobs.go` 的 `GetArtifactRoute` 拿到这一行后自行比对其 `TenantID` 与调用方断言的是否一致——不一致时答复 `ErrNotFound`，与 `GetJob` 对属于错误租户的 job 已经采用的做法相同，两种情形对调用方而言必须无法区分。

响应类型 `types.ArtifactRouteResponse` 是继 `ExpiredJobArtifact` 之后第二个携带 `StorageKey` 的内部专用类型，并额外带上所属 job 的 `NodeID`/`RuntimeID`（`GetArtifactRoute` 顺带用 `artifact.JobID` 查一次 `store.Jobs.GetJob` 拼出来）——这两项与 `types.JobArtifactResponse`（被 `listJobArtifacts` 与租户历史详情共用）刻意分开，绝不会合并进那个类型：`JobArtifactResponse` 的文档注释已经明确排除了 `StorageKey`，理由是对象存储的内部寻址与节点 id 一样不该被租户看到。

Gateway 侧的消费者是 `httpapi/artifacts.go` 新增的回退逻辑（`downloadArtifact` 用 `ArtifactRoute`、`listArtifacts` 用既有的 `GetJob`+`ListJobArtifacts` 通过新增的 `JobExists` 判断"job 不存在"与"job 存在但零产物"），只在本副本自己的内存表未命中时才触发，详见 [Gateway STATUS「工作流 Job」第 18 条](../aiServeWeaveGateway/STATUS.md#工作流-job)。`controlplaneclient.GatewayPersister` 新增第四个接口 `httpapi.ArtifactRecoveryClient`，与它已经满足的 `JobPersistClient`/`JobRecoveryClient`/`ArtifactCleanupClient` 是同一个适配器上追加的第四个。

### 已实现的产物保留期清理（P04）

`internal/handler` 新增两个内部端点，同样由 `InternalToken` 守卫，供 Gateway 一侧新增的后台清理循环使用：

| 端点 | 作用 |
| --- | --- |
| `GET /internal/v1/job-artifacts/expired?type=…&before=…`（`before` 为 RFC3339 时间戳） | 列举某一产物类型里 `created_at` 早于 `before` 的行,按最旧优先排序,单次最多 `store.MaxExpiredJobArtifacts`（200）条 |
| `DELETE /internal/v1/jobs/:id/artifacts/:artifact_id` | 删除一条产物元数据行 |

- **列表按类型、不按租户限定范围。** 与 `/internal/v1/jobs/active`（J06）同一个理由:清理循环要回答的是「这个类型里有哪些行老到该清了」,不是「某个租户名下有哪些产物」——它本就该扫过所有租户。响应体里的 `ExpiredJobArtifact` 携带 `StorageKey`,这是唯一一个把该字段序列化出去的响应:`internal/types.JobArtifactResponse`（J04）刻意不带它,因为那是租户可见的响应;这里的调用方是 Gateway 自己的清理循环,需要这个键才能去对象存储里删掉对应的字节。
- **删除是幂等的。** `logic.Service.DeleteJobArtifact` 对已经不存在的行返回成功而不是 404——清理循环的重试路径与「这一行本来就没了」在效果上没有区别,让调用方去区分这两种情况没有意义,`gormstore`/`memstore` 两个实现都遵循这条约定。
- **顺序由调用方保证,不是这两个端点自己的事。** 「先删对象存储里的字节,再删这行元数据」是 Gateway 侧 `artifactCleaner`（见 Gateway README）的职责,不是控制面能替它保证的——控制面这边的 `DeleteJobArtifact` 单看是一次单表删除,不知道也不需要知道调用方是不是先做完了另一件事。这与 J05 的旁路持久化是同一条分工原则:控制面只管自己这一步的正确性,跨系统的顺序保证留给发起调用的那一侧。
- **保留期时长本身不在控制面。** 「output 类型保留多久、temp/预览类型保留多久」是 Gateway 侧的配置（`ArtifactRetention`/`ArtifactPreviewRetention`）,这两个端点只回答「给定一个截止时刻,哪些行落在它之前」——控制面不对「什么算过期」有主张,只是按调用方给的 `before` 参数机械筛选,这与 J01 里「Job 持久化契约不定义调度策略,只定义状态如何被观测」是同一条边界。

### 已实现的持久化历史查询与 Console 接入（J07）

`internal/handler` 在常规会话组（不依赖 `Fleet` 配置）新增两个端点：`GET /admin/v1/jobs/history`（按 `state`、`workflow_id`、`since`、`until` 筛选，keyset 分页，参数与校验规则复用 `/admin/v1/audit` 已有的 `listQuery`/`timeParam`）与 `GET /admin/v1/jobs/history/:id`。两者都直接读 `jobs` 表，因此与前一节 `/admin/v1/jobs`（Fleet 实时视图）互补而非替代：一个回答「现在在跑什么」，一个回答「上周跑过什么」，即便对方所需的 Gateway 读取路径完全没有配置。

- **渲染剥离路由绑定。** `types.JobHistoryResponse` 不含 `NodeID`/`RuntimeID`/`BackendRunID`——那是内部 API 的 `JobResponse` 才携带的东西，租户没有理由知道自己的请求由哪个节点或哪次后端运行服务，这与实时视图已经清空副本身份是同一个原则。
- **`updated_at` 依旧是最后观测时刻，不是实时值。** 持久化记录本身就是一份「最后观测」的快照（见上面「Job 持久化契约」开篇几节），历史查询继承这条语义而不重新发明一套；`terminal_at` 是唯一一个一旦写入就不再移动的时间戳，可用来分辨「已经结束」与「仍在进行、只是暂时没人问起」。
- **未知的状态筛选被拒绝，不是筛出空集。** `logic.Service.ListJobs` 校验 `state` 落在 `model.Job` 的封闭词汇表内，理由与 `ListUsers` 拒绝未知角色筛选相同：一个畸形筛选悄悄读成「没有这类 job」，是对一个问题给出另一个问题的答案。

**取消与授权产物访问已在 Console 一侧实现。** 上面「数据库故障不拖垮普通推理链路」一节那句「取消/产物访问完全不经过控制面……不应该在这两条路径上新增对控制面的依赖」，回答的是一个更窄的问题：J02～J06 的持久化后台写入链路，不该把已经存在的「客户端持自己的 API Key 直连 Gateway」这条取消/产物路径也拉扯进控制面。它没有讨论过、也回答不了 Console 这个结构上不可能持有任何租户 API Key 的会话客户端，要如何把一次已登录的租户会话兑现成一次对 Gateway 数据面有权限的调用——这是它俩之间真正要解决的问题。

采用的方案是 **Console 服务端直接持有一把该租户的 Gateway API Key**（owner/admin 用已有的「创建 API Key」功能生成，粘贴进 Console 一个新的设置页由 Console 加密存储在会话 cookie 里），不做 scope 收紧——这把 Key 与租户自己创建的 Key 权限完全相同，Console 自己的会话/角色体系（owner/admin/member）是唯一的授权判断点，判断通过后直接用这把 Key 调 Gateway 的 `/v1/jobs/{id}/cancel` 与 `/v1/jobs/{id}/artifacts`。**Gateway 与控制面都没有为此新增任何代码**——这是选择这个方案而不是按次签发限定域 token 的主要原因。已知的代价：这把 Key 一旦被拿到，能做的不只是取消/读产物，也能拿去跑推理、烧配额；爆炸半径仍局限在单个租户内，但比加了 scope 字段的版本更大。这是当前阶段（没有真实租户在生产环境运行）刻意接受的权衡，不是遗漏，真有生产租户之后应当重新评估是否要收紧。实现见 Console 的 `AGENTS.md`「与后端的边界」一节记录的这条明文例外，以及 `lib/server/gateway.ts`、`app/api/gateway-key/`、`app/api/gateway/`、`app/console/settings/`；同时接在 Console 的实时 Job 视图（`app/console/jobs`）与持久化历史详情页（`app/console/jobs/history/[id]`）上。

**持久化历史列表页、详情页与产物预览已经落地。** `app/console/jobs/history`（列表，走上面两个新端点的分页与筛选）与 `app/console/jobs/history/[id]`（详情）已经接上；详情页能内联预览图片/视频产物，靠的是产物本身仍经由上面那把 Gateway API Key 从 Gateway 数据面流式取回，本服务只提供产物 id 列表。**这份 id 列表此前是空的**：J04 建好了 `CreateJobArtifact` 写入 API，但直到这次修复前，Gateway 从未调用它——`listArtifacts` 铸造的公开产物 id 只留在 Gateway 自己的内存里，从未上报到本服务的 `job_artifacts` 表。修复是在 `jobPersister`（J05 的同一个后台循环）里新增一条并行的旁路：`jobStore` 记录每个 job 尚未确认的产物（`pendingArtifacts`），`jobPersister.persistArtifacts` 按批调用 `CreateJobArtifact` 上报，失败的产物留在待确认列表里等下一轮重试，成功的立即移除——与 job 状态本身的持久化重试是同一套纪律，只是粒度更细（逐产物而不是逐 job）。`getJobHistory` 现在会带上 `ListJobArtifacts` 的结果渲染进 `JobHistoryResponse.Artifacts`（仅详情端点，列表端点不逐行多发一次查询）。

### 真实 MySQL 9.7 上的集成与故障验证（J08）

前面几节的每一条设计断言——迁移可重复、并发更新按 `observed_seq` 单调裁定、跨租户读写互相拒绝、数据库不可达时快速失败而不是挂起——到这里为止都只在 `memstore` 或不依赖数据库的单元测试上验证过。J08 把同一批断言对着真实 `mysql:9.7` 引擎重新跑一遍，测试文件与其余对外部后端的验证遵循同一条约定（见 `common/runtime/ollama` 的 `live_test.go`）：按需启用、默认跳过。

- **`internal/store/gormstore/mysql_live_test.go`** 覆盖 store 层：`MigrateJobs` 的可重复性（第二次调用在已是最新的 schema 上什么都不应用）；`CreateJob` 对同租户重复 id 的幂等与跨租户抢占同一 id 的真实冲突（经由 MySQL 自身的主键唯一性，通过 gorm 的 `TranslateError` 转译）；`UpdateJobState` 面对二十个并发写入者时，由真实行锁（`UPDATE ... WHERE observed_seq < ?`）而不是本进程里的任何协调，裁定出恰好落在最高序号上的结果，且终态之后的更新不会被更低序号的并发写入超车；`ListActiveJobsForRoute` 跨租户聚合、排除终态；以及一个指向不可达数据库的 `Store` 在 context 超时内快速返回错误而不是无限期挂起。
- **`e2e/mysql_live_test.go`** 覆盖 J06/J05 点名的、单进程内假件在结构上就答不出的两个问题——「Gateway 重启」与「多副本查询」：用两个完全独立的 `controlplaneclient.JobsClient`（互不知道对方存在，只共享同一个真实数据库）模拟"副本 1 创建、副本 2（重启后）用 `ListActiveJobsForRoute` 找回路由绑定"，以及"两个副本并发上报状态，真实 MySQL 的 `observed_seq` 门槛而非任何协调机制裁定谁的观测留下"；另有一个"提交结果未知"场景：同一个 `CreateJob` 请求发送两次，用 `ListActiveJobsForRoute` 直接清点真实表里这个路由下该 job id 出现了几次，确认幂等重试没有留下第二行。
- **默认 `go test ./...` 不受影响。** 两个文件都以 `AISW_MYSQL_TEST_DSN` 环境变量门控，未设置时每个用例 `t.Skip`，不需要真实数据库、也不需要 Docker；本次改动已用真实 `mysql:9.7` 容器（Docker）连同 `-race` 跑通过全部用例。

### 与后续任务的关系

J01～J08 已有定义、建表、内部 API、后台写入、非终态恢复、历史查询、Console 页面与 MySQL 验证记录；公开持久化标记和完整数据面恢复仍未交付，见本节开头与下方已知缺口。另外，旁路写入有以下丢失窗口：

- 一个 job 在被 J05 的持久化器追上之前就被 Gateway 内存表逐出，这条记录永久丢失——不是靠扩大内存表解决，而是接受这一权衡：内存表的有界性是「任何一跳都不得无界缓冲」的红线，持久化没赶上逐出速度的窗口期损失，比无界的内存表更可接受。产物的持久化（`jobPersister.persistArtifacts`）继承的是同一张内存表，因此同一条权衡也适用于它：一个还没来得及上报就被逐出的 job，其产物记录同样永久丢失。

## 已知缺口

1. **审计写入不在事务里。** 动作成功而审计写入失败时，动作保留、记录丢失（只进日志）。修法是把两者放进同一个事务，它要等本层先拥有事务。
2. **配额是每租户的，不是每 key 的。** 同一租户的多个 key 共用一份额度。按 key 计费需要 `api_keys` 上再加三列与一次额外的表达式，等有人真的需要「给某个集成单独限速」时再做。
3. **Gateway↔控制面用共享密钥，不是 mTLS。** Gateway 本就在集群自有网络内访问控制面；要更强隔离时再评估。
4. **X-Forwarded-For 只对可信代理采信。** 默认记录 `RemoteAddr`；配置 `TrustedProxies` 后采信清单内对端的该头。Console 目前只在注册时转发它，其他操作的审计仍是 Console 的地址。
5. **平台运维身份已落地，但归因止步于本服务。** STATUS.md 的 P01 引入了 `platform_operators` 表与 `requirePlatformSession`，`/operator/v1/*` 与节点写路径都由平台运维的会话守卫，本服务的 `audit_logs`（`TenantID=model.PlatformScope`）记着是哪个 operator 做了什么。但这份归因传到 Registry 就断了：本服务用同一把共享的 `Registry.AdminToken` 调用 `TokenAdmin`，Registry 自己分不清这次调用背后是哪个 operator（见 Registry README 对应的已知限制）。
6. **节点的审批、禁用与维护现在有了持久化与下发路径（P01）。** `/operator/v1/nodes/:id/{approve,disable,enable,maintenance}` 与 `GET /operator/v1/nodes/states` 把这些操作转发给 Registry 的 `TokenAdmin`（节点身份账本的权威来源仍在 Registry，本服务不复制一份），仅在配置了 `Registry`（见下）时挂载。路由配置的版本、发布、回滚及逐副本确认已通过独立 P02 API 落地，见下方「模型路由发布」。
7. **Job 状态与事件历史有不同边界。** Gateway 后台同步已实现，持久化历史保存最后观测快照；节点不可达时保留旧状态并退避。尚无持久化事件时间线，历史记录也不能证明后端此刻可达。
8. **历史元数据不保证数据面访问可恢复。** 历史列表、详情与 Console 取消/产物入口已接入，见 J07；但 Gateway 仅恢复非终态 Job，产物下载仍依赖副本内存映射。终态 Job 与旧产物 ID 在重启/切换副本后的访问，以及原节点离线后的文件可用性，仍需补齐。
9. **没有请求检索与告警。** 指标与历史时序已由 P08 落地（见下方「指标与历史监控」）；请求检索与告警仍需要可检索的日志存储与规则/通知管理，属于 P09。

## 下一步

1. **请求检索与告警（P09）**：需要可检索的脱敏请求元数据存储，以及告警规则与通知管理，对应 Console C28/C29。

## 质量门禁

```bash
gofmt -l ./service
go vet ./service/aiServeWeaveControlPlane/...
go test -race ./service/aiServeWeaveControlPlane/...
```

`e2e` 包起一个真实的 go-zero 服务、真实的 JWT 会话，并用 Gateway 真实的 `controlplaneclient` 打完整闭环。它不需要数据库：store 是接口，测试用内存实现，因此默认的 `go test ./...` 不依赖任何外部服务。`gormstore` 对真实引擎的验证是单独的事。

## 平台运维审计查询（P01 Console 阶段三）

`GET /operator/v1/audit` 由 `requirePlatformSession` 守卫，固定读取 `model.PlatformScope` 的审计记录，不接受调用方指定租户范围。查询参数与租户审计相同：`limit`、`cursor`、`action`、`actor_id`、`since`、`until`，响应为 `{items, next_cursor}`；无需 Fleet 或 Registry 配置。租户 JWT 不可调用此端点，平台 JWT 也不可调用租户审计端点。覆盖测试见 `e2e/platform_audit_test.go`。

Console 已用独立平台会话接入 `/operator/*`，不再使用共享的 Console 运维 token 或邮箱名单。节点状态的传播仍是最终一致，审计仍沿用已有非事务写入边界。

## 模型路由发布（P02）

平台运维管理整套路由，草稿留在 Console 页面，发布后成为不可变快照。共享结构和校验唯一源为 `common/modelroute`，包括别名、真实模型、节点选择器、priority 与 weight。别名与真实模型不可为空，目标权重非负，优先级和权重须为 JavaScript 安全整数；别名唯一，每版最多 1000 个别名、每别名 100 个目标，规范 JSON 数组最多 1 MiB（请求/快照额外预留 64 KiB 元数据）。没有任何后端凭据、任意 URL 或推理内容字段。

| 接口 | 守卫与行为 |
| --- | --- |
| `GET /operator/v1/routes` | 平台会话；当前 Snapshot，未发布时 revision 为 0、routes 为空数组 |
| `POST /operator/v1/routes/validate` | 平台会话；`{routes}`，只校验并返回 `{valid:true,digest}` |
| `POST /operator/v1/routes/publish` | 平台会话；`{expected_revision,routes}`，成功 201 返回完整快照，版本冲突 409 |
| `POST /operator/v1/routes/rollback` | 平台会话；`{expected_revision,revision}`，复制历史内容为新版本，记录 rollback_of，成功 201 |
| `GET /operator/v1/routes/history` | 平台会话；before 版本游标、limit 1–50，倒序元数据 `{items,next_before?}`，不返回每版正文 |
| `GET /operator/v1/routes/revisions/:revision` | 平台会话；单个不可变历史快照 |
| `GET /operator/v1/routes/status` | 平台会话；期望版本与每个配置 Gateway 的实时观测，不依赖缓存 ACK |
| `GET /internal/v1/routes/current` | InternalToken；供 Gateway 拉取，尚未发布返回 404 |

发布和回滚在同一个数据库事务里完成当前版本 CAS、不可变历史插入与平台审计（`routes.publish` / `routes.rollback`）。并发使用同一 expected_revision 只有一个胜出；审计失败不会留下已经切换的当前版本。回滚不改写旧版本，也不降低版本号。历史最多 1000 版，达到容量时拒绝新发布/回滚（409），不自动删除历史；需要更多容量时另行设计保留策略，不能绕过上限手工改 active 指针。

`route_revisions` 存正文和版本元数据，`route_actives` 是 ID=1 的当前版本指针。JSON 作为 PostgreSQL TEXT / MySQL MEDIUMTEXT 保存，不使用方言相关 JSON 查询。迁移位于 `internal/store/gormstore/migrations/routes/{postgres,mysql}`，`MigrateRoutes` 在 `Database.AutoMigrate` 显式启用时调用，独立记录 `schema_migrations_routes`。P07 已把基础/路由/模板/Job 接入同一迁移执行器，保留各自 SQL 和账本；增加校验和、锁和 dirty 状态，MySQL 失败后必须显式 resume，Job 的 MySQL-only 范围不变。

生效查询最多并发 8 个 Gateway，每个调用受超时与 16 KiB 响应上限约束；结果包含所有 `Fleet.Gateways` 端点，缺失或失败不会被丢弃。只有非空端点集合、唯一副本身份、controlplane 模式、完全匹配的版本和摘要、无同步错误且时间有效，complete 才为 true；生成时间偏差超过一分钟标为 stale。读取期间发生新的发布会将 complete 降为 false。未列入 Fleet 的副本不在确认范围内，配置管理员须保证名册完整。

验证：`TestLiveRoutes` 使用 `AISW_POSTGRES_TEST_DSN` / `AISW_MYSQL_TEST_DSN` 按需启用，在独立 PostgreSQL 17 与 MySQL 9.7 上以 race 验证重复迁移、20 个并发首次发布、原子审计失败回滚、历史容量及大于 64 KiB 的版本回滚；默认测试不需要外部数据库。HTTP 测试覆盖守卫隔离、验证/发布/回滚、分页及大小限制。

## 工作流模板发布契约（P03）

平台运维创建、发布与回滚工作流模板，草稿留在 Console 页面，发布后成为不可变版本。与 P02 路由的核心差异只有一处：路由是单一全局表，模板是**多份各自独立版本化的文档**，因此每个方法都以 `template_id` 为键，而不是单一的 `id=1` 单例指针。共享结构和校验唯一源为 `common/workflowtemplate`，包括输入（节点/字段/类型/范围）、输出（节点/种类）、依赖（自定义节点/模型及其版本）、图（API Format ComfyUI 工作流）与可选的 UI 格式工作流（可视化编辑器保存的布局，见下文「工作流可视化编辑器」）；限额为每模板最多 100 个输入、20 个输出、100 个自定义节点依赖、100 个模型依赖，图不超过 4 MiB，UI 工作流不超过 4 MiB，整份发布文档不超过 8 MiB + 256 KiB，平台最多发布 500 个不同模板 id，单个模板最多保留 1000 个历史版本。

**图从不进入任何目录响应。** 与 Job 的完整 Prompt、API Key 同属安全红线内的东西：`/operator/v1/workflow-templates`（列表）与 Fleet 聚合出的 `/admin/v1/workflows`、`/operator/v1/workflows` 均不携带图，只有 `GET /operator/v1/workflow-templates/:id`、`GET .../revisions/:revision`（平台会话，编辑/对比用）与 `GET /internal/v1/workflow-templates/current`（InternalToken，供 Gateway 同步）这两类端点会带图，因为调用方分别是模板的作者与本就需要执行它的 Gateway。

| 接口 | 守卫与行为 |
| --- | --- |
| `GET /operator/v1/workflow-templates` | 平台会话；每个模板当前头版本的列表，不含图 |
| `GET /operator/v1/workflow-templates/:id` | 平台会话；当前完整快照（含图）；从未发布过的 id 返回 404 |
| `POST /operator/v1/workflow-templates/:id/validate` | 平台会话；`{content, visible_tenant_ids}`，只校验并返回 `{valid:true,digest}` |
| `POST /operator/v1/workflow-templates/:id/publish` | 平台会话；`{expected_revision, content, visible_tenant_ids}`，成功 201 返回完整快照，版本冲突 409；`expected_revision=0` 且该 id 从未发布过即为"创建" |
| `POST /operator/v1/workflow-templates/:id/rollback` | 平台会话；`{expected_revision, revision}`，复制历史内容与可见范围为新版本，记录 rollback_of，成功 201 |
| `GET /operator/v1/workflow-templates/:id/history` | 平台会话；before 版本游标、limit 1–50，倒序元数据 `{items,next_before?}`，不返回每版正文 |
| `GET /operator/v1/workflow-templates/:id/revisions/:revision` | 平台会话；单个不可变历史快照（含图） |
| `GET /operator/v1/workflow-templates/status` | 平台会话；期望整包（数量+摘要）与每个配置 Gateway 的实时观测，不依赖缓存 ACK |
| `GET /internal/v1/workflow-templates/current` | InternalToken；供 Gateway 拉取全部模板当前头版本（含图），供 workflowsync 构建整包 |

发布和回滚在同一个数据库事务里完成该模板指针的 CAS、不可变历史插入与平台审计（`workflow_templates.publish` / `workflow_templates.rollback`）。**首次发布（创建）没有可预先播种的单例行**——这是与 P02 路由唯一的结构性差异：一次真实 MySQL 并发测试就抓到过由此产生的一类真实缺陷：许多事务并发对同一个从未见过的模板 id 做普通 `INSERT`，不是简单地败于重复键，而是在 InnoDB 默认隔离级别下因两阶段的"发现不存在、再插入"彼此交错成一个锁等待环，被 MySQL 判为 1213 死锁杀掉，而不是 `translate()` 认识的重复键错误。修复是把"确保指针行存在"从普通 INSERT 换成 `INSERT ... ON CONFLICT DO NOTHING` 式的 upsert，让它成为单条语句而不是两步——详见 `internal/store/gormstore/workflowtemplates.go` 的 `PublishWorkflowTemplateRevision` 文档注释。回滚不改写旧版本，也不降低版本号；单模板历史达到 1000 版容量时拒绝新发布/回滚（409）。创建新模板（`expected_revision=0` 且该 id 此前不存在）额外检查平台已发布的不同模板总数，达到 500 时拒绝；重新发布一个已存在的模板不受此上限影响。

`workflow_template_revisions` 以 `(template_id, revision)` 复合主键存正文（`description`/`inputs_json`/`outputs_json`/`dependencies_json`/`visible_tenants_json`/`graph_json`/`workflow_json` 七列，`workflow_json` 由迁移 0003 追加、默认空串）和版本元数据，`workflow_template_actives` 以 `template_id` 为主键、每个模板一行指针（无需预先播种，首次发布时惰性创建）。JSON 各自作为 PostgreSQL TEXT / MySQL MEDIUMTEXT 保存,不使用方言相关 JSON 查询。迁移位于 `internal/store/gormstore/migrations/workflowtemplates/{postgres,mysql}`，`MigrateWorkflowTemplates` 在 `Database.AutoMigrate` 显式启用时调用，独立记录 `schema_migrations_workflow_templates`，与 `MigrateRoutes` 同一时机、同一模式。

**租户可见范围随版本一起不可变。** `VisibleTenantIDs` 是发布请求的一部分，落在同一份不可变历史行里；回滚到旧版本时，恢复的是那个版本自己的可见范围，而不只是它的图——这是刻意的简化：可见范围变更走的是与内容变更同一条发布/审计路径，不另设一条无审计轨迹的"仅改可见范围"旁路。空列表表示对所有租户可见；租户可见范围过滤只发生在 Gateway 的运行提交路径（`POST /v1/workflows/{workflow_id}/runs`）与本服务聚合出的租户菜单（`/admin/v1/workflows`）两处，各自独立生效，互不依赖。

**依赖检查是结构性声明校验，不是能力核对。** `Dependencies{CustomNodes, Models}` 只在发布时检查非空、去重与数量上限，从不与 Fleet 里任何已连接节点实际上报的已装列表交叉核对——因为目前没有节点上报这类信息，接入那条边界属于超出本轮范围的新协议设计，如实记在这里而不是假装已经做到。`Outputs` 同理，只结构性校验声明的节点存在于图中，不核实运行后是否真的产出了声明种类的产物。

生效查询（`/operator/v1/workflow-templates/status`）与 P02 路由的 `/operator/v1/routes/status` 同构：最多并发 8 个 Gateway，每个调用受超时与 16 KiB 响应上限约束；结果包含所有 `Fleet.Gateways` 端点，缺失或失败不会被丢弃。只有非空端点集合、唯一副本身份、controlplane 模式、完全匹配的模板数量和整包摘要、无同步错误且时间有效，complete 才为 true。读取期间发生新的发布会将 complete 降为 false。

验证：`TestLiveWorkflowTemplates` 使用 `AISW_POSTGRES_TEST_DSN` / `AISW_MYSQL_TEST_DSN` 按需启用，在独立 PostgreSQL 17 与 MySQL 9.7 上以 race 验证重复迁移、20 个并发首次创建（含上述死锁修复的回归验证）、两个独立模板 id 各自独立版本化、原子审计失败回滚与历史容量；默认测试不需要外部数据库，本轮已在真实 MySQL 9.7 与 PostgreSQL 17 上分别跑通验证过。HTTP 测试（`e2e/workflowtemplates_test.go`）覆盖守卫隔离、验证/发布/回滚、独立模板互不干扰、`/status` 与 `/:id` 路径不互相遮蔽、分页及大小限制；租户菜单可见范围过滤借用 `e2e/fleet_test.go` 已有的桩 Gateway 基础设施验证——过滤发生在 Fleet 聚合出的菜单上，与本服务自己的模板存储是两回事（见上方"图从不进入任何目录响应"一段的端点划分）。

## 工作流可视化编辑器（P03 后续）

运维页面 `/operator/workflow-templates` 嵌入官方 [ComfyUI_frontend](https://github.com/Comfy-Org/ComfyUI_frontend)（GPL-3.0）作为图编辑器。前端由 Console 以 wujie 同源挂载（宿主侧约定与已接受的风险见 Console AGENTS「ComfyUI 编辑器」），它需要的后端由本服务的 `internal/comfyeditor` 以「只编辑」的桩来扮演：能画图、能导出，绝不能运行。

**存储与摘要。** `common/workflowtemplate.Content` 新增可选字段 `Workflow`（UI 格式：节点坐标、分组、子图定义、App 模式的 `extra.linearData`），与 `Graph`（API Format，Gateway 执行用的唯一依据）并存。`Workflow` 只做结构性校验（不超过 `MaxWorkflowBytes` = 4 MiB，是带 `nodes` 数组的对象），不与 `Graph` 交叉核对；画布视口（`extra.ds`）由 Console 在导出时剥离，平移、缩放不算布局变化；它以 `omitempty` 参与摘要，所以**没有布局的既有版本摘要不变**，而只挪动节点位置也会产生新摘要、新版本——这是有意的：布局属于作者的工作成果，与内容走同一条发布/审计路径。列表、Fleet 聚合与租户菜单都不携带它，Gateway 的 `workflow.FromBundle` 逐字段拷贝，也不把它交给数据面任何响应。

**升级顺序：先 Gateway，后控制面。** `/internal/v1/workflow-templates/current` 整包里的每个快照都带着 `workflow`，Gateway 的 `workflowsync` 会用快照内容重算摘要再与 `digest` 比对。旧 Gateway 不认识这个字段，解码时把它丢掉，重算出的摘要就对不上，于是拒绝整包、继续使用上一份缓存——不会执行错误的图，但新发布在 Gateway 升级前不会生效。`MaxContentBytes` 随之从 4 MiB + 256 KiB 增至 8 MiB + 256 KiB，Gateway 的 `MaxBundleBytes`（= `MaxContentBytes` × 500）理论上限同比放大；实际整包大小由真实模板决定，远小于此。

**编辑器服务。** 配置 `ComfyEditor.DistDir` 指向一份解压后的 ComfyUI_frontend 发布包时启用，留空则整个前缀返回 404：

```yaml
ComfyEditor:
  DistDir: /opt/aiserveweave/comfy-editor   # scripts/fetch-comfyui-frontend.sh 的输出目录
```

`New` 在启动时校验目录（必须有 `index.html` 与 `extensions/`，且不得自带 `extensions/aiserveweave/bridge.js` 遮蔽内嵌桥接），失败即启动失败，而不是带着一个残缺的编辑器运行。所有请求位于 `/operator/v1/comfy-editor/` 之下，与其他运维路由一样经 `requirePlatformSession` 守卫。go-zero 路由没有通配，发布包又有几百个深度不一的带哈希文件名，所以这一前缀挂在 `rest.WithNotFoundHandler` 上（`handler.NotFoundHandler`），其余未匹配路径仍是原来的 404。

| 请求 | 桩的回答 |
| --- | --- |
| 静态文件 | 发布包经 `os.Root` 打开后原样提供（包内符号链接无法解析到包外）；`assets/` 下带哈希的文件 `immutable` 长缓存，其余 `no-cache`；`*.map`、任一段以 `.` 开头、越界路径一律 404；`index.html/…` 视为发布包根目录（wujie 下少数相对请求会以入口文件为基准解析） |
| `GET /api/object_info` | 编译进二进制的核心节点目录（见下） |
| `GET /api/extensions` | 只列发布包自带的核心扩展加本包的 `bridge.js`。Console 同源嵌入编辑器，这里列出的任何脚本都会带着运维会话运行，因此**自定义节点的 JavaScript 永远不提供** |
| `GET /api/settings` | 固定设置：语言锁定 `zh`（`_meta.title` 进入摘要，不锁定会让同一张图因浏览器语言不同而摘要不同）、关闭工作流持久化（不在浏览器存储里把一名运维的图恢复给另一名） |
| 设置与 userdata 的写入 | 接受后丢弃，返回 200；编辑器里的「保存」不持久化任何东西 |
| `/api/prompt`、`/queue`、`/interrupt`、`/free`、`/upload/*` 等写操作 | 403：编辑器从不执行、上传或释放任何东西 |
| 其他启动期读取（`system_stats`、`queue`、`history`、`embeddings`、`models` …） | 固定的空值 |
| 请求体 | 先以 `MaxWriteBytes`（1 MiB）为界读完再分派（未读完的请求体会让保持连接上的下一个请求错位），超限 413 |

WebSocket 不经过这里：Console 在子应用里换上一个只汇报「队列空闲」的本地替身。

**桥接扩展 `bridge.js`**（Apache-2.0，内嵌）是宿主与编辑器之间唯一的接口：`loadWorkflow`/`loadApi`/`exportGraph`/`toggleAppMode`，跨边界**只传字符串**——宿主对象属于另一个 JavaScript realm，ComfyUI 用 `instanceof Array` 判断连线，按引用传进来的图会悄无声息地丢掉全部连线（实现前原型验证时实测到）。`exportGraph` 返回 `{workflow, output, missing}`，`missing` 列出目录之外的节点类型：编辑器叫不出它们的输入名（导出时连 `class_type` 都没有，参数名变成 `UNKNOWN`），Console 见到非空 `missing` 就拒绝把这次导出写进草稿。

**节点目录。** `internal/comfyeditor/catalog/core.json` 由 `go run ./service/aiServeWeaveControlPlane/internal/comfyeditor/gen -in object_info.json -comfyui <版本> -frontend <版本>` 从一份原始 `/object_info` 导出生成（导出可来自装了自定义节点的实例）。`TrimCatalog` 只保留核心节点——`python_module` 不在 `custom_nodes` 之下，且默认排除 `comfy_api_nodes`（Comfy 的付费托管 API 节点，本平台上没有东西能运行它们，`-include-api-nodes` 可保留）——递归删除 `tooltip`/`description`/`output_tooltips` 等自由文本（V3 动态输入会把整组输入嵌在规格里），并清空每个选项是导出机器上文件的 COMBO（按扩展名判断），使第三方节点与任何人的本地文件名都不会编译进二进制。当前目录取自 ComfyUI 0.41.2（要求前端 1.55.17）：保留 678 个节点（`nodes` 65、`comfy_extras` 613），排除 `comfy_api_nodes` 308 个、自定义节点 1 个；来源记在 `catalog/meta.json`。升级时前端版本、`scripts/fetch-comfyui-frontend.sh` 里的版本与 SHA-256、节点目录三者一起换。

**前端发布包不进仓库。** 它是 GPL-3.0，本仓库是 Apache-2.0：`scripts/fetch-comfyui-frontend.sh <目录>` 在部署时下载固定版本、校验 SHA-256、删除 source map，原样提供，不做修改。

**已知限制：**

- 含自定义节点的模板无法在编辑器里导出（会被拒绝，草稿不变），只能继续用 JSON 文本编辑；目录是平台级的一份，不随节点实际安装情况变化。
- 模型、LoRA、输入图片等文件下拉为空。已有取值会被保留并原样导出（实测），只是不能在下拉里选新值，需要在 JSON 里改。
- 编辑器界面仍显示「运行」按钮，点了会得到 403；编辑器的标签栏会积累「未保存的工作流」标签，不影响导出。
- 同源嵌入意味着前端代码能拿到运维会话下的同源请求能力；这是经评估后接受的风险，靠固定版本、校验和与「不提供任何第三方扩展」来收窄，详见 Console AGENTS。

## 指标与历史监控（P08）

本服务接入 `common/metrics`，与 Gateway/Registry 同构：`-metrics-addr`（默认 `127.0.0.1:9090`，与 REST 监听端口分开，留空则关闭）上的 `GET /metrics` 以 Prometheus 文本格式导出 `internal/metrics.Descriptions()` 声明的目录。`internal/handler/instrumented.go` 的 `instrumented(...)` 包裹每一条 `routes.go` 里注册的路由，以路由自身的静态路径模板（如 `/admin/v1/jobs/history/:id`）而不是原始请求路径作为 `route` 标签——因此无论实际出现过多少个不同的 id，标签始终有界。另记录吊销 outbox 的滞后量（`controlplane_revocation_outbox_lag`，每 5 秒刷新一次 `generation - delivered_generation`）与 Fleet/Registry 客户端调用的成功/失败计数。

| 指标 | 标签 | 说明 |
| --- | --- | --- |
| `controlplane_http_requests_total` | `route,status` | 按路由模板与状态码分类的请求数 |
| `controlplane_http_request_duration_seconds` | `route` | 请求耗时 |
| `controlplane_http_inflight_requests` | `route` | 按路由模板的在途请求数（简化实现：并发同路由请求互相覆盖为 1，只回答"此刻是否有在途请求"） |
| `controlplane_revocation_outbox_lag` | — | 吊销 outbox 的 `generation - delivered_generation` |
| `controlplane_fleet_calls_total` | `result` | `ctx.Fleet.*` 调用，`result` 为 `success`\|`error`（不还原 Fleet 自己更细的逐副本错误分类，避免猜出一个本包不拥有的标签取值） |
| `controlplane_registry_client_calls_total` | `result` | 经 `ctx.Logic` 到达 Registry `TokenAdmin` 的调用（节点审批/禁用/启用/维护/列出状态），取值同上 |
| `controlplane_artifact_storage_bytes` | — | 已实际复制进对象存储的产物总字节数（STATUS.md 的 A06） |

**`controlplane_artifact_storage_bytes` 定期重新计算，不是累加计数器。** `internal/svc.runArtifactStorageGauge` 每 60 秒（每个副本各一次；原为 5 秒，该量表在仓库内没有告警或逻辑消费者，只是对外导出的 Prometheus 量表，分钟级新鲜度足够）对 `job_artifacts` 表做一次 `SELECT COALESCE(SUM(size_bytes),0) WHERE storage_key <> ''`（`store.JobArtifacts.SumArtifactStorageBytes`，gormstore/memstore 均已实现），与 `runOutboxLagGauge` 同一先例：无条件随服务启动，不需要任何外部地址配置，只读本服务自己已有的表。选择"定期从权威表重算"而不是"在 Gateway 侧维护一个上传 +size、清理 -size 的运行时计数器"，是因为 Gateway 的 job/产物状态是有界内存、副本重启即丢（见 Gateway README 相应小节）——一个由 Gateway 持有的运行时计数器会在每次副本重启后静默归零，而它本该描述的对象存储字节依然存在；`job_artifacts` 是这份产物元数据本就持久化、唯一权威的位置，读它比另开一条易漂移的影子账本更简单也更对。一次读取失败只记日志并保留量表上一次的读数，不会把它误报成零（与 `runOutboxLagGauge` 遇到读失败时的处理一致）。

**历史时序复用本服务已有的关系库，不是独立 TSDB。** `internal/metricshistory` 是一个可选的后台采集器，仅在 `MetricsHistory` 配置时启动（`Enabled()` 判定与 `Fleet`/`Registry` 同一约定）：

```yaml
MetricsHistory:
  GatewayAddrs: ["http://gateway-1:9090", "http://gateway-2:9090"]  # 各 Gateway 的 -metrics-addr，与 Fleet.Gateways(adminapi 端口)不同
  RegistryAddr: "http://registry:9091"                              # Registry 的 -metrics-addr
  Interval: 5m     # 既是抓取周期，也是落库粒度：计数器/量表本就是累计值，窗口收尾抓一次即是代表值
  Retention: 2160h  # 90 天，默认值；超期由独立的保留期清理协程每天清理一次
```

采集器定时向每个来源的标准 Prometheus 文本 `/metrics` 发 HTTP GET（复用现有 `-metrics-addr`，不新增内部协议或鉴权机制——与 README「可观测性」一节"指标端点应处于受控网络"的立场一致，边界由网络位置而非端点自身鉴权负责），用 `common/metrics.ParseExposition`（现有 Prometheus 文本写入器的逆操作，零新依赖）解析，按 `internal/metricshistory` 的封闭标签白名单聚合——例如 `tunnel_server_slots_total` 只保留 `class`/`state`，跨全部 `node_id` 求和，因此历史数据的基数不随机群规模增长——写入固定版本 SQL 迁移落地的 `metrics_history_points` 表（`metric, labels, bucket_at, value`，`(metric, labels, bucket_at)` 唯一索引支持幂等 upsert）。部署上，Gateway/Registry 的 `-metrics-addr` 需要从默认回环改绑到本服务可达的内部网络接口，见 [deploy/README.md](../../deploy/README.md)。

`GET /operator/v1/metrics/history?since=&until=` 由 `requirePlatformSession` 守卫，`since`/`until` 为必填的 RFC 3339 时间戳，按 `internal/logic.HistoryMetricNames` 这份封闭指标名单查询，按 `(metric, labels)` 分组为 Console ECharts 面板需要的多条时间序列返回。供 Console C27（`/operator/metrics`）使用，是平台运维视角，不按租户拆分——现有 Gateway 指标按设计不带 `tenant_id` 标签。

## 请求日志检索（P09/C28）

`request_logs` 保存 Gateway 已通过鉴权的推理前门（OpenAI chat/responses/embeddings/models/images、Anthropic Messages、Ollama chat/generate/embeddings、音频转录/翻译、rerank）的每一次请求，供 Console C28（`/console/requests`、`/operator/requests`）检索。与 `metrics_history_points` 同构：都是「高频追加、按时间清理」的时序数据，因此同样走 PostgreSQL/MySQL 双支持的固定版本 SQL 迁移（`gormstore/requestlogmigrate.go`），而不跟随 `jobs` 那种带状态机的 MySQL-only 先例。

```sql
request_logs(
  id           VARCHAR(64) PRIMARY KEY,  -- Gateway 侧 common/reqid 铸造的 request_id，不是代理键
  tenant_id    VARCHAR(40) NOT NULL,     -- request_logs/0005 由 32 加宽
  key_display  VARCHAR(64) NOT NULL,     -- apikey.Display 的展示形式，不是完整 key 或哈希
  endpoint     VARCHAR(16) NOT NULL,     -- 封闭枚举，Gateway requestLogEndpoint 的短名：models/chat/embeddings/responses/images/messages/messages_count/transcriptions/translations/rerank/ollama_chat/ollama_generate/ollama_embed/gemini_generate/gemini_embed
  status_code  SMALLINT NOT NULL,
  outcome      VARCHAR(24) NOT NULL,     -- 封闭枚举，Gateway 按 HTTP 状态或流终态生成
  duration_ms  BIGINT NOT NULL,
  created_at   TIMESTAMP NOT NULL,  -- PostgreSQL: TIMESTAMPTZ；MySQL: DATETIME(6)
  -- 以下四列由迁移 0003 增加。已知请求模型时填写 model，错误字段用于 HTTP 或流式失败。
  model          VARCHAR(128)  NOT NULL DEFAULT '',  -- 客户端请求的模型
  error_code     VARCHAR(64)   NOT NULL DEFAULT '',  -- 答复客户端的错误码
  error_message  VARCHAR(512)  NOT NULL DEFAULT '',  -- 答复客户端的错误信息
  error_detail   VARCHAR(1024) NOT NULL DEFAULT '',  -- 服务端错误详情，只在运维检索中返回
  -- 以下两列由迁移 0007 增加，只在运维检索中返回。
  queue_wait_ms  BIGINT NULL,   -- Gateway 与 Agent 已记录的排队时间
  claude_cli_ms  BIGINT NULL    -- 已记录的 Claude Code CLI 回合时间
);
-- 索引比照 jobs 表按 (tenant_id, created_at) 与 (tenant_id, status) 的既有模式：
CREATE INDEX idx_request_logs_tenant_created         ON request_logs (tenant_id, created_at, id);
CREATE INDEX idx_request_logs_tenant_outcome_created ON request_logs (tenant_id, outcome, created_at, id);
```

`POST /internal/v1/requestlogs`（`requireSharedSecret(ctx.Config.InternalToken, ...)` 守卫，与 J04 的 Job 内部 API 同一信任级别）接受一批记录，每条自带 `tenant_id`——因为一个 Gateway 副本同时服务多个租户，一个批次可能跨租户。**写入按主键唯一约束加 `clause.OnConflict{DoNothing: true}` 天然幂等**（PostgreSQL 译为 `ON CONFLICT DO NOTHING`，MySQL 译为等价的忽略冲突语义），不先读已有行确认——调用方（Gateway 后台推送器）不关心单条写入结果，只关心整批调用有没有网络层失败，失败则本地丢弃、不重试，与 Gateway README「请求日志中间件与推送」描述的行为对应。批内任何缺少必填字段（`request_id`/`tenant_id`/`endpoint`）的记录被跳过而不是让整批失败，响应用 `accepted` 计数报告实际写入条数。控制面**不校验** `tenant_id` 是否存在——与 Job 内部 API 相同的信任边界。

两个只读检索端点共享 `since`/`until`（可选 RFC 3339 时间戳，缺省表示该端不设边界）、`status`（可选，按 `outcome` 精确匹配）、`request_id`（可选，精确匹配）与 `cursor`/`limit`（复用 `jobs`/`audit_logs` 既有的 keyset 分页）：

- `GET /admin/v1/requests`——`requireSession` 守卫，自动按调用者的 `tenant_id` 过滤，租户无法指定别的 `tenant_id`，响应省略 `tenant_id` 字段。
- `GET /operator/v1/requests`——`requirePlatformSession` 守卫，可用 `tenant_id` 收窄到单个租户，响应保留 `tenant_id` 字段。可用 `model` 按记录中的请求模型名或路由别名完整匹配，区分大小写，筛选在游标分页前执行。省略任一参数或传空值时，该维度不限定。

两个端点都返回已记录的 `model`，以及失败记录的 `error_code`、`error_message`。`error_detail` 只在运维端点返回，因为它可能提到平台节点和运行时，属于内部信息。Gateway 流式失败在 HTTP 200 已发出的情况下仍保留 `status_code=200`，按流终态设置 `outcome` 和固定错误码。空字段在响应中省略。`CreateRequestLogs` 写入前按列宽在 rune 边界截断，过长的值不会导致整批写入失败。运维请求列表有单独的「请求模型」列，可点击「错误信息」查看请求 ID、模型、错误码、错误信息和服务端错误详情。

`GET /operator/v1/requests` 还返回已记录的 `queue_wait_ms` 与 `claude_cli_ms`，单位为毫秒。迁移 `request_logs/0007` 在 MySQL 与 PostgreSQL 上新增两个可空字段，历史记录保持缺省。滚动更新时先让 ControlPlane 完成迁移并接收新字段，再更新 Gateway 的日志推送。

**保留期默认 30 天**（`config.DefaultRequestLogRetention`，`Config.RequestLogRetention` 可覆盖）——比 `metrics_history` 的 90 天短，因为这是逐请求明细而非 5 分钟聚合桶，同等时间窗口下行数级别不同。`internal/requestlogretention` 是一个独立的后台协程，每 24 小时运行一次，按创建时间批量删除过期行；与 `MetricsHistory` 需要显式配置才启动不同，这个清理协程**只要表已迁移就无条件运行**——填充这张表的内部推送 API 只要设置了 `InternalToken` 就已经挂载，不存在一个独立的「是否配置了」的问题。

## 用量账本（STATUS.md 的 P2）

`usage_records` 保存 Gateway 已派发成功的、计量的每一次请求（chat/embeddings/responses/anthropic_messages/ollama_chat/ollama_generate/ollama_embeddings/gemini_generate/gemini_embed，以及 rerank/image_generation/video_generation/studio_collab），供按租户/模型的结算查询使用，取代此前只能靠 `gateway_tokens_total`（副本重启即归零、无模型维度）估算用量的做法。与 `request_logs`/`response_turns` 同一先例，走 PostgreSQL/MySQL 双支持的固定版本 SQL 迁移（`gormstore/usagerecordmigrate.go`）。

```sql
usage_records(
  id                 VARCHAR(64) PRIMARY KEY,  -- Gateway 侧 common/reqid 铸造的 request_id，即去重键本身
  tenant_id          VARCHAR(40)  NOT NULL,  -- usage_records/0004 由 32 加宽
  model              VARCHAR(128) NOT NULL,    -- 已解析的 modelroute 别名，不是客户端自由文本
  endpoint           VARCHAR(24)  NOT NULL,    -- 封闭枚举，七个协议前门之一
  prompt_tokens      BIGINT NOT NULL,
  completion_tokens  BIGINT NOT NULL,
  total_tokens       BIGINT NOT NULL,
  created_at         TIMESTAMP NOT NULL,  -- PostgreSQL: TIMESTAMPTZ；MySQL: DATETIME(6)
  key_id             VARCHAR(40) NOT NULL DEFAULT '',  -- usage_records/0003：发起请求的 API key（0004 加宽）
  user_id            VARCHAR(40) NOT NULL DEFAULT '',  -- usage_records/0003：该 key 的创建者，入账时解析（0004 加宽）
  cache_read_tokens  BIGINT NOT NULL DEFAULT 0,        -- usage_records/0005：从明细取出的缓存读取（prompt_tokens 的一部分）
  cache_write_tokens BIGINT NOT NULL DEFAULT 0,        -- usage_records/0005：缓存写入，含 1 小时缓存
  cost_micro         BIGINT NOT NULL DEFAULT 0,        -- usage_records/0005 起是计价结果，见「计费与充值」
  base_cost_micro    BIGINT NOT NULL DEFAULT 0,
  rate_ppm           BIGINT NOT NULL DEFAULT 0,
  price_source       VARCHAR(16) NOT NULL DEFAULT '',
  details            TEXT NULL,                        -- 计量项明细与计价过程（JSON，带格式版本）
  charged            BOOLEAN NULL                      -- 是否实际扣了余额；计费关闭时写入的与升级前的记录为 NULL
);
CREATE INDEX idx_usage_records_tenant_model_created ON usage_records (tenant_id, model, created_at);
CREATE INDEX idx_usage_records_created              ON usage_records (created_at, id);
CREATE INDEX idx_usage_records_tenant_created       ON usage_records (tenant_id, created_at, id);  -- usage_records/0006
```

表按 `created_at` 按月分区（`usage_records/0002`），主键因此是 `(id, created_at)`。

`POST /internal/v1/usagerecords`（`requireSharedSecret(ctx.Config.InternalToken, ...)` 守卫，与请求日志推送同一信任级别）接受一批记录。批内缺少必填字段（`request_id`/`tenant_id`/`model`/`endpoint`）的记录被跳过而不是让整批失败，响应用 `accepted` 计数报告实际写入条数。请求体上限 `handler.MaxUsageRecordsBodyBytes` 为 4 MiB，按一整批 500 条、每条带满明细的最坏情况（约 2 MB）定量。

**去重**：计费关闭时靠主键 `(id, created_at)` 加 `clause.OnConflict{DoNothing: true}`，依赖 Gateway 重发时沿用首次的 `created_at`。计费开启时由扣费事务在租户行锁下按 `id` 跨所有分区查找，`created_at` 不同的重发也不会重复入账或扣费，见「计费与充值 / 扣费」。

**计量项明细**（2026-11-16）：记录可带 `details`（计量项名称 → 数量，例如 `input.cache_read`）与 `attributes`（请求属性，目前没有生产方），规则在 `common/pricing`：名称格式、每条最多 32 个明细与 8 个属性、数量非负、明细是 `prompt_tokens` / `completion_tokens` 的一部分。不合规时只丢掉这条记录的明细与属性并记一条警告，记录照常入账、按基础价计费，不整批拒绝（Gateway 会丢弃被拒绝的批次）；Gateway 推送前已按同样规则过滤。明细存进 `details`（JSON，校正「父项不小于子项之和」后的完整计量项树），缓存读取与写入另外存进两个数值列供汇总求和。

**按用户与 key 归属**：记录可带可选的 `key_id`（Gateway 填身份里的 key）。入账时控制面按 `(tenant_id, key_id)` 查 `api_keys.created_by` 写入 `user_id`，每批每个 key 只查一次；key 已不存在时 `user_id` 留空，其他读取错误让整批失败由 Gateway 重试。`user_id` 在写入时定格，之后删除 key 或用户不影响归属。`usage_records/0003` 之前的记录两列为空，显示为「未归属」。

**结算规则是对这张只追加表的聚合读取，而不是另外存储的一张派生表**：`SummarizeUsage` 按 `(tenant_id, model)` 分组，在可选的 `since`/`until` 时间窗口内对 `prompt_tokens`/`completion_tokens`/`total_tokens` 求和、对行数计数，在数据库内聚合（`SUM`/`COUNT`/`GROUP BY`）而不是把整批行读到 Go 里再求和：

- `GET /admin/v1/usage/summary`——`requireSession` 守卫，自动按调用者的 `tenant_id` 过滤，响应省略 `tenant_id` 字段。
- `GET /operator/v1/usage/summary`——`requirePlatformSession` 守卫，可选 `tenant_id` 查询参数做跨租户过滤，不传则汇总全部租户，响应保留 `tenant_id` 字段。
- 两个端点都接受可选的 `group_by`：缺省或 `model` 按 `(tenant_id, model)` 分组；`key` 按 `(tenant_id, user_id, key_id, model)` 分组，每行返回有值的 `user_id`、`key_id`，有 `key_id` 时还返回组内最新入账记录时间 `last_used_at`。其他取值返回 400。Console 用这些分组显示用量及密钥的最近使用时间。
- 每行另带 `cache_read_tokens`、`cache_write_tokens`，开启计费时带 `cost_micro`。

**汇总只读取入账时已算好的费用，不重新计价**：费用由「计费与充值」一节在推送端点的入账事务里写进同一张表，汇总仍是一次分组求和。

**逐笔明细**：`GET /admin/v1/usage/records`（租户会话，强制本租户）与 `GET /operator/v1/usage/records`（平台会话，可选 `tenant_id`），新的在前，游标分页、每页最多 200 条，可选 `since`、`until`、`model`、`key_id`。明细 JSON 解码后重新组装，不透传原文：租户版不含价目表参照条目、方案与配置版本；计费关闭时不含任何费用与单价字段；没有明细的旧记录按总数补出 input、output 两行。分页走 `usage_records/0006` 的 `(tenant_id, created_at, id)` 索引。

**保留期默认 400 天**（`config.DefaultUsageRecordRetention`，`Config.UsageRecordRetention` 可覆盖）——比 `request_logs` 的 30 天长得多，因为这里支撑的是结算而非诊断：几个月后的一次账单争议仍然需要这条账本记录。`internal/usageretention` 是一个独立的后台协程，每 24 小时运行一次，与 `internal/requestlogretention` 同一形状但不共享代码——两张表是互不相关的数据、互不相关的保留策略；与 `MetricsHistory` 不同，这个清理协程**只要表已迁移就无条件运行**。

2026-11-16 起，迁移、分组汇总与逐笔明细查询都有 gormstore live 用例，在临时 PostgreSQL 16 与 MySQL 9.7 上通过。

## 计费与充值

租户预付购买**美元**（1 点 = 1 美元），用量按「官方价目表 × 倍率」计价后从余额扣减，prepaid 租户余额耗尽后 Gateway 返回 402；计价规则、运维设置与升级步骤见[按 token 计价](../../docs/billing-token-pricing.md)。支付服务商是 Dodo Payments、支付宝（一人付，2026-11-11 新增）与易支付（EZFP，2026-11-12 新增），可任意并存，也可只配一个（`Billing.Enabled` 至少需要其一）。Dodo 与易支付是法币结账通道，服务充值包、账号包月与预售，易支付只收 CNY 标价的商品；支付宝（一人付）兑换额度。规则见下文「支付宝（一人付）」「易支付（EZFP）」、[支付宝说明](../../docs/billing-alipay.md)与[易支付说明](../../docs/billing-ezfp.md)。支付与按用量扣费由 `Billing.Enabled` 开关控制，**默认关闭**：关闭时支付路由不挂载（`404`）、Key 校验不因余额拦截，用量推送仍只写账本。账号包月、余额管理与账目读取可由 `AccountSales.Enabled` 独立开启，无需支付服务商；两个开关都关闭时不挂载任何计费路由。

```
Console ──/admin|/operator 白名单──▶ 控制面 ──SDK──▶ Dodo（结账会话、客户、客户门户）
Dodo ──webhook（Standard Webhooks 签名）──▶ 控制面：入账/退款/争议，同一事务内改余额并推进 generation
Gateway ──POST /internal/v1/usagerecords──▶ 控制面：按请求时间计价，写账本的同一事务内扣费并累计到计费行
控制面 ──定时──▶ LiteLLM 价目表（新条目自动生效，大幅改价与删除待运维审核）
Gateway ◀──verify 响应带 billing_blocked── prepaid 且余额 ≤ 0 时 Gateway 返回 402
```

### 配置

| 配置 | 默认 | 含义 |
| --- | --- | --- |
| `Billing.Enabled` | `false` | 总开关 |
| `Billing.Dodo.APIKey` / `WebhookSecret` | 空 | 填了任一项即视为配置 Dodo，此时两项都必填，部署里用 `${AISW_DODO_API_KEY}` / `${AISW_DODO_WEBHOOK_SECRET}` 引用；都不填时充值包、结账、客户门户、webhook 与退款路由不挂载 |
| `Billing.Dodo.Environment` | `test` | `test` 或 `live`；APIKey 带 `dodo_test_` / `dodo_live_` 前缀时必须与之一致，防止测试 key 配上 live 环境 |
| `Billing.ReturnURL` | 空 | 配置 Dodo 时必填，绝对 `http(s)` 地址，付款完成或取消后 Dodo 回跳的 Console 计费页 |
| `Billing.SignupGrantCredits` | `0` | 自助注册租户的期初赠送美元（整点）。运维在 Console 保存过注册赠送美元（`billing_settings`）后以数据库为准，此项只作尚未保存时的默认值 |
| `Billing.Alipay.Enabled` | `false` | 开启支付宝（一人付）；API Key 只从环境变量 `opcpay_api_key` 读取，缺失时启动失败 |
| `Billing.Alipay.CreditsPerUnitMicro` | 空 | 开启时必填，每 1 次 / 1 积分兑换的 micro 美元，1 – 10^12 |
| `Billing.Alipay.ReturnURL` | 空 | 可选，HTTPS，主机与端口须与一人付项目网址一致；建议带 `?tab=alipay&alipay_return=1` |
| `Billing.Alipay.BaseURL` | 空 | 可选，覆盖接口基址（默认 `https://ai6666.com/opcpay/api/pay/v1`），须为 HTTPS，供测试替身使用 |
| `Billing.Ezfp.Enabled` | `false` | 开启易支付；只配易支付时可省略 `Billing.Dodo` 与 `Billing.ReturnURL` |
| `Billing.Ezfp.PID` | 空 | 开启时必填，商户 ID（正整数） |
| `Billing.Ezfp.PrivateKey` / `PublicKey` | 空 | 开启时必填，商户 RSA 私钥与平台 RSA 公钥（裸 base64 或 PEM），部署里用 `${AISW_EZFP_PRIVATE_KEY}` / `${AISW_EZFP_PUBLIC_KEY}` 引用；启动时解析，格式错误启动失败 |
| `Billing.Ezfp.Types` | `[alipay, wxpay]` | 提供给租户的付款方式，只能是 `alipay`、`wxpay`、`usdt`，不可重复；`usdt` 不在默认值中，须明确列出（USDT 仍按人民币金额下单，由易支付换算） |
| `Billing.Ezfp.NotifyURL` / `ReturnURL` | 空 | 开启时必填，绝对 HTTPS，不带凭据、query、fragment，≤512 字节；前者是本控制面公开的 `/billing/v1/ezfp/notify`，后者是 Console 计费页 |
| `Billing.Ezfp.BaseURL` | 空 | 可选，覆盖接口基址（默认 `https://www.ezfp.cn/`），须为 HTTPS，供测试替身使用 |
| `Billing.PriceCatalog.URL` | LiteLLM（GitHub raw） | 远端价目表；可换成镜像或 GitHub API 地址，拉取时带 `Accept: application/vnd.github.raw`，限 30 秒、20 MB |
| `Billing.PriceCatalog.RefreshInterval` | `24h` | 远端同步间隔，最短 10 分钟；`0` 只用内置快照 |
| `Billing.PriceCatalog.AutoApplyMaxChangePercent` | `30` | 已有条目改价可自动生效的最大相对变动，0–1000 |
| `Billing.LedgerTimezone` | `UTC` | 用量账目日界的 IANA 时区；名称无效拒绝启动，`config` 包内置 `time/tzdata` |

Dodo 控制台里要把 webhook 指向 `<控制面地址>/billing/v1/dodo/webhook`，订阅 `payment.succeeded`、`payment.failed`、`payment.cancelled`、`refund.succeeded`、`dispute.opened`、`dispute.won`、`dispute.cancelled`。`deploy/docker-compose.yaml` 把控制面端口只绑定在 `127.0.0.1`，Dodo 要能投递，需要由反向代理把这一条路径（且只需这一条）暴露到公网。

### 单位与模式

- **美元与 micro**：1 点 = 1 美元 = 1,000,000 micro（`model.MicroPerCredit`），余额、账目、订单都以 micro 存 `BIGINT`。单价单位是「micro 点 / 百万单位」（token 计量项即每百万 token），倍率以百万分之一为单位（`pricing.RateOne`）。
- **计价**（2026-11-16，取代按别名的输入、输出两价）：`common/pricing.Compute` 是不依赖存储的纯函数，按计量项树计费——每个计量项按「自身数量 − 子项数量」、在所选长上下文档位下查单价（同名逐档 → 默认变体 → 父项），用 `math/big` 精确运算，原价与实扣都向上取整，超出 int64 饱和为最大值。单价来源依次是方案固定售价、覆盖价、价目表条目（参照模型或别名本身，完全一致）、默认价，都没有记为 `none`；总倍率 = 模型倍率 × 方案系数。规则详见[按 token 计价](../../docs/billing-token-pricing.md)。
- **按请求时间计价**：`logic/usagepricing.go` 缓存「最新定价配置版本」与「当前价目表」，每批先读两个版本号（`pricing_config_state`、`catalog_sync_state`），变化才重新加载；请求时间早于最新配置的生效时间、或早于价目表最后一次变化（所有单价行中最晚的 `valid_from` / `valid_to`）时回数据库按时间查询；租户方案每批只按最早与最晚的请求时间各查一次。请求时间在未来时按当前时间。
- **计费模式按租户**：新增 `account_monthly` 账号独享包月模式，规则见[账号包月说明](../../docs/billing-accounts.md)；原有 `prepaid` 扣余额、余额 ≤ 0 时拦截；`exempt` 只记录费用、不动余额也不拦截。`tenant_billing` **没有行即视为 exempt**，因此存量租户与 BootstrapToken 创建的租户无需回填即保持原行为；`Billing.Enabled` 时自助注册的租户在租户行写入之后、owner 写入之前写入 prepaid 行与 `grant` 账目（这两行在同一个 store 事务里）。租户行、计费行、owner 之间没有事务，但这个顺序保证失败时留下的是一个没有 owner 的惰性租户，而不是一个能登录、却因缺行而被当作 exempt 的租户。运维可随时切换模式。exempt 租户也能购买美元，美元会入账，但在切换为 prepaid 之前不会被使用。
- **只计 token**：图像生成、工作流 Job 等不按 token 计量的前门只受准入约束，不扣费。

### 数据

`billing` 迁移命名空间（`migrations/billing/{postgres,mysql}/0001_billing.sql`，两种数据库都支持，与基础表同一套校验和与 dirty 检查）：

| 表 | 作用 |
| --- | --- |
| `tenant_billing` | 每租户一行：`mode`、`balance_micro`、`dodo_customer_id`；`0014` 起另有尚未封账的用量累计（`usage_acc_*`）与上一条账目时间 `last_ledger_at`；`0016` 起另有 `gift_balance_micro`（余额中赠送的部分）与 `usage_acc_gift_micro`（待封账用量中从赠送美元扣除的部分） |
| `credit_packages` | 充值包（`pkg_`）：`fixed` 为固定价格产品对应固定美元；`custom` 为 Dodo Pay What You Want 产品，按 `credits_per_minor_unit_micro` 换算，金额在 `min_amount_minor`–`max_amount_minor` 内 |
| `model_prices` | 旧的别名单价（`*` 为默认价）。2026-11-16 起只在首次读取定价配置时转换成第一个配置版本，之后不再读写，表保留供回退对照 |
| `catalog_models` / `catalog_prices` / `catalog_pending` / `catalog_sync_state` | 价目表（`0012`）：条目与上游原始 JSON、按计量项 / 变体 / 档位的单价（带 `valid_from` / `valid_to`）、待审核变动、同步状态与价目表版本号 |
| `pricing_revisions` / `tenant_price_plans` / `pricing_config_state` | 定价配置（`0013`）：每次修改追加的完整 JSON 文档（参照模型、覆盖价、模型倍率、默认价、价格方案）、租户所属方案历史、配置版本号。首个版本由 `EnsurePricingConfig` 在 `pricing_config_state` 行锁下从 `model_prices` 转换，多副本只写一次 |
| `checkout_orders` | 结账订单（`ord_`）：美元在**创建订单时**算定，webhook 只核对不重算；`dodo_payment_id` 唯一；付款成功后记下实付金额与币种（`paid_amount_minor`/`paid_currency`，`0002_checkout_paid.sql`），退款以它为基准。`provider`（`dodo`/`ezfp`/`opcpay`）与 `pay_type`（易支付的 `alipay`/`wxpay`/`usdt`）见 `0009_ezfp.sql`，旧行为空，空值按 `alipay_amount` 推断为一人付或 Dodo。易支付订单的 `dodo_session_id`/`dodo_payment_id` 存 `ezfp:<trade_no>`，前缀使不同服务商的 id 在唯一索引下不冲突 |
| `credit_ledger` | 余额的全部变动（`led_`）：`grant`/`topup`/`alipay_topup`/`usage`/`refund`/`refund_reversal`/`dispute`/`dispute_reversal`/`adjust`（`account_purchase` 已定义但未使用），带 `balance_after`；`idempotency_key` 唯一。只追加：除存量压缩命令外，控制面不 UPDATE 或 DELETE 这张表。`0014` 起用量账目带 `period_start`、`period_end`、`request_count`；`0016` 起每条账目带 `gift_amount_micro`（本条金额中赠送的部分）与 `gift_balance_after_micro` |
| `billing_settings` | 运维在 Console 保存的计费设置（`0016`），单行 `id = 1`：`signup_grant_micro`、`updated_by`、`updated_at`。没有这一行时注册赠送取 `Billing.SignupGrantCredits` |
| `usage_charges` | 2026-11-16 起不再写入：扣费防重与费用都移到 `usage_records`。保留供 `-migrate backfill-usage-cost` 回填，下一个版本删除 |
| `billing_webhook_events` | 已处理的 `webhook-id`，用于去重 |

费用原本写进独立的 `usage_charges`，理由是不让未开计费的部署承担 `usage_records` 的 schema 变更。`usage_records/0003` 之后这个理由已不成立，而 `usage_charges` 每个请求一行、不分区也不清理，会无限增长，所以 2026-11-16 起费用列与扣费防重都放进按月分区、保留 400 天的 `usage_records`。

### 扣费

`POST /internal/v1/usagerecords` 在计费开启时先为每条记录计价（写入费用列与 `details`），再走 `Store.ChargeUsage(records, now, sealAt)`，一个 **READ COMMITTED** 事务内：按租户 id 顺序对已有的 `tenant_billing` 行加 `FOR UPDATE`（没有行的租户是 exempt，不锁也不补行）→ 按 `id` 普通读 `usage_records`（不带 `created_at`，跨所有分区，按月分区保留 400 天约 14 次主键探查）→ 只插入尚不存在的记录并设置 `charged` → prepaid 租户扣减余额，金额累计到计费行，不再每批写账目（见下文「余额账目」）。Gateway 并发重推同一批时，后到的事务在租户锁上等前一个提交，再读到它的记录，不会重复扣费；`created_at` 不同的重发同样查得到。隔离级别固定为 READ COMMITTED：在 MySQL 默认的 REPEATABLE READ 下，对尚不存在的 id 做锁定读会加间隙锁，两个副本推送互不相关的批次也会互相死锁。由商户自有节点服务的请求照常计价、`cost_micro` 记 0。

**余额账目**（2026-11-16）：累计在三个时机封成一条 `usage` 账目——扣费时发现已过 `Billing.LedgerTimezone` 的午夜（`sealAt`）、`applyCredit` 写入任何其他账目之前（同一事务）、`RunUsageLedgerSeal` 每分钟扫描 `usage_acc_until` 到期的租户（每轮最多 500 个，每个租户一个事务并在锁内复查）。共用规则在 `store/usageledger.go`。账目时间经 `NextLedgerTime` 严格递增（至少比上一条晚 1 微秒；`last_ledger_at` 为空的旧租户先从账目读最新时间）。余额链由共享场景 `storetest.UsageLedger` / `CheckLedgerChain` 守护。只有注册赠送、`applyCredit` 与封账三处写账目，退款、争议、支付宝入账、调整都经过 `applyCredit`。

**购买与赠送美元**（2026-11-24）：余额分为购买美元与赠送美元，`balance_micro` 仍是总余额（拦截只看它），`gift_balance_micro` 是其中赠送的部分，购买部分 = 总余额 − 赠送部分。不变式 `0 ≤ gift ≤ max(balance, 0)` 由 `model.NormalizeGift` 在每次写余额后维持。

- **入账**：写入方在账目上填 `gift_amount_micro`。注册赠送（`grant`）全部为赠送；运维调整按所选类型；充值、支付宝入账、退款、争议及其撤销为 0，只动购买部分。`store.CreditGift` 计算新的赠送余额，并把账目的 `gift_amount_micro` 改写为赠送余额的实际变动：退款或争议扣回的美元多于购买部分时，超出部分从赠送美元中扣，因此赠送余额也是一条余额链（`CheckLedgerChain` 校验）。
- **扣费先扣赠送**：`AccrueUsage` 从赠送部分扣到 0 再扣购买部分，扣掉的赠送美元累计在 `usage_acc_gift_micro`，封账时写进用量账目。
- **负数赠送调整**：要扣的赠送美元多于租户现有时拒绝（`store.ErrInsufficientGift` → `400`），不从购买美元补扣。
- **退款上限**：「只退未用美元」的上限与租户侧可退金额预估只看购买部分（`refundLimit`、`RefundableOrders`），赠送美元不会抬高可退金额。
- **历史数据**：迁移前的余额全部算购买美元，迁移前的账目 `gift_amount_micro` 为 0。

**维护命令**：`-migrate backfill-usage-cost` 把 `usage_charges` 的费用写回没有价格来源的记录（`price_source = legacy`，倍率 1）；`-migrate compact-usage-ledger` 按账目时区合并升级前同一天、中间没有其他账目的连续用量账目，设置了 `Database.MaintenanceDSN` 时用它执行。两者都先检查表结构、可重复执行、以 JSON 行输出进度；`-migrate` 为此同时读取配置文件的 `Billing` 段。

批内超出列宽的记录（`request_id` 64、`tenant_id` 32、`model` 128、`endpoint` 24 字节）与缺字段的记录一样被跳过，不会让整批被数据库拒绝：Gateway 会重试失败的批次并让新批次排在其后，一个每次都失败的批次会卡住所有租户的扣费。Gateway 的用量推送由「从不重试」改为有界退避重试，见 [Gateway STATUS](../aiServeWeaveGateway/STATUS.md#按租户模型的持久化用量账本statusmd-的-p2)。

### 准入与生效延迟

`VerifyKeyHash` 读 `tenant_billing`，prepaid 且余额 ≤ 0 时在 `Verification` 上置 `BillingBlocked`，经 `POST /internal/v1/apikeys/verify` 的 `billing_blocked` 下发；读取失败时整个校验返回错误而不是放行。余额在「可用」与「耗尽」之间翻转的任何写入（扣费、充值、退款、争议、手工调整、切换模式）都在同一事务里 `enqueueRevocation`，提交后 `InvalidateAll`，Gateway 约 1 秒内清空校验缓存；Redis 通知不可用时退回 Key 缓存 TTL。翻转是低频事件，整体清缓存的代价可以接受。

**已接受的超额**：从余额耗尽到请求被拒之间，进行中的请求、Gateway 最长一个 `FlushInterval`（5 秒）的攒批与缓存失效窗口内的请求都会继续扣费，余额可以为负；之后的充值先补上负数部分。这是不在推理热路径上做同步扣减的代价。

### Webhook

`POST /billing/v1/dodo/webhook` 是公开路由，请求体上限 `handler.MaxBillingWebhookBytes`（1 MiB，超出 `413`）。原始字节先按 Standard Webhooks 校验签名与时间戳，失败 `401` 并记一条警告日志；通过后才交给 SDK 解码。SDK 解码不了的已验签事件（比 SDK 更新的事件类型）按 `ignored` 确认，而不是 `401`，否则 Dodo 会一直重投。webhook 密钥在启动时解析，格式错误会让启动失败。不走通用 `decode`，因为验签要原始字节、事件体也会带本服务不认识的字段。处理在一个事务内提交后才返回 `200 {"outcome": ...}`，出错返回 `500` 让 Dodo 重试。去重三道：`webhook-id`（`billing_webhook_events`）→ `dodo_payment_id` 唯一约束 → 账目 `idempotency_key`。

**乱序**：退款或争议事件找不到已付款的订单（它的 `payment.succeeded` 还没成功投递），或 `dispute.won` 早于 `dispute.opened` 到达时，事务整体回滚（连 `webhook-id` 都不记）并返回 `503`，让 Dodo 稍后重投，而不是确认后永久丢失。代价是：同一个 Dodo 账户下不属于本平台的付款，其退款与争议会一直重投，直到 Dodo 放弃。

| 事件 | 处理 |
| --- | --- |
| `payment.succeeded` | 按 metadata 的 `aisw_order_id`/`aisw_tenant_id` 找订单，核对租户、结账会话，**以及币种与订单一致、实付金额（含税）不低于订单金额**；`pending`/`failed` → `paid`，记下实付金额与币种，记入订单美元（幂等键 `topup:<payment_id>`）。核对不符时不入账，结果 `mismatch` 并记错误日志，需要运维介入 |
| `payment.failed` / `payment.cancelled` | `pending` 订单 → `failed` |
| `refund.succeeded` | 按累计退款占**实付金额**的比例扣回美元（向上取整，累计不超过订单美元），幂等键 `refund:<refund_id>`；退款币种与付款不同为 `mismatch`；Dodo 未给出金额时，全额退款按剩余金额处理，部分退款为 `mismatch`；全额退完订单 → `refunded` |
| `dispute.opened` | 扣回订单剩余美元，订单 → `disputed`，幂等键 `dispute:<dispute_id>` |
| `dispute.won` / `dispute.cancelled` | 商户保住款项，退回争议时扣的美元，幂等键 `dispute_won:<dispute_id>` |
| 其他（含 `dispute.lost`、`dispute.accepted`、`dispute.expired`） | `200`，`ignored`；争议开启时扣回的美元保持扣回 |

结账时控制面把 `billing_currency` 固定为充值包币种，并关闭折扣码与币种切换（`allow_discount_code`、`allow_currency_selection` 均为 `false`）。上面的金额核对是第二道防线，针对充值包配错产品的情况，例如自定义金额包配到了固定价格产品上：Dodo 会忽略传入的金额、按产品价收款，订单却已按租户所选金额算好了美元。在 Dodo 测试环境实测：未关闭币种切换时，从日本访问会把 $12.34 本地化为 ¥2,025。

**币种清单（2026-11-11）**：充值包、包月账号与预售的保存和结账只接受 `model.SupportedCurrencies`（与 Dodo SDK `Currency` 枚举一致，`internal/billing/dodo` 测试守护；Console `lib/console/currencies.ts` 镜像并有同步测试），取代原先只检查三位大写字母的正则。起因是一个预售被存成币种 `ISO`：保存通过，结账时 Dodo 拒绝 `billing_currency`，商户只看到 `503`。清单出现前已存的不合法币种不会自动修改：结账返回 `400`，Console 选单保留显示原值，须改选后才能保存。默认测试通过；Playwright 计费 e2e 本机缺浏览器未跑。

乱序到达（例如 `payment.failed` 晚于 `payment.succeeded`）不会把已付订单改回失败。日志只记事件类型、内部 id 与结果，不记 payload、邮箱或卡信息。

### 接口

| 接口 | 守卫 | 说明 |
| --- | --- | --- |
| `GET /admin/v1/billing` | 租户会话 | 模式、余额（另带 `purchased_balance_micro`、`gift_balance_micro`）、是否拦截、上架的充值包 |
| `POST /admin/v1/billing/checkout` | 租户 owner/admin | `{package_id, amount_minor?, provider?, pay_type?}`，`fixed` 包不得带金额，`custom` 包金额须在范围内；省略 `provider` 为 Dodo，`"ezfp"` 须带已配置的 `pay_type` 且商品为 CNY。返回 `201 {order_id, checkout_url}`。经 Dodo 首次购买时为租户创建 Dodo 客户；并发的首次购买以先记录的客户为准。服务商未配置或商品不能经它购买 `404`，选择非法 `400`，服务商出错或超时 `503` |
| `POST /admin/v1/billing/portal` | 租户 owner/admin | 返回 Dodo 客户门户链接（发票、付款记录）；尚无客户时 `404` |
| `GET /admin/v1/billing/ledger`、`/orders` | 租户会话 | 本租户账目与订单，游标分页；订单带 `provider`、`pay_type`，易支付订单的 `payment_id` 是去掉前缀的交易号。用量账目带 `period_start`、`period_end`、`request_count`；账目响应带 `pending_usage`（尚未封账的累计，金额为负：最新一条 `balance_after` 加上它就是余额） |
| `GET /admin/v1/billing/prices` | 租户会话 | 本租户方案下已获授权的路由别名，以及默认 Gateway 中已获授权、在服且有单独定价配置的同名直连模型的各档售价，只给总倍率 |
| `POST /admin/v1/billing/orders/:id/refresh` | 租户会话 | 仅易支付；就本租户一笔待付款的易支付订单查询易支付，已付款则结算，返回订单（同一订单 5 秒内只查一次）；不是本租户的易支付订单 `404` |
| `GET`、`POST /billing/v1/ezfp/notify` | 公开（RSA 签名） | 仅易支付；验签后结算，纯文本答复：最终结果 `200 success`，签名错误 `401 fail`，存储出错 `500 fail` |
| `GET/POST /operator/v1/billing/packages`、`PUT .../packages/:id` | 平台会话 | 充值包管理；下架用 `active: false`，不删除（订单引用它） |
| `GET /operator/v1/billing/pricing`；`PUT/DELETE .../pricing/models`；`PUT .../pricing/default-prices`；`GET .../pricing/revisions` | 平台会话 | 定价配置与历史版本。修改都须带 `base_revision`（缺失 `400`，过期 `409`），每次追加一个完整版本；别名可能含 `/`，放在请求体或 `?model=`；参照模型须是价目表中未被批准删除的条目 |
| `GET/POST /operator/v1/billing/plans`、`PUT/DELETE .../plans/:id` | 平台会话 | 价格方案；默认方案与还有租户在用的方案不能删除（`409`） |
| `PUT /operator/v1/billing/tenants/:id/plan` | 平台会话 | `{plan_id}`，`null` 回到默认方案；方案不存在 `400` |
| `GET /operator/v1/billing/effective-prices` | 平台会话 | 路由别名 ∪ 已配置别名的价格来源、参照条目、基础价与售价，可选 `plan_id`（不存在 `404`）；另带 `unpriced_aliases`、`unpriced_requests_24h` |
| `GET /operator/v1/billing/catalog`、`.../catalog/pending`；`POST .../catalog/sync`、`.../catalog/pending/approve`、`.../reject` | 平台会话 | 价目表查询（`q` 前缀）与同步状态、待审核变动、立即同步（路由超时 60 秒）、批准或拒绝 |
| `GET`、`POST /operator/v1/billing/catalog/pending/approve-all` | 平台会话 | `GET` 返回整个队列的 `{revision, count, removals}`。`POST {revision}` 在同一事务中批准确认过的整批提案，返回 `{approved}`，队列变化时返回 `409`。成功的提案逐条记录审核历史，写入路由超时为 30 秒 |
| `GET /operator/v1/billing/tenants` | 平台会话 | 租户及其 owner 邮箱（`owner_email`：最早的有效 owner，无有效 owner 时取最早的 owner；无 owner 时省略）、模式、余额（另带购买与赠送两部分）、方案与尚未封账的累计；`status`、`q` 筛选同 `GET /operator/v1/tenants` |
| `PUT /operator/v1/billing/tenants/:id/mode` | 平台会话 | `{mode}`，`204` |
| `POST /operator/v1/billing/tenants/:id/adjust` | 平台会话 | `{amount_micro, credit_type?, reason}`，写 `adjust` 账目；`credit_type` 为 `gift`（省略时的默认值）或 `purchased`，其他值 `400`；扣减的赠送美元多于租户现有时 `400` |
| `GET`、`PUT /operator/v1/billing/settings` | 平台会话 | 计费设置：`{signup_grant_micro, saved, updated_by?, updated_at?}`。`PUT {signup_grant_micro}` 须 ≥ 0（缺失或负数 `400`），对此后注册的租户生效；`saved` 为 false 表示仍取配置文件默认值。仅 `Billing.Enabled` 且配置了服务商时挂载 |
| `GET /operator/v1/billing/orders`、`/ledger` | 平台会话 | 跨租户，可选 `tenant_id`；带 `tenant_id` 时账目响应带 `pending_usage` |

旧的 `/operator/v1/billing/model-prices` 于 2026-11-16 移除。公开目录 `GET /billing/v1/catalog` 的模型价格改为默认方案下的售价：保留 `input_micro_per_mtok` / `output_micro_per_mtok`（基础档售价），另带 `items` 列出全部计量项与档位；没有任何单价的别名不列出。

公开只读 `GET /billing/v1/plan-prices`（无需会话，仅 `Billing.Enabled` 时存在，否则 404）按原样列出全部价格方案：每项 `{id, name, default, prices}`，默认方案在前、其余按 id，`prices` 与目录的模型价格同形（路由别名在该方案下的售价，已含模型倍率、方案系数或方案固定售价；没有任何单价的别名不列出）。不含倍率、价目表参照与租户数。`updated_at`（UTC RFC 3339）取生效中定价版本的 `effective_at` 与官方价目表最后一次变化时间中较晚者，只发布新路由、不改价时它不变；`Cache-Control: public, max-age=60`。Console 的 Folkbench 价格接口 `GET /api/pricing` 把每个方案转换为一个分组。

结账与门户两条路由会调用 Dodo，单独设了 `handler.BillingCallTimeout`（9 秒）的超时，低于 Console 默认 10 秒的上游超时；其余路由沿用服务默认的 3 秒。SDK 单次尝试 4 秒、最多重试 1 次，整体再受这条路由超时约束。超时可能留下一张永远 `pending` 的订单，或一个未被记录的 Dodo 客户，两者都不影响余额。

`GET /admin/v1/billing` 的 `payment_methods` 为 `{dodo, alipay, ezfp, ezfp_types}`，充值包另带 `dodo_available`/`ezfp_available`；Dodo 或易支付之一配置时挂载充值包、三个结账、退款申请与运维退款路由，客户门户与 Dodo webhook 只随 Dodo 挂载。

写操作的审计动作：`billing.package.create`/`update`、`billing.tenant.mode`、`billing.tenant.adjust`（说明中带 `credit_type`）、`billing.settings.update`（说明中带修改前后的 `signup_grant_micro`）、`billing.checkout.create`（易支付结账在说明中带 `via ezfp <type>`）；定价与价目表：`billing.pricing.model.set`/`delete`、`billing.pricing.default.set`、`billing.plan.create`/`update`/`delete`、`billing.tenant.plan`、`billing.catalog.sync`/`auto_apply`/`approve`/`reject`（一次同步按条目写的审计最多 200 条，另有一条摘要）。`billing.price.update`/`delete` 只出现在旧记录中。

### 支付宝（一人付）

额度在支付宝，美元在本服务。租户在支付宝购买次数或积分（`QUANTITY` + `COUNT`/`POINT`）套餐，额度留在支付宝；在 Console 兑换时控制面先持久化兑换记录（`apr_` id 即一人付幂等编号，数量与美元在创建时按配置比例算定），再调用 `/consume`，只有 `SUCCEEDED`、`confirmed=true` 且编号、数量、单位一致时，才在同一事务里把记录标为成功并以 `alipay:<id>` 幂等键记入 `alipay_topup` 账目。`FAILED`（或 `/consume` 本身被 `400`/`409 CONFLICT` 拒绝）标为失败；`PROCESSING`/`UNKNOWN`/超时/5xx 保持 `pending`，之后用原编号查 `/consumption`，`404` 时以原参数重发 `/consume`，绝不换号再扣。确认成功但字段不符的答复记错误日志并保持待确认，等运维介入。每个租户同时只能有一笔待确认兑换；后台每分钟恢复一批（≤10 笔、创建满 30 秒的）待确认记录，覆盖进程重启。同一兑换两次恢复至少间隔 5 秒，避免共享的 120 次/分钟限流被刷光。

**自动兑换（2026-12-07）。** 支付宝常在自己的 App 内回跳，那里没有 Console 登录态，原先靠浏览器回跳后兑换的美元因此不入账。现在购买意图记录用途 `purpose`（`credits`、`presale`，旧版 Console 为空），由 `RunAlipayAutoRedeem` 每 20 秒运行一轮 `AutoRedeemAlipay`：列出近 24 小时内用途为 `credits`、状态为 `ready`/`unknown` 的购买（`ListAlipayPurchases`，至多 500 条），按租户取最新一条。购买后 30 分钟内每轮都读，之后每 5 分钟读一次；每轮至多 10 个租户，从未读过和最久之前读过的优先。概览读到待入账额度时清掉该租户的读取时间，下一轮就读。读取时跳过以下租户：1 小时内为预售购买过的，以及有待确认兑换的（交给恢复流程）。剩余额度大于 0 时，取 `min(剩余, max_amount)`，以新 `apr_` id 同时作 `action_id` 与幂等编号，先保存再 `/consume`，创建人记为购买者，结算与审计和手动兑换相同。读取时间只存在内存里，重启后最多多读一次。每轮一人付调用至多为 2 次目录调用（缓存 60 秒）加 10 次 `/access`，有额度时再加 `/consume`。概览新增 `auto_redeem`：租户可兑换、近 24 小时内为美元购买过、且不在预售保留期内时为 true，Console 此时不显示「入账」按钮。迁移 `billing/0017_alipay_purchase_purpose.sql` 新增 `alipay_purchases.purpose` 与索引 `idx_alipay_purchases_purpose_created (purpose, created_at)`。

一人付不报告逐笔付款，也没有退款（`/refunds` 等返回 501）：购买入口 `READY`、页面回跳、扫码都**不**入账，Console 回跳后只在有限次数内重新读取额度。买断/时长模式或尚未 `ENABLED` 的项目，概览如实返回 `supported`/`can_purchase`/`can_redeem` 为 false，购买与兑换返回 `409`，不调用一人付。能力与套餐缓存 60 秒；每个操作的一人付调用合计受 8 秒期限约束（路由 9 秒，低于 Console 的 10 秒），写操作与请求解绑，客户端离开不会截断要记录的核销。一人付用户 ID 是会话中的租户 id，请求体只接受 `action_id`、`sku_id`、`amount` 与购买的 `purpose`（未知字段 `400`）。

| 接口 | 守卫 | 说明 |
| --- | --- | --- |
| `GET /admin/v1/billing/alipay` | 租户会话 | 套餐（价格以支付宝为准）、剩余额度（读不到时 `access: null`）、兑换比例、可否购买/兑换、待确认兑换、是否自动兑换（`auto_redeem`） |
| `POST /admin/v1/billing/alipay/purchases` | 租户 owner/admin | `{action_id, sku_id?, purpose?}`，`purpose` 为 `credits`/`presale`/不填，其他取值 `400`；先存购买意图再调 `/purchase`，同一 `action_id` 重试原样重发；返回 `201 {id, purchase_url}`。入口失败/过期 `409`，一人付不可用或结果未知 `503` |
| `POST /admin/v1/billing/alipay/redemptions` | 租户 owner/admin | `{action_id, amount}`；成功或失败 `200`，仍待确认 `202`，已有其他待确认兑换 `409` |
| `GET /admin/v1/billing/alipay/redemptions` | 租户会话 | 本租户兑换记录，游标分页 |
| `POST /admin/v1/billing/alipay/redemptions/:id/refresh` | 租户会话 | 恢复一笔待确认兑换，返回当前状态（`200`/`202`） |
| `POST /admin/v1/billing/presales/:id/alipay` | 租户 owner/admin | `{action_id, amount}`，`amount` 须等于预售的 `alipay_amount`；成功或失败 `200`，待确认 `202`；名额已满或数量过期 `409` |

迁移 `billing/0007_alipay.sql` 新增 `alipay_purchases` 与 `alipay_redemptions`；`billing/0017_alipay_purchase_purpose.sql` 给购买加 `purpose`；`billing/0008_alipay_presale.sql` 给预售与订单加 `alipay_amount`，给兑换加 `presale_order_id`。

**账号预售的支付宝支付**：兑换记录带 `presale_order_id` 时，不入美元账目，而是结算预售订单。创建时同一事务保存 `pending` 订单（占名额）与 `pending` 兑换；确认核销成功才把订单标为 `paid`（进入待发货），确定失败标为 `failed` 并释放名额，未知结果保持 `pending`。同一 `action_id` 不能用于另一个预售。`alipay_amount > 0` 的订单在 `refundLimit` 中一律拒绝退款。只配支付宝时，`GET /admin/v1/billing` 的 `payment_methods` 为 `{dodo: false, alipay: true}`，公开目录只返回模型单价。审计动作 `billing.alipay.purchase`、`billing.alipay.redeem`。

### 易支付（EZFP）

易支付（彩虹易支付 V2）是第二个法币结账通道，与 Dodo 服务同样的充值包、账号包月与预售，只收 CNY 标价的商品，金额即商品标价；CNY 商品可以不填 Dodo 产品 ID（此时只能经易支付购买，`packageFromInput`、`SaveAccountSale`、`SaveAccountPresale` 与 `model.FiatPayable` 共用这条规则）。租户在结账请求里选择 `provider: "ezfp"` 与 `pay_type`（`alipay`/`wxpay`/`usdt`，后者须运维在 `Types` 中开启）。规则与开通步骤见[易支付说明](../../docs/billing-ezfp.md)。

- **下单**：先存 `pending` 订单（`provider=ezfp`、`pay_type`），再以 `method=jump` 调 `api/pay/create`，`out_trade_no` 为订单 id，`param` 为租户 id，`clientip` 为请求来源（控制面只看到 Console 的地址）；把 `ezfp:<trade_no>` 记为会话 id。下单失败（含结果未知）标记订单失败、释放账号占用或预售名额，返回 `503`。请求以商户私钥 SHA256WithRSA 签名；`code=0` 的答复以平台公钥验签并检查时间戳在 ±300 秒内，不通过一律视为结果未知。
- **结算**：通知（GET 或 POST 表单）只验签、不限时间戳新旧；查询答复同样验签。两者都在核对商户 ID、交易状态与订单服务商后，归约为 `store.BillingEvent`（`Provider: ezfp`，事件 id `ezfp:pay:<trade_no>`，付款与会话 id `ezfp:<trade_no>`，CNY），走 `ApplyBillingEvent` 的同一事务与去重；`paymentSucceeded` 新增服务商核对，Dodo 事件（`Provider` 为空）不能结算易支付订单，反之亦然。租户取自订单，`param` 只作交叉核对。
- **补救**：`POST /admin/v1/billing/orders/:id/refresh`（Console 回跳时发一次、「再次确认」每次一发）与后台 `RunEzfpRecovery`（每分钟，≤20 笔创建满 30 秒、未满 2 小时的待付款易支付订单；同一订单两次查询至少间隔 5 秒）都调用 `api/pay/query`。易支付报告已退款或冻结的待付款订单记错误日志，留给运维。
- **退款**：`submitRefund` 先按订单服务商分派。易支付以 `rfd_` id 为 `out_refund_no` 调 `api/pay/refund`，答复成功即 `RecordRefundSubmitted(ezfp:<refund_no>)` 并合成带 `RefundRequestID` 的 `refund_succeeded` 事件立即结算；`code≠0` 为拒绝（失败并退回冻结美元）；其他错误保持 `processing`，恢复循环以 `api/pay/refundquery` 查询：1 成功、0 失败，查不到时留给运维 `fail`，不自动重发。退款申请、审批与运维退款在 Dodo 或易支付之一配置时可用；订单所属服务商未配置时，租户申请返回 `409 order_state`，已批准的退款以 `the order has no payment or product to refund` 失败。

迁移 `billing/0009_ezfp.sql` 为 `checkout_orders` 增加 `provider`、`pay_type` 与索引 `idx_checkout_orders_provider (provider, status, created_at)`。新建的 Dodo 与一人付预售订单也会写明 `provider`。控制面与 Console 须一起升级，Gateway 与 Agent 不需要升级。

### 依赖

易支付也没有引入依赖：`internal/billing/ezfp` 按易支付 V2 文档与参考 PHP SDK 2.0 用标准库手写（`crypto/rsa` 签名验签，只发往 HTTPS 基址、不跟随重定向、答复上限 64 KiB、错误不带上游文本），签名内容与算法由 OpenSSL 生成的固定向量守护；logic 层只看到 `internal/billing.Ezfp` 接口。支付宝没有引入依赖：`internal/billing/opcpay` 按 npm 包 `opcpay` 0.3.4 与其 OpenAPI 1.1.2 契约用 `net/http` 手写（只发往 HTTPS 基址、不跟随重定向、不把上游错误文本或 Key 带进错误与日志），logic 层只看到 `internal/billing.Alipay` 接口。`github.com/dodopayments/dodopayments-go`（锁定 `v1.125.0`）只由 `internal/billing/dodo` import，logic 层只看到 `internal/billing.Provider` 接口。用官方 SDK 而不是手写 `net/http`：结账、客户与门户请求形状，以及 Standard Webhooks 验签（时间戳容差、多签名、密钥轮换）都由它维护。它带入 `github.com/standard-webhooks/standard-webhooks` 与 `github.com/tidwall/{gjson,sjson,match,pretty}`，只进控制面二进制。Console 不引入 npm `dodopayments`、不持有 Dodo 凭据，只经控制面白名单调用上面的接口。

### 已知缺口

- Dodo 测试环境已联调到真实付款（2026-10-29）：结账会话、客户、客户门户都是真实 API 调用；测试卡付款后，用真实的 payment 对象签名投递 `payment.succeeded` 并入账；扣费、余额转负后的 `billing_blocked` 翻转、手工调整后的恢复都已验证。webhook 不是由 Dodo 直接推送的，因为联调机器没有公网地址；Gateway 的 402 没有接真实 Gateway 联调。
- Dodo 测试账户在付款结算前钱包余额为 0，无法发起真实退款（`INSUFFICIENT_WALLET_FUNDS`），因此退款与争议只用按 SDK 结构构造的事件验证过。
- `billing` 迁移、`FOR UPDATE` 扣费事务、余额账目与维护命令都有 gormstore live 用例，2026-11-16 在临时 PostgreSQL 16 与 MySQL 9.7 上通过；真实控制面、Gateway、Agent 与 Console 的端到端计价尚未联调。
- 价目表只用模拟来源与上游原始文件验证，未从真实网络同步。真实 Claude Code、Codex CLI 上报的缓存字段（含 1 小时缓存）未实测。
- `usage_records/0006` 在 PostgreSQL 分区父表上建索引期间阻塞写入，生产规模的耗时未测。
- 配置持久化 Redis 的 Gateway 会在推送前暂存用量，重启后可补推。未配置 Redis、写入失败或队列满时使用内存缓冲，仍可能丢失尚未送达的记录。见 [Gateway 用量账本](../aiServeWeaveGateway/STATUS.md#按租户模型的持久化用量账本statusmd-的-p2)。
- `billing_webhook_events` 还没有保留期清理，会随事件持续增长。`usage_charges` 已停止写入，下一个版本删除。
- 手工调整余额（`/adjust`）没有幂等键，重复提交会记两次；Console 只发送一次、不自动重试。
- 易支付只用模拟接口验证（签名向量、客户端、logic、handler、真实客户端经 HTTPS 的 e2e，临时 PostgreSQL 16 / MySQL 8.0 上的 0009 迁移与 `storetest.EzfpOrders`）：未用真实商户号联调；手机微信 jump 页面、`out_refund_no` 是否真正防重复、通知重投是否重新签名都未实测。`clientip` 是 Console 的地址，微信手机 H5 支付可能因此受限。易支付后台手工发起的退款不会同步进系统；多副本各自运行恢复，查询量随副本数增加。
- 支付宝（一人付）只用模拟接口验证：未配置真实 `opcpay_api_key`，没有只读查询过真实 `/capabilities`、`/product`，没有真实购买与核销。只支持次数/积分套餐；一人付通知（webhook）未接入，到账靠读取额度；一人付无退款，已兑换的美元如需退回只能运维手工调整，支付宝侧额度不返还；支付宝支付的预售订单同样不能在系统内退款。次数包每次核销只能扣 1，预售的支付宝额度数量大于 1 须使用积分包。

## 告警评估与通知（P09/C29）

`internal/alertengine` 新增两张表，供运维定义基于 `metrics_history` 派生指标的阈值告警（Console C29：`/operator/alert-rules`、`/operator/alerts`），与 `request_logs` 一样走 PostgreSQL/MySQL 双支持的固定版本迁移（`gormstore/alertingmigrate.go`）：

```sql
alert_rules(
  id                   VARCHAR(64) PRIMARY KEY,
  name                 VARCHAR(128) NOT NULL,
  metric               VARCHAR(32)  NOT NULL,  -- 封闭枚举，见下
  operator             VARCHAR(8)   NOT NULL,  -- lt/lte/gt/gte
  threshold            DOUBLE NOT NULL,
  consecutive_buckets  INT NOT NULL,           -- 连续多少个 5 分钟桶越界才判定触发
  webhook_url          VARCHAR(512) NOT NULL DEFAULT '',
  enabled              BOOLEAN NOT NULL DEFAULT TRUE,  -- 索引
  created_at, updated_at
);

alert_instances(
  id                VARCHAR(64) PRIMARY KEY,
  rule_id           VARCHAR(64) NOT NULL,      -- 与 status 组成联合索引 idx_alert_instances_rule_status
  status            VARCHAR(16) NOT NULL,      -- firing/acknowledged/resolved，resolved 是终态
  value_at_fire     DOUBLE,
  created_at        TIMESTAMP,                 -- 首次触发时间；复用共享 keyset 分页助手固定的 created_at/id 排序，与 P09a 的 RequestLog.ID 同一命名理由
  last_evaluated_at TIMESTAMP,
  resolved_at       TIMESTAMP NULL,
  acknowledged_by   VARCHAR(40) NOT NULL DEFAULT '',  -- alerting/0003 由 32 加宽
  acknowledged_at   TIMESTAMP NULL,
  notify_status     VARCHAR(16) NOT NULL,      -- pending/sent/failed/skipped
  notify_attempts   INT NOT NULL DEFAULT 0
);
```

`alert_rules.Metric` 只接受 5 个封闭取值：`request_rate`、`success_rate`、`latency_p95`、`token_usage`、`capacity`。这些**不是** `metrics_history.metric` 列的原始值——P08 的采集器只写入原始 Prometheus 计数器/直方图汇总行（`gateway_http_requests_total`、`gateway_http_request_duration_seconds_bucket/_sum/_count`、`gateway_tokens_total`、`tunnel_server_slots_total`）。`internal/alertengine/metrics.go` 的 `DerivedSeries` 把它们折算成语义值，其中 `success_rate`/`latency_p95` 是把此前只存在于 Console 前端 `lib/console/metrics-charts.ts`（`deltaByBucket`/`approxP95`）的近似算法移植成 Go 实现——两端没有共享运行时，是对同一套语义的独立重实现而非共享代码。算法细节见 `internal/alertengine/metrics.go` 源码注释。

评估循环（`internal/alertengine/evaluator.go` 的 `Evaluator.Run`）随服务启动**无条件运行**——不像 `MetricsHistory` 需要先配置外部 Gateway/Registry 地址才启动，告警评估只读同一个数据库里已有的 `metrics_history` 表，没有需要外部前提条件的理由，因此与 P09a 的请求日志保留期清理协程走同一先例。默认每 60 秒一轮（`config.DefaultAlertEvaluationInterval`，`Config.AlertEvaluationInterval` 可覆盖），每轮读取全部 `Enabled=true` 规则，在其 `ConsecutiveBuckets` 窗口内比较派生值与 `Threshold`：全部桶越界且没有已打开（`firing`/`acknowledged`）实例时新建一条 `alert_instances`；已有打开实例时只续 `LastEvaluatedAt`，不重复创建、不重复通知（刻意去抖动，避免同一次故障产生通知风暴）；条件不再满足且存在打开实例时转 `resolved`。

`internal/alertengine/webhook.go` 的 `Sender` 在每次 firing/resolved 状态转换、且规则配置了 `WebhookURL` 时投递一次固定 JSON payload：标准库 `net/http`，**固定 3 次尝试、指数退避（1s、2s）、每次尝试 5 秒超时**，全部失败后把该实例的 `NotifyStatus` 置为 `failed`、`NotifyAttempts` 记为已尝试次数，此后不再重试、不入持久投递队列——运维在 `/operator/alerts` 列表里能看到发送失败，需要时自行核实下游 Webhook 网关。

API 全部挂 `requirePlatformSession`，写操作复用 `audit_logs`（`TenantID=model.PlatformScope`）：

- 规则 CRUD（5 个端点）：`POST`/`GET`/`GET /:id`/`PATCH`/`DELETE` `/operator/v1/alert-rules`。
- 实例（2 个端点）：`GET /operator/v1/alerts`（列表，支持按 `status`、时间窗口分页，复用既有 `store.ListQuery`/`Page[T]`）、`POST /operator/v1/alerts/:id/acknowledge`（`firing` → `acknowledged`；对已 `resolved` 的实例返回冲突错误，不允许状态倒退）。

## Responses 持久会话（P2）

Gateway 的 `POST /v1/responses` 默认无状态：`store`/`previous_response_id` 均被拒绝。本项让这两个字段在配置了本控制面时生效，沿用 Job 持久化（J01–J08）已经确立的形状——控制面表 + 内部 CRUD API + Gateway 客户端——而不是重新设计一套模式。

```sql
response_turns(
  id                     VARCHAR(64) PRIMARY KEY,  -- Gateway 铸造的 response id
  tenant_id              VARCHAR(40) NOT NULL,  -- response_turns/0003 由 32 加宽
  previous_response_id   VARCHAR(64) NOT NULL DEFAULT '',  -- 空表示根轮次
  model                  VARCHAR(128) NOT NULL DEFAULT '',
  messages               TEXT NOT NULL,  -- 不透明 JSON，本服务从不解析
  created_at             TIMESTAMP NOT NULL          -- 与 tenant_id 组成 idx_response_turns_tenant
);
```

与 `jobs`/`job_artifacts`（仅 MySQL）不同，`response_turns` 走与 `request_logs`/`alert_rules` 相同的 PostgreSQL/MySQL 双支持固定版本迁移（`gormstore/responseturnmigrate.go`，命名空间 `response_turns`）——本功能不是 Job 那条主线的一部分，没有理由继承它「仅 MySQL」的既有决定。

**一轮只存自己的贡献，不存累积历史**：`messages` 是这一轮自己的输入（system 指示、用户输入）加上 assistant 的回复，不是从根轮次到这一轮的完整对话。续接一段对话时，Gateway 沿 `previous_response_id` 逐跳调用 `GetResponseTurn` 走到根，再按时间顺序拼接每一跳的 `messages`——这份链式遍历逻辑完全在 Gateway 一侧（`httpapi/responsespersist.go` 的 `loadResponsePrefix`），本服务只负责单跳的存取。这个决定的直接后果是：写入的数据量与对话轮数成正比而非平方，但读取一段长对话需要多次往返而非一次；`loadResponsePrefix` 把这个往返数量有界（默认 50 跳），超出时拒绝而不是默默截断历史。

内部 API（`InternalToken` 守卫，与 Job 端点共用同一把密钥，理由同 Job：这是 Gateway 就自己调用方的业务在与本服务对话，不是租户会话）：

- `POST /internal/v1/responses`：`CreateResponseTurn`，同一租户下重复的 `response_id` 是幂等成功（返回已有行），不是冲突——与 `CreateJob` 相同的「提交结果未知」窗口处理方式。
- `GET /internal/v1/responses/:id?tenant_id=...`：`GetResponseTurn`，`tenant_id` 是查询参数而非从会话推断——这里没有会话，只有 Gateway 自己的断言，与 `GET /internal/v1/jobs/:id` 相同。

Gateway 侧：`controlplaneclient.ResponsesClient`（`CreateTurn`/`GetTurn`，与 `JobsClient` 同构：`ErrNotFound`/`ErrConflict`/`ErrInvalidRequest`/`ErrOutcomeUnknown` 同一套词汇）+ `ResponsesPersister` 适配器满足 `httpapi` 自己声明的窄接口 `ResponsesPersistClient`（打破导入环，与 `GatewayPersister` 之于 Jobs 同理）。`store:true` 的写入侧是有界异步（信号量限流的 fire-and-forget，默认并发 8，绝不阻塞调用方正在等待的响应，掉线时计入 `gateway_response_persist_dropped_total`/`gateway_response_persist_failed_total`）；`previous_response_id` 的读取侧是同步的——调用方点名了一段具体对话，必须在这次请求内得到确切答案（未知 id 答 400，控制面不可达答 503），而不能因为一次后台写入还在路上就悄悄给出一段更短的历史。详见 [Gateway STATUS「Responses 持久会话」](../aiServeWeaveGateway/STATUS.md#responses-持久会话p2)。

未配置本控制面（`-control-plane-addr` 为空）时，`store`/`previous_response_id` 的行为与本功能存在之前完全一样：均被拒绝。已知缺口：无自动保留期清理（`response_turns` 会话内容可能包含长期 Prompt，目前无过期回收，与 `request_logs`/产物保留期清理不同）；未接入真实 PostgreSQL/MySQL 的 live 测试验证双数据库迁移（默认测试套件与 `memstore` 等价单元测试已通过即视为完成，与 P09 新增表同一先例）。

## 租户 Agent AI 服务与模型目录

`GET /admin/v1/models` 使用租户会话认证，允许 owner/admin/member 读取连接到 `Fleet.Gateways` 第一个 Gateway 的 Agent 所上报的服务与模型，不使用 Gateway 的 `local_runtimes`。接口与平台机群 API 分开，显式投影为 `{collected_at, partial, services: [{agent_id, service_id, node_online, scope, kind, state, version, models: [{id, capabilities}]}]}`；`scope` 为 `dedicated` 表示调用方租户自有的 `tnode.` Agent 或其持有未到期租约的购买账号，其余为 `cloud`（平台运维共享，含免费与收费），Console `/console/models` 据此分「全部 / 在线AI / 独享AI」三个 Tab；仅公开 Agent 标识与其服务 ID 来区分上报来源；不返回 Gateway 副本标识、内部地址、凭据或自由诊断文本，也不读取任何租户的 Job/用量数据。`node_online` 表示 Agent 连接状态；离线 Agent 保留最近一次上报，并由 Console 标注为历史观测。目录共享给所有已登录租户；它不是租户可调度模型的授权目录。Gateway 读取失败保留 `partial=true` 并返回空 services，Console 将其显示为读取失败；未配置 Fleet 时不挂载端点。客户端不能选择其他 Gateway 或指定租户。平台令牌不能代替租户会话读取此接口，原 `/operator/v1/nodes` 仍只对平台运维开放。

## API 参考文档（租户）

租户控制台「API 文档」页面的内容存放在 `api_docs` 表里，而不是写死在 Console：新增一个模型或能力只需加一份文档，不必发布 Console。PostgreSQL/MySQL 双支持的固定版本迁移（命名空间 `api_docs`，`gormstore/apidocs.go`）。

```sql
api_docs(
  slug           VARCHAR(128) PRIMARY KEY,   -- 文档键，小写字母/数字/连字符
  category, category_order, sort_order,     -- 导航分组与排序
  title, method, path, summary,             -- 导航列表所需字段，列表读取不加载正文
  content_json   MEDIUMTEXT / TEXT,         -- 整页正文（参数表、示例、附加段落），上限 256 KiB
  status         'published' | 'draft',     -- 草稿对租户不可见，按不存在处理
  source         'seed' | 'operator',
  seed_revision, version,                   -- version 是运维写入的 CAS 令牌
  updated_by, updated_at
)
```

**初始化填充。** `internal/apidocs/seed/*.json` 编译进二进制，每份对应一个 Gateway 端点（当前 19 份：chat/responses/messages/embeddings/rerank/models、图像、语音、Ollama 兼容、工作流与 Job）。控制面每次启动都调用 `logic.SyncAPIDocSeeds`：缺失的插入，仍是 `source=seed` 且 `seed_revision` 更旧的刷新，其余不动。两条语句都是带条件的单条语句，多个副本同时启动也不会互相覆盖；种子格式错误会让启动失败——它与损坏的内嵌迁移同属构建缺陷。

**更新文档的两条路：**

- 开发者随代码一起改：在 `seed/` 下新增 `<slug>.json`，或编辑已有文件并把 `revision` 加一。下次启动时，没被运维动过的行自动更新。文件名必须等于 `slug`，未知字段会被拒绝。
- 运维在线改：Console `/operator/api-docs` 以 JSON 编辑并实时预览。任何一次运维写入都把该行改为 `source=operator`，此后种子更新不再覆盖它；「恢复内置版本」把它交还给种子。有种子的文档不能删除（下次启动会被重新建出），要隐藏就改为草稿。

示例代码与正文里的 `{{BASE_URL}}`、`{{API_KEY}}`、`{{MODEL}}` 由 Console 渲染时替换；`{{API_KEY}}` 永远替换成固定的 `YOUR_API_KEY`，页面不接触真实 Key。

| 方法 | 路径 | 守卫 | 说明 |
| --- | --- | --- | --- |
| GET | `/admin/v1/api-docs` | 公开 | 已发布文档的导航条目（不含正文） |
| GET | `/admin/v1/api-docs/:slug` | 公开 | 单页完整内容；草稿与不存在一样返回 404 |
| GET | `/operator/v1/api-docs`、`/operator/v1/api-docs/:slug` | 平台会话 | 含草稿、来源、版本与 `seeded` |
| POST | `/operator/v1/api-docs` | 平台会话 | 新建，slug 已存在返回 409 |
| PUT | `/operator/v1/api-docs/:slug` | 平台会话 | 整页替换，须带 `expected_version`，版本不符返回 409 |
| POST | `/operator/v1/api-docs/:slug/reset` | 平台会话 | 恢复内置版本，须带 `expected_version` |
| DELETE | `/operator/v1/api-docs/:slug?expected_version=N` | 平台会话 | 仅限无种子的文档，有种子返回 409 |

写入请求体上限 512 KiB（`apidocs.MaxRequestBytes`），超出返回 413；每次运维写入与审计行（`api_doc.create/update/reset/delete`）在同一事务提交；启动时的种子刷新没有操作者，不记审计。

已知缺口：未接入真实 PostgreSQL/MySQL 跑 live 测试（与 P09 新增表同一先例）；文档内容由人维护，与 Gateway 代码之间没有自动一致性校验——改 Gateway 端点时须同步改对应种子并提高 `revision`。

## Agent 账号独享包月（2026-11-09）

Claude Code 与 Codex 均按账号独立售卖；同一 Agent 可分别把两种账号售给不同商户，不把整台 Agent 绑定给单一商户。补充默认测试及竞态检查，覆盖两种账号分别购买、库存可见性和互相拒绝访问；真实上游账号联调尚未验收。

新增 `AccountSales` store 边界及内存/SQL 实现、`account_sales` 库存、`account_purchases` 不可变收据和独立的 `account_sales_lock` 容量锁（billing 命名空间 `0004_account_sales.sql`，PostgreSQL/MySQL）。购买在单个事务中扣美元、绑定唯一商户、延长一个自然月、切换为 `account_monthly`、写 `account_purchase` 账目并提交吊销 outbox；重复 `request_id` 返回原收据。账号目标不可修改，下架仍保留已付款权限，库存不恢复共享。

新增平台账号商品 GET/POST/PUT 与商户库存 GET、购买/续费 POST；`AccountSales.Enabled` 可在无 Dodo 配置时独立开启，`Billing.Enabled` 也继续启用这部分能力。仅开启账号包月时可由运维调整余额，支付端点不挂载、用量不扣美元；Key 校验下发 `accounts` 运行时级授权，商户模型清单同步过滤。完整契约与[升级顺序](../../docs/billing-accounts.md#数据授权与升级)见账号包月说明。必须先更新全部 Gateway，再迁移控制面并启用库存；旧 Gateway 不执行该授权。

**法币标价（2026-11-11）**：账号商品改存 `price_minor`/`currency`/`dodo_product_id`（`billing/0005_account_fiat.sql`，迁移下架现有商品并清零价格、保留已售期限），美元购买 `POST /admin/v1/billing/accounts/:id/purchase`、`store.BuyAccount` 与 `account_purchases` 写入已移除。新增 `POST /admin/v1/billing/accounts/:id/checkout`（仅 `Billing.Enabled`）：锁定账号复核价格与持有者，30 分钟内其他商户的待付款订单视为占用，插入带 `account_id` 的结账订单并以订单金额打开 Dodo「按意愿付费」产品结账；结账未能发起时订单标为失败以释放占用。`ApplyBillingEventRules` 对账号订单在付款成功后经 `BillingTx.AccountSaleByID`/`GrantAccount` 开通一个月、切换 `account_monthly`、写 `account_expires_at` 并提交吊销 outbox，不写美元账目；无法开通时订单保持已付款并返回 `mismatch`。商户自助退款因无美元而被拒，运维退款不缩短期限。内存与 SQL store 共用 `internal/store/storetest` 场景；`billing` 迁移命名空间恢复执行时跳过已生效的加列、删列与建索引。默认与竞态测试通过，临时 MySQL 8.0 实测通过，PostgreSQL live 与真实 Dodo 付款未验收。

**账号预售（2026-11-11）**：新增 `AccountPresales` store 边界及内存/SQL 实现、`account_presales` 表，`account_sales.kind` 与 `checkout_orders.presale_id`（billing 命名空间 `0006_account_presale.sql`，PostgreSQL/MySQL，schema 校验覆盖新表）。预售只定义类型、法币月价、Dodo 产品与名额（1–10000，最多 100 个），类型不可更改；名额统计 30 分钟内的待付款结账与已付款未分配订单。`POST /admin/v1/billing/presales/:id/checkout` 锁定预售行复核价格与名额后建单，结账未能发起时释放名额。`ApplyBillingEventRules` 对预售订单只标记已付款，不开通、不切模式、不写账目。`POST /operator/v1/billing/orders/:id/assign` 经共享规则 `store.AssignPresaleRules` 在 READ COMMITTED 事务中按订单 → 计费行 → 账号的顺序加锁，校验待发货、无进行中退款、类型一致、无其他商户持有或结账占用，然后复用 `GrantAccount`；logic 层另外校验节点专属，成功后使校验缓存失效并记 `billing.presale.assign` 审计。平台订单列表支持 `fulfillment=awaiting`。账号商品创建须带 `kind`，下架商品可以不标价。内存与 SQL store 共用 `storetest.PresaleCheckouts`；在临时 PostgreSQL 16 与 MySQL 8.0 上，gormstore 的迁移、升级保留数据、账号结账与预售等 live 用例通过；原生备份恢复与 Redis 相关 live 用例需要额外环境，未运行。同时修正了既有 `AccountCheckouts` 在非 UTC 时区比较到期时间的断言。真实 Dodo 付款与部署尚未验收。
