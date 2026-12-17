package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"AIServeWeave/common/cacheprefix"
	"AIServeWeave/common/pricing"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
	"AIServeWeave/service/aiServeWeaveGateway/messagesession"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

// Messages size limits. A request may be as large as the Messages API itself
// accepts, and every hop to the Agent shares that limit. A relayed response
// stays bounded, far above any model output, because a node may be run by a
// third party and the Gateway must not buffer whatever it streams.
//
// Messages 大小上限。请求可以达到 Messages API 自身接受的大小，通往 Agent 的每一跳共用
// 该上限。转发的响应仍然有界（远高于任何模型输出），因为节点可能由第三方运行，Gateway
// 不能缓冲它流过来的任意数据。
const (
	// maxMessagesRequestBytes bounds a Messages, Chat or Responses body bound
	// for the Claude CLI bridge.
	// maxMessagesRequestBytes 限制发往 Claude CLI 桥接的 Messages、Chat 或 Responses 请求体。
	maxMessagesRequestBytes = tunnelwire.MaxMessagesJSONBytes
	// maxNativeResponseBytes bounds the events of one native response.
	// maxNativeResponseBytes 限制一次原生响应的事件总量。
	maxNativeResponseBytes = 64 << 20
)

// Charge complete upstream JSON events, excluding generated heartbeats.
// 仅计算上游事件的 JSON 字节，Gateway 心跳不占用响应预算。
type nativeResponseBudget int

func (remaining *nativeResponseBudget) take(size int) bool {
	if size > int(*remaining) {
		return false
	}
	*remaining -= nativeResponseBudget(size)
	return true
}

func nativeResultIDs(req anthropicMessagesRequest) []string {
	if req.resultIDs != nil {
		return req.resultIDs
	}
	ids := []string{} // Non-nil also marks an inspected turn with no results.
	if len(req.Messages) == 0 {
		return ids
	}
	raw := req.Messages[len(req.Messages)-1].Content
	if len(raw) == 0 || raw[0] != '[' {
		return ids
	}
	var blocks []struct {
		Type string `json:"type"`
		ID   string `json:"tool_use_id"`
	}
	_ = json.Unmarshal(raw, &blocks)
	for _, block := range blocks {
		if block.Type == "tool_result" {
			ids = append(ids, block.ID)
		}
	}
	return ids
}

// awaitConversationModel lets a conversation front door (Messages, Chat
// Completions, Responses) ride out a node reconnect before it picks the
// native or the translated path: it waits, via scheduler.AwaitModel, while
// model has no Messages candidate and no chat candidate of the kind the
// request needs but was served recently. A non-nil result is
// scheduler.ErrModelUnavailable, for the caller to answer as its dispatch
// errors.
//
// awaitConversationModel 让对话类前门（Messages、Chat Completions、Responses）在选择
// 原生或转换路径之前等过一次节点重连：当 model 既没有 Messages 候选、也没有该请求所需的
// 聊天候选，但最近有人提供过时，经由 scheduler.AwaitModel 等待。非 nil 结果为
// scheduler.ErrModelUnavailable，由调用方按派发错误答复。
func (h *handlers) awaitConversationModel(ctx context.Context, model string, stream bool) error {
	return h.sched.AwaitModel(ctx, model, runtime.CapabilityMessages, conversationChatCapability(stream))
}

func conversationChatCapability(stream bool) runtime.Capability {
	if stream {
		return runtime.CapabilityChatStream
	}
	return runtime.CapabilityChat
}

func hasBridgeResult(ids []string) bool {
	return slices.ContainsFunc(ids, func(id string) bool {
		return strings.HasPrefix(id, "toolu_aisw_")
	})
}

// Select the route from the same node view that ended the availability check.
// A round answering bridge tools must keep using Messages even without a live candidate.
func (h *handlers) awaitAnthropicMessagesCapability(ctx context.Context, req anthropicMessagesRequest) (runtime.Capability, error) {
	if hasAntigravityResult(req.resultIDs) {
		return runtime.CapabilityMessagesNative, h.sched.AwaitModel(ctx, req.Model, runtime.CapabilityChatStream)
	}
	chat := conversationChatCapability(req.Stream)
	if len(req.Safeguards) > 0 {
		return runtime.CapabilityMessages, h.sched.AwaitModel(ctx, req.Model, runtime.CapabilityMessagesSafeguards, runtime.CapabilityMessages, runtime.CapabilityMessagesNative, chat)
	}
	if hasBridgeResult(req.resultIDs) {
		return runtime.CapabilityMessages, h.sched.AwaitModel(ctx, req.Model, runtime.CapabilityMessages, chat)
	}
	return h.sched.AwaitModelCapability(ctx, req.Model, runtime.CapabilityMessagesNative, runtime.CapabilityMessages, chat)
}

// studioPrincipalPrefix marks the native principal of a Studio session. API
// key ids start with "key_" and never contain ':', so the two cannot collide.
// studioPrincipalPrefix 标记 Studio 会话的原生 principal。API Key id 以 "key_" 开头且不含
// ':'，两者不会冲突。
const studioPrincipalPrefix = "studio:"

// nativePrincipal names who owns a native Messages session: the Agent keys
// its CLI sessions by it, and a tool continuation must come from the same
// principal. An API key is its own principal. A Studio session has no key
// (the control plane leaves KeyID empty), so its signed-in user is: each
// user of a tenant gets CLI sessions of their own. Usage, quota and billing
// still read identity, so this changes none of them. "" means neither.
//
// nativePrincipal 指明原生 Messages 会话归谁：Agent 以它区分 CLI 会话，工具续接也必须
// 来自同一 principal。API Key 的 principal 就是它自己。Studio 会话没有 key（控制面
// 让 KeyID 为空），因此以登录用户为 principal：同一租户的每个用户各有自己的 CLI 会话。
// 用量、配额与计费仍读取 identity，不受影响。两者都没有时返回 ""。
func nativePrincipal(identity Identity) string {
	switch {
	case identity.KeyID != "":
		return identity.KeyID
	case identity.UserID != "":
		return studioPrincipalPrefix + identity.UserID
	default:
		return ""
	}
}

// nativeMessages relays guarded documents as received. With passthrough, a
// Claude candidate may receive a copy with the tenant's prompt cache policy.
// Both paths are stateless. Other requests use the compatibility bridge.
//
// nativeMessages 原样转发带 safeguards 的文档。passthrough 为真时，可给 Claude
// 候选发送应用了租户缓存策略的副本。两条路径都无状态，其他请求走兼容桥接。
//
// On the bridge, nativeMessages preserves native block order and authenticates every
// continuation. A client "thinking" object is read as a reasoning hint and
// rewritten by nativeThinking into the one form the Claude CLI bridge
// accepts, so adaptive thinking or a budget that does not fit max_tokens is
// adjusted or dropped rather than refused; only a malformed object is a 400.
// Adaptive thinking becomes a fixed budget chosen from output_config.effort
// (medium when absent): the model no longer picks its depth per request,
// which is the part of the native semantics this bridge cannot keep.
//
// nativeMessages 保留原生块顺序，并对每次续接重新认证。客户端的 "thinking" 对象被当作
// 思考提示读取，并由 nativeThinking 改写为 Claude CLI 桥接唯一接受的形式，因此
// adaptive thinking 或放不进 max_tokens 的预算会被调整或丢弃，而不是拒绝；只有格式
// 错误的对象才返回 400。adaptive 会变成按 output_config.effort 选出的固定预算（未给时
// 取 medium）：模型不再按每个请求自行决定思考深度，这是本桥接无法保留的那部分原生语义。
//
// The rest of the body is reshaped by nativeBridgeShape, so the requests
// Claude Code itself sends reach the bridge's strict decoder in a form it
// accepts.
//
// 请求体其余部分由 nativeBridgeShape 整形，使 Claude Code 自己发出的请求以桥接严格
// 解码器能接受的形式到达。
//
// Safeguards and their protocol selectors reach the CLI unchanged in meaning;
// only real upstream verdicts are returned, associated with the public tool IDs.
// Safeguards 及其协议选择完整传给 CLI；只返回真实上游判定，并关联公开工具 ID。
func (h *handlers) nativeMessages(w http.ResponseWriter, r *http.Request, req anthropicMessagesRequest, raw json.RawMessage, start time.Time, passthrough bool) {
	var document map[string]json.RawMessage
	if json.Unmarshal(raw, &document) != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "the request body is not valid JSON")
		return
	}
	if err := runtime.ValidateMessagesSafeguards(document["safeguards"]); err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	if hasAntigravityResult(req.resultIDs) {
		h.nativeMessagesOutput(w, r, req, raw, start, nil, true, nil)
		return
	}
	path, reason := h.selectClaudeExecutionPath(r, req, document, passthrough)
	guarded := len(req.Safeguards) > 0
	if path == messagesAPI || (path == claudeMCPBridge && passthrough) {
		r = r.WithContext(scheduler.WithMessagesBackend(r.Context(), path == claudeMCPBridge))
	}
	h.logger.Info("Messages route", "request_id", requestIDFrom(r.Context()), "path", path, "bridge", path == claudeMCPBridge, "reason", reason)
	switch path {
	case bridgeRejected:
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "Claude subscription bridge does not support this request: "+reason)
		return
	case messagesAPI:
		h.nativeMessagesOutput(w, r, req, raw, start, nil, !guarded, nil)
		return
	case claudeNative:
		// Safeguards select native execution on their own. Keep the original
		// document and leave the separate native passthrough flag unset.
		// 非空策略本身即指定原生执行，保留原文，不另设隧道直通标志。
		var claudeJSON json.RawMessage
		if identity, ok := IdentityFrom(r.Context()); !guarded && ok && applyClaudePromptCache(document, identity.ClaudePromptCacheTTL) {
			claudeJSON = encodePromptCacheJSON(document)
		}
		h.nativeMessagesOutput(w, r, req, raw, start, nil, !guarded, claudeJSON)
		return
	}
	if len(req.Thinking) > 0 {
		reasoning, err := reasoningFromAnthropic(req.Thinking, anthropicOutputEffort(req.OutputConfig))
		if err != nil {
			writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}
		req.Thinking = nativeThinking(reasoning, req.MaxTokens, req.Temperature)
		if req.Thinking != nil {
			document["thinking"] = req.Thinking
		} else {
			delete(document, "thinking")
		}
	}
	if err := nativeBridgeShape(document, req); err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	// The public Messages bridge owns its cache. Only the Chat converter
	// can supply the internal Chat continuation marker.
	// 桥接由 CLI 管理缓存，内部 Chat 续接标记只能由 Chat 转换器设置。
	delete(document, "safeguards") // Only null or [] can reach the bridge.
	delete(document, "cache_control")
	delete(document, "metadata")
	raw, _ = json.Marshal(document)
	h.nativeMessagesOutput(w, r, req, raw, start, nil, false, nil)
}

// nativeThinking maps a reasoning hint onto the Messages "thinking" object
// the Claude CLI bridge accepts: {"type":"enabled","budget_tokens":N} with
// 1024 <= N < maxTokens, or nil for the bridge's default of no thinking. The
// budget is reasoning.Budget() clamped below maxTokens; a hint that turns
// thinking off, comes with a temperature (the Messages API refuses thinking
// with a modified temperature) or cannot fit 1024 tokens below maxTokens is
// dropped.
//
// nativeThinking 把思考提示映射为 Claude CLI 桥接接受的 Messages "thinking" 对象：
// {"type":"enabled","budget_tokens":N}，其中 1024 <= N < maxTokens；或返回 nil，即
// 桥接默认的不思考。预算取 reasoning.Budget()，并收敛到 maxTokens 以下；关闭思考的
// 提示、带 temperature 的提示（Messages API 不接受修改了 temperature 的思考），以及
// maxTokens 以下放不下 1024 token 的提示都被丢弃。
func nativeThinking(reasoning *runtime.ReasoningConfig, maxTokens int, temperature *float64) json.RawMessage {
	if reasoning == nil || !reasoning.Enabled || temperature != nil {
		return nil
	}
	budget := min(reasoning.Budget(), maxTokens-1)
	if budget < 1024 {
		return nil
	}
	return json.RawMessage(fmt.Sprintf(`{"type":"enabled","budget_tokens":%d}`, budget))
}

type nativeMessagesEvent struct {
	Type    string                    `json:"type"`
	Index   int                       `json:"index"`
	Message map[string]any            `json:"message"`
	Block   anthropicContentBlockJSON `json:"content_block"`
	Delta   struct {
		Type, Text, Thinking, Signature string
		PartialJSON                     string          `json:"partial_json"`
		StopReason                      string          `json:"stop_reason"`
		StopSequence                    string          `json:"stop_sequence"`
		Safeguards                      json.RawMessage `json:"safeguard_results"`
	} `json:"delta"`
	Usage map[string]any `json:"usage"`
}

// nativeOutput renders the native Messages stream in another public protocol.
// nativeOutput 以另一种公开协议渲染原生 Messages 流。
type nativeOutput interface {
	fail(status int, errType, code, message string)
	event(event *nativeMessagesEvent) error
	finish(response map[string]any, content []anthropicContentBlockJSON, usage runtime.Usage, stream bool)
	// streaming reports whether response headers are already sent.
	// streaming 报告响应头是否已经发出。
	streaming() bool
	// keepAlive sends the response headers if needed and one heartbeat that
	// carries no model output, keeping an idle stream past proxy timeouts.
	// keepAlive 按需发出响应头和一次不含模型输出的心跳，使空闲的流不被代理超时切断。
	keepAlive() error
	// endpoints names the usage ledger and metrics endpoints of the protocol.
	// endpoints 给出该协议在用量账本与指标中的端点名。
	endpoints() (usage, metric string)
}

// nativeMessagesOutput shares ownership, affinity and limits between public
// protocols. passthrough marks an unguarded native document. It and a
// safeguarded document are both stateless and retain the upstream's own blocks.
//
// nativeMessagesOutput 在不同公开协议之间共用归属校验、节点绑定和容量限制。passthrough
// 表示不带 safeguards 的原生文档。两类文档都无状态，并保留上游自己的内容块。
func (h *handlers) nativeMessagesOutput(w http.ResponseWriter, r *http.Request, req anthropicMessagesRequest, raw json.RawMessage, start time.Time, out nativeOutput, passthrough bool, claudeJSON json.RawMessage) {
	// The upstream stream is opened with ctx rather than the request context,
	// so stopping the relay can cancel it to unblock the goroutine reading the
	// stream before that goroutine closes it (see streamReceiver).
	//
	// 上游流用 ctx 而不是请求 context 开启，使停止转发时可以取消它，先让读取该流的协程
	// 解除阻塞，再由该协程关闭流（见 streamReceiver）。
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	started := false
	observed := observedStream(w)
	fail := func(status int, errType, code, message string) {
		observed.end(streamResultForHTTPError(status))
		if out != nil {
			out.fail(status, errType, code, message)
		} else if started {
			_ = writeAnthropicSSE(w, "error", map[string]any{"type": "error", "error": map[string]string{"type": errType, "message": message}})
			_ = http.NewResponseController(w).Flush()
		} else {
			writeAnthropicError(w, status, errType, message)
		}
	}
	// headersApplied is set once the upstream headers had their one chance
	// to go out; nothing can be added after the first byte of a response.
	// headersApplied 在上游响应头获得唯一一次发送机会后置位；响应的首个字节之后无法再追加响应头。
	headersApplied := false
	applyUpstreamHeader := func(header http.Header) {
		sent := started
		if out != nil {
			sent = out.streaming()
		}
		if headersApplied || sent {
			return
		}
		headersApplied = true
		copyAnthropicUpstreamHeaders(w.Header(), header)
	}
	var record messagesession.Record
	// upstreamFail answers with the upstream's own status, headers and error
	// document when the Agent captured them. A capability rejection keeps its
	// fixed recovery message, which clients match on.
	// upstreamFail 在 Agent 截获到上游应答时，以上游自己的状态码、响应头与错误文档应答。
	// 能力拒绝保留客户端据以匹配的固定恢复文案。
	upstreamFail := func(err error) bool {
		upstream := runtime.UpstreamOf(err)
		var re *runtime.RuntimeError
		if upstream == nil || record.Candidate.Kind == runtime.KindClaude || (errors.As(err, &re) && re.Kind == runtime.KindClaude) {
			return false
		}
		applyUpstreamHeader(upstream.Header)
		if !runtime.ValidUpstreamErrorBody(upstream.Body) || runtime.MessagesRejectionMessage(err) != "" {
			return false
		}
		errType, message := runtime.UpstreamErrorDetail(upstream.Body)
		observed.end(streamResultForHTTPError(upstream.StatusCode))
		h.logger.Warn("native Messages upstream error passed through", "request_id", requestIDFrom(r.Context()), "model", req.Model, "status", upstream.StatusCode, "error_type", errType)
		noteDispatchError(w, errType, err)
		if w.Header().Get("Retry-After") == "" {
			setRetryAfter(w, err)
		}
		switch {
		case out != nil:
			out.fail(upstream.StatusCode, errType, errType, message)
		case started:
			_ = writeAnthropicSSE(w, "error", upstream.Body)
			_ = http.NewResponseController(w).Flush()
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(upstream.StatusCode)
			_, _ = w.Write(upstream.Body)
		}
		return true
	}
	ids := nativeResultIDs(req)
	agyOnly := hasAntigravityResult(ids)
	if agyOnly && !validAntigravityResult(req, ids) {
		fail(400, "invalid_request_error", "invalid_tool_result", "conflicting or unmatched Antigravity tool results")
		return
	}
	nativeProtocol := len(req.Safeguards) > 0 || passthrough || agyOnly
	if nativeProtocol {
		ids = nil
	}
	continuationUnavailable := func() {
		fail(409, "invalid_request_error", "continuation_unavailable", "Messages continuation unavailable")
	}
	// A heartbeat may have committed headers before any model event.
	// 心跳可能先于模型事件提交响应头。
	received := false
	dispatchError := func(err error) {
		if errors.Is(err, scheduler.ErrClaudeCacheBodyTooLarge) {
			fail(413, "request_too_large", "request_too_large", "the request exceeds the size limit with the configured Claude prompt cache")
			return
		}
		// A continuation whose node no longer holds the CLI cannot resume
		// anywhere, so it reads as an expired lease, not a node outage.
		// 节点已不再持有 CLI 的续接在哪里都无法恢复，因此按租约失效报告，而不是节点故障。
		if len(ids) > 0 && continuationLost(err) {
			continuationUnavailable()
			return
		}
		if upstreamFail(err) {
			return
		}
		if r.Context().Err() != nil {
			return
		}
		// Old tunnel errors can lack a kind. Use the selected runtime as
		// the privacy boundary without mutating the shared scheduler error.
		// 旧节点可能省略运行时类型，按实际候选脱敏，不修改调度器共享的错误。
		var re *runtime.RuntimeError
		if record.Candidate.Kind == runtime.KindClaude && errors.As(err, &re) && (re.Kind != runtime.KindClaude || re.Operation == "") {
			local := *re
			local.Kind = runtime.KindClaude
			if local.Operation == "" {
				local.Operation = "messages"
			}
			err = &local
		}
		stage := "before_headers"
		if received {
			stage = "model_event"
		} else if started {
			stage = "heartbeat"
		}
		logger := h.logger.With("request_id", requestIDFrom(r.Context()), "model", req.Model,
			"native", nativeProtocol, "guarded", len(req.Safeguards) > 0, "response_stage", stage)
		status, errType, code, message := dispatchErrorDetails(logger, err)
		logErr := err
		if (nativeProtocol || record.Candidate.Kind == runtime.KindClaude) && !errors.As(err, &re) {
			logErr = nil
		}
		noteDispatchError(w, code, logErr)
		if !started && w.Header().Get("Retry-After") == "" {
			setRetryAfter(w, err)
		}
		fail(status, errType, code, message)
	}
	identity, ok := IdentityFrom(r.Context())
	principal := nativePrincipal(identity)
	if !ok || identity.TenantID == "" || principal == "" {
		fail(401, "authentication_error", "authentication_error", "native Messages requires an authenticated API key or Studio session")
		return
	}
	if h.messagesSessions == nil && !nativeProtocol {
		fail(503, "api_error", "session_unavailable", "Messages bridge requires shared Redis session coordination")
		return
	}
	if len(raw) > maxMessagesRequestBytes {
		fail(413, "invalid_request_error", "request_too_large", "native Messages request size limit exceeded")
		return
	}
	if len(req.Safeguards) > 0 {
		ctx = scheduler.WithMessagesSafeguards(ctx)
	}
	native := anthropicProtocolRequest(r.Header, nativeProtocol)
	if nativeProtocol && len(req.Safeguards) == 0 {
		ctx = messagesCacheContext(ctx, identity.TenantID, principal, req)
		native.CacheSession = scheduler.CacheSession(ctx)
	}
	native.Model, native.TenantID, native.KeyID, native.JSON, native.Native = req.Model, identity.TenantID, principal, raw, passthrough
	if err := native.ValidateProtocol(); err != nil {
		fail(400, "invalid_request_error", "invalid_request_error", err.Error())
		return
	}
	// openIndex and openType name the content block the client last saw
	// start and not yet stop (-1 and "" when none), so a heartbeat inside it
	// can be an empty delta of that block (see blockHeartbeatDelta).
	// openIndex 与 openType 是客户端最近看到开始且尚未结束的内容块（没有时为 -1 与 ""），
	// 使块内的心跳可以是该块的空增量（见 blockHeartbeatDelta）。
	openIndex, openType := -1, ""
	var ping func() error
	if req.Stream {
		ping = func() error {
			if out != nil {
				err := out.keepAlive()
				started = out.streaming()
				return err
			}
			if !started {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Cache-Control", "no-cache")
				started = true
			}
			if delta, ok := blockHeartbeatDelta(openType); ok && openIndex >= 0 {
				if _, err := fmt.Fprintf(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":%d,\"delta\":%s}\n\n", openIndex, delta); err != nil {
					return err
				}
			} else if err := writeAnthropicSSE(w, "ping", map[string]string{"type": "ping"}); err != nil {
				return err
			}
			return http.NewResponseController(w).Flush()
		}
	}
	type dispatched struct {
		stream    runtime.Stream[runtime.MessagesEvent]
		candidate scheduler.Candidate
		err       error
	}
	var finish func(context.Context, bool) error
	var stream runtime.Stream[runtime.MessagesEvent]
	var err error
	committed := false
	resume := false
	if len(ids) > 0 {
		record, finish, err = h.messagesSessions.Claim(r.Context(), ids, identity.TenantID, principal, req.Model)
		switch {
		case errors.Is(err, messagesession.ErrExpired):
			// Extra user content requires the original session to verify its
			// history and login. Never schedule that transcript elsewhere.
			var last []struct{ Type string }
			if len(req.Messages) == 0 || json.Unmarshal(req.Messages[len(req.Messages)-1].Content, &last) != nil || len(last) != len(ids) {
				continuationUnavailable()
				return
			}
			// Nobody continued this round in time, so its CLI is gone; the
			// round resumes in a new session that reads the results from the
			// transcript. Consumed or contested rounds still answer 409 below.
			// 这一回合没有在时限内被续接，其 CLI 已不存在；在新会话中从文本记录读取结果
			// 恢复该回合。已消费或被争用的回合仍在下面返回 409。
			resume = true
		case err != nil:
			continuationUnavailable()
			return
		default:
			defer func() {
				ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
				defer cancel()
				if finish(ctx, committed) != nil {
					h.logger.Warn("Messages lease finalization failed", "request_id", requestIDFrom(r.Context()), "committed", committed)
				}
			}()
			d := awaitAlive(h.clock, ping, func() dispatched {
				stream, err := h.sched.MessagesContinue(ctx, record.Candidate, native)
				return dispatched{stream: stream, err: err}
			})
			stream, err = d.stream, d.err
		}
	}
	if len(ids) == 0 || resume {
		var chat *scheduler.AntigravityChat
		if len(req.Safeguards) == 0 && len(native.Headers) == 0 && (agyOnly || h.sched.HasAntigravityChat(ctx, req.Model)) {
			chat = antigravityMessagesChat(req, raw)
		}
		if agyOnly {
			if chat == nil {
				fail(400, "invalid_request_error", "invalid_tool_result", "incompatible Antigravity tool continuation")
				return
			}
			chat.Only = true
		}
		d := awaitAlive(h.clock, ping, func() dispatched {
			stream, candidate, err := h.sched.MessagesStartWithAntigravity(ctx, native, chat, claudeJSON)
			return dispatched{stream, candidate, err}
		})
		stream, err = d.stream, d.err
		candidate := d.candidate
		if errors.Is(err, scheduler.ErrSafeguardsUnsupported) {
			h.logger.Info("Messages safeguards unsupported", "request_id", requestIDFrom(r.Context()), "model", req.Model,
				"stage", "gateway_schedule", "status", 400, "code", "unsupported_safeguards", "guarded", true)
			fail(http.StatusBadRequest, "invalid_request_error", "unsupported_safeguards", "This model does not support the `safeguards` field.")
			return
		}
		// A model the caller may not use falls through to dispatchError's
		// not-found, like any other front door; only a missing native node is
		// an outage.
		//
		// 调用方不能使用的模型与其他前门一样落到 dispatchError 的 not-found；只有缺少
		// 原生节点才算故障。
		if errors.Is(err, scheduler.ErrNoCapableNode) && !errors.Is(err, scheduler.ErrModelNotAllowed) {
			required := string(runtime.CapabilityMessages)
			if len(req.Safeguards) > 0 {
				required = string(runtime.CapabilityMessagesSafeguards)
			} else if native.Native {
				required = string(runtime.CapabilityMessagesNative)
			}
			if len(native.Headers) > 0 {
				required += ", " + string(runtime.CapabilityMessagesProtocolHeaders)
			}
			h.logger.Warn("dispatch failed", "request_id", requestIDFrom(r.Context()), "model", req.Model,
				"required_capabilities", required, "stage", "gateway_schedule", "status", 503, "code", "node_unavailable",
				"native", nativeProtocol, "guarded", len(req.Safeguards) > 0)
			fail(503, "api_error", "node_unavailable", "native Messages node unavailable: no eligible node for required capabilities "+required)
			return
		}
		record = messagesession.Record{TenantID: identity.TenantID, KeyID: principal, Model: req.Model, Candidate: candidate}
		if candidate.Kind == runtime.KindAntigravity && out == nil && !started {
			writeOutputLimitWarning(w, candidate, "max_tokens")
		}
	}
	var diagnostics *nativeRoundDiagnostics
	if nativeProtocol && record.Candidate.Kind == runtime.KindClaude {
		diagnostics = &nativeRoundDiagnostics{}
		defer diagnostics.log(h.logger, requestIDFrom(r.Context()), req)
	}
	if err != nil {
		committed = !messagesNotApplied(err)
		dispatchError(err)
		return
	}
	receiver := startStreamReceiver(stream, cancel)
	defer receiver.stop()
	response := make(map[string]any)
	var content []anthropicContentBlockJSON
	var originalContent []map[string]json.RawMessage
	// pending holds the text of each block while a non-streaming response is
	// being aggregated, so a long block is built in linear time and copied
	// into content once at message_stop. A streaming response never reads
	// the aggregate (finish only reads it when stream is false), so it keeps
	// no text at all.
	//
	// pending 在聚合非流式响应期间保存每个块的文本，使长块以线性时间构建，并在
	// message_stop 时一次性拷入 content。流式响应从不读取聚合结果（finish 只在 stream
	// 为 false 时读取），因此完全不保留文本。
	var pending []*blockText
	var calls []string
	var usage runtime.Usage
	stopped := false
	var pendingStop json.RawMessage
	remaining := nativeResponseBudget(maxNativeResponseBytes)
	// lastEvent is the type of the last event that parsed, so a failure log
	// shows how far the stream got (a failure while handling an event names
	// that event).
	// lastEvent 是最后一个解析成功的事件类型，失败日志据此显示流走到了哪一步（处理某个事件
	// 时失败则为该事件）。
	lastEvent := ""
	// streamFailed adds the last upstream event and the internal cause to
	// service logs. Request search receives the closed stream outcome.
	// streamFailed 在服务日志中补充最后一个上游事件与内部原因。请求检索只接收固定的流终态。
	streamFailed := func(message string, cause error) {
		observed.fail(cause)
		attrs := []any{"reason", message, "request_id", requestIDFrom(r.Context()), "model", req.Model,
			"node_id", record.Candidate.NodeID, "runtime_id", record.Candidate.RuntimeID,
			"last_event", lastEvent, "received", received, "stream", req.Stream}
		if cause != nil {
			attrs = append(attrs, "failure_class", runtime.ClassifyTransportError(cause))
		}
		// A client that left (Esc in Claude Code, a closed tab) is not a
		// relay fault, so it does not warn.
		// 客户端主动离开（Claude Code 中按 Esc、关闭页面）不是转发故障，因此不记 WARN。
		level := slog.LevelWarn
		if r.Context().Err() != nil {
			level = slog.LevelDebug
		}
		h.logger.Log(r.Context(), level, "native Messages relay failed", attrs...)
		fail(502, "api_error", "upstream_protocol", message)
	}
	protocolError := func(message string) { streamFailed(message, nil) }
	for {
		item, err := receiver.next(h.clock, ping)
		if err == io.EOF {
			if !stopped {
				err = errors.New("Messages stream ended before message_stop")
			} else {
				if pendingStop != nil {
					if _, err := fmt.Fprintf(w, "event: message_stop\ndata: %s\n\n", pendingStop); err != nil {
						return
					}
					if http.NewResponseController(w).Flush() != nil {
						return
					}
				}
				endpoint := UsageEndpointAnthropicMessages
				if out != nil {
					out.finish(response, content, usage, req.Stream)
					endpoint, _ = out.endpoints()
				} else if !req.Stream {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(response)
				}
				if diagnostics != nil {
					diagnostics.complete = true
					rawUsage, _ := response["usage"].(map[string]any)
					diagnostics.cache = nativeCacheDiagnostics(rawUsage)
				}
				observed.end(streamCompleted)
				if passthrough && record.Candidate.Kind == runtime.KindClaude && identity.ClaudePromptCacheTTL == pricing.PromptCacheTTL1h &&
					usage.Details[pricing.MeterCacheWrite1h] > 0 {
					usage.Attributes = map[string]string{pricing.AttrClaudePromptCacheTTL: pricing.PromptCacheTTL1h}
				}
				h.recordUsageOn(r.Context(), record.Candidate, usage, time.Since(start), endpoint, req.Model)
				return
			}
		}
		if err != nil {
			if runtime.MessagesRejectionReason(err) == "tool_round_limit" {
				fail(400, "invalid_request_error", "tool_round_limit", "too many tool calls in one bridge round")
				return
			}
			var re *runtime.RuntimeError
			// A committed SSE response retains its status. Preserve the safe
			// failure type in the single terminal event, without retrying.
			// SSE 开始后仅发送一次分类错误，保留已发送的内容。
			if !received || (errors.As(err, &re) && (re.Kind == runtime.KindClaude || record.Candidate.Kind == runtime.KindClaude || runtime.IsManagedCLI(record.Candidate.Kind))) {
				committed = committed || !messagesNotApplied(err)
				dispatchError(err)
			} else if !upstreamFail(err) {
				streamFailed("native Messages stream failed", err)
			}
			return
		}
		committed = true
		applyUpstreamHeader(item.Header)
		if !remaining.take(len(item.JSON)) {
			protocolError("native Messages response size limit exceeded")
			return
		}
		var event nativeMessagesEvent
		decodeErr := json.Unmarshal(item.JSON, &event)
		if stopped || event.Type == "" {
			protocolError("invalid native Messages event")
			return
		}
		if decodeErr != nil {
			switch event.Type {
			case "message_start", "content_block_start", "content_block_delta", "content_block_stop", "message_delta", "message_stop", "error":
				protocolError("invalid native Messages event")
				return
			}
		}
		if event.Type == "message_stop" && record.Candidate.Kind == runtime.KindClaudeCodeAgent && cacheprefix.Valid(item.CachePrefix) {
			usage.CachePrefix = item.CachePrefix
		}
		lastEvent = event.Type
		data := item.JSON
		known := true
		effectiveContent := false
		switch event.Type {
		case "message_start":
			if event.Message == nil || len(response) != 0 {
				protocolError("invalid native Messages event")
				return
			}
			response = event.Message
			response["model"] = req.Model
			var obj map[string]any
			_ = json.Unmarshal(data, &obj)
			obj["message"] = response
			data, _ = json.Marshal(obj)
			if value, ok := response["usage"].(map[string]any); ok {
				// Cache reads and writes are input too; the Messages API
				// reports them beside input_tokens.
				// 缓存读取与写入同样是输入；Messages API 把它们放在 input_tokens 旁边报告。
				if counted, err := nativeMessagesUsage(value, false); err == nil {
					usage = counted
				}
			}
		case "content_block_start":
			if event.Index != len(content) {
				protocolError("invalid native Messages block index")
				return
			}
			content = append(content, event.Block)
			if !req.Stream {
				pending = append(pending, newBlockText(event.Block))
			}
			if nativeProtocol {
				var raw struct {
					Block map[string]json.RawMessage `json:"content_block"`
				}
				_ = json.Unmarshal(item.JSON, &raw)
				originalContent = append(originalContent, raw.Block)
			}
			if event.Block.Type == "tool_use" {
				if !nativeProtocol && record.Candidate.Kind == runtime.KindClaude && len(calls) >= runtime.MaxBridgeToolsPerRound {
					fail(400, "invalid_request_error", "tool_round_limit", "too many tool calls in one bridge round")
					return
				}
				calls = append(calls, event.Block.ID)
				if diagnostics != nil {
					diagnostics.calls = len(calls)
				}
			}
			// The event is written below before the next heartbeat can run.
			// 该事件在下面写出，之后下一次心跳才可能执行。
			openIndex, openType = event.Index, event.Block.Type
			switch event.Block.Type {
			case "text":
				effectiveContent = event.Block.Text != ""
			case "thinking":
				effectiveContent = event.Block.Thinking != nil && *event.Block.Thinking != ""
			case "tool_use", "server_tool_use":
				effectiveContent = event.Block.Name != "" || event.Block.ID != ""
			}
		case "content_block_delta":
			if event.Index < 0 || event.Index >= len(content) {
				protocolError("invalid native Messages block index")
				return
			}
			// Both merges ignore every other delta type, so the (re-parsing)
			// calls are made only for the types they act on.
			//
			// 两个合并函数都会忽略其他增量类型，因此只对它们处理的类型才调用（它们会重新解析文档）。
			if nativeProtocol && event.Delta.Type == "citations_delta" && runtime.MergeMessagesCitation(originalContent[event.Index], item.JSON) != nil {
				protocolError("invalid native Messages citation")
				return
			}
			if nativeProtocol && event.Delta.Type == "compaction_delta" && runtime.MergeMessagesCompaction(originalContent[event.Index], item.JSON) != nil {
				protocolError("invalid native Messages compaction")
				return
			}
			if !req.Stream {
				pending[event.Index].apply(&content[event.Index], event.Delta.Type, event.Delta.Text, event.Delta.Thinking, event.Delta.Signature, event.Delta.PartialJSON)
			}
			switch event.Delta.Type {
			case "text_delta":
				effectiveContent = event.Delta.Text != ""
			case "thinking_delta":
				effectiveContent = event.Delta.Thinking != ""
			case "input_json_delta":
				effectiveContent = event.Delta.PartialJSON != ""
			}
		case "content_block_stop":
			openIndex, openType = -1, ""
		case "message_delta":
			response["stop_reason"] = event.Delta.StopReason
			if nativeProtocol && runtime.MergeMessagesResponseDelta(response, item.JSON) != nil {
				protocolError("invalid native Messages delta")
				return
			}
			if len(event.Delta.Safeguards) > 0 {
				response["safeguard_results"] = event.Delta.Safeguards
			}
			if event.Delta.StopSequence != "" {
				response["stop_sequence"] = event.Delta.StopSequence
			}
			prior, _ := response["usage"].(map[string]any)
			if prior == nil {
				protocolError("invalid native Messages usage")
				return
			}
			for k, v := range event.Usage {
				prior[k] = v
			}
			response["usage"] = prior
			if n, ok := event.Usage["output_tokens"].(float64); ok {
				usage.CompletionTokens = int(n)
			}
			usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
			if nativeProtocol {
				usage, err = nativeMessagesBilledUsage(prior)
				if err != nil {
					protocolError("invalid native Messages usage")
					return
				}
			} else if counted, countErr := nativeMessagesUsage(prior, false); countErr == nil {
				usage = counted
			}
		case "message_stop":
			if !req.Stream {
				for i, text := range pending {
					text.fill(&content[i])
				}
				for _, block := range content {
					if len(block.Input) > 0 && !json.Valid(block.Input) {
						protocolError("native Messages ended with incomplete tool input")
						return
					}
				}
			}
			if len(calls) > 0 && !nativeProtocol && record.Candidate.Kind != runtime.KindAntigravity {
				record.IDs = calls
				if h.messagesSessions.Publish(r.Context(), record) != nil {
					fail(503, "api_error", "session_unavailable", "Messages continuation storage unavailable")
					return
				}
			}
			stopped = true
			if req.Stream && nativeProtocol && record.Candidate.Kind == runtime.KindClaude && out == nil {
				// A terminal tunnel error may follow the last model event.
				// 等隧道确认成功才发送结束帧，避免先报成功再报错。
				if len(response) == 0 {
					protocolError("native Messages stopped before message_start")
					return
				}
				pendingStop = bytes.Clone(data)
				continue
			}
			response["content"] = content
			if nativeProtocol && !req.Stream {
				for i, block := range content {
					data, _ := json.Marshal(block)
					var accumulated map[string]json.RawMessage
					_ = json.Unmarshal(data, &accumulated)
					for key, value := range accumulated {
						if block.Type == "compaction" && key == "content" {
							continue // already merged from the native delta / 已由原生增量合并
						}
						originalContent[i][key] = value
					}
				}
				response["content"] = originalContent
			}
		case "error":
			if record.Candidate.Kind == runtime.KindClaude {
				// Older nodes can relay an error frame. Never echo its body.
				kind, _ := runtime.UpstreamErrorDetail(item.JSON)
				status := runtime.UpstreamErrorStatus(kind)
				code := runtime.ErrorUpstream
				switch status {
				case 429:
					code = runtime.ErrorRateLimited
				case 400, 413:
					code = runtime.ErrorCapability
				case 504:
					code = runtime.ErrorTimeout
				}
				failure := &runtime.RuntimeError{Code: code, Kind: runtime.KindClaude, RuntimeID: record.Candidate.RuntimeID, Operation: "messages", StatusCode: status}
				if status == 413 {
					failure.Message = "capability_rejected: prompt_too_long"
				} else if status == 400 {
					failure.Message = "capability_rejected: invalid_request"
				}
				dispatchError(failure)
				return
			}
			// The Agent turns an upstream error event into a failed round that
			// carries the upstream document, so this event arrives only from an
			// Agent that relays it as is. A valid upstream document is passed
			// through the same way, keeping the upstream's own error type
			// (overloaded_error and so on) that clients decide retries by.
			// Agent 会把上游 error 事件转为携带上游文档的失败回合，因此只有原样转发它的 Agent
			// 才会送来这个事件。有效的上游文档以同样方式透传，保留客户端据以决定重试的上游
			// 错误类型（overloaded_error 等）。
			if runtime.ValidUpstreamErrorBody(item.JSON) {
				errType, _ := runtime.UpstreamErrorDetail(item.JSON)
				upstream := &runtime.RuntimeError{Code: runtime.ErrorUpstream, RuntimeID: record.Candidate.RuntimeID, Operation: "messages",
					Message:  "upstream error event: " + errType,
					Upstream: &runtime.UpstreamResponse{StatusCode: runtime.UpstreamErrorStatus(errType), Body: item.JSON}}
				if upstreamFail(upstream) {
					return
				}
			}
			protocolError("native Messages stream failed")
			return
		default:
			lastEvent = "extension"
			known = false
			if !validAnthropicEventName(event.Type) || (!nativeProtocol && event.Type != "ping") {
				protocolError("unsupported native Messages event")
				return
			}
			if !req.Stream || out != nil {
				continue
			}
			if bytes.ContainsAny(data, "\r\n") {
				var compact bytes.Buffer
				if json.Compact(&compact, data) != nil {
					protocolError("invalid native Messages event")
					return
				}
				data = compact.Bytes()
			}
		}
		if diagnostics != nil && effectiveContent && diagnostics.firstContent == 0 {
			diagnostics.firstContent = time.Since(start)
		}
		if req.Stream {
			if out != nil {
				if err := out.event(&event); err != nil {
					return
				}
				if !received && out.streaming() {
					_, metric := out.endpoints()
					h.logTTFT(r, req.Model, record.Candidate.NodeID, start, true)
					h.metrics.TTFT(metric, time.Since(start))
					received = true
				}
				started = out.streaming()
				continue
			}
			if !started {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Cache-Control", "no-cache")
				started = true
			}
			if known && !received {
				h.logTTFT(r, req.Model, record.Candidate.NodeID, start, true)
				received = true
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Type, data); err != nil {
				return
			}
			if http.NewResponseController(w).Flush() != nil {
				return
			}
			if effectiveContent {
				observed.content()
			}
		}
	}
}

func validAnthropicEventName(name string) bool {
	return len(name) > 0 && len(name) <= 128 && strings.IndexFunc(name, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.')
	}) == -1
}

// blockText accumulates the streamed text of one content block with
// amortised linear cost. The Builders start from the block's initial values,
// and the thinking and signature flags stay false until a delta (or the block
// itself) sets them, because those fields are written out only once present.
//
// blockText 以摊销线性的代价累积一个内容块的流式文本。Builder 从块的初始值开始，
// thinking 与 signature 标志在增量（或块本身）设置它们之前保持 false，因为这些字段只有
// 出现过才会被写出。
type blockText struct {
	text, thinking, signature strings.Builder
	hasThinking, hasSignature bool
	hasInputDelta             bool
}

func newBlockText(block anthropicContentBlockJSON) *blockText {
	b := &blockText{}
	b.text.WriteString(block.Text)
	if block.Thinking != nil {
		b.hasThinking = true
		b.thinking.WriteString(*block.Thinking)
	}
	if block.Signature != nil {
		b.hasSignature = true
		b.signature.WriteString(*block.Signature)
	}
	return b
}

// apply adds one delta to the block; tool input is appended to the block
// directly, since a []byte append is already amortised linear.
//
// apply 把一个增量加到块上；工具入参直接追加到块上，因为 []byte 的 append 本就是摊销线性的。
func (b *blockText) apply(block *anthropicContentBlockJSON, deltaType, text, thinking, signature, partialJSON string) {
	switch deltaType {
	case "text_delta":
		b.text.WriteString(text)
	case "thinking_delta":
		b.hasThinking = true
		b.thinking.WriteString(thinking)
	case "signature_delta":
		b.hasSignature = true
		b.signature.WriteString(signature)
	case "input_json_delta":
		if partialJSON == "" {
			return
		}
		if !b.hasInputDelta && emptyToolInput(block.Input) {
			block.Input = nil
		}
		b.hasInputDelta = true
		block.Input = append(block.Input, partialJSON...)
	}
}

// fill copies the accumulated text into block.
//
// fill 把累积的文本拷入 block。
func (b *blockText) fill(block *anthropicContentBlockJSON) {
	block.Text = b.text.String()
	if b.hasThinking {
		thinking := b.thinking.String()
		block.Thinking = &thinking
	}
	if b.hasSignature {
		signature := b.signature.String()
		block.Signature = &signature
	}
}

func messagesNotApplied(err error) bool {
	var failure *runtime.RuntimeError
	if !errors.As(err, &failure) || failure.ToolDelivery == runtime.ToolApplied {
		return false
	}
	// An explicit receipt holds for any code, such as an attachment conversion
	// failure at admission, which the Agent reports before any delivery.
	// 明确的未应用回执对任何错误码都成立，例如 Agent 在投递前的准入阶段转换附件失败。
	if failure.ToolDelivery == runtime.ToolNotApplied {
		return true
	}
	if failure.Code == runtime.ErrorRateLimited {
		// Old Agents cannot confirm non-delivery. Do not replay an uncertain call.
		// 老节点不能确认是否已投递，禁止重放。
		return failure.ToolDelivery == runtime.ToolNotApplied
	}
	return failure.Code == runtime.ErrorInvalidConfig || failure.Code == runtime.ErrorCapability || failure.Code == runtime.ErrorBackpressure
}

// continuationLost reports whether a continuation's node answered that it no
// longer holds the CLI session — the Agent restarted, the session expired, or
// the runtime is shutting down. The lease is then consumed, never restored.
//
// continuationLost 判断续接所在节点是否答复已不再持有该 CLI 会话——Agent 重启、会话
// 过期或运行时正在关闭。此时租约被消费，不会恢复。
func continuationLost(err error) bool {
	var failure *runtime.RuntimeError
	return errors.As(err, &failure) && failure.Code == runtime.ErrorClosed
}

// Explicit conversation keys win. Without one, hash the first user turn
// within a principal and public model. This is a routing hint, never authority.
func messagesCacheContext(ctx context.Context, tenant, principal string, req anthropicMessagesRequest) context.Context {
	if scheduler.CacheSession(ctx) != nil || len(req.Messages) == 0 || req.Messages[0].Role != "user" {
		return ctx
	}
	digest := sha256.Sum256(req.Messages[0].Content)
	return scheduler.WithSessionKey(ctx, "messages\x00"+tenant+"\x00"+principal+"\x00"+req.Model+"\x00"+string(digest[:]))
}
