package comfyui

import (
	"bytes"
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"AIServeWeave/common/runtime"
)

const (
	// maxNodeTypes bounds how many node type names one Discover keeps. A
	// stock ComfyUI reports a few hundred; a heavily modded one can report
	// thousands, and the list is only used for scheduling decisions.
	maxNodeTypes = 5000

	// maxModelFiles bounds how many model files one Discover keeps across
	// all folders, for the same reason.
	maxModelFiles = 5000

	// modelFolderConcurrency bounds how many /models/{folder} requests
	// Discover issues at once, so a server with many folders is not hit
	// with a burst.
	modelFolderConcurrency = 4

	// submittedTTL is how long a successful Submit stays answerable by its
	// idempotency key. The key exists so that a retry of the same request
	// (the Gateway re-sending after a lost response or a failover) gets the
	// original run back; those retries arrive within seconds to a few
	// minutes of the original, so an hour is a wide margin, while a key
	// older than that belongs to a run ComfyUI itself has long since moved
	// out of its queue.
	//
	// submittedTTL 是一次成功的 Submit 能凭其幂等键被再次应答的时长。幂等键的用途是
	// 让同一请求的重试（Gateway 因响应丢失或故障切换而重发）拿回原来的运行；这类
	// 重试在原请求之后几秒到几分钟内到达，所以一小时已是很宽的余量，而更老的键
	// 对应的运行早已被 ComfyUI 自己移出队列。
	submittedTTL = time.Hour

	// maxSubmitted caps how many completed idempotency keys are remembered,
	// oldest first out, so a node under a steady stream of keyed submissions
	// cannot grow the table without bound within the TTL. 10000 entries is
	// about a megabyte, and at one submission per second still covers the
	// last three hours, comfortably more than the TTL.
	//
	// maxSubmitted 限制记住的已完成幂等键数量，先进先出淘汰，使节点在持续的带键
	// 提交下也不会在 TTL 之内让表无界增长。10000 条约一兆字节，即便每秒一次提交
	// 也能覆盖最近三小时，远多于 TTL。
	maxSubmitted = 10000
)

// Runtime is the ComfyUI adapter. It is safe for concurrent use.
//
// Unlike the LLM adapters it implements runtime.WorkflowRuntime: ComfyUI
// executes asynchronous graphs, not synchronous completions, so forcing it
// behind the inference interface would mean inventing a request/response
// shape the backend does not have.
type Runtime struct {
	cfg    runtime.Config
	logger *slog.Logger
	clock  runtime.Clock

	client  *Client
	limiter *runtime.Limiter
	events  *eventMux
	metrics *recorder

	discovery atomic.Pointer[runtime.Discovery]
	closed    atomic.Bool

	// submitted maps an upper-layer idempotency key to the Submit that owns
	// it, so a retried Submit returns the original run instead of queueing
	// the same workflow twice. ComfyUI has no idempotency of its own, and a
	// duplicate submission costs real GPU time and produces a second set of
	// outputs.
	//
	// An entry is claimed before the submission starts and resolved when it
	// ends, so two concurrent Submits with one key cannot both reach ComfyUI:
	// the second waits for the first. Only a successful result is kept; a
	// failed attempt releases the key so a retry runs for real. Completed
	// entries are queued in submittedOrder (oldest first) and dropped after
	// submittedTTL or once more than maxSubmitted are held.
	//
	// submitted 把上层幂等键映射到拥有它的那次 Submit，使重试的 Submit 返回原来
	// 的运行，而不是把同一个工作流排两次队。ComfyUI 自身没有幂等性，重复提交会
	// 耗费真实的 GPU 时间并产生第二份输出。
	//
	// 条目在提交开始前占位、结束时落定，所以同一个键的两个并发 Submit 不可能都
	// 到达 ComfyUI：后者等待前者。只保留成功的结果；失败的尝试会释放该键，使重试
	// 真正去执行。已完成的条目按完成先后记在 submittedOrder 里，超过 submittedTTL
	// 或数量超过 maxSubmitted 时丢弃。
	submitMu       sync.Mutex
	submitted      map[string]*submitEntry
	submittedOrder *list.List // of string keys, oldest completion first
}

// submitEntry is one idempotency key's submission. done is closed when the
// owning Submit finishes; ok, run and expires are written before that and are
// only read after it (or under submitMu).
//
// submitEntry 是一个幂等键对应的提交。done 在所属 Submit 结束时关闭；ok、run 与
// expires 在此之前写入，只在此之后（或持有 submitMu 时）读取。
type submitEntry struct {
	done    chan struct{}
	ok      bool
	run     runtime.WorkflowRun
	expires time.Time
	elem    *list.Element // position in submittedOrder once completed
}

// Compile-time proof that the adapter satisfies the workflow contract.
var _ runtime.WorkflowRuntime = (*Runtime)(nil)

// New builds a ComfyUI Runtime for a normalized, validated Config. It
// performs no network I/O; Manager owns Probe, Discover and scheduling.
//
// New has the signature of runtime.Factory, so it can be registered with
// runtime.Registry.Register(runtime.KindComfyUI, comfyui.New).
func New(cfg runtime.Config, deps runtime.Dependencies) (runtime.Runtime, error) {
	if cfg.Kind == "" {
		cfg.Kind = runtime.KindComfyUI
	}
	if cfg.Kind != runtime.KindComfyUI {
		return nil, &runtime.RuntimeError{
			Code:      runtime.ErrorInvalidConfig,
			RuntimeID: cfg.ID,
			Kind:      cfg.Kind,
			Operation: "create_runtime",
			Message:   fmt.Sprintf("the comfyui adapter cannot serve kind %q", cfg.Kind),
		}
	}
	if deps.WSDialer == nil {
		return nil, &runtime.RuntimeError{
			Code:      runtime.ErrorInvalidConfig,
			RuntimeID: cfg.ID,
			Kind:      runtime.KindComfyUI,
			Operation: "create_runtime",
			Message:   "a WSDialer is required: ComfyUI reports progress only over its WebSocket",
		}
	}

	client, err := NewClient(ClientConfig{
		BaseURL:    cfg.BaseURL,
		APIKey:     cfg.APIKey,
		Headers:    cfg.Headers,
		HTTPClient: deps.HTTPClient,
		RuntimeID:  cfg.ID,
	})
	if err != nil {
		return nil, &runtime.RuntimeError{
			Code:      runtime.ErrorInvalidConfig,
			RuntimeID: cfg.ID,
			Kind:      runtime.KindComfyUI,
			Operation: "create_runtime",
			Message:   err.Error(),
			Cause:     err,
		}
	}

	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	clock := deps.Clock
	if clock == nil {
		clock = runtime.NewSystemClock()
	}

	return &Runtime{
		cfg:            cfg,
		logger:         logger,
		clock:          clock,
		client:         client,
		limiter:        runtime.NewLimiter(cfg.MaxConcurrent),
		events:         newEventMux(client, deps.WSDialer, clock, logger, newClientID()),
		metrics:        newRecorder(deps.Metrics),
		submitted:      make(map[string]*submitEntry),
		submittedOrder: list.New(),
	}, nil
}

// Descriptor reports the instance's stable identity and scheduling summary.
func (r *Runtime) Descriptor() runtime.Descriptor {
	return runtime.Descriptor{
		ID:            r.cfg.ID,
		Kind:          runtime.KindComfyUI,
		BaseURL:       r.cfg.BaseURL,
		MaxConcurrent: r.cfg.MaxConcurrent,
		Exclusive:     r.cfg.Exclusive,
	}
}

// Probe verifies the endpoint is a ComfyUI server via GET /system_stats,
// which reports the running version and devices without touching the queue.
func (r *Runtime) Probe(ctx context.Context) (runtime.ProbeResult, error) {
	if err := r.checkOpen("probe"); err != nil {
		return runtime.ProbeResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.ProbeTimeout)
	defer cancel()

	stats, err := r.client.SystemStats(ctx, "probe")
	if err != nil {
		return runtime.ProbeResult{}, r.asProbeMismatch(err, "probe", pathSystemStats)
	}
	if len(stats.Devices) == 0 && stats.System.ComfyUIVersion == "" && stats.System.PythonVersion == "" {
		// A 200 with none of these fields is some other service answering
		// on this path, not a ComfyUI server.
		return runtime.ProbeResult{}, &runtime.RuntimeError{
			Code:      runtime.ErrorProbeMismatch,
			RuntimeID: r.cfg.ID,
			Kind:      runtime.KindComfyUI,
			Operation: "probe",
			Message:   fmt.Sprintf("%s answered without any ComfyUI system or device fields", pathSystemStats),
		}
	}

	return runtime.ProbeResult{
		Kind:             runtime.KindComfyUI,
		Version:          stats.System.ComfyUIVersion,
		IdentityVerified: true,
		Evidence: fmt.Sprintf("GET %s reported ComfyUI version %s on %d device(s)",
			pathSystemStats, versionOrUnknown(stats.System.ComfyUIVersion), len(stats.Devices)),
		ProbedAt: r.clock.Now(),
	}, nil
}

// Health calls GET /system_stats, which answers from process state without
// queueing work, so a server busy rendering still reports promptly. On a
// successful liveness check it also reads GET /queue for the occupancy
// signal described on HealthReport; that second call is best-effort and
// never turns a live server into an unhealthy report.
//
// Health 调用 GET /system_stats，它从进程状态直接作答、不排队等待，因此即便服务器
// 正忙于渲染也能及时响应。存活性确认成功后，它还会调用一次 GET /queue 获取
// HealthReport 文档注释里说的占用信号；这第二次调用是尽力而为的，绝不会把一个存活
// 的服务器变成不健康的报告。
func (r *Runtime) Health(ctx context.Context) (runtime.HealthReport, error) {
	if err := r.checkOpen("health"); err != nil {
		return runtime.HealthReport{State: runtime.StateClosed, CheckedAt: r.clock.Now()}, err
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.ProbeTimeout)
	defer cancel()

	start := r.clock.Now()
	_, err := r.client.SystemStats(ctx, "health")
	checkedAt := r.clock.Now()
	if err != nil {
		return runtime.HealthReport{
			State:        runtime.StateUnhealthy,
			Latency:      checkedAt.Sub(start),
			CheckedAt:    checkedAt,
			ErrorSummary: errorSummary(err),
		}, err
	}
	running, pending := r.queueOccupancy(ctx)
	return runtime.HealthReport{
		State:        runtime.StateHealthy,
		Latency:      checkedAt.Sub(start),
		CheckedAt:    checkedAt,
		QueueRunning: running,
		QueuePending: pending,
	}, nil
}

// queueOccupancy reads the current queue depth for the scheduler's P2
// realtime-utilization ranking signal (STATUS.md). A failure here must not
// fail the health check itself — liveness is already established by the
// SystemStats call above — so it is logged and reported as 0, the same value
// an unreported runtime kind always carries.
//
// queueOccupancy 为调度器的 P2 实时利用率排序信号（STATUS.md）读取当前队列深度。
// 这里失败不能让健康检查本身失败——存活性已经由上面的 SystemStats 调用确认——因此
// 只记录日志并报告为 0，与未上报该信号的运行时种类恒为的值相同。
func (r *Runtime) queueOccupancy(ctx context.Context) (running, pending int) {
	queue, err := r.client.Queue(ctx, "health")
	if err != nil {
		r.logger.Warn("comfyui health check could not read queue depth",
			"runtime_id", r.cfg.ID, "error", errorSummary(err))
		return 0, 0
	}
	r.metrics.Queue(r.cfg.ID, len(queue.RunningIDs), len(queue.PendingIDs))
	return len(queue.RunningIDs), len(queue.PendingIDs)
}

// Discover reports the running version, the node types the server can
// execute and the model files it can load. Only /system_stats is required:
// the rest are newer routes that older builds do not serve, and a missing
// one produces a warning rather than an unusable instance.
func (r *Runtime) Discover(ctx context.Context) (runtime.Discovery, error) {
	if err := r.checkOpen("discover"); err != nil {
		return runtime.Discovery{}, err
	}

	stats, err := r.client.SystemStats(ctx, "discover")
	if err != nil {
		return runtime.Discovery{}, err
	}

	var warnings []string
	nodeTypes, nodeWarnings := r.discoverNodeTypes(ctx)
	warnings = append(warnings, nodeWarnings...)

	models, modelWarnings := r.discoverModels(ctx)
	warnings = append(warnings, modelWarnings...)

	if _, err := r.client.Features(ctx); err != nil {
		// /features is informational and absent on older builds; it must
		// not decide whether an instance is usable.
		warnings = append(warnings, fmt.Sprintf("optional %s was not usable: %s", pathFeatures, errorSummary(err)))
	}

	caps := runtime.Merge(endpointCapabilities(), r.overrideCapabilities())
	warnings = append(warnings, conflictWarnings(caps)...)

	discovery := runtime.Discovery{
		Version:      stats.System.ComfyUIVersion,
		Models:       models,
		NodeTypes:    nodeTypes,
		Capabilities: caps,
		Warnings:     warnings,
		DiscoveredAt: r.clock.Now(),
	}
	r.discovery.Store(&discovery)
	return discovery, nil
}

func (r *Runtime) discoverNodeTypes(ctx context.Context) ([]string, []string) {
	keys, truncated, err := r.client.ObjectInfoKeys(ctx, maxNodeTypes)
	if err != nil {
		return nil, []string{fmt.Sprintf("optional %s was not usable: %s", pathObjectInfo, errorSummary(err))}
	}
	sort.Strings(keys)
	if truncated {
		return keys, []string{fmt.Sprintf("%s reported more than %d node types; the list was truncated", pathObjectInfo, maxNodeTypes)}
	}
	return keys, nil
}

// discoverModels lists each model folder's files, bounded in both fan-out
// and total size. Capabilities are left unknown: a checkpoint file's name
// says nothing about what it can do, and guessing from it is exactly the
// inference this package refuses to make.
func (r *Runtime) discoverModels(ctx context.Context) ([]runtime.Model, []string) {
	folders, err := r.client.ModelFolders(ctx)
	if err != nil {
		return nil, []string{fmt.Sprintf("optional %s was not usable: %s", pathModels, errorSummary(err))}
	}

	var (
		mu       sync.Mutex
		models   []runtime.Model
		warnings []string
		wg       sync.WaitGroup
		sem      = make(chan struct{}, modelFolderConcurrency)
	)
	for _, folder := range folders {
		wg.Add(1)
		go func(folder string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}

			files, err := r.client.ModelFiles(ctx, folder)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("model folder %q could not be listed: %s", folder, errorSummary(err)))
				return
			}
			for _, file := range files {
				models = append(models, runtime.Model{ID: folder + "/" + file})
			}
		}(folder)
	}
	wg.Wait()

	sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
	sort.Strings(warnings)
	if len(models) > maxModelFiles {
		models = models[:maxModelFiles]
		warnings = append(warnings, fmt.Sprintf("more than %d model files were reported; the list was truncated", maxModelFiles))
	}
	return models, warnings
}

// Submit queues an API Format workflow. The event stream is connected
// first: ComfyUI starts executing as soon as the queue accepts the job, and
// a connection opened afterwards would miss the beginning of the run.
func (r *Runtime) Submit(ctx context.Context, req runtime.WorkflowRequest) (runtime.WorkflowRun, error) {
	if err := r.checkOpen("submit"); err != nil {
		return runtime.WorkflowRun{}, err
	}
	if err := r.requireCapability("submit", runtime.CapabilityWorkflowExecution); err != nil {
		return runtime.WorkflowRun{}, err
	}
	if !isJSONObject(req.Template) {
		return runtime.WorkflowRun{}, &runtime.RuntimeError{
			Code:      runtime.ErrorInvalidConfig,
			RuntimeID: r.cfg.ID,
			Kind:      runtime.KindComfyUI,
			Operation: "submit",
			Message:   "template must be a JSON object in ComfyUI API Format",
		}
	}

	if req.IdempotencyKey == "" {
		return r.submit(ctx, req)
	}
	for {
		entry, owner := r.claimSubmitted(req.IdempotencyKey)
		if owner {
			return r.submitClaimed(ctx, req, entry)
		}
		// Another Submit holds this key: wait for its outcome instead of
		// submitting a second time. If it fails the key is released and the
		// loop claims it again, so a transient failure on the first caller
		// (its own cancelled context, say) does not fail the others.
		waitCtx, cancel := context.WithTimeout(ctx, r.cfg.RequestTimeout)
		select {
		case <-entry.done:
			cancel()
		case <-waitCtx.Done():
			cancel()
			return runtime.WorkflowRun{}, &runtime.RuntimeError{
				Code:      runtime.ErrorTimeout,
				RuntimeID: r.cfg.ID,
				Kind:      runtime.KindComfyUI,
				Operation: "submit",
				Message:   "gave up waiting for the in-flight submission with the same idempotency key",
				Retryable: true,
				Cause:     waitCtx.Err(),
			}
		}
		if entry.ok {
			return entry.run, nil
		}
	}
}

// submitClaimed runs the submission for a key this call owns and resolves the
// key whatever happens, including a panic, so waiters are never left blocked.
func (r *Runtime) submitClaimed(ctx context.Context, req runtime.WorkflowRequest, entry *submitEntry) (run runtime.WorkflowRun, err error) {
	succeeded := false
	defer func() { r.resolveSubmitted(req.IdempotencyKey, entry, run, succeeded) }()
	run, err = r.submit(ctx, req)
	succeeded = err == nil
	return run, err
}

// submit performs one real submission to ComfyUI.
func (r *Runtime) submit(ctx context.Context, req runtime.WorkflowRequest) (runtime.WorkflowRun, error) {
	release, err := r.limiter.Acquire()
	if err != nil {
		return runtime.WorkflowRun{}, r.annotate("submit", err)
	}
	defer release()

	ctx, cancel := context.WithTimeout(ctx, r.cfg.RequestTimeout)
	defer cancel()

	if err := r.events.ensureConnected(ctx); err != nil {
		return runtime.WorkflowRun{}, err
	}

	clientID := req.ClientID
	if clientID == "" {
		clientID = r.events.clientID
	}
	resp, err := r.client.SubmitPrompt(ctx, promptRequest{
		Prompt:   req.Template,
		ClientID: clientID,
	})
	if err != nil {
		return runtime.WorkflowRun{}, err
	}

	return runtime.WorkflowRun{
		ID:          resp.PromptID,
		RuntimeID:   r.cfg.ID,
		SubmittedAt: r.clock.Now(),
	}, nil
}

// Subscribe returns the event stream for one run. Callers must close it.
//
// Events are best-effort by design: they can be missed across a reconnect
// and are dropped for a subscriber that stops reading, so Status — which
// reads History — remains the authority on how a run ended.
func (r *Runtime) Subscribe(ctx context.Context, runID string) (runtime.Stream[runtime.WorkflowEvent], error) {
	if err := r.checkOpen("subscribe"); err != nil {
		return nil, err
	}
	if err := r.requireCapability("subscribe", runtime.CapabilityWorkflowEvents); err != nil {
		return nil, err
	}
	if err := r.events.ensureConnected(ctx); err != nil {
		return nil, err
	}
	return r.events.subscribe(runID)
}

// Status reports a run's state from the server's own records: History when
// the run has finished, the queue while it is waiting or executing. Events
// are never consulted, so a status is correct even for a caller that
// subscribed late or was disconnected.
func (r *Runtime) Status(ctx context.Context, runID string) (runtime.WorkflowStatus, error) {
	if err := r.checkOpen("status"); err != nil {
		return runtime.WorkflowStatus{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.RequestTimeout)
	defer cancel()

	entry, found, err := r.client.History(ctx, "status", runID)
	if err != nil {
		return runtime.WorkflowStatus{}, err
	}
	if found {
		return statusFromHistory(entry), nil
	}

	queue, err := r.client.Queue(ctx, "status")
	if err != nil {
		return runtime.WorkflowStatus{}, err
	}
	r.metrics.Queue(r.cfg.ID, len(queue.RunningIDs), len(queue.PendingIDs))
	if queue.isRunning(runID) {
		return runtime.WorkflowStatus{State: runtime.WorkflowRunning}, nil
	}
	if position := queue.Position(runID); position > 0 {
		return runtime.WorkflowStatus{State: runtime.WorkflowPending, QueuePosition: position}, nil
	}

	// Neither queued nor recorded. ComfyUI keeps history in memory, so this
	// is what a restarted server looks like; reporting it as pending would
	// leave the caller waiting for a run that no longer exists.
	return runtime.WorkflowStatus{
		State:        runtime.WorkflowFailed,
		ErrorSummary: "the run is in neither the queue nor the history; the server may have been restarted",
	}, nil
}

// statusFromHistory normalizes one history entry. The status string decides
// success or failure, and the message log decides whether a failure was
// actually an interruption — ComfyUI records both as a non-success run.
func statusFromHistory(entry historyEntry) runtime.WorkflowStatus {
	interrupted, summary, outOfMemory := scanHistoryMessages(entry.Status.Messages)

	switch {
	case interrupted:
		return runtime.WorkflowStatus{State: runtime.WorkflowCancelled, ErrorSummary: summary}
	case entry.Status.StatusStr == "success":
		return runtime.WorkflowStatus{State: runtime.WorkflowSucceeded}
	case entry.Status.StatusStr == "error":
		if summary == "" {
			summary = "the workflow failed; see the run's history for the failing node"
		}
		return runtime.WorkflowStatus{State: runtime.WorkflowFailed, ErrorSummary: summary, OutOfMemory: outOfMemory}
	case !entry.Status.Completed:
		return runtime.WorkflowStatus{State: runtime.WorkflowRunning}
	default:
		return runtime.WorkflowStatus{State: runtime.WorkflowSucceeded}
	}
}

// scanHistoryMessages walks the [event_name, payload] pairs a history entry
// carries, looking only for the two that change the normalized state.
func scanHistoryMessages(messages [][]json.RawMessage) (interrupted bool, summary string, outOfMemory bool) {
	for _, message := range messages {
		if len(message) == 0 {
			continue
		}
		var name string
		if err := json.Unmarshal(message[0], &name); err != nil {
			continue
		}
		switch name {
		case "execution_interrupted":
			interrupted = true
		case "execution_error":
			if len(message) > 1 {
				var oom bool
				var raw string
				raw, oom = errorMessageFromHistory(message[1])
				summary = truncate(raw, maxErrorMessageLen)
				outOfMemory = oom
			}
		}
	}
	return interrupted, summary, outOfMemory
}

// errorMessageFromHistory renders one execution_error payload's node,
// exception type and message into a human-readable summary, and classifies
// it as an out-of-memory failure (STATUS.md's A06) from the same exception
// type/message a PyTorch-backed node raises for CUDA/host memory
// exhaustion — the only structured signal ComfyUI's history gives an
// adapter for this, since the server itself does not label OOM as a
// distinct status.
//
// errorMessageFromHistory 把一条 execution_error 载荷的节点、异常类型与消息
// 渲染成可读摘要，并（STATUS.md 的 A06）从同一份异常类型/消息里判断这是否是
// 一次显存/内存耗尽失败——这是 ComfyUI 的 history 能为适配器提供的唯一结构化
// 信号，因为服务端自己并不把 OOM 标记为一个独立状态。PyTorch 支撑的节点在
// CUDA 或宿主内存耗尽时正是抛出这类异常类型/消息。
func errorMessageFromHistory(payload json.RawMessage) (message string, outOfMemory bool) {
	var detail struct {
		NodeID           any    `json:"node_id"`
		NodeType         string `json:"node_type"`
		ExceptionType    string `json:"exception_type"`
		ExceptionMessage string `json:"exception_message"`
	}
	if err := json.Unmarshal(payload, &detail); err != nil {
		return "the workflow failed", false
	}
	outOfMemory = looksLikeOutOfMemory(detail.ExceptionType, detail.ExceptionMessage)
	node := ""
	switch id := detail.NodeID.(type) {
	case string:
		node = id
	case float64:
		node = strconv.FormatInt(int64(id), 10)
	}
	if node == "" && detail.NodeType == "" {
		return detail.ExceptionMessage, outOfMemory
	}
	return fmt.Sprintf("node %s (%s): %s %s", node, detail.NodeType, detail.ExceptionType, detail.ExceptionMessage), outOfMemory
}

// looksLikeOutOfMemory reports whether an exception type/message pair from
// ComfyUI's history matches the shapes PyTorch raises for CUDA or host
// memory exhaustion (e.g. "torch.cuda.OutOfMemoryError", "CUDA out of
// memory"). It is a best-effort text match, not a stable API contract: a
// custom node or a future PyTorch release may phrase it differently, in
// which case the failure is still reported, just not counted as OOM.
//
// looksLikeOutOfMemory 判断一对来自 ComfyUI history 的异常类型/消息，是否
// 匹配 PyTorch 在 CUDA 或宿主内存耗尽时抛出的形态（如
// "torch.cuda.OutOfMemoryError"、"CUDA out of memory"）。这是尽力而为的文本
// 匹配，不是稳定的 API 契约：某个自定义节点或未来的 PyTorch 版本可能用不同的
// 措辞，那种情况下失败依旧会被上报，只是不计入 OOM。
func looksLikeOutOfMemory(exceptionType, exceptionMessage string) bool {
	for _, s := range [...]string{exceptionType, exceptionMessage} {
		lower := strings.ToLower(s)
		if strings.Contains(lower, "outofmemoryerror") || strings.Contains(lower, "out of memory") {
			return true
		}
	}
	return false
}

// Cancel stops a run, but only where doing so cannot disturb someone else's
// work.
//
// A pending run is removed from the queue by id, which is unambiguous. A
// running one on a shared instance is stopped by id through
// POST /api/jobs/{id}/cancel, which ComfyUI 0.26.0 and later check against
// the running set atomically. Older servers can only be stopped with
// POST /interrupt, which interrupts whatever the server is executing without
// taking an id — so it is used only on an instance configured as exclusive
// and only after the queue confirms the running job is the target. Anywhere
// else this returns ErrCancelUnsupported rather than risk cancelling another
// caller's run.
//
// 排队中的运行按 id 从队列中删除，没有歧义。共享实例上执行中的运行经
// POST /api/jobs/{id}/cancel 按 id 停止，ComfyUI 0.26.0 及以后会原子地核对执行集合。
// 更早的服务器只能用 POST /interrupt 停止，它不带 id，打断服务器当前执行的任何内容——
// 因此只在配置为独占的实例上、且队列确认执行中的正是目标时才使用。其余情况返回
// ErrCancelUnsupported，而不冒险取消别的调用方的运行。
func (r *Runtime) Cancel(ctx context.Context, runID string) error {
	if err := r.checkOpen("cancel"); err != nil {
		return err
	}
	if err := r.requireCapability("cancel", runtime.CapabilityWorkflowCancel); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.RequestTimeout)
	defer cancel()

	queue, err := r.client.Queue(ctx, "cancel")
	if err != nil {
		return err
	}
	r.metrics.Queue(r.cfg.ID, len(queue.RunningIDs), len(queue.PendingIDs))

	if queue.Position(runID) > 0 {
		return r.client.DeleteFromQueue(ctx, runID)
	}

	if queue.isRunning(runID) {
		if handled, err := r.cancelByID(ctx, runID); handled {
			return err
		}
		switch {
		case !r.cfg.Exclusive:
			return r.cancelUnsupported("the run is already executing and this instance is shared; interrupting it would stop whatever the server is running for other callers")
		case len(queue.RunningIDs) != 1:
			return r.cancelUnsupported("the server reports more than one running job, so an interrupt cannot be aimed at this run")
		default:
			return r.client.Interrupt(ctx)
		}
	}

	if _, found, err := r.client.History(ctx, "cancel", runID); err != nil {
		return err
	} else if found {
		return r.cancelUnsupported("the run has already finished")
	}
	return r.cancelUnsupported("the run is in neither the queue nor the history")
}

// cancelByID stops a running run through the server's by-id cancel when the
// server is new enough to have one. handled is false on an older or
// unidentifiable server, and on one that turns out not to serve the route,
// leaving the caller's /interrupt rules to decide.
//
// cancelByID 在服务器足够新时经其按 id 取消停止一次执行中的运行。服务器较旧、认不出版本，
// 或实际上不提供该路由时 handled 为 false，交由调用方的 /interrupt 规则决定。
func (r *Runtime) cancelByID(ctx context.Context, runID string) (handled bool, err error) {
	stats, err := r.client.SystemStats(ctx, "cancel")
	if err != nil {
		return true, err
	}
	if !supportsCancelByID(stats.System.ComfyUIVersion) {
		return false, nil
	}
	cancelled, err := r.client.CancelJob(ctx, runID)
	var rtErr *runtime.RuntimeError
	switch {
	case errors.As(err, &rtErr) && (rtErr.StatusCode == http.StatusNotFound || rtErr.StatusCode == http.StatusMethodNotAllowed):
		return false, nil
	case err != nil:
		return true, err
	case !cancelled:
		return true, r.cancelUnsupported("the run finished before it could be cancelled")
	}
	return true, nil
}

// supportsCancelByID reports whether a ComfyUI version string ("0.41.2",
// "v0.26.0-rc1") is 0.26.0 or later, the first release that cancels a
// running job by id.
//
// supportsCancelByID 报告 ComfyUI 版本串（"0.41.2"、"v0.26.0-rc1"）是否不低于 0.26.0，
// 即第一个能按 id 取消执行中 job 的版本。
func supportsCancelByID(version string) bool {
	version = strings.TrimPrefix(strings.TrimSpace(version), "v")
	if i := strings.IndexAny(version, "-+ "); i >= 0 {
		version = version[:i]
	}
	parts := strings.Split(version, ".")
	if len(parts) < 2 {
		return false
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || major < 0 || minor < 0 {
		return false
	}
	return major > 0 || minor >= 26
}

func (r *Runtime) cancelUnsupported(message string) error {
	return &runtime.RuntimeError{
		Code:      runtime.ErrorCancelUnsupported,
		RuntimeID: r.cfg.ID,
		Kind:      runtime.KindComfyUI,
		Operation: "cancel",
		Message:   message,
		Cause:     runtime.ErrCancelUnsupported,
	}
}

// OpenArtifact streams one output file from GET /view. The body is handed
// to the caller unbuffered and must be closed by them; it stops with an
// error rather than growing past the configured artifact size cap.
func (r *Runtime) OpenArtifact(ctx context.Context, ref runtime.ArtifactRef) (runtime.Artifact, error) {
	if err := r.checkOpen("open_artifact"); err != nil {
		return runtime.Artifact{}, err
	}
	if err := r.requireCapability("open_artifact", runtime.CapabilityArtifactRead); err != nil {
		return runtime.Artifact{}, err
	}
	if ref.Filename == "" {
		return runtime.Artifact{}, &runtime.RuntimeError{
			Code:      runtime.ErrorInvalidConfig,
			RuntimeID: r.cfg.ID,
			Kind:      runtime.KindComfyUI,
			Operation: "open_artifact",
			Message:   "artifact reference has no filename",
		}
	}

	resp, err := r.client.View(ctx, ref)
	if err != nil {
		return runtime.Artifact{}, err
	}
	limit := r.client.MaxArtifactBytes()
	if resp.ContentLength > limit {
		resp.Body.Close()
		return runtime.Artifact{}, &runtime.RuntimeError{
			Code:       runtime.ErrorResponseTooLarge,
			RuntimeID:  r.cfg.ID,
			Kind:       runtime.KindComfyUI,
			Operation:  "open_artifact",
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("artifact is %d bytes, above the %d byte limit", resp.ContentLength, limit),
		}
	}

	return runtime.Artifact{
		Ref:         ref,
		ContentType: resp.Header.Get("Content-Type"),
		Size:        resp.ContentLength,
		Body:        &limitedBody{inner: resp.Body, remaining: limit, runtimeID: r.cfg.ID},
	}, nil
}

// UploadInput streams body to ComfyUI's input area via POST /upload/image
// (STATUS.md's P04), so a later Submit's Template can reference it — a
// LoadImage-style node's filename widget takes exactly the InputRef this
// returns. It travels the tunnel as OPERATION_INPUT_UPLOAD.
//
// UploadInput 经 POST /upload/image 把 body 流式送进 ComfyUI 的输入区
// （STATUS.md 的 P04），这样之后某个 Submit 的 Template 就能引用它——
// LoadImage 一类节点的文件名字段接受的正是这里返回的 InputRef。它以
// OPERATION_INPUT_UPLOAD 走隧道。
func (r *Runtime) UploadInput(ctx context.Context, meta runtime.InputUploadMeta, body io.Reader) (runtime.InputUploadResult, error) {
	if err := r.checkOpen("upload_input"); err != nil {
		return runtime.InputUploadResult{}, err
	}
	if err := r.requireCapability("upload_input", runtime.CapabilityInputWrite); err != nil {
		return runtime.InputUploadResult{}, err
	}
	if meta.Filename == "" {
		return runtime.InputUploadResult{}, &runtime.RuntimeError{
			Code:      runtime.ErrorInvalidConfig,
			RuntimeID: r.cfg.ID,
			Kind:      runtime.KindComfyUI,
			Operation: "upload_input",
			Message:   "input upload has no filename",
		}
	}

	resp, err := r.client.UploadImage(ctx, meta, body)
	if err != nil {
		return runtime.InputUploadResult{}, err
	}

	ref := resp.Name
	if resp.Subfolder != "" {
		ref = resp.Subfolder + "/" + resp.Name
	}
	return runtime.InputUploadResult{InputRef: ref}, nil
}

// Artifacts lists the output files a finished run produced, read from its
// History entry.
//
// It is part of runtime.WorkflowRuntime: the interface takes an ArtifactRef
// but offers no way to enumerate them, and a caller that missed the
// node_output events — after a reconnect, or after an Agent restart — has no
// other way to find its own outputs. It travels the tunnel as
// OPERATION_ARTIFACT_LIST.
//
// 它是 runtime.WorkflowRuntime 的一部分：该接口接受 ArtifactRef 却没有枚举它们的
// 办法，而错过了 node_output 事件的调用方——重连之后，或 Agent 重启之后——就再无
// 别的途径找到自己的产物。它以 OPERATION_ARTIFACT_LIST 走隧道。
func (r *Runtime) Artifacts(ctx context.Context, runID string) ([]runtime.ArtifactRef, error) {
	if err := r.checkOpen("artifacts"); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.RequestTimeout)
	defer cancel()

	entry, found, err := r.client.History(ctx, "artifacts", runID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, nil
	}
	return artifactRefsFromOutputs(runID, entry.Outputs), nil
}

// artifactRefsFromOutputs walks a history entry's per-node outputs. Node
// types name their output lists differently — images, gifs, audio, video,
// and whatever a custom node invents — so any array whose elements carry a
// filename is treated as artifacts, rather than hard-coding the handful of
// keys a stock install happens to use.
//
// Results are ordered by node id and then by output key, both compared as
// strings. That makes the order stable across calls, which is what callers
// need; it is not the graph's execution order, which History does not
// report.
func artifactRefsFromOutputs(runID string, outputs map[string]json.RawMessage) []runtime.ArtifactRef {
	type fileRef struct {
		Filename  string `json:"filename"`
		Subfolder string `json:"subfolder"`
		Type      string `json:"type"`
	}

	var refs []runtime.ArtifactRef
	nodeIDs := make([]string, 0, len(outputs))
	for nodeID := range outputs {
		nodeIDs = append(nodeIDs, nodeID)
	}
	sort.Strings(nodeIDs)

	for _, nodeID := range nodeIDs {
		var byKey map[string]json.RawMessage
		if err := json.Unmarshal(outputs[nodeID], &byKey); err != nil {
			continue
		}
		keys := make([]string, 0, len(byKey))
		for key := range byKey {
			keys = append(keys, key)
		}
		sort.Strings(keys)

		for _, key := range keys {
			var files []fileRef
			if err := json.Unmarshal(byKey[key], &files); err != nil {
				continue
			}
			for _, file := range files {
				if file.Filename == "" {
					continue
				}
				refs = append(refs, runtime.ArtifactRef{
					RunID:     runID,
					Filename:  file.Filename,
					Subfolder: file.Subfolder,
					Type:      file.Type,
				})
			}
		}
	}
	return refs
}

// Close stops the event stream, releases the concurrency budget and makes
// every subsequent call fail with ErrorClosed. It is idempotent.
func (r *Runtime) Close() error {
	if r.closed.Swap(true) {
		return nil
	}
	r.limiter.Close()
	return r.events.close()
}

// EventStreamStats reports what the event multiplexer has seen: reconnects,
// discarded binary preview frames, and events dropped for subscribers that
// fell behind. It exists for observability and tests, not for the request
// path.
func (r *Runtime) EventStreamStats() (reconnects, binaryFrames, droppedEvents int64) {
	return r.events.reconnects.Load(), r.events.binaryFrames.Load(), r.events.droppedEvent.Load()
}

// endpointCapabilities is the capability evidence a reachable ComfyUI
// provides. These five are structural: every ComfyUI build serves /prompt,
// /ws, /queue, /view and /upload/image, so a server that answered discovery
// serves them too. What varies is not whether cancellation exists but
// whether it is safe to use, which the Cancel documentation and the
// exclusive flag govern — not this capability.
func endpointCapabilities() runtime.CapabilitySet {
	detail := fmt.Sprintf("GET %s answered; ComfyUI serves %s, %s, %s, %s and %s in the same server",
		pathSystemStats, pathPrompt, pathWebSocket, pathQueue, pathView, pathUploadImage)
	set := make(runtime.CapabilitySet, 5)
	for _, capability := range []runtime.Capability{
		runtime.CapabilityWorkflowExecution,
		runtime.CapabilityWorkflowEvents,
		runtime.CapabilityWorkflowCancel,
		runtime.CapabilityArtifactRead,
		runtime.CapabilityInputWrite,
	} {
		set[capability] = runtime.CapabilityEvidence{
			Capability: capability,
			Level:      runtime.SupportSupported,
			Source:     runtime.SourceEndpoint,
			Detail:     detail,
		}
	}
	return set
}

func (r *Runtime) overrideCapabilities() runtime.CapabilitySet {
	if len(r.cfg.CapabilityOverrides) == 0 {
		return nil
	}
	set := make(runtime.CapabilitySet, len(r.cfg.CapabilityOverrides))
	for capability, level := range r.cfg.CapabilityOverrides {
		set[capability] = runtime.CapabilityEvidence{
			Capability: capability,
			Level:      level,
			Source:     runtime.SourceConfigOverride,
			Detail:     "declared by runtime configuration, not observed from the backend",
		}
	}
	return set
}

// requireCapability gates one operation against the last Discover, matching
// how the inference adapters gate their request path.
func (r *Runtime) requireCapability(operation string, capability runtime.Capability) error {
	var caps runtime.CapabilitySet
	if discovery := r.discovery.Load(); discovery != nil {
		caps = discovery.Capabilities
	}
	err := caps.Require(capability)
	if err == nil {
		return nil
	}
	var rerr *runtime.RuntimeError
	if !errors.As(err, &rerr) {
		return err
	}
	return &runtime.RuntimeError{
		Code:      rerr.Code,
		RuntimeID: r.cfg.ID,
		Kind:      runtime.KindComfyUI,
		Operation: operation,
		Message:   rerr.Message,
		Cause:     rerr.Cause,
	}
}

// claimSubmitted returns the entry for key. owner is true when the caller just
// created it and must run the submission and resolve it; otherwise the entry
// belongs to another Submit, in flight or completed, and the caller waits on
// entry.done.
func (r *Runtime) claimSubmitted(key string) (entry *submitEntry, owner bool) {
	r.submitMu.Lock()
	defer r.submitMu.Unlock()
	r.evictSubmittedLocked(r.clock.Now())
	if entry, ok := r.submitted[key]; ok {
		return entry, false
	}
	entry = &submitEntry{done: make(chan struct{})}
	r.submitted[key] = entry
	return entry, true
}

// resolveSubmitted ends the owner's claim. A success is kept, queued for
// expiry; a failure removes the key, so it is never answered as if it had
// succeeded and the next caller submits for real. Either way the waiters are
// woken.
//
// A failure is deliberately not remembered: Submit returned an error, so the
// caller was told the workflow was not queued and retrying it is the contract.
// The one case this cannot cover is a request ComfyUI accepted whose response
// was lost (a timeout after the POST): ComfyUI offers no way to ask, so the
// retry submits again, exactly as before this table tracked in-flight work.
//
// resolveSubmitted 结束持有者的占位。成功则保留并排入过期队列；失败则移除该键，
// 使其绝不会被当作成功应答，下一个调用者会真正去提交。两种情况都会唤醒等待者。
//
// 失败有意不被记住：Submit 返回了错误，调用方得知工作流并未入队，重试正是约定。
// 唯一覆盖不到的是 ComfyUI 已接受但响应丢失的请求（POST 之后超时）：ComfyUI
// 没有任何办法可以查询，所以重试会再提交一次，与这张表开始追踪在途工作之前一样。
func (r *Runtime) resolveSubmitted(key string, entry *submitEntry, run runtime.WorkflowRun, ok bool) {
	r.submitMu.Lock()
	if ok {
		now := r.clock.Now()
		entry.ok, entry.run, entry.expires = true, run, now.Add(submittedTTL)
		entry.elem = r.submittedOrder.PushBack(key)
		r.evictSubmittedLocked(now)
	} else {
		delete(r.submitted, key)
	}
	r.submitMu.Unlock()
	close(entry.done)
}

// evictSubmittedLocked drops completed entries that have expired or that
// exceed maxSubmitted, oldest first. Every entry gets the same TTL when it
// completes, so the queue is ordered by expiry and the loop can stop at the
// first entry that is still live. In-flight entries are not in the queue and
// are never evicted: someone is waiting on them.
func (r *Runtime) evictSubmittedLocked(now time.Time) {
	for {
		front := r.submittedOrder.Front()
		if front == nil {
			return
		}
		key := front.Value.(string)
		entry := r.submitted[key]
		if r.submittedOrder.Len() <= maxSubmitted && now.Before(entry.expires) {
			return
		}
		r.submittedOrder.Remove(front)
		delete(r.submitted, key)
	}
}

func (r *Runtime) checkOpen(operation string) error {
	if r.closed.Load() {
		return &runtime.RuntimeError{
			Code:      runtime.ErrorClosed,
			RuntimeID: r.cfg.ID,
			Kind:      runtime.KindComfyUI,
			Operation: operation,
			Message:   "runtime is closed",
			Cause:     runtime.ErrRuntimeClosed,
		}
	}
	return nil
}

func (r *Runtime) annotate(operation string, err error) error {
	var rerr *runtime.RuntimeError
	if !errors.As(err, &rerr) {
		return err
	}
	annotated := *rerr
	annotated.RuntimeID = r.cfg.ID
	annotated.Kind = runtime.KindComfyUI
	annotated.Operation = operation
	return &annotated
}

// asProbeMismatch reclassifies a 4xx on the identifying endpoint as
// ErrorProbeMismatch; connection failures and 5xx stay as they are, since
// they describe an unreachable or broken server rather than the wrong kind.
func (r *Runtime) asProbeMismatch(err error, operation, path string) error {
	var rerr *runtime.RuntimeError
	if !errors.As(err, &rerr) {
		return err
	}
	if rerr.Code != runtime.ErrorProtocol && (rerr.StatusCode < 400 || rerr.StatusCode >= 500) {
		return err
	}
	return &runtime.RuntimeError{
		Code:       runtime.ErrorProbeMismatch,
		RuntimeID:  r.cfg.ID,
		Kind:       runtime.KindComfyUI,
		Operation:  operation,
		StatusCode: rerr.StatusCode,
		Message:    fmt.Sprintf("%s did not answer as a ComfyUI server: %s", path, rerr.Message),
		Cause:      err,
	}
}

// limitedBody stops an artifact download once it exceeds the configured
// cap, instead of truncating silently or buffering without bound.
type limitedBody struct {
	inner     io.ReadCloser
	remaining int64
	runtimeID string
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.remaining <= 0 {
		return 0, &runtime.RuntimeError{
			Code:      runtime.ErrorResponseTooLarge,
			RuntimeID: b.runtimeID,
			Kind:      runtime.KindComfyUI,
			Operation: "open_artifact",
			Message:   "artifact exceeded the maximum allowed size",
		}
	}
	if int64(len(p)) > b.remaining {
		p = p[:b.remaining]
	}
	n, err := b.inner.Read(p)
	b.remaining -= int64(n)
	return n, err
}

func (b *limitedBody) Close() error { return b.inner.Close() }

// errorSummary extracts the already-sanitized message from a RuntimeError
// for use in a HealthReport or a warning, avoiding an unsanitized error
// string.
func errorSummary(err error) string {
	var rerr *runtime.RuntimeError
	if errors.As(err, &rerr) && rerr.Message != "" {
		return rerr.Message
	}
	return "the request failed"
}

// conflictWarnings surfaces same-priority capability conflicts that
// runtime.Merge resolved conservatively into Discovery.Warnings.
func conflictWarnings(set runtime.CapabilitySet) []string {
	var warnings []string
	for capability, ev := range set {
		if strings.HasPrefix(ev.Detail, "conflicting ") {
			warnings = append(warnings, fmt.Sprintf("%s: %s", capability, ev.Detail))
		}
	}
	sort.Strings(warnings)
	return warnings
}

// isJSONObject reports whether raw is a JSON object. The leading-brace
// check is what rejects a literal null, which unmarshals into a map
// without error and would otherwise be submitted as an empty workflow.
func isJSONObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var probe map[string]json.RawMessage
	return json.Unmarshal(trimmed, &probe) == nil
}

func versionOrUnknown(version string) string {
	if version == "" {
		return "(absent)"
	}
	return version
}
