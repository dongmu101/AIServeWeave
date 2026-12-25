// Package claudecode provides locally authenticated Claude Code Messages inference.
// Package claudecode 提供使用本机登录状态的 Claude Code Messages 推理。
package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	"AIServeWeave/common/idgen"
	"AIServeWeave/common/reqid"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
	"AIServeWeave/service/aiServeWeaveAgent/attachments"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliphase"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

// Runtime owns bounded CLI sessions; callers execute all requested tools.
// Runtime 管理有界的 CLI 会话；所有请求的工具均由调用方执行。
type Runtime struct {
	cfg      runtime.Config
	bridge   *messagesBridge
	root     context.Context
	cancel   context.CancelFunc
	modelsMu sync.RWMutex
	models   map[string]struct{}
	logger   *slog.Logger
	// metrics receives each native round's phase timings; nil records nothing.
	// metrics 接收每个原生回合的阶段耗时；为 nil 时不记录。
	metrics runtime.Metrics
	// quota is the Dependencies whose QuotaGuard Messages asks before each
	// turn (QuotaHold); without a guard nothing is held.
	// quota 是 Messages 在每个回合之前询问其 QuotaGuard 的 Dependencies（QuotaHold）；
	// 没有守卫时不搁置任何东西。
	quota runtime.Dependencies
}

var _ runtime.MessagesRuntime = (*Runtime)(nil)

// New constructs a locally declared Claude adapter without launching a process.
// New 构造本地声明的 Claude 适配器，不启动进程。
func New(cfg runtime.Config, deps runtime.Dependencies) (runtime.Runtime, error) {
	return NewFactory("claude")(cfg, deps)
}

// NewFactory binds an executable supplied by local administration only.
// NewFactory 绑定仅由本地管理员提供的可执行文件。
func NewFactory(executable string) runtime.Factory {
	return NewFactoryWithAttachments(executable, nil)
}

// NewFactoryWithAttachments binds shared, locally configured converters.
// NewFactoryWithAttachments 绑定共享、仅由本地配置的附件转换器。
func NewFactoryWithAttachments(executable string, processor *attachments.Processor) runtime.Factory {
	return func(cfg runtime.Config, deps runtime.Dependencies) (runtime.Runtime, error) {
		cfg = cfg.Normalize()
		if err := cfg.Validate(); err != nil {
			return nil, err
		}
		if cfg.Kind != runtime.KindClaude || executable == "" || deps.Clock == nil {
			return nil, claudeError(runtime.ErrorInvalidConfig)
		}
		cfg.MaxConcurrent = cliprocess.AccountConcurrency(cfg.MaxConcurrent)
		root, cancel := context.WithCancel(context.Background())
		bridge := newMessagesBridge(executable, "sonnet", nil, deps.Clock)
		bridge.account = guardFor(cfg.AccountDir)
		if processor != nil {
			bridge.processor = processor
		}
		bridge.capacity = cfg.MaxConcurrent
		bridge.metrics, bridge.runtimeID = deps.Metrics, cfg.ID
		if deps.Quota != nil {
			id := cfg.ID
			bridge.quotaNotice = func() { deps.NoticeQuota(id) }
			bridge.quotaRefused = func(model string, resetsAt time.Time) { deps.QuotaRefused(id, model, resetsAt) }
		}
		bridge.env = withAccountDir(cliEnvironment(os.Environ(), cfg.EnableCLITelemetry), cfg.AccountDir)
		logger := deps.Logger
		if logger == nil {
			logger = slog.Default()
		}
		bridge.account.bindLogger(logger, cfg.ID)
		return &Runtime{cfg: cfg, bridge: bridge, root: root, cancel: cancel, logger: logger, metrics: deps.Metrics, quota: deps}, nil
	}
}

// maxSessions bounds resident CLI processes even when max_concurrent is
// configured as unlimited. A session may wait hours for tool results.
//
// maxSessions 限制常驻 CLI 进程数，包含 max_concurrent 配置为不限并发的情况。
// 每个会话都可能等待工具结果数小时。
const maxSessions = runtime.MaxCLIAccountConcurrency

func claudeError(code runtime.ErrorCode) error {
	return &runtime.RuntimeError{Code: code, Kind: runtime.KindClaude, Operation: "messages", Message: "Claude Messages operation failed: " + string(code)}
}

// Descriptor returns non-secret identity and the bounded process capacity.
// Descriptor 返回不含凭据的身份与有界进程容量。
func (r *Runtime) Descriptor() runtime.Descriptor {
	return runtime.Descriptor{ID: r.cfg.ID, Kind: runtime.KindClaude, MaxConcurrent: r.cfg.MaxConcurrent}
}

// Close cancels and reaps every session and authentication check.
// Close 取消并回收全部会话及认证检查。
func (r *Runtime) Close() error { r.cancel(); r.bridge.close(); return nil }

func (r *Runtime) inspect(parent context.Context, discover bool) ([]string, error) {
	parent, release, err := r.bridge.account.beginCheck(parent)
	if err != nil {
		return nil, err
	}
	defer release()
	r.bridge.mu.Lock()
	if r.bridge.closed {
		r.bridge.mu.Unlock()
		return nil, claudeError(runtime.ErrorClosed)
	}
	r.bridge.wg.Add(1)
	r.bridge.mu.Unlock()
	defer r.bridge.wg.Done()
	ctx, cancel := context.WithCancel(parent)
	stopRoot := context.AfterFunc(r.root, cancel)
	timer, stopTimer := r.bridge.clock.NewTimer(r.cfg.ProbeTimeout)
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
		case <-timer:
			cancel()
		}
	}()
	defer func() { cancel(); stopRoot(); stopTimer(); <-done }()
	if _, err := r.bridge.account.checkLogin(ctx, r.bridge.program, r.bridge.cliEnv(), r.bridge.clock.Now()); err != nil {
		if errors.Is(err, errAccountRestricted) {
			r.bridge.account.restrict()
			return nil, loginRestricted()
		}
		return nil, claudeError(runtime.ErrorUnauthorized)
	}
	if !discover {
		return nil, nil
	}
	models, err := r.bridge.discoverModels(ctx)
	if errors.Is(err, errAccountRestricted) {
		r.bridge.account.restrict()
		return nil, loginRestricted()
	}
	if err != nil {
		var reason string
		switch {
		case errors.Is(err, errRequiredOption):
			reason = "cli_required_option_unavailable"
		case errors.Is(err, errCLIProtocol):
			reason = "cli_invalid_initialize_response"
		}
		if reason != "" {
			// The manager retains the last catalogue on a failed refresh.
			// 目录刷新失败时管理器保留旧目录，因此需要在本机阻止新进程。
			r.bridge.mu.Lock()
			r.bridge.incompatible = reason
			r.bridge.mu.Unlock()
		} else {
			reason = "cli_initialize_failed"
		}
		r.logger.Warn("Claude Code compatibility check failed", "runtime_id", r.cfg.ID, "reason", reason)
		return nil, &runtime.RuntimeError{Code: runtime.ErrorProtocol, Kind: runtime.KindClaude, RuntimeID: r.cfg.ID, Operation: "discover", Message: reason}
	}
	r.bridge.mu.Lock()
	r.bridge.incompatible = ""
	r.bridge.mu.Unlock()
	return models, nil
}

// claudeCapabilities is the runtime profile with cfg.CapabilityOverrides
// applied on top. Overriding anthropic_messages_native to unsupported keeps
// this node's unguarded requests on the compatibility bridge.
//
// claudeCapabilities 是运行时自身声明的能力，再叠加 cfg.CapabilityOverrides。把
// anthropic_messages_native 覆盖为 unsupported 后，本节点不带 safeguards 的请求继续走兼容桥接。
func claudeCapabilities(cfg runtime.Config) runtime.CapabilitySet {
	profile := runtime.CapabilitySet{
		runtime.CapabilityMessages:                {Capability: runtime.CapabilityMessages, Level: runtime.SupportSupported, Source: runtime.SourceRuntimeProfile, Detail: "local Claude Code Messages sessions"},
		runtime.CapabilityMessagesNative:          {Capability: runtime.CapabilityMessagesNative, Level: runtime.SupportSupported, Source: runtime.SourceRuntimeProfile, Detail: "structured Messages via Claude Code CLI settings"},
		runtime.CapabilityMessagesSafeguards:      {Capability: runtime.CapabilityMessagesSafeguards, Level: runtime.SupportSupported, Source: runtime.SourceRuntimeProfile, Detail: "Claude Code native safeguards"},
		runtime.CapabilityMessagesProtocolHeaders: {Capability: runtime.CapabilityMessagesProtocolHeaders, Level: runtime.SupportSupported, Source: runtime.SourceRuntimeProfile, Detail: "accepts native protocol headers and strips extensions for Claude client privacy"},
	}
	overrides := make(runtime.CapabilitySet, len(cfg.CapabilityOverrides))
	for capability, level := range cfg.CapabilityOverrides {
		if capability == runtime.CapabilityMessagesTokenCount {
			continue // The subscription CLI has no count-only operation.
		}
		overrides[capability] = runtime.CapabilityEvidence{Capability: capability, Level: level, Source: runtime.SourceConfigOverride, Detail: "declared by runtime configuration"}
	}
	return runtime.Merge(profile, overrides)
}

// Probe verifies native subscription login without spending model quota.
// Probe 验证原生订阅登录，不消耗模型额度。
func (r *Runtime) Probe(ctx context.Context) (runtime.ProbeResult, error) {
	_, err := r.inspect(ctx, false)
	return runtime.ProbeResult{Kind: runtime.KindClaude, IdentityVerified: err == nil, ProbedAt: r.bridge.clock.Now()}, err
}

func cliUnavailable(reason string) error {
	return &runtime.RuntimeError{Code: runtime.ErrorClosed, Kind: runtime.KindClaude, Operation: "messages", Message: reason, Retryable: true}
}

// Health verifies that the local subscription login remains available.
// Health 验证本机订阅登录仍可用。
func (r *Runtime) Health(ctx context.Context) (runtime.HealthReport, error) {
	_, err := r.inspect(ctx, false)
	if errors.Is(err, errCapacity) {
		err = nil // Skip the probe when there is no free slot.
	}
	r.bridge.mu.Lock()
	if err == nil && r.bridge.incompatible != "" {
		err = cliUnavailable(r.bridge.incompatible)
	}
	r.bridge.mu.Unlock()
	state := runtime.StateHealthy
	if err != nil {
		state = runtime.StateUnhealthy
	}
	return runtime.HealthReport{State: state, CheckedAt: r.bridge.clock.Now()}, err
}

// Discover reads the CLI model catalogue without inference and publishes
// Messages capability and the CLI version reported by `claude --version`;
// Version stays empty when the CLI does not report one.
//
// Discover 不执行推理，读取 CLI 模型目录，发布 Messages 能力以及 `claude --version`
// 报告的 CLI 版本；CLI 未报告版本时 Version 留空。
func (r *Runtime) Discover(ctx context.Context) (runtime.Discovery, error) {
	models, err := r.inspect(ctx, true)
	if err != nil {
		return runtime.Discovery{}, err
	}
	r.modelsMu.Lock()
	r.models = make(map[string]struct{}, len(models))
	for _, id := range models {
		r.models[id] = struct{}{}
	}
	r.modelsMu.Unlock()
	caps := claudeCapabilities(r.cfg)
	list := make([]runtime.Model, 0, len(models))
	for i, id := range models {
		list = append(list, runtime.Model{ID: id, DisplayName: id, DisplayOrder: uint32(i + 1), Capabilities: caps})
	}
	var version string
	if checkCtx, release, err := r.bridge.account.beginCheck(ctx); err == nil {
		version = cliprocess.Version(checkCtx, r.bridge.program, r.bridge.env)
		release()
	}
	r.logger.Debug("Claude Code compatibility check passed", "runtime_id", r.cfg.ID, "cli_version", version, "permission_prompts_none", r.bridge.noPermissionPrompts.Load())
	return runtime.Discovery{Version: version, Capabilities: caps, Models: list, DiscoveredAt: r.bridge.clock.Now()}, nil
}

type nativeItem struct {
	event runtime.MessagesEvent
	err   error
}
type nativeStream struct {
	ctx                         context.Context
	cancel                      context.CancelFunc
	s                           *messagesSession
	items                       chan nativeItem
	done                        chan struct{}
	mu                          sync.Mutex
	complete, committed, closed bool
}

// Messages validates native semantics and preserves an existing owned tool session.
// Messages 校验原生语义，并保留已归属的工具会话。
func (r *Runtime) Messages(parent context.Context, req runtime.MessagesRequest) (runtime.Stream[runtime.MessagesEvent], error) {
	if req.ValidateProtocol() != nil {
		return nil, r.rejectMessages(parent, runtime.ErrorCapability, "invalid_protocol_selectors", nil)
	}
	if req.TenantID == "" || req.KeyID == "" || len(req.TenantID) > 256 || len(req.KeyID) > 256 {
		return nil, r.rejectMessages(parent, runtime.ErrorInvalidConfig, "invalid_principal", nil)
	}
	if len(req.JSON) > tunnelwire.MaxMessagesJSONBytes {
		return nil, r.rejectMessages(parent, runtime.ErrorInvalidConfig, "request_too_large", nil)
	}
	if !r.bridge.account.restrictedAt().IsZero() {
		return nil, accountHeld()
	}
	req, err := req.ForClaudeCLI()
	if err != nil {
		return nil, r.rejectMessages(parent, runtime.ErrorCapability, "unsupported_request_shape", err)
	}
	var parsed messagesRequest
	if decodeMessagesRequest(req.JSON, req.Native, &parsed) != nil {
		return nil, r.rejectMessages(parent, runtime.ErrorCapability, "unsupported_request_shape", nil)
	}
	parsed.Model = req.Model
	parsed.apiVersion, parsed.betaFeatures = req.APIVersion, req.BetaFeatures
	r.modelsMu.RLock()
	_, known := r.models[req.Model]
	r.modelsMu.RUnlock()
	if !known {
		return nil, r.rejectMessages(parent, runtime.ErrorCapability, "unknown_model", nil)
	}
	if err := parsed.validate(req.Model); err != nil {
		if reason, ok := err.(runtime.Claude56Error); ok {
			return nil, &runtime.RuntimeError{Code: runtime.ErrorInvalidConfig, Kind: runtime.KindClaude, RuntimeID: r.cfg.ID, Operation: "messages", Message: reason.Error()}
		}
		return nil, r.rejectMessages(parent, runtime.ErrorCapability, "unsupported_request_config", nil)
	}
	started := r.bridge.clock.Now()
	recovery, _ := r.quota.Quota.(runtime.QuotaRecovery)
	if recovery != nil {
		if wait, reason := recovery.HoldDetails(r.cfg.ID, req.Model); wait > 0 {
			return nil, r.quotaHeld(parent, req.Model, wait, reason)
		}
	} else if wait, held := r.quota.QuotaHold(r.cfg.ID, req.Model); held {
		return nil, r.quotaHeld(parent, req.Model, wait, "quota_hold")
	}
	parsed.cliModel = req.Model
	s, err := r.bridge.acquireContext(parent, principal{req.TenantID, req.KeyID}, parsed)
	if err != nil {
		var attachment *attachmentFailure
		if errors.As(err, &attachment) {
			// Admission fails before any result reaches a session.
			// 准入失败发生在任何结果进入会话之前。
			failure := r.attachmentError(r.logger, err).(*runtime.RuntimeError)
			failure.ToolDelivery = runtime.ToolNotApplied
			return nil, failure
		}
		if _, ok := err.(*runtime.RuntimeError); ok {
			return nil, err
		}
		code := runtime.ErrorInvalidConfig
		reason := "session_rejected"
		switch {
		case errors.Is(err, errCapacity):
			code = runtime.ErrorBackpressure
			reason = "capacity"
			r.bridge.countEvent("capacity_rejected")
		case errors.Is(err, errClosed):
			// Closing is not a caller mistake, and a new session may try another node.
			// 正在关闭不是调用方的错误，新会话可以换节点。
			code = runtime.ErrorClosed
			reason = "closed"
		}
		return nil, r.rejectMessages(parent, code, reason, err)
	}
	ctx, cancel := context.WithCancel(parent)
	stopRoot := context.AfterFunc(r.root, cancel)
	r.bridge.mu.Lock()
	if r.bridge.closed {
		r.bridge.mu.Unlock()
		stopRoot()
		cancel()
		s.cancel()
		return nil, claudeError(runtime.ErrorClosed)
	}
	r.bridge.wg.Add(1)
	r.bridge.mu.Unlock()
	out := &nativeStream{ctx: ctx, cancel: cancel, s: s, items: make(chan nativeItem), done: make(chan struct{})}
	go func() {
		defer r.bridge.wg.Done()
		defer stopRoot()
		defer close(out.done)
		defer close(out.items)
		diagnostics := newMessagesRoundDiagnostics(parsed.isNative(), len(parsed.Safeguards) > 0)
		fields := []any{"request_id", reqid.FromContext(parent), "round_id", idgen.New(), "model", req.Model, "message_path", diagnostics.path}
		logger := r.logger.With(fields...)
		logger.Info("Claude Messages round started", "runtime_id", r.cfg.ID, "request_bytes", len(req.JSON))
		writer := &nativeWriter{stream: out, header: make(http.Header), status: 200, diagnostics: diagnostics}
		err := r.bridge.respond(ctx, writer, s, true)
		if err == nil && ctx.Err() == nil && recovery != nil {
			recovery.Succeeded(r.cfg.ID, req.Model, started)
		}
		outcome := "completed"
		if err != nil {
			outcome = "failed"
			if ctx.Err() != nil {
				outcome = "canceled"
			}
		}
		finished := []any{"runtime_id", r.cfg.ID, "outcome", outcome, "safeguard_status", diagnostics.status}
		if ignored := s.ignoredEvents.Load(); ignored > 0 {
			finished = append(finished, "ignored_cli_events", ignored)
		}
		// A bridge process can span several rounds. Its timings and tool
		// delivery acknowledgement belong to this round only.
		// 进程可跨回合，耗时与工具投递状态仅属于当前回合。
		if parsed.isNative() {
			finished = append(finished, parsed.inputSize.attrs(&parsed, s.nativeSettingsBytes.Load())...)
		}
		finished = append(finished, s.phases.LogAttrs()...)
		finished = s.reportBridge(r.metrics, r.cfg.ID, finished)
		stats := s.takeStats()
		finished = stats.report(r.metrics, r.cfg.ID, finished)
		s.phases.Observe(r.metrics, r.cfg.ID, runtime.KindClaude)
		logger.Info("Claude Messages round finished", finished...)
		s.mu.Lock()
		delivery := s.toolDelivery
		s.busy = false
		keep := err == nil && s.waiting && !s.request.isNative()
		s.mu.Unlock()
		if !keep {
			s.cancel()
			<-s.done
		}
		runtime.RecordRequestTiming(parent, runtime.RequestTiming{
			ClaudeCLI:        r.bridge.clock.Now().Sub(started),
			ClaudeRetries:    stats.count,
			ClaudeRetryDelay: stats.delay,
		})
		if err != nil {
			if runtime.MessagesRejectionReason(err) == "context_management" {
				_, provided := parsed.nativeDocument["context_management"]
				fields = append(fields, "context_management_provided", provided)
			}
			failure := r.roundError(err, fields...)
			if delivery != runtime.ToolDeliveryUnknown && failure != nil {
				var re *runtime.RuntimeError
				if errors.As(failure, &re) {
					copy := *re
					copy.ToolDelivery = delivery
					failure = &copy
				}
			}
			if ctx.Err() == nil {
				select {
				case out.items <- nativeItem{err: failure}:
				case <-ctx.Done():
				}
			}
		}
	}()
	return out, nil
}

// roundError reports a failed round. A quota rejection becomes a retryable
// rate_limited carrying how long until the limit resets, so the Gateway can
// return Retry-After without dispatching the same request again;
// local CLI setup, isolation, stream and result failures are backend failures;
// an expired session timer is a timeout. Other failures retain their protocol
// classification with details withheld.
//
// roundError 报告一个失败的回合。额度拒绝成为可重试的 rate_limited，并携带距限额重置
// 还有多久，让 Gateway 传回 Retry-After 并停止本次派发；
// 本机 CLI 的设置、隔离、流与结果失败按后端失败报告，会话计时器到期按超时报告，其他失败仍保留
// 隐去细节的协议错误分类。
func (r *Runtime) roundError(err error, fields ...any) error {
	logger := r.logger.With(fields...)
	if errors.Is(err, errAccountRestricted) {
		return accountHeld()
	}
	if message := runtime.MessagesRejectionMessage(err); message != "" {
		var failure *runtime.RuntimeError
		_ = errors.As(err, &failure)
		logger.Warn("Claude Messages round failed", "runtime_id", r.cfg.ID, "reason", "capability_rejected",
			"rejection", runtime.MessagesRejectionReason(err), "status", failure.StatusCode)
		return &runtime.RuntimeError{Code: runtime.ErrorCapability, RuntimeID: r.cfg.ID, Kind: runtime.KindClaude, Operation: "messages", StatusCode: failure.StatusCode, Message: message}
	}
	var upstream *runtime.RuntimeError
	if errors.As(err, &upstream) && upstream.Kind == runtime.KindClaude && upstream.Operation == "messages" {
		if known, ok := nativeStatusError(upstream.StatusCode, "").(*runtime.RuntimeError); ok && known.Code == upstream.Code {
			known.RuntimeID = r.cfg.ID
			logger.Warn("Claude Messages round failed", "runtime_id", r.cfg.ID, "reason", known.Message, "status", known.StatusCode)
			return known
		}
	}
	if failure := r.attachmentError(logger, err); failure != nil {
		return failure
	}
	// Log only fixed categories and parser positions, never CLI output or errors supplied by it.
	// 仅记录固定分类与解析位置，不记录 CLI 输出或其中携带的任意错误文本。
	reason := "unknown"
	switch {
	case errors.Is(err, errCLIProtocol):
		reason = "cli_protocol"
	case errors.Is(err, errCLIResult):
		reason = "cli_result"
	case errors.Is(err, errCLIExit):
		reason = "cli_exit"
	case errors.Is(err, errMissingResult):
		reason = "missing_result"
	case errors.Is(err, errUnsafeTools):
		reason = "unsafe_tools"
	case errors.Is(err, errLoginRefreshBusy):
		reason = "login_refresh_busy"
	case errors.Is(err, errCLIStart):
		reason = "cli_start"
	case errors.Is(err, errProbeSetup):
		reason = "setup"
	case errors.Is(err, errCapacity):
		reason = "capacity"
	case errors.Is(err, context.Canceled):
		reason = "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		reason = "deadline_exceeded"
	}
	attrs := []any{"runtime_id", r.cfg.ID}
	var eventFailure *cliEventError
	if errors.As(err, &eventFailure) {
		attrs = append(attrs, "cli_event_line", eventFailure.line, "cli_event_error", eventFailure.reason)
		if eventFailure.toolKind != "" {
			attrs = append(attrs, "cli_event_tool_kind", eventFailure.toolKind, "cli_event_tool_in_history", eventFailure.toolInHistory)
		}
	}
	var startup *cliStartupFailure
	if errors.As(err, &startup) {
		attrs = append(attrs, "cli_startup_failure", startup.reason)
	}
	var stderr *cliStderrNote
	if errors.As(err, &stderr) {
		attrs = append(attrs, "cli_stderr", stderr.category)
	}
	var quota *quotaError
	var wait time.Duration
	limit := runtime.ClaudeTemporaryLimit
	if errors.As(err, &quota) {
		reason = "temporary_rate_limit"
		wait = quota.resetsAt.Sub(r.bridge.clock.Now())
		if wait > 0 {
			limit, reason = runtime.ClaudeResetLimit, "upstream_rate_limit"
		} else {
			// The guard already recorded this refusal. Return its actual delay
			// so the scheduler does not start a second independent backoff.
			// 传回守卫的实际等待时间，防止 Gateway 再独立翻倍。
			wait, _ = r.quota.QuotaHold(r.cfg.ID, quota.scope)
			if wait <= 0 {
				wait = runtime.ClaudeInitialBackoff
			}
		}
		attrs = append(attrs, quota.logAttrs()...)
		attrs = append(attrs, "retry_after_ms", wait.Milliseconds())
	}
	logger.Warn("Claude Messages round failed", append(attrs, "reason", reason)...)
	if errors.Is(err, context.DeadlineExceeded) {
		return &runtime.RuntimeError{Code: runtime.ErrorTimeout, RuntimeID: r.cfg.ID, Kind: runtime.KindClaude, Operation: "messages",
			Message: "Claude Messages operation failed: " + string(runtime.ErrorTimeout)}
	}
	if errors.Is(err, errLoginRefreshBusy) {
		// Busy, not broken: the session may start on another node or account
		// now, and on this one again once the other process has refreshed.
		// 忙而非坏：会话现在可以在另一个节点或账户上开启，待另一个进程刷新完成后也可以再回到本节点。
		return &runtime.RuntimeError{Code: runtime.ErrorBackpressure, RuntimeID: r.cfg.ID, Kind: runtime.KindClaude, Operation: "messages",
			Message: "Claude Messages operation failed: " + string(runtime.ErrorBackpressure), Retryable: true}
	}
	if errors.Is(err, errUnsafeTools) {
		return &runtime.RuntimeError{Code: runtime.ErrorUpstream, RuntimeID: r.cfg.ID, Kind: runtime.KindClaude, Operation: "messages",
			Message: runtime.ClaudeUnsafeTools}
	}
	if errors.Is(err, errMissingResult) || errors.Is(err, errCLIExit) || errors.Is(err, errCLIProtocol) ||
		errors.Is(err, errCLIResult) || errors.Is(err, errUnsafeTools) || errors.Is(err, errCLIStart) || errors.Is(err, errProbeSetup) {
		return &runtime.RuntimeError{Code: runtime.ErrorUpstream, RuntimeID: r.cfg.ID, Kind: runtime.KindClaude, Operation: "messages",
			Message: "Claude Messages operation failed: " + string(runtime.ErrorUpstream)}
	}
	if quota == nil {
		return claudeError(runtime.ErrorProtocol)
	}
	return &runtime.RuntimeError{Code: runtime.ErrorRateLimited, RuntimeID: r.cfg.ID, Kind: runtime.KindClaude, Operation: "messages",
		Message: limit, Retryable: true, RetryAfter: wait}
}

// quotaHeld answers a turn the account is known to refuse until its quota
// may be back, wait from now, the same way the CLI's own refusal is answered
// (a retryable rate_limited whose RetryAfter runs to the reset), without
// starting the CLI.
//
// quotaHeld 回答一个已知会被账户拒绝的回合（额度可能在 wait 之后恢复），方式与 CLI 自己
// 的拒绝相同（一个可重试、RetryAfter 指向重置时刻的 rate_limited），而不启动 CLI。
func (r *Runtime) quotaHeld(ctx context.Context, model string, wait time.Duration, reason runtime.QuotaHoldReason) error {
	r.logger.Info("Claude Messages turn held; not starting the CLI",
		"runtime_id", r.cfg.ID, "request_id", reqid.FromContext(ctx), "model", model, "reason", reason,
		"retry_after", wait, "retry_after_ms", wait.Milliseconds())
	return &runtime.RuntimeError{Code: runtime.ErrorRateLimited, RuntimeID: r.cfg.ID, Kind: runtime.KindClaude, Operation: "messages",
		Message: string(reason), Retryable: true, RetryAfter: wait, ToolDelivery: runtime.ToolNotApplied}
}

// Recv returns one native event with no prefetch queue.
// Recv 返回一条原生事件，不设置预读队列。
func (s *nativeStream) Recv() (runtime.MessagesEvent, error) {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return runtime.MessagesEvent{}, runtime.ErrStreamClosed
	}
	select {
	case item, ok := <-s.items:
		if !ok {
			return runtime.MessagesEvent{}, io.EOF
		}
		if item.err == nil {
			var shape struct{ Type string }
			_ = json.Unmarshal(item.event.JSON, &shape)
			s.mu.Lock()
			s.committed = true
			if shape.Type == "message_stop" {
				s.complete = true
			}
			s.mu.Unlock()
		}
		return item.event, item.err
	case <-s.ctx.Done():
		return runtime.MessagesEvent{}, s.ctx.Err()
	}
}

// Committed reports whether the consumer has received any model event.
// Committed 报告消费方是否已收到模型事件。
func (s *nativeStream) Committed() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.committed }

// Close cancels incomplete rounds and retains only completed tool-waiting sessions.
// Close 取消未完成回合，仅保留已完成回合中等待工具的会话。
func (s *nativeStream) Close() error {
	s.mu.Lock()
	s.closed = true
	complete := s.complete
	s.mu.Unlock()
	s.cancel()
	if !complete {
		s.s.cancel()
	}
	<-s.done
	return nil
}

type nativeWriter struct {
	stream      *nativeStream
	diagnostics *messagesRoundDiagnostics
	header      http.Header
	status      int
	buffer      []byte
	// forwarded is set once the first event is out.
	// forwarded 在首个事件发出后置位。
	forwarded bool
}

// Header returns the private HTTP adapter's header map.
// Header 返回内部 HTTP 适配器的请求头表。
func (w *nativeWriter) Header() http.Header { return w.header }

// WriteHeader records status without opening any HTTP connection.
// WriteHeader 记录状态，不建立任何 HTTP 连接。
func (w *nativeWriter) WriteHeader(status int) { w.status = status }

// Flush satisfies the in-memory SSE writer contract without buffering events.
// Flush 满足内存 SSE 写入契约，不缓冲事件。
func (w *nativeWriter) Flush() {}

// Write strips HTTP framing and applies synchronous event backpressure.
// Write 去掉 HTTP 帧，并同步施加事件背压。
func (w *nativeWriter) Write(data []byte) (int, error) {
	if w.status >= 400 || len(w.buffer)+len(data) > maxEventBytes+1024 {
		return 0, errCLIProtocol
	}
	w.buffer = append(w.buffer, data...)
	for {
		end := bytes.Index(w.buffer, []byte("\n\n"))
		if end < 0 {
			break
		}
		frame := w.buffer[:end]
		if bytes.HasPrefix(frame, []byte("event: error\n")) {
			// The classified failure follows as a stream error.
			w.buffer = w.buffer[end+2:]
			continue
		}
		start := bytes.Index(frame, []byte("\ndata: "))
		if start < 0 {
			return 0, errCLIProtocol
		}
		event := append(json.RawMessage(nil), frame[start+7:]...)
		item := nativeItem{event: runtime.MessagesEvent{JSON: event}}
		if !w.forwarded {
			w.forwarded = true
			w.stream.s.phases.Mark(cliphase.FirstEvent)
			w.stream.s.markBridge("first_event")
		}
		select {
		case w.stream.items <- item:
		case <-w.stream.ctx.Done():
			return 0, w.stream.ctx.Err()
		}
		if w.diagnostics != nil {
			w.diagnostics.observe(event)
		}
		w.buffer = w.buffer[end+2:]
	}
	return len(data), nil
}

// Identity identifies an experimental API key without exposing its value to a session.
// Identity 标识实验 API Key，不将其值暴露给会话。
type Identity struct{ TenantID, KeyID string }

// NewExperimentalHandler creates a loopback experiment handler and its cleanup function.
// NewExperimentalHandler 创建回环实验处理器及其清理函数。
func NewExperimentalHandler(executable, model string, keys map[string]Identity, clock runtime.Clock) (http.Handler, func()) {
	owners := make(map[string]principal, len(keys))
	for key, id := range keys {
		owners[key] = principal{id.TenantID, id.KeyID}
	}
	b := newMessagesBridge(executable, model, owners, clock)
	return b, b.close
}
