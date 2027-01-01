// usageledger.go defines the record shape and closed endpoint vocabulary for
// STATUS.md's P2 "按租户/模型的持久化用量账本": a durable record of what
// tokens a tenant actually consumed, per model, replacing the Prometheus
// gateway_tokens_total counter (which resets on every replica restart and
// carries no model dimension — see metrics.go's own comment on why model
// never becomes a Prometheus label) as the thing a settlement process reads.
//
// The model value recorded here is never raw client free text: recordUsage
// (ratelimit.go) is called only from the dispatch success path, after the
// scheduler has already resolved the request against a modelroute alias —
// the same bounding metrics.go's comment describes as the reason per-model
// accounting belongs in usage records rather than Prometheus labels.
//
// usageledger.go 定义 STATUS.md P2「按租户/模型的持久化用量账本」的记录形状
// 与封闭 endpoint 词汇表：一份租户实际消耗了多少 token（按模型区分）的持久化
// 记录，取代 Prometheus 的 gateway_tokens_total 计数器（每次副本重启即归零，
// 也不带模型维度——原因见 metrics.go 自己关于模型为何从不成为 Prometheus
// 标签的说明）成为供结算流程读取的依据。
//
// 这里记录的模型值从不是客户端的自由文本：recordUsage（ratelimit.go）只在
// 派发成功路径上被调用，此时调度器早已把请求解析到了一个 modelroute 别名
// 上——与 metrics.go 注释里"按模型记账应属于用量记录而非 Prometheus 标签"
// 这条理由所依赖的是同一个约束。
package httpapi

import "time"

// Usage-ledger endpoint values, the closed set usage_records.endpoint
// accepts. One value per protocol front door that reports runtime.Usage —
// audio transcription is not metered (see A06 and the P2 audio design docs)
// and never calls recordUsage, so it has no value here. Rerank and image
// generation are recorded only when the backend metered them, which today
// means a hosted provider; a self-hosted one reports nothing to bill.
//
// 用量账本 endpoint 取值，是 usage_records.endpoint 接受的封闭集合。每一个会上报
// runtime.Usage 的协议前门对应一个取值——音频转录不计量（见 A06 与 P2 音频设计文档），
// 从不调用 recordUsage，因此这里没有它的取值。rerank 与图像生成只在后端上报了计量时记录，
// 目前即托管供应商；自建后端没有可计费的上报。
const (
	UsageEndpointChat              = "chat"
	UsageEndpointEmbeddings        = "embeddings"
	UsageEndpointResponses         = "responses"
	UsageEndpointAnthropicMessages = "anthropic_messages"
	UsageEndpointOllamaChat        = "ollama_chat"
	UsageEndpointOllamaGenerate    = "ollama_generate"
	UsageEndpointOllamaEmbeddings  = "ollama_embeddings"
	// UsageEndpointGeminiGenerate and UsageEndpointGeminiEmbed are the Gemini
	// native front door (gemini.go): generateContent/streamGenerateContent and
	// embedContent/batchEmbedContents.
	// UsageEndpointGeminiGenerate 与 UsageEndpointGeminiEmbed 是 Gemini 原生前门
	// （gemini.go）：generateContent/streamGenerateContent 与 embedContent/batchEmbedContents。
	UsageEndpointGeminiGenerate = "gemini_generate"
	UsageEndpointGeminiEmbed    = "gemini_embed"
	UsageEndpointRerank         = "rerank"
	// UsageEndpointImageGeneration is one image request a hosted provider
	// billed by the image (pricing.MeterImage).
	// UsageEndpointImageGeneration 是一次由托管供应商按张计费的图像请求
	// （pricing.MeterImage）。
	UsageEndpointImageGeneration = "image_generation"
	// UsageEndpointVideoGeneration is a Studio video node's task: on
	// Volcengine Ark, billed by its completion tokens; on a node, by the
	// second (pricing.MeterVideoSecond).
	// UsageEndpointVideoGeneration 是 Studio 视频节点的任务：在火山方舟上按其 completion
	// token 计费，在节点上按秒计费（pricing.MeterVideoSecond）。
	UsageEndpointVideoGeneration = "video_generation"
	// UsageEndpointCollab is one turn of a collaboration room's member: every
	// model call the turn made, in one record.
	// UsageEndpointCollab 是协作房间成员的一个回合：该回合的全部模型调用合为一条记录。
	UsageEndpointCollab = "studio_collab"
)

// UsageRecord is one billable request's token usage, ready to be pushed to
// the control plane. RequestID doubles as the control plane's dedup key
// (STATUS.md P2's stated "去重规则"): the control plane's CreateUsageRecords
// inserts with ON CONFLICT DO NOTHING keyed on it, so a record pushed more
// than once — a retried batch, or a future retrying pusher — is charged
// exactly once, mirroring RequestLogRecord's own idempotency shape.
//
// UsageRecord 是一次可计费请求的 token 用量，供推送至控制面。RequestID 同时
// 充当控制面的去重键（STATUS.md P2 所要求的"去重规则"）：控制面的
// CreateUsageRecords 以它为键做 ON CONFLICT DO NOTHING 插入，因此一条被
// 推送超过一次的记录——一次被重试的批次，或未来某个会重试的推送器——只会
// 被计费一次，与 RequestLogRecord 自身的幂等形状相同。
type UsageRecord struct {
	RequestID        string
	TenantID         string
	Model            string
	Endpoint         string
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	CreatedAt        time.Time
	// NodeID is the node that served the request, or empty when none did.
	// The control plane leaves a tenant's own node, and a platform node an
	// operator made free, unbilled.
	//
	// NodeID 是服务该请求的节点，没有则为空。控制面不对商户自有节点以及运维设为免费的
	// 平台节点计费。
	NodeID        string
	CachePrefix   int32
	ClaudeAgentID string
	// KeyID is the API key that made the request, so the control plane can
	// attribute usage to a key and to the user who created it. It is empty
	// for a request without a key identity.
	//
	// KeyID 是发起请求的 API key，使控制面能把用量归属到 key 及其创建者。没有 key
	// 身份的请求为空。
	KeyID string
	// UserID is the signed-in user of a Studio request, which has no key.
	//
	// UserID 是 Studio 请求的登录用户，这类请求没有 key。
	UserID string
	// Details breaks PromptTokens and CompletionTokens down by meter
	// (common/pricing), already filtered by pricing.SanitizeDetails so the
	// control plane's strict check cannot refuse the batch over it. Nil when
	// there is no breakdown.
	//
	// Details 按计量项（common/pricing）细分 PromptTokens 与 CompletionTokens，已经过
	// pricing.SanitizeDetails 过滤，使控制面的严格校验不会因它拒绝整批。没有细分时为 nil。
	Details map[string]int64
	// Attributes are request facts pricing may key on, filtered the same way.
	//
	// Attributes 是计价可能依据的请求属性，以同样方式过滤。
	Attributes map[string]string
}

// usageLedgerSink is what recordUsage hands a finished usage record to. It
// is satisfied by the bounded background pusher (usageledgerpush.go); tests
// use a fake. enqueue reports whether the record was accepted, purely so
// recordUsage's own tests can observe the outcome — recordUsage never acts
// differently on false beyond a metric, since a dropped record is the
// sink's own bounded-buffer policy, matching requestLogSink's contract.
//
// usageLedgerSink 是 recordUsage 把一条完成的用量记录交付给的对象。它由
// 有界后台推送器（usageledgerpush.go）实现；测试中用假实现替代。enqueue
// 报告该记录是否被接受，纯粹是为了让 recordUsage 自己的测试能够观察结果——
// recordUsage 除了记一次指标外，从不因 false 而采取不同行动，因为一条记录
// 被丢弃是接收端自己的有界缓冲策略，与 requestLogSink 的契约相同。
type usageLedgerSink interface {
	enqueue(UsageRecord) bool
}
