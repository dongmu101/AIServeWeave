package tunnelserver

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	tunnelv1 "AIServeWeave/api/proto/tunnel/v1"
	"AIServeWeave/common/idgen"
	"AIServeWeave/common/reqid"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/tunnelwire"
)

// Request is one operation to run on a node. It is the raw dispatch form:
// payload bytes are already encoded per the operation's contract in
// common/tunnelwire. Callers that want Go types use NodeRuntime instead.
type Request struct {
	// NodeID names the node. It must be connected to this replica; there is
	// no forwarding to another replica.
	NodeID string
	// RuntimeID must be one the Agent allows. The Agent enforces its own
	// allowlist regardless of what is sent here.
	RuntimeID string
	Operation tunnelv1.Operation
	// Deadline is absolute and travels in-band, because a slot outlives the
	// request on it and so the gRPC stream deadline cannot express one. Zero
	// means the Agent applies only its local maximum.
	Deadline time.Time
	// Payload is the operation's request message, already marshalled.
	Payload []byte
	// Body streams a request that does not fit in Payload. Only workflow
	// submission uses it. The send function must not be called after Body
	// returns.
	Body func(send func([]byte) error) error
	// Trace carries correlation fields and an optional Codex scope digest.
	// It never reaches a log on the Agent side and must not carry request
	// content.
	Trace map[string]string
	// Class overrides the slot class. Zero picks it from the operation:
	// artifact transfer goes to a bulk slot so a large download cannot
	// occupy an inference slot.
	Class tunnelv1.SlotClass
}

// Response is the frame-by-frame result of a dispatched request. Callers must
// call Close exactly once; leaving one unclosed strands the slot until the
// tunnel notices, which on a healthy link may be a long time.
type Response struct {
	ctx  context.Context
	call *call
	slot *slot

	// resend writes the request to another slot of the same node, logging why.
	// Recv calls it when a retiring slot dropped the request unexecuted, or
	// when the node lacked the payload base. It is nil when the request body
	// cannot be replayed.
	//
	// resend 把请求写到同一节点的另一个槽，并记录原因。正在退役的槽丢弃了尚未执行的请求，或
	// 节点缺少 payload 基准时，由 Recv 调用。请求体无法重放时为 nil。
	resend  func(why string) (*slot, *call, error)
	resends int
	payload *outgoing

	headers  *tunnelv1.ResponseHeaders
	finished bool

	// The recording state below is touched only from the caller's own
	// goroutine — Recv and Close are already single-consumer by contract — so
	// it needs no lock of its own.
	//
	// 以下记录状态只会被调用方自己的协程碰到——按契约 Recv 与 Close 本就是单消费者
	// ——因此不需要为它单独加锁。
	metrics          *recorder
	clock            runtime.Clock
	operation        tunnelv1.Operation
	started          time.Time
	progressive      bool
	sawFirst         bool
	sawClaudeRetries bool
	outcome          error
	recordOnce       sync.Once

	// nodeID, runtimeID and logger exist only so Close can log this
	// dispatch's completion alongside recording its metric — the metric
	// already needs operation/result/duration, so the log line reuses the
	// same computation rather than opening a second path to the same facts.
	//
	// nodeID、runtimeID 与 logger 存在的唯一目的，是让 Close 能在记录指标的同时
	// 记一行本次分发完成的日志——指标本就需要 operation/result/duration，日志行
	// 复用同一次计算，而不是另开一条通往同样事实的路径。
	nodeID    string
	runtimeID string
	logger    *slog.Logger
}

// call is the caller's half of a dispatched request, and the only thing the
// slot's read loop routes frames into.
type call struct {
	id     string
	frames chan *tunnelv1.AgentFrame

	// done is closed by Close and tells the read loop to stop trying to hand
	// over frames: the caller has gone.
	done     chan struct{}
	doneOnce sync.Once

	// aborted carries a failure raised outside the frame stream — the slot
	// died, the Agent broke framing — so a blocked Recv ends with the real
	// reason instead of a timeout.
	aborted   chan struct{}
	abortOnce sync.Once
	abortErr  error

	// answered is set once the Agent sent any frame for this request, which
	// proves it was accepted.
	// answered 在 Agent 为本请求发出任何帧后置位，证明请求已被接受。
	answered atomic.Bool

	// maxFrame caps one DataChunk of this request's response. A Messages
	// event is already bounded by the tunnelwire codec, so it may use the
	// whole gRPC message; other operations keep Config.MaxFrameBytes.
	// maxFrame 限制本请求响应的单个 DataChunk。Messages 事件已由 tunnelwire 编解码器
	// 限定大小，因此可使用整条 gRPC 消息；其他操作沿用 Config.MaxFrameBytes。
	maxFrame int
}

func newCall(id string, maxFrame int) *call {
	return &call{
		id:       id,
		maxFrame: maxFrame,
		frames:   make(chan *tunnelv1.AgentFrame),
		done:     make(chan struct{}),
		aborted:  make(chan struct{}),
	}
}

// deliver hands one frame to the caller, giving up when the caller abandons
// the request or the slot's stream ends.
func (c *call) deliver(frame *tunnelv1.AgentFrame, slotDone <-chan struct{}) {
	select {
	case c.frames <- frame:
	case <-c.done:
	case <-slotDone:
	}
}

func (c *call) abort(err error) {
	c.abortOnce.Do(func() {
		c.abortErr = err
		close(c.aborted)
	})
}

// slotEndError is the error for a request whose slot ended with cause. Only a
// retired slot that never answered proves the request did not run; any frame
// before that leaves it as uncertain as a lost link.
//
// slotEndError 返回槽以 cause 结束时该请求的错误。只有从未应答的退役槽才能证明请求没有
// 执行；此前收到过任何帧，结果就与断线一样不确定。
func (c *call) slotEndError(cause error) error {
	if !errors.Is(cause, errSlotRetired) {
		return slotDeathError(cause)
	}
	if c.answered.Load() {
		return slotDeathError(io.EOF)
	}
	return slotRetiredError()
}

func (c *call) release() {
	c.doneOnce.Do(func() { close(c.done) })
}

// Dispatch runs req on a parked slot of the named node and returns as soon as
// the request has been written, without waiting for the first response frame —
// waiting here would hide the node's time-to-first-token inside this call.
//
// With no idle slot it returns a backpressure *runtime.RuntimeError
// immediately. That is deliberate and is the whole reason slots are parked in
// advance: a scheduler learns "this node is full" in microseconds and places
// the request elsewhere, instead of queueing behind capacity this replica
// cannot see the end of. The operations waitsForSlot names have no elsewhere
// and wait for a busy slot until ctx ends. A node that has just reconnected is
// not full either: its first slots get up to resendSlotWait to arrive.
//
// 没有空闲槽时立即返回背压错误，使调度器换节点；waitsForSlot 所列的操作没有别的节点可去，
// 会等忙碌的槽空出，直到 ctx 结束。刚重连的节点也不算已满：最多等 resendSlotWait 让它的
// 首批槽到达。
func (s *Server) Dispatch(ctx context.Context, req Request) (*Response, error) {
	started := s.clock.Now()
	rec := s.metrics.forNode(req.NodeID)
	// failed records a dispatch that never became a Response. Everything that
	// returns before the Response is built goes through it, so the dispatch
	// counter's total is every attempt rather than only the ones that got far
	// enough to have a caller reading them.
	//
	// failed 记录一次从未变成 Response 的分发。所有在 Response 构造之前返回的路径都
	// 走它，因此分发计数器的总数是全部尝试，而不只是那些走到有调用方在读的部分。
	failed := func(err error) error {
		rec.Dispatch(req.Operation, tunnelwire.ResultFor(err), s.clock.Now().Sub(started))
		return err
	}

	if req.RuntimeID == "" {
		return nil, failed(dispatchError(runtime.ErrorInvalidConfig, req, "request carried no runtime_id", false, nil))
	}
	n, ok := s.lookup(req.NodeID)
	if !ok {
		return nil, failed(dispatchError(runtime.ErrorConnection, req, "node is not connected to this replica", true, errors.Join(runtime.ErrNotDelivered, ErrNodeNotConnected)))
	}

	class := req.Class
	if class == tunnelv1.SlotClass_SLOT_CLASS_UNSPECIFIED {
		class = classFor(req.Operation)
	}
	var sl *slot
	if waitsForSlot(req.Operation) {
		var err error
		if sl, err = n.acquireWait(ctx, class); err != nil {
			return nil, failed(err)
		}
	} else if sl = n.acquire(class); sl == nil && n.isWarming(class) {
		// The node has just reconnected and its slots are a round trip away;
		// refusing now would report a node that is merely late as full.
		// 节点刚重连，它的槽只差一个往返；此刻拒绝，等于把只是晚到的节点当成已满。
		var err error
		if sl, err = s.acquireAfterRetire(ctx, n, class, req); err != nil {
			return nil, failed(err)
		}
	}
	if sl == nil {
		return nil, failed(dispatchError(runtime.ErrorBackpressure, req, "node has no idle slot", true, ErrNoIdleSlot))
	}

	requestID := reqid.FromContext(ctx)
	if requestID == "" {
		requestID = req.Trace["request_id"]
	}
	if requestID == "" {
		requestID = newRequestID()
	}
	s.logger.Info("tunnel dispatch started",
		slog.String("request_id", requestID),
		slog.String("node_id", req.NodeID),
		slog.String("runtime_id", req.RuntimeID),
		slog.String("operation", req.Operation.String()))
	maxFrame := s.cfg.MaxFrameBytes
	if req.Operation == tunnelv1.Operation_OPERATION_MESSAGES || req.Operation == tunnelv1.Operation_OPERATION_MESSAGES_COUNT_TOKENS {
		maxFrame = max(maxFrame, tunnelwire.MaxTunnelMessageBytes)
	}

	deadline := req.Deadline
	if ctxDeadline, ok := ctx.Deadline(); ok && (deadline.IsZero() || ctxDeadline.Before(deadline)) {
		deadline = ctxDeadline
	}
	var deadlineMs int64
	if !deadline.IsZero() {
		deadlineMs = deadline.UnixMilli()
	}

	scope := runtime.ChatScopeFrom(ctx)
	if scope.Digest != [32]byte{} && (req.Operation == tunnelv1.Operation_OPERATION_CHAT || req.Operation == tunnelv1.Operation_OPERATION_CHAT_STREAM) {
		n.mu.Lock()
		codex := n.snapshots[req.RuntimeID].Descriptor.Kind == runtime.KindCodex
		n.mu.Unlock()
		if codex {
			trace := make(map[string]string, len(req.Trace)+1)
			for k, v := range req.Trace {
				trace[k] = v
			}
			field := "chat_owner"
			if scope.Conversation {
				field = "chat_session"
			}
			trace[field] = hex.EncodeToString(scope.Digest[:])
			req.Trace = trace
		}
	}
	payload := s.outgoing(ctx, req)
	resend := func(why string) (*slot, *call, error) {
		sl, err := s.acquireAfterRetire(ctx, n, class, req)
		if err != nil {
			return nil, nil, err
		}
		s.logger.Info("resending a request the node did not run",
			slog.String("reason", why),
			slog.String("request_id", requestID),
			slog.String("node_id", req.NodeID),
			slog.String("runtime_id", req.RuntimeID),
			slog.String("operation", req.Operation.String()))
		c, err := s.write(sl, req, payload, requestID, maxFrame, deadlineMs)
		return sl, c, err
	}
	if req.Body != nil {
		resend = nil
	}
	c, err := s.write(sl, req, payload, requestID, maxFrame, deadlineMs)
	resends := 0
	for err != nil && resend != nil && resends < maxResends && errors.Is(err, errSlotRetired) {
		resends++
		sl, c, err = resend(resendRetired)
	}
	if err != nil {
		return nil, failed(err)
	}

	return &Response{
		ctx:       ctx,
		call:      c,
		slot:      sl,
		resend:    resend,
		resends:   resends,
		payload:   payload,
		metrics:   rec,
		clock:     s.clock,
		operation: req.Operation,
		started:   started,
		nodeID:    req.NodeID,
		runtimeID: req.RuntimeID,
		logger:    s.logger,
		// Only a progressive response has a meaningful time-to-first-frame:
		// for a request-response operation the first frame is the whole
		// answer, and mixing the two would leave neither distribution
		// readable. This is the same rule the Agent's own first-event metric
		// follows, which is what makes the two comparable.
		//
		// 只有渐进式响应才有有意义的首帧时间：一问一答的操作首帧就是全部答案，把
		// 两者混在一起会让两个分布都不可读。这与 Agent 自己的首帧指标遵循同一条
		// 规则，两者也正因此可以对照。
		progressive: progressiveResponse(req.Operation),
	}, nil
}

// maxResends bounds how often one request follows retiring slots. Each resend
// needs yet another slot to retire at that very moment, so more than one is
// already unusual; the bound only stops a faulty Agent that closes every slot.
//
// maxResends 限制一个请求追随退役槽重发的次数。每次重发都要恰好再遇到一个正在退役的槽，
// 超过一次已属罕见；该上限只用于制止每个槽都关闭的异常 Agent。
const maxResends = 3

// Reasons a request is sent again, for the log.
// 重发请求的原因，供日志使用。
const (
	resendRetired     = "slot_retired"
	resendMissingBase = "payload_base_missing"
)

// resendSlotWait bounds the wait for a slot that is on its way: the replacement
// of a retired one, or the first one after a reconnect. The Agent opens either
// at once, so it is normally a round trip or two away.
//
// resendSlotWait 限制等待在途槽的时间：退役槽的替补，或重连后的第一个槽。Agent 都会立即
// 打开，通常只差一两个往返。
const resendSlotWait = 15 * time.Second

// acquireAfterRetire takes a slot for a request a retiring slot dropped. Unlike
// a first dispatch it waits: slots opened together also age out together, so
// the idle set is often empty until their replacements arrive.
//
// acquireAfterRetire 为被退役槽丢弃的请求取一个槽。与首次分发不同，它会等待：同时打开的槽
// 也会同时到龄，替补到达之前空闲集合往往是空的。
func (s *Server) acquireAfterRetire(ctx context.Context, n *node, class tunnelv1.SlotClass, req Request) (*slot, error) {
	waitCtx, cancel := context.WithTimeout(ctx, resendSlotWait)
	defer cancel()
	sl, err := n.acquireWait(waitCtx, class)
	switch {
	case ctx.Err() != nil:
		if sl != nil && !sl.park() {
			sl.close(errors.New("node is draining"))
		}
		return nil, ctx.Err()
	case err != nil:
		return nil, dispatchError(runtime.ErrorBackpressure, req, "node has no idle slot", true, errors.Join(runtime.ErrNotDelivered, ErrNoIdleSlot))
	case sl == nil:
		return nil, dispatchError(runtime.ErrorConnection, req, "node is not connected to this replica", true, errors.Join(runtime.ErrNotDelivered, ErrNodeNotConnected))
	}
	return sl, nil
}

// write binds a new call to sl and sends the whole request on it. On failure
// the slot is closed. An error matching errSlotRetired means the Agent closed
// the slot in order and never ran the request.
//
// write 把一个新的 call 绑定到 sl 并在其上发出整个请求。失败时关闭该槽。与 errSlotRetired
// 匹配的错误表示 Agent 有序关闭了该槽，从未执行该请求。
func (s *Server) write(sl *slot, req Request, payload *outgoing, requestID string, maxFrame int, deadlineMs int64) (*call, error) {
	c := newCall(requestID, maxFrame)
	fail := func(err error) error {
		if sl.retired() && !c.answered.Load() {
			return slotRetiredError()
		}
		return err
	}
	if err := sl.begin(c); err != nil {
		sl.close(err)
		return nil, fail(dispatchError(runtime.ErrorConnection, req, "slot closed before the request was written", true, errors.Join(runtime.ErrNotDelivered, err)))
	}

	// Large payloads travel compressed, or as differences from an earlier one,
	// when the slot's Agent can decode them; across regions that saves whole
	// round trips before the Agent can start.
	// 槽所属的 Agent 能解码时，大 payload 压缩后或以与早先某个之差的形式发送；跨地域时这能
	// 省下 Agent 开始处理之前的整轮往返。
	h := &tunnelv1.RequestHeaders{
		RuntimeId:      req.RuntimeID,
		Operation:      req.Operation,
		DeadlineUnixMs: deadlineMs,
		Trace:          req.Trace,
	}
	payload.fill(h, sl.encodings)
	headers := &tunnelv1.GatewayFrame{
		RequestId: requestID,
		Body:      &tunnelv1.GatewayFrame_Headers{Headers: h},
	}
	if err := sl.send(headers); err != nil {
		sl.close(err)
		return nil, fail(dispatchError(runtime.ErrorConnection, req, "writing the request failed", true, errors.Join(runtime.ErrNotDelivered, err)))
	}

	if req.Body != nil {
		send := func(chunk []byte) error {
			if len(chunk) > s.cfg.MaxFrameBytes {
				return dispatchError(runtime.ErrorProtocol, req, "request chunk exceeds the frame limit", false, nil)
			}
			return sl.send(&tunnelv1.GatewayFrame{
				RequestId: requestID,
				Body:      &tunnelv1.GatewayFrame_Data{Data: &tunnelv1.DataChunk{Payload: chunk}},
			})
		}
		if err := req.Body(send); err != nil {
			sl.close(err)
			return nil, fail(dispatchError(runtime.ErrorConnection, req, "writing the request body failed", true, errors.Join(runtime.ErrNotDelivered, err)))
		}
	}

	// RequestEnd goes out for every operation, including those whose whole
	// request fit in the headers, so the Agent has one uniform signal that
	// no more input is coming. The Agent acts on a request only once End
	// arrives, so every failure above is marked runtime.ErrNotDelivered; a
	// failed End send is not — it may have arrived anyway.
	// Agent 只在收到 End 后才处理请求，因此上面的每个失败都标记为 runtime.ErrNotDelivered；
	// End 发送失败则不标记——它可能已经到达。
	if err := sl.send(&tunnelv1.GatewayFrame{
		RequestId: requestID,
		Body:      &tunnelv1.GatewayFrame_End{End: &tunnelv1.RequestEnd{}},
	}); err != nil {
		sl.close(err)
		return nil, fail(dispatchError(runtime.ErrorConnection, req, "closing the request failed", true, err))
	}
	return c, nil
}

// progressiveResponse reports whether an operation's response arrives as more
// than one frame: a token stream, a workflow event stream or an artifact body.
// An operation this build does not know is treated as not progressive, so an
// unrecognized enum adds nothing to a latency distribution it may not belong
// in.
//
// progressiveResponse 报告某个操作的响应是否分多帧到达：token 流、工作流事件流，
// 或产物体。本次构建不认识的操作按非渐进式处理，这样一个无法识别的枚举就不会往一个
// 它未必属于的延迟分布里添数。
func progressiveResponse(op tunnelv1.Operation) bool {
	spec, err := tunnelwire.SpecFor(op)
	if err != nil {
		return false
	}
	return spec.Shape == tunnelwire.ShapeStream || spec.Shape == tunnelwire.ShapeBody
}

// Recv returns the next response payload. It returns io.EOF when the request
// finished successfully, and the error the Agent reported — restored to a
// *runtime.RuntimeError with its code, retryable flag and sentinel cause
// intact — when it did not.
//
// Each streaming operation's chunk is exactly one event, delivered as soon as
// the Agent produced it.
func (r *Response) Recv() ([]byte, error) {
	for {
		if r.finished {
			return nil, io.EOF
		}
		select {
		case frame := <-r.call.frames:
			// Whatever the Agent answers, it has the payload, unless it says
			// that it could not rebuild it.
			// 无论 Agent 应答什么，它都已得到 payload，除非它说自己无法重建。
			if pb := frame.GetEnd().GetError(); pb != nil && r.resend != nil &&
				errors.Is(tunnelwire.ErrorFromProto(pb), tunnelwire.ErrPayloadBaseMissing) && r.payload.refused() {
				r.call.release()
				if err := r.again(resendMissingBase); err != nil {
					r.outcome = err
					return nil, err
				}
				continue
			}
			r.payload.answered()
			switch {
			case frame.GetTiming() != nil:
				elapsed := r.clock.Now().Sub(r.started)
				timing := frame.GetTiming()
				var count uint32
				var delay time.Duration
				if r.operation == tunnelv1.Operation_OPERATION_MESSAGES && timing.ClaudeRetries != nil && !r.sawClaudeRetries {
					r.sawClaudeRetries = true
					count = timing.GetClaudeRetries()
					if count > 0 {
						delay = time.Duration(min(timing.GetClaudeRetryDelayMs(), uint64((24*time.Hour).Milliseconds()))) * time.Millisecond
					}
					r.metrics.ClaudeRetries(count, delay)
				}
				runtime.RecordRequestTiming(r.ctx, runtime.RequestTiming{
					ClaudeRetries: count, ClaudeRetryDelay: delay,
					QueueWait: min(elapsed, time.Duration(timing.GetQueueWaitNanos())),
					ClaudeCLI: min(elapsed, time.Duration(timing.GetClaudeCliNanos())),
				})
			case frame.GetHeaders() != nil:
				// ResponseHeaders precede an artifact body; record and
				// keep reading so a caller only ever sees payloads.
				r.headers = frame.GetHeaders()
			case frame.GetEnd() != nil:
				r.finished = true
				if pb := frame.GetEnd().GetError(); pb != nil {
					err := tunnelwire.ErrorFromProto(pb)
					r.outcome = err
					return nil, err
				}
				return nil, io.EOF
			default:
				r.observeFirstEvent()
				return frame.GetData().GetPayload(), nil
			}
		case <-r.call.aborted:
			if r.resend != nil && r.resends < maxResends && errors.Is(r.call.abortErr, errSlotRetired) {
				r.resends++
				if err := r.again(resendRetired); err != nil {
					r.outcome = err
					return nil, err
				}
				continue
			}
			r.outcome = r.call.abortErr
			return nil, r.call.abortErr
		case <-r.ctx.Done():
			r.outcome = r.ctx.Err()
			return nil, r.ctx.Err()
		}
	}
}

// again sends the request once more and reads the answer to that from here on.
// It follows further retiring slots within maxResends.
//
// again 再发送一次请求，此后读取的是它的应答。再遇到退役槽时，在 maxResends 之内继续重发。
func (r *Response) again(why string) error {
	for {
		sl, c, err := r.resend(why)
		if err == nil {
			r.slot, r.call = sl, c
			return nil
		}
		if r.resends >= maxResends || !errors.Is(err, errSlotRetired) {
			return err
		}
		r.resends++
		why = resendRetired
	}
}

// observeFirstEvent records the replica-side time to first response frame,
// once per response and only for a progressive one.
//
// observeFirstEvent 记录副本侧到首个响应帧的时间，每个响应只记一次，且只对渐进式
// 响应记录。
func (r *Response) observeFirstEvent() {
	if r.sawFirst || !r.progressive {
		return
	}
	r.sawFirst = true
	r.metrics.StreamFirstEvent(r.operation, r.clock.Now().Sub(r.started))
}

// Headers returns the ResponseHeaders of an artifact download. It is populated
// once the first Recv has returned, because ResponseHeaders always precede the
// body on the wire; it is nil for every other operation.
func (r *Response) Headers() *tunnelv1.ResponseHeaders { return r.headers }

// Close releases the request. When the response has not finished, it sends
// Cancel so the Agent stops work that nobody is waiting for any more; the slot
// stays open and the Agent re-parks it once it has drained.
func (r *Response) Close() error {
	if !r.finished {
		_ = r.slot.send(&tunnelv1.GatewayFrame{
			RequestId: r.call.id,
			Body:      &tunnelv1.GatewayFrame_Cancel{Cancel: &tunnelv1.Cancel{Reason: "gateway_cancel"}},
		})
		r.metrics.Cancel()
	}
	// Close, not the last Recv, is where a dispatch is counted: a caller may
	// stop reading at any point, and only Close is guaranteed to run for every
	// response. Once ensures a caller that closes twice does not double-count.
	//
	// 分发是在 Close 而不是最后一次 Recv 处计数的：调用方可能在任何位置停止读取，
	// 而只有 Close 才保证每个响应都会执行到。Once 保证重复调用 Close 的调用方不会
	// 把同一次分发算两遍。
	r.recordOnce.Do(func() {
		d := r.clock.Now().Sub(r.started)
		result := tunnelwire.ResultFor(r.outcome)
		r.metrics.Dispatch(r.operation, result, d)
		r.logger.Info("tunnel dispatch completed",
			slog.String("request_id", r.call.id),
			slog.String("node_id", r.nodeID),
			slog.String("runtime_id", r.runtimeID),
			slog.String("operation", r.operation.String()),
			slog.String("result", string(result)),
			slog.Int("payload_bytes", len(r.payload.payload)),
			slog.Int("wire_bytes", r.payload.wireBytes),
			slog.String("payload_encoding", r.payload.encoding.String()),
			slog.Duration("duration", d))
	})
	r.call.release()
	return nil
}

// classFor picks the slot class an operation belongs on. Artifact transfer is
// the one bulk operation: a multi-hundred-megabyte download would otherwise
// occupy an inference slot for minutes and wreck the node's TTFT.
func classFor(op tunnelv1.Operation) tunnelv1.SlotClass {
	switch op {
	case tunnelv1.Operation_OPERATION_ARTIFACT_OPEN, tunnelv1.Operation_OPERATION_INPUT_UPLOAD,
		tunnelv1.Operation_OPERATION_AUDIO_TRANSCRIBE,
		tunnelv1.Operation_OPERATION_AGENT_FILE_PUT, tunnelv1.Operation_OPERATION_AGENT_FILE_OPEN:
		// All of these move a caller-sized file's worth of bytes rather than a
		// bounded JSON reply, so all are physically isolated from
		// inference the same way — see README「产物下载走批量槽」.
		//
		// 它们搬运的都是与调用方文件同等大小的字节，而不是一个有界的
		// JSON 回复，因此都以相同方式与推理物理隔离——见 README
		// 「产物下载走批量槽」。
		return tunnelv1.SlotClass_SLOT_CLASS_BULK
	default:
		return tunnelv1.SlotClass_SLOT_CLASS_INFERENCE
	}
}

// waitsForSlot reports whether an operation is bound to one node, so that
// another node is no answer to its slots being busy: an artifact exists only
// where it was produced, and an input is uploaded to the node picked for the
// job. They share a class with few slots (one by default), and a slot is held
// for a whole transfer, so finding it busy is ordinary.
//
// waitsForSlot 报告某操作是否绑定在一个节点上，因而槽忙时换节点不是答案：产物只存在于
// 产出它的节点，输入要上传到为该 job 选定的节点。它们所在的 class 槽很少（默认一个），
// 而一个槽会被整次传输占用，因此遇到忙碌是常态。
func waitsForSlot(op tunnelv1.Operation) bool {
	switch op {
	case tunnelv1.Operation_OPERATION_ARTIFACT_OPEN, tunnelv1.Operation_OPERATION_INPUT_UPLOAD,
		tunnelv1.Operation_OPERATION_AGENT_FILE_PUT, tunnelv1.Operation_OPERATION_AGENT_FILE_OPEN:
		return true
	default:
		return false
	}
}

// dispatchError builds the *runtime.RuntimeError a dispatch failure is
// reported as, so a Gateway caller sees the same error model whether the
// failure happened on the node or before the request ever left this replica.
func dispatchError(code runtime.ErrorCode, req Request, msg string, retryable bool, cause error) error {
	return &runtime.RuntimeError{
		Code:      code,
		RuntimeID: req.RuntimeID,
		Operation: tunnelwire.OperationName(req.Operation),
		Message:   msg,
		Retryable: retryable,
		Cause:     cause,
	}
}

// ErrSlotClosed is in the cause of the error an in-flight request gets when its
// slot's stream ends before the response did, so a scheduler can tell a lost
// tunnel from an error the Agent reported.
//
// ErrSlotClosed 位于在途请求因槽的流先于响应结束而得到的错误的 Cause 中，调度器据此把隧道
// 断开与 Agent 上报的错误区分开。
var ErrSlotClosed = errors.New("tunnelserver: slot ended before the response did")

// errSlotRetired is the cause of a slot the Agent closed in order. The Agent
// half-closes a Serve stream only while no request runs on it: one that is
// running gets its ResponseEnd first, and every failure cancels the stream
// instead. A request that has seen no frame when the stream ends this way was
// therefore dropped unexecuted, however long it was in transit.
//
// errSlotRetired 是 Agent 有序关闭的槽的关闭原因。Agent 只在槽上没有请求运行时才半关闭
// Serve 流：运行中的请求会先得到 ResponseEnd，任何故障则会取消流。因此流以这种方式结束时
// 尚未收到任何帧的请求，无论在途多久，都是未经执行就被丢弃的。
var errSlotRetired = errors.New("tunnelserver: agent retired the slot")

// slotRetiredError ends a request a retiring slot dropped. It is safe to send
// again anywhere.
// slotRetiredError 结束被退役槽丢弃的请求，可安全地重发到任何地方。
func slotRetiredError() error {
	return &runtime.RuntimeError{
		Code:      runtime.ErrorConnection,
		Operation: "tunnel_dispatch",
		Message:   "the tunnel slot was retired before the request ran",
		Retryable: true,
		Cause:     errors.Join(runtime.ErrNotDelivered, ErrSlotClosed, errSlotRetired),
	}
}

// slotDeathError is what an in-flight request is aborted with when its slot
// dies. It is deliberately not retryable: this replica cannot know whether the
// Agent had already produced tokens that reached the caller, and the tunnel
// design forbids transparently retrying a request that may have. A scheduler
// that wants to retry an uncommitted request must decide that from its own
// view of what it has already written downstream, by matching ErrSlotClosed.
func slotDeathError(cause error) error {
	if cause == nil || errors.Is(cause, io.EOF) {
		cause = ErrSlotClosed
	} else {
		cause = errors.Join(ErrSlotClosed, cause)
	}
	return &runtime.RuntimeError{
		Code:      runtime.ErrorConnection,
		Operation: "tunnel_dispatch",
		Message:   "the tunnel slot closed before the response finished",
		Retryable: false,
		Cause:     cause,
	}
}

// newRequestID mints the request_id carried on every frame of one request. It
// is a UUIDv7 rather than a counter because it appears in both sides' logs and
// must not leak how many requests a replica has served.
func newRequestID() string {
	return idgen.New()
}
