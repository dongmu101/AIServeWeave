package httpapi

import (
	"encoding/hex"
	"log/slog"
	"net/http"
	"time"

	"AIServeWeave/common/objectstore"
	"AIServeWeave/common/reqid"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/workflowview"
	"AIServeWeave/service/aiServeWeaveGateway/jobqueue"
	"AIServeWeave/service/aiServeWeaveGateway/messagesession"
	"AIServeWeave/service/aiServeWeaveGateway/moderation"
	"AIServeWeave/service/aiServeWeaveGateway/ratelimit"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
	"AIServeWeave/service/aiServeWeaveGateway/workflow"
	"github.com/redis/go-redis/v9"
)

// Config configures the HTTP front door.
type Config struct {
	// MessagesSessions supplies shared, one-shot Claude continuation affinity.
	// MessagesSessions 提供共享且一次性的 Claude 续接定位。
	MessagesSessions messagesession.Store
	// WorkflowQueue is the shared Redis queue JSON workflow submissions and
	// ComfyUI image generations wait in for capacity. New starts this
	// replica's workers on it and Close stops them. Nil dispatches every
	// submission synchronously and fails it at once when no node has
	// capacity.
	//
	// WorkflowQueue 是 JSON 工作流提交与 ComfyUI 图像生成等待容量所用的共享 Redis 队列。
	// New 在其上启动本副本的 worker，Close 停止它们。为 nil 时每个提交都同步派发，没有
	// 节点空闲时立即失败。
	WorkflowQueue *jobqueue.Queue
	// Verifier resolves API keys against the control plane. When set it is
	// the authority and APIKeys is ignored; see auth.go for the three modes.
	//
	// Verifier 对着控制面解析 API Key。设置了它时以它为准，APIKeys 会被忽略；
	// 三种模式见 auth.go。
	Verifier KeyVerifier
	// StudioSessions verifies Console session tokens for the Studio API
	// (/studio/v1). nil leaves the Studio API unmounted: every /studio/ path
	// then falls through to the ordinary API-key front door and is a 401/404.
	//
	// StudioSessions 为 Studio API（/studio/v1）校验 Console 会话令牌。为 nil 时
	// 不挂载 Studio API：所有 /studio/ 路径都落到普通的 API Key 前门，得到 401/404。
	StudioSessions SessionVerifier
	// StudioStore persists Studio conversations. nil leaves the conversation
	// endpoints unmounted while /studio/v1/me and /studio/v1/models still work.
	//
	// StudioStore 持久化 Studio 对话。为 nil 时不挂载对话端点，/studio/v1/me 与
	// /studio/v1/models 仍可用。
	StudioStore StudioStore
	// StudioFlows persists Studio flows and their runs. nil leaves the flow
	// and run endpoints unmounted.
	//
	// StudioFlows 持久化 Studio 编排及其运行。为 nil 时不挂载编排与运行端点。
	StudioFlows StudioFlowStore
	// StudioCollab keeps collaboration rooms. nil leaves their endpoints
	// unmounted and claims none of their turns.
	//
	// StudioCollab 保存协作房间。为 nil 时不挂载其端点，也不认领其回合。
	StudioCollab StudioCollabStore
	// StudioReplicaID names this replica when it holds a flow run, the
	// same identity it announces to Agents; a per-process suffix is added.
	//
	// StudioReplicaID 是本副本持有编排运行时使用的名称，与它向 Agent 宣告的身份相同；
	// 会追加一个进程级后缀。
	StudioReplicaID string
	// StudioArtifactRetention is how long the files Studio writes to
	// ArtifactStorage itself (inference images, uploaded run inputs) are
	// kept. Zero uses DefaultStudioArtifactRetention. The file cleanup
	// applies it when FileRegistry and ArtifactStorage are set.
	//
	// StudioArtifactRetention 是 Studio 自己写入 ArtifactStorage 的文件（推理图片、
	// 上传的运行输入）的保留时长。为零时采用 DefaultStudioArtifactRetention。设置了
	// FileRegistry 与 ArtifactStorage 时由文件清理执行。
	StudioArtifactRetention time.Duration
	// APIKeys is the static set of accepted Bearer tokens, used when no
	// Verifier is configured. Empty means authentication is disabled — see
	// auth.go's warning about that.
	APIKeys []string
	// Logger receives one line per request (method, path, status, duration,
	// request_id, model) and one line per dispatch failure. It never
	// receives message or embedding input content.
	Logger *slog.Logger

	// Metrics receives the front door's instruments, described by
	// Descriptions. Nil discards them.
	//
	// Metrics 接收前门的仪器，其描述见 Descriptions。为 nil 时全部丢弃。
	Metrics runtime.Metrics

	// Workflows holds the catalogue of registered workflow templates behind
	// an atomic pointer (P03), so a control-plane sync can hot-swap it
	// without a request ever observing a half-applied registry. Nil leaves
	// the workflow routes mounted but registering nothing, so a submit gets
	// the same 404 as an unknown template rather than a route that vanishes
	// depending on configuration.
	//
	// Workflows 用一个原子指针持有已注册工作流模板的目录（P03），因此控制面同步
	// 可以热替换它，而不会让任何请求观察到一份只换了一半的目录。为 nil 时工作流
	// 路由照常挂载但目录为空，因此提交会得到与「模板不存在」相同的 404，而不是
	// 一条随配置忽隐忽现的路由。
	Workflows *workflow.Handle

	// MaxJobs bounds the in-memory job table. Zero uses DefaultMaxJobs.
	//
	// MaxJobs 限制内存 job 表的大小。为零时采用 DefaultMaxJobs。
	MaxJobs int

	// Limiter enforces each tenant's quota.Limits. Nil disables enforcement
	// entirely, which is what a deployment with no control plane gets: there
	// are no limits to enforce when there is nothing issuing them.
	//
	// Limiter 执行每个租户的 quota.Limits。为 nil 时完全关闭执行，未部署控制面的
	// 环境得到的正是这个：没有东西签发限制时，也就没有限制可执行。
	Limiter ratelimit.Limiter
	// Moderation defaults to the built-in enforcing policy when nil.
	// Moderation 为空时使用内置拦截策略。
	Moderation *moderation.Engine

	// Clock stamps job timestamps and drives the background job syncer below.
	// Nil uses the system clock; tests inject a fake so a job's timeline —
	// and the syncer's ticks — are asserted without sleeping.
	//
	// Clock 为 job 的时间戳提供时间，也驱动下面的后台 job 同步器。为 nil 时使用
	// 系统时钟；测试注入假时钟，好在不睡眠的前提下断言 job 的时间线与同步器的节拍。
	Clock runtime.Clock

	// SyncInterval is how often the background syncer sweeps for non-terminal
	// jobs to ask about. Zero uses DefaultSyncInterval.
	//
	// SyncInterval 是后台同步器扫描非终态 job 并询问它们的间隔。为零时采用
	// DefaultSyncInterval。
	SyncInterval time.Duration
	// SyncBatchSize bounds how many jobs one sweep considers. Zero uses
	// DefaultSyncBatchSize.
	//
	// SyncBatchSize 限定一次扫描考虑多少个 job。为零时采用 DefaultSyncBatchSize。
	SyncBatchSize int
	// SyncConcurrency bounds how many of those jobs are asked about at once.
	// Zero uses DefaultSyncConcurrency.
	//
	// SyncConcurrency 限定其中同时被询问的个数。为零时采用 DefaultSyncConcurrency。
	SyncConcurrency int
	// SyncCallTimeout bounds a single background status call. Zero uses
	// DefaultSyncCallTimeout.
	//
	// SyncCallTimeout 限定单次后台状态调用的时长。为零时采用 DefaultSyncCallTimeout。
	SyncCallTimeout time.Duration
	// SyncMaxBackoff caps how long a repeatedly failing job waits between
	// background attempts. Zero uses DefaultSyncMaxBackoff.
	//
	// SyncMaxBackoff 限定一个反复失败的 job 在后台尝试之间最多等待多久。为零时采用
	// DefaultSyncMaxBackoff。
	SyncMaxBackoff time.Duration

	// JobPersistClient writes job records to the control plane's internal
	// Job API (STATUS.md's J04/J05). Nil disables the persister entirely —
	// a deployment with no control plane gets Gateway-local job tracking
	// only, the same degrade a nil Verifier already implies for API keys.
	//
	// JobPersistClient 把 job 记录写入控制面的内部 Job API（STATUS.md 的
	// J04/J05）。为 nil 时完全关闭持久化器——未部署控制面的环境只得到
	// Gateway 本地的 job 跟踪，与 nil Verifier 对 API Key 已经隐含的退化
	// 相同。
	JobPersistClient JobPersistClient
	// PersistInterval is how often the background persister sweeps for jobs
	// whose control-plane record is missing or behind. Zero uses
	// DefaultPersistInterval.
	//
	// PersistInterval 是后台持久化器扫描控制面记录缺失或落后的 job 的间隔。
	// 为零时采用 DefaultPersistInterval。
	PersistInterval time.Duration
	// PersistBatchSize bounds how many jobs one sweep writes. Zero uses
	// DefaultPersistBatchSize.
	//
	// PersistBatchSize 限定一次扫描写入多少个 job。为零时采用
	// DefaultPersistBatchSize。
	PersistBatchSize int
	// PersistConcurrency bounds how many of those writes are in flight at
	// once. Zero uses DefaultPersistConcurrency.
	//
	// PersistConcurrency 限定其中同时在途的写入个数。为零时采用
	// DefaultPersistConcurrency。
	PersistConcurrency int
	// PersistCallTimeout bounds a single write to the control plane. Zero
	// uses DefaultPersistCallTimeout.
	//
	// PersistCallTimeout 限定单次写入控制面的时长。为零时采用
	// DefaultPersistCallTimeout。
	PersistCallTimeout time.Duration
	// PersistMaxBackoff caps how long a repeatedly failing job waits between
	// persistence attempts. Zero uses DefaultPersistMaxBackoff.
	//
	// PersistMaxBackoff 限定一个反复失败的 job 在持久化尝试之间最多等待多久。
	// 为零时采用 DefaultPersistMaxBackoff。
	PersistMaxBackoff time.Duration
	// ArtifactStorage persists generated artifact bytes as they are pulled
	// from the node that produced them (STATUS.md's P04), so they remain
	// downloadable after that node disconnects — see the ControlPlane
	// README's known gap for what the in-memory-only path before P04 could
	// not do. Nil disables byte persistence entirely: artifact metadata
	// (filename/subfolder/type) is still reported to the control plane
	// exactly as before, and downloads always pull live from the node,
	// exactly today's behavior.
	//
	// ArtifactStorage 在产物字节从产出它们的节点被拉取时就地持久化它们
	// （STATUS.md 的 P04），使其在该节点断开后依然可下载——P04 之前那条
	// 仅存于内存的路径做不到什么，见 ControlPlane README 的已知缺口。为
	// nil 时完全关闭字节持久化：产物元数据（文件名/子目录/类型）仍会照常
	// 上报给控制面，下载也始终从节点实时拉取，与今天的行为完全一致。
	ArtifactStorage objectstore.Backend

	// TenantStorage reads the S3 or WebDAV storage a tenant configured for
	// its own files (job artifacts, Studio uploads and images), which then
	// replaces ArtifactStorage for that tenant. Nil keeps every tenant on
	// ArtifactStorage. The file cleanup applies each tenant's retention.
	//
	// TenantStorage 读取租户为自己的文件（job 产物、Studio 上传与图片）配置的 S3 或 WebDAV
	// 存储，该租户的文件随后改用它而不是 ArtifactStorage。为 nil 时所有租户都用
	// ArtifactStorage。文件清理按各租户的保留期执行。
	TenantStorage TenantStorageSource
	// FileRegistry records every file written to ArtifactStorage or a
	// tenant's storage in the control plane's files table, and a cleanup
	// driven by those records deletes expired files. Nil writes files
	// unrecorded and runs no such cleanup.
	//
	// FileRegistry 把写进 ArtifactStorage 或租户存储的每个文件记录到控制面的 files 表，并由
	// 按这些记录运行的清理删除过期文件。为 nil 时写入不做记录，也不运行这种清理。
	FileRegistry FileRegistry
	// Ark reads the Volcengine Ark key a tenant's Studio video node uses:
	// its own, or the platform's. Nil means no tenant has one, and video
	// nodes fail with video_generation_unavailable.
	//
	// Ark 读取租户 Studio 视频节点所用的火山方舟 Key：租户自己的或平台的。为 nil 时所有
	// 租户都没有，视频节点以 video_generation_unavailable 失败。
	Ark ArkSource
	// ArkHTTPClient carries the calls to Ark's API; nil uses the SDK's own.
	// ArkFetchClient downloads the results Ark links to; nil uses a client
	// that refuses internal addresses (objectstore.GuardedHTTPClient).
	//
	// ArkHTTPClient 承载对方舟 API 的调用；为 nil 时使用 SDK 自己的客户端。ArkFetchClient
	// 下载方舟链接的结果；为 nil 时使用拒绝内网地址的客户端（objectstore.GuardedHTTPClient）。
	ArkHTTPClient  *http.Client
	ArkFetchClient *http.Client
	// ArtifactCopyTimeout bounds one artifact's node-to-storage byte copy.
	// Zero uses DefaultArtifactCopyTimeout. It is deliberately separate from
	// PersistCallTimeout, which bounds the lightweight metadata call to the
	// control plane — a byte copy moves a real file and needs a timeout
	// sized for that, not for a JSON round trip.
	//
	// ArtifactCopyTimeout 限定单个产物「节点到存储」的字节复制时长。为零时
	// 采用 DefaultArtifactCopyTimeout。它刻意与 PersistCallTimeout 分开——
	// 后者限定到控制面的轻量元数据调用，而一次字节复制搬运的是真实文件，
	// 需要一个按此设定、而非按一次 JSON 往返设定的时长。
	ArtifactCopyTimeout time.Duration

	// JobRecoveryClient asks the control plane which non-terminal jobs are
	// bound to a node/runtime this replica can currently reach, so a
	// restarted replica can recover the route bindings its in-memory job
	// table lost (STATUS.md's J06). Nil disables the recoverer entirely — a
	// deployment with no control plane has nothing to recover from, the same
	// degrade JobPersistClient and Verifier already follow.
	//
	// JobRecoveryClient 向控制面询问哪些非终态 job 绑定在本副本此刻够得着的
	// 节点/runtime 上，好让一个重启后的副本能恢复其内存 job 表已经丢失的路由
	// 绑定（STATUS.md 的 J06）。为 nil 时完全关闭恢复器——未部署控制面的环境
	// 没有什么可供恢复，与 JobPersistClient 和 Verifier 已经遵循的同一种退化。
	JobRecoveryClient JobRecoveryClient
	// RecoverInterval is how often the background recoverer sweeps currently
	// connected nodes for jobs to recover. Zero uses DefaultRecoverInterval.
	//
	// RecoverInterval 是后台恢复器扫描当前已连接节点、寻找待恢复 job 的间隔。
	// 为零时采用 DefaultRecoverInterval。
	RecoverInterval time.Duration
	// RecoverConcurrency bounds how many nodes are asked about at once. Zero
	// uses DefaultRecoverConcurrency.
	//
	// RecoverConcurrency 限定同时询问多少个节点。为零时采用
	// DefaultRecoverConcurrency。
	RecoverConcurrency int
	// RecoverCallTimeout bounds a single recovery call to the control plane.
	// Zero uses DefaultRecoverCallTimeout.
	//
	// RecoverCallTimeout 限定单次向控制面发起的恢复调用的时长。为零时采用
	// DefaultRecoverCallTimeout。
	RecoverCallTimeout time.Duration

	// ArtifactRecoveryClient lets listArtifacts and downloadArtifact answer a
	// job or artifact this replica has no local record of, by reading back
	// what the control plane already has on file (STATUS.md's Gateway 故障
	// 切换收尾). Nil disables the fallback entirely — a deployment with no
	// control plane, or a local miss that predates this feature, gets
	// exactly today's 404/"job not found".
	//
	// ArtifactRecoveryClient 让 listArtifacts 与 downloadArtifact 能够回答一个
	// 本副本没有本地记录的 job 或产物，做法是读回控制面已经存档的内容
	// （STATUS.md 的「Gateway 故障切换收尾」）。为 nil 时完全关闭这条回退——
	// 未部署控制面的环境，或本功能存在之前就会发生的一次本地未命中，得到的
	// 正是今天的 404/"job not found"。
	ArtifactRecoveryClient ArtifactRecoveryClient

	// ArtifactCleanupClient reaps expired artifact records and their object
	// storage bytes (STATUS.md's P04). Nil disables the cleanup sweeper
	// entirely — a deployment with no control plane, or one that never
	// configured ArtifactStorage, has nothing to sweep, the same
	// nil-degrades pattern JobPersistClient and Verifier already follow.
	//
	// ArtifactCleanupClient 回收已过期的产物记录及其对象存储字节
	// （STATUS.md 的 P04）。为 nil 时完全关闭清理扫描器——未部署控制面、
	// 或从未配置 ArtifactStorage 的部署没有什么可供清理，与 JobPersistClient
	// 和 Verifier 已经遵循的同一种「为 nil 时退化」模式。
	ArtifactCleanupClient ArtifactCleanupClient
	// ArtifactCleanupInterval is how often the cleanup sweeper checks for
	// expired artifacts. Zero uses DefaultArtifactCleanupInterval.
	//
	// ArtifactCleanupInterval 是清理扫描器检查过期产物的间隔。为零时采用
	// DefaultArtifactCleanupInterval。
	ArtifactCleanupInterval time.Duration
	// ArtifactRetention is how long a persisted "output" artifact is kept
	// before the sweeper reaps it. Zero uses DefaultArtifactRetention.
	//
	// ArtifactRetention 是一个已持久化的 "output" 产物在被扫描器回收之前
	// 保留多久。为零时采用 DefaultArtifactRetention。
	ArtifactRetention time.Duration
	// ArtifactPreviewRetention is how long a persisted "temp" (preview)
	// artifact is kept — deliberately much shorter than ArtifactRetention,
	// see artifactcleanup.go's package constants. Zero uses
	// DefaultArtifactPreviewRetention.
	//
	// ArtifactPreviewRetention 是一个已持久化的 "temp"（预览）产物保留多久——
	// 刻意比 ArtifactRetention 短得多，见 artifactcleanup.go 的包常量。为零时
	// 采用 DefaultArtifactPreviewRetention。
	ArtifactPreviewRetention time.Duration

	// AllowedUploadExtensions is the file-extension allowlist (dot-prefixed,
	// case-insensitive) submitRun enforces on a workflow's InputFile parts
	// (STATUS.md's P04). Empty uses DefaultAllowedUploadExtensions — there is
	// no way to disable the check entirely, the same as MaxWorkflowUploadBytes
	// a few lines below it in jobs.go. See uploadformat.go for the byte-sniff
	// check layered on top of this filename check.
	//
	// AllowedUploadExtensions 是 submitRun 对工作流 InputFile 分片强制执行的
	// 文件扩展名允许列表（带前导点、大小写不敏感，STATUS.md 的 P04）。为空时
	// 采用 DefaultAllowedUploadExtensions——没有办法完全关闭这项检查，与
	// jobs.go 里几行之外的 MaxWorkflowUploadBytes 一样。叠加在这层文件名检查
	// 之上的字节嗅探检查见 uploadformat.go。
	AllowedUploadExtensions []string

	// RequestLogClient pushes batches of authenticated front-door request
	// records to the control plane's internal API (STATUS.md's P09/C28).
	// Nil disables request logging entirely — a deployment with no control
	// plane gets no searchable request history, the same nil-degrades
	// pattern JobPersistClient already follows.
	//
	// RequestLogClient 把一批已鉴权的前门请求记录推送给控制面的内部 API
	// （STATUS.md 的 P09/C28）。为 nil 时完全关闭请求日志——未部署控制面的
	// 环境得不到可检索的请求历史，与 JobPersistClient 已经遵循的同一种
	// 「为 nil 时退化」模式。
	RequestLogClient RequestLogClient
	// RequestLogBufferSize bounds the in-memory push buffer. Zero uses
	// DefaultRequestLogBufferSize.
	//
	// RequestLogBufferSize 限定内存推送缓冲的大小。为零时采用
	// DefaultRequestLogBufferSize。
	RequestLogBufferSize int
	// RequestLogBatchSize bounds how many records one push call carries.
	// Zero uses DefaultRequestLogBatchSize.
	//
	// RequestLogBatchSize 限定单次推送调用携带多少条记录。为零时采用
	// DefaultRequestLogBatchSize。
	RequestLogBatchSize int
	// RequestLogFlushInterval is the maximum time a record waits in the
	// buffer before being pushed. Zero uses DefaultRequestLogFlushInterval.
	//
	// RequestLogFlushInterval 是一条记录在缓冲中等待推送的最长时间。为零时
	// 采用 DefaultRequestLogFlushInterval。
	RequestLogFlushInterval time.Duration

	// UsageLedgerClient pushes batches of per-tenant/model token usage to the
	// control plane's internal API (STATUS.md's P2 usage ledger). Nil
	// disables the ledger entirely — a deployment with no control plane gets
	// no durable usage records, the same nil-degrades pattern
	// RequestLogClient already follows.
	//
	// UsageLedgerClient 把一批按租户/模型的 token 用量推送给控制面的内部 API
	// （STATUS.md 的 P2 用量账本）。为 nil 时完全关闭账本——未部署控制面的
	// 环境得不到持久化的用量记录，与 RequestLogClient 已经遵循的同一种
	// 「为 nil 时退化」模式。
	UsageLedgerClient UsageLedgerClient
	// UsageLedgerRedis stages records durably before delivery. The supplied
	// Redis client must support streams and honor context timeouts.
	UsageLedgerRedis    *redis.Client
	UsageLedgerConsumer string
	// UsageLedgerBufferSize bounds the in-memory push buffer. Zero uses
	// DefaultUsageLedgerBufferSize.
	//
	// UsageLedgerBufferSize 限定内存推送缓冲的大小。为零时采用
	// DefaultUsageLedgerBufferSize。
	UsageLedgerBufferSize int
	// UsageLedgerBatchSize bounds how many records one push call carries.
	// Zero uses DefaultUsageLedgerBatchSize.
	//
	// UsageLedgerBatchSize 限定单次推送调用携带多少条记录。为零时采用
	// DefaultUsageLedgerBatchSize。
	UsageLedgerBatchSize int
	// UsageLedgerFlushInterval is the maximum time a record waits in the
	// buffer before being pushed. Zero uses DefaultUsageLedgerFlushInterval.
	//
	// UsageLedgerFlushInterval 是一条记录在缓冲中等待推送的最长时间。为零时
	// 采用 DefaultUsageLedgerFlushInterval。
	UsageLedgerFlushInterval time.Duration

	// ImagesWorkflowID is the registered workflow template POST
	// /v1/images/generations binds a caller's prompt onto (STATUS.md's P2).
	// Empty disables the route: it stays mounted but answers 404, the same
	// "route always mounted, configuration decides" pattern the workflow
	// routes already follow. The caller of httpapi.New (main.go) is
	// responsible for validating at startup that this id, once non-empty,
	// names a template with the required declared inputs and outputs — see
	// main.go's own validation and the Gateway README's 图像生成 section.
	//
	// ImagesWorkflowID 是 POST /v1/images/generations 把调用方提示词绑定到
	// 其上的那个已注册工作流模板（STATUS.md 的 P2）。为空时该路由关闭：
	// 它照常挂载但答复 404，与工作流路由已经遵循的「路由总是挂载、由配置
	// 决定」同一模式。httpapi.New 的调用方（main.go）负责在启动期校验：
	// 一旦这个 id 非空，它必须指向一个声明了所需输入与输出的模板——见
	// main.go 自己的校验与 Gateway README「图像生成」一节。
	ImagesWorkflowID string
	// ImagesGenerationTimeout bounds imagesGenerations' whole synchronous
	// Submit-to-terminal loop. Zero uses DefaultImagesGenerationTimeout.
	//
	// ImagesGenerationTimeout 限定 imagesGenerations 整个同步的「提交到终态」
	// 循环。为零时采用 DefaultImagesGenerationTimeout。
	ImagesGenerationTimeout time.Duration
	// WriteStallTimeout bounds how long one write or flush to a client may
	// block. Zero uses DefaultWriteStallTimeout; a negative value disables
	// the bound. See writedeadline.go.
	//
	// WriteStallTimeout 限定对客户端的单次写出或 flush 最多能阻塞多久。为零时采用
	// DefaultWriteStallTimeout；为负时不设上限。见 writedeadline.go。
	WriteStallTimeout time.Duration

	// ResponsesClient persists and continues Responses API turns opted into
	// store:true or previous_response_id (STATUS.md's P2 "Responses 持久
	// 会话"). Nil keeps both fields refused exactly as before this feature
	// existed — a deployment with no control plane configured for it gets
	// no conversation persistence, the same nil-degrades pattern
	// JobPersistClient already follows.
	//
	// ResponsesClient 持久化并续接选择了 store:true 或 previous_response_id
	// 的 Responses API 轮次（STATUS.md 的 P2「Responses 持久会话」）。为 nil
	// 时两个字段的行为与本功能存在之前完全一样，均被拒绝——未为此配置控制面
	// 的部署得不到会话持久化，与 JobPersistClient 已经遵循的同一种「为 nil
	// 时退化」模式。
	ResponsesClient ResponsesPersistClient
	// ResponsePersistConcurrency bounds concurrent CreateResponseTurn calls.
	// Zero uses DefaultResponsePersistConcurrency.
	//
	// ResponsePersistConcurrency 限制并发的 CreateResponseTurn 调用数。为零
	// 时采用 DefaultResponsePersistConcurrency。
	ResponsePersistConcurrency int
	// ResponsePersistCallTimeout bounds one CreateResponseTurn or
	// GetResponseTurn call. Zero uses DefaultResponsePersistCallTimeout.
	//
	// ResponsePersistCallTimeout 限制单次 CreateResponseTurn 或
	// GetResponseTurn 调用。为零时采用 DefaultResponsePersistCallTimeout。
	ResponsePersistCallTimeout time.Duration
}

// New returns the front door's http.Handler: GET /v1/models,
// POST /v1/chat/completions (streaming and non-streaming),
// POST /v1/embeddings, POST /v1/responses, POST /v1/images/generations,
// POST /v1/images/edits (images_edits.go, image models with image_edit only),
// POST /v1/messages (Anthropic Messages v1, text-only — see anthropic.go),
// POST /api/chat, POST /api/generate, POST /api/embeddings (Ollama native
// API, pure inference only — see ollama.go), the Gemini native API under
// /v1beta/models (see gemini.go) plus a clear "not supported"
// answer on Ollama's model-management endpoints,
// POST /v1/audio/transcriptions and POST /v1/audio/translations (audio.go,
// STATUS.md's P2 — a single candidate, no cross-node retry, see
// Scheduler.Transcribe),
// POST /v1/rerank (rerank.go, STATUS.md's P2 — no adapter's Discover reports
// CapabilityRerank yet, so every call is refused locally until one does),
// POST /v1/workflows/{workflow_id}/runs, GET /v1/jobs/{job_id},
// GET /v1/jobs/{job_id}/events (SSE), POST /v1/jobs/{job_id}/cancel,
// GET /v1/jobs/{job_id}/artifacts and GET /v1/artifacts/{artifact_id},
// wrapped in request logging and API key authentication.
func New(sched *scheduler.Scheduler, cfg Config) *Server {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	clock := cfg.Clock
	if clock == nil {
		clock = runtime.NewSystemClock()
	}
	if cfg.Moderation == nil {
		cfg.Moderation = moderation.Default(clock)
	}
	imagesGenerationTimeout := cfg.ImagesGenerationTimeout
	if imagesGenerationTimeout <= 0 {
		imagesGenerationTimeout = DefaultImagesGenerationTimeout
	}
	writeStallTimeout := cfg.WriteStallTimeout
	if writeStallTimeout == 0 {
		writeStallTimeout = DefaultWriteStallTimeout
	}

	h := &handlers{
		messagesSessions:        cfg.MessagesSessions,
		sched:                   sched,
		logger:                  logger,
		metrics:                 newRecorder(cfg.Metrics),
		workflows:               cfg.Workflows,
		jobs:                    newJobStore(cfg.MaxJobs),
		clock:                   clock,
		limiter:                 cfg.Limiter,
		moderation:              cfg.Moderation,
		storage:                 cfg.ArtifactStorage,
		files:                   newFileStore(cfg.ArtifactStorage, cfg.TenantStorage, clock, logger, 0),
		ark:                     newArkStore(cfg.Ark, cfg.ArkHTTPClient, cfg.ArkFetchClient, clock, logger),
		allowedUploadExtensions: normalizeAllowedExtensions(cfg.AllowedUploadExtensions),
		artifactRecovery:        cfg.ArtifactRecoveryClient,
		imagesWorkflowID:        cfg.ImagesWorkflowID,
		imagesGenerationTimeout: imagesGenerationTimeout,
		queue:                   cfg.WorkflowQueue,
	}
	// h.jobs.metrics is set after the struct literal rather than inside it:
	// h.metrics must exist first, and a struct literal cannot reference the
	// value it is still constructing (STATUS.md's A06).
	//
	// h.jobs.metrics 在结构体字面量之外赋值，而不是在其内部：h.metrics 必须
	// 先存在，而一个结构体字面量无法引用自己尚在构造中的值（STATUS.md 的
	// A06）。
	h.jobs.metrics = h.metrics

	syncer := newJobSyncer(h.jobs, sched, clock, logger, jobSyncConfig{
		Interval:    cfg.SyncInterval,
		BatchSize:   cfg.SyncBatchSize,
		Concurrency: cfg.SyncConcurrency,
		CallTimeout: cfg.SyncCallTimeout,
		MaxBackoff:  cfg.SyncMaxBackoff,
	})
	go syncer.run()

	// The persister only exists when a control plane is configured to write
	// job records to — the same nil-degrades pattern cfg.Verifier already
	// follows for API keys. A deployment with none gets Gateway-local job
	// tracking only, honestly, rather than a background loop that starts
	// and immediately has nothing it can do.
	//
	// 持久化器只在配置了可写入 job 记录的控制面时才存在——与 cfg.Verifier 对
	// API Key 已经遵循的同一种「为 nil 时退化」模式。未配置的部署如实得到
	// 仅限 Gateway 本地的 job 跟踪，而不是一个启动起来却什么都做不了的后台
	// 循环。
	h.files.registry = cfg.FileRegistry
	var persister *jobPersister
	if cfg.JobPersistClient != nil {
		persister = newJobPersister(h.jobs, cfg.JobPersistClient, sched, h.files, clock, logger, jobPersistConfig{
			Interval:            cfg.PersistInterval,
			BatchSize:           cfg.PersistBatchSize,
			Concurrency:         cfg.PersistConcurrency,
			CallTimeout:         cfg.PersistCallTimeout,
			MaxBackoff:          cfg.PersistMaxBackoff,
			ArtifactCopyTimeout: cfg.ArtifactCopyTimeout,
			Metrics:             h.metrics,
		})
		go persister.run()
	}
	h.persister = persister

	// The request-log pusher follows the same nil-degrades pattern: no
	// control plane configured to push to means there is nowhere for a
	// searchable request history to go, so this replica simply records
	// nothing rather than buffering records no one will ever read.
	//
	// 请求日志推送器遵循同一种「为 nil 时退化」模式：未配置可供推送的控制面，
	// 意味着可检索的请求历史无处可去，本副本因此干脆不记录，而不是缓冲一堆
	// 永远不会被读取的记录。
	var pusher *requestLogPusher
	if cfg.RequestLogClient != nil {
		pusher = newRequestLogPusher(cfg.RequestLogClient, clock, logger, h.metrics, requestLogPushConfig{
			BufferSize:    cfg.RequestLogBufferSize,
			BatchSize:     cfg.RequestLogBatchSize,
			FlushInterval: cfg.RequestLogFlushInterval,
		})
		go pusher.run()
		h.requestLogs = pusher
	}

	// The usage-ledger pusher follows the same nil-degrades pattern: no
	// control plane configured to push to means there is nowhere for a
	// durable per-tenant/model usage ledger to go, so this replica simply
	// records nothing rather than buffering records no one will ever read.
	//
	// 用量账本推送器遵循同一种「为 nil 时退化」模式：未配置可供推送的控制面，
	// 意味着按租户/模型的持久化用量账本无处可去，本副本因此干脆不记录，而
	// 不是缓冲一堆永远不会被读取的记录。
	var usageLedgerPusher *usageLedgerPusher
	var usageOutbox *usageLedgerOutbox
	if cfg.UsageLedgerClient != nil {
		h.metrics.initializeUsageLedger(cfg.UsageLedgerRedis != nil)
		usageLedgerPusher = newUsageLedgerPusher(cfg.UsageLedgerClient, clock, logger, h.metrics, usageLedgerPushConfig{
			BufferSize:    cfg.UsageLedgerBufferSize,
			BatchSize:     cfg.UsageLedgerBatchSize,
			FlushInterval: cfg.UsageLedgerFlushInterval,
		})
		go usageLedgerPusher.run()
		h.usageLedger = usageLedgerPusher
		if cfg.UsageLedgerRedis != nil {
			consumer := cfg.UsageLedgerConsumer
			if consumer == "" {
				consumer = reqid.New()
			}
			usageOutbox = newUsageLedgerOutbox(cfg.UsageLedgerRedis, consumer, usageLedgerPusher)
			usageOutbox.start()
			h.usageLedger = usageOutbox
		}
	}

	// The response-turn persister follows the same nil-degrades pattern: no
	// control plane configured to persist to means store and
	// previous_response_id stay refused, exactly as they were before this
	// feature existed.
	//
	// 轮次持久化器遵循同一种「为 nil 时退化」模式：未配置可供持久化的控制面，
	// 意味着 store 与 previous_response_id 保持被拒绝，与本功能存在之前完全
	// 一样。
	responsePersistCallTimeout := cfg.ResponsePersistCallTimeout
	if responsePersistCallTimeout <= 0 {
		responsePersistCallTimeout = DefaultResponsePersistCallTimeout
	}
	h.responsePersistCallTimeout = responsePersistCallTimeout
	if cfg.ResponsesClient != nil {
		h.responsePersist = newResponsePersister(cfg.ResponsesClient, cfg.ResponsePersistConcurrency, responsePersistCallTimeout, logger, h.metrics)
	}

	// The recoverer follows the same nil-degrades pattern: no control plane
	// configured means nothing to recover non-terminal jobs from, so this
	// replica simply keeps whatever its own in-memory job table already
	// holds — the pre-J06 behavior, not a silently broken one.
	//
	// 恢复器遵循同一种「为 nil 时退化」模式：未配置控制面意味着没有什么可供
	// 恢复非终态 job，本副本因此照旧只保留自己内存 job 表已有的内容——这是
	// J06 之前的行为，不是一种悄悄坏掉的行为。
	var recoverer *jobRecoverer
	if cfg.JobRecoveryClient != nil {
		recoverer = newJobRecoverer(h.jobs, sched, cfg.JobRecoveryClient, clock, logger, jobRecoverConfig{
			Interval:    cfg.RecoverInterval,
			Concurrency: cfg.RecoverConcurrency,
			CallTimeout: cfg.RecoverCallTimeout,
		})
		go recoverer.run()
	}

	// The cleanup sweeper follows the same nil-degrades pattern: no control
	// plane configured to reap through means there is nothing durable to
	// clean up in the first place.
	//
	// 清理扫描器遵循同一种「为 nil 时退化」模式：未配置可供回收的控制面，
	// 意味着从一开始就没有什么持久化的东西需要清理。
	// Defaulted here, per field, rather than left to newArtifactCleaner's
	// own zero-check on the whole map: that check only fires when
	// RetentionByType is nil, and a map built with a zero
	// cfg.ArtifactRetention would otherwise mean "expire the instant an
	// artifact is created" instead of "use the default".
	//
	// 在这里逐字段补上默认值，而不是留给 newArtifactCleaner 自己对整个
	// map 的零值检查——那个检查只在 RetentionByType 为 nil 时才触发，
	// 一个用零值 cfg.ArtifactRetention 构造出的 map，若不这样处理，
	// 含义就会变成「产物一创建就过期」，而不是「采用默认值」。
	retention, previewRetention := cfg.ArtifactRetention, cfg.ArtifactPreviewRetention
	if retention <= 0 {
		retention = DefaultArtifactRetention
	}
	if previewRetention <= 0 {
		previewRetention = DefaultArtifactPreviewRetention
	}
	retentionByType := map[string]time.Duration{"output": retention, "temp": previewRetention}
	// The artifact cleaner keeps reaping the job artifact records that have
	// no file: metadata only, or written before files were recorded.
	// 产物清理继续回收没有文件的 job 产物记录：只有元数据的，或在登记文件之前写入的。
	var cleaner *artifactCleaner
	if cfg.ArtifactCleanupClient != nil {
		cleaner = newArtifactCleaner(cfg.ArtifactCleanupClient, cfg.ArtifactStorage, clock, logger, artifactCleanupConfig{
			Interval:        cfg.ArtifactCleanupInterval,
			RetentionByType: retentionByType,
		})
		go cleaner.run()
	}
	var fileSweep *fileCleaner
	if cfg.FileRegistry != nil {
		fileSweep = newFileCleaner(cfg.FileRegistry, cfg.ArtifactCleanupClient, h.files, cfg.TenantStorage, clock, logger, fileCleanupConfig{
			Interval:        cfg.ArtifactCleanupInterval,
			JobRetention:    retentionByType,
			StudioRetention: cfg.StudioArtifactRetention,
		})
		go fileSweep.run()
	}

	if h.queue != nil {
		if err := h.queue.Start(queueDispatcher{h: h}); err != nil {
			// The queue still admits jobs and every other replica's workers
			// still drain it; this replica only does not help.
			// 队列仍会准入 job，其他副本的 worker 仍会消化它；只是本副本不参与。
			logger.Error("workflow queue workers did not start on this replica", slog.Any("error", err))
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", h.models)
	mux.HandleFunc("POST /v1/chat/completions", h.chatCompletions)
	mux.HandleFunc("POST /v1/embeddings", h.embeddings)
	mux.HandleFunc("POST /v1/responses", h.responses)
	mux.HandleFunc("POST /v1/images/generations", h.imagesGenerations)
	mux.HandleFunc("POST /v1/images/edits", h.imagesEdits)
	mux.HandleFunc("POST /v1/messages", h.anthropicMessages)
	mux.HandleFunc("POST "+anthropicCountPath, h.anthropicCountTokens)
	mux.HandleFunc("POST /v1/audio/transcriptions", h.audioTranscriptions)
	mux.HandleFunc("POST /v1/audio/translations", h.audioTranslations)
	mux.HandleFunc("POST /v1/rerank", h.rerank)
	mux.HandleFunc("POST /api/chat", h.ollamaChat)
	mux.HandleFunc("POST /api/generate", h.ollamaGenerate)
	mux.HandleFunc("POST /api/embeddings", h.ollamaEmbeddings)
	mux.HandleFunc("POST /api/create", ollamaUnsupported)
	mux.HandleFunc("POST /api/pull", ollamaUnsupported)
	mux.HandleFunc("POST /api/push", ollamaUnsupported)
	mux.HandleFunc("DELETE /api/delete", ollamaUnsupported)
	mux.HandleFunc("POST /api/copy", ollamaUnsupported)
	mux.HandleFunc("POST /api/show", ollamaUnsupported)
	mux.HandleFunc("GET /api/tags", ollamaUnsupported)
	mux.HandleFunc("GET /api/ps", ollamaUnsupported)
	mux.HandleFunc("GET /v1beta/models", h.geminiModels)
	mux.HandleFunc("GET /v1beta/models/{name...}", h.geminiModel)
	mux.HandleFunc("POST /v1beta/models/{target...}", h.geminiModelAction)
	mux.HandleFunc("POST /v1/workflows/{workflow_id}/runs", h.submitRun)
	mux.HandleFunc("GET /v1/jobs/{job_id}", h.jobStatus)
	mux.HandleFunc("GET /v1/jobs/{job_id}/events", h.jobEvents)
	mux.HandleFunc("POST /v1/jobs/{job_id}/cancel", h.cancelJob)
	mux.HandleFunc("GET /v1/jobs/{job_id}/artifacts", h.listArtifacts)
	mux.HandleFunc("GET /v1/artifacts/{artifact_id}", h.downloadArtifact)

	auth := newAuthenticator(cfg.Verifier, cfg.APIKeys, logger)
	// Observation wraps authentication rather than the other way round, so a
	// rejected key still counts as a request: a spike of 401s is exactly the
	// kind of thing the request counter exists to make visible.
	//
	// 观测包在鉴权之外而不是之内，因此被拒绝的密钥同样计入请求：401 的尖峰正是请求
	// 计数器要让人看见的那类事情。
	// The limiter sits inside authentication and outside the routes: there is
	// no tenant to enforce against until the key has been resolved, and every
	// route is subject to the quota once there is one.
	//
	// 限流器坐在鉴权内侧、路由外侧：在 key 被解析出来之前没有可执行的租户，而一旦有了
	// 租户，每条路由都受配额约束。
	front := withAPIPathAliases(h.observe(withLogging(logger, auth.middleware(h.requestLogMiddleware(h.rateLimit(mux))))))
	if cfg.StudioSessions != nil {
		front = withStudio(front, h.studioHandler(cfg.StudioSessions, cfg.StudioStore, cfg.StudioFlows, cfg.StudioCollab, cfg.StudioReplicaID, logger))
	}
	return &Server{
		Handler:           withWriteDeadline(writeStallTimeout, withVSCodeHop(front)),
		fileCleaner:       fileSweep,
		handlers:          h,
		syncer:            syncer,
		persister:         persister,
		recoverer:         recoverer,
		cleaner:           cleaner,
		requestLogPusher:  pusher,
		usageLedgerPusher: usageLedgerPusher,
		usageOutbox:       usageOutbox,
	}
}

// A plugin can itself target this Gateway. This untrusted marker can only
// remove a route, never grant access or change the caller's identity.
func withVSCodeHop(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.Header.Values("X-AISW-VSCode-Hop")) != 0 {
			r = r.WithContext(scheduler.WithVSCodeHop(r.Context()))
		}
		next.ServeHTTP(w, r)
	})
}

// Server is the front door, plus a read-only window onto the job table.
//
// The window exists so the operator listener can report the runs this replica
// is holding without going through the front door — that path requires a
// tenant's API key, which no operator has and none should need to read their
// own deployment's state. It is deliberately narrow: one method, taking the
// tenant it is scoped to, returning copies.
//
// Server 是前门，外加一个对 job 表的只读窗口。
//
// 这个窗口的存在，是为了让运维监听器无需经由前门就能报告本副本持有的运行——那条路径
// 需要租户的 API Key，而运维并没有，也不该为了读自己部署的状态而需要它。它刻意很窄：
// 一个方法，接收它所限定的租户，返回副本。
type Server struct {
	http.Handler
	handlers          *handlers
	syncer            *jobSyncer
	persister         *jobPersister
	recoverer         *jobRecoverer
	cleaner           *artifactCleaner
	fileCleaner       *fileCleaner
	requestLogPusher  *requestLogPusher
	usageLedgerPusher *usageLedgerPusher
	usageOutbox       *usageLedgerOutbox
}

// Close stops the background job syncer, persister, recoverer, artifact
// cleanup sweeper, request-log pusher and usage-ledger pusher, waiting for
// each one's current round, if any, to finish. Call it during shutdown,
// after the HTTP listener has stopped accepting new requests and before the
// scheduler's underlying tunnel is torn down — the syncer and the recoverer
// both dispatch through that same scheduler, and stopping them first avoids
// a burst of "node is not connected" warnings against a tunnel that is
// closing on purpose rather than one that failed. The persister, the
// cleanup sweeper, the request-log pusher and the usage-ledger pusher do
// not dispatch through the tunnel at all — they talk to the control plane
// (and, for the sweeper, object storage) — but stopping them here too means
// shutdown has one place that waits for every background loop this package
// started, not six.
//
// It does not stop the HTTP handler itself; that remains the caller's
// http.Server to shut down.
//
// Close 停止后台 job 同步器、持久化器、恢复器、产物清理扫描器、请求日志
// 推送器与用量账本推送器，并分别等待它们正在进行的一轮（如果有）跑完。
// 应当在关闭期间调用它——在 HTTP 监听器停止接受新请求之后、调度器底下的
// 隧道被拆除之前——同步器与恢复器都经由同一个调度器分派，先停止它们能
// 避免对着一条正在有意关闭而非故障的隧道打出一串「node is not
// connected」告警。持久化器、清理扫描器、请求日志推送器与用量账本推送器
// 根本不经由隧道分派——它们对话的是控制面（清理扫描器还对话对象存储）——
// 但在这里一并停止它们，意味着关闭流程只有一处要等待本包启动的每一个
// 后台循环，而不是六处。
//
// 它不会停止 HTTP 处理器本身；那仍然是调用方自己的 http.Server 该做的关闭。
func (s *Server) Close() {
	// Studio flow runs stop first, while the tunnels their model calls use
	// are still up; their leases lapse and they read as interrupted.
	// Studio 编排运行最先停止，此时其模型调用所用的隧道仍在；它们的租约随后失效，读作
	// interrupted。
	if s.handlers.studioRunner != nil {
		s.handlers.studioRunner.close()
	}
	// Collaboration turns likewise, but each says how it ended first.
	// 协作回合同样如此，但每个回合会先说明自己如何结束。
	if s.handlers.collabRunner != nil {
		s.handlers.collabRunner.close()
	}
	// The queue goes first: its in-flight submits finish while the tunnels,
	// the persister and the syncer they hand their jobs to are still up, and
	// tasks it holds go back to the queue for another replica.
	// 队列最先停止：它在途的提交在隧道、持久化器与同步器仍在运行时完成，手上持有的任务
	// 交还队列给其他副本。
	if s.handlers.queue != nil {
		s.handlers.queue.Shutdown()
	}
	s.syncer.Stop()
	if s.persister != nil {
		s.persister.Stop()
	}
	if s.recoverer != nil {
		s.recoverer.Stop()
	}
	if s.cleaner != nil {
		s.cleaner.Stop()
	}
	if s.fileCleaner != nil {
		s.fileCleaner.Stop()
	}
	if s.requestLogPusher != nil {
		s.requestLogPusher.Stop()
	}
	if s.usageOutbox != nil {
		s.usageOutbox.stop()
	}
	if s.usageLedgerPusher != nil {
		s.usageLedgerPusher.Stop()
	}
}

// JobsFor returns this replica's runs for one tenant, newest first, and
// whether the table has dropped older runs to stay within its bound.
//
// The tenant id is a parameter rather than a filter applied afterwards: this
// table holds every tenant's runs, and a caller that could ask for all of
// them would be one forgotten argument away from a cross-tenant read.
//
// JobsFor 返回本副本上某一个租户的运行，最新的在前，并报告该表是否为守住上限而丢弃过
// 较早的运行。
//
// 租户 id 是参数而不是事后施加的过滤：这张表持有每个租户的运行，而一个能索取全部的
// 调用方，距离一次跨租户读取只差一个被遗忘的实参。
func (s *Server) JobsFor(tenantID string) ([]workflowview.Job, bool) {
	return s.handlers.jobs.forTenant(tenantID)
}

// HasActiveJobOnNode reports whether this replica is tracking any
// non-terminal job routed to nodeID. comfyuimanagedapi's drain-before-restart
// check (STATUS.md's P2) uses this to refuse a RESTART while a job is still
// running on that node.
//
// HasActiveJobOnNode 报告本副本是否在追踪任何路由到 nodeID 的非终态 job。
// comfyuimanagedapi 的重启前排空检查（STATUS.md 的 P2）用它在该节点仍有 job
// 在跑时拒绝 RESTART。
func (s *Server) HasActiveJobOnNode(nodeID string) bool {
	return s.handlers.jobs.hasActiveJobOnNode(nodeID)
}

// Templates returns the registered workflow catalogue, without the graphs.
//
// Templates 返回已注册的工作流目录，不含图。
func (s *Server) Templates() []workflowview.Template {
	return renderTemplates(s.handlers.workflows)
}

type handlers struct {
	nativeLabels nativeSessionLabels
	// studioRunner executes Studio flow runs; nil when flows are not mounted.
	// studioRunner 执行 Studio 编排运行；未挂载编排时为 nil。
	studioRunner *studioRunner
	// collabRunner runs collaboration turns; nil when rooms are not served.
	// collabRunner 运行协作回合；不提供房间时为 nil。
	collabRunner     *collabRunner
	queue            *jobqueue.Queue
	messagesSessions messagesession.Store
	sched            *scheduler.Scheduler
	logger           *slog.Logger
	metrics          *recorder
	workflows        *workflow.Handle
	jobs             *jobStore
	clock            runtime.Clock
	limiter          ratelimit.Limiter
	moderation       *moderation.Engine
	// persister is nil when no JobPersistClient is configured. Its nudge
	// method is nil-receiver-safe, so call sites never need to check this
	// for nil themselves — see jobpersist.go.
	//
	// persister 在未配置 JobPersistClient 时为 nil。它的 nudge 方法对 nil
	// 接收者是安全的，因此调用点从不需要自己检查它是否为 nil——见 jobpersist.go。
	persister *jobPersister
	// requestLogs is nil when no control plane is configured to push
	// request-log records to, in which case requestLogMiddleware is a pure
	// pass-through — the same nil-degrades pattern persister already
	// follows.
	//
	// requestLogs 在未配置可供推送请求记录的控制面时为 nil，此时
	// requestLogMiddleware 是纯粹的透传——与 persister 已经遵循的同一种
	// 「为 nil 时退化」模式。
	requestLogs requestLogSink
	// usageLedger is nil when no control plane is configured to push usage
	// records to, in which case ledgerUsage (ratelimit.go) is a no-op — the
	// same nil-degrades pattern requestLogs already follows.
	//
	// usageLedger 在未配置可供推送用量记录的控制面时为 nil，此时
	// ledgerUsage（ratelimit.go）是空操作——与 requestLogs 已经遵循的同一种
	// 「为 nil 时退化」模式。
	usageLedger usageLedgerSink
	// storage is nil when no Config.ArtifactStorage is configured, in which
	// case downloadArtifact pulls live from the node exactly as it always
	// has. See jobpersist.go's persistArtifacts for the write side.
	//
	// storage 在未配置 Config.ArtifactStorage 时为 nil，此时 downloadArtifact
	// 照旧从节点实时拉取。写入侧见 jobpersist.go 的 persistArtifacts。
	storage objectstore.Backend
	// files resolves where a tenant's files are written and read: its own
	// storage (Config.TenantStorage) or storage above (tenantstorage.go).
	// files 决定租户文件写到哪里、从哪里读：其自有存储（Config.TenantStorage）或上面的
	// storage（tenantstorage.go）。
	files *fileStore
	// ark caches the Ark key each tenant's video node uses (ark.go).
	// ark 缓存各租户视频节点所用的方舟 Key（ark.go）。
	ark *arkStore
	// artifactRecovery is nil when no Config.ArtifactRecoveryClient is
	// configured, in which case listArtifacts and downloadArtifact answer a
	// local miss exactly as they always have — see artifactrecovery.go.
	//
	// artifactRecovery 在未配置 Config.ArtifactRecoveryClient 时为 nil，此时
	// listArtifacts 与 downloadArtifact 对一次本地未命中的应答与它们一贯的
	// 行为完全一样——见 artifactrecovery.go。
	artifactRecovery ArtifactRecoveryClient
	// allowedUploadExtensions is Config.AllowedUploadExtensions normalized
	// into a lookup set — see uploadformat.go.
	//
	// allowedUploadExtensions 是归一化成查找集合后的
	// Config.AllowedUploadExtensions——见 uploadformat.go。
	allowedUploadExtensions map[string]struct{}
	// imagesWorkflowID and imagesGenerationTimeout are Config.ImagesWorkflowID
	// and Config.ImagesGenerationTimeout (already defaulted) — see images.go.
	//
	// imagesWorkflowID 与 imagesGenerationTimeout 分别是 Config.ImagesWorkflowID
	// 与已经补过默认值的 Config.ImagesGenerationTimeout——见 images.go。
	imagesWorkflowID        string
	imagesGenerationTimeout time.Duration

	// responsePersist is nil when no Config.ResponsesClient is configured, in
	// which case store and previous_response_id stay refused exactly as
	// before this feature existed — see responsespersist.go's nil-receiver
	// convention.
	//
	// responsePersist 在未配置 Config.ResponsesClient 时为 nil，此时 store 与
	// previous_response_id 的行为与本功能存在之前完全一样，均被拒绝——见
	// responsespersist.go 的「对 nil 接收者安全」约定。
	responsePersist *responsePersister
	// responsePersistCallTimeout bounds the synchronous GetResponseTurn call
	// loadResponsePrefix makes on a caller's own request path — the timeout
	// responsePersister.callTimeout applies to the asynchronous write side,
	// reused here for the read side so one Config field governs both.
	//
	// responsePersistCallTimeout 限制 loadResponsePrefix 在调用方自己的请求
	// 路径上发起的那次同步 GetResponseTurn 调用——与
	// responsePersister.callTimeout 施加于异步写入一侧的是同一个超时，这里
	// 复用它，好让一个 Config 字段同时管住两侧。
	responsePersistCallTimeout time.Duration
}

// observe wraps the whole handler chain in the request counter, the duration
// histogram and the in-flight gauge.
//
// observe 把整条处理链包进请求计数器、时长直方图与并发量表。
func (h *handlers) observe(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		endpoint := endpointFor(r.URL.Path)
		finish := h.metrics.RequestStarted(endpoint)

		sw := &statusWriter{ResponseWriter: w}
		defer func() { finish(statusOf(sw), time.Since(start)) }()
		next.ServeHTTP(sw, r)
	})
}

// withLogging assigns each request a request_id, echoes it back in
// X-Request-Id, and logs method, path, status and duration once the
// response is complete. It never logs a request body or the model's output;
// for a request with a body it adds the byte count and read timing
// (bodyTimer), which separates a slow client upload from slow serving.
// The ingress ID links this log entry to the reverse proxy's access log.
func withLogging(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		requestID := newRequestID()
		edgeID := edgeRequestID(r.Header)
		w.Header().Set("X-Request-Id", requestID)
		ctx := withRequestID(r.Context(), requestID)
		r = r.WithContext(ctx)
		var body *bodyTimer
		if r.Body != nil && r.ContentLength != 0 {
			body = newBodyTimer(r.Body, start, time.Now)
			r.Body = body
		}

		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)

		attrs := append([]any{
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Int("status", sw.status),
			slog.Duration("duration", time.Since(start)),
			slog.String("request_id", requestID),
		}, body.logAttrs()...)
		if edgeID != "" {
			attrs = append(attrs, slog.String("edge_request_id", edgeID))
		}
		logger.Info("request", attrs...)
	})
}

func edgeRequestID(headers http.Header) string {
	values := headers.Values("X-Edge-Request-Id")
	var decoded [16]byte
	if len(values) != 1 || len(values[0]) != hex.EncodedLen(len(decoded)) {
		return ""
	}
	if _, err := hex.Decode(decoded[:], []byte(values[0])); err != nil {
		return ""
	}
	return values[0]
}

// statusWriter captures the status code a handler writes, since
// http.ResponseWriter does not expose it after the fact.
type statusWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *statusWriter) WriteHeader(status int) {
	if !w.wroteHeader {
		w.status = status
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	w.wroteHeader = true
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Flush() {
	_ = w.FlushError()
}

func (w *statusWriter) FlushError() error {
	w.wroteHeader = true
	return http.NewResponseController(w.ResponseWriter).Flush()
}

// Unwrap lets http.ResponseController reach the connection beneath, so
// write deadlines and other per-connection controls work through this
// wrapper.
//
// Unwrap 让 http.ResponseController 能够触及下层连接，使写超时等按连接的控制
// 在穿过这层包装后依然有效。
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// newRequestID mints a request id with reqid.New: a UUIDv7 as 32 hex
// characters. Job, artifact, response and item ids reuse it behind a prefix.
//
// newRequestID 用 reqid.New 铸造请求 id：32 位十六进制的 UUIDv7。Job、产物、
// response 与 item 的 id 在它前面加前缀复用它。
func newRequestID() string { return reqid.New() }
