package scheduler

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"io"
	"math/rand/v2"
	"slices"

	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
	"AIServeWeave/service/aiServeWeaveGateway/routing"
)

// ErrSafeguardsUnsupported lets the client choose its own classifier.
// The Gateway must never remove a policy and resubmit a request.
var ErrSafeguardsUnsupported = errors.New("safeguards is not supported for this model")

// ErrClaudeCacheBodyTooLarge means applying the cache policy prevents dispatch to Claude.
// ErrClaudeCacheBodyTooLarge 表示应用缓存策略后请求体过大，无法派发给 Claude。
var ErrClaudeCacheBodyTooLarge = errors.New("scheduler: Messages body exceeds the size limit with the configured Claude prompt cache")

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
	key := s.withPin(ctx, s.sessionAffinity(ctx))
	return s.candidatesKeyed(ctx, s.routes.Load(), model, runtime.CapabilityMessagesNative, key, messagesDraw(key))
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

type guardedMessagesKey struct{}

// WithMessagesSafeguards binds the validated policy requirement to all dispatch attempts.
func WithMessagesSafeguards(ctx context.Context) context.Context {
	return context.WithValue(ctx, guardedMessagesKey{}, true)
}

// This composite requirement is internal to scheduling, never advertised by an Agent.
const guardedWithHeaders runtime.Capability = runtime.CapabilityMessagesSafeguards + "+" + runtime.CapabilityMessagesProtocolHeaders

func guardedCapability(headers bool) runtime.Capability {
	if headers {
		return guardedWithHeaders
	}
	return runtime.CapabilityMessagesSafeguards
}

// GuardedMessagesCandidates applies the same policy and header requirements as dispatch.
func (s *Scheduler) GuardedMessagesCandidates(ctx context.Context, model string, headers bool) []Candidate {
	ctx, admitted := admitModel(ctx, model)
	if !admitted {
		return nil
	}
	key := s.withPin(ctx, s.sessionAffinity(ctx))
	return s.candidatesKeyed(ctx, s.routes.Load(), model, guardedCapability(headers), key, messagesDraw(key))
}

type ambiguousMessagesKey struct{}

type messagesBackendKey struct{}

// WithMessagesBackend keeps API and subscription documents on matching
// backends across retries, queue wakeups and inventory changes.
func WithMessagesBackend(ctx context.Context, claudeSubscription bool) context.Context {
	return context.WithValue(ctx, messagesBackendKey{}, claudeSubscription)
}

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
	// A continuation can bypass candidate selection via its pinned runtime.
	// 续接可以绑定旧运行时，绕过候选筛选。
	claude := c.Kind == runtime.KindClaude
	if node, ok := s.server.SchedNode(c.NodeID); ok {
		if claudeRestricted(node.CLIUsage, c.RuntimeID) {
			return nil, ErrModelUnavailable
		}
		// A pinned session may predate Kind or refer to a reused runtime ID.
		// 旧会话可能缺少类型或复用运行时 ID。任一端标为订阅就执行隐私过滤。
		if !claude {
			for i := range node.Runtimes {
				desc := &node.Runtimes[i].Descriptor
				if desc.ID == c.RuntimeID {
					claude = desc.Kind == runtime.KindClaude
					break
				}
			}
		}
	}
	if subscription, limited := ctx.Value(messagesBackendKey{}).(bool); limited && subscription != claude {
		return nil, ErrNoCapableNode
	}
	if claude || ctx.Value(guardedMessagesKey{}) != nil {
		if ctx.Value(ambiguousMessagesKey{}) != nil {
			return nil, &runtime.RuntimeError{Code: runtime.ErrorCapability, Message: ErrAmbiguousMessagesDocument.Error(), Cause: ErrAmbiguousMessagesDocument}
		}
	}
	if claude {
		var err error
		if runtime.IsClaude56(c.Model) {
			if hint, ok := ctx.Value(bridgeThinkingKey{}).(bridgeThinking); ok && !req.Native {
				req.JSON, err = hint.apply(req.JSON)
				if err != nil {
					return nil, &runtime.RuntimeError{Code: runtime.ErrorInvalidConfig, Kind: runtime.KindClaude, Operation: "messages", Message: err.Error()}
				}
			}
		}
		req, err = req.ForClaudeCLI()
		if err != nil {
			return nil, err
		}
	}
	if c.Kind == runtime.KindClaudeCodeAgent && req.Model != c.Model {
		req.PublicModel = req.Model
	}
	req.Model = c.Model
	return s.server.Runtime(c.NodeID, c.RuntimeID).Messages(ctx, req)
}

// MessagesContinue dispatches a tool continuation to c, the node holding its
// CLI, and waits for the first event before returning, the way MessagesStart
// does. Record cooldown on the pinned candidate. A refusal before the
// first model event does not prove that tool results were not applied.
// 首个模型事件前的失败不能证明工具结果尚未投递，续接必须遵守原节点的冷却。
//
// A continuation whose account is already cooling down — another session found
// it spent — is not sent at all: it gets the rate_limited answer the account
// would give, without spending a real request to learn it again.
//
// 账户已在冷却中（另一个会话已发现它用完）的续接根本不会被发送：它直接得到该账户本会
// 给出的 rate_limited 答复，而不必再花一次真实请求重新得知。
func (s *Scheduler) MessagesContinue(ctx context.Context, c Candidate, req runtime.MessagesRequest) (runtime.Stream[runtime.MessagesEvent], error) {
	var cooled cooledCandidates
	if s.skipCooling(c, &cooled) {
		cooled.earliest.ToolDelivery = runtime.ToolNotApplied
		return nil, cooled.earliest
	}
	stream, err := s.Messages(ctx, c, req)
	if errors.Is(err, ErrModelNotAllowed) || errors.Is(err, ErrNodeNotAllowed) {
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
				underlying: trackQuota(s, c, stream)}, nil
		}
		stream.Close()
	}
	s.record(c, err)
	s.metrics.Dispatch(c, err)
	s.logDispatchDecision(ctx, "messages_continue", c, err)
	return nil, err
}

// MessagesStart may queue local saturation and retry undelivered requests.
// CLI refusals and ambiguous in-flight disconnects end the current dispatch.
// 仅本机容量不足可排队。CLI 已拒绝或在途断线时，本轮不再派发。
func (s *Scheduler) MessagesStart(ctx context.Context, req runtime.MessagesRequest) (runtime.Stream[runtime.MessagesEvent], Candidate, error) {
	return s.MessagesStartWithAntigravity(ctx, req, nil, nil)
}

// AntigravityChat carries the compatible form of a Messages request and the
// front door's conversion of a Chat response stream back to Messages.
// AntigravityChat 保存 Messages 请求的兼容形式，以及前门将 Chat 输出转换回 Messages 的方法。
type AntigravityChat struct {
	Only    bool // A stateless tool result belongs to this kind, not to a particular node.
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
	// Count scheduler attempts across queue wakeups, independently of CLI retries.
	// 跨排队唤醒累计候选派发尝试次数，与 CLI 的上游重试分开记录。
	attempts := 0
	stream, c, err, busy := s.attemptMessagesStart(ctx, req, chat, claudeJSON, &attempts)
	if err == nil || !busy || s.chatQueue == nil {
		return stream, c, err
	}
	err = s.chatQueue.Wait(ctx, req.Model, err, func() (error, bool) {
		var err error
		stream, c, err, busy = s.attemptMessagesStart(ctx, req, chat, claudeJSON, &attempts)
		return err, busy
	})
	if err != nil {
		return nil, c, err
	}
	return stream, c, nil
}

// supportsClientRetry checks the same authorized route without the policy.
// Keep outages and missing header support distinct from unsupported safeguards.
func (s *Scheduler) supportsClientRetry(ctx context.Context, req runtime.MessagesRequest, key affinity) bool {
	if subscription, _ := ctx.Value(messagesBackendKey{}).(bool); subscription {
		return false
	}
	if len(req.Headers) > 0 && s.servedRecently(ctx, req.Model, runtime.CapabilityMessagesSafeguards) {
		return false
	}
	routes := s.routes.Load()
	native := s.candidatesKeyed(ctx, routes, req.Model, runtime.CapabilityMessagesNative, key, messagesDraw(key))
	var headers []Candidate
	if len(req.Headers) > 0 {
		headers = s.candidatesKeyed(ctx, routes, req.Model, runtime.CapabilityMessagesProtocolHeaders, key, messagesDraw(key))
	}
	for _, c := range native {
		if c.Kind != runtime.KindClaudeCodeAgent || (len(req.Headers) > 0 && !slices.Contains(headers, c)) {
			continue
		}
		if _, cooling := s.breakers.limited(c, s.clock.Now()); !cooling {
			return true
		}
	}
	return false
}

// attemptMessagesStart runs one pass over the current candidates. busy
// reports whether every candidate it tried was full, the only failure
// MessagesStart waits on.
//
// attemptMessagesStart 对当前候选跑一轮。busy 报告它尝试过的每个候选是否都已满，这是
// MessagesStart 唯一会等待的失败。
func (s *Scheduler) attemptMessagesStart(ctx context.Context, req runtime.MessagesRequest, chat *AntigravityChat, claudeJSON json.RawMessage, attempts *int) (runtime.Stream[runtime.MessagesEvent], Candidate, error, bool) {
	capability := messagesCapability(req)
	key := s.withPin(ctx, s.sessionAffinity(ctx))
	if ctx.Value(guardedMessagesKey{}) != nil {
		capability = guardedCapability(len(req.Headers) > 0)
	}
	candidates := s.messagesStartCandidates(ctx, req.Model, capability, key, chat)
	if subscription, limited := ctx.Value(messagesBackendKey{}).(bool); limited {
		candidates = slices.DeleteFunc(candidates, func(c Candidate) bool {
			return !isAntigravityCandidate(c) && (c.Kind == runtime.KindClaude) != subscription
		})
	}
	s.metrics.Selection(capability, len(candidates))
	if len(candidates) == 0 {
		err := s.noCandidatesFor(ctx, req.Model, capability)
		if err == ErrNoCapableNode && ctx.Value(guardedMessagesKey{}) != nil && s.supportsClientRetry(ctx, req, key) {
			err = ErrSafeguardsUnsupported
		}
		return nil, Candidate{}, err, false
	}
	var lastErr error
	var cooled cooledCandidates
	var pass busyPass
	var lost lostSlot
	skippedOversized := false
	mixed := chat != nil && slices.ContainsFunc(candidates, isAntigravityCandidate)
	for _, c := range candidates {
		target := req
		if len(claudeJSON) > 0 && c.Kind == runtime.KindClaude {
			if len(claudeJSON) > tunnelwire.MaxMessagesJSONBytes {
				skippedOversized = true
				continue
			}
			target.JSON = claudeJSON
		}
		if c.Kind == runtime.KindClaude && !mixed {
			var pinned cooledCandidates
			if s.skipCooling(c, &pinned) {
				return nil, c, pinned.earliest, false
			}
		} else if s.skipCooling(c, &cooled) {
			continue
		}
		(*attempts)++
		stream, err := s.openMessagesCandidate(ctx, c, target, chat)
		if err == nil {
			var first runtime.MessagesEvent
			first, err = stream.Recv()
			if err == nil || err == io.EOF {
				s.record(c, nil)
				s.metrics.Dispatch(c, nil)
				s.logDispatchAttempt(ctx, "messages", c, nil, *attempts)
				s.notePin(ctx, key, c)
				return &prefetchStream[runtime.MessagesEvent]{first: first, hasFirst: err == nil, eof: err == io.EOF,
					underlying: trackQuota(s, c, stream)}, c, nil, false
			}
			stream.Close()
		}
		err = dispatchFailure(c, err)
		s.record(c, err)
		s.metrics.Dispatch(c, err)
		s.logDispatchAttempt(ctx, "messages", c, err, *attempts)
		if cooled.heldBeforeStart(err) {
			continue
		}
		// A Claude subscription refusal is final even before the first event.
		// 订阅限流沿原路退避，不改投其他账号或计费后端。
		var failure *runtime.RuntimeError
		if c.Kind == runtime.KindClaude && errors.As(err, &failure) && (failure.Code == runtime.ErrorRateLimited || failure.StatusCode == 529) {
			return nil, c, err, false
		}
		lastErr = err
		pass.record(err)
		if !allowRetry(c, err, messagesStartRetryable(err) || lost.failover(ctx, c.Kind, err)) {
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
		return s.candidatesKeyed(ctx, routes, model, cap, key, messagesDraw(key))
	}
	policy := s.policy
	if key.session {
		policy = PolicyPrefixHash
	}
	candidates := candidatesByTarget(routes, model, messagesDraw(key), func(target routing.Target) []Candidate {
		messages := modelEligible(target, cap)
		stream := modelEligible(target, runtime.CapabilityChatStream)
		tools := modelEligible(target, runtime.CapabilityTools)
		return s.pickBy(ctx, target, policy, key, func(snap *runtime.Snapshot) bool {
			if snap.Descriptor.Kind == runtime.KindAntigravity {
				return stream(snap) && (len(chat.Request.Tools) == 0 || tools(snap))
			}
			return !chat.Only && messages(snap)
		})
	})
	if !chat.Only && !slices.ContainsFunc(candidates, func(c Candidate) bool { return c.Kind == runtime.KindClaude }) {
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

type quotaStream[T any] struct {
	runtime.Stream[T]
	candidate Candidate
	onRefusal func(error)
}

// trackQuota updates cooling for future requests if the account is
// reported spent after the first event. This stream itself is committed.
func trackQuota[T any](s *Scheduler, c Candidate, stream runtime.Stream[T]) runtime.Stream[T] {
	return &quotaStream[T]{Stream: stream, candidate: c, onRefusal: func(err error) { s.record(c, err) }}
}

func (s *quotaStream[T]) Recv() (T, error) {
	event, err := s.Stream.Recv()
	err = dispatchFailure(s.candidate, err)
	if _, limited := rateLimitedError(err); limited && s.onRefusal != nil {
		s.onRefusal(err)
		s.onRefusal = nil
	}
	return event, err
}

// Subscription rate limits have already stopped dispatch in attemptMessagesStart.
// Other candidates retain their retry policy, including older Agents that
// omitted the Retryable bit for capacity, shutdown and quota errors.
// 订阅 Claude 的限流在入口已停止派发，其余候选保留原重试规则。
func messagesStartRetryable(err error) bool {
	if retryable(err) {
		return true
	}
	var rtErr *runtime.RuntimeError
	return errors.As(err, &rtErr) && (rtErr.Code == runtime.ErrorBackpressure || rtErr.Code == runtime.ErrorClosed || rtErr.Code == runtime.ErrorRateLimited)
}

// A session samples equal-priority upstream models in a stable weighted
// order. Eligibility, cooldowns and the higher-priority tiers still win.
func messagesDraw(key affinity) func() float64 {
	if !key.session {
		return rand.Float64
	}
	return rand.New(rand.NewPCG(key.hash, ^key.hash)).Float64
}
