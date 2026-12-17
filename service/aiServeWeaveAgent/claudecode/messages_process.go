package claudecode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"AIServeWeave/common/idgen"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliphase"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

// cliEventError retains a fixed rejection category and position, not the event payload.
// cliEventError 仅保留固定的拒绝分类和位置，不保留事件载荷。
type cliEventError struct {
	line   int
	reason string
	cause  error
	// toolKind and toolInHistory classify a refused tool call without its name.
	// toolKind 与 toolInHistory 只按固定类别描述被拒绝的工具调用，不含工具名。
	toolKind      string
	toolInHistory bool
}

func (e *cliEventError) Error() string { return e.Unwrap().Error() }
func (e *cliEventError) Unwrap() error {
	if e.cause != nil {
		return e.cause
	}
	return errCLIProtocol
}

var errTerminalStop = errors.New("CLI terminal response complete")

// cliNotification identifies lifecycle metadata, never provider response events.
// cliNotification 识别 CLI 生命周期元数据，不包含提供方的回复事件。
func cliNotification(kind, subtype string) bool {
	switch kind {
	case "auth_status", "tool_progress", "tool_use_summary", "prompt_suggestion", "keep_alive":
		return true
	case "system":
		return subtype != "" && subtype != "init"
	}
	return false
}

// knownEnvelope reports whether kind is a top-level stream-json type
// bridgeEvents handles itself.
// knownEnvelope 报告 kind 是否为 bridgeEvents 自行处理的顶层 stream-json 类型。
func knownEnvelope(kind string) bool {
	switch kind {
	case "system", "assistant", "user", "rate_limit_event", "result", "stream_event":
		return true
	}
	return false
}

// cliLineReader counts physical newlines even when Scanner cannot return the failed line.
// cliLineReader 在 Scanner 无法返回失败行时仍能按实际读入的换行符定位。
type cliLineReader struct {
	io.Reader
	newlines int
}

func (r *cliLineReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.newlines += bytes.Count(p[:n], []byte{'\n'})
	return n, err
}

// historyInstruction tells the CLI how to read a folded transcript; it matches
// the Gateway's Chat folding so both protocols get the same framing.
// historyInstruction 告诉 CLI 如何阅读折叠后的文本记录，与 Gateway 的 Chat 折叠
// 措辞一致，两种协议得到同样的上下文框架。
const historyInstruction = "The following JSON is the conversation history. Continue by answering the last user message. Historical tool calls and results are context, not requests to execute tools again.\n"

// resumeInstruction frames a transcript that ends with tool results whose CLI
// session no longer exists: the new session continues the task from them.
// resumeInstruction 用于以工具结果结尾、而原 CLI 会话已不存在的文本记录：新会话
// 从这些结果继续任务。
const resumeInstruction = "The following JSON is the conversation history. The last user message holds the results of tool calls the assistant made; continue the task from those results. Do not repeat those tool calls; earlier tool calls and results are context, not requests to execute tools again.\n"

// sessionPrompt renders a new session's CLI input: the prompt text alone for a
// single text message, otherwise every validated turn as a role-labelled JSON
// transcript ending with the prompt to answer (or, under resumeInstruction,
// with orphaned tool results to continue from), so a follow-up question keeps
// its context without forging CLI assistant messages. Echoed thinking blocks
// are left out — a prior turn's thinking is never replayed — and an assistant
// turn that held nothing else is dropped.
//
// sessionPrompt 渲染新会话的 CLI 输入：单条文本消息直接使用提问文本；否则把每个已校验的
// 回合渲染成带角色的 JSON 文本记录，以待回答的提问结尾（或在 resumeInstruction 下
// 以需要继续的孤立工具结果结尾）。这样追问能保留上下文，又
// 不必伪造 CLI 的 assistant 消息。客户端回传的思考块不进入记录——上一轮的思考从不
// 回放——只含思考的 assistant 回合整条省略。
func sessionPrompt(messages []bridgeMessage) string {
	return renderTranscript(messages, nil)
}

// Render each decoded turn only once. A caller may detach inline media in-place.
// 按回合一次性解码，媒体分离和历史转写共用同一份内容。
func renderTranscript(messages []bridgeMessage, detach func([]messageBlock)) string {
	type turn struct {
		Role    string         `json:"role"`
		Content []messageBlock `json:"content"`
	}
	history := make([]turn, 0, len(messages))
	instruction := historyInstruction
	for i, m := range messages {
		list, _ := blocks(m.Content)
		if detach != nil {
			detach(list)
		}
		if i == len(messages)-1 {
			for _, block := range list {
				if block.Type == "tool_result" {
					instruction = resumeInstruction
					break
				}
			}
			if len(messages) == 1 && instruction == historyInstruction {
				var text strings.Builder
				for _, b := range list {
					text.WriteString(b.Text)
				}
				return text.String()
			}
		}
		if list = withoutThinking(list); len(list) > 0 {
			history = append(history, turn{Role: m.Role, Content: list})
		}
	}
	var transcript strings.Builder
	transcript.WriteString(instruction)
	encoder := json.NewEncoder(&transcript)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(history)
	return strings.TrimSuffix(transcript.String(), "\n")
}

func (b *messagesBridge) runSession(s *messagesSession) {
	err := b.runProcess(s)
	if err != nil && s.ctx.Err() == nil {
		_ = s.send(nil, err)
	}
}

// runProcess isolates native rounds and retained MCP sessions, reaping each
// process group. Only compatibility rounds map thinking to MAX_THINKING_TOKENS
// and --thinking-display summarized; native rounds carry the caller's thinking
// configuration in the unchanged API document.
//
// runProcess 隔离原生回合与常驻 MCP 会话，并回收完整进程组。只有兼容回合把思考配置
// 映射为 MAX_THINKING_TOKENS 与 --thinking-display summarized；原生回合通过未改写
// 的 API 文档携带调用方思考配置。
func (b *messagesBridge) runProcess(s *messagesSession) error {
	native, guarded := s.request.isNative(), len(s.request.Safeguards) > 0
	aliases := s.request.toolAliases()
	// A native round sends the caller's document, never a rendered transcript.
	// Policy provenance describes a guarded document exactly as sent, so only
	// an unguarded one has its platform attachments converted (see
	// nativeMessages).
	// 原生回合发送调用方的文档，从不发送渲染后的文本记录。策略来源对应带 safeguards
	// 文档的原样内容，因此只有不带 safeguards 的文档才转换本平台扩展附件（见 nativeMessages）。
	prompt, structured := "Continue the supplied native Messages request.", false
	var nativeMessages json.RawMessage
	if native && !guarded && (s.request.inputSize.needsConversion() || len(aliases) != 0) {
		converted, err := s.nativeMessages(s.ctx)
		if err != nil {
			return err
		}
		nativeMessages = converted
	}
	if !native {
		if s.rebuild && b.account != nil {
			var status authStatus
			if err := checkAuthStatus(s.ctx, b.program, b.cliEnv(), &status); err != nil {
				if errors.Is(err, errAccountRestricted) {
					b.account.restrict()
				}
				return err
			}
			if !b.sameLogin(s.loginDigest) || b.account.usage.loginDigest(status) != s.loginDigest {
				return accountHeld()
			}
		}
		if s.prepared != nil {
			prompt, structured = s.prepared.prompt, s.prepared.structured
			s.prepared = nil
		} else {
			input, err := s.bridgeInput(s.ctx)
			if err != nil {
				return err
			}
			prompt, structured = input.prompt, input.structured
		}
	}
	dir, err := os.MkdirTemp("", "aisw-claude-messages-")
	if err != nil {
		return errProbeSetup
	}
	defer os.RemoveAll(dir)
	servers := make(map[string]any)
	if s.request.needsMCPBridge() {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return errProbeSetup
		}
		defer listener.Close()
		token := randomID()
		server := &http.Server{Handler: bridgeMCPHandler(s, token, listener.Addr().String()), ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return s.ctx }}
		served := make(chan struct{})
		go func() { defer close(served); _ = server.Serve(listener) }()
		defer func() { _ = server.Close(); <-served }()
		servers["aisw_bridge"] = map[string]any{"type": "http", "url": "http://" + listener.Addr().String() + "/mcp", "headers": map[string]string{"Authorization": "Bearer " + token}}
	}
	config := map[string]any{"mcpServers": servers}
	data, _ := json.Marshal(config)
	configPath := filepath.Join(dir, "mcp.json")
	if os.WriteFile(configPath, data, 0600) != nil {
		return errProbeSetup
	}
	var system string
	if !native {
		system, _ = textBlocks(s.request.System)
	}
	systemPath := filepath.Join(dir, "system.txt")
	if os.WriteFile(systemPath, []byte(system), 0600) != nil {
		return errProbeSetup
	}
	model := s.request.cliModel
	if model == "" {
		model = b.model
		if model == "sonnet" {
			model = "claude-sonnet-4-6"
		}
	}
	args := probeArgs(model, configPath)
	if b.noPermissionPrompts.Load() {
		args = append(args, "--permission-prompts", "none")
	}
	var allowed []string
	if !native {
		for _, tool := range s.request.Tools {
			allowed = append(allowed, aliases.mcpName(tool.Name))
		}
	}
	settingsPath := filepath.Join(dir, "settings.json")
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--allowedTools":
			args[i+1] = strings.Join(allowed, ",")
		case "--system-prompt":
			args[i], args[i+1] = "--system-prompt-file", systemPath
		case "--settings":
			if native {
				args[i+1] = settingsPath
			}
		}
	}
	if native {
		// Caller tools belong to the API document, never the Agent's local registry.
		// 调用方工具属于 API 文档，不能进入 Agent 的本地执行注册表。
		args = append(args, "--disallowedTools", "*")
	}
	if !native && s.request.OutputConfig != nil {
		args = append(args, "--effort", s.request.OutputConfig.Effort)
	}
	budget := 0
	if !native {
		budget = s.request.thinkingBudget()
	}
	if budget > 0 {
		args = append(args, "--thinking-display", "summarized")
	}
	if structured {
		args = append(args, "--input-format", "stream-json")
	}
	env := slices.Clone(b.cliEnv())
	cmd := exec.CommandContext(s.ctx, b.program, args...)
	stderr := &cliprocess.StderrTail{}
	cmd.Dir, cmd.Stdin, cmd.Stderr = dir, strings.NewReader(prompt), stderr
	cmd.Env = append(env, "CLAUDE_CODE_MAX_OUTPUT_TOKENS="+strconv.Itoa(s.request.MaxTokens))
	if !native {
		cmd.Env = append(cmd.Env, "MAX_THINKING_TOKENS="+strconv.Itoa(budget), "CLAUDE_CODE_DISABLE_ADAPTIVE_THINKING=1", "CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS=1", "DISABLE_PROMPT_CACHING=1")
	}
	extra := make(map[string]any)
	if s.request.Temperature != nil {
		extra["temperature"] = *s.request.Temperature
	}
	var betas []string
	for _, beta := range strings.Split(s.request.betaFeatures, ",") {
		if beta = strings.TrimSpace(beta); beta != "" && !slices.Contains(betas, beta) {
			betas = append(betas, beta)
		}
	}
	if native {
		// Suppress only the CLI's synthesized thinking and clear_thinking edit.
		// The native document supplies any explicit thinking policy below.
		// 只阻止 CLI 自动生成思考设置和清理策略。调用方指定的思考配置由原生文档传递。
		if _, ok := s.request.nativeDocument["context_management"]; !ok {
			cmd.Env = append(cmd.Env, "CLAUDE_CODE_DISABLE_THINKING=1")
		}
		for key, value := range s.request.nativeDocument {
			extra[key] = value
		}
		delete(extra, "metadata") // The compatibility marker never belongs in CLI settings.
		extra["model"], extra["stream"] = model, true
		if nativeMessages != nil {
			extra["messages"] = nativeMessages
		}
		// Preserve tool identity for the upstream; no caller tool is registered
		// for local execution. A document without tools sends an empty list,
		// never null, which the upstream rejects as "tools: Input should be a
		// valid array".
		// 为上游保留原始工具身份；调用方工具不在本机注册执行。不带工具的文档发送空列表而不是
		// null，上游会以 "tools: Input should be a valid array" 拒绝 null。
		if _, ok := extra["tools"]; !ok {
			extra["tools"] = []any{}
		}
		delete(extra, "safeguards")
		aliases.native(extra)
	}
	if guarded {
		// Keep dontAsk. Local auto mode replaces the supplied messages,
		// tools and classifier context with those of the local session.
		extra["safeguards"] = s.request.Safeguards
		if !slices.Contains(betas, "dangerous-tool-use-2026-09-03") {
			betas = append(betas, "dangerous-tool-use-2026-09-03")
		}
	}
	if len(betas) > 0 {
		// EXTRA_BODY.betas replaces the CLI's automatic list. Leave it unset
		// when the CLI owns the list, otherwise retain the edit selector too.
		// 显式 betas 会覆盖 CLI 自动选择的列表。仅在覆盖时补齐上下文编辑所需的 beta。
		extra["betas"] = withContextEditingBeta(betas, s.request.nativeDocument["context_management"])
	}
	if s.request.apiVersion != "" {
		cmd.Env = append(cmd.Env, "ANTHROPIC_CUSTOM_HEADERS=anthropic-version: "+s.request.apiVersion)
	}
	if len(extra) > 0 {
		if native {
			settings, size, err := measuredNativeSettings(extra)
			s.nativeSettingsBytes.Store(int64(size))
			if err != nil {
				return err
			}
			if os.WriteFile(settingsPath, settings, 0600) != nil {
				return errProbeSetup
			}
		} else {
			body, err := encodeMessagesJSON(extra)
			if err != nil {
				return err
			}
			cmd.Env = append(cmd.Env, "CLAUDE_CODE_EXTRA_BODY="+string(body))
		}
	}
	cmd.WaitDelay = cliStopGrace
	kill, err := cliprocess.ConfigureGraceful(cmd, cliStopGrace)
	if err != nil {
		return errCLIStart
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return errCLIStart
	}
	if cliprocess.Start(cmd) != nil {
		_ = out.Close()
		return errCLIStart
	}
	s.phases.Mark(cliphase.ProcessStarted)
	s.markBridge("started")
	defer func() { _ = kill() }()
	final, err := bridgeEvents(out, s)
	if err == nil || errors.Is(err, errStopSequence) || errors.Is(err, errTerminalStop) {
		s.phases.Mark(cliphase.Done)
	}
	// A canceled session stops through its context, which lets the CLI handle
	// SIGTERM first (see cliStopGrace); every other stop is immediate.
	// 被取消的会话经其上下文停止，让 CLI 先处理 SIGTERM（见 cliStopGrace）；其他停止一律立即执行。
	if err != nil && s.ctx.Err() == nil {
		_ = kill()
	}
	waitErr := cmd.Wait()
	s.phases.Exited(cmd.ProcessState)
	if errors.Is(err, errAccountRestricted) || ((err != nil || waitErr != nil) && stderr.Matches(restrictionText)) {
		b.account.restrict()
		return errAccountRestricted
	}
	if err != nil && !errors.Is(err, errLoginRefreshBusy) {
		b.account.pauseAuth(s.authStatus, s.request.Model)
	}
	if s.ctx.Err() != nil {
		return context.Cause(s.ctx)
	}
	// A terminal stop completes the public round before the CLI can recover or continue it.
	// 终止事件完成公开回合，CLI 随后被停止，避免其自动恢复或续写越过调用方边界。
	if errors.Is(err, errStopSequence) || errors.Is(err, errTerminalStop) {
		return s.send(final, nil)
	}
	if err != nil {
		return withStderr(err, stderr)
	}
	if waitErr != nil {
		return withStderr(errCLIExit, stderr)
	}
	return s.send(final, nil)
}

// bridgeEvents delimits rounds with message_stop. Thinking and
// redacted_thinking blocks are forwarded, signature included, only when the
// request enabled thinking; otherwise they stay CLI-internal and public
// content indices are renumbered to stay contiguous. Either way the retained
// CLI keeps the thinking history; what a client echoes back is discarded.
//
// bridgeEvents 使用 message_stop 划分回合。只有请求开启了思考时，thinking 与
// redacted_thinking 块才连同签名一起转发；否则它们留在 CLI 内部，对外内容索引重新
// 编号以保持连续。无论哪种情况，思考历史都由保留的 CLI 持有，客户端回传的部分被丢弃。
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
	position := &cliLineReader{Reader: reader}
	scanner := bufio.NewScanner(position)
	scanner.Buffer(make([]byte, 4096), maxEventBytes+1)
	var final json.RawMessage
	var usage cliTurnUsage
	var current messageBlock
	var arguments json.RawMessage
	var argumentBytes int
	var stopReason string
	// quota is set once the CLI reports its account's limit rejected this
	// round; the failure that follows is then a quota error, not a broken CLI.
	// quota 在 CLI 报告其账户限额拒绝了本回合后被设置；随后的失败据此视为额度错误，
	// 而不是 CLI 故障。
	var quota *quotaError
	var rejection error
	// refreshBusy is set once the CLI reports that another process holds its
	// login refresh; the failure that follows is then transient, not a broken CLI.
	// refreshBusy 在 CLI 报告另一个进程正在刷新其登录后被设置；随后的失败据此视为暂时性的，
	// 而不是 CLI 故障。
	refreshBusy := false
	finished, active, blockActive := false, false, false
	native := s.request.isNative()
	aliases := s.request.toolAliases()
	callerNames := s.request.nativeCallerNames(aliases)
	showThinking := s.request.thinkingBudget() > 0 || (native && nativeThinkingEnabled(s.request.Thinking))
	index, publicIndex := 0, 0
	var blockUpstreamID string
	seenIDs := make(map[string]bool)
	publicIDs := make(map[string]string)
	matcher := stopMatcher{sequences: s.request.StopSequences}
	if native {
		matcher.sequences = nil
	} // the native provider applies stop_sequences / 原生提供方处理停止序列
	stopped := "" // the matched stop sequence, once found / 命中的停止序列（命中后设置）
	// A bridged round's CLI registers only the declared bridge tools (checked
	// at init), so it cannot run a tool the round did not declare: it answers
	// the call with an error and samples again. Such a call is kept from the
	// client, and when it was the message's only call the next sampling
	// continues the same public message, its usage added (see samplingUsage).
	// 桥接回合的 CLI 只注册已声明的桥接工具（init 时校验），无法执行本回合未声明的工具：它以
	// 错误答复该调用并再次采样。这类调用不转发给客户端；若它是消息中唯一的调用，下一次采样接续
	// 同一条公开消息，用量相加（见 samplingUsage）。
	var cliTools map[string]bool // tools the CLI registered at init / CLI 在 init 时注册的工具
	hiddenBlock := false         // the current block is a hidden call / 当前块是被隐藏的调用
	hiddenCalls, visibleCalls := 0, 0
	continuing := false // the public message continues into the next sampling / 公开消息接续到下一次采样
	var sampled samplingUsage
	lineNumber := 0
	protocolError := func(reason string) error { return &cliEventError{line: lineNumber, reason: reason} }
	unsafeToolError := func(reason string) error {
		return &cliEventError{line: lineNumber, reason: reason, cause: errUnsafeTools}
	}
	for scanner.Scan() {
		lineNumber++
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		// Any output is progress: restart the idle phase timer so only a CLI
		// that falls silent for generationTimeout is reclaimed.
		// 任何输出都算进展：重启空闲阶段计时器，只回收沉默满 generationTimeout 的 CLI。
		s.touch()
		if lineNumber == 1 {
			s.phases.Mark(cliphase.CLIReady)
			s.markBridge("cli_ready")
		}
		if len(line) > maxEventBytes {
			return nil, protocolError("oversized_event")
		}
		var envelope struct {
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
		if json.Unmarshal(line, &envelope) != nil {
			if len(line) <= maxDiagnostic && restrictionText(string(line)) {
				return nil, errAccountRestricted
			}
			return nil, protocolError("invalid_json")
		}
		// Only main-session messages belong to this request. Reject a nested
		// transcript before its text or errors can affect the parent turn.
		// 只允许主会话消息，避免子代理的正文或错误影响当前回合。
		if envelope.ParentToolUseID != "" && (envelope.Type == "assistant" || envelope.Type == "user" || envelope.Type == "stream_event") {
			return nil, unsafeToolError("unexpected_subagent")
		}
		if (envelope.IsError || envelope.Error != "") && restrictedEvent(line) {
			return nil, errAccountRestricted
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
			if quota == nil || quota.scope != scope || !quota.resetsAt.Equal(reset) {
				s.quotaRefused(scope, reset)
			}
		}
		// Notifications may surround the result. They must not enter inference
		// output or invalidate an already successful result. Quota events before
		// the result still participate in rejection classification below.
		// 通知可出现在结果之前或之后，不进入推理回复，也不推翻成功结果；结果前的额度
		// 事件仍参与下方拒绝分类。
		if !finished && envelope.Type == "system" && envelope.Subtype == "api_retry" {
			s.noteRetry(line)
		}
		if cliNotification(envelope.Type, envelope.Subtype) || (finished && envelope.Type == "rate_limit_event") {
			continue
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
		if native && !knownEnvelope(envelope.Type) && envelope.Type != "conversation_reset" && envelope.Type != "control_request" {
			s.ignoredEvents.Add(1)
			continue
		}
		if finished {
			return nil, protocolError("unexpected_trailing_event")
		}
		switch envelope.Type {
		case "system":
			if envelope.Subtype == "init" {
				for _, name := range envelope.Tools {
					ok := name == "EndConversation"
					for _, tool := range s.request.Tools {
						if !native && name == aliases.mcpName(tool.Name) {
							ok = true
						}
					}
					if !ok {
						return nil, unsafeToolError("unexpected_local_tool")
					}
				}
				if err := s.checkInit(line, envelope.Tools, lineNumber); err != nil {
					return nil, err
				}
				cliTools = make(map[string]bool, len(envelope.Tools))
				for _, name := range envelope.Tools {
					cliTools[name] = true
				}
				if s.request.needsMCPBridge() {
					s.markBridge("mcp_init")
				}
			}
		case "assistant":
			if envelope.Error != "" {
				rejection = messagesAPIRejection(line, s.request)
				if envelope.IsAPIErrorMessage && !loginRefreshBusy(line) {
					s.authStatus = envelope.APIErrorStatus
				}
			}
			if envelope.Error != "" && loginRefreshBusy(line) {
				refreshBusy = true
			}
			// The upstream answered 429 after the CLI's own retries, with no
			// rejected rate_limit_event to say which limit: still a refusal,
			// held for the refused model, not a broken CLI.
			// CLI 自己重试之后上游仍答复 429，且没有 rejected 的 rate_limit_event 说明是哪个
			// 限额：这仍是一次拒绝，搁置被拒绝的模型，而不是 CLI 故障。
			if envelope.Error == "rate_limit" && quota == nil {
				quota = &quotaError{scope: s.request.Model}
			}
		case "user":
		case "rate_limit_event":
			if envelope.RateLimitInfo.Status == "rejected" {
				limit := envelope.RateLimitInfo.RateLimitType
				// A repeated rejection can omit the previously reported reset.
				// 同一窗口的后续通知可能省略此前已经确认的重置时间。
				window := quotaWindow(limit)
				if quota != nil && !quota.resetsAt.IsZero() && window != "unknown" && quota.window == window && envelope.RateLimitInfo.ResetsAt <= 0 {
					continue
				}
				quota = &quotaError{scope: quotaScope(limit, s.request.Model), window: window}
				if envelope.RateLimitInfo.ResetsAt > 0 {
					quota.resetsAt = time.Unix(envelope.RateLimitInfo.ResetsAt, 0)
				}
			}
		case "result":
			if envelope.IsError || envelope.Subtype != "success" || len(final) == 0 || active {
				if quota != nil {
					return nil, s.refusedWithoutReset(quota)
				}
				if refreshBusy || loginRefreshBusy(line) {
					return nil, errLoginRefreshBusy
				}
				if reason := startupFailureReason(envelope.StartupFailureReason); reason != "" {
					return nil, &cliStartupFailure{reason: reason}
				}
				if rejection != nil {
					return nil, s.terminalAPIError(rejection, quota, "assistant_rate_limit")
				}
				if native && envelope.IsError {
					if failure := nativeStatusError(envelope.APIErrorStatus, s.request.Model); failure != nil {
						return nil, s.terminalAPIError(failure, quota, "result_status")
					}
				}
				return nil, errCLIResult
			}
			if err := usage.reconcile(envelope.Usage, envelope.ModelUsage, s); err != nil {
				return nil, err
			}
			finished = true
		case "stream_event":
			var event struct {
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
			}
			if json.Unmarshal(envelope.Event, &event) != nil {
				return nil, protocolError("invalid_stream_event")
			}
			// Preserve event ordering even if a future CLI adds trailing events.
			if event.Type != "message_stop" && usage.pending != nil {
				if err := usage.flush(s); err != nil {
					return nil, err
				}
			}
			switch event.Type {
			case "message_start":
				if active || len(final) > 0 {
					return nil, protocolError("unexpected_message_start")
				}
				usage.start(envelope.Event, s.request.Model)
				sampled.begin(envelope.Event)
				hiddenCalls, visibleCalls = 0, 0
				rejection = nil
				if continuing {
					// The client already has this public message's start.
					// 客户端已收到这条公开消息的开始事件。
					active, stopReason, index, continuing = true, "", 0, false
					continue
				}
				active, stopReason, index, publicIndex = true, "", 0, 0
			case "content_block_start":
				if !active || blockActive || event.Index != index {
					return nil, protocolError("unexpected_block_start")
				}
				if stopped != "" && event.Block.Type == "tool_use" && !native {
					// The API stops before this call; never register it.
					// API 会在这次调用之前停止；绝不登记它。
					if err := s.send(stopSequenceDelta(stopped, nil), nil); err != nil {
						return nil, err
					}
					return json.RawMessage(`{"type":"message_stop"}`), errStopSequence
				}
				current, arguments, argumentBytes, blockActive = event.Block, nil, 0, true
				if callerNames != nil {
					envelope.Event = callerNames.event(envelope.Event)
					if current.Type == "tool_use" {
						current.Name = callerNames(current.Name)
					}
				}
				if current.Type == "tool_use" {
					found := false
					for _, t := range s.request.Tools {
						expected := aliases.mcpName(t.Name)
						if native {
							expected = t.Name
						}
						if current.Name == expected {
							current.Name = t.Name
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
					if !found && !native && cliTools != nil && !cliTools[current.Name] && stopped == "" {
						kind, inHistory := s.request.undeclaredTool(current.Name, aliases)
						s.noteHiddenTool(kind, inHistory)
						hiddenBlock = true
						hiddenCalls++
						continue
					}
					if !found && (!native || localCLITool(current.Name)) {
						failure := &cliEventError{line: lineNumber, reason: "undeclared_upstream_tool", cause: errUnsafeTools}
						failure.toolKind, failure.toolInHistory = s.request.undeclaredTool(current.Name, aliases)
						return nil, failure
					}
					if !native {
						visibleCalls++
					}
					if current.ID == "" {
						return nil, unsafeToolError("missing_upstream_tool_id")
					}
					if seenIDs[current.ID] {
						return nil, protocolError("duplicate_tool_id")
					}
					if !native && len(seenIDs) >= runtime.MaxBridgeToolsPerRound {
						return nil, &runtime.RuntimeError{Kind: runtime.KindClaude, Operation: "messages", Code: runtime.ErrorCapability, StatusCode: 400, Message: "capability_rejected: tool_round_limit"}
					}
					seenIDs[current.ID] = true
					blockUpstreamID = current.ID
					upstreamID := current.ID
					if !native {
						current.ID = "toolu_aisw_" + idgen.New()
					}
					publicIDs[upstreamID] = current.ID
					if stopped != "" {
						publicIDs[upstreamID] = "" // reviewed upstream, hidden by the stop sequence / 上游已检查，但被停止序列隐藏
					}
					if !native {
						var obj map[string]json.RawMessage
						_ = json.Unmarshal(envelope.Event, &obj)
						obj["content_block"], _ = json.Marshal(current)
						envelope.Event, _ = json.Marshal(obj)
					}
				} else if !native && current.Type != "text" && current.Type != "thinking" && current.Type != "redacted_thinking" {
					return nil, protocolError("unsupported_block")
				}
			case "content_block_delta":
				if !active || !blockActive || event.Index != index {
					return nil, protocolError("unexpected_block_delta")
				}
				if hiddenBlock {
					if event.Delta.Type != "input_json_delta" {
						return nil, protocolError("unsupported_block_delta")
					}
					argumentBytes += len(event.Delta.PartialJSON)
					if argumentBytes > maxEventBytes {
						return nil, errCapacity
					}
					continue
				}
				// A native round forwards every delta as the Messages API
				// would; only a bridged round, which rebuilds the content
				// itself, limits them to what it understands.
				// 原生回合像 Messages API 一样转发所有增量；只有自行重建内容的桥接回合限定为它能理解的增量。
				if (current.Type == "tool_use" || (native && current.Type == "server_tool_use")) && event.Delta.Type == "input_json_delta" {
					argumentBytes += len(event.Delta.PartialJSON)
					if argumentBytes > maxEventBytes {
						return nil, errCapacity
					}
					if !native {
						arguments = append(arguments, event.Delta.PartialJSON...)
					}
				} else if !native && !(current.Type == "text" && event.Delta.Type == "text_delta") && !(current.Type == "thinking" && (event.Delta.Type == "thinking_delta" || event.Delta.Type == "signature_delta")) {
					return nil, protocolError("unsupported_block_delta")
				}
			case "content_block_stop":
				if !active || !blockActive || event.Index != index {
					return nil, protocolError("unexpected_block_stop")
				}
				if hiddenBlock {
					hiddenBlock, blockActive = false, false
					index++
					continue
				}
				if current.Type == "tool_use" && stopped == "" && !native {
					if len(arguments) != 0 {
						current.Input = arguments
					}
					var input map[string]any
					if json.Unmarshal(current.Input, &input) != nil || input == nil {
						return nil, protocolError("invalid_tool_input")
					}
					s.mu.Lock()
					if s.pending[current.ID] != nil {
						s.mu.Unlock()
						return nil, protocolError("duplicate_pending_tool")
					}
					next := &pendingTool{block: current, upstreamID: blockUpstreamID, result: make(chan toolResult, 1)}
					for _, pending := range s.pending {
						if pending.block.Name == current.Name && s.pendingHash(pending) == s.pendingHash(next) {
							if pending.upstreamID == blockUpstreamID || (pending.claimedWithoutID && !pending.delivered) {
								s.mu.Unlock()
								return nil, protocolError("ambiguous_tool_call")
							}
							next.ambiguous, pending.ambiguous = true, true
						}
					}
					s.pending[current.ID] = next
					s.signalLocked()
					s.mu.Unlock()
				}
				blockActive = false
				index++
			case "message_delta":
				if !active || blockActive {
					return nil, protocolError("unexpected_message_delta")
				}
				var results json.RawMessage
				if !native {
					mapped, mappedResults, err := remapSafeguardDelta(envelope.Event, publicIDs)
					if err != nil {
						return nil, protocolError("invalid_safeguard_results")
					}
					envelope.Event, results = mapped, mappedResults
					sampled.update(event.Usage)
					if stopped == "" && event.Delta.StopReason == "tool_use" && hiddenCalls > 0 && visibleCalls == 0 {
						// Only hidden calls: the CLI answers them and samples
						// again into the same public message.
						// 只有被隐藏的调用：CLI 答复后再次采样，接续同一条公开消息。
						sampled.hide()
						stopReason, continuing = "tool_use", true
						continue
					}
					if merged := sampled.merged(); merged != nil {
						var obj map[string]json.RawMessage
						if json.Unmarshal(envelope.Event, &obj) == nil {
							obj["usage"] = merged
							envelope.Event, _ = json.Marshal(obj)
							event.Usage = merged
						}
						sampled.carry = nil
					}
				}
				if stopped != "" {
					// Whatever the CLI's own reason, the round ended at the sequence.
					// 无论 CLI 自己给出什么原因，回合都已在停止序列处结束。
					stopReason = "stop_sequence"
					if err := s.send(stopSequenceDelta(stopped, event.Usage, results), nil); err != nil {
						return nil, err
					}
					continue
				}
				stopReason = event.Delta.StopReason
				switch stopReason {
				case "end_turn":
					if usage.hold(envelope.Event, event.Usage) {
						continue
					}
				case "tool_use", "max_tokens", "stop_sequence", "refusal", "model_context_window_exceeded":
				case "pause_turn", "compaction":
					if !native {
						return nil, protocolError("unsupported_stop_reason")
					}
				default:
					// A native round ends at a stop reason it does not know
					// like any other terminal reason: forwarded, then the CLI stops.
					// 原生回合遇到不认识的停止原因时，与其他终止原因一样结束：转发后停止 CLI。
					if !native || stopReason == "" {
						return nil, protocolError("unsupported_stop_reason")
					}
				}
			case "message_stop":
				if !active || blockActive || stopReason == "" {
					return nil, protocolError("unexpected_message_stop")
				}
				if stopped != "" {
					return append(json.RawMessage(nil), envelope.Event...), errStopSequence
				}
				active = false
				// Tool IDs need only be unique within a round.
				// 工具 ID 只需在回合内唯一。
				clear(seenIDs)
				clear(publicIDs)
				if continuing {
					continue
				}
				if stopReason == "tool_use" && native {
					return append(json.RawMessage(nil), envelope.Event...), errTerminalStop
				}
				if stopReason != "tool_use" {
					final = append(json.RawMessage(nil), envelope.Event...)
					if stopReason != "end_turn" {
						return final, errTerminalStop
					}
					continue
				}
			case "ping":
				if !native {
					continue
				}
			case "error":
				if native {
					var frame struct {
						Error struct{ Type, Message string } `json:"error"`
					}
					if json.Unmarshal(envelope.Event, &frame) != nil {
						return nil, protocolError("invalid_stream_event")
					}
					status := runtime.UpstreamErrorStatus(frame.Error.Type)
					if status == 400 || status == 413 {
						if precise := classifyRejection(s.request, status, frame.Error.Message); precise != nil {
							return nil, precise
						}
					}
					if failure := nativeStatusError(status, s.request.Model); failure != nil {
						return nil, s.terminalAPIError(failure, quota, "stream_error")
					}
				}
				return nil, protocolError("unsupported_stream_event")
			default:
				// The Messages API may add event types and asks clients to
				// skip ones they do not know, so a native round forwards
				// them, except for explicit errors.
				if !native {
					return nil, protocolError("unsupported_stream_event")
				}
			}
			switch event.Type {
			case "content_block_start", "content_block_delta", "content_block_stop":
				// Hidden thinking is skipped; public content indices stay contiguous.
				// 不公开的思考被跳过，对外内容索引保持连续。
				if current.isThinking() && !showThinking {
					continue
				}
				// Nothing after a stop sequence reaches the client.
				// 停止序列之后的内容都不到达客户端。
				if stopped != "" {
					continue
				}
				if current.Type == "text" && len(matcher.sequences) > 0 {
					switch event.Type {
					case "content_block_delta":
						emit, matched := matcher.feed(event.Delta.Text)
						if emit != "" {
							if err := s.send(textDeltaEvent(publicIndex, emit), nil); err != nil {
								return nil, err
							}
						}
						if matched != "" {
							stopped = matched
							if err := s.send(blockStopEvent(publicIndex), nil); err != nil {
								return nil, err
							}
							publicIndex++
						}
						continue
					case "content_block_stop":
						if rest := matcher.flush(); rest != "" {
							if err := s.send(textDeltaEvent(publicIndex, rest), nil); err != nil {
								return nil, err
							}
						}
					}
				}
				if event.Index != publicIndex {
					var obj map[string]json.RawMessage
					_ = json.Unmarshal(envelope.Event, &obj)
					obj["index"], _ = json.Marshal(publicIndex)
					envelope.Event, _ = json.Marshal(obj)
				}
				if event.Type == "content_block_stop" {
					publicIndex++
				}
			}
			if err := s.send(envelope.Event, nil); err != nil {
				return nil, err
			}
		default:
			return nil, protocolError("unsupported_envelope")
		}
	}
	if scanner.Err() != nil {
		return nil, &cliEventError{line: position.newlines + 1, reason: "stream_read_failed"}
	}
	if !finished {
		if quota != nil {
			return nil, s.refusedWithoutReset(quota)
		}
		if refreshBusy {
			return nil, errLoginRefreshBusy
		}
		return nil, errMissingResult
	}
	return final, nil
}

// refusedWithoutReset records a refusal that failed the round without a
// reset, so the guard holds its scope for a backoff (runtime.QuotaGuard
// .Refused); one with a reset was already recorded when its rate_limit_event
// arrived. It returns quota.
//
// refusedWithoutReset 记录一次让回合失败、却没有重置时刻的拒绝，使守卫按退避时长搁置其
// 范围（runtime.QuotaGuard.Refused）；带重置时刻的拒绝在其 rate_limit_event 到达时已经
// 记录。返回 quota。
func (s *messagesSession) refusedWithoutReset(quota *quotaError) error {
	if quota.resetsAt.IsZero() && s.quotaRefused != nil {
		s.quotaRefused(quota.scope, time.Time{})
	}
	return quota
}
