package scheduler

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"io"
	"math/rand"
	"slices"

	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
	"AIServeWeave/service/aiServeWeaveGateway/routing"
)

// ErrClaudeCacheBodyTooLarge means applying the cache policy prevents dispatch to Claude.
// ErrClaudeCacheBodyTooLarge 表示应用缓存策略后请求体过大，无法派发给 Claude。
var ErrClaudeCacheBodyTooLarge = errors.New("scheduler: Messages body exceeds the size limit with the configured Claude prompt cache")

// ErrClaudeAPIRequired applies only if an otherwise authorized subscription
// was excluded and no other route for this request was advertised.
var ErrClaudeAPIRequired = errors.New("scheduler: Claude API route required")

type withoutClaudeSubscriptionKey struct{}

// WithoutClaudeSubscription excludes subscription inference for this request
// across capability selection, queue retries and pinned tool continuations.
func WithoutClaudeSubscription(ctx context.Context) context.Context {
	return context.WithValue(ctx, withoutClaudeSubscriptionKey{}, true)
}

func excludedSubscription(ctx context.Context, kind runtime.Kind) bool {
	return kind == runtime.KindClaude && ctx.Value(withoutClaudeSubscriptionKey{}) != nil
}

// CountMessagesTokens routes only to a counter advertised by the selected model.
func (s *Scheduler) CountMessagesTokens(ctx context.Context, req runtime.MessagesRequest) (runtime.MessagesTokenCount, error) {
	ctx, admitted := admitModel(ctx, req.Model)
	if !admitted {
		return runtime.MessagesTokenCount{}, ErrModelNotAllowed
	}
	const capability = runtime.CapabilityMessagesTokenCount
	candidates := s.candidates(ctx, req.Model, capability)
	s.metrics.Selection(capability, len(candidates))
	if len(candidates) == 0 {
		return runtime.MessagesTokenCount{}, s.noCandidatesFor(ctx, req.Model, capability)
	}
	var lastErr error
	for _, c := range candidates {
		if !s.candidateAllowed(ctx, c) {
			lastErr = ErrNodeNotAllowed
			continue
		}
		target := req
		target.Model = c.Model
		if c.Kind == runtime.KindClaude {
			var err error
			target, err = target.ForClaudeCLI()
			if err != nil {
				return runtime.MessagesTokenCount{}, err
			}
		}
		result, err := s.server.Runtime(c.NodeID, c.RuntimeID).CountMessagesTokens(ctx, target)
		s.metrics.Dispatch(c, err)
		s.logDispatchDecision(ctx, "messages_count_tokens", c, err)
		if err == nil {
			return result, nil
		}
		lastErr = err
		if ctx.Err() != nil || !retryable(err) {
			break
		}
		s.metrics.Retry(capability)
	}
	return runtime.MessagesTokenCount{}, lastErr
}

// MessagesCandidates returns only nodes supporting native Anthropic Messages,
// limited to the caller's own nodes when admitModel says so.
// MessagesCandidates 仅返回支持原生 Anthropic Messages 的节点；admitModel 要求时只返回
// 调用方的自有节点。
func (s *Scheduler) MessagesCandidates(ctx context.Context, model string) []Candidate {
	ctx, _ = admitModel(ctx, model)
	return s.candidates(ctx, model, runtime.CapabilityMessages)
}

// MessagesNativeCandidates is MessagesCandidates narrowed to runtimes that
// accept an unchanged document (runtime.CapabilityMessagesNative). A fleet
// still mid-upgrade reports none for a model whose only nodes are older, and
// the caller keeps those on the compatibility bridge.
//
// MessagesNativeCandidates 是只保留可接受原样文档的运行时（runtime.CapabilityMessagesNative）
// 的 MessagesCandidates。升级未完成时，只有旧节点的模型返回空，调用方让它们继续走兼容桥接。
func (s *Scheduler) MessagesNativeCandidates(ctx context.Context, model string) []Candidate {
	ctx, _ = admitModel(ctx, model)
	return s.candidates(ctx, model, runtime.CapabilityMessagesNative)
}

// HasAntigravityChat reports whether a caller can currently reach an
// Antigravity streaming runtime through this model's route.
// HasAntigravityChat 报告调用方能否通过此模型的路由访问 Antigravity 流式运行时。
func (s *Scheduler) HasAntigravityChat(ctx context.Context, model string) bool {
	ctx, admitted := admitModel(ctx, model)
	return admitted && slices.ContainsFunc(s.candidates(ctx, model, runtime.CapabilityChatStream), isAntigravityCandidate)
}

func isAntigravityCandidate(candidate Candidate) bool {
	return candidate.Kind == runtime.KindAntigravity
}

// messagesCapability is the capability a Messages request needs of its node.
// messagesCapability 是一次 Messages 请求要求节点具备的能力。
func messagesCapability(req runtime.MessagesRequest) runtime.Capability {
	if len(req.Headers) > 0 {
		return runtime.CapabilityMessagesProtocolHeaders
	}
	if req.Native {
		return runtime.CapabilityMessagesNative
	}
	return runtime.CapabilityMessages
}

type ambiguousMessagesKey struct{}

// ErrAmbiguousMessagesDocument identifies a rejection before any rewritten JSON is inspected.
var ErrAmbiguousMessagesDocument = errors.New("invalid Claude Messages document")

// WithMessagesJSONValidation records only whether the original document was
// ambiguous. Model suffix and cache rewrites can otherwise collapse duplicate
// keys before the selected Claude runtime applies its privacy checks.
// WithMessagesJSONValidation 仅记录原始文档是否有歧义，避免后缀或缓存改写
// 合并重复键，导致 Claude 派发前无法检测。上下文中不保留原始请求体。
func WithMessagesJSONValidation(ctx context.Context, original json.RawMessage) context.Context {
	if jsontext.Value(original).IsValid() {
		return ctx
	}
	return context.WithValue(ctx, ambiguousMessagesKey{}, true)
}

// Messages dispatches once to the selected node. Tool continuations use it
// because they must return to the node holding their CLI; a new session
// starts through MessagesStart instead.
//
// Messages 仅向所选节点分派一次。工具续接使用它，因为续接必须回到持有其 CLI 的节点；
// 新会话改走 MessagesStart。
func (s *Scheduler) Messages(ctx context.Context, c Candidate, req runtime.MessagesRequest) (runtime.Stream[runtime.MessagesEvent], error) {
	ctx, admitted := admitModel(ctx, req.Model)
	if !admitted {
		return nil, ErrModelNotAllowed
	}
	if !s.candidateAllowed(ctx, c) {
		return nil, ErrNodeNotAllowed
	}
	if excludedSubscription(ctx, c.Kind) {
		return nil, ErrClaudeAPIRequired
	}
	// A continuation can bypass candidate selection via its pinned runtime.
	// 续接可以绑定旧运行时，绕过候选筛选。
	if node, ok := s.server.SchedNode(c.NodeID); ok {
		// An older stored candidate can lack Kind. Check the current inventory
		// before resuming a pinned tool round on a reused runtime ID.
		if ctx.Value(withoutClaudeSubscriptionKey{}) != nil {
			for i := range node.Runtimes {
				desc := node.Runtimes[i].Descriptor
				if desc.ID == c.RuntimeID && desc.Kind == runtime.KindClaude {
					return nil, ErrClaudeAPIRequired
				}
			}
		}
		if claudeRestricted(node.CLIUsage, c.RuntimeID) {
			return nil, ErrModelUnavailable
		}
	}
	if c.Kind == runtime.KindClaude {
		if ctx.Value(ambiguousMessagesKey{}) != nil {
			return nil, &runtime.RuntimeError{Code: runtime.ErrorCapability, Message: ErrAmbiguousMessagesDocument.Error(), Cause: ErrAmbiguousMessagesDocument}
		}
		var err error
		req, err = req.ForClaudeCLI()
		if err != nil {
			return nil, err
		}
	}
	req.Model = c.Model
	return s.server.Runtime(c.NodeID, c.RuntimeID).Messages(ctx, req)
}

// MessagesContinue dispatches a tool continuation to c, the node holding its
// CLI, and waits for the first event before returning, the way MessagesStart
// does. The outcome is recorded against c, so a continuation that finds its
// account spent sets c aside exactly as a new session would, and the caller
// can resume the round elsewhere through MessagesStart without landing on c
// again. A failure before the first event delivered nothing to the client.
//
// MessagesContinue 把工具续接派发给持有其 CLI 的节点 c，并像 MessagesStart 一样等到首个
// 事件再返回。结果记在 c 上，因此发现账户已用完的续接与新会话一样把 c 搁置，调用方随后
// 可以经 MessagesStart 在别处恢复该回合，而不会再落到 c 上。首个事件之前的失败没有向
// 客户端交付任何内容。
//
// A continuation whose account is already cooling down — another session found
// it spent — is not sent at all: it gets the rate_limited answer the account
// would give, without spending a real request to learn it again.
//
// 账户已在冷却中（另一个会话已发现它用完）的续接根本不会被发送：它直接得到该账户本会
// 给出的 rate_limited 答复，而不必再花一次真实请求重新得知。
func (s *Scheduler) MessagesContinue(ctx context.Context, c Candidate, req runtime.MessagesRequest) (runtime.Stream[runtime.MessagesEvent], error) {
	var cooled cooledCandidates
	if !excludedSubscription(ctx, c.Kind) && s.skipCooling(c, &cooled) {
		return nil, cooled.earliest
	}
	stream, err := s.Messages(ctx, c, req)
	if errors.Is(err, ErrModelNotAllowed) || errors.Is(err, ErrNodeNotAllowed) || errors.Is(err, ErrClaudeAPIRequired) {
		return nil, err
	}
	if err == nil {
		var first runtime.MessagesEvent
		first, err = stream.Recv()
		if err == nil || err == io.EOF {
			s.record(c, nil)
			s.metrics.Dispatch(c, nil)
			s.logDispatchDecision(ctx, "messages_continue", c, nil)
			return &prefetchStream[runtime.MessagesEvent]{first: first, hasFirst: err == nil, eof: err == io.EOF,
				underlying: s.trackMessagesQuota(c, stream)}, nil
		}
		stream.Close()
	}
	s.record(c, err)
	s.metrics.Dispatch(c, err)
	s.logDispatchDecision(ctx, "messages_continue", c, err)
	return nil, err
}

// MessagesStart opens a new native Messages session on the best candidate.
// Until the first event arrives no client has seen the session, so a node
// that is full, closing or unreachable hands the request to the next
// candidate; once an event arrives the stream belongs to the caller, the same
// Committed rule ChatStream follows. Candidates rank by tunnel slots,
// which cannot see an Agent's CLI session limit, so this fallback is what
// keeps one full node from turning into a 429 while another sits idle. A
// lost tunnel permits one failover except for subscription Claude (see lostSlot). When
// every candidate is full and Config.ChatQueue is set, it waits
// for one to free up (see WaitQueue) before answering.
//
// MessagesStart 在最佳候选上开启一个新的原生 Messages 会话。首个事件到达之前，
// 没有客户端见过这个会话，因此节点已满、正在关闭或不可达时，请求交给下一个候选；
// 一旦有事件到达，流就归调用方所有，与 ChatStream 遵循的 Committed 规则相同。候选
// 按隧道槽位排序，看不到 Agent 的 CLI 会话上限，正是这层换节点避免了一个节点已满、
// 另一个节点空闲时仍返回 429。订阅 Claude 的在途请求断线不再派发，其他候选可因断线换一次节点。所有候选都已满且设置了 Config.ChatQueue 时，它会等待
// 某个候选空出来（见 WaitQueue）再作答。
func (s *Scheduler) MessagesStart(ctx context.Context, req runtime.MessagesRequest) (runtime.Stream[runtime.MessagesEvent], Candidate, error) {
	return s.MessagesStartWithAntigravity(ctx, req, nil, nil)
}

// AntigravityChat carries the compatible form of a Messages request and the
// front door's conversion of a Chat response stream back to Messages.
// AntigravityChat 保存 Messages 请求的兼容形式，以及前门将 Chat 输出转换回 Messages 的方法。
type AntigravityChat struct {
	Request runtime.ChatRequest
	Wrap    func(runtime.Stream[runtime.ChatEvent]) runtime.Stream[runtime.MessagesEvent]
}

// MessagesStartWithAntigravity lets a compatible request share the routing and
// pre-output retry loop across Claude Code and Antigravity. A nil alternative
// preserves the Messages-only path. claudeJSON, when set, replaces the
// original body only on a Claude Code candidate.
// MessagesStartWithAntigravity 为兼容请求在 Claude Code 与 Antigravity 之间复用路由及首事件前的重试。
// chat 为 nil 时只使用 Messages 路径。claudeJSON 非空时仅在 Claude Code 候选上替换原始请求体。
func (s *Scheduler) MessagesStartWithAntigravity(ctx context.Context, req runtime.MessagesRequest, chat *AntigravityChat, claudeJSON json.RawMessage) (runtime.Stream[runtime.MessagesEvent], Candidate, error) {
	ctx, admitted := admitModel(ctx, req.Model)
	if !admitted {
		return nil, Candidate{}, ErrModelNotAllowed
	}
	stream, c, err, busy := s.attemptMessagesStart(ctx, req, chat, claudeJSON)
	if err == nil || !busy || s.chatQueue == nil {
		return stream, c, err
	}
	err = s.chatQueue.Wait(ctx, req.Model, err, func() (error, bool) {
		var err error
		stream, c, err, busy = s.attemptMessagesStart(ctx, req, chat, claudeJSON)
		return err, busy
	})
	if err != nil {
		return nil, c, err
	}
	return stream, c, nil
}

// attemptMessagesStart runs one pass over the current candidates. busy
// reports whether every candidate it tried was full, the only failure
// MessagesStart waits on.
//
// attemptMessagesStart 对当前候选跑一轮。busy 报告它尝试过的每个候选是否都已满，这是
// MessagesStart 唯一会等待的失败。
func (s *Scheduler) attemptMessagesStart(ctx context.Context, req runtime.MessagesRequest, chat *AntigravityChat, claudeJSON json.RawMessage) (runtime.Stream[runtime.MessagesEvent], Candidate, error, bool) {
	capability := messagesCapability(req)
	key := s.withPin(ctx, s.sessionAffinity(ctx))
	candidates := s.messagesStartCandidates(ctx, req.Model, capability, key, chat)
	s.metrics.Selection(capability, len(candidates))
	if len(candidates) == 0 {
		return nil, Candidate{}, s.noCandidatesFor(ctx, req.Model, capability), false
	}
	var lastErr error
	var cooled cooledCandidates
	var pass busyPass
	var lost lostSlot
	skippedOversized := false
	for _, c := range candidates {
		target := req
		if len(claudeJSON) > 0 && c.Kind == runtime.KindClaude {
			if len(claudeJSON) > tunnelwire.MaxMessagesJSONBytes {
				skippedOversized = true
				continue
			}
			target.JSON = claudeJSON
		}
		if s.skipCooling(c, &cooled) {
			continue
		}
		stream, err := s.openMessagesCandidate(ctx, c, target, chat)
		if err == nil {
			var first runtime.MessagesEvent
			first, err = stream.Recv()
			if err == nil || err == io.EOF {
				s.record(c, nil)
				s.metrics.Dispatch(c, nil)
				s.logDispatchDecision(ctx, "messages", c, nil)
				s.notePin(ctx, key, c)
				return &prefetchStream[runtime.MessagesEvent]{first: first, hasFirst: err == nil, eof: err == io.EOF,
					underlying: s.trackMessagesQuota(c, stream)}, c, nil, false
			}
			stream.Close()
		}
		s.record(c, err)
		s.metrics.Dispatch(c, err)
		s.logDispatchDecision(ctx, "messages", c, err)
		lastErr = err
		pass.record(err)
		// A failed first Recv delivered nothing, so the stream is never
		// Committed here and the session can still start elsewhere.
		// 首次 Recv 失败意味着什么都没交付，此处的流不可能已 Committed，会话仍可在别处开启。
		if !messagesStartRetryable(err) && !lost.failover(ctx, c.Kind, err) {
			return nil, c, err, false
		}
		s.metrics.Retry(capability)
	}
	if lastErr == nil && skippedOversized {
		lastErr = ErrClaudeCacheBodyTooLarge
	}
	return nil, Candidate{}, cooled.or(lastErr), pass.allBusy() && busyError(lastErr)
}

func (s *Scheduler) messagesStartCandidates(ctx context.Context, model string, cap runtime.Capability, key affinity, chat *AntigravityChat) []Candidate {
	routes := s.routes.Load()
	if chat == nil {
		return s.candidatesKeyed(ctx, routes, model, cap, key, rand.Float64)
	}
	policy := s.policy
	if key.session {
		policy = PolicyPrefixHash
	}
	candidates := candidatesByTarget(routes, model, rand.Float64, func(target routing.Target) []Candidate {
		messages := modelEligible(target, cap)
		stream := modelEligible(target, runtime.CapabilityChatStream)
		tools := modelEligible(target, runtime.CapabilityTools)
		return s.pickBy(ctx, target, policy, key, func(snap *runtime.Snapshot) bool {
			if snap.Descriptor.Kind == runtime.KindAntigravity {
				return stream(snap) && (len(chat.Request.Tools) == 0 || tools(snap))
			}
			return messages(snap)
		})
	})
	if !slices.ContainsFunc(candidates, func(c Candidate) bool { return c.Kind == runtime.KindClaude }) {
		candidates = slices.DeleteFunc(candidates, isAntigravityCandidate)
	}
	return candidates
}

func (s *Scheduler) openMessagesCandidate(ctx context.Context, c Candidate, req runtime.MessagesRequest, chat *AntigravityChat) (runtime.Stream[runtime.MessagesEvent], error) {
	if chat == nil || c.Kind != runtime.KindAntigravity {
		return s.Messages(ctx, c, req)
	}
	if !s.candidateAllowed(ctx, c) {
		return nil, ErrNodeNotAllowed
	}
	canonical := chat.Request
	canonical.Model = c.Model
	stream, err := s.server.Runtime(c.NodeID, c.RuntimeID).ChatStream(ctx, canonical)
	if err != nil {
		return nil, err
	}
	return chat.Wrap(stream), nil
}

type messagesQuotaStream struct {
	runtime.Stream[runtime.MessagesEvent]
	onRefusal func(error)
}

// trackMessagesQuota updates cooling for future requests if the account is
// reported spent after the first event. This stream itself is committed.
func (s *Scheduler) trackMessagesQuota(c Candidate, stream runtime.Stream[runtime.MessagesEvent]) runtime.Stream[runtime.MessagesEvent] {
	return &messagesQuotaStream{Stream: stream, onRefusal: func(err error) { s.record(c, err) }}
}

func (s *messagesQuotaStream) Recv() (runtime.MessagesEvent, error) {
	event, err := s.Stream.Recv()
	if _, limited := rateLimitedError(err); limited && s.onRefusal != nil {
		s.onRefusal(err)
		s.onRefusal = nil
	}
	return event, err
}

// messagesStartRetryable reports whether a failed session start may move to
// the next candidate: any Retryable error, plus the codes the Claude adapter
// sends without that flag when a node cannot take a session now —
// backpressure while its CLI sessions are all held, closed while it shuts
// down, rate_limited while its account's quota is spent. Checking codes
// rather than the flag also covers Agents built before they reported it.
//
// messagesStartRetryable 判断一次失败的会话开启能否换到下一个候选：任何 Retryable
// 错误都可以；另外还有 Claude 适配器在节点暂时无法接收会话时发出、但不带该标志的错误码
// ——CLI 会话全部占用时的 backpressure、关闭过程中的 closed，以及账户额度用完时的
// rate_limited。按错误码而不是标志判断，也覆盖了尚不上报该标志的旧版 Agent。
func messagesStartRetryable(err error) bool {
	if retryable(err) {
		return true
	}
	var rtErr *runtime.RuntimeError
	return errors.As(err, &rtErr) && (rtErr.Code == runtime.ErrorBackpressure || rtErr.Code == runtime.ErrorClosed || rtErr.Code == runtime.ErrorRateLimited)
}
