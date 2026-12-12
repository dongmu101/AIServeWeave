package flow

import (
	"context"
	"encoding/json"
	"errors"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"AIServeWeave/common/flowdef"
	"AIServeWeave/common/runtime"
)

// Cancellation causes the engine sets, so it can tell its own reasons for
// stopping apart from the caller's.
var (
	errRunTimeout  = errors.New("flow: run deadline reached")
	errNodeTimeout = errors.New("flow: node timeout reached")
	errNodeFailed  = errors.New("flow: a node failed")
	errInternal    = errors.New("flow: internal failure")
)

// run is one execution of a Plan. Its graph visits nodes on goroutines of its
// own, so every field below mu is guarded by mu, which is also held while
// emitting; it is released only while a call is in flight.
//
// run 是 Plan 的一次执行。图在自己的 goroutine 上访问节点，因此 mu 之后的每个字段都由
// mu 保护，发出事件时也持有它；只有调用进行期间才释放。
type run struct {
	p      *Plan
	clock  runtime.Clock
	emit   func(Event)
	ctx    context.Context
	cancel context.CancelCauseFunc
	slots  chan struct{} // holds one value per call in flight

	mu       sync.Mutex
	idle     sync.Cond           // on mu; signaled when visiting drops to 0
	visiting int                 // nodes being visited
	closed   bool                // the graph returned; no further visit may begin
	status   []NodeStatus        // "" until the node finishes or is skipped
	values   []map[string]string // outputs of nodes that succeeded
	failure  *Step               // the first node failure
	outputs  map[string]string   // set when the output node ran
	usage    Usage
}

// callResult is what a call brings back.
type callResult struct {
	reply ChatReply
	media MediaReply
	err   error
	cause error // context.Cause of the call's context when the call returned
}

func (r *run) execute(parent context.Context) Result {
	started := r.clock.Now()
	r.ctx, r.cancel = context.WithCancelCause(parent)
	defer r.cancel(nil)
	after(r.clock, r.ctx, r.p.runTimeout, func() { r.cancel(errRunTimeout) })

	r.mu.Lock()
	r.send(Event{Type: EventRunStarted})
	r.settle()
	r.mu.Unlock()
	if _, err := r.p.graph.Invoke(context.WithValue(r.ctx, runKey{}, r), token{}); err != nil {
		// A node failure or the caller already canceled the run, and then
		// this changes nothing; any other error is the engine's own.
		// 节点失败或调用方已经取消了运行时，这里不改变任何东西；其他错误都是引擎自身的。
		r.cancel(errInternal)
	}

	// The graph returns at the first error, with other nodes still in flight.
	// 图在第一个错误处就返回，此时其他节点仍在进行。
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	for r.visiting > 0 {
		r.idle.Wait()
	}
	res := r.result(started)
	r.send(Event{Type: EventRunFinished, Result: &res})
	return res
}

// visit runs or skips one node once everything upstream of it is settled. It
// returns an error when the run must not go on past it.
//
// visit 在节点上游全部落定后运行或跳过它。运行不得越过它继续时返回错误。
func (r *run) visit(n *planNode) (err error) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		return context.Canceled
	}
	r.visiting++
	r.mu.Unlock()
	defer func() {
		// Anything that gets here is a bug in the engine or in emit: a
		// call's own panic is contained where the call is made.
		// 到达这里的都是引擎或 emit 的缺陷：调用自身的 panic 在调用处就已被拦住。
		if recover() != nil {
			r.p.cfg.OnPanic(n.ID, debug.Stack())
			err = errInternal
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.visiting--; r.visiting == 0 {
			r.idle.Broadcast()
		}
	}()

	if r.skip(n) {
		return nil
	}
	if n.calls() {
		select {
		case r.slots <- struct{}{}:
			defer func() { <-r.slots }()
		case <-r.ctx.Done():
			return context.Canceled
		}
	}
	step, do, started := r.begin(n)
	if !started {
		return context.Canceled
	}
	var c callResult
	if do != nil {
		c = r.call(n, do)
	}
	return r.end(n, step, do != nil, c)
}

// skip records n as skipped if none of its incoming edges is active.
// skip 在 n 没有激活的入边时把它记为跳过。
func (r *run) skip(n *planNode) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(n.in) == 0 {
		return false
	}
	for _, e := range n.in {
		if r.active(e) {
			return false
		}
	}
	now := r.clock.Now()
	r.status[n.index] = NodeSkipped
	r.send(Event{Type: EventNodeSkipped, Node: n.ID, Step: &Step{
		Node: n.ID, Type: n.Type, Status: NodeSkipped, StartedAt: now, FinishedAt: now,
	}})
	return true
}

// begin announces n and evaluates it. A node that makes a call comes back with
// that call to make; any other comes back with its step finished. It reports
// false when the run stopped before n could start.
//
// begin 宣告 n 开始并求值。需要进行调用的节点返回待进行的调用；其他节点返回已完成的步骤。
// 运行在 n 开始之前就已停止时返回 false。
func (r *run) begin(n *planNode) (Step, callFunc, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx.Err() != nil {
		return Step{}, nil, false
	}
	r.send(Event{Type: EventNodeStarted, Node: n.ID})
	step := Step{Node: n.ID, Type: n.Type, StartedAt: r.clock.Now()}
	do := r.start(n, &step)
	return step, do, true
}

// end records n's outcome: step as start left it, or, when a call was made,
// what the call brought back.
//
// end 记录 n 的结果：start 留下的 step，或者在进行过调用时，调用带回的内容。
func (r *run) end(n *planNode, step Step, called bool, c callResult) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if called {
		r.finishCall(n, &step, c)
	}
	r.finish(n, step)
	if step.Status != NodeSucceeded {
		return errNodeFailed
	}
	return nil
}

// send emits e. The caller holds r.mu.
func (r *run) send(e Event) {
	e.Time = r.clock.Now()
	r.emit(e)
}

// delta passes on a piece of reply text. One that arrives after its node
// finished, from a Dispatcher that breaks its contract, is dropped.
func (r *run) delta(n *planNode, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if text != "" && r.status[n.index] == "" && !(r.closed && r.visiting == 0) {
		r.send(Event{Type: EventNodeDelta, Node: n.ID, Delta: text})
	}
}

// after calls fire once d elapses on clock, unless ctx ends first.
func after(clock runtime.Clock, ctx context.Context, d time.Duration, fire func()) {
	ch, stop := clock.NewTimer(d)
	go func() {
		select {
		case <-ch:
			fire()
		case <-ctx.Done():
			stop()
		}
	}()
}

// callFunc makes a node's call under ctx and fills in what it brought back.
type callFunc func(ctx context.Context, c *callResult) error

// start evaluates a node into step. It returns the call to make for a node
// that makes one, and otherwise leaves step with its final status.
//
// start 把节点求值到 step 中。需要进行调用的节点返回该调用，否则 step 带有最终状态。
func (r *run) start(n *planNode, step *Step) callFunc {
	switch n.Type {
	case flowdef.NodeInput:
		return step.succeed()
	case flowdef.NodeOutput:
		outs := make(map[string]string, len(r.p.outputs))
		for _, o := range r.p.outputs {
			v, ok := r.render(o.tmpl)
			if !ok {
				return step.fail(CodeValueTooLarge)
			}
			outs[o.name] = v
		}
		step.Outputs = outs
		r.outputs = outs
		return step.succeed()
	case flowdef.NodeTemplate:
		text, ok := r.render(n.tmpl["template"])
		if !ok {
			return step.fail(CodeValueTooLarge)
		}
		step.Outputs = map[string]string{flowdef.FieldText: text}
		return step.succeed()
	case flowdef.NodeCondition:
		left, okL := r.render(n.tmpl["left"])
		right, okR := r.render(n.tmpl["right"])
		if !okL || !okR {
			return step.fail(CodeValueTooLarge)
		}
		step.Inputs = map[string]string{"left": left}
		if n.cond.Op != flowdef.OpEmpty && n.cond.Op != flowdef.OpNotEmpty {
			step.Inputs["right"] = right
		}
		result, ok := compare(n.cond.Op, left, right)
		if !ok {
			return step.fail(CodeNotANumber)
		}
		step.Outputs = map[string]string{flowdef.FieldResult: string(branchOf(result))}
		return step.succeed()
	case flowdef.NodeLLM:
		return r.startLLM(n, step)
	case flowdef.NodeImage:
		return r.startImage(n, step)
	case flowdef.NodeComfyUI:
		return r.startTemplate(n, step)
	case flowdef.NodeVideo:
		return r.startVideo(n, step)
	}
	return step.fail(CodeInternal)
}

func (r *run) startLLM(n *planNode, step *Step) callFunc {
	system, okS := r.render(n.tmpl["system"])
	prompt, okP := r.render(n.tmpl["prompt"])
	if !okS || !okP {
		return step.fail(CodeValueTooLarge)
	}
	if len(n.llm.JSONFields) > 0 {
		system = withJSONInstruction(system, n.llm.JSONFields)
	}
	call := ChatCall{Model: n.llm.Model, System: system, Prompt: prompt, Temperature: n.llm.Temperature, MaxTokens: n.llm.MaxTokens}
	step.Model = call.Model
	step.Inputs = map[string]string{"system": system, "prompt": prompt}
	return func(ctx context.Context, c *callResult) error {
		var err error
		c.reply, err = r.p.cfg.Dispatcher.Chat(ctx, call, func(text string) { r.delta(n, text) })
		return err
	}
}

func (r *run) startImage(n *planNode, step *Step) callFunc {
	prompt, ok := r.render(n.tmpl["prompt"])
	if !ok {
		return step.fail(CodeValueTooLarge)
	}
	call := ImageCall{Model: n.image.Model, Prompt: prompt, Size: n.image.Size}
	step.Model = call.Model
	step.Inputs = map[string]string{"prompt": prompt}
	if call.Size != "" {
		step.Inputs["size"] = call.Size
	}
	// Reference images are single references to images of the run (flowdef
	// checked that), so each renders to an artifact id or "".
	// 参考图是对本次运行中图片的单个引用（flowdef 已检查），因此每项渲染为产物 id 或空。
	for i := range n.image.ReferenceImages {
		key := referenceImageField(i)
		v, ok := r.render(n.tmpl[key])
		if !ok {
			return step.fail(CodeValueTooLarge)
		}
		if v = strings.TrimSpace(v); v != "" {
			call.ReferenceImages = append(call.ReferenceImages, v)
			step.Inputs[key] = v
		}
	}
	return func(ctx context.Context, c *callResult) error {
		var err error
		c.media, err = r.p.cfg.Dispatcher.GenerateImage(ctx, call)
		return err
	}
}

func (r *run) startTemplate(n *planNode, step *Step) callFunc {
	call := TemplateCall{Template: n.comfy.Template, Inputs: make(map[string]string, len(n.comfy.Inputs))}
	total := 0
	for name := range n.comfy.Inputs {
		v, ok := r.render(n.tmpl["inputs."+name])
		if total += len(v); !ok || total > r.p.cfg.MaxValueBytes {
			return step.fail(CodeValueTooLarge)
		}
		if !n.files[name] {
			call.Inputs[name] = v
			continue
		}
		if v = strings.TrimSpace(v); v != "" {
			if call.Files == nil {
				call.Files = map[string]string{}
			}
			call.Files[name] = v
		}
	}
	step.Model = call.Template
	step.Inputs = make(map[string]string, len(call.Inputs)+len(call.Files))
	for name, v := range call.Inputs {
		step.Inputs[name] = v
	}
	for name, v := range call.Files {
		step.Inputs[name] = v
	}
	return func(ctx context.Context, c *callResult) error {
		var err error
		c.media, err = r.p.cfg.Dispatcher.RunTemplate(ctx, call)
		return err
	}
}

func (r *run) startVideo(n *planNode, step *Step) callFunc {
	prompt, ok := r.render(n.tmpl["prompt"])
	if !ok {
		return step.fail(CodeValueTooLarge)
	}
	// The image slots are single references to images of the run (flowdef
	// checked that), so what they render to is an artifact id or "".
	// 图片槽位是对本次运行中图片的单个引用（flowdef 已检查），因此渲染结果是产物 id 或空。
	image := func(key string) (string, bool) {
		v, ok := r.render(n.tmpl[key])
		return strings.TrimSpace(v), ok
	}
	call := VideoCall{
		Model:         n.video.Model,
		Prompt:        prompt,
		Resolution:    n.video.Resolution,
		Ratio:         n.video.Ratio,
		Duration:      n.video.Duration,
		GenerateAudio: n.video.GenerateAudio,
		Watermark:     n.video.Watermark,
		OutputFormat:  n.video.OutputFormat,

		ReferenceImageURLs: n.video.ReferenceImageURLs,
		ReferenceVideoURLs: n.video.ReferenceVideoURLs,
		ReferenceAudioURLs: n.video.ReferenceAudioURLs,
	}
	step.Model = call.Model
	step.Inputs = map[string]string{"prompt": prompt}
	var okF, okL bool
	if call.FirstFrame, okF = image("first_frame"); call.FirstFrame != "" {
		step.Inputs["first_frame"] = call.FirstFrame
	}
	if call.LastFrame, okL = image("last_frame"); call.LastFrame != "" {
		step.Inputs["last_frame"] = call.LastFrame
	}
	if !okF || !okL {
		return step.fail(CodeValueTooLarge)
	}
	for i := range n.video.ReferenceImages {
		key := referenceImageField(i)
		v, ok := image(key)
		if !ok {
			return step.fail(CodeValueTooLarge)
		}
		if v != "" {
			call.ReferenceImages = append(call.ReferenceImages, v)
			step.Inputs[key] = v
		}
	}
	for key, links := range map[string][]string{
		"reference_image_urls": call.ReferenceImageURLs, "reference_video_urls": call.ReferenceVideoURLs, "reference_audio_urls": call.ReferenceAudioURLs,
	} {
		for i, link := range links {
			step.Inputs[key+"."+strconv.Itoa(i)] = link
		}
	}
	for k, v := range map[string]string{"resolution": call.Resolution, "ratio": call.Ratio, "output_format": call.OutputFormat} {
		if v != "" {
			step.Inputs[k] = v
		}
	}
	if call.Duration != 0 {
		step.Inputs["duration"] = strconv.Itoa(call.Duration)
	}
	return func(ctx context.Context, c *callResult) error {
		var err error
		c.media, err = r.p.cfg.Dispatcher.GenerateVideo(ctx, call)
		return err
	}
}

// call makes a node's call under the node timeout. It runs without r.mu. A
// panic in the call fails the node, with no content in the error.
//
// call 在节点超时之内进行节点的调用，期间不持有 r.mu。调用中的 panic 令节点失败，错误中
// 不含内容。
func (r *run) call(n *planNode, do callFunc) (c callResult) {
	ctx, cancel := context.WithCancelCause(r.ctx)
	defer cancel(nil)
	timeout := r.p.cfg.NodeTimeout
	if n.Type == flowdef.NodeVideo {
		timeout = r.p.cfg.VideoNodeTimeout
	}
	after(r.clock, ctx, timeout, func() { cancel(errNodeTimeout) })
	defer func() {
		if recover() != nil {
			r.p.cfg.OnPanic(n.ID, debug.Stack())
			c.err = &Error{Code: CodeInternal}
		}
		c.cause = context.Cause(ctx)
	}()
	c.err = do(ctx, &c)
	return c
}

// finishCall settles a call's step. A call that failed because the run was
// stopping is cancelled, not failed, so the run's own reason wins.
func (r *run) finishCall(n *planNode, step *Step, c callResult) {
	step.RequestID = c.reply.RequestID
	step.Usage = c.reply.Usage
	step.Usage.add(c.media.Usage)
	r.usage.add(step.Usage)
	switch {
	case c.err == nil:
		outputs, code := r.callOutputs(n, c)
		step.Outputs = outputs
		if code != "" {
			step.fail(code)
			return
		}
		step.succeed()
	case r.ctx.Err() != nil:
		step.Status = NodeCanceled
	case errors.Is(c.cause, errNodeTimeout):
		step.fail(CodeNodeTimeout)
	default:
		code := CodeUpstream
		var fe *Error
		if errors.As(c.err, &fe) && fe.Code != "" {
			code = fe.Code
		}
		step.fail(code)
	}
}

// callOutputs turns a successful call's reply into the node's outputs, or
// names why the reply does not do.
func (r *run) callOutputs(n *planNode, c callResult) (map[string]string, string) {
	switch n.Type {
	case flowdef.NodeLLM:
		text := truncate(c.reply.Text, r.p.cfg.MaxValueBytes)
		outputs := map[string]string{flowdef.FieldText: text}
		if fields := n.llm.JSONFields; len(fields) > 0 {
			values, ok := parseJSONFields(text, fields, r.p.cfg.MaxValueBytes)
			if !ok {
				return outputs, CodeInvalidJSONOutput
			}
			for k, v := range values {
				outputs[k] = v
			}
		}
		return outputs, ""
	case flowdef.NodeImage:
		image := firstImage(c.media.Artifacts)
		if image == "" {
			return nil, CodeNoImage
		}
		out := map[string]string{flowdef.FieldImage: image}
		if c.media.ImageOptions != "" {
			data, err := json.Marshal(c.media.Artifacts)
			if err != nil || len(data) > r.p.cfg.MaxValueBytes {
				return nil, CodeValueTooLarge
			}
			out[flowdef.FieldArtifacts] = string(data)
			out["studio"] = c.media.ImageOptions
		}
		return out, ""
	case flowdef.NodeVideo:
		var video, lastFrame string
		for _, a := range c.media.Artifacts {
			switch {
			case a.ID == "":
			case a.Kind == ArtifactVideo && video == "":
				video = a.ID
			case a.Kind == ArtifactImage && lastFrame == "":
				lastFrame = a.ID
			}
		}
		if video == "" {
			return nil, CodeNoVideo
		}
		return map[string]string{flowdef.FieldVideo: video, flowdef.FieldLastFrame: lastFrame}, ""
	default: // flowdef.NodeComfyUI
		list := c.media.Artifacts
		if list == nil {
			list = []Artifact{}
		}
		encoded, err := json.Marshal(list)
		if err != nil || len(encoded) > r.p.cfg.MaxValueBytes {
			return nil, CodeValueTooLarge
		}
		return map[string]string{flowdef.FieldImage: firstImage(list), flowdef.FieldArtifacts: string(encoded)}, ""
	}
}

func firstImage(list []Artifact) string {
	for _, a := range list {
		if a.Kind == ArtifactImage && a.ID != "" {
			return a.ID
		}
	}
	return ""
}

func (s *Step) succeed() callFunc {
	s.Status = NodeSucceeded
	return nil
}

func (s *Step) fail(code string) callFunc {
	s.Status, s.Error = NodeFailed, code
	return nil
}

// finish records a node's end. The first failure stops the run.
func (r *run) finish(n *planNode, step Step) {
	step.FinishedAt = r.clock.Now()
	r.status[n.index] = step.Status
	if step.Status == NodeSucceeded {
		r.values[n.index] = step.Outputs
	}
	r.send(Event{Type: EventNodeFinished, Node: n.ID, Step: &step})
	if step.Status == NodeFailed && r.failure == nil {
		r.failure = &step
		r.cancel(errNodeFailed)
	}
}

// active reports whether a settled edge carries the flow on: its source
// succeeded and, leaving a condition, the branch is the one taken.
func (r *run) active(e flowdef.Edge) bool {
	from := r.p.byID[e.From]
	if r.status[from.index] != NodeSucceeded {
		return false
	}
	return e.Branch == "" || r.values[from.index][flowdef.FieldResult] == string(e.Branch)
}

// render substitutes a template. It reports false when the substituted values
// together exceed MaxValueBytes, so a template that repeats a large value
// cannot blow up memory.
func (r *run) render(t flowdef.Template) (string, bool) {
	total, over := 0, false
	s := t.Render(func(ref flowdef.Ref) string {
		v := r.value(ref)
		if total += len(v); total > r.p.cfg.MaxValueBytes {
			over = true
			return ""
		}
		return v
	})
	return s, !over
}

// value resolves one reference. A node that was skipped, or has not run, has
// no values and resolves to "".
func (r *run) value(ref flowdef.Ref) string {
	if ref.Scope == flowdef.InputsScope {
		return r.p.inputs[ref.Field]
	}
	return r.values[r.p.byID[ref.Scope].index][ref.Field]
}

func (r *run) result(started time.Time) Result {
	res := Result{Outputs: r.outputs, Usage: r.usage, StartedAt: started, FinishedAt: r.clock.Now()}
	complete := true
	for i, s := range r.status {
		if !r.p.nodes[i].seeded && s != NodeSucceeded && s != NodeSkipped {
			complete = false
			break
		}
	}
	cause := context.Cause(r.ctx)
	switch {
	case r.failure != nil:
		res.Status, res.Error, res.FailedNode = RunFailed, r.failure.Error, r.failure.Node
	case errors.Is(cause, errInternal):
		res.Status, res.Error = RunFailed, CodeInternal
	case complete:
		res.Status = RunSucceeded
	case errors.Is(cause, errRunTimeout) || errors.Is(cause, context.DeadlineExceeded):
		res.Status, res.Error = RunFailed, CodeRunTimeout
	default:
		res.Status = RunCanceled
	}
	return res
}
