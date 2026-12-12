package codexcli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliphase"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

var errUnsupported = errors.New("codexcli: request feature is unsupported")
var errFinished = errors.New("codexcli: operation finished")

var (
	// errTurnRejected is a turn the upstream refused for the request itself:
	// too long for the model's context window, malformed, or against a content
	// policy. Any node would refuse it the same way, so it is the caller's to
	// change and never counts against this node.
	// errTurnRejected 表示上游因请求本身拒绝的回合：超出模型上下文窗口、格式错误或违反内容
	// 政策。换任何节点都会同样拒绝，因此需要调用方修改，也从不计入本节点的失败。
	errTurnRejected = fmt.Errorf("%w: upstream rejected the request", ErrTurn)
	// errTurnOverloaded is a turn refused because the upstream is overloaded;
	// another node, or this one a little later, may serve it.
	// errTurnOverloaded 表示上游过载而被拒绝的回合；另一个节点或稍后的本节点可能可以处理。
	errTurnOverloaded = fmt.Errorf("%w: upstream overloaded", ErrTurn)
)

// Runtime serves remote inference using an isolated local Codex process per call.
// Runtime 为每次远程推理创建独立本地 Codex 进程。
type Runtime struct {
	cfg        runtime.Config
	deps       runtime.Dependencies
	executable string
	env        []string
	root       context.Context
	cancel     context.CancelFunc
	mu         sync.Mutex
	closed     bool
	wg         sync.WaitGroup
	limiter    *runtime.Limiter
	// efforts holds each chat model's supportedReasoningEfforts from the last
	// successful model/list, guarded by mu.
	// efforts 保存最近一次成功的 model/list 中每个对话模型的
	// supportedReasoningEfforts，由 mu 保护。
	efforts map[string][]string
	// catalog and catalogAt hold the last successful inspect for one
	// follow-up call within catalogReuse, guarded by mu; see recentCatalog.
	// catalog 与 catalogAt 保存最近一次成功的 inspect，供 catalogReuse 内的下一次
	// 调用使用一次，由 mu 保护；见 recentCatalog。
	catalog   []runtime.Model
	catalogAt time.Time
}

// catalogReuse is how long a successful catalogue read may answer the next
// one. The Manager checks identity and then reads the catalogue back to back
// (Probe then Discover), and each read cold-starts an app-server that can
// take most of the probe deadline. Health reads no catalogue (see checkLogin).
//
// catalogReuse 是一次成功的目录读取可以代答下一次读取的时长。Manager 会紧接着先查身份
// 再读目录（Probe 后 Discover），而每次读取都要冷启动一个可能耗掉大半探测期限的
// app-server。Health 不读取目录（见 checkLogin）。
const catalogReuse = 5 * time.Second

var _ runtime.InferenceRuntime = (*Runtime)(nil)

// New constructs the Agent-local Codex factory without starting a process.
// New 创建 Agent 本地 Codex 适配器，不启动进程。
func New(cfg runtime.Config, deps runtime.Dependencies) (runtime.Runtime, error) {
	return NewFactory("codex")(cfg, deps)
}

// NewFactory binds a trusted executable locally; its path never comes from a request.
// NewFactory 绑定可信的本地可执行文件，路径从不取自推理请求。
func NewFactory(executable string) runtime.Factory {
	return func(cfg runtime.Config, deps runtime.Dependencies) (runtime.Runtime, error) {
		if cfg.Kind == "" {
			cfg.Kind = runtime.KindCodex
		}
		cfg = cfg.Normalize()
		if err := cfg.Validate(); err != nil {
			return nil, err
		}
		if cfg.Kind != runtime.KindCodex || deps.Clock == nil || executable == "" {
			return nil, &runtime.RuntimeError{Code: runtime.ErrorInvalidConfig, Kind: cfg.Kind, RuntimeID: cfg.ID, Message: "invalid local Codex configuration"}
		}
		cfg.MaxConcurrent = cliprocess.AccountConcurrency(cfg.MaxConcurrent)
		root, cancel := context.WithCancel(context.Background())
		return &Runtime{cfg: cfg, deps: deps, executable: executable, env: withAccountDir(probeEnv(os.Environ()), cfg.AccountDir), root: root, cancel: cancel,
			limiter: runtime.NewLimiter(cfg.MaxConcurrent)}, nil
	}
}

// Descriptor returns non-secret runtime identity and capacity.
// Descriptor 返回不含凭据的运行时标识与容量。
func (r *Runtime) Descriptor() runtime.Descriptor {
	return runtime.Descriptor{ID: r.cfg.ID, Kind: runtime.KindCodex, MaxConcurrent: r.cfg.MaxConcurrent}
}

// Close cancels and reaps all owned processes before returning.
// Close 取消并回收所有所属进程后才返回。
func (r *Runtime) Close() error {
	r.mu.Lock()
	r.closed = true
	r.limiter.Close()
	r.cancel()
	r.mu.Unlock()
	r.wg.Wait()
	return nil
}

func acquireAccount(env []string) (func(), error) {
	return cliprocess.AcquireAccount(runtime.KindCodex, codexHomeDir(env))
}

// operation combines the caller, runtime lifecycle and injected-clock deadlines.
// operation 合并调用方、运行时生命周期及注入时钟控制的期限。
func (r *Runtime) operation(parent context.Context, timeout, idle time.Duration) (context.Context, func(), func(), error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, nil, nil, r.wrap("start", runtime.ErrRuntimeClosed)
	}
	r.wg.Add(1)
	r.mu.Unlock()
	release, err := acquireAccount(r.env)
	if err != nil {
		r.wg.Done()
		return nil, nil, nil, err
	}
	ctx, cancel := context.WithCancelCause(parent)
	stopRoot := context.AfterFunc(r.root, func() { cancel(runtime.ErrRuntimeClosed) })
	activity := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		var totalCh, idleCh <-chan time.Time
		totalStop, idleStop := func() bool { return false }, func() bool { return false }
		if timeout > 0 {
			totalCh, totalStop = r.deps.Clock.NewTimer(timeout)
		}
		if idle > 0 {
			idleCh, idleStop = r.deps.Clock.NewTimer(idle)
		}
		defer totalStop()
		defer func() { idleStop() }()
		for {
			select {
			case <-ctx.Done():
				return
			case <-totalCh:
				cancel(context.DeadlineExceeded)
				return
			case <-idleCh:
				cancel(context.DeadlineExceeded)
				return
			case <-activity:
				if idle > 0 {
					idleStop()
					idleCh, idleStop = r.deps.Clock.NewTimer(idle)
				}
			}
		}
	}()
	touch := func() {
		select {
		case activity <- struct{}{}:
		default:
		}
	}
	finish := func() {
		cancel(errFinished)
		stopRoot()
		<-done
		release()
		r.wg.Done()
	}
	return ctx, finish, touch, nil
}

func (r *Runtime) wrap(operation string, err error) error {
	if err == nil {
		return nil
	}
	code := runtime.ErrorProtocol
	switch {
	case errors.Is(err, runtime.ErrRuntimeClosed):
		code = runtime.ErrorClosed
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		code = runtime.ErrorTimeout
	case errors.Is(err, ErrAuthentication):
		code = runtime.ErrorUnauthorized
	case errors.Is(err, ErrProcess):
		code = runtime.ErrorConnection
	case errors.Is(err, ErrConfig):
		code = runtime.ErrorInvalidConfig
	case errors.Is(err, errUnsupported):
		code = runtime.ErrorCapability
	case errors.Is(err, errRateLimited), errors.Is(err, errQuotaExhausted):
		code = runtime.ErrorRateLimited
	case errors.Is(err, errTurnRejected):
		// A request error, not a node failure: answered 400, never counted by the breaker.
		// 属于请求错误而非节点故障：以 400 应答，从不计入熔断。
		code = runtime.ErrorInvalidConfig
	case errors.Is(err, errTurnOverloaded):
		code = runtime.ErrorBackpressure
	case errors.Is(err, ErrRPC), errors.Is(err, ErrTurn), errors.Is(err, errNoImage):
		code = runtime.ErrorUpstream
	case errors.Is(err, ErrProtocol), errors.Is(err, ErrUnexpectedTool), errors.Is(err, ErrIsolation):
		// A broken stream or an isolation failure is the backend's, not the
		// caller's request: 502, as the Claude runtime reports the same failures.
		// 流损坏或隔离失败属于后端而不是调用方的请求：以 502 报告，与 Claude 运行时对同类失败的处理一致。
		code = runtime.ErrorUpstream
	}
	rtErr := &runtime.RuntimeError{Code: code, RuntimeID: r.cfg.ID, Kind: runtime.KindCodex, Operation: operation, Message: "Codex operation failed: " + string(code), Cause: err}
	var note *stderrNote
	if errors.As(err, &note) {
		// A fixed category only; the CLI's text stays in the Agent.
		// 只有固定分类；CLI 的文本留在 Agent 内。
		rtErr.Message += " (cli_stderr: " + note.category + ")"
	}
	if code == runtime.ErrorBackpressure {
		// Busy, not broken: an uncommitted request may move to another node.
		// 忙而非坏：尚未提交的请求可以换到另一个节点。
		rtErr.Retryable = true
	}
	if code == runtime.ErrorRateLimited {
		// Another account may still have quota, so the Gateway may move an
		// uncommitted request on; RetryAfter tells it how long to leave this one.
		// 别的账户可能还有额度，因此 Gateway 可以把尚未提交的请求挪走；RetryAfter
		// 告诉它这个账户要搁置多久。
		rtErr.Retryable = true
		var quota *quotaError
		switch {
		case errors.As(err, &quota):
			if !quota.resetsAt.IsZero() {
				rtErr.RetryAfter = max(quota.resetsAt.Sub(r.deps.Clock.Now()), 0)
			}
			// Codex's limits are the account's (its general metering bucket
			// covers every model), so the whole account is held until the
			// reset rather than asked again (see quotaHeld); without a
			// readable reset the guard holds it for a backoff.
			// Codex 的限额属于整个账户（其通用计量桶覆盖所有模型），因此整个账户被搁置到
			// 重置，而不是再去询问（见 quotaHeld）；读不到重置时刻时，守卫按退避时长搁置。
			r.deps.QuotaRefused(r.cfg.ID, "", quota.resetsAt)
		case errors.Is(err, errRateLimited):
			// The image allowance is spent and Codex gives no reset: only
			// image turns are held, for the guard's backoff.
			// 生图额度用完且 Codex 不给出重置时刻：只搁置生图回合，时长为守卫的退避时长。
			r.deps.QuotaRefused(r.cfg.ID, ImageModelID, time.Time{})
		}
		// The refusal is news the reported quota snapshot should carry now,
		// not at the next periodic pass.
		// 这次拒绝应该立即反映到上报的额度快照中，而不是等下一次定时刷新。
		r.deps.NoticeQuota(r.cfg.ID)
	}
	return rtErr
}

// quotaHeld answers a turn the account is known to refuse until its quota
// may be back, wait from now (runtime.QuotaGuard.Hold), the way wrap answers
// the CLI's own refusal — a retryable rate_limited whose RetryAfter runs to
// the reset — without starting the CLI.
//
// quotaHeld 回答一个已知会被账户拒绝的回合（额度可能在 wait 之后恢复，见
// runtime.QuotaGuard.Hold），方式与 wrap 回答 CLI 自己的拒绝相同——一个可重试、RetryAfter
// 指向重置时刻的 rate_limited——而不启动 CLI。
func (r *Runtime) quotaHeld(operation string, wait time.Duration) error {
	if r.deps.Logger != nil {
		r.deps.Logger.Info("Codex turn held: the account's quota is spent; not starting the CLI",
			"runtime_id", r.cfg.ID, "operation", operation, "retry_after", wait)
	}
	return &runtime.RuntimeError{Code: runtime.ErrorRateLimited, RuntimeID: r.cfg.ID, Kind: runtime.KindCodex, Operation: operation,
		Message: "Codex operation failed: " + string(runtime.ErrorRateLimited), Retryable: true, RetryAfter: wait}
}

// inspect reads the model catalog and whether the account may generate
// images, without running inference. An image-capable account adds the one
// image model ImageModelID.
//
// inspect 读取模型目录及账户能否生图，不执行推理。账户可以生图时，额外加入
// 唯一的图像模型 ImageModelID。
func (r *Runtime) inspect(ctx context.Context) ([]runtime.Model, error) {
	if models, ok := r.recentCatalog(); ok {
		return models, nil
	}
	ctx, finish, touch, err := r.operation(ctx, r.cfg.ProbeTimeout, 0)
	if err != nil {
		return nil, err
	}
	defer finish()
	started := r.deps.Clock.Now()
	var models []runtime.Model
	efforts := map[string][]string{}
	var server *protocol
	err = withReadServer(ctx, r.executable, r.env, func(p *protocol, _ string) error {
		p.activity = touch
		server = p
		if err := initializeServer(p); err != nil {
			return err
		}
		var cursor *string
		for page := 0; page < 16; page++ {
			var list struct {
				Data []struct {
					Model                     string `json:"model"`
					SupportedReasoningEfforts []struct {
						ReasoningEffort string `json:"reasoningEffort"`
					} `json:"supportedReasoningEfforts"`
				} `json:"data"`
				NextCursor *string `json:"nextCursor"`
			}
			if err := p.request(3+page, "model/list", map[string]any{"limit": 100, "cursor": cursor}, &list); err != nil {
				return err
			}
			for _, model := range list.Data {
				if model.Model == "" || len(model.Model) > 256 || len(models) >= 256 {
					return ErrProtocol
				}
				models = append(models, runtime.Model{ID: model.Model, Capabilities: capabilities()})
				for _, option := range model.SupportedReasoningEfforts {
					if len(efforts[model.Model]) < len(codexEfforts) && option.ReasoningEffort != "" {
						efforts[model.Model] = append(efforts[model.Model], option.ReasoningEffort)
					}
				}
			}
			if list.NextCursor == nil {
				if len(models) == 0 {
					return ErrProtocol
				}
				var caps struct {
					ImageGeneration bool `json:"imageGeneration"`
				}
				if err := p.request(3+page+1, "modelProvider/capabilities/read", map[string]any{}, &caps); err != nil {
					return err
				}
				if caps.ImageGeneration {
					models = append(models, runtime.Model{ID: ImageModelID, DisplayName: ImageModelName, Capabilities: imageCapabilities()})
				}
				return nil
			}
			cursor = list.NextCursor
		}
		return ErrProtocol
	})
	if cause := context.Cause(ctx); cause != nil {
		err = cause
	}
	r.mu.Lock()
	if err == nil {
		r.efforts = efforts
		r.catalog, r.catalogAt = slices.Clone(models), r.deps.Clock.Now()
	} else {
		r.catalog, r.catalogAt = nil, time.Time{}
	}
	r.mu.Unlock()
	return models, r.readError("discover", err, server, started)
}

// readError reports only Agent-selected methods and fixed failure categories.
// readError 只报告 Agent 指定的方法名与固定失败分类，不回显 CLI 输出。
func (r *Runtime) readError(operation string, err error, server *protocol, started time.Time) error {
	wrapped := r.wrap(operation, err)
	var rtErr *runtime.RuntimeError
	if !errors.As(wrapped, &rtErr) {
		return wrapped
	}
	step := "app-server start"
	if server != nil && server.pending != "" {
		step = server.pending
	}
	if errors.Is(err, context.DeadlineExceeded) {
		rtErr.Message += fmt.Sprintf(" (no reply to %s after %s; probe_timeout is %s)",
			step, r.deps.Clock.Now().Sub(started).Round(time.Second), r.cfg.ProbeTimeout)
	} else if rtErr.Code == runtime.ErrorUpstream && server != nil && server.pending != "" {
		reason := "invalid_reply"
		switch {
		case errors.Is(err, errStreamClosed):
			reason = "stream_closed"
			if server.exitCode > 0 {
				reason += fmt.Sprintf(", exit %d", server.exitCode)
			}
		case errors.Is(err, errWriteFailed):
			reason = "write_failed"
		case errors.Is(err, ErrRPC):
			reason = "rpc_error"
		case errors.Is(err, ErrUnexpectedTool):
			reason = "unexpected_tool"
		}
		rtErr.Message += fmt.Sprintf(" (%s: %s)", step, reason)
	}
	return wrapped
}

// checkLogin starts app-server and confirms its ChatGPT login (initialize
// and account/read) without reading the model catalogue, which Discover
// refreshes on its own schedule. Health runs every few seconds, so it costs
// one local start rather than a catalogue read each time.
// checkLogin 启动 app-server 并确认其 ChatGPT 登录（initialize 与 account/read），不读取模型
// 目录，目录由 Discover 按自己的周期刷新。Health 每隔几秒运行一次，因此每次只花一次本地启动，
// 而不是一次目录读取。
func (r *Runtime) checkLogin(ctx context.Context) error {
	ctx, finish, touch, err := r.operation(ctx, r.cfg.ProbeTimeout, 0)
	if err != nil {
		return err
	}
	defer finish()
	started := r.deps.Clock.Now()
	var server *protocol
	err = withReadServer(ctx, r.executable, r.env, func(p *protocol, _ string) error {
		p.activity = touch
		server = p
		return initializeServer(p)
	})
	if cause := context.Cause(ctx); cause != nil {
		err = cause
	}
	return r.readError("health", err, server, started)
}

// recentCatalog hands out the last successful inspect once, if it finished
// within catalogReuse, so a back-to-back check does not start a second
// app-server. A failed inspect leaves nothing to reuse.
//
// recentCatalog 在最近一次成功的 inspect 完成于 catalogReuse 之内时交出它，且只交出
// 一次，使紧接着的检查不再启动第二个 app-server。失败的 inspect 不留下可复用的结果。
func (r *Runtime) recentCatalog() ([]runtime.Model, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.catalogAt.IsZero() {
		return nil, false
	}
	models, at := r.catalog, r.catalogAt
	r.catalog, r.catalogAt = nil, time.Time{}
	age := r.deps.Clock.Now().Sub(at)
	if age < 0 || age > catalogReuse {
		return nil, false
	}
	return models, true
}

// codexEfforts is app-server's reasoning effort vocabulary, lowest first.
// codexEfforts 是 app-server 的思考强度词汇，由低到高排列。
var codexEfforts = []string{"none", runtime.ReasoningEffortMinimal, runtime.ReasoningEffortLow, runtime.ReasoningEffortMedium, runtime.ReasoningEffortHigh, runtime.ReasoningEffortXHigh, runtime.ReasoningEffortMax, runtime.ReasoningEffortUltra}

// reasoningFor maps the ChatRequest.Reasoning hint onto turn/start's effort
// and summary. app-server accepts only an effort the model advertises, so the
// requested level is replaced by the nearest advertised one (the higher on a
// tie); turning thinking off asks for the lowest advertised level, which is
// "none" where the model offers it. A model with no advertised efforts, or
// one not seen by the last discovery, or a requested level this adapter does
// not know, gets no override at all, so the hint never makes a turn fail.
// summary "auto" asks for reasoning summaries when thinking is on; Codex
// hands up summaries, not its raw chain of thought. The vocabulary runs up to
// max and ultra, which gpt-6.2 and similar models advertise; a model that
// stops lower gets its nearest level.
//
// reasoningFor 把 ChatRequest.Reasoning 提示映射为 turn/start 的 effort 与 summary。
// app-server 只接受模型声明过的 effort，因此请求的档位会换成最接近的已声明档位
// （距离相同时取较高者）；关闭思考时请求已声明的最低档位，模型提供 "none" 时即为
// "none"。没有声明任何 effort 的模型、最近一次发现中未出现的模型，或本适配器不认识的
// 请求档位，都不做任何覆盖，这个提示因此永远不会让回合失败。词汇一直到 gpt-6.2 等模型
// 声明的 max 与 ultra；最高档更低的模型得到最接近的档位。开启思考时 summary 取 "auto" 以请求思考摘要；
// Codex 递上来的是摘要，而不是原始思考链。
func (r *Runtime) reasoningFor(model string, reasoning *runtime.ReasoningConfig) (effort, summary string) {
	if reasoning == nil {
		return "", ""
	}
	r.mu.Lock()
	supported := r.efforts[model]
	r.mu.Unlock()
	if len(supported) == 0 {
		return "", ""
	}
	want := 0 // "none": thinking off / "none"：关闭思考
	if reasoning.Enabled {
		summary = "auto"
		level := reasoning.EffortLevel()
		if level == "" {
			return "", summary // think at the model's default level / 以模型默认档位思考
		}
		want = slices.Index(codexEfforts, level)
		if want < 0 {
			return "", summary // think at the model's default level / 以模型默认档位思考
		}
	}
	best, bestRank, bestDistance := "", -1, len(codexEfforts)
	for _, option := range supported {
		rank := slices.Index(codexEfforts, option)
		if rank < 0 {
			continue // a level this adapter does not know / 本适配器不认识的档位
		}
		distance := max(rank-want, want-rank)
		if distance < bestDistance || (distance == bestDistance && rank > bestRank) {
			best, bestRank, bestDistance = option, rank, distance
		}
	}
	return best, summary
}

// chatCapabilities is what every Codex chat model supports.
// chatCapabilities 是每个 Codex 对话模型支持的能力。
var chatCapabilities = []runtime.Capability{runtime.CapabilityChat, runtime.CapabilityChatStream, runtime.CapabilityResponses, runtime.CapabilityTools, runtime.CapabilityStructuredOutput}

func evidence(c runtime.Capability, level runtime.SupportLevel, source runtime.CapabilitySource, detail string) runtime.CapabilityEvidence {
	return runtime.CapabilityEvidence{Capability: c, Level: level, Source: source, Detail: detail}
}

// imageModelCapabilities is what the image model supports: generation, and
// reference images passed as turn/start localImage inputs.
// imageModelCapabilities 是图像模型支持的能力：生成图像，以及作为 turn/start 的
// localImage 输入传入的参考图。
var imageModelCapabilities = []runtime.Capability{runtime.CapabilityImageGeneration, runtime.CapabilityImageEdit}

// imageCapabilities is the image model's set. A model inherits any capability
// it does not mention from the runtime-level set (runtime.Intersect), so the
// chat capabilities are marked unsupported explicitly rather than omitted.
//
// imageCapabilities 是图像模型的能力集。模型未提及的能力会从运行时级别继承
// （runtime.Intersect），因此聊天能力被显式标为不支持，而不是省略。
func imageCapabilities() runtime.CapabilitySet {
	result := runtime.CapabilitySet{}
	for _, c := range chatCapabilities {
		result[c] = evidence(c, runtime.SupportUnsupported, runtime.SourceRuntimeProfile, "image model")
	}
	for _, c := range imageModelCapabilities {
		result[c] = evidence(c, runtime.SupportSupported, runtime.SourceEndpoint, "app-server modelProvider/capabilities/read")
	}
	return result
}

// runtimeCapabilities is the runtime-level set: chat always, image generation
// and reference images only when the image model was published.
// runtimeCapabilities 是运行时级别的能力集：聊天始终具备，图像生成与参考图仅在发布了
// 图像模型时具备。
func runtimeCapabilities(models []runtime.Model) runtime.CapabilitySet {
	result := capabilities()
	for _, model := range models {
		if model.ID == ImageModelID {
			for _, c := range imageModelCapabilities {
				result[c] = evidence(c, runtime.SupportSupported, runtime.SourceEndpoint, "app-server modelProvider/capabilities/read")
			}
		}
	}
	return result
}

// capabilities is a chat model's set; the image capabilities are marked
// unsupported so a chat model never inherits them from the runtime level.
// capabilities 是对话模型的能力集；图像能力被标为不支持，使对话模型永远不会从
// 运行时级别继承它们。
func capabilities() runtime.CapabilitySet {
	result := runtime.CapabilitySet{}
	for _, c := range chatCapabilities {
		result[c] = evidence(c, runtime.SupportSupported, runtime.SourceRuntimeProfile, "isolated Codex app-server adapter")
	}
	for _, c := range imageModelCapabilities {
		result[c] = evidence(c, runtime.SupportUnsupported, runtime.SourceRuntimeProfile, "chat model")
	}
	return result
}

// Probe verifies local ChatGPT authentication and the app-server model catalog.
// Probe 验证本地 ChatGPT 登录与 app-server 模型目录。
func (r *Runtime) Probe(ctx context.Context) (runtime.ProbeResult, error) {
	_, err := r.inspect(ctx)
	return runtime.ProbeResult{Kind: runtime.KindCodex, IdentityVerified: err == nil, Evidence: "local ChatGPT app-server authentication and model catalog", ProbedAt: r.deps.Clock.Now()}, err
}

// Health checks the ChatGPT login without inference or a catalogue read (see checkLogin).
// Health 检查 ChatGPT 登录，不执行推理，也不读取目录（见 checkLogin）。
func (r *Runtime) Health(ctx context.Context) (runtime.HealthReport, error) {
	start := r.deps.Clock.Now()
	err := r.checkLogin(ctx)
	if errors.Is(err, runtime.ErrConcurrencyLimit) {
		err = nil // Skip a busy login's health check.
	}
	report := runtime.HealthReport{State: runtime.StateHealthy, CheckedAt: r.deps.Clock.Now(), Latency: r.deps.Clock.Now().Sub(start)}
	if err != nil {
		report.State = runtime.StateUnhealthy
		report.ErrorSummary = "local Codex unavailable"
	}
	return report, err
}

// Discover publishes the locally authenticated model catalog and the CLI
// version reported by `codex --version`; Version stays empty when the CLI
// does not report one.
//
// Discover 发布本机已登录账户的模型目录，以及 `codex --version` 报告的 CLI 版本；
// CLI 未报告版本时 Version 留空。
func (r *Runtime) Discover(ctx context.Context) (runtime.Discovery, error) {
	models, err := r.inspect(ctx)
	if err != nil {
		return runtime.Discovery{Models: models, Capabilities: runtimeCapabilities(models), DiscoveredAt: r.deps.Clock.Now()}, err
	}
	var version string
	if release, err := acquireAccount(r.env); err == nil {
		version = cliprocess.Version(ctx, r.executable, r.env)
		release()
	}
	return runtime.Discovery{Version: version, Models: models, Capabilities: runtimeCapabilities(models), DiscoveredAt: r.deps.Clock.Now()}, nil
}

// ListModels reads models using the local app-server, without inference.
// ListModels 通过本地 app-server 读取模型，不执行推理。
func (r *Runtime) ListModels(ctx context.Context) ([]runtime.Model, error) { return r.inspect(ctx) }

type streamResult struct {
	event runtime.ChatEvent
	err   error
}
type chatStream struct {
	items     chan streamResult
	ctx       context.Context
	cancel    context.CancelCauseFunc
	done      chan struct{}
	runtime   *Runtime
	mu        sync.Mutex
	committed bool
	closed    bool
}

func (s *chatStream) Recv() (runtime.ChatEvent, error) {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return runtime.ChatEvent{}, runtime.ErrStreamClosed
	}
	select {
	case item, ok := <-s.items:
		if !ok {
			cause := context.Cause(s.ctx)
			if cause != nil && !errors.Is(cause, errFinished) {
				return runtime.ChatEvent{}, s.runtime.wrap("chat_stream", cause)
			}
			return runtime.ChatEvent{}, io.EOF
		}
		if item.err == nil {
			s.mu.Lock()
			s.committed = true
			s.mu.Unlock()
		}
		return item.event, item.err
	case <-s.ctx.Done():
		if errors.Is(context.Cause(s.ctx), errFinished) {
			return runtime.ChatEvent{}, io.EOF
		}
		if errors.Is(context.Cause(s.ctx), runtime.ErrStreamClosed) {
			return runtime.ChatEvent{}, runtime.ErrStreamClosed
		}
		return runtime.ChatEvent{}, s.runtime.wrap("chat_stream", context.Cause(s.ctx))
	}
}
func (s *chatStream) Committed() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.committed }
func (s *chatStream) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.cancel(runtime.ErrStreamClosed)
	<-s.done
	return nil
}
func (s *chatStream) send(event runtime.ChatEvent) error {
	select {
	case s.items <- streamResult{event: event}:
		return nil
	case <-s.ctx.Done():
		return context.Cause(s.ctx)
	}
}

// ChatStream streams text, reasoning summaries or one caller-executed tool
// call with bounded backpressure. req.Reasoning is a hint mapped by
// reasoningFor and never a reason to refuse the request.
//
// ChatStream 以有界背压发送文本、思考摘要或一次由调用方执行的工具调用。
// req.Reasoning 是提示，由 reasoningFor 映射，从不因此拒绝请求。
func (r *Runtime) ChatStream(parent context.Context, req runtime.ChatRequest) (runtime.Stream[runtime.ChatEvent], error) {
	input, err := prepareChat(req)
	if err != nil {
		return nil, r.wrap("chat_stream", err)
	}
	input.effort, input.summary = r.reasoningFor(req.Model, req.Reasoning)
	if wait, held := r.deps.QuotaHold(r.cfg.ID, req.Model); held {
		return nil, r.quotaHeld("chat_stream", wait)
	}
	if req.MaxTokens != nil && r.deps.Logger != nil {
		r.deps.Logger.Warn("Codex compatibility mode: output token limit is not enforced / Codex 兼容模式：输出 token 上限不生效")
	}
	release, err := r.limiter.Acquire()
	if err != nil {
		return nil, err
	}
	parent, cancel := context.WithCancelCause(parent)
	ctx, finish, touch, err := r.operation(parent, r.cfg.RequestTimeout, r.cfg.StreamIdleTimeout)
	if err != nil {
		release()
		cancel(err)
		return nil, err
	}
	s := &chatStream{items: make(chan streamResult), ctx: ctx, cancel: cancel, done: make(chan struct{}), runtime: r}
	phases := cliphase.New(r.deps.Clock)
	go func() {
		defer close(s.done)
		defer release()
		defer finish()
		defer close(s.items)
		err := withServer(ctx, r.executable, r.env, phases, func(p *protocol, dir string) error {
			p.activity = touch
			return runChat(p, dir, req, input, accountInstructions(r.env), s.send)
		})
		if cause := context.Cause(ctx); cause != nil {
			err = cause
		}
		r.logRound(phases, input.historyBytes, err)
		if err != nil {
			select {
			case s.items <- streamResult{err: r.wrap("chat_stream", err)}:
			case <-ctx.Done():
			}
		}
	}()
	return s, nil
}

// logRound records one chat round's outcome and phase timings (see
// cliphase), never its content. A stream the consumer closed early counts
// as canceled.
// logRound 记录一个对话回合的结果与阶段耗时（见 cliphase），从不记录其内容。被消费方提前
// 关闭的流计为 canceled。
func (r *Runtime) logRound(phases *cliphase.Timeline, historyBytes int, err error) {
	phases.Observe(r.deps.Metrics, r.cfg.ID, runtime.KindCodex)
	if r.deps.Logger == nil {
		return
	}
	outcome := "completed"
	switch {
	case err == nil, errors.Is(err, errFinished):
	case errors.Is(err, context.Canceled), errors.Is(err, runtime.ErrStreamClosed):
		outcome = "canceled"
	default:
		outcome = "failed"
	}
	attrs := append([]any{"runtime_id", r.cfg.ID, "outcome", outcome, "history_bytes", historyBytes}, phases.LogAttrs()...)
	r.deps.Logger.Info("Codex round finished", attrs...)
}

// Chat collects a bounded non-streaming response using the same protocol
// driver. Reasoning summaries are gathered into ReasoningContent, apart from
// the reply, and count toward the same maxFrameBytes bound.
//
// Chat 使用相同协议驱动收集有大小限制的非流式响应。思考摘要与回复分开，聚合进
// ReasoningContent，并计入同一个 maxFrameBytes 上限。
func (r *Runtime) Chat(ctx context.Context, req runtime.ChatRequest) (runtime.ChatResponse, error) {
	s, err := r.ChatStream(ctx, req)
	if err != nil {
		return runtime.ChatResponse{}, err
	}
	defer s.Close()
	response := runtime.ChatResponse{Message: runtime.ChatMessage{Role: "assistant"}, CreatedAt: r.deps.Clock.Now()}
	size := 0
	for {
		event, err := s.Recv()
		if err == io.EOF {
			return response, nil
		}
		if err != nil {
			return runtime.ChatResponse{}, err
		}
		response.ID, response.Model = event.ID, event.Model
		size += len(event.Delta.Content) + len(event.Delta.ReasoningContent)
		if size > maxFrameBytes {
			return runtime.ChatResponse{}, r.wrap("chat", ErrProtocol)
		}
		response.Message.Content += event.Delta.Content
		response.Message.ReasoningContent += event.Delta.ReasoningContent
		for _, call := range event.Delta.ToolCalls {
			response.Message.ToolCalls = append(response.Message.ToolCalls, runtime.ToolCall{ID: call.ID, Type: call.Type, Function: runtime.FunctionCall{Name: call.Function.Name, Arguments: call.Function.Arguments}})
		}
		if event.FinishReason != "" {
			response.FinishReason = event.FinishReason
		}
		if event.Usage != nil {
			response.Usage = *event.Usage
		}
	}
}

// Embed rejects embeddings because Codex is a conversational CLI backend.
// Embed 拒绝嵌入请求，Codex 是对话型 CLI 后端。
func (r *Runtime) Embed(context.Context, runtime.EmbeddingRequest) (runtime.EmbeddingResponse, error) {
	return runtime.EmbeddingResponse{}, r.wrap("embed", errUnsupported)
}

// Transcribe rejects audio transcription, which app-server does not expose here.
// Transcribe 拒绝此 app-server 适配器未提供的音频转录。
func (r *Runtime) Transcribe(context.Context, runtime.AudioTranscriptionRequest, io.Reader) (runtime.AudioTranscriptionResponse, error) {
	return runtime.AudioTranscriptionResponse{}, r.wrap("transcribe", errUnsupported)
}

// Rerank rejects reranking, which app-server does not expose here.
// Rerank 拒绝此 app-server 适配器未提供的重排。
func (r *Runtime) Rerank(context.Context, runtime.RerankRequest) (runtime.RerankResponse, error) {
	return runtime.RerankResponse{}, r.wrap("rerank", errUnsupported)
}
