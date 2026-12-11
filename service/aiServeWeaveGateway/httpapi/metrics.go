package httpapi

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"AIServeWeave/common/metrics"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/ratelimit"
)

// This file is the front door's observability surface. It answers the request
// half of README's 可观测性 list — request volume and concurrency, TTFT, total
// response time, prompt and completion tokens, output tokens per second — and
// it answers them without ever letting a caller decide a label value.
//
// Two values arrive from the public API and are excluded from every label
// here:
//
//   - The model name. It is free text in a request body: one client asking for
//     a thousand misspelled models would mint a thousand series. Per-model
//     accounting belongs in usage records, which are bounded by a catalogue of
//     models this deployment actually has. The stream baseline uses only
//     aliases present in the operator's route table.
//   - The request path. Only the routes this package serves become endpoint
//     values, and the two that carry an identifier are matched by shape so the
//     identifier never enters the label; anything else is "other", so a scan
//     for /wp-admin.php cannot grow the metric.
//
// 本文件是前门的可观测性界面。它回答 README「可观测性」清单中属于请求的那一半——
// 请求量与并发、TTFT、总响应时间、输入与输出 token、每秒输出 token——并且在回答时
// 从不让调用方决定任何一个标签的取值。
//
// 有两个来自公开 API 的值被排除在此处每一个标签之外：
//
//   - 模型名。它是请求体里的自由文本：一个客户端请求一千个拼错的模型，就会造出一千条
//     序列。按模型记账属于用量记录，那里由本部署实际拥有的模型目录来约束。
//   - 请求路径。只有本包服务的那几条路由会成为 endpoint 取值，其中带标识符的两条按
//     形状匹配，因此标识符从不进入标签；其余一律记为 "other"，所以对 /wp-admin.php
//     的扫描无法把指标撑大。

// Metric names, one per instrument this package records.
//
// 指标名，本包记录的每个仪器一个。
const (
	// MetricRequestsTotal counts finished HTTP requests by endpoint and
	// status.
	//
	// MetricRequestsTotal 按 endpoint 与 status 统计已完成的 HTTP 请求。
	MetricRequestsTotal = "gateway_http_requests_total"
	// MetricRequestDurationSeconds observes total response time: for a
	// streamed response that is the whole stream, not its first byte, which
	// is what MetricTTFTSeconds is for.
	//
	// MetricRequestDurationSeconds 观测总响应时间：对流式响应，这是整条流的时间而
	// 不是首字节的时间——首字节由 MetricTTFTSeconds 负责。
	MetricRequestDurationSeconds = "gateway_http_request_duration_seconds"
	// MetricInflightRequests is how many requests are being served right now.
	// It is README's 并发数, and the figure a rate limit will eventually be
	// calibrated against.
	//
	// MetricInflightRequests 是当前正在服务的请求数。它就是 README 的「并发数」，
	// 也是将来校准限流阈值时要对照的那个数字。
	MetricInflightRequests = "gateway_http_inflight_requests"
	// MetricTTFTSeconds observes time to first token: from this handler
	// receiving the request to the first byte of content reaching the client.
	// Its difference with the tunnel's own first-event metric is the front
	// door's share of that latency.
	//
	// MetricTTFTSeconds 观测首 token 延迟：从本处理器收到请求，到第一个字节的内容
	// 到达客户端。它与隧道自己的首帧指标之差，就是前门在这段延迟里所占的份额。
	MetricTTFTSeconds               = "gateway_http_ttft_seconds"
	MetricStreamFirstContentSeconds = "gateway_http_stream_first_content_seconds"
	MetricStreamResultsTotal        = "gateway_http_stream_results_total"
	// MetricTokensTotal counts tokens by direction, as reported by the
	// backend. It is a backend's count, not this Gateway's: nothing here
	// tokenizes anything, and a total that disagreed with the backend's own
	// billing figure would be worse than no total.
	//
	// MetricTokensTotal 按方向统计 token，数据来自后端上报。它是后端的计数而不是
	// 本 Gateway 的：这里不对任何内容做分词，一个与后端自身计费数字不一致的合计，
	// 比没有合计更糟。
	MetricTokensTotal = "gateway_tokens_total"
	// MetricOutputTokensPerSecond observes completion tokens divided by the
	// time the request took. It is only recorded when the backend reported a
	// completion token count, so a backend that reports no usage leaves the
	// distribution empty rather than filling it with zeros.
	//
	// MetricOutputTokensPerSecond 观测输出 token 数除以该请求耗时。只有后端上报了
	// 输出 token 数时才记录，因此不上报用量的后端会让这个分布保持为空，而不是往里
	// 灌零。
	MetricOutputTokensPerSecond = "gateway_output_tokens_per_second"
	// MetricRateLimitedTotal counts requests a tenant's quota refused, by the
	// dimension that refused them. Its slope against the request counter is
	// how an operator tells "this tenant is misconfigured" from "this tenant
	// outgrew its plan".
	//
	// MetricRateLimitedTotal 按拒绝维度统计被租户配额拒掉的请求。它与请求计数器的
	// 斜率之比，是运维用来区分「这个租户配错了」与「这个租户长大了」的依据。
	MetricRateLimitedTotal = "gateway_rate_limited_total"
	// MetricLimiterUnavailableTotal counts requests let through because the
	// limiter could not answer. A non-zero slope means quotas are silently not
	// being enforced, which is exactly the kind of degradation that is
	// invisible until someone is billed for it.
	//
	// MetricLimiterUnavailableTotal 统计因限流器无法作答而被放行的请求。斜率非零意味着
	// 配额正在悄悄失去执行，而这正是那种「直到有人收到账单才被发现」的退化。
	MetricLimiterUnavailableTotal = "gateway_rate_limiter_unavailable_total"
	// MetricRequestLogDroppedTotal counts request-log records dropped
	// because the bounded push buffer was full (STATUS.md's P09/C28). A
	// non-zero slope means the search table is silently missing recent
	// requests, not that anything about serving them failed.
	//
	// MetricRequestLogDroppedTotal 统计因有界推送缓冲已满而被丢弃的请求记录
	// (STATUS.md 的 P09/C28)。斜率非零意味着检索表正在悄悄丢失最近的请求，
	// 而不是服务这些请求本身出了问题。
	MetricRequestLogDroppedTotal = "gateway_request_log_dropped_total"
	// MetricRequestLogPushFailedTotal counts batches that reached
	// PushRequestLogs but failed to reach the control plane or were refused
	// by it (STATUS.md's P09/C28) — a network error or a non-200 status, as
	// distinct from MetricRequestLogDroppedTotal's buffer-full case. A
	// non-zero slope means the search table is silently missing recent
	// requests for a different reason: the control plane side of the push,
	// not this replica's own buffer, could not keep up.
	//
	// MetricRequestLogPushFailedTotal 统计已经到达 PushRequestLogs、却未能
	// 送达或被控制面拒绝的批次(STATUS.md 的 P09/C28)——网络错误或非 200
	// 状态码，与 MetricRequestLogDroppedTotal 的缓冲已满情形不同。斜率非零
	// 意味着检索表正在悄悄丢失最近的请求，但原因不同：是推送在控制面一侧、
	// 而不是本副本自己的缓冲跟不上。
	MetricRequestLogPushFailedTotal = "gateway_request_log_push_failed_total"
	// MetricUsageLedgerDroppedTotal counts usage records dropped (STATUS.md's
	// P2 usage ledger): because the bounded push buffer or retry backlog was
	// full, or because their batch was rejected by the control plane or ran
	// out of push attempts. A non-zero slope means the ledger is missing
	// recent usage, not that anything about serving the request failed.
	//
	// MetricUsageLedgerDroppedTotal 统计被丢弃的用量记录（STATUS.md 的 P2 用量账本）：
	// 原因是有界推送缓冲或重试积压已满，或其批次被控制面拒绝、用尽了推送次数。斜率
	// 非零意味着账本正在丢失最近的用量，而不是服务这次请求本身出了问题。
	MetricUsageLedgerDroppedTotal = "gateway_usage_ledger_dropped_total"
	// MetricUsageOutboxStageFailedTotal counts requests sent to the memory
	// fallback because the Redis write failed or the outbox reached its cap.
	MetricUsageOutboxStageFailedTotal = "gateway_usage_outbox_stage_failed_total"
	// MetricUsageDetailsDroppedTotal counts usage details and attributes
	// dropped before a push for breaking common/pricing's limits (a bad
	// meter name, a negative count, too many entries). The record itself is
	// still pushed, so its tokens are billed at the base price; a non-zero
	// slope points at a backend reporting malformed usage.
	//
	// MetricUsageDetailsDroppedTotal 统计推送前因违反 common/pricing 的限制（计量项名称
	// 不合法、数量为负、条目过多）而被丢弃的用量明细与属性。记录本身照常推送，因此其
	// token 按基础价计费；斜率非零说明某个后端上报了格式不对的用量。
	MetricUsageDetailsDroppedTotal = "gateway_usage_details_dropped_total"
	// MetricUsageLedgerPushFailedTotal counts batches that reached
	// PushUsageRecords but failed to reach the control plane or were refused
	// by it — mirrors MetricRequestLogPushFailedTotal exactly.
	//
	// MetricUsageLedgerPushFailedTotal 统计已经到达 PushUsageRecords、却未能
	// 送达或被控制面拒绝的批次——与 MetricRequestLogPushFailedTotal 完全对应。
	MetricUsageLedgerPushFailedTotal = "gateway_usage_ledger_push_failed_total"
	// MetricWorkflowJobsTotal counts workflow jobs by their terminal result,
	// recorded exactly once per job at the moment it first reaches a
	// terminal state (STATUS.md's A06) — a job repeatedly polled after it
	// finished is not counted again, which is what makes this a real rate
	// rather than a multiple of however many times a caller happened to ask.
	//
	// MetricWorkflowJobsTotal 按终态结果统计工作流 job，在一个 job 首次到达
	// 终态的那一刻恰好记一次（STATUS.md 的 A06）——一个结束后仍被反复轮询的
	// job 不会被重复计数，这正是它是一个真实比率、而不是「调用方碰巧问了
	// 几次」的倍数的原因。
	MetricWorkflowJobsTotal = "gateway_workflow_jobs_total"
	// MetricWorkflowJobDurationSeconds observes wall-clock time from a job's
	// submission to its terminal state, recorded at the same single point as
	// MetricWorkflowJobsTotal.
	//
	// MetricWorkflowJobDurationSeconds 观测从 job 提交到其到达终态的墙钟时间，
	// 与 MetricWorkflowJobsTotal 在同一个唯一记录点上被观测。
	MetricWorkflowJobDurationSeconds = "gateway_workflow_job_duration_seconds"
	// MetricWorkflowJobOOMTotal counts jobs whose failure the backend
	// adapter classified as an out-of-memory error (runtime.WorkflowStatus's
	// OutOfMemory, STATUS.md's A06). It is a subset of the "failed" slice of
	// MetricWorkflowJobsTotal, not a separate outcome.
	//
	// MetricWorkflowJobOOMTotal 统计后端适配器将其失败原因分类为显存/内存
	// 耗尽的 job 数（runtime.WorkflowStatus 的 OutOfMemory，STATUS.md 的
	// A06）。它是 MetricWorkflowJobsTotal 里「failed」那一部分的子集，不是
	// 一个独立的结果分类。
	MetricWorkflowJobOOMTotal = "gateway_workflow_job_oom_total"
	// MetricArtifactTransferBytesTotal counts artifact bytes copied from a
	// node into object storage (STATUS.md's P04/A06), summed across every
	// transfer regardless of outcome label — see MetricArtifactTransfersTotal
	// for the outcome split.
	//
	// MetricArtifactTransferBytesTotal 统计从节点复制进对象存储的产物字节数
	// （STATUS.md 的 P04/A06），对全部搬运求和，不区分结果——结果的拆分见
	// MetricArtifactTransfersTotal。
	MetricArtifactTransferBytesTotal = "gateway_artifact_transfer_bytes_total"
	// MetricArtifactTransferDurationSeconds observes how long one artifact's
	// node-to-storage byte copy took.
	//
	// MetricArtifactTransferDurationSeconds 观测单次产物「节点到存储」字节
	// 复制耗费的时长。
	MetricArtifactTransferDurationSeconds = "gateway_artifact_transfer_duration_seconds"
	// MetricArtifactTransfersTotal counts artifact byte copies by outcome.
	//
	// MetricArtifactTransfersTotal 按结果统计产物字节搬运次数。
	MetricArtifactTransfersTotal = "gateway_artifact_transfers_total"
	// MetricResponsePersistDroppedTotal counts Responses API turns opted into
	// store:true that were dropped because the bounded async persister's
	// concurrency limit was already full (STATUS.md's P2 "Responses 持久
	// 会话"). A non-zero slope means a caller's stored conversation is
	// silently missing a turn, not that serving that turn's response failed.
	//
	// MetricResponsePersistDroppedTotal 统计因有界异步持久化器的并发上限已满
	// 而被丢弃的、选择了 store:true 的 Responses API 轮次（STATUS.md 的 P2
	// 「Responses 持久会话」）。斜率非零意味着调用方存储的对话正在悄悄缺失
	// 一轮，而不是服务这一轮的响应本身出了问题。
	MetricResponsePersistDroppedTotal = "gateway_response_persist_dropped_total"
	// MetricResponsePersistFailedTotal counts turns that reached the control
	// plane's create-turn call but failed — a network error or a non-2xx
	// status — as distinct from MetricResponsePersistDroppedTotal's
	// concurrency-full case.
	//
	// MetricResponsePersistFailedTotal 统计已经发起了控制面创建调用、却失败
	// 的轮次——网络错误或非 2xx 状态——与 MetricResponsePersistDroppedTotal 的
	// 并发已满情形不同。
	MetricResponsePersistFailedTotal = "gateway_response_persist_failed_total"
)

// Label keys. The set is closed, and deliberately holds no key for the model
// or the raw path.
//
// 标签键。集合是封闭的，并且刻意没有为模型名或原始路径留位置。
const (
	LabelEndpoint  = "endpoint"
	LabelRoute     = "route"
	LabelContent   = "content"
	LabelStatus    = "status"
	LabelDirection = "direction"
	// LabelReason names the quota dimension that rejected a request. Its
	// values come from ratelimit's closed Reason set — never from a tenant id,
	// which would grow this metric by one series per customer.
	//
	// LabelReason 指出拒绝该请求的配额维度。它的取值来自 ratelimit 那个封闭的 Reason
	// 集合——绝不来自租户 id，那会让这个指标每多一个客户就多一条序列。
	LabelReason = "reason"
	// LabelResult carries a closed outcome vocabulary distinct from
	// LabelStatus's HTTP status codes: a workflow job's terminal state
	// (ResultSucceeded/Failed/Cancelled) or an artifact transfer's outcome
	// (ResultSucceeded/Failed), STATUS.md's A06.
	//
	// LabelResult 携带一套与 LabelStatus 的 HTTP 状态码不同的封闭结果词汇：
	// 工作流 job 的终态（ResultSucceeded/Failed/Cancelled）或一次产物搬运的
	// 结果（ResultSucceeded/Failed），STATUS.md 的 A06。
	LabelResult = "result"
)

// Result label values on MetricWorkflowJobsTotal, MetricWorkflowJobDurationSeconds
// and MetricArtifactTransfersTotal.
//
// MetricWorkflowJobsTotal、MetricWorkflowJobDurationSeconds 与
// MetricArtifactTransfersTotal 上的 result 标签取值。
const (
	ResultSucceeded = "succeeded"
	ResultFailed    = "failed"
	ResultCancelled = "cancelled"
)

// Endpoint label values, one per route this package serves plus the catch-all
// every other path collapses into.
//
// endpoint 标签取值，本包服务的每条路由各一个，外加一个把其余所有路径收拢进来的兜底值。
const (
	EndpointModels              = "models"
	EndpointChatCompletions     = "chat_completions"
	EndpointEmbeddings          = "embeddings"
	EndpointResponses           = "responses"
	EndpointImagesGenerations   = "images_generations"
	EndpointImagesEdits         = "images_edits"
	EndpointAnthropicMessages   = "anthropic_messages"
	EndpointAnthropicTokenCount = "anthropic_count_tokens"
	EndpointOllamaChat          = "ollama_chat"
	EndpointOllamaGenerate      = "ollama_generate"
	EndpointOllamaEmbeddings    = "ollama_embeddings"
	// The Gemini native front door (gemini.go): content generation (streamed
	// or not), embeddings, the model list, and countTokens, which answers 501.
	// Gemini 原生前门（gemini.go）：内容生成（流式与否）、嵌入、模型列表，以及答 501 的
	// countTokens。
	EndpointGeminiGenerate    = "gemini_generate"
	EndpointGeminiEmbed       = "gemini_embed"
	EndpointGeminiModels      = "gemini_models"
	EndpointGeminiCountTokens = "gemini_count_tokens"
	// EndpointAudioTranscriptions, EndpointAudioTranslations and
	// EndpointRerank are separate from each other and from chat because each
	// is its own backend call with its own latency profile.
	//
	// EndpointAudioTranscriptions、EndpointAudioTranslations 与 EndpointRerank
	// 彼此分开、也与 chat 分开，因为每一个都是独立的后端调用，延迟特征各不相同。
	EndpointAudioTranscriptions = "audio_transcriptions"
	EndpointAudioTranslations   = "audio_translations"
	EndpointRerank              = "rerank"
	// EndpointOllamaUnsupported covers every Ollama model-management route
	// (create/pull/push/delete/copy/show/tags/ps) under one label: they all
	// answer the same fixed "not supported" body (ollama.go's
	// ollamaUnsupported) and none of them dispatches to a backend, so a
	// per-route breakdown would not distinguish any real behavior.
	//
	// EndpointOllamaUnsupported 把每一条 Ollama 模型管理路由
	// （create/pull/push/delete/copy/show/tags/ps）归入同一个标签：它们答复
	// 的都是同一个固定的「不支持」响应体（ollama.go 的
	// ollamaUnsupported），也都不会派发给任何后端，按路由拆开并不能区分出
	// 任何真实差异。
	EndpointOllamaUnsupported = "ollama_unsupported"
	// EndpointWorkflowRuns and EndpointJobs cover the two routes whose paths
	// carry an identifier. Neither identifier becomes part of the label: a
	// job id is minted per request, so letting it through would let one
	// client grow this metric without bound.
	//
	// EndpointWorkflowRuns 与 EndpointJobs 覆盖路径里带标识符的那两条路由。两个标识符
	// 都不会进入标签：job id 是每个请求现铸的，放它进来等于让单个客户端把这个指标撑到
	// 无界。
	EndpointWorkflowRuns = "workflow_runs"
	EndpointJobs         = "jobs"
	// EndpointJobEvents is separate from EndpointJobs because an SSE watch
	// lasts as long as the generation while a status call lasts milliseconds.
	// Sharing one duration histogram would describe neither.
	//
	// EndpointJobEvents 与 EndpointJobs 分开，因为一次 SSE 旁观持续整个生成过程，而
	// 一次状态查询是毫秒级的。共用一个时长直方图，哪一个都描述不了。
	EndpointJobEvents = "job_events"
	EndpointJobCancel = "job_cancel"
	// EndpointJobArtifacts is the listing; EndpointArtifactDownload is the
	// body. They are separate for the same reason job_events is separate from
	// jobs: one is a bounded reply and the other streams a whole generation.
	//
	// EndpointJobArtifacts 是列举，EndpointArtifactDownload 是响应体。两者分开的理由
	// 与 job_events 之于 jobs 相同：一个是有界回复，另一个要流完整整一次生成。
	EndpointJobArtifacts     = "job_artifacts"
	EndpointArtifactDownload = "artifact_download"
	EndpointOther            = "other"
)

// Token direction label values on MetricTokensTotal.
//
// MetricTokensTotal 上的 token 方向标签取值。
const (
	DirectionPrompt     = "prompt"
	DirectionCompletion = "completion"
)

// Descriptions is this package's metric catalogue, for a service to hand to
// metrics.New.
//
// Descriptions 是本包的指标目录，供服务交给 metrics.New。
func Descriptions() metrics.Descriptions {
	out := metrics.Descriptions{
		MetricRequestsTotal: {
			Kind: metrics.KindCounter,
			Help: "Finished HTTP requests, by endpoint and status code.",
		},
		MetricRequestDurationSeconds: {
			Kind:    metrics.KindHistogram,
			Help:    "Total response time, by endpoint.",
			Buckets: metrics.SecondsBuckets(),
		},
		MetricInflightRequests: {
			Kind: metrics.KindGauge,
			Help: "Requests currently being served, by endpoint.",
		},
		MetricTTFTSeconds: {
			Kind:    metrics.KindHistogram,
			Help:    "Time from receiving a request to the first byte of content reaching the client.",
			Buckets: metrics.SecondsBuckets(),
		},
		MetricStreamFirstContentSeconds: {
			Kind:    metrics.KindHistogram,
			Help:    "Time until the first effective model content was flushed, by endpoint and configured route.",
			Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2, 3, 5, 7.5, 10, 15, 20, 30, 45, 60, 90, 120, 180, 300, 600},
		},
		MetricStreamResultsTotal: {
			Kind: metrics.KindCounter,
			Help: "Inference stream results by endpoint, configured route, and whether effective content was flushed.",
		},
		MetricTokensTotal: {
			Kind: metrics.KindCounter,
			Help: "Tokens reported by the backend, by direction.",
		},
		MetricOutputTokensPerSecond: {
			Kind:    metrics.KindHistogram,
			Help:    "Completion tokens divided by the time the request took.",
			Buckets: []float64{1, 5, 10, 25, 50, 100, 250, 500, 1000},
		},
		MetricRateLimitedTotal: {
			Kind: metrics.KindCounter,
			Help: "Requests refused by a tenant's quota, by the dimension that refused them.",
		},
		MetricLimiterUnavailableTotal: {
			Kind: metrics.KindCounter,
			Help: "Requests let through because the rate limiter could not answer.",
		},
		MetricRequestLogDroppedTotal: {
			Kind: metrics.KindCounter,
			Help: "Request-log records dropped because the push buffer was full.",
		},
		MetricRequestLogPushFailedTotal: {
			Kind: metrics.KindCounter,
			Help: "Request-log batches that reached the control plane call but failed (network error or non-200 status).",
		},
		MetricUsageLedgerDroppedTotal: {
			Kind: metrics.KindCounter,
			Help: "Usage-ledger records dropped or quarantined without charge.",
		},
		MetricUsageOutboxStageFailedTotal: {
			Kind: metrics.KindCounter,
			Help: "Usage records sent to the memory fallback after Redis staging failed.",
		},
		MetricUsageDetailsDroppedTotal: {
			Kind: metrics.KindCounter,
			Help: "Usage details and attributes dropped before a push for breaking the pricing limits; the record is still pushed.",
		},
		MetricUsageLedgerPushFailedTotal: {
			Kind: metrics.KindCounter,
			Help: "Usage-ledger batches that reached the control plane call but failed (network error or non-200 status).",
		},
		MetricWorkflowJobsTotal: {
			Kind: metrics.KindCounter,
			Help: "Workflow jobs, by terminal result, counted once per job at its first terminal observation.",
		},
		MetricWorkflowJobDurationSeconds: {
			Kind:    metrics.KindHistogram,
			Help:    "Wall-clock time from a workflow job's submission to its terminal state.",
			Buckets: metrics.SecondsBuckets(),
		},
		MetricWorkflowJobOOMTotal: {
			Kind: metrics.KindCounter,
			Help: "Workflow jobs whose failure the backend adapter classified as an out-of-memory error.",
		},
		MetricArtifactTransferBytesTotal: {
			Kind: metrics.KindCounter,
			Help: "Artifact bytes copied from a node into object storage.",
		},
		MetricArtifactTransferDurationSeconds: {
			Kind:    metrics.KindHistogram,
			Help:    "Time to copy one artifact's bytes from a node into object storage.",
			Buckets: metrics.SecondsBuckets(),
		},
		MetricArtifactTransfersTotal: {
			Kind: metrics.KindCounter,
			Help: "Artifact node-to-storage byte copies, by outcome.",
		},
		MetricResponsePersistDroppedTotal: {
			Kind: metrics.KindCounter,
			Help: "Responses API turns opted into store:true, dropped because the async persister's concurrency limit was full.",
		},
		MetricResponsePersistFailedTotal: {
			Kind: metrics.KindCounter,
			Help: "Responses API turns whose control plane persist call reached the network but failed.",
		},
	}
	for name, description := range studioDescriptions() {
		out[name] = description
	}
	return out
}

// endpointFor maps a request path onto the closed endpoint vocabulary. An
// unrecognized path is "other" rather than itself, so an internet-facing
// listener's 404 traffic cannot become label cardinality.
//
// endpointFor 把请求路径映射到封闭的 endpoint 词汇上。无法识别的路径记为 "other"
// 而不是它本身，这样一个面向公网的监听器上的 404 流量就无法变成标签基数。
func endpointFor(path string) string {
	switch path {
	case "/v1/models":
		return EndpointModels
	case "/v1/chat/completions":
		return EndpointChatCompletions
	case "/v1/embeddings":
		return EndpointEmbeddings
	case "/v1/responses":
		return EndpointResponses
	case "/v1/images/generations":
		return EndpointImagesGenerations
	case "/v1/images/edits":
		return EndpointImagesEdits
	case "/v1/messages":
		return EndpointAnthropicMessages
	case anthropicCountPath:
		return EndpointAnthropicTokenCount
	case "/api/chat":
		return EndpointOllamaChat
	case "/api/generate":
		return EndpointOllamaGenerate
	case "/api/embeddings":
		return EndpointOllamaEmbeddings
	case "/v1/audio/transcriptions":
		return EndpointAudioTranscriptions
	case "/v1/audio/translations":
		return EndpointAudioTranslations
	case "/v1/rerank":
		return EndpointRerank
	case "/api/create", "/api/pull", "/api/push", "/api/delete", "/api/copy", "/api/show", "/api/tags", "/api/ps":
		return EndpointOllamaUnsupported
	}
	if action, ok := geminiPathAction(path); ok {
		switch action {
		case "":
			return EndpointGeminiModels
		case geminiActionGenerate, geminiActionStream:
			return EndpointGeminiGenerate
		case geminiActionEmbed, geminiActionBatchEmbed:
			return EndpointGeminiEmbed
		case geminiActionCountTokens:
			return EndpointGeminiCountTokens
		}
		return EndpointOther
	}
	// The two routes below carry an identifier in the path, so they are
	// matched by shape rather than by equality. The shape is still a closed
	// set: what does not match one of them is "other", identifier and all.
	//
	// 下面两条路由的路径里带标识符，因此按形状而不是相等来匹配。形状本身仍是封闭集合：
	// 匹配不上的一律是 "other"，连同它的标识符一起。
	if strings.HasPrefix(path, "/v1/workflows/") && strings.HasSuffix(path, "/runs") {
		return EndpointWorkflowRuns
	}
	if strings.HasPrefix(path, "/v1/artifacts/") {
		return EndpointArtifactDownload
	}
	if strings.HasPrefix(path, "/v1/jobs/") {
		if strings.HasSuffix(path, "/events") {
			return EndpointJobEvents
		}
		if strings.HasSuffix(path, "/cancel") {
			return EndpointJobCancel
		}
		if strings.HasSuffix(path, "/artifacts") {
			return EndpointJobArtifacts
		}
		return EndpointJobs
	}
	return EndpointOther
}

// recorder is the front door's typed view of runtime.Metrics: every recording
// site calls one of its methods, so the label vocabulary above is enforced by
// the type system rather than by review.
//
// recorder 是前门对 runtime.Metrics 的类型化视图：每个记录点都调用它的某个方法，
// 因此上面那套标签词汇由类型系统而非评审来保证。
type recorder struct {
	sink runtime.Metrics

	// inflight holds one counter per endpoint. A gauge cannot be incremented
	// through runtime.Metrics — it only takes a value — so the count is kept
	// here and published on every change.
	//
	// inflight 为每个 endpoint 各持一个计数。通过 runtime.Metrics 无法对量表做自增
	// ——它只接受一个值——因此计数保存在此，每次变化时发布出去。
	mu       sync.Mutex
	inflight map[string]int
	// studioRuns is MetricStudioFlowRunsActive's count, kept for the same
	// reason as inflight.
	// studioRuns 是 MetricStudioFlowRunsActive 的计数，保存在此的理由与 inflight 相同。
	studioRuns int
}

// newRecorder returns a recorder. A nil sink discards everything.
//
// newRecorder 返回一个记录器。sink 为 nil 时全部丢弃。
func newRecorder(sink runtime.Metrics) *recorder {
	if sink == nil {
		sink = discardMetrics{}
	}
	return &recorder{sink: sink, inflight: make(map[string]int)}
}

// RequestStarted records one request entering the handler and returns the
// function that records it leaving. Pairing the two in one call is what keeps
// the in-flight gauge honest: a caller cannot forget the decrement without
// also losing the increment.
//
// RequestStarted 记录一个请求进入处理器，并返回记录它离开的函数。把两者绑在一次调用
// 里，正是让并发量表保持诚实的办法：调用方不可能只忘掉减一而不同时失去加一。
func (r *recorder) RequestStarted(endpoint string) func(status int, d time.Duration) {
	r.addInflight(endpoint, 1)
	return func(status int, d time.Duration) {
		r.addInflight(endpoint, -1)
		r.sink.Counter(MetricRequestsTotal, map[string]string{
			LabelEndpoint: endpoint,
			LabelStatus:   strconv.Itoa(status),
		}).Add(1)
		r.sink.Histogram(MetricRequestDurationSeconds, map[string]string{
			LabelEndpoint: endpoint,
		}).Observe(d.Seconds())
	}
}

func (r *recorder) addInflight(endpoint string, delta int) {
	r.mu.Lock()
	r.inflight[endpoint] += delta
	n := r.inflight[endpoint]
	r.mu.Unlock()
	r.sink.Gauge(MetricInflightRequests, map[string]string{LabelEndpoint: endpoint}).Set(float64(n))
}

// TTFT observes the time to the first byte of content.
//
// TTFT 观测到第一个内容字节的时间。
func (r *recorder) TTFT(endpoint string, d time.Duration) {
	r.sink.Histogram(MetricTTFTSeconds, map[string]string{LabelEndpoint: endpoint}).Observe(d.Seconds())
}

func (r *recorder) StreamFirstContent(endpoint, route string, d time.Duration) {
	r.sink.Histogram(MetricStreamFirstContentSeconds, map[string]string{LabelEndpoint: endpoint, LabelRoute: route}).Observe(d.Seconds())
}

func (r *recorder) StreamResult(endpoint, route string, result streamResult, firstContent bool) {
	content := "missing"
	if firstContent {
		content = "flushed"
	}
	r.sink.Counter(MetricStreamResultsTotal, map[string]string{
		LabelEndpoint: endpoint, LabelRoute: route, LabelResult: string(result), LabelContent: content,
	}).Add(1)
}

// Usage records the token counts a backend reported for one request, and the
// output rate they imply. A zero count is not recorded: it means the backend
// said nothing, not that it produced nothing, and the two must not average
// together.
//
// Usage 记录后端为一次请求上报的 token 数，以及由此得出的输出速率。计数为零时不记录：
// 那意味着后端什么都没说，而不是它什么都没产出，这两件事不能被平均到一起。
func (r *recorder) Usage(usage runtime.Usage, d time.Duration) {
	if usage.PromptTokens > 0 {
		r.sink.Counter(MetricTokensTotal, map[string]string{LabelDirection: DirectionPrompt}).
			Add(float64(usage.PromptTokens))
	}
	if usage.CompletionTokens <= 0 {
		return
	}
	r.sink.Counter(MetricTokensTotal, map[string]string{LabelDirection: DirectionCompletion}).
		Add(float64(usage.CompletionTokens))
	if seconds := d.Seconds(); seconds > 0 {
		r.sink.Histogram(MetricOutputTokensPerSecond, nil).Observe(float64(usage.CompletionTokens) / seconds)
	}
}

// RateLimited records one request refused by a quota.
//
// RateLimited 记录一次被配额拒绝的请求。
func (r *recorder) RateLimited(reason ratelimit.Reason) {
	r.sink.Counter(MetricRateLimitedTotal, map[string]string{LabelReason: string(reason)}).Add(1)
}

// LimiterUnavailable records one request let through because the limiter could
// not answer.
//
// LimiterUnavailable 记录一次因限流器无法作答而被放行的请求。
func (r *recorder) LimiterUnavailable() {
	r.sink.Counter(MetricLimiterUnavailableTotal, nil).Add(1)
}

// RequestLogDropped records one request-log record dropped because the
// push buffer was full.
//
// RequestLogDropped 记录一条因推送缓冲已满而被丢弃的请求记录。
func (r *recorder) RequestLogDropped() {
	r.sink.Counter(MetricRequestLogDroppedTotal, nil).Add(1)
}

// RequestLogPushFailed records one batch that reached PushRequestLogs but
// failed — a network error or a non-200 status from the control plane.
//
// RequestLogPushFailed 记录一个已经到达 PushRequestLogs 却失败的批次——一次
// 网络错误，或控制面返回了非 200 状态码。
func (r *recorder) RequestLogPushFailed() {
	r.sink.Counter(MetricRequestLogPushFailedTotal, nil).Add(1)
}

// UsageLedgerDropped records one usage record dropped because the push
// buffer was full.
//
// UsageLedgerDropped 记录一条因推送缓冲已满而被丢弃的用量记录。
func (r *recorder) UsageLedgerDropped() {
	r.sink.Counter(MetricUsageLedgerDroppedTotal, nil).Add(1)
}

func (r *recorder) initializeUsageLedger(durable bool) {
	r.sink.Counter(MetricUsageLedgerDroppedTotal, nil).Add(0)
	r.sink.Counter(MetricUsageLedgerPushFailedTotal, nil).Add(0)
	if durable {
		r.sink.Counter(MetricUsageOutboxStageFailedTotal, nil).Add(0)
	}
}

func (r *recorder) UsageOutboxStageFailed() {
	r.sink.Counter(MetricUsageOutboxStageFailedTotal, nil).Add(1)
}

// UsageDetailsDropped records n usage details or attributes dropped before a
// push.
//
// UsageDetailsDropped 记录推送前被丢弃的 n 个用量明细或属性。
func (r *recorder) UsageDetailsDropped(n int) {
	r.sink.Counter(MetricUsageDetailsDroppedTotal, nil).Add(float64(n))
}

// UsageLedgerPushFailed records one batch that reached PushUsageRecords but
// failed — a network error or a non-200 status from the control plane.
//
// UsageLedgerPushFailed 记录一个已经到达 PushUsageRecords 却失败的批次——
// 一次网络错误，或控制面返回了非 200 状态码。
func (r *recorder) UsageLedgerPushFailed() {
	r.sink.Counter(MetricUsageLedgerPushFailedTotal, nil).Add(1)
}

// ResponsePersistDropped records one Responses API turn dropped because the
// async persister's concurrency limit was full.
//
// ResponsePersistDropped 记录一轮因异步持久化器并发上限已满而被丢弃的
// Responses API 轮次。
func (r *recorder) ResponsePersistDropped() {
	r.sink.Counter(MetricResponsePersistDroppedTotal, nil).Add(1)
}

// ResponsePersistFailed records one turn whose control plane persist call
// reached the network but failed.
//
// ResponsePersistFailed 记录一轮已发起控制面持久化调用、却失败的轮次。
func (r *recorder) ResponsePersistFailed() {
	r.sink.Counter(MetricResponsePersistFailedTotal, nil).Add(1)
}

// WorkflowJobFinished records one workflow job's first observed terminal
// transition (STATUS.md's A06): the terminal result, the wall-clock time
// since submission, and — only for a failed result — whether the backend
// adapter classified the failure as out of memory. Callers must call this
// at most once per job, at the transition into a terminal state; jobStore's
// update already isolates that moment via job.terminal(), so this method
// does not re-derive it.
//
// WorkflowJobFinished 记录一个工作流 job 首次被观测到的终态转换
// （STATUS.md 的 A06）：终态结果、自提交以来的墙钟时间，以及——仅当结果为
// failed 时——后端适配器是否将该失败分类为显存/内存耗尽。调用方对每个 job
// 至多调用一次，且只在转入终态的那一刻调用；jobStore 的 update 已经通过
// job.terminal() 隔离出这一时刻，本方法不重新推导它。
func (r *recorder) WorkflowJobFinished(result string, d time.Duration, outOfMemory bool) {
	labels := map[string]string{LabelResult: result}
	r.sink.Counter(MetricWorkflowJobsTotal, labels).Add(1)
	r.sink.Histogram(MetricWorkflowJobDurationSeconds, labels).Observe(d.Seconds())
	if outOfMemory {
		r.sink.Counter(MetricWorkflowJobOOMTotal, nil).Add(1)
	}
}

// ArtifactTransfer records one artifact's node-to-storage byte copy
// (STATUS.md's P04/A06). size is only meaningful for a succeeded transfer;
// a failed one may not know how many bytes it managed before the error, so
// callers pass 0 rather than guess.
//
// ArtifactTransfer 记录一次产物「节点到存储」的字节复制（STATUS.md 的
// P04/A06）。size 只在搬运成功时才有意义；失败的一次搬运可能不知道出错前
// 已经搬了多少字节，调用方此时传 0 而不是猜测。
func (r *recorder) ArtifactTransfer(result string, size int64, d time.Duration) {
	r.sink.Counter(MetricArtifactTransfersTotal, map[string]string{LabelResult: result}).Add(1)
	r.sink.Histogram(MetricArtifactTransferDurationSeconds, nil).Observe(d.Seconds())
	if size > 0 {
		r.sink.Counter(MetricArtifactTransferBytesTotal, nil).Add(float64(size))
	}
}

// statusOf reports the status a finished response carried, defaulting to 200
// for a handler that wrote a body without ever calling WriteHeader.
//
// statusOf 返回一个已完成响应所携带的状态码；对于写了响应体却从未调用 WriteHeader 的
// 处理器，默认为 200。
func statusOf(w *statusWriter) int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

// discardMetrics is the sink used when no metrics backend is configured.
//
// discardMetrics 是未配置指标后端时使用的下沉端。
type discardMetrics struct{}

func (discardMetrics) Counter(string, map[string]string) runtime.Counter {
	return discardInstrument{}
}

func (discardMetrics) Gauge(string, map[string]string) runtime.Gauge {
	return discardInstrument{}
}

func (discardMetrics) Histogram(string, map[string]string) runtime.Histogram {
	return discardInstrument{}
}

// discardInstrument drops every sample.
//
// discardInstrument 丢弃每一个样本。
type discardInstrument struct{}

func (discardInstrument) Add(float64)     {}
func (discardInstrument) Set(float64)     {}
func (discardInstrument) Observe(float64) {}
