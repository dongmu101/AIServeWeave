package claudecode

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"time"

	"AIServeWeave/common/idgen"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliphase"
)

// cliEnvelope is one top-level line of the CLI's stream-json output.
// cliEnvelope 是 CLI stream-json 输出中的一行顶层事件。
type cliEnvelope struct {
	Type              string          `json:"type"`
	Subtype           string          `json:"subtype"`
	IsError           bool            `json:"is_error"`
	ParentToolUseID   string          `json:"parent_tool_use_id"`
	APIErrorStatus    int             `json:"api_error_status"`
	IsAPIErrorMessage bool            `json:"is_api_error_message"`
	Error             string          `json:"error"`
	Tools             []string        `json:"tools"`
	Event             json.RawMessage `json:"event"`
	Usage             json.RawMessage `json:"usage"`
	ModelUsage        json.RawMessage `json:"modelUsage"`
	// StartupFailureReason names why the CLI refused to start.
	// StartupFailureReason 说明 CLI 拒绝启动的原因。
	StartupFailureReason string `json:"startup_failure_reason"`
	RateLimitInfo        struct {
		Status   string `json:"status"`
		ResetsAt int64  `json:"resetsAt"`
		// RateLimitType names the limit the event is about, such as
		// five_hour or seven_day_opus (see quotaScope).
		// RateLimitType 指明事件所关于的限额，例如 five_hour 或 seven_day_opus（见 quotaScope）。
		RateLimitType string `json:"rateLimitType"`
	} `json:"rate_limit_info"`
}

// cliStreamEvent is the Messages API event inside a stream_event envelope.
// raw is the event as it will be forwarded; handlers rewrite it in place.
// cliStreamEvent 是 stream_event 中的 Messages API 事件。raw 是将要转发的事件，处理函数原地改写。
type cliStreamEvent struct {
	Type  string       `json:"type"`
	Index int          `json:"index"`
	Block messageBlock `json:"content_block"`
	Delta struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage json.RawMessage `json:"usage"`
	raw   json.RawMessage
}

// cliEventReader is the state bridgeEvents carries from one CLI line to the next.
// cliEventReader 是 bridgeEvents 在 CLI 各行之间携带的状态。
type cliEventReader struct {
	s            *messagesSession
	native       bool
	aliases      toolAliases
	callerNames  toolNameLookup
	showThinking bool
	matcher      stopMatcher
	lineNumber   int

	// final is the end_turn message_stop runProcess sends after the result;
	// terminal is what bridgeEvents returns with errStopSequence or
	// errTerminalStop, and stays nil for every other error.
	// final 是 runProcess 在成功结果后发送的 end_turn message_stop；terminal 是 bridgeEvents
	// 随 errStopSequence 或 errTerminalStop 返回的值，其他错误时保持为 nil。
	final    json.RawMessage
	terminal json.RawMessage
	usage    cliTurnUsage
	// quota is set once the CLI reports its account's limit rejected this
	// round; the failure that follows is then a quota error, not a broken CLI.
	// quota 在 CLI 报告其账户限额拒绝了本回合后被设置；随后的失败据此视为额度错误，
	// 而不是 CLI 故障。
	quota     *quotaError
	rejection error
	// refreshBusy is set once the CLI reports that another process holds its
	// login refresh; the failure that follows is then transient, not a broken CLI.
	// refreshBusy 在 CLI 报告另一个进程正在刷新其登录后被设置；随后的失败据此视为暂时性的，
	// 而不是 CLI 故障。
	refreshBusy bool
	finished    bool
	// retained keeps the CLI after an answer for the caller's next prompt, and
	// turns counts the further prompts it has started on.
	// retained 表示回答后保留 CLI 等待调用方的下一个提问；turns 统计它已开始处理的后续提问数。
	retained bool
	turns    int

	active, blockActive bool
	current             messageBlock
	arguments           json.RawMessage
	argumentBytes       int
	stopReason          string
	index, publicIndex  int
	blockUpstreamID     string
	seenIDs             map[string]bool
	publicIDs           map[string]string
	stopped             string // the matched stop sequence, once found / 命中的停止序列（命中后设置）

	// A bridged round's CLI registers only the declared bridge tools (checked
	// at init), so it cannot run a tool the round did not declare: it answers
	// the call with an error and samples again. Such a call is kept from the
	// client, and when it was the message's only call the next sampling
	// continues the same public message, its usage added (see samplingUsage).
	// 桥接回合的 CLI 只注册已声明的桥接工具（init 时校验），无法执行本回合未声明的工具：它以
	// 错误答复该调用并再次采样。这类调用不转发给客户端；若它是消息中唯一的调用，下一次采样接续
	// 同一条公开消息，用量相加（见 samplingUsage）。
	cliTools                  map[string]bool // tools the CLI registered at init / CLI 在 init 时注册的工具
	hiddenBlock               bool            // the current block is a hidden call / 当前块是被隐藏的调用
	hiddenCalls, visibleCalls int
	continuing                bool // the public message continues into the next sampling / 公开消息接续到下一次采样
	sampled                   samplingUsage
}

// bridgeEvents delimits rounds with message_stop. Native 5.6 clients own
// signed history. The compatibility bridge retains its own CLI history and
// exposes thinking only on request, renumbering visible blocks.
// 原生 5.6 回合由客户端保留签名历史。兼容桥接由 CLI 保留历史，按需公开思考块。
//
// With stop_sequences, text blocks pass through a stopMatcher. At the first
// match the text before it is released, the block is closed, and nothing the
// CLI produces afterwards reaches the client. The round then ends with a
// stop_sequence message_delta carrying the CLI's usage, or at once if the CLI
// starts a tool call first, since the API would never have produced it;
// bridgeEvents returns errStopSequence so runProcess stops the CLI.
//
// 请求带 stop_sequences 时，文本块经过 stopMatcher。第一次命中时放出命中位置之前的文本
// 并关闭该块，此后 CLI 产生的任何内容都不再到达客户端。回合随后以带 CLI 用量的
// stop_sequence message_delta 结束；若 CLI 先开始了工具调用则立即结束，因为 API 根本不会
// 产生它。bridgeEvents 返回 errStopSequence，由 runProcess 停止 CLI。
//
// Like the Messages API, nothing caps the rounds, tool calls or lines of a
// session; only the duplicate tool ID check is scoped to a round and restarts
// at each message_stop.
//
// 与 Messages API 一样，会话的回合数、工具调用数与行数都不设上限；只有重复工具 ID 检查
// 以回合为范围，在每次 message_stop 后重新开始。
func bridgeEvents(reader io.Reader, s *messagesSession) (json.RawMessage, error) {
	position := &cliLineReader{Reader: idleReader{reader, s}}
	scanner := bufio.NewScanner(position)
	scanner.Buffer(make([]byte, 4096), maxEventBytes+1)
	r := newCLIEventReader(s)
	for scanner.Scan() {
		r.lineNumber++
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		if err := r.line(line); err != nil {
			return r.terminal, err
		}
	}
	if scanner.Err() != nil {
		return nil, &cliEventError{line: position.newlines + 1, reason: "stream_read_failed"}
	}
	if !r.finished {
		if r.quota != nil {
			return nil, s.refusedWithoutReset(r.quota)
		}
		if r.refreshBusy {
			return nil, errLoginRefreshBusy
		}
		return nil, errMissingResult
	}
	if r.retained {
		if s.exitedIdle() {
			return nil, context.Canceled
		}
		return nil, errMissingResult
	}
	return r.final, nil
}

// idleReader records in readIdleSince when bridgeEvents waits for CLI output
// (see callToolID).
// idleReader 在 bridgeEvents 等待 CLI 输出时记录 readIdleSince（见 callToolID）。
type idleReader struct {
	reader io.Reader
	s      *messagesSession
}

func (r idleReader) Read(p []byte) (int, error) {
	r.s.mu.Lock()
	r.s.readIdleSince = time.Now()
	r.s.mu.Unlock()
	n, err := r.reader.Read(p)
	r.s.mu.Lock()
	r.s.readIdleSince = time.Time{}
	r.s.mu.Unlock()
	return n, err
}

func newCLIEventReader(s *messagesSession) *cliEventReader {
	native := s.request.isNative()
	aliases := s.request.toolAliases()
	r := &cliEventReader{
		s:           s,
		native:      native,
		retained:    s.prompts != nil,
		aliases:     aliases,
		callerNames: s.request.nativeCallerNames(aliases),
		// Native 5.6 responses can contain signature-only blocks even when
		// thinking was omitted. The client needs these for the next turn.
		showThinking: s.request.thinkingBudget() > 0 || (native && nativeThinkingEnabled(s.request.Thinking)) ||
			(runtime.IsClaude56(s.request.Model) && (native || len(s.request.Thinking) > 0)),
		matcher:   stopMatcher{sequences: s.request.StopSequences},
		seenIDs:   make(map[string]bool),
		publicIDs: make(map[string]string),
	}
	if native {
		r.matcher.sequences = nil // the native provider applies stop_sequences / 原生提供方处理停止序列
	}
	return r
}

func (r *cliEventReader) protocolError(reason string) error {
	return &cliEventError{line: r.lineNumber, reason: reason}
}

func (r *cliEventReader) unsafeToolError(reason string) error {
	return &cliEventError{line: r.lineNumber, reason: reason, cause: errUnsafeTools}
}

// line handles one non-empty CLI output line.
// line 处理 CLI 输出的一个非空行。
func (r *cliEventReader) line(line []byte) error {
	s := r.s
	// Any output is progress: restart the idle phase timer so only a CLI
	// that falls silent for generationTimeout is reclaimed.
	// 任何输出都算进展：重启空闲阶段计时器，只回收沉默满 generationTimeout 的 CLI。
	s.touch()
	if r.lineNumber == 1 {
		s.phases.Mark(cliphase.CLIReady)
		s.markBridge("cli_ready")
	}
	if len(line) > maxEventBytes {
		return r.protocolError("oversized_event")
	}
	var envelope cliEnvelope
	if json.Unmarshal(line, &envelope) != nil {
		if len(line) <= maxDiagnostic && restrictionText(string(line)) {
			return errAccountRestricted
		}
		return r.protocolError("invalid_json")
	}
	// Only main-session messages belong to this request. Reject a nested
	// transcript before its text or errors can affect the parent turn.
	// 只允许主会话消息，避免子代理的正文或错误影响当前回合。
	if envelope.ParentToolUseID != "" && (envelope.Type == "assistant" || envelope.Type == "user" || envelope.Type == "stream_event") {
		return r.unsafeToolError("unexpected_subagent")
	}
	if (envelope.IsError || envelope.Error != "") && restrictedEvent(line) {
		return errAccountRestricted
	}
	// A warning that the account nears its limit, or a refusal, asks the
	// quota monitor to refresh now, wherever in the round it arrives, so
	// the Gateway's ordering catches up before the next periodic pass.
	// 账户接近上限的警告或拒绝，无论出现在回合的哪个位置，都请求额度监视立即刷新，
	// 让 Gateway 的排序在下一次定时刷新之前赶上。
	if envelope.Type == "rate_limit_event" && s.quotaNotice != nil {
		switch envelope.RateLimitInfo.Status {
		case "allowed_warning", "rejected":
			s.quotaNotice()
		}
	}
	// A refusal with its reset holds the account, for the models the
	// refusing limit covers, until then: the next turn is answered here
	// instead of being sent to an upstream that can only refuse it.
	// 带重置时刻的拒绝会把账户（就拒绝它的限额所覆盖的模型而言）搁置到那一刻：下一个
	// 回合在本地作答，而不是发给只能拒绝它的上游。
	if envelope.Type == "rate_limit_event" && envelope.RateLimitInfo.Status == "rejected" &&
		envelope.RateLimitInfo.ResetsAt > 0 && s.quotaRefused != nil {
		scope := quotaScope(envelope.RateLimitInfo.RateLimitType, s.request.Model)
		reset := time.Unix(envelope.RateLimitInfo.ResetsAt, 0)
		if r.quota == nil || r.quota.scope != scope || !r.quota.resetsAt.Equal(reset) {
			s.quotaRefused(scope, reset)
		}
	}
	// Notifications may surround the result. They must not enter inference
	// output or invalidate an already successful result. Quota events before
	// the result still participate in rejection classification below.
	// 通知可出现在结果之前或之后，不进入推理回复，也不推翻成功结果；结果前的额度
	// 事件仍参与下方拒绝分类。
	if !r.finished && envelope.Type == "system" && envelope.Subtype == "api_retry" {
		s.noteRetry(line)
	}
	if cliNotification(envelope.Type, envelope.Subtype) || (r.finished && envelope.Type == "rate_limit_event") {
		return nil
	}
	// A native round's model output arrives only in stream_event, whose
	// order is still checked below, so a top-level type a newer CLI added
	// carries nothing the caller needs and is skipped, before or after
	// the result. conversation_reset changes what the stream means and
	// control_request waits for an answer, so both still fail the round,
	// as does any unknown type in a bridged round.
	// 原生回合的模型输出只经 stream_event 到达，其顺序仍在下方校验，因此新版 CLI 新增的
	// 顶层类型不含调用方需要的内容，无论在结果之前还是之后都跳过。conversation_reset 会改变
	// 流的含义、control_request 会等待答复，二者仍让回合失败；桥接回合中的任何未知类型也是如此。
	if r.native && !knownEnvelope(envelope.Type) && envelope.Type != "conversation_reset" && envelope.Type != "control_request" {
		s.ignoredEvents.Add(1)
		return nil
	}
	if r.finished {
		if !r.retained || !s.takePrompted() {
			return r.protocolError("unexpected_trailing_event")
		}
		r.nextTurn()
	}
	switch envelope.Type {
	case "system":
		if envelope.Subtype == "init" {
			return r.init(line, &envelope)
		}
	case "assistant":
		r.assistant(line, &envelope)
	case "user":
	case "rate_limit_event":
		r.rateLimit(&envelope)
	case "result":
		return r.result(line, &envelope)
	case "stream_event":
		return r.streamEvent(envelope.Event)
	default:
		return r.protocolError("unsupported_envelope")
	}
	return nil
}

func (r *cliEventReader) init(line []byte, envelope *cliEnvelope) error {
	s := r.s
	for _, name := range envelope.Tools {
		ok := name == "EndConversation"
		for _, tool := range s.request.Tools {
			if !r.native && name == r.aliases.mcpName(tool.Name) {
				ok = true
			}
		}
		if !ok {
			return r.unsafeToolError("unexpected_local_tool")
		}
	}
	if err := s.checkInit(line, envelope.Tools, r.lineNumber); err != nil {
		return err
	}
	r.cliTools = make(map[string]bool, len(envelope.Tools))
	for _, name := range envelope.Tools {
		r.cliTools[name] = true
	}
	if s.request.needsMCPBridge() {
		s.markBridge("mcp_init")
	}
	return nil
}

func (r *cliEventReader) assistant(line []byte, envelope *cliEnvelope) {
	s := r.s
	if envelope.Error != "" {
		r.rejection = messagesAPIRejection(line, s.request)
		if envelope.IsAPIErrorMessage && !loginRefreshBusy(line) {
			s.authStatus = envelope.APIErrorStatus
		}
	}
	if envelope.Error != "" && loginRefreshBusy(line) {
		r.refreshBusy = true
	}
	// The upstream answered 429 after the CLI's own retries, with no
	// rejected rate_limit_event to say which limit: still a refusal,
	// held for the refused model, not a broken CLI.
	// CLI 自己重试之后上游仍答复 429，且没有 rejected 的 rate_limit_event 说明是哪个
	// 限额：这仍是一次拒绝，搁置被拒绝的模型，而不是 CLI 故障。
	if envelope.Error == "rate_limit" && r.quota == nil {
		r.quota = &quotaError{scope: s.request.Model}
	}
}

func (r *cliEventReader) rateLimit(envelope *cliEnvelope) {
	if envelope.RateLimitInfo.Status != "rejected" {
		return
	}
	limit := envelope.RateLimitInfo.RateLimitType
	// A repeated rejection can omit the previously reported reset.
	// 同一窗口的后续通知可能省略此前已经确认的重置时间。
	window := quotaWindow(limit)
	if r.quota != nil && !r.quota.resetsAt.IsZero() && window != "unknown" && r.quota.window == window && envelope.RateLimitInfo.ResetsAt <= 0 {
		return
	}
	r.quota = &quotaError{scope: quotaScope(limit, r.s.request.Model), window: window}
	if envelope.RateLimitInfo.ResetsAt > 0 {
		r.quota.resetsAt = time.Unix(envelope.RateLimitInfo.ResetsAt, 0)
	}
}

func (r *cliEventReader) result(line []byte, envelope *cliEnvelope) error {
	s := r.s
	if envelope.IsError || envelope.Subtype != "success" || len(r.final) == 0 || r.active {
		if r.quota != nil {
			return s.refusedWithoutReset(r.quota)
		}
		if r.refreshBusy || loginRefreshBusy(line) {
			return errLoginRefreshBusy
		}
		if reason := startupFailureReason(envelope.StartupFailureReason); reason != "" {
			return &cliStartupFailure{reason: reason}
		}
		if r.rejection != nil {
			return s.terminalAPIError(r.rejection, r.quota, "assistant_rate_limit")
		}
		if r.native && envelope.IsError {
			if failure := nativeStatusError(envelope.APIErrorStatus, s.request.Model); failure != nil {
				return s.terminalAPIError(failure, r.quota, "result_status")
			}
		}
		return errCLIResult
	}
	modelUsage := envelope.ModelUsage
	if r.turns > 0 {
		modelUsage = nil // totals for the whole process, not this turn / 整个进程的合计，不是本回合的
	}
	if err := r.usage.reconcile(envelope.Usage, modelUsage, s); err != nil {
		return err
	}
	r.finished = true
	if r.retained {
		// The process stays, so its exit cannot release the final event.
		// 进程保留，因此不能等它退出后再发送最终事件。
		s.mu.Lock()
		s.answered = true
		s.mu.Unlock()
		return s.send(r.final, nil)
	}
	return nil
}

func (r *cliEventReader) streamEvent(raw json.RawMessage) error {
	event := cliStreamEvent{raw: raw}
	if json.Unmarshal(raw, &event) != nil {
		return r.protocolError("invalid_stream_event")
	}
	// Preserve event ordering even if a future CLI adds trailing events.
	if event.Type != "message_stop" && r.usage.pending != nil {
		if err := r.usage.flush(r.s); err != nil {
			return err
		}
	}
	var forward bool
	var err error
	switch event.Type {
	case "message_start":
		forward, err = r.messageStart(&event)
	case "content_block_start":
		forward, err = r.blockStart(&event)
	case "content_block_delta":
		forward, err = r.blockDelta(&event)
	case "content_block_stop":
		forward, err = r.blockStop(&event)
	case "message_delta":
		forward, err = r.messageDelta(&event)
	case "message_stop":
		forward, err = r.messageStop(&event)
	case "ping":
		forward = r.native
	case "error":
		err = r.streamError(&event)
	default:
		// The Messages API may add event types and asks clients to
		// skip ones they do not know, so a native round forwards
		// them, except for explicit errors.
		if !r.native {
			return r.protocolError("unsupported_stream_event")
		}
		forward = true
	}
	if err != nil || !forward {
		return err
	}
	return r.publish(&event)
}

func (r *cliEventReader) messageStart(event *cliStreamEvent) (bool, error) {
	if r.active || len(r.final) > 0 {
		return false, r.protocolError("unexpected_message_start")
	}
	r.usage.start(event.raw, r.s.request.Model)
	r.sampled.begin(event.raw)
	r.hiddenCalls, r.visibleCalls = 0, 0
	r.rejection = nil
	if r.continuing {
		// The client already has this public message's start.
		// 客户端已收到这条公开消息的开始事件。
		r.active, r.stopReason, r.index, r.continuing = true, "", 0, false
		return false, nil
	}
	r.active, r.stopReason, r.index, r.publicIndex = true, "", 0, 0
	return true, nil
}

func (r *cliEventReader) blockStart(event *cliStreamEvent) (bool, error) {
	s := r.s
	if !r.active || r.blockActive || event.Index != r.index {
		return false, r.protocolError("unexpected_block_start")
	}
	if r.stopped != "" && event.Block.Type == "tool_use" && !r.native {
		// The API stops before this call; never register it.
		// API 会在这次调用之前停止；绝不登记它。
		s.noteUsage(usageCounts(r.sampled.current))
		if err := s.send(stopSequenceDelta(r.stopped, nil), nil); err != nil {
			return false, err
		}
		r.terminal = json.RawMessage(`{"type":"message_stop"}`)
		return false, errStopSequence
	}
	r.current, r.arguments, r.argumentBytes, r.blockActive = event.Block, nil, 0, true
	if r.callerNames != nil {
		event.raw = r.callerNames.event(event.raw)
		if r.current.Type == "tool_use" {
			r.current.Name = r.callerNames(r.current.Name)
		}
	}
	if r.current.Type != "tool_use" {
		if !r.native && r.current.Type != "text" && r.current.Type != "thinking" && r.current.Type != "redacted_thinking" {
			return false, r.protocolError("unsupported_block")
		}
		return true, nil
	}
	found := false
	for _, t := range s.request.Tools {
		expected := r.aliases.mcpName(t.Name)
		if r.native {
			expected = t.Name
		}
		if r.current.Name == expected {
			r.current.Name = t.Name
			found = true
			break
		}
	}
	// In a native round the caller runs the tools, so a call to a
	// tool it did not declare is forwarded as it is and the
	// caller answers it (Claude Code replies "no such tool"),
	// as it would talking to the API directly. Only a name the
	// local CLI could run itself stays refused. A bridged round
	// keeps an undeclared call from the client and lets the CLI,
	// which never registered it, answer the model; a name the
	// CLI did register (EndConversation) stays refused.
	// 原生回合的工具由调用方执行，因此未声明工具的调用原样转发，由调用方答复（Claude
	// Code 会回复「没有这个工具」），与直连 API 时一致。只有本机 CLI 自己能执行的名称
	// 仍被拒绝。桥接回合不把未声明的调用转发给客户端，由从未注册它的 CLI 答复模型；
	// CLI 确实注册过的名称（EndConversation）仍被拒绝。
	if !found && !r.native && r.cliTools != nil && !r.cliTools[r.current.Name] && r.stopped == "" {
		kind, inHistory := s.request.undeclaredTool(r.current.Name, r.aliases)
		s.noteHiddenTool(kind, inHistory)
		r.hiddenBlock = true
		r.hiddenCalls++
		return false, nil
	}
	if !found && (!r.native || localCLITool(r.current.Name)) {
		failure := &cliEventError{line: r.lineNumber, reason: "undeclared_upstream_tool", cause: errUnsafeTools}
		failure.toolKind, failure.toolInHistory = s.request.undeclaredTool(r.current.Name, r.aliases)
		return false, failure
	}
	if !r.native {
		r.visibleCalls++
	}
	if r.current.ID == "" {
		return false, r.unsafeToolError("missing_upstream_tool_id")
	}
	if r.seenIDs[r.current.ID] {
		return false, r.protocolError("duplicate_tool_id")
	}
	if !r.native && len(r.seenIDs) >= runtime.MaxBridgeToolsPerRound {
		return false, &runtime.RuntimeError{Kind: runtime.KindClaude, Operation: "messages", Code: runtime.ErrorCapability, StatusCode: 400, Message: "capability_rejected: tool_round_limit"}
	}
	r.seenIDs[r.current.ID] = true
	r.blockUpstreamID = r.current.ID
	upstreamID := r.current.ID
	if !r.native {
		r.current.ID = "toolu_aisw_" + idgen.New()
	}
	r.publicIDs[upstreamID] = r.current.ID
	if r.stopped != "" {
		r.publicIDs[upstreamID] = "" // reviewed upstream, hidden by the stop sequence / 上游已检查，但被停止序列隐藏
	}
	if !r.native {
		var obj map[string]json.RawMessage
		_ = json.Unmarshal(event.raw, &obj)
		obj["content_block"], _ = json.Marshal(r.current)
		event.raw, _ = json.Marshal(obj)
	}
	return true, nil
}

func (r *cliEventReader) blockDelta(event *cliStreamEvent) (bool, error) {
	if !r.active || !r.blockActive || event.Index != r.index {
		return false, r.protocolError("unexpected_block_delta")
	}
	if r.hiddenBlock {
		if event.Delta.Type != "input_json_delta" {
			return false, r.protocolError("unsupported_block_delta")
		}
		r.argumentBytes += len(event.Delta.PartialJSON)
		if r.argumentBytes > maxEventBytes {
			return false, errCapacity
		}
		return false, nil
	}
	// A native round forwards every delta as the Messages API
	// would; only a bridged round, which rebuilds the content
	// itself, limits them to what it understands.
	// 原生回合像 Messages API 一样转发所有增量；只有自行重建内容的桥接回合限定为它能理解的增量。
	current := r.current
	if (current.Type == "tool_use" || (r.native && current.Type == "server_tool_use")) && event.Delta.Type == "input_json_delta" {
		r.argumentBytes += len(event.Delta.PartialJSON)
		if r.argumentBytes > maxEventBytes {
			return false, errCapacity
		}
		if !r.native {
			r.arguments = append(r.arguments, event.Delta.PartialJSON...)
		}
	} else if !r.native && !(current.Type == "text" && event.Delta.Type == "text_delta") && !(current.Type == "thinking" && (event.Delta.Type == "thinking_delta" || event.Delta.Type == "signature_delta")) {
		return false, r.protocolError("unsupported_block_delta")
	}
	return true, nil
}

func (r *cliEventReader) blockStop(event *cliStreamEvent) (bool, error) {
	if !r.active || !r.blockActive || event.Index != r.index {
		return false, r.protocolError("unexpected_block_stop")
	}
	if r.hiddenBlock {
		r.hiddenBlock, r.blockActive = false, false
		r.index++
		return false, nil
	}
	if r.current.Type == "tool_use" && r.stopped == "" && !r.native {
		if err := r.registerCall(); err != nil {
			return false, err
		}
	}
	r.blockActive = false
	r.index++
	return true, nil
}

// registerCall adds the finished bridge tool call to the session's pending
// mailboxes, where its MCP callback will find it.
// registerCall 把已完成的桥接工具调用登记到会话的待决邮箱，供其 MCP 回调匹配。
func (r *cliEventReader) registerCall() error {
	s := r.s
	current := &r.current
	if len(r.arguments) != 0 {
		current.Input = r.arguments
	}
	var input map[string]any
	if json.Unmarshal(current.Input, &input) != nil || input == nil {
		return r.protocolError("invalid_tool_input")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending[current.ID] != nil {
		return r.protocolError("duplicate_pending_tool")
	}
	next := &pendingTool{block: *current, upstreamID: r.blockUpstreamID, result: make(chan toolResult, 1)}
	for _, pending := range s.pending {
		if pending.block.Name == current.Name && s.pendingHash(pending) == s.pendingHash(next) {
			if pending.upstreamID == r.blockUpstreamID || (pending.claimedWithoutID && !pending.delivered) {
				return r.protocolError("ambiguous_tool_call")
			}
			next.ambiguous, pending.ambiguous = true, true
		}
	}
	s.pending[current.ID] = next
	s.signalLocked()
	return nil
}

func (r *cliEventReader) messageDelta(event *cliStreamEvent) (bool, error) {
	s := r.s
	if !r.active || r.blockActive {
		return false, r.protocolError("unexpected_message_delta")
	}
	var results json.RawMessage
	if !r.native {
		mapped, mappedResults, err := remapSafeguardDelta(event.raw, r.publicIDs)
		if err != nil {
			return false, r.protocolError("invalid_safeguard_results")
		}
		event.raw, results = mapped, mappedResults
		r.sampled.update(event.Usage)
		if r.stopped == "" && event.Delta.StopReason == "tool_use" && r.hiddenCalls > 0 && r.visibleCalls == 0 {
			// Only hidden calls: the CLI answers them and samples
			// again into the same public message.
			// 只有被隐藏的调用：CLI 答复后再次采样，接续同一条公开消息。
			s.noteUsage(usageCounts(r.sampled.current))
			r.sampled.hide()
			r.stopReason, r.continuing = "tool_use", true
			return false, nil
		}
		if merged := r.sampled.merged(); merged != nil {
			var obj map[string]json.RawMessage
			if json.Unmarshal(event.raw, &obj) == nil {
				obj["usage"] = merged
				event.raw, _ = json.Marshal(obj)
				event.Usage = merged
			}
			r.sampled.carry = nil
		}
	}
	if r.stopped != "" {
		// Whatever the CLI's own reason, the round ended at the sequence.
		// 无论 CLI 自己给出什么原因，回合都已在停止序列处结束。
		r.stopReason = "stop_sequence"
		return false, s.send(stopSequenceDelta(r.stopped, event.Usage, results), nil)
	}
	r.stopReason = event.Delta.StopReason
	switch r.stopReason {
	case "end_turn":
		if r.usage.hold(event.raw, event.Usage) {
			return false, nil
		}
	case "tool_use", "max_tokens", "stop_sequence", "refusal", "model_context_window_exceeded":
	case "pause_turn", "compaction":
		if !r.native {
			return false, r.protocolError("unsupported_stop_reason")
		}
	default:
		// A native round ends at a stop reason it does not know
		// like any other terminal reason: forwarded, then the CLI stops.
		// 原生回合遇到不认识的停止原因时，与其他终止原因一样结束：转发后停止 CLI。
		if !r.native || r.stopReason == "" {
			return false, r.protocolError("unsupported_stop_reason")
		}
	}
	return true, nil
}

func (r *cliEventReader) messageStop(event *cliStreamEvent) (bool, error) {
	if !r.active || r.blockActive || r.stopReason == "" {
		return false, r.protocolError("unexpected_message_stop")
	}
	if !r.native && !r.continuing {
		r.s.noteUsage(usageCounts(r.sampled.current))
	}
	if r.stopped != "" {
		r.terminal = append(json.RawMessage(nil), event.raw...)
		return false, errStopSequence
	}
	r.active = false
	// Tool IDs need only be unique within a round.
	// 工具 ID 只需在回合内唯一。
	clear(r.seenIDs)
	clear(r.publicIDs)
	if r.continuing {
		return false, nil
	}
	if r.stopReason == "tool_use" && r.native {
		r.terminal = append(json.RawMessage(nil), event.raw...)
		return false, errTerminalStop
	}
	if r.stopReason != "tool_use" {
		r.final = append(json.RawMessage(nil), event.raw...)
		if r.stopReason != "end_turn" {
			r.terminal = r.final
			return false, errTerminalStop
		}
		return false, nil
	}
	return true, nil
}

func (r *cliEventReader) streamError(event *cliStreamEvent) error {
	s := r.s
	if r.native {
		var frame struct {
			Error struct{ Type, Message string } `json:"error"`
		}
		if json.Unmarshal(event.raw, &frame) != nil {
			return r.protocolError("invalid_stream_event")
		}
		status := runtime.UpstreamErrorStatus(frame.Error.Type)
		if status == 400 || status == 413 {
			if precise := classifyRejection(s.request, status, frame.Error.Message); precise != nil {
				return precise
			}
		}
		if failure := nativeStatusError(status, s.request.Model); failure != nil {
			return s.terminalAPIError(failure, r.quota, "stream_error")
		}
	}
	return r.protocolError("unsupported_stream_event")
}

// publish forwards an accepted stream event: hidden thinking and everything
// after a stop sequence are withheld, text passes the stop matcher, and
// content indices are renumbered to stay contiguous.
// publish 转发已接受的流事件：不公开的思考与停止序列之后的内容被扣下，文本经过停止序列匹配，
// 内容索引重新编号以保持连续。
func (r *cliEventReader) publish(event *cliStreamEvent) error {
	s := r.s
	switch event.Type {
	case "content_block_start", "content_block_delta", "content_block_stop":
		// Hidden thinking is skipped; public content indices stay contiguous.
		// 不公开的思考被跳过，对外内容索引保持连续。
		if r.current.isThinking() && !r.showThinking {
			return nil
		}
		// Nothing after a stop sequence reaches the client.
		// 停止序列之后的内容都不到达客户端。
		if r.stopped != "" {
			return nil
		}
		if r.current.Type == "text" && len(r.matcher.sequences) > 0 {
			switch event.Type {
			case "content_block_delta":
				emit, matched := r.matcher.feed(event.Delta.Text)
				if emit != "" {
					if err := s.send(textDeltaEvent(r.publicIndex, emit), nil); err != nil {
						return err
					}
				}
				if matched != "" {
					r.stopped = matched
					if err := s.send(blockStopEvent(r.publicIndex), nil); err != nil {
						return err
					}
					r.publicIndex++
				}
				return nil
			case "content_block_stop":
				if rest := r.matcher.flush(); rest != "" {
					if err := s.send(textDeltaEvent(r.publicIndex, rest), nil); err != nil {
						return err
					}
				}
			}
		}
		if event.Index != r.publicIndex {
			var obj map[string]json.RawMessage
			_ = json.Unmarshal(event.raw, &obj)
			obj["index"], _ = json.Marshal(r.publicIndex)
			event.raw, _ = json.Marshal(obj)
		}
		if event.Type == "content_block_stop" {
			r.publicIndex++
		}
	}
	return s.send(event.raw, nil)
}
