package scheduler

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math/rand"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"AIServeWeave/common/reqid"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/routing"
	"AIServeWeave/service/aiServeWeaveGateway/tunnelserver"
)

// ErrNoCapableNode is returned when no connected, live node reports a
// runtime instance that has the requested model with the requested
// capability.
var ErrNoCapableNode = errors.New("scheduler: no node can serve this model")

// Candidate is the (node, runtime instance) pair a request was dispatched
// to, kept around so a caller can attribute the response and identify backend compatibility.
// Candidate 记录实际派发的节点与运行时，供调用方归属响应并识别后端兼容行为。
type Candidate struct {
	NodeID    string
	RuntimeID string
	// Kind identifies the selected backend, including after a retry to another node.
	// Kind 标识实际选中的后端类型，包括重试切换节点后的类型。
	Kind runtime.Kind
	// Model is the runtime model id this candidate serves the request as. It
	// differs from what the client asked for whenever a routing alias was
	// resolved, and it is what the request is rewritten to before dispatch —
	// the client never learns it, which is the point of the alias.
	//
	// Model 是本候选据以服务该请求的运行时模型 id。只要解析过一个路由别名，它就与
	// 客户端所请求的不同；请求在派发前会被改写成它——客户端始终不会得知它，而这正是
	// 别名的意义。
	Model string
}

// ModelInfo is an available Chat or Messages model with optional display metadata.
// ModelInfo 是可用的 Chat 或 Messages 模型及其可选显示信息。
type ModelInfo struct {
	ID           string
	DisplayName  string
	DisplayOrder uint32
}

// Scheduler selects a node for a request and applies the retry policy from
// README's "调度流程": a request may move to another node only while it has
// not yet produced any output, which is the point up to which a client can
// safely see it retried without risking duplicate or discontinuous content.
//
// Beyond that, Scheduler now also owns a circuit breaker per candidate (see
// breaker.go): every dispatch attempt's outcome is recorded, so a candidate
// that keeps failing is excluded from future selections for a while. That
// state must survive across requests, so — unlike before — a Scheduler is no
// longer stateless and must be constructed once and shared for the life of
// the process; main.go already does this.
type Scheduler struct {
	server   *tunnelserver.Server
	clock    runtime.Clock
	breakers *breakerRegistry
	metrics  *recorder
	logger   *slog.Logger
	routes   atomic.Pointer[routing.Table]

	// policy and prefixBytes order candidates inside one target; see Policy.
	// intn is the randomness PolicyPowerOfTwo draws from, a field so tests
	// can pin it.
	//
	// policy 与 prefixBytes 决定同一 target 内候选的排序，见 Policy。intn 是
	// PolicyPowerOfTwo 取随机数的来源，做成字段以便测试固定它。
	policy      Policy
	prefixBytes int
	intn        func(int) int

	// sessionAffinityOn is Config.SessionAffinity.
	// sessionAffinityOn 即 Config.SessionAffinity。
	sessionAffinityOn bool

	// chatQueue is Config.ChatQueue: the bounded wait new Chat, ChatStream
	// and Messages requests enter once every candidate was busy. Nil
	// disables waiting.
	//
	// chatQueue 即 Config.ChatQueue：新 Chat、ChatStream 与 Messages 请求在所有候选
	// 都繁忙后进入的有界等待。为 nil 时不等待。
	chatQueue WaitQueue

	// unavailableWait is Config.UnavailableWait after defaulting; see
	// unavailable.go.
	// unavailableWait 是取默认值之后的 Config.UnavailableWait，见 unavailable.go。
	unavailableWait time.Duration

	// quota is Config.QuotaLowPercent and Config.QuotaExpiringPercent after
	// defaulting (quota.go).
	// quota 是取默认值之后的 Config.QuotaLowPercent 与 Config.QuotaExpiringPercent
	// （quota.go）。
	quota quotaPolicy

	// sharedCooldowns is Config.SharedCooldowns, which RunSharedCooldowns
	// keeps the breakers in step with; nil leaves cooldowns per replica
	// (sharedcooldown.go).
	// sharedCooldowns 即 Config.SharedCooldowns，RunSharedCooldowns 让熔断注册表与它
	// 保持同步；为 nil 时冷却按副本各自保存（sharedcooldown.go）。
	sharedCooldowns SharedCooldowns

	// pins and pinTTL are Config.SessionPins and Config.SessionPinTTL after
	// defaulting; pins is nil when session affinity is off (sessionpin.go).
	// pins 与 pinTTL 是取默认值之后的 Config.SessionPins 与 Config.SessionPinTTL；会话
	// 亲和关闭时 pins 为 nil（sessionpin.go）。
	pins   SessionPins
	pinTTL time.Duration
}

// Config configures New. Every field is optional.
type Config struct {
	// Clock supplies time for the circuit breaker's cooldown windows. Nil
	// uses the system clock; tests inject a fake so cooldown expiry is
	// exercised without sleeping.
	Clock runtime.Clock
	// FailureThreshold is how many consecutive breaker-qualifying failures
	// (see breakerFailure) trip a candidate's breaker open. Zero uses
	// defaultFailureThreshold.
	FailureThreshold int
	// BaseCooldown and MaxCooldown bound how long a tripped breaker stays
	// open before its next probe, doubling per repeated trip. Zero uses
	// defaultBaseCooldown / defaultMaxCooldown.
	BaseCooldown time.Duration
	MaxCooldown  time.Duration

	// RateLimitCooldown is how long a candidate that answered rate_limited
	// without a reset time is skipped. A rate_limited error that carries
	// RetryAfter (a CLI subscription window, a provider's Retry-After) is
	// skipped for exactly that long instead, up to MaxRateLimitCooldown. Zero
	// uses 30s and 1h respectively. Unlike the breaker this never counts as a
	// failure of the node: the next success ends the cooldown at once.
	//
	// RateLimitCooldown 是回答 rate_limited 但没有给出重置时间的候选被跳过的时长。
	// 携带 RetryAfter 的 rate_limited（CLI 订阅窗口、供应商的 Retry-After）则恰好跳过
	// 那么久，但不超过 MaxRateLimitCooldown。零值分别使用 30s 与 1h。与熔断不同，它从不
	// 算作节点故障：下一次成功会立即结束冷却。
	RateLimitCooldown    time.Duration
	MaxRateLimitCooldown time.Duration

	// SessionAffinity ranks chat and Messages requests that carry a session
	// key (see WithSessionKey) by rendezvous hashing of that key, whatever
	// Policy is, so one conversation keeps reusing the prompt cache of the
	// node and account it started on. A candidate with no idle inference slot
	// still yields to one that has, and a cooling or broken candidate is still
	// skipped, so affinity is a preference, never a pin. Requests without a
	// key are unaffected.
	//
	// SessionAffinity 让携带会话 key（见 WithSessionKey）的聊天与 Messages 请求按该 key
	// 的 rendezvous 哈希排序，无论 Policy 是什么，使一段对话持续复用它起始所在节点与账户
	// 的提示缓存。没有空闲推理槽的候选仍让位于有空闲槽的，冷却中或已熔断的候选仍被跳过，
	// 因此亲和只是偏好，从不是钉死。没有 key 的请求不受影响。
	SessionAffinity bool

	// Metrics receives the scheduler's instruments, described by
	// Descriptions. Nil discards them.
	//
	// Metrics 接收调度器的仪器，其描述见 Descriptions。为 nil 时全部丢弃。
	Metrics runtime.Metrics

	// Logger receives one "dispatch decided" event per attempt, keyed by the
	// request_id carried on ctx (see common/reqid). Nil discards them.
	//
	// Logger 接收每次尝试一条「派发决策」事件，以 ctx 上携带的 request_id
	// (见 common/reqid)为键。为 nil 时丢弃。
	Logger *slog.Logger

	// Routes maps logical model names onto the deployments that serve them.
	// Nil, or a table with no entry for the requested model, means the model
	// id is used as the node advertises it — a deployment that never writes a
	// routing table goes on working exactly as before.
	//
	// Routes 把逻辑模型名映射到服务它们的部署上。为 nil、或表中没有所请求模型的条目
	// 时，模型 id 按节点声明的原样使用——从不编写路由表的部署，行为与此前完全一致。
	Routes *routing.Table

	// Policy orders the candidates inside one routing target for inference
	// requests. The zero value means PolicyLeastLoad, the behavior that
	// predates this field. Workflow submissions always use PolicyLeastLoad:
	// see workflowCandidates for why.
	//
	// Policy 决定推理请求在同一个路由 target 内部的候选排序。零值表示
	// PolicyLeastLoad，即此字段出现之前的行为。工作流提交始终使用 PolicyLeastLoad，
	// 原因见 workflowCandidates。
	Policy Policy
	// PrefixBytes caps how much of a chat request's leading messages
	// PolicyPrefixHash fingerprints. Zero uses defaultPrefixBytes (4096).
	// Ignored by every other policy.
	//
	// PrefixBytes 限定 PolicyPrefixHash 对聊天请求开头消息取指纹的最大字节数。零值使用
	// defaultPrefixBytes（4096）。其他策略忽略此字段。
	PrefixBytes int

	// ChatQueue is the bounded wait new Chat, ChatStream and native Messages
	// sessions enter once every candidate tried in one pass was busy
	// (ErrorBackpressure — no idle tunnel slot, or the Agent's runtime limit,
	// node-wide admission or CLI session pool full). Nil (the default)
	// returns the 429 at once. Other failures, a missing candidate, rate
	// limits and Messages continuations, which must return to their own node,
	// never wait. Workflow submissions are queued above the scheduler (the
	// jobqueue package), so SubmitWorkflow always makes exactly one pass.
	//
	// ChatQueue 是新 Chat、ChatStream 与原生 Messages 会话在一轮里尝试过的每个候选都
	// 繁忙（ErrorBackpressure——没有空闲隧道槽，或 Agent 的运行时上限、整机准入、CLI
	// 会话池已满）时进入的有界等待。nil（默认）立即返回 429。其他失败、没有候选、限流，
	// 以及必须回到原节点的 Messages 续接，都不等待。工作流提交在调度器之上排队（jobqueue
	// 包），因此 SubmitWorkflow 永远只跑一轮。
	ChatQueue WaitQueue

	// UnavailableWait is how long AwaitModel holds a request whose model was
	// served recently but has no candidate now — typically while its node's
	// Agent reconnects — before answering ErrModelUnavailable. Zero uses
	// defaultUnavailableWait (15s); negative answers at once without waiting.
	//
	// UnavailableWait 是 AwaitModel 让「最近有人提供、但此刻没有候选」的模型请求等待的
	// 时长（典型情形是其节点的 Agent 正在重连），之后返回 ErrModelUnavailable。为零时使用
	// defaultUnavailableWait（15s）；为负时不等待、立即返回。
	UnavailableWait time.Duration

	// QuotaLowPercent is the used percentage at which a CLI subscription
	// account counts as low on quota and is tried after accounts with more
	// left (see quota.go). Zero uses defaultQuotaLowPercent (90); negative
	// disables that tier. An account at 100% of a window that has not reset
	// is always tried last, whatever this is.
	//
	// QuotaLowPercent 是 CLI 订阅账户被视为额度紧张、排在剩余额度更多的账户之后尝试的
	// 已用百分比（见 quota.go）。零值使用 defaultQuotaLowPercent（90）；负值关闭该档位。
	// 某个尚未重置的窗口已到 100% 的账户总是最后尝试，与此值无关。
	QuotaLowPercent float64

	// QuotaExpiringPercent is the share of a quota window's length, counted
	// back from its reset, within which an account still holding allowance
	// it would not use at an even pace is tried before the others, since
	// that allowance is lost at the reset (see quota.go). Zero uses
	// defaultQuotaExpiringPercent (10); negative disables that tier.
	//
	// QuotaExpiringPercent 是从额度窗口重置时刻往前数、占窗口时长的比例：在这段时间内，
	// 按均匀速度还会剩下用不完额度的账户先于其他账户尝试，因为这部分额度在重置时作废（见
	// quota.go）。零值使用 defaultQuotaExpiringPercent（10）；负值关闭该档位。
	QuotaExpiringPercent float64

	// SharedCooldowns, when set, shares rate-limit cooldowns with every other
	// replica using the same store, so an account one replica learns is spent
	// is skipped by all of them. RunSharedCooldowns must be running for the
	// sharing to happen; see sharedcooldown.go.
	//
	// SharedCooldowns 设置后，与使用同一存储的其他所有副本共享限流冷却，使一个副本得知
	// 已用完的账户被所有副本跳过。共享依赖 RunSharedCooldowns 在运行，见
	// sharedcooldown.go。
	SharedCooldowns SharedCooldowns

	// SessionPins, with SessionAffinity on, remembers the candidate that last
	// served each session and ranks it ahead of the session hash, so a
	// conversation that moved off its first choice stays where it moved
	// instead of returning once the first choice recovers (sessionpin.go).
	// Nil uses an in-replica store; replicas behind one load balancer should
	// share one (the Gateway uses Redis when -redis-addr is set). Ignored
	// with SessionAffinity off.
	//
	// SessionPins 在 SessionAffinity 开启时，记住上一次服务每个会话的候选，并把它排在
	// 会话哈希之前，使已经离开首选的对话留在迁去的地方，而不是在首选恢复后迁回
	// （sessionpin.go）。为 nil 时使用副本内存储；同一负载均衡之后的副本应当共享一个
	// 存储（配置 -redis-addr 时 Gateway 使用 Redis）。SessionAffinity 关闭时忽略。
	SessionPins SessionPins
	// SessionPinTTL is how long a pin outlives the last request that
	// refreshed it. Zero uses DefaultSessionPinTTL.
	//
	// SessionPinTTL 是钉选在最后一次刷新它的请求之后保留的时长。零值使用
	// DefaultSessionPinTTL。
	SessionPinTTL time.Duration
}

// New returns a Scheduler that selects among the nodes connected to server.
// New 返回在连接到 server 的节点之间调度请求的 Scheduler。
func New(server *tunnelserver.Server, cfg Config) *Scheduler {
	clock := cfg.Clock
	if clock == nil {
		clock = runtime.NewSystemClock()
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	rec := newRecorder(cfg.Metrics)
	policy := cfg.Policy
	if policy == "" {
		policy = PolicyLeastLoad
	}
	prefixBytes := cfg.PrefixBytes
	if prefixBytes <= 0 {
		prefixBytes = defaultPrefixBytes
	}
	s := &Scheduler{
		server:            server,
		clock:             clock,
		breakers:          newBreakerRegistry(cfg.FailureThreshold, cfg.BaseCooldown, cfg.MaxCooldown, rec).withRateLimit(cfg.RateLimitCooldown, cfg.MaxRateLimitCooldown, logger),
		metrics:           rec,
		logger:            logger,
		policy:            policy,
		prefixBytes:       prefixBytes,
		intn:              rand.Intn,
		sessionAffinityOn: cfg.SessionAffinity,
	}
	s.routes.Store(cfg.Routes)
	s.unavailableWait = cfg.UnavailableWait
	if s.unavailableWait == 0 {
		s.unavailableWait = defaultUnavailableWait
	}

	s.chatQueue = cfg.ChatQueue
	s.quota.lowPercent = cfg.QuotaLowPercent
	if s.quota.lowPercent == 0 {
		s.quota.lowPercent = defaultQuotaLowPercent
	}
	expiringPercent := cfg.QuotaExpiringPercent
	if expiringPercent == 0 {
		expiringPercent = defaultQuotaExpiringPercent
	}
	s.quota.expiringShare = min(expiringPercent, 100) / 100
	s.sharedCooldowns = cfg.SharedCooldowns
	if s.sharedCooldowns != nil {
		s.breakers.shareCooldowns()
	}
	if cfg.SessionAffinity {
		s.pins = cfg.SessionPins
		if s.pins == nil {
			s.pins = newMemorySessionPins(clock, memorySessionPinsMax)
		}
		s.pinTTL = cfg.SessionPinTTL
		if s.pinTTL <= 0 {
			s.pinTTL = DefaultSessionPinTTL
		}
	}
	return s
}

// SetRoutes atomically replaces routes for future requests. / SetRoutes 原子替换后续请求使用的路由。
func (s *Scheduler) SetRoutes(table *routing.Table) { s.routes.Store(table) }

// HasModelRoute reports whether model is an operator-configured routing alias.
func (s *Scheduler) HasModelRoute(model string) bool { return s.routes.Load().Has(model) }

// logDispatchDecision logs one dispatch attempt's outcome, keyed by the
// request_id carried on ctx — the same one tunnelserver.Dispatch reads back
// off ctx (common/reqid), so this line and the tunnel-side dispatch lines it
// precedes share one correlation key across the hop.
//
// logDispatchDecision 记录一次派发尝试的结果，以 ctx 上携带的 request_id 为键
// ——与 tunnelserver.Dispatch 从 ctx 读回的是同一个(common/reqid)，因此这一行
// 与它之后隧道侧的分发日志，跨这一跳共用同一个关联键。
func (s *Scheduler) logDispatchDecision(ctx context.Context, op string, c Candidate, err error) {
	s.logDispatchAttempt(ctx, op, c, err, 0)
}

func (s *Scheduler) logDispatchAttempt(ctx context.Context, op string, c Candidate, err error, attempt int) {
	logger := s.logger
	if attempt > 0 {
		logger = logger.With("dispatch_attempt", attempt)
	}
	if runtime.IsManagedCLI(c.Kind) || c.Kind == runtime.KindClaude {
		logger = logger.With("runtime_kind", c.Kind, "runtime_model", c.Model)
		var re *runtime.RuntimeError
		if errors.As(err, &re) {
			logger = logger.With("error_code", re.Code, "status", re.StatusCode, "retry_after_ms", re.RetryAfter.Milliseconds())
		}
		if _, limited := rateLimitedError(err); limited {
			if remaining, ok := s.breakers.limited(c, s.clock.Now()); ok {
				logger = logger.With("cooldown_ms", remaining.Milliseconds())
			}
		}
	}
	logger.Info("scheduler dispatch decided",
		slog.String("request_id", reqid.FromContext(ctx)),
		slog.String("operation", op),
		slog.String("node_id", c.NodeID),
		slog.String("runtime_id", c.RuntimeID),
		slog.Bool("success", err == nil))
}

// Chat dispatches req to the best available node, retrying on the next
// candidate while the failure is Retryable or the candidate is busy. When
// every candidate tried was busy and Config.ChatQueue is set, it waits for
// capacity (see WaitQueue) instead of failing at once.
//
// Chat 把 req 派发给最合适的节点，失败可重试或候选繁忙时换下一个候选。所尝试的候选全部
// 繁忙且设置了 Config.ChatQueue 时，它会等待容量（见 WaitQueue），而不是立即失败。
func (s *Scheduler) Chat(ctx context.Context, req runtime.ChatRequest) (runtime.ChatResponse, Candidate, error) {
	ctx, admitted := admitModel(ctx, req.Model)
	if !admitted {
		return runtime.ChatResponse{}, Candidate{}, ErrModelNotAllowed
	}
	attempts := 0
	resp, c, err, busy := s.attemptChat(ctx, req, &attempts)
	if err == nil || !busy || s.chatQueue == nil {
		return resp, c, err
	}
	err = s.chatQueue.Wait(ctx, req.Model, err, func() (error, bool) {
		var err error
		resp, c, err, busy = s.attemptChat(ctx, req, &attempts)
		return err, busy
	})
	if err != nil {
		return runtime.ChatResponse{}, c, err
	}
	return resp, c, nil
}

// attemptChat runs one dispatch pass over the current candidates. busy
// reports whether every candidate it tried had no free capacity, the only
// failure Chat waits on.
//
// attemptChat 对当前候选跑一轮派发。busy 报告它尝试过的每个候选是否都没有空闲容量，这是
// Chat 唯一会等待的失败。
func (s *Scheduler) attemptChat(ctx context.Context, req runtime.ChatRequest, attempts *int) (runtime.ChatResponse, Candidate, error, bool) {
	candidates, key := s.chatCandidates(ctx, req, runtime.CapabilityChat)
	s.metrics.Selection(runtime.CapabilityChat, len(candidates))
	if len(candidates) == 0 {
		return runtime.ChatResponse{}, Candidate{}, s.noCandidatesFor(ctx, req.Model, runtime.CapabilityChat), false
	}
	var lastErr error
	var cooled cooledCandidates
	var pass busyPass
	var lost lostSlot
	for _, c := range candidates {
		if !s.candidateAllowed(ctx, c) {
			lastErr = ErrNodeNotAllowed
			continue
		}
		if s.skipCooling(c, &cooled) {
			continue
		}
		(*attempts)++
		target, err := chatForTarget(ctx, req, c)
		if err != nil {
			return runtime.ChatResponse{}, c, err, false
		}
		resp, err := s.server.Runtime(c.NodeID, c.RuntimeID).Chat(ctx, target)
		err = dispatchFailure(c, err)
		s.record(c, err)
		s.metrics.Dispatch(c, err)
		s.logDispatchAttempt(ctx, "chat", c, err, *attempts)
		if cooled.heldBeforeStart(err) {
			continue
		}
		if err == nil {
			s.notePin(ctx, key, c)
			if c.Model != req.Model || c.Kind == runtime.KindClaudeCodeAgent {
				resp.Model = req.Model
			}
			return resp, c, nil, false
		}
		lastErr = err
		pass.record(err)
		if !allowRetry(c, err, retryable(err) || busyError(err) || lost.failover(ctx, c.Kind, err)) {
			return runtime.ChatResponse{}, c, err, false
		}
		s.metrics.Retry(runtime.CapabilityChat)
	}
	return runtime.ChatResponse{}, Candidate{}, cooled.or(lastErr), pass.allBusy() && busyError(lastErr)
}

// Embed dispatches req the same way Chat does.
func (s *Scheduler) Embed(ctx context.Context, req runtime.EmbeddingRequest) (runtime.EmbeddingResponse, Candidate, error) {
	ctx, admitted := admitModel(ctx, req.Model)
	if !admitted {
		return runtime.EmbeddingResponse{}, Candidate{}, ErrModelNotAllowed
	}
	candidates := s.candidates(ctx, req.Model, runtime.CapabilityEmbeddings)
	s.metrics.Selection(runtime.CapabilityEmbeddings, len(candidates))
	if len(candidates) == 0 {
		return runtime.EmbeddingResponse{}, Candidate{}, s.noCandidatesFor(ctx, req.Model, runtime.CapabilityEmbeddings)
	}
	var lastErr error
	var cooled cooledCandidates
	for _, c := range candidates {
		if !s.candidateAllowed(ctx, c) {
			lastErr = ErrNodeNotAllowed
			continue
		}
		if s.skipCooling(c, &cooled) {
			continue
		}
		resp, err := s.server.Runtime(c.NodeID, c.RuntimeID).Embed(ctx, withEmbedModel(req, c.Model))
		s.record(c, err)
		s.metrics.Dispatch(c, err)
		s.logDispatchDecision(ctx, "embed", c, err)
		if err == nil {
			return resp, c, nil
		}
		lastErr = err
		if !retryable(err) {
			return runtime.EmbeddingResponse{}, c, err
		}
		s.metrics.Retry(runtime.CapabilityEmbeddings)
	}
	return runtime.EmbeddingResponse{}, Candidate{}, cooled.or(lastErr)
}

// Rerank dispatches req the same way Chat and Embed do.
func (s *Scheduler) Rerank(ctx context.Context, req runtime.RerankRequest) (runtime.RerankResponse, Candidate, error) {
	ctx, admitted := admitModel(ctx, req.Model)
	if !admitted {
		return runtime.RerankResponse{}, Candidate{}, ErrModelNotAllowed
	}
	candidates := s.candidates(ctx, req.Model, runtime.CapabilityRerank)
	s.metrics.Selection(runtime.CapabilityRerank, len(candidates))
	if len(candidates) == 0 {
		return runtime.RerankResponse{}, Candidate{}, s.noCandidatesFor(ctx, req.Model, runtime.CapabilityRerank)
	}
	var lastErr error
	var cooled cooledCandidates
	for _, c := range candidates {
		if !s.candidateAllowed(ctx, c) {
			lastErr = ErrNodeNotAllowed
			continue
		}
		if s.skipCooling(c, &cooled) {
			continue
		}
		resp, err := s.server.Runtime(c.NodeID, c.RuntimeID).Rerank(ctx, withRerankModel(req, c.Model))
		s.record(c, err)
		s.metrics.Dispatch(c, err)
		s.logDispatchDecision(ctx, "rerank", c, err)
		if err == nil {
			return resp, c, nil
		}
		lastErr = err
		if !retryable(err) {
			return runtime.RerankResponse{}, c, err
		}
		s.metrics.Retry(runtime.CapabilityRerank)
	}
	return runtime.RerankResponse{}, Candidate{}, cooled.or(lastErr)
}

// TranscriptionCandidates ranks the nodes able to serve req.Model with
// CapabilityAudioTranscription. It is exported, unlike Chat/Embed's own
// candidates() call, because a caller must pick one candidate itself before
// Transcribe starts streaming audio — see Transcribe's doc comment for why.
//
// TranscriptionCandidates 对能以 CapabilityAudioTranscription 服务 req.Model
// 的节点排序。与 Chat/Embed 内部直接调用的 candidates() 不同，这里导出，是
// 因为调用方必须在 Transcribe 开始流式发送音频之前自己选定一个候选——原因
// 见 Transcribe 的文档注释。
//
// Candidates still cooling down after a rate limit are moved to the back:
// the caller dispatches to the first one only, so this is the one place the
// cooldown can act.
//
// 仍在限流冷却中的候选被移到最后：调用方只派发给第一个候选，因此这里是冷却唯一能起
// 作用的地方。
func (s *Scheduler) TranscriptionCandidates(ctx context.Context, model string) []Candidate {
	ctx, _ = admitModel(ctx, model) // own nodes only for an excluded model / 被排除的模型只用自有节点
	return s.coolingLast(s.candidates(ctx, model, runtime.CapabilityAudioTranscription))
}

// coolingLast moves the candidates still cooling down after a rate limit
// behind the rest, keeping each group's order.
// coolingLast 把仍在限流冷却中的候选移到其余候选之后，各组内部保持原有顺序。
func (s *Scheduler) coolingLast(candidates []Candidate) []Candidate {
	now := s.clock.Now()
	cooling := make(map[Candidate]bool, len(candidates))
	for _, c := range candidates {
		_, cooling[c] = s.breakers.limited(c, now)
	}
	slices.SortStableFunc(candidates, func(a, b Candidate) int {
		switch {
		case cooling[a] == cooling[b]:
			return 0
		case cooling[a]:
			return 1
		}
		return -1
	})
	return candidates
}

// Transcribe streams audio to a single, already-chosen candidate for a
// transcription or translation task. Unlike Chat/Embed it is not a
// multi-candidate retry loop: once bytes start flowing to c, retrying on a
// different candidate would require the caller to re-read the whole file
// from the start, the same reasoning UploadInput's doc comment gives for not
// retrying an upload across nodes.
//
// Transcribe 把音频流式发送给一个已经选定的候选，用于一次转录或翻译任务。
// 与 Chat/Embed 不同，它不是多候选重试循环：字节一旦开始流向 c，换一个候选
// 重试就需要调用方从头重新读一遍整个文件——与 UploadInput 文档注释里「不跨
// 节点重试一次上传」给出的理由相同。
func (s *Scheduler) Transcribe(ctx context.Context, c Candidate, req runtime.AudioTranscriptionRequest, audio io.Reader) (runtime.AudioTranscriptionResponse, error) {
	ctx, admitted := admitModel(ctx, req.Model)
	if !admitted {
		return runtime.AudioTranscriptionResponse{}, ErrModelNotAllowed
	}
	if !s.candidateAllowed(ctx, c) {
		return runtime.AudioTranscriptionResponse{}, ErrNodeNotAllowed
	}
	resp, err := s.server.Runtime(c.NodeID, c.RuntimeID).Transcribe(ctx, req, audio)
	s.record(c, err)
	s.metrics.Dispatch(c, err)
	return resp, err
}

// ChatStream dispatches req and returns a stream already positioned to
// deliver its first event (or io.EOF for a valid empty response). Whether a
// request "has produced output yet" can only be answered by reading from the
// stream, so ChatStream reads the first event itself: a failure before that
// point retries on the next candidate, and a failure after it is handed to
// the caller exactly as the underlying Stream reports it, with no further
// node switch. Like Chat, it waits for capacity when every candidate tried
// was busy and Config.ChatQueue is set.
//
// ChatStream 派发 req，返回已定位到首个事件（或有效空响应的 io.EOF）的流。首个事件之前
// 的失败换下一个候选，之后的失败原样交给调用方、不再换节点。与 Chat 一样，所尝试的候选
// 全部繁忙且设置了 Config.ChatQueue 时，它会等待容量。
func (s *Scheduler) ChatStream(ctx context.Context, req runtime.ChatRequest) (runtime.Stream[runtime.ChatEvent], Candidate, error) {
	ctx, admitted := admitModel(ctx, req.Model)
	if !admitted {
		return nil, Candidate{}, ErrModelNotAllowed
	}
	attempts := 0
	stream, c, err, busy := s.attemptChatStream(ctx, req, &attempts)
	if err == nil || !busy || s.chatQueue == nil {
		return stream, c, err
	}
	err = s.chatQueue.Wait(ctx, req.Model, err, func() (error, bool) {
		var err error
		stream, c, err, busy = s.attemptChatStream(ctx, req, &attempts)
		return err, busy
	})
	if err != nil {
		return nil, c, err
	}
	return stream, c, nil
}

// attemptChatStream runs one dispatch pass over the current candidates, the
// streaming counterpart of attemptChat.
//
// attemptChatStream 对当前候选跑一轮派发，是 attemptChat 的流式版本。
func (s *Scheduler) attemptChatStream(ctx context.Context, req runtime.ChatRequest, attempts *int) (runtime.Stream[runtime.ChatEvent], Candidate, error, bool) {
	candidates, key := s.chatCandidates(ctx, req, runtime.CapabilityChatStream)
	s.metrics.Selection(runtime.CapabilityChatStream, len(candidates))
	if len(candidates) == 0 {
		return nil, Candidate{}, s.noCandidatesFor(ctx, req.Model, runtime.CapabilityChatStream), false
	}
	var lastErr error
	var cooled cooledCandidates
	var pass busyPass
	var lost lostSlot
	for _, c := range candidates {
		if !s.candidateAllowed(ctx, c) {
			lastErr = ErrNodeNotAllowed
			continue
		}
		if s.skipCooling(c, &cooled) {
			continue
		}
		(*attempts)++
		target, err := chatForTarget(ctx, req, c)
		if err != nil {
			return nil, c, err, false
		}
		stream, err := s.server.Runtime(c.NodeID, c.RuntimeID).ChatStream(ctx, target)
		err = dispatchFailure(c, err)
		if err != nil {
			s.record(c, err)
			s.metrics.Dispatch(c, err)
			s.logDispatchAttempt(ctx, "chat_stream", c, err, *attempts)
			if cooled.heldBeforeStart(err) {
				continue
			}
			lastErr = err
			pass.record(err)
			if allowRetry(c, err, retryable(err) || busyError(err)) {
				s.metrics.Retry(runtime.CapabilityChatStream)
				continue
			}
			return nil, c, err, false
		}

		first, err := stream.Recv()
		err = dispatchFailure(c, err)
		if err == nil {
			s.record(c, nil)
			s.metrics.Dispatch(c, nil)
			s.logDispatchAttempt(ctx, "chat_stream", c, nil, *attempts)
			s.notePin(ctx, key, c)
			if runtime.IsManagedCLI(c.Kind) {
				stream = trackQuota(s, c, stream)
			}
			if c.Model != req.Model || c.Kind == runtime.KindClaudeCodeAgent {
				first.Model = req.Model
				stream = &publicChatStream{Stream: stream, model: req.Model}
			}
			return &prefetchStream[runtime.ChatEvent]{first: first, hasFirst: true, underlying: stream}, c, nil, false
		}
		stream.Close()
		if err == io.EOF {
			// A valid, empty response: nothing was produced, but nothing
			// failed either. Do not retry a successful call.
			s.record(c, nil)
			s.metrics.Dispatch(c, nil)
			s.logDispatchAttempt(ctx, "chat_stream", c, nil, *attempts)
			return &prefetchStream[runtime.ChatEvent]{eof: true}, c, nil, false
		}
		s.record(c, err)
		s.metrics.Dispatch(c, err)
		s.logDispatchAttempt(ctx, "chat_stream", c, err, *attempts)
		if cooled.heldBeforeStart(err) {
			continue
		}
		lastErr = err
		pass.record(err)
		// Committed() is defined to flip only once an event has been
		// delivered, so it is necessarily still false here; the check
		// documents that this is the property being relied on, not an
		// accident of call order.
		if !stream.Committed() && allowRetry(c, err, retryable(err) || busyError(err) || lost.failover(ctx, c.Kind, err)) {
			s.metrics.Retry(runtime.CapabilityChatStream)
			continue
		}
		return nil, c, err, false
	}
	return nil, Candidate{}, cooled.or(lastErr), pass.allBusy() && busyError(lastErr)
}

// Models is the public catalogue: what a client may ask for right now.
//
// With a routing table it lists aliases, not the real model ids behind them —
// publishing both would invite clients to bind to a runtime model, which is
// exactly what the alias exists to prevent. An alias no live node can serve is
// left out: a catalogue entry that 404s on use is worse than an absent one.
//
// Without a routing table it lists what the nodes advertise, so a deployment
// that never writes one is unaffected.
// Backend display positions precede unranked models; equal positions use ID order.
// Either way a model ctx's WithModelAccess policy excludes is left out unless
// the caller's own node serves it (see admitModel), and so is a node ctx's
// WithNodeAccess policy closes, so the catalogue a tenant sees is exactly what
// it may call. With a routing table, models on the caller's own nodes that no
// alias names are listed by their own id, the id they are requested by.
//
// Models 是公开目录：客户端此刻可以请求什么。
//
// 有路由表时它列出别名，而不是其背后的真实模型 id——两者都公布，等于邀请客户端绑定到
// 某个运行时模型，而那正是别名存在所要防止的事。没有任何活节点能服务的别名会被略去：
// 一个用起来就 404 的目录条目，比一个缺失的条目更糟。
//
// 没有路由表时它列出节点声明的内容，因此从不编写路由表的部署不受影响。
// 后端显示位置排在未指定位置的模型之前；相同位置按 ID 排序。
// 两种情况下，被 ctx 上 WithModelAccess 授权排除的模型（调用方自有节点提供的除外，见
// admitModel）、被 WithNodeAccess 授权关闭的节点都会略去，使租户看到的目录恰好就是它能
// 调用的内容。有路由表时，调用方自有节点上没有别名指向的模型按原 id 列出，即请求它所用的 id。
func (s *Scheduler) Models(ctx context.Context) []ModelInfo {
	return s.modelsWith(ctx, runtime.CapabilityChat, runtime.CapabilityMessages, runtime.CapabilityImageGeneration)
}

// VideoModels lists the hosted video models ctx's caller may use now, by the
// rules Models follows. They are kept out of Models because no public
// endpoint takes them.
//
// VideoModels 列出 ctx 上的调用方此刻可用的托管视频模型，规则与 Models 相同。它们不出现在
// Models 中，因为没有公开端点接受它们。
func (s *Scheduler) VideoModels(ctx context.Context) []ModelInfo {
	return s.modelsWith(ctx, runtime.CapabilityVideoGeneration)
}

// modelsWith is Models for the models serving any of caps.
// modelsWith 是针对能提供 caps 中任意一项的模型的 Models。
func (s *Scheduler) modelsWith(ctx context.Context, caps ...runtime.Capability) []ModelInfo {
	routes := s.routes.Load()
	// One node view serves the whole call, so the catalogue costs one pass
	// over the node list instead of one per alias and capability probe. It is
	// also a consistent picture: every alias is judged against the same fleet.
	//
	// 整个调用共用一份节点视图，目录因此只遍历一遍节点列表，而不是每个别名、每次能力
	// 探测各一遍。它也是一致的：所有别名都针对同一份机群状态做判断。
	view := s.acquireView()
	defer releaseView(view)
	if routes.Len() > 0 {
		var out []ModelInfo
		aliases := make(map[string]bool)
		for _, alias := range routes.Models() {
			aliases[alias] = true
			actx, admitted := admitModel(ctx, alias)
			if !admitted {
				continue
			}
			if slices.ContainsFunc(caps, func(c runtime.Capability) bool { return s.hasCandidate(actx, routes, alias, c, view) }) {
				out = append(out, ModelInfo{ID: alias})
			}
		}
		// A model on the caller's own node is requested by its own id when
		// no alias names it, so it is listed the same way.
		// 调用方自有节点上的模型在没有别名指向它时按原 id 请求，因此也按原 id 列出。
		for _, info := range s.advertisedModels(ctx, true, view, caps) {
			if !aliases[info.ID] {
				out = append(out, info)
			}
		}
		return out
	}
	return s.advertisedModels(ctx, false, view, caps)
}

// hasCandidate reports whether candidatesOn would return at least one
// candidate for model with cap, judged against view. It walks the same nodes
// through the same filters and breaker checks as candidatesOn does, but skips
// ordering and building the candidate list nobody reads.
//
// hasCandidate 报告针对 view 判断时，candidatesOn 是否至少会为带 cap 的 model 返回一个
// 候选。它经由与 candidatesOn 相同的过滤与熔断检查遍历同样的节点，只是略去了排序，以及
// 构造一份没人会读的候选列表。
func (s *Scheduler) hasCandidate(ctx context.Context, routes *routing.Table, model string, cap runtime.Capability, view *nodeView) bool {
	targets, routed := routes.Resolve(model)
	if !routed {
		targets = []routing.Target{{RuntimeModel: model}}
	}
	view.ownAccount = false
	any, own := false, false
	for _, target := range targets {
		for _, f := range s.collect(ctx, view, target, modelEligible(target, cap)) {
			any = true
			own = own || callerOwns(ctx, f.NodeID)
		}
	}
	if view.ownAccount {
		return own
	}
	return any
}

// advertisedModels lists the models live nodes advertise with any of caps,
// deduplicated by id and sorted by modelInfoLess. view is the node
// view it judges against. A node ctx's
// WithNodeAccess policy closes is skipped. A model the WithModelAccess policy
// excludes is kept only from the caller's own nodes; ownOnly keeps nothing
// else.
//
// advertisedModels 列出活节点以 caps 中任意一项声明的模型，按 id 去重并按
// modelInfoLess 排序。被 ctx 上 WithNodeAccess 授权关闭的节点被跳过。被 WithModelAccess
// 授权排除的模型只从调用方自有节点保留；ownOnly 时其他一概不保留。
func (s *Scheduler) advertisedModels(ctx context.Context, ownOnly bool, view *nodeView, caps []runtime.Capability) []ModelInfo {
	_, hasTenant := ctx.Value(nodeAccessKey{}).(nodeAccess)
	own := context.WithValue(ctx, ownNodesOnlyKey{}, true)
	seen := make(map[string]ModelInfo)
	for i := range view.nodes {
		node := &view.nodes[i]
		if !node.Live || node.Draining || node.Maintenance || !nodeAllowed(ctx, node.NodeID) {
			continue
		}
		owned := hasTenant && nodeAllowed(own, node.NodeID)
		if ownOnly && !owned {
			continue
		}
		for r := range node.Runtimes {
			snap := &node.Runtimes[r]
			if !s.runtimeAllowed(ctx, node.NodeID, snap.Descriptor.ID, snap.Descriptor.Kind) {
				continue
			}
			if !runtimeHealthy(snap.State) {
				continue
			}
			for _, m := range snap.Discovery.Models {
				if !owned && !modelAllowed(ctx, m.ID) {
					continue
				}
				if !slices.ContainsFunc(caps, func(c runtime.Capability) bool { return modelServes(snap.Discovery.Capabilities, m.Capabilities, c) }) {
					continue
				}
				info := ModelInfo{ID: m.ID, DisplayName: m.DisplayName, DisplayOrder: m.DisplayOrder}
				if prior, ok := seen[m.ID]; !ok || modelInfoLess(info, prior) {
					seen[m.ID] = info
				}
			}
		}
	}
	out := make([]ModelInfo, 0, len(seen))
	for _, info := range seen {
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return modelInfoLess(out[i], out[j]) })
	return out
}

// modelInfoLess keeps backend positions first and resolves ties deterministically.
// modelInfoLess 优先采用后端目录位置，并以确定性规则处理相同位置。
func modelInfoLess(a, b ModelInfo) bool {
	if (a.DisplayOrder == 0) != (b.DisplayOrder == 0) {
		return a.DisplayOrder != 0
	}
	if a.DisplayOrder != b.DisplayOrder {
		return a.DisplayOrder < b.DisplayOrder
	}
	if a.ID != b.ID {
		return a.ID < b.ID
	}
	if (a.DisplayName == "") != (b.DisplayName == "") {
		return a.DisplayName != ""
	}
	return a.DisplayName < b.DisplayName
}

// candidates resolves the requested model through the routing table and
// returns every (node, runtime, runtime-model) triple that can serve it, best
// first.
//
// The ordering has two levels, and the outer one is the operator's. Targets
// are tried in priority order, with weighted choice among equal priorities;
// only within one target does the load heuristic decide. That is what makes "the local Mac
// before the rented GPU" mean what it says: a stated preference that a
// momentarily idler machine cannot override.
//
// candidates 把请求的模型经路由表解析，返回每一个能服务它的 (node, runtime, 运行时
// 模型) 三元组，最优的在前。
//
// 外层按运维配置的优先级依次尝试，同优先级目标按权重选择；只有在同一个 target 内部
// 才由负载启发式决定。这正是「先用本地那台 Mac，再用租来的 GPU」名副其实的原因：一个
// 声明的偏好，不会被一台一时更空闲的机器推翻。
func (s *Scheduler) candidates(ctx context.Context, model string, cap runtime.Capability) []Candidate {
	return s.candidatesWith(ctx, s.routes.Load(), model, cap)
}

// chatCandidates is candidates for a chat request, which alone carries a
// prompt prefix for PolicyPrefixHash to pin. A session key on ctx (see
// WithSessionKey) takes precedence over the prefix: it names the conversation
// outright instead of inferring it. The fingerprint is only computed when
// PolicyPrefixHash is active and no session key is present, so the other
// policies pay nothing for it.
//
// chatCandidates 是聊天请求版的 candidates：只有聊天请求携带可供 PolicyPrefixHash
// 固定的提示前缀。ctx 上的会话 key（见 WithSessionKey）优先于前缀：它直接点名对话，
// 而不是去推断。指纹只在 PolicyPrefixHash 生效且没有会话 key 时才计算，其他策略不为此
// 付出任何代价。
//
// The affinity is returned too, so a successful dispatch can update the
// session's pin (sessionpin.go).
//
// 亲和也一并返回，使成功的派发可以更新会话的钉选（sessionpin.go）。
func (s *Scheduler) chatCandidates(ctx context.Context, req runtime.ChatRequest, cap runtime.Capability) ([]Candidate, affinity) {
	key := s.withPin(ctx, s.sessionAffinity(ctx))
	if !key.ok && s.policy == PolicyPrefixHash {
		key = prefixAffinity(req, s.prefixBytes)
	}
	return s.candidatesKeyed(ctx, s.routes.Load(), req.Model, cap, key, rand.Float64), key
}

func (s *Scheduler) candidatesWith(ctx context.Context, routes *routing.Table, model string, cap runtime.Capability) []Candidate {
	return s.candidatesWithRandom(ctx, routes, model, cap, rand.Float64)
}

func (s *Scheduler) candidatesWithRandom(ctx context.Context, routes *routing.Table, model string, cap runtime.Capability, draw func() float64) []Candidate {
	return s.candidatesKeyed(ctx, routes, model, cap, affinity{}, draw)
}

// candidatesKeyed is the shared body of every candidates variant: key is the
// request's prefix fingerprint, empty for requests that have none.
//
// candidatesKeyed 是各 candidates 变体共用的实现：key 是请求的前缀指纹，没有前缀的
// 请求传空值。
func (s *Scheduler) candidatesKeyed(ctx context.Context, routes *routing.Table, model string, cap runtime.Capability, key affinity, draw func() float64) []Candidate {
	return s.candidatesOn(ctx, routes, model, cap, key, draw, nil)
}

// candidatesOn is candidatesKeyed against a caller-held node view, so a
// caller that resolves several models in one go (Models) walks the node list
// once. A nil view takes a fresh one for the call.
//
// When the caller's own hosted account serves model, every node that is not
// the caller's is dropped: see ownAccount.
//
// candidatesOn 是针对调用方持有的节点视图的 candidatesKeyed，使一次解析多个模型的调用方
// （Models）只需遍历一遍节点列表。view 为 nil 时为本次调用取一份新的视图。
//
// 调用方自己的托管账号能服务 model 时，不属于调用方的节点全部去掉，见 ownAccount。
func (s *Scheduler) candidatesOn(ctx context.Context, routes *routing.Table, model string, cap runtime.Capability, key affinity, draw func() float64, view *nodeView) []Candidate {
	if view == nil {
		view = s.acquireView()
		defer releaseView(view)
	}
	view.ownAccount = false
	candidates := candidatesByTarget(routes, model, draw, func(target routing.Target) []Candidate {
		return s.pick(ctx, target, cap, key, view)
	})
	if view.ownAccount {
		candidates = slices.DeleteFunc(candidates, func(c Candidate) bool { return !callerOwns(ctx, c.NodeID) })
	}
	return candidates
}

func candidatesByTarget(routes *routing.Table, model string, draw func() float64, pick func(routing.Target) []Candidate) []Candidate {
	targets, routed := routes.Resolve(model)
	if !routed {
		// An unrouted model is used exactly as the node advertises it. A
		// deployment with no routing table is the common case, not an error.
		//
		// 未配置路由的模型按节点声明的原样使用。没有路由表的部署是常态，不是错误。
		targets = []routing.Target{{RuntimeModel: model}}
	}

	groups := make([]targetCandidates, 0, len(targets))
	for _, target := range targets {
		groups = append(groups, targetCandidates{priority: target.Priority, weight: target.Weight, candidates: pick(target)})
	}
	return weightedCandidates(groups, draw)
}

// pick returns every (node, runtime) pair that can serve target with cap,
// ordered best first by the configured Policy — by default most idle
// inference slots, then fewest in-flight requests, matching README's
// "最少正在执行请求" strategy. Nodes are shuffled before that sort so requests
// do not all pile onto the same node whenever several are tied.
//
// pick 返回每一个能以 cap 服务 target 的 (node, runtime) 对，按配置的 Policy 最优的
// 在前——默认是空闲推理槽最多的优先，其次是在途请求最少的，对应 README 的「最少正在
// 执行请求」策略。排序前先打乱节点顺序，这样在多个节点打平时请求不会全堆到同一个上。
func (s *Scheduler) pick(ctx context.Context, target routing.Target, cap runtime.Capability, key affinity, view *nodeView) []Candidate {
	policy := s.policy
	if key.session {
		policy = PolicyPrefixHash
	}
	return s.pickOn(ctx, view, target, policy, key, modelEligible(target, cap))
}

// modelEligible is the eligibility test for an inference request: the runtime
// serves target's runtime model with cap.
//
// modelEligible 是推理请求的资格判定：该运行时以 cap 服务 target 的运行时模型。
func modelEligible(target routing.Target, cap runtime.Capability) func(*runtime.Snapshot) bool {
	return func(snap *runtime.Snapshot) bool {
		for i := range snap.Discovery.Models {
			m := &snap.Discovery.Models[i]
			if m.ID != target.RuntimeModel {
				continue
			}
			if cap == runtime.CapabilityMessagesSafeguards || cap == guardedWithHeaders {
				caps := snap.Discovery.Capabilities
				if cap == guardedWithHeaders && !modelServes(caps, m.Capabilities, runtime.CapabilityMessagesProtocolHeaders) {
					continue
				}
				// Older Claude subscriptions advertise safeguards through Messages.
				_, declared := caps[runtime.CapabilityMessagesSafeguards]
				_, modelDeclared := m.Capabilities[runtime.CapabilityMessagesSafeguards]
				if snap.Descriptor.Kind == runtime.KindClaude && !declared && !modelDeclared {
					return modelServes(caps, m.Capabilities, runtime.CapabilityMessages)
				}
				return modelServes(caps, m.Capabilities, runtime.CapabilityMessagesSafeguards)
			}
			if modelServes(snap.Discovery.Capabilities, m.Capabilities, cap) {
				return true
			}
		}
		return false
	}
}

// modelServes reports whether a model with modelCaps on a runtime with
// runtimeCaps supports cap: runtime.Intersect(runtimeCaps, modelCaps).
// Require(cap) == nil, computed for the one capability asked about. Intersect
// builds a map of every capability, which this per-node, per-model test ran
// on each request; the answer for one capability needs none of it.
//
// modelServes 报告运行时能力为 runtimeCaps 的运行时上、能力为 modelCaps 的模型是否支持
// cap：等价于 runtime.Intersect(runtimeCaps, modelCaps).Require(cap) == nil，只针对被问
// 到的那一个能力计算。Intersect 会为所有能力构造一个 map，而这个按节点、按模型的判断每个
// 请求都要跑一遍；一个能力的答案用不着其中任何东西。
func modelServes(runtimeCaps, modelCaps runtime.CapabilitySet, cap runtime.Capability) bool {
	if modelEv, ok := modelCaps[cap]; ok {
		if runtimeEv, ok := runtimeCaps[cap]; ok && runtimeEv.Level == runtime.SupportUnsupported {
			return false
		}
		return modelEv.Level == runtime.SupportSupported
	}
	runtimeEv, ok := runtimeCaps[cap]
	return ok && runtimeEv.Level == runtime.SupportSupported
}

// nodeView is a reusable buffer of the scheduler's node view. pickBy borrows
// one per call; Models holds one across all its probes. A holder may reorder
// nodes freely — selection shuffles them — but must not retain the view after
// releaseView.
//
// nodeView 是调度器节点视图的可复用缓冲。pickBy 每次调用借用一个；Models 在其全部探测
// 期间持有一个。持有者可以随意重排 nodes——选择流程会打乱它们——但在 releaseView 之后
// 不得继续持有该视图。
type nodeView struct {
	nodes []tunnelserver.SchedNode
	// found is the scratch buffer pickOn collects scored candidates into. It
	// is kept with the view so a selection does not regrow a few hundred
	// entries from empty on every request.
	//
	// found 是 pickOn 收集带评分候选所用的暂存缓冲。它随视图保留，这样每个请求的选择过程
	// 就不必从零开始反复扩容出几百个条目。
	found []scored
	// ownAccount is set by collect when the caller's own hosted account
	// serves the model asked about, and cleared by whoever starts a selection.
	//
	// ownAccount 由 collect 在调用方自己的托管账号能服务所问模型时置位，由发起一次选择的
	// 一方清除。
	ownAccount bool
}

var nodeViewPool = sync.Pool{New: func() any { return new(nodeView) }}

// acquireView returns a node view of the nodes connected right now.
// acquireView 返回此刻已连接节点的节点视图。
func (s *Scheduler) acquireView() *nodeView {
	v := nodeViewPool.Get().(*nodeView)
	v.nodes = s.server.AppendSchedNodes(v.nodes[:0])
	return v
}

// releaseView returns v to the pool, dropping its references so a pooled
// buffer does not keep a departed node's inventory alive.
//
// releaseView 把 v 还给池，并清除其中的引用，使池中的缓冲不会让已离开节点的清单一直
// 存活。
func releaseView(v *nodeView) {
	clear(v.nodes)
	v.nodes = v.nodes[:0]
	clear(v.found)
	v.found = v.found[:0]
	nodeViewPool.Put(v)
}

// pickBy is the shared selection walk: node health, the target's node
// selector, ctx's WithNodeAccess policy, the caller's own eligibility test,
// and the circuit breaker, then the ordering policy names (see
// orderCandidates).
//
// What "eligible" means is the caller's to define — a model plus a capability
// for inference, a runtime-level capability for workflows — so that the two
// share one health filter, one breaker check and one ranking rather than
// growing two copies that drift.
//
// pickBy 是共用的选择流程：节点健康、target 的节点选择器、ctx 上的 WithNodeAccess
// 授权、调用方自己的资格判定、熔断器，然后按 policy 指定的方式排序（见
// orderCandidates）。
//
// 「有资格」的含义由调用方定义——推理是模型加能力，工作流是 runtime 层的能力——这样
// 两者共用同一套健康过滤、同一次熔断检查与同一套排序，而不是长出两份会各自漂移的拷贝。
func (s *Scheduler) pickBy(ctx context.Context, target routing.Target, policy Policy, key affinity, eligible func(*runtime.Snapshot) bool) []Candidate {
	return s.pickOn(ctx, nil, target, policy, key, eligible)
}

// pickOn is pickBy against a caller-held node view; a nil view takes a fresh
// one for this call. Node state is read once, when the view is built: idle
// slots, in-flight count, liveness and the drain and maintenance flags are as
// current as that moment, exactly as fresh as the Nodes() call this replaces
// made them, and the inventory is whatever each node last published.
//
// pickOn 是针对调用方持有的节点视图的 pickBy；view 为 nil 时为本次调用取一份新的。节点
// 状态在构造视图时读取一次：空闲槽、在途数、存活以及 draining 与 maintenance 标志与那一
// 刻一样新，和它所取代的 Nodes() 调用所给出的新鲜度完全一致；清单则是各节点最近一次
// 发布的内容。
func (s *Scheduler) pickOn(ctx context.Context, view *nodeView, target routing.Target, policy Policy, key affinity, eligible func(*runtime.Snapshot) bool) []Candidate {
	if view == nil {
		view = s.acquireView()
		defer releaseView(view)
	}
	nodes := view.nodes
	rand.Shuffle(len(nodes), func(i, j int) { nodes[i], nodes[j] = nodes[j], nodes[i] })

	found := s.collect(ctx, view, target, eligible)
	orderCandidates(found, policy, key, s.intn)
	if len(found) > 0 && found[0].quotaKnown {
		s.metrics.QuotaFirstChoice(found[0].quotaRank())
	}

	candidates := make([]Candidate, len(found))
	for i, f := range found {
		candidates[i] = f.Candidate
	}
	return candidates
}

// collect walks view's nodes in their current order and returns every
// (node, runtime) pair that passes the filters pickBy documents, unordered.
// The result lives in view's scratch buffer and is valid only until the next
// collect on the same view.
//
// collect 按当前顺序遍历 view 中的节点，返回通过 pickBy 所述各项过滤的每一个
// (node, runtime) 对，未排序。结果位于 view 的暂存缓冲中，仅在同一视图上下一次 collect
// 之前有效。
func (s *Scheduler) collect(ctx context.Context, view *nodeView, target routing.Target, eligible func(*runtime.Snapshot) bool) []scored {
	nodes := view.nodes
	now := s.clock.Now()

	found := view.found[:0]
	for i := range nodes {
		node := &nodes[i]
		if !node.Live || node.Draining || node.Maintenance {
			continue
		}
		// The node selector is checked before anything else about the node:
		// a target that does not apply here should not consume a breaker
		// lookup or a capability walk.
		//
		// 节点选择器先于关于该节点的任何其他判断：一个在此不适用的 target，不该消耗
		// 一次熔断查询或一次能力遍历。
		if !target.MatchesNode(node.Labels) {
			continue
		}
		// A node dedicated to another tenant is skipped at the same point,
		// but as a separate check: the selector reads labels the Agent
		// declared, while this reads the control plane's binding by node id,
		// and the two must never stand in for each other.
		//
		// 专属于其他租户的节点在同一时机被跳过，但作为一次独立检查：选择器读的是
		// Agent 自己声明的标签，这里读的是控制面按节点 id 建立的绑定，两者绝不能互相
		// 替代。
		if !nodeAllowed(ctx, node.NodeID) {
			continue
		}
		// STATUS.md's P2 admission-threshold filtering: a node whose
		// declared GPU memory total cannot meet the target's requirement is
		// excluded before either runtime on it is even looked at, the same
		// way the node selector is. Checked once per node, not per runtime,
		// because NodeResources describes the machine, not any one runtime
		// instance on it.
		//
		// STATUS.md P2 的准入门槛过滤：一个声明的 GPU 显存总量达不到 target 要求的
		// 节点，在其上任何一个 runtime 被看到之前就被排除，与节点选择器同一时机。
		// 按节点而非按 runtime 检查一次，因为 NodeResources 描述的是这台机器，不是
		// 它上面的某一个 runtime 实例。
		if !nodeHasCapacity(node, target.MinGPUMemoryBytes) {
			continue
		}
		idle := node.IdleInference
		for r := range node.Runtimes {
			snap := &node.Runtimes[r]
			if !s.runtimeAllowed(ctx, node.NodeID, snap.Descriptor.ID, snap.Descriptor.Kind) {
				continue
			}
			if !runtimeHealthy(snap.State) {
				continue
			}
			if snap.Descriptor.Kind == runtime.KindClaude && claudeRestricted(node.CLIUsage, snap.Descriptor.ID) {
				continue
			}
			if !eligible(snap) {
				continue
			}
			// Before the breaker on purpose: an own account that keeps failing
			// must answer with its failure, not move to one the platform bills.
			// 有意放在熔断之前：自有账号连续失败时应如实返回失败，而不是转去平台收费的账号。
			if ownAccount(ctx, node.NodeID, snap.Descriptor.Kind) {
				view.ownAccount = true
			}
			candidate := Candidate{NodeID: node.NodeID, RuntimeID: snap.Descriptor.ID, Kind: snap.Descriptor.Kind, Model: target.RuntimeModel}
			if !s.breakers.eligible(candidate, now) {
				continue
			}
			quota := accountQuota(node.CLIUsage, node.CLIUsageAt, snap.Descriptor.ID, snap.Descriptor.Kind, target.RuntimeModel, s.quota, now)
			if quota.known {
				s.breakers.applyQuota(candidate, quota, now)
			}
			var pressure uint8
			if l, ok := node.CLISessions[candidate.RuntimeID]; ok && candidate.Kind == runtime.KindClaude && l.Available == 0 {
				pressure = 2
				if l.Reclaimable > 0 {
					pressure = 1
				}
			}
			found = append(found, scored{
				sessionPressure: pressure,
				Candidate:       candidate,
				idle:            idle,
				queued:          snap.Health.QueueRunning + snap.Health.QueuePending,
				inflight:        node.InflightRequests,
				pressure:        node.Pressure,
				quota:           quota.tier,
				used:            quota.usedPercent(),
				quotaKnown:      quota.known,
				rttBand:         rttBandOf(node.RTT),
			})
		}
	}

	// Keep the (possibly regrown) buffer with the view for the next selection;
	// releaseView clears what it holds.
	// 把（可能已扩容的）缓冲留在视图里供下次选择使用；其中的内容由 releaseView 清除。
	view.found = found
	return found
}

// nodeHasCapacity reports whether node's declared GPU memory total meets
// minBytes. minBytes <= 0 means the target set no requirement, which always
// passes. A node that has not reported hardware, or reported zero GPU
// memory, also always passes: an undeclared capacity is not evidence of
// insufficient capacity — see modelroute.Target.MinGPUMemoryBytes's doc
// comment for why this default-open behavior is deliberate.
//
// nodeHasCapacity 报告 node 声明的 GPU 显存总量是否达到 minBytes。minBytes <= 0
// 表示 target 未设置要求，永远通过。一个尚未上报硬件、或上报零 GPU 显存的节点同样
// 永远通过：未声明的容量不是容量不足的证据——这个默认放行的行为为何是刻意的，见
// modelroute.Target.MinGPUMemoryBytes 的文档注释。
func nodeHasCapacity(node *tunnelserver.SchedNode, minBytes int64) bool {
	if minBytes <= 0 || node.Resources == nil || node.Resources.GpuMemoryBytes <= 0 {
		return true
	}
	return node.Resources.GpuMemoryBytes >= minBytes
}

// Keep the display ID stable across every chunk, including older Agents.
type publicChatStream struct {
	runtime.Stream[runtime.ChatEvent]
	model string
}

func (s *publicChatStream) Recv() (runtime.ChatEvent, error) {
	event, err := s.Stream.Recv()
	if err == nil {
		event.Model = s.model
	}
	return event, err
}

// withModel returns req rewritten to the runtime model a candidate serves.
// The caller's request is never mutated: one request may be tried against
// several candidates, and each has to see its own model id.
//
// withModel 返回被改写为某候选所服务的运行时模型的 req。调用方的请求从不被修改：一个
// 请求可能被投向多个候选，而每个候选都必须看到属于它自己的模型 id。
func withModel(req runtime.ChatRequest, c Candidate) runtime.ChatRequest {
	model := c.Model
	if model == "" || model == req.Model {
		return req
	}
	out := req
	if c.Kind == runtime.KindClaudeCodeAgent {
		out.PublicModel = req.Model
	}
	out.Model = model
	return out
}

// withEmbedModel is withModel for embedding requests.
//
// withEmbedModel 是嵌入请求版的 withModel。
func withEmbedModel(req runtime.EmbeddingRequest, model string) runtime.EmbeddingRequest {
	if model == "" || model == req.Model {
		return req
	}
	out := req
	out.Model = model
	return out
}

// withRerankModel is withModel for rerank requests.
//
// withRerankModel 是 rerank 请求版的 withModel。
func withRerankModel(req runtime.RerankRequest, model string) runtime.RerankRequest {
	if model == "" || model == req.Model {
		return req
	}
	out := req
	out.Model = model
	return out
}

// runtimeHealthy reports whether a runtime instance in state should still be
// offered as a candidate. Manager's health probe (common/runtime) already
// decided this — a Gateway inventing a second opinion from the same signal
// would just be a slower, staler copy of it — so this is a straight read of
// the state Agent reported, not a new judgment. registering and unknown stay
// eligible: an instance that has not finished its first probe yet is not the
// same thing as one a probe has already condemned.
func runtimeHealthy(state runtime.State) bool {
	return state != runtime.StateUnhealthy && state != runtime.StateClosed
}

// errorCode returns the runtime error code err carries, if any.
//
// errorCode 返回 err 携带的 runtime 错误码（如果有）。
func errorCode(err error) (runtime.ErrorCode, bool) {
	var rtErr *runtime.RuntimeError
	if errors.As(err, &rtErr) {
		return rtErr.Code, true
	}
	return "", false
}

// retryable reports whether err is a *runtime.RuntimeError marked
// Retryable. Any other error — including io.EOF, which callers handle
// separately — is not.
func retryable(err error) bool {
	var rtErr *runtime.RuntimeError
	if errors.As(err, &rtErr) {
		return rtErr.Retryable
	}
	return false
}

// Only backends without a CLI delivery constraint may fail over once on a lost slot.
type lostSlot struct{ used bool }

func (l *lostSlot) failover(ctx context.Context, kind runtime.Kind, err error) bool {
	if kind == runtime.KindClaude || runtime.IsManagedCLI(kind) || l.used || ctx.Err() != nil || !errors.Is(err, tunnelserver.ErrSlotClosed) {
		return false
	}
	l.used = true
	return true
}

// prefetchStream replays an already-received first event before delegating
// to the underlying Stream, so ChatStream and MessagesStart can peek at the
// first event to decide whether to retry without losing it.
//
// prefetchStream 先重放已收到的首个事件，再交给底层 Stream，使 ChatStream 与
// MessagesStart 能先看首个事件来决定是否重试，又不丢失该事件。
type prefetchStream[T any] struct {
	first      T
	hasFirst   bool
	eof        bool
	underlying runtime.Stream[T]
}

func (p *prefetchStream[T]) Recv() (T, error) {
	if p.hasFirst {
		p.hasFirst = false
		return p.first, nil
	}
	if p.eof {
		var zero T
		return zero, io.EOF
	}
	return p.underlying.Recv()
}

func (p *prefetchStream[T]) Committed() bool {
	if p.underlying == nil {
		return false
	}
	return p.underlying.Committed()
}

func (p *prefetchStream[T]) Close() error {
	if p.underlying == nil {
		return nil
	}
	return p.underlying.Close()
}

// A missing first event does not establish non-delivery. Do not trust an
// older Agent's Retryable flag after a CLI or plugin could have started inference.
func allowRetry(c Candidate, err error, fallback bool) bool {
	if !runtime.IsManagedCLI(c.Kind) && c.Kind != runtime.KindClaudeVSCode {
		return fallback
	}
	if busyError(err) {
		return true
	}
	var re *runtime.RuntimeError
	if errors.As(err, &re) && (re.Code == runtime.ErrorRateLimited || re.StatusCode == 503 || re.StatusCode == 529 || re.Code == runtime.ErrorUnauthorized) {
		return false
	}
	return errors.Is(err, runtime.ErrNotDelivered)
}

// Bind the failure to the selected adapter, including errors from older agents
// that lack a kind. Never expose CLI text, raw bodies or arbitrary operations.
func dispatchFailure(c Candidate, err error) error {
	if err == nil || err == io.EOF || !runtime.IsManagedCLI(c.Kind) {
		return err
	}
	e := &runtime.RuntimeError{Kind: c.Kind, RuntimeID: c.RuntimeID, Operation: "dispatch", Code: runtime.ErrorUpstream, Cause: err, Message: "CLI request failed"}
	var re *runtime.RuntimeError
	if errors.As(err, &re) {
		switch re.Code {
		case runtime.ErrorInvalidConfig, runtime.ErrorConnection, runtime.ErrorUnauthorized, runtime.ErrorCapability, runtime.ErrorRateLimited, runtime.ErrorTimeout, runtime.ErrorUpstream, runtime.ErrorProtocol, runtime.ErrorResponseTooLarge, runtime.ErrorClosed, runtime.ErrorBackpressure:
			e.Code = re.Code
		}
		e.StatusCode = re.StatusCode
		switch re.StatusCode {
		case 429:
			if re.Code != runtime.ErrorBackpressure {
				e.Code = runtime.ErrorRateLimited
			}
		case 401, 403:
			e.Code = runtime.ErrorUnauthorized
		case 503, 529:
			e.Code = runtime.ErrorUpstream
		case 504:
			e.Code = runtime.ErrorTimeout
		}
		if e.Code == runtime.ErrorRateLimited {
			e.RetryAfter = re.RetryAfter
		}
		switch re.Message {
		case runtime.CLITemporaryLimit, runtime.CLIResetLimit, string(runtime.QuotaReset), string(runtime.QuotaSpent), string(runtime.QuotaBackoff):
			e.Message = re.Message
		}
		// Old Codex Agents marked serverOverloaded as local backpressure.
		if e.Code == runtime.ErrorBackpressure && c.Kind == runtime.KindCodex && strings.HasPrefix(re.Message, "Codex operation failed: backpressure") {
			e.Code = runtime.ErrorUpstream
			e.StatusCode = 503
		}
	} else if errors.Is(err, context.DeadlineExceeded) {
		e.Code = runtime.ErrorTimeout
	}
	e.Retryable = allowRetry(c, e, false)
	return e
}
