// Package cliagent serves text inference through locally signed-in coding
// agent CLIs (Grok, OpenCode, Cursor, CodeBuddy, Qoder, Pi, Antigravity), running one
// isolated headless process per request. Everything that is the same for
// every CLI — process lifecycle, deadlines, backpressure, bounds, prompt
// rendering and error categories — lives here once; each CLI contributes a
// cliSpec with its command line, environment, output dialect and model
// discovery.
//
// Package cliagent 通过本机已登录的编程智能体 CLI（Grok、OpenCode、Cursor、
// CodeBuddy、Qoder、Pi、Antigravity）提供文本推理，每个请求运行一个隔离的 headless 进程。
// 所有 CLI 都相同的部分——进程生命周期、期限、背压、上限、提示词渲染与错误
// 类别——在这里只实现一次；每个 CLI 提供一份 cliSpec，描述它的命令行、环境变量、
// 输出方言与模型发现。
package cliagent

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"AIServeWeave/common/idgen"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/attachments"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliphase"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

// errFinished marks an operation that ended normally, so its context cause is
// never mistaken for a failure.
// errFinished 标记正常结束的操作，避免把它的 context cause 误认为失败。
var errFinished = errors.New("cliagent: operation finished")

// errConsumerGone means the stream consumer closed the stream mid-turn.
// errConsumerGone 表示流的消费方在回合中途关闭了流。
var errConsumerGone = errors.New("cliagent: stream consumer closed")

// Runtime serves remote inference using an isolated local CLI process per call.
// Runtime 为每次远程推理创建独立的本地 CLI 进程。
type Runtime struct {
	provider    messagesProvider
	spec        *cliSpec
	cfg         runtime.Config
	deps        runtime.Dependencies
	executable  string
	env         []string
	root        context.Context
	cancel      context.CancelFunc
	limiter     *runtime.Limiter
	attachments *attachments.Processor

	mu     sync.Mutex
	closed bool
	models map[string]bool // last successfully discovered catalogue / 最近一次成功发现的模型目录
	// variants maps a base name to its level variants, see cliSpec.EffortVariants.
	// variants 把基础名映射到其各档位变体，见 cliSpec.EffortVariants。
	variants  map[string]map[string]string
	upstreams map[string]string // immutable public ID → Claude Code upstream model
	// collabReady is whether the last probe found collaboration enabled and the
	// image able to hold a workspace; busy holds the workspaces in use.
	// collabReady 表示最近一次探测时协作已启用且镜像能承载工作区；busy 是使用中的工作区。
	collabReady *atomic.Bool
	busy        map[string]bool
	wg          sync.WaitGroup
}

var _ runtime.InferenceRuntime = (*Runtime)(nil)

// Kinds lists every CLI kind this package serves, for registry wiring.
// Kinds 列出本包服务的全部 CLI 种类，供注册表接线使用。
func Kinds() []runtime.Kind {
	kinds := make([]runtime.Kind, 0, len(specs))
	for kind := range specs {
		kinds = append(kinds, kind)
	}
	return kinds
}

// New constructs the adapter for cfg.Kind without starting a process.
// New 按 cfg.Kind 创建适配器，不启动进程。
func New(cfg runtime.Config, deps runtime.Dependencies) (runtime.Runtime, error) {
	return NewFactory("")(cfg, deps)
}

// NewFactory binds a trusted executable locally; its path never comes from a
// request. An empty executable uses the cliSpec's own candidate names, looked up
// on the Agent's PATH and then in the cliSpec's install directory under $HOME
// each time a process starts.
//
// NewFactory 绑定可信的本地可执行文件，路径从不取自推理请求。executable 为空
// 时使用 cliSpec 自带的候选名称，每次启动进程时先在 Agent 的 PATH 中查找，再查找
// $HOME 下 cliSpec 声明的安装目录。
func NewFactory(executable string) runtime.Factory {
	return NewFactoryWithAttachments(executable, nil)
}

// NewFactoryWithAttachments shares the node's bounded document converter.
func NewFactoryWithAttachments(executable string, processor *attachments.Processor) runtime.Factory {
	return newFactory(executable, processor, false)
}

// NewAgentFactory is NewFactoryWithAttachments for the Agent process: a Docker
// Claude Code Agent also pulls a missing image and, on the default image,
// keeps its Claude Code at the latest release, see keepImageCurrent.
// NewAgentFactory 是供 Agent 进程使用的 NewFactoryWithAttachments：Docker Claude Code
// Agent 还会拉取缺失的镜像；使用默认镜像时让其中的 Claude Code 保持最新版，见 keepImageCurrent。
func NewAgentFactory(executable string, processor *attachments.Processor) runtime.Factory {
	return newFactory(executable, processor, true)
}

func newFactory(executable string, processor *attachments.Processor, updateImage bool) runtime.Factory {
	if processor == nil {
		processor, _ = attachments.New(attachments.Config{})
	}
	return func(cfg runtime.Config, deps runtime.Dependencies) (runtime.Runtime, error) {
		spec, ok := specs[cfg.Kind]
		if !ok || deps.Clock == nil {
			return nil, &runtime.RuntimeError{Code: runtime.ErrorInvalidConfig, Kind: cfg.Kind, RuntimeID: cfg.ID, Message: "invalid local CLI configuration"}
		}
		cfg = cfg.Normalize()
		if err := cfg.Validate(); err != nil {
			return nil, err
		}
		var upstreams map[string]string
		collabReady := new(atomic.Bool)
		if cfg.Kind == runtime.KindClaudeCodeAgent {
			if deps.HTTPClient == nil {
				return nil, &runtime.RuntimeError{Code: runtime.ErrorInvalidConfig, Kind: cfg.Kind, RuntimeID: cfg.ID, Message: "invalid Claude Code Agent models or HTTP client"}
			}
			ids, resolved, err := cfg.ClaudeAgentModels()
			if err != nil {
				return nil, err
			}
			upstreams = resolved
			local := *spec
			if cfg.AgentMode == runtime.AgentModeNative {
				local.Executables = []string{"claude"}
				local.HomeBin = ".local/bin"
				local.Setup = nativeClaudeEnv
				local.WorkspaceTools = false
				local.Discover = func(c *call) ([]string, error) { return discoverNativeAgent(c, ids) }
			} else {
				discover := newAgentDiscovery(deps.Clock, cfg.AgentImage, ids)
				local.Discover = func(c *call) ([]string, error) {
					models, workspace, err := discover(c)
					collabReady.Store(err == nil && workspace && cfg.AgentCollab)
					return models, err
				}
			}
			spec = &local
		}
		if cfg.Kind == runtime.KindAntigravity {
			cfg.MaxConcurrent = cliprocess.AccountConcurrency(cfg.MaxConcurrent)
		}
		root, cancel := context.WithCancel(context.Background())
		r := &Runtime{provider: providerFor(cfg), spec: spec, attachments: processor, cfg: cfg, upstreams: upstreams, collabReady: collabReady, deps: deps, executable: executable, env: os.Environ(), root: root, cancel: cancel,
			limiter: runtime.NewLimiter(cfg.MaxConcurrent)}
		// Any missing image is pulled; a custom one is the operator's to pin and update.
		// 缺失的镜像都会拉取；自定义镜像由运维自行固定版本和更新。
		if updateImage && cfg.Kind == runtime.KindClaudeCodeAgent && cfg.AgentMode == runtime.AgentModeDocker {
			r.wg.Add(1)
			go r.keepImageCurrent(cfg.AgentImage == runtime.DefaultAgentImage)
		}
		return r, nil
	}
}

// Descriptor returns non-secret runtime identity and capacity.
// Descriptor 返回不含凭据的运行时标识与容量。
func (r *Runtime) Descriptor() runtime.Descriptor {
	return runtime.Descriptor{ID: r.cfg.ID, Kind: r.spec.Kind, MaxConcurrent: r.cfg.MaxConcurrent}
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
	if r.provider.close != nil {
		r.provider.close()
	}
	return nil
}

func acquireAntigravityAccount(env []string) (func(), error) {
	home := envValue(env, "HOME")
	if home == "" {
		home = envValue(env, "USERPROFILE")
	}
	return cliprocess.AcquireAccount(runtime.KindAntigravity, home)
}

// operation combines the caller, runtime lifecycle and injected-clock
// deadlines. touch resets the idle deadline; finish must be called exactly once.
//
// operation 合并调用方、运行时生命周期及注入时钟控制的期限。touch 重置空闲
// 期限；finish 必须且只能调用一次。
func (r *Runtime) operation(parent context.Context, timeout, idle time.Duration) (ctx context.Context, finish func(), touch func(), err error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, nil, nil, r.wrap("start", runtime.ErrRuntimeClosed)
	}
	r.wg.Add(1)
	r.mu.Unlock()
	var release func()
	if r.spec.Kind == runtime.KindAntigravity {
		release, err = acquireAntigravityAccount(r.env)
		if err != nil {
			r.wg.Done()
			return nil, nil, nil, err
		}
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
	touch = func() {
		select {
		case activity <- struct{}{}:
		default:
		}
	}
	finish = func() {
		cancel(errFinished)
		stopRoot()
		<-done
		if release != nil {
			release()
		}
		r.wg.Done()
	}
	return ctx, finish, touch, nil
}

// wrap maps an internal error to a RuntimeError whose Message is a fixed
// category; CLI output, prompts and paths stay out of it.
//
// wrap 把内部错误映射为 RuntimeError，Message 只含固定类别，不包含 CLI 输出、
// 提示词或路径。
func (r *Runtime) wrap(operation string, err error) error {
	if err == nil {
		return nil
	}
	code := runtime.ErrorProtocol
	status := 0
	var retryable bool
	var retryAfter time.Duration

	switch {
	case errors.Is(err, cliprocess.ErrRequestTooLarge):
		code = runtime.ErrorResponseTooLarge
		status = 413
	case errors.Is(err, cliprocess.ErrOverloaded):
		code = runtime.ErrorUpstream
		status = 503
	case errors.Is(err, runtime.ErrRuntimeClosed):
		code = runtime.ErrorClosed
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		code = runtime.ErrorTimeout
	case errors.Is(err, ErrAuthentication):
		code = runtime.ErrorUnauthorized
	case errors.Is(err, ErrProcess):
		code = runtime.ErrorConnection
	case errors.Is(err, errWorkspaceFull):
		code = runtime.ErrorResponseTooLarge
	case errors.Is(err, attachments.ErrBusy):
		code = runtime.ErrorBackpressure
	case errors.Is(err, attachments.ErrLimit):
		code = runtime.ErrorResponseTooLarge
	case errors.Is(err, attachments.ErrDependency):
		code = runtime.ErrorCapability
	case errors.Is(err, attachments.ErrConversion):
		code = runtime.ErrorUpstream
	case errors.Is(err, ErrRequest), errors.Is(err, attachments.ErrInvalid):
		code = runtime.ErrorInvalidConfig
	case errors.Is(err, errUnsupported):
		code = runtime.ErrorCapability
	case errors.Is(err, ErrTurn), errors.Is(err, ErrRPC):
		code = runtime.ErrorUpstream
	}
	var upstream *upstreamFailure
	if errors.As(err, &upstream) {
		status, retryable = upstream.status, upstream.busy() && !upstream.spent
		// A room says rate_limited of a turn that will start by itself. One
		// that has begun never does, so it keeps the general category.
		// 协作房间用 rate_limited 表示回合稍后会自动开始。已开始的回合不会，因此保留通用类别。
		if status == http.StatusTooManyRequests && operation != agentRunOperation {
			code, retryAfter = runtime.ErrorRateLimited, upstream.retryAfter
		}
	}
	message := r.spec.Label + " CLI operation failed: " + string(code)
	if operation == "discover" && code == runtime.ErrorConnection && r.cfg.Kind == runtime.KindClaudeCodeAgent {
		if r.cfg.AgentMode == runtime.AgentModeNative {
			message = "native Claude Code probe failed; check claude --version as the Agent service user"
		} else {
			message = "Docker Claude Code probe failed; check Docker access and the image, which the Agent pulls when missing, or set agent_mode: native for a host CLI"
		}
	}
	failure := &runtime.RuntimeError{Code: code, StatusCode: status, RuntimeID: r.cfg.ID, Kind: r.spec.Kind, Operation: operation, Message: message, Retryable: retryable, RetryAfter: retryAfter, Cause: err}
	// Gateway passes this fixed document through, so a Claude client compacts.
	// Gateway 原样透传这份固定文档，Claude 客户端据此压缩。
	var rejection *upstreamRejection
	if errors.As(err, &rejection) && rejection.public != nil {
		failure.Upstream = rejection.public
	}
	return failure
}

// inspect reads the model catalogue without running inference and remembers
// it as the set of models a request may select.
//
// inspect 读取模型目录而不执行推理，并记住它作为请求可选择的模型集合。
func (r *Runtime) inspect(ctx context.Context) ([]runtime.Model, error) {
	ctx, finish, touch, err := r.operation(ctx, r.cfg.ProbeTimeout, 0)
	if err != nil {
		return nil, err
	}
	defer finish()
	var ids []string
	err = withHome(r.spec, r.executable, r.env, func(c *call) error {
		c.ctx, c.touch = ctx, touch
		raw, err := r.spec.Discover(c)
		if err != nil {
			return err
		}
		catalogue := modelSet{aliases: r.spec.Aliases}
		for _, id := range raw {
			if err := catalogue.add(id); err != nil {
				return err
			}
		}
		ids, err = catalogue.result()
		return err
	})
	// A cancellation only explains a failure; it never overrides success.
	// 取消只用来解释失败，从不推翻已经成功的结果。
	if cause := context.Cause(ctx); err != nil && cause != nil && !errors.Is(cause, errFinished) {
		err = cause
	}
	if err != nil {
		return nil, r.wrap("discover", err)
	}
	var variants map[string]map[string]string
	if r.spec.EffortVariants {
		ids, variants = effortVariants(ids)
	}
	models := make([]runtime.Model, 0, len(ids))
	known := make(map[string]bool, len(ids))
	for _, id := range ids {
		models = append(models, runtime.Model{ID: id, Capabilities: r.capabilities()})
		known[id] = true
	}
	r.mu.Lock()
	r.models, r.variants = known, variants
	r.mu.Unlock()
	return models, nil
}

func (r *Runtime) knownModel(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.models[id]
}

// cliModel returns the model ID to pass to the CLI for a request: the
// variant reasoning picks when model is a base name (see effortVariants),
// otherwise model itself.
// cliModel 返回某个请求要传给 CLI 的模型 ID：model 是基础名时为 reasoning 选中的
// 变体（见 effortVariants），否则就是 model 本身。
func (r *Runtime) cliModel(model string, reasoning *runtime.ReasoningConfig) string {
	if r.upstreams != nil {
		return r.upstreams[model]
	}
	r.mu.Lock()
	levels := r.variants[model]
	r.mu.Unlock()
	if len(levels) == 0 {
		return model
	}
	return pickVariant(levels, reasoning)
}

// effortLevels are the runtime's effort levels, lowest first.
// effortLevels 是运行时的思考档位，由低到高。
var effortLevels = []string{
	runtime.ReasoningEffortMinimal, runtime.ReasoningEffortLow, runtime.ReasoningEffortMedium, runtime.ReasoningEffortHigh,
	runtime.ReasoningEffortXHigh, runtime.ReasoningEffortMax, runtime.ReasoningEffortUltra,
}

func effortRank(level string) int { return slices.Index(effortLevels, level) }

// effortVariants groups IDs of the form "<base>-<level>", where level is a
// runtime effort level, and inserts each base name just before its group's
// first ID, so the catalogue offers it alongside its variants. A base that is
// already a real catalogue ID keeps its meaning and gains nothing; bases are
// added only while the catalogue stays within maxModels. It returns the
// catalogue and, for each added base, its variants by level.
//
// effortVariants 把形如 "<base>-<level>"（level 为运行时思考档位）的 ID 分组，并把每个
// 基础名插在该组第一个 ID 之前，使目录在各变体旁同时提供它。已是真实目录 ID 的基础名保持
// 原义，不做处理；只在目录不超过 maxModels 时添加基础名。返回目录以及每个新增基础名按档位
// 对应的变体。
func effortVariants(ids []string) ([]string, map[string]map[string]string) {
	listed := make(map[string]bool, len(ids))
	for _, id := range ids {
		listed[id] = true
	}
	variants := map[string]map[string]string{}
	var order []string
	for _, id := range ids {
		i := strings.LastIndexByte(id, '-')
		if i <= 0 {
			continue
		}
		base, level := id[:i], id[i+1:]
		if !runtime.ValidReasoningEffort(level) || listed[base] {
			continue
		}
		if variants[base] == nil {
			variants[base] = map[string]string{}
			order = append(order, base)
		}
		variants[base][level] = id
	}
	for len(ids)+len(order) > maxModels && len(order) > 0 {
		delete(variants, order[len(order)-1])
		order = order[:len(order)-1]
	}
	if len(variants) == 0 {
		return ids, nil
	}
	out := make([]string, 0, len(ids)+len(variants))
	added := map[string]bool{}
	for _, id := range ids {
		if i := strings.LastIndexByte(id, '-'); i > 0 {
			if base := id[:i]; variants[base] != nil && !added[base] {
				out = append(out, base)
				added[base] = true
			}
		}
		out = append(out, id)
	}
	return out, variants
}

// pickVariant chooses the variant for a reasoning hint: the requested level,
// or the nearest one offered (ties go to the higher level); the lowest level
// when thinking is turned off; medium, or the nearest to it, when the hint is
// absent or names no level.
//
// pickVariant 按思考提示选择变体：所请求的档位，或提供的档位中最接近的一个（距离相同取
// 较高者）；显式关闭思考时取最低档；没有提示或提示不含档位时取 medium 或最接近它的档位。
func pickVariant(levels map[string]string, reasoning *runtime.ReasoningConfig) string {
	want := runtime.ReasoningEffortMedium
	if reasoning != nil {
		if !reasoning.Enabled {
			want = runtime.ReasoningEffortMinimal
		} else if level := reasoning.EffortLevel(); level != "" {
			want = level
		}
	}
	target := effortRank(want)
	best, bestDistance := "", -1
	for _, level := range effortLevels {
		id, ok := levels[level]
		if !ok {
			continue
		}
		distance := effortRank(level) - target
		if distance < 0 {
			distance = -distance
		}
		// Levels ascend, so "<=" lets a higher level win a tie.
		// 档位升序遍历，"<=" 使较高档位在距离相同时胜出。
		if bestDistance < 0 || distance <= bestDistance {
			best, bestDistance = id, distance
		}
	}
	return best
}

// capabilities marks the features available through this headless adapter.
//
// capabilities 标记此 headless 适配器支持的能力。
func (r *Runtime) capabilities() runtime.CapabilitySet {
	spec := r.spec
	result := runtime.CapabilitySet{}
	for _, c := range []runtime.Capability{runtime.CapabilityChat, runtime.CapabilityChatStream} {
		result[c] = runtime.CapabilityEvidence{Capability: c, Level: runtime.SupportSupported, Source: runtime.SourceRuntimeProfile, Detail: "isolated " + spec.Label + " CLI headless adapter"}
	}
	for _, c := range []runtime.Capability{runtime.CapabilityTools, runtime.CapabilityParallelToolCalls, runtime.CapabilityStructuredOutput,
		runtime.CapabilityVision, runtime.CapabilityEmbeddings, runtime.CapabilityImageGeneration} {
		result[c] = runtime.CapabilityEvidence{Capability: c, Level: runtime.SupportUnsupported, Source: runtime.SourceRuntimeProfile, Detail: spec.Label + " CLI headless adapter"}
	}
	if spec.Kind == runtime.KindClaudeCodeAgent {
		if r.collabReady.Load() {
			const cap = runtime.CapabilityAgentRun
			result[cap] = runtime.CapabilityEvidence{Capability: cap, Level: runtime.SupportSupported, Source: runtime.SourceRuntimeProfile, Detail: "Claude Code Agent with a persistent workspace"}
		}
		if r.cfg.SupportsSafeguards {
			const cap = runtime.CapabilityMessagesSafeguards
			result[cap] = runtime.CapabilityEvidence{Capability: cap, Level: runtime.SupportSupported, Source: runtime.SourceConfigOverride, Detail: "Configured upstream supports Messages safeguards"}
		}
		for _, c := range []runtime.Capability{runtime.CapabilityMessagesNative, runtime.CapabilityMessagesProtocolHeaders, runtime.CapabilityTools, runtime.CapabilityParallelToolCalls, runtime.CapabilityVision, runtime.CapabilityDocumentInput} {
			result[c] = runtime.CapabilityEvidence{Capability: c, Level: runtime.SupportSupported, Source: runtime.SourceRuntimeProfile, Detail: "Claude Code Agent Messages relay"}
		}
	}
	if spec.Kind == runtime.KindAntigravity {
		for _, c := range []runtime.Capability{runtime.CapabilityStructuredOutput, runtime.CapabilityTools} {
			result[c] = runtime.CapabilityEvidence{Capability: c, Level: runtime.SupportSupported, Source: runtime.SourceRuntimeProfile, Detail: "Antigravity CLI JSON Schema output"}
		}
	}
	return result
}

// Probe verifies the local CLI can report its model catalogue.
// Probe 验证本地 CLI 能够报告模型目录。
func (r *Runtime) Probe(ctx context.Context) (runtime.ProbeResult, error) {
	_, err := r.inspect(ctx)
	return runtime.ProbeResult{Kind: r.spec.Kind, IdentityVerified: err == nil, Evidence: "local " + r.spec.Label + " CLI model catalogue", ProbedAt: r.deps.Clock.Now()}, err
}

// Health checks the CLI without issuing a model inference request.
// Health 检查 CLI 状态，不发起模型推理请求。
func (r *Runtime) Health(ctx context.Context) (runtime.HealthReport, error) {
	start := r.deps.Clock.Now()
	_, err := r.inspect(ctx)
	if errors.Is(err, runtime.ErrConcurrencyLimit) {
		err = nil // Skip a busy login's health check.
	}
	report := runtime.HealthReport{State: runtime.StateHealthy, CheckedAt: r.deps.Clock.Now(), Latency: r.deps.Clock.Now().Sub(start)}
	if err != nil {
		report.State = runtime.StateUnhealthy
		report.ErrorSummary = "local " + r.spec.Label + " CLI unavailable"
	}
	return report, err
}

// Discover publishes the locally signed-in model catalogue.
// Discover 发布本机已登录账户的模型目录。
func (r *Runtime) Discover(ctx context.Context) (runtime.Discovery, error) {
	models, err := r.inspect(ctx)
	return runtime.Discovery{Models: models, Capabilities: r.capabilities(), DiscoveredAt: r.deps.Clock.Now()}, err
}

// ListModels reads models from the local CLI, without inference.
// ListModels 从本地 CLI 读取模型，不执行推理。
func (r *Runtime) ListModels(ctx context.Context) ([]runtime.Model, error) { return r.inspect(ctx) }

// chatStream adds process cancellation to ChanStream: Close stops the CLI and
// waits for it to be reaped.
// chatStream 在 ChanStream 之上加入进程取消：Close 会终止 CLI 并等待回收。
type chatStream[T any] struct {
	*runtime.ChanStream[T]
	cancel context.CancelCauseFunc
	done   chan struct{}
}

func (s *chatStream[T]) Close() error {
	s.cancel(runtime.ErrStreamClosed)
	_ = s.ChanStream.Close()
	<-s.done
	return nil
}

// ChatStream streams reply and thinking deltas with synchronous
// backpressure; the final event is sent only after the CLI has finished
// successfully. req.Reasoning is a hint: it becomes the CLI's thinking flags
// where the cliSpec has a ReasoningArgs, the effort level of a Claude Code
// Agent task (see claudeEffort), and is dropped otherwise.
//
// ChatStream 以同步背压流式发送回复与思考增量；最终事件只在 CLI 成功结束后发送。
// req.Reasoning 是提示：cliSpec 有 ReasoningArgs 时转为该 CLI 的思考参数；Claude Code
// Agent 任务转为思考强度（见 claudeEffort）；否则丢弃。
func (r *Runtime) ChatStream(parent context.Context, req runtime.ChatRequest) (runtime.Stream[runtime.ChatEvent], error) {
	return r.chatStream(parent, req, true)
}

func (r *Runtime) chatStream(parent context.Context, req runtime.ChatRequest, live bool) (runtime.Stream[runtime.ChatEvent], error) {
	var output antigravityOutput
	if r.spec.Kind == runtime.KindAntigravity {
		var err error
		output, err = prepareAntigravityOutput(req)
		if err != nil {
			return nil, r.wrap("chat_stream", err)
		}
	}
	var prompt string
	agent := r.spec.Kind == runtime.KindClaudeCodeAgent
	direct := agent && req.ClaudeAgentDirect()
	if direct {
		if err := validateCallerTools(req); err != nil {
			return nil, r.wrap("chat_stream", err)
		}
	} else if !agent {
		var err error
		prompt, err = buildPrompt(r.spec, req, output)
		if err != nil {
			return nil, r.wrap("chat_stream", err)
		}
	}
	if !r.knownModel(req.Model) {
		return nil, r.wrap("chat_stream", ErrRequest)
	}
	model := r.cliModel(req.Model, req.Reasoning)
	if r.spec.Kind == runtime.KindAntigravity {
		if held := cliprocess.Held(r.deps, r.spec.Kind, r.cfg.ID, model, "chat_stream"); held != nil {
			return nil, held
		}
	}
	if !direct && req.MaxTokens != nil && r.deps.Logger != nil {
		r.deps.Logger.Warn(r.spec.Label + " compatibility mode: output token limit is not enforced / 兼容模式：输出 token 上限不生效")
	}
	id := string(r.spec.Kind) + "-" + randomHex()
	responseModel := req.Model
	if agent && req.PublicModel != "" {
		responseModel = req.PublicModel
	}
	deadline := r.deps.Clock.Now().Add(r.cfg.RequestTimeout)
	return startCLIStream(r, parent, "chat_stream", model, func(ctx context.Context, touch func(), s *chatStream[runtime.ChatEvent]) error {
		var round *cliphase.Round
		if r.spec.Kind == runtime.KindAntigravity {
			round = cliphase.NewRound(r.deps.Clock)
			round.HistoryBytes, round.SchemaBytes, round.Tools = len(prompt), len(output.schema), len(req.Tools)
		}
		first := true
		emit := func(event runtime.ChatEvent) error {
			if round != nil && first {
				round.Mark(cliphase.FirstEvent)
			}
			event.ID, event.Model = id, responseModel
			if first {
				event.Delta.Role = "assistant"
				first = false
			}
			// SendContext, not Send: a consumer that stops reading must not
			// keep the process alive past a deadline or Runtime.Close.
			// 用 SendContext 而不是 Send：停止读取的消费方不能让进程在期限到达
			// 或 Runtime.Close 之后仍然存活。
			if !s.SendContext(ctx, event) {
				if ctx.Err() != nil {
					return context.Cause(ctx)
				}
				return errConsumerGone
			}
			return nil
		}
		var input agentInput
		if agent {
			prepared, err := r.prepareMedia(ctx, req)
			if err != nil {
				return err
			}
			if direct {
				return r.callerChat(ctx, model, prepared, touch, emit)
			}
			input, err = r.agentPrompt(prepared, live)
			if err != nil {
				return err
			}
		}
		return withHome(r.spec, r.executable, r.env, func(c *call) error {
			c.ctx, c.touch, c.deadline = ctx, touch, deadline
			if r.spec.Kind == runtime.KindClaudeCodeAgent {
				if r.cfg.AgentMode == runtime.AgentModeNative {
					return r.runNativeAgent(c, model, input, emit)
				}
				return r.runAgent(c, model, input, emit)
			}
			c.round = round
			err := runTurn(c, model, prompt, req.Reasoning, output, emit)
			if round != nil {
				if err == nil {
					round.Mark(cliphase.Done)
				}
				round.Log(ctx, r.deps.Logger, "Antigravity round finished", r.cfg.ID, r.spec.Kind, model, "model", err)
			}
			return err
		})
	})
}

func startCLIStream[T any](r *Runtime, parent context.Context, operation, model string, run func(context.Context, func(), *chatStream[T]) error) (runtime.Stream[T], error) {
	return startCLIStreamFor(r, parent, operation, model, r.cfg.RequestTimeout, r.cfg.StreamIdleTimeout, run)
}

// startCLIStreamFor is startCLIStream with its own deadlines; zero means none.
// startCLIStreamFor 是带有自己期限的 startCLIStream；零表示没有期限。
func startCLIStreamFor[T any](r *Runtime, parent context.Context, operation, model string, timeout, idle time.Duration, run func(context.Context, func(), *chatStream[T]) error) (runtime.Stream[T], error) {
	release, err := r.limiter.Acquire()
	if err != nil {
		return nil, err
	}
	parent, cancel := context.WithCancelCause(parent)
	ctx, finish, touch, err := r.operation(parent, timeout, idle)
	if err != nil {
		release()
		cancel(err)
		return nil, err
	}
	s := &chatStream[T]{ChanStream: runtime.NewChanStream[T](0), cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(s.done)
		defer release()
		defer finish()
		defer cancel(errFinished)
		started := r.deps.Clock.Now()
		err := run(ctx, touch, s)
		if cause := context.Cause(ctx); err != nil && cause != nil && !errors.Is(cause, errFinished) {
			err = cause
		}
		if errors.Is(err, errConsumerGone) || errors.Is(err, runtime.ErrStreamClosed) {
			return
		}
		if errors.Is(err, errAntigravityQuota) {
			s.CloseWithError(cliprocess.Refused(r.deps, r.spec.Kind, r.cfg.ID, model, operation, time.Time{}, err))
			return
		}
		if err == nil && r.spec.Kind == runtime.KindAntigravity {
			cliprocess.Succeeded(r.deps, r.cfg.ID, model, started)
		}
		s.CloseWithError(r.wrap(operation, err))
	}()
	return s, nil
}

// Chat collects a bounded non-streaming response using the same process
// driver; thinking deltas are gathered into ReasoningContent, apart from the
// reply, under the same per-turn maxTextBytes bound.
//
// Chat 使用相同进程驱动收集有大小限制的非流式响应；思考增量与回复分开，聚合进
// ReasoningContent，同样受每回合 maxTextBytes 上限约束。
func (r *Runtime) Chat(ctx context.Context, req runtime.ChatRequest) (runtime.ChatResponse, error) {
	s, err := r.chatStream(ctx, req, false)
	if err != nil {
		return runtime.ChatResponse{}, err
	}
	defer s.Close()
	var content, reasoning, thinking strings.Builder
	var args []*strings.Builder
	slots := map[int]int{} // stream tool-call index -> response slot / 流中工具调用序号 -> 响应位置
	response := runtime.ChatResponse{Message: runtime.ChatMessage{Role: "assistant"}, CreatedAt: r.deps.Clock.Now()}
	for {
		event, err := s.Recv()
		if err == io.EOF {
			response.Message.Content = content.String()
			response.Message.ReasoningContent = reasoning.String()
			for i := range args {
				response.Message.ToolCalls[i].Function.Arguments = args[i].String()
			}
			return response, nil
		}
		if err != nil {
			return runtime.ChatResponse{}, err
		}
		response.ID, response.Model = event.ID, event.Model
		content.WriteString(event.Delta.Content)
		reasoning.WriteString(event.Delta.ReasoningContent)
		thinking.WriteString(event.Delta.ReasoningContent)
		if src := event.Delta.ReasoningBlock; src != nil {
			block := *src
			if block.Type == runtime.ReasoningBlockThinking && block.Thinking == "" {
				block.Thinking = thinking.String()
			}
			response.Message.ReasoningBlocks = append(response.Message.ReasoningBlocks, block)
			thinking.Reset()
		}
		for _, call := range event.Delta.ToolCalls {
			if call.Index < 0 {
				return runtime.ChatResponse{}, r.wrap("chat", ErrProtocol)
			}
			// A delta carrying an ID opens a new call; later deltas with the
			// same stream index extend it. Emitters that send each complete
			// call at index 0 (Antigravity) therefore still yield separate calls.
			// 带 ID 的增量开启新调用，之后同一流序号的增量追加到该调用。逐条以序号 0
			// 发送完整调用的方言（Antigravity）因此仍得到各自独立的调用。
			slot, ok := slots[call.Index]
			if call.ID != "" || !ok {
				slot = len(response.Message.ToolCalls)
				slots[call.Index] = slot
				response.Message.ToolCalls = append(response.Message.ToolCalls, runtime.ToolCall{})
				args = append(args, &strings.Builder{})
			}
			dst := &response.Message.ToolCalls[slot]
			dst.ID += call.ID
			dst.Type += call.Type
			dst.Function.Name += call.Function.Name
			args[slot].WriteString(call.Function.Arguments)
		}
		if event.FinishReason != "" {
			response.FinishReason = event.FinishReason
		}
		if event.Usage != nil {
			response.Usage = *event.Usage
		}
	}
}

// Embed rejects embeddings because these CLIs are conversational backends.
// Embed 拒绝嵌入请求，这些 CLI 是对话型后端。
func (r *Runtime) Embed(context.Context, runtime.EmbeddingRequest) (runtime.EmbeddingResponse, error) {
	return runtime.EmbeddingResponse{}, r.wrap("embed", errUnsupported)
}

// Transcribe rejects audio transcription, which the CLIs do not expose.
// Transcribe 拒绝 CLI 未提供的音频转录。
func (r *Runtime) Transcribe(context.Context, runtime.AudioTranscriptionRequest, io.Reader) (runtime.AudioTranscriptionResponse, error) {
	return runtime.AudioTranscriptionResponse{}, r.wrap("transcribe", errUnsupported)
}

// Rerank rejects reranking, which the CLIs do not expose.
// Rerank 拒绝 CLI 未提供的重排。
func (r *Runtime) Rerank(context.Context, runtime.RerankRequest) (runtime.RerankResponse, error) {
	return runtime.RerankResponse{}, r.wrap("rerank", errUnsupported)
}

func randomHex() string { return idgen.New() }
