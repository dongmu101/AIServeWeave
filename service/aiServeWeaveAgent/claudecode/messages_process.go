package claudecode

import (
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
	prompt, structured, nativeMessages, err := b.processInput(s, guarded, aliases)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "aisw-claude-messages-")
	if err != nil {
		return errProbeSetup
	}
	defer os.RemoveAll(dir)
	servers := make(map[string]any)
	if s.request.needsMCPBridge() {
		entry, stop, err := startBridgeServer(s)
		if err != nil {
			return err
		}
		defer stop()
		servers["aisw_bridge"] = entry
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
	budget := 0
	if !native {
		budget = s.request.thinkingBudget()
	}
	settingsPath := filepath.Join(dir, "settings.json")
	args := b.processArgs(s, aliases, model, cliPaths{config: configPath, system: systemPath, settings: settingsPath}, budget, structured)
	env := slices.Clone(b.cliEnv())
	cmd := exec.CommandContext(s.ctx, b.program, args...)
	stderr := &cliprocess.StderrTail{}
	cmd.Dir, cmd.Stdin, cmd.Stderr = dir, strings.NewReader(prompt), stderr
	cmd.Env = append(env, "CLAUDE_CODE_MAX_OUTPUT_TOKENS="+strconv.Itoa(s.request.MaxTokens))
	extra := make(map[string]any)
	if !native {
		cmd.Env = append(cmd.Env, "CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS=1")
		if runtime.IsClaude56(model) {
			if len(s.request.Thinking) > 0 {
				extra["thinking"] = json.RawMessage(`{"type":"adaptive","display":"summarized"}`)
			}
		} else {
			cmd.Env = append(cmd.Env, "MAX_THINKING_TOKENS="+strconv.Itoa(budget), "CLAUDE_CODE_DISABLE_ADAPTIVE_THINKING=1")
		}
	}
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

// processInput returns what a round writes to the CLI's stdin. A native round
// sends the caller's document, never a rendered transcript, as nativeMessages
// when its content needed converting. Policy provenance describes a guarded
// document exactly as sent, so only an unguarded one has its platform
// attachments converted (see nativeMessages). A compatibility round renders
// its transcript, after rechecking the login when it rebuilds a session.
// processInput 返回回合写入 CLI stdin 的内容。原生回合发送调用方的文档，从不发送渲染后的
// 文本记录；内容需要转换时经 nativeMessages 返回。策略来源对应带 safeguards 文档的原样内容，
// 因此只有不带 safeguards 的文档才转换本平台扩展附件（见 nativeMessages）。兼容回合渲染文本
// 记录，重建会话时先复核登录。
func (b *messagesBridge) processInput(s *messagesSession, guarded bool, aliases toolAliases) (prompt string, structured bool, nativeMessages json.RawMessage, err error) {
	if s.request.isNative() {
		if !guarded && (s.request.inputSize.needsConversion() || len(aliases) != 0) {
			nativeMessages, err = s.nativeMessages(s.ctx)
		}
		return "Continue the supplied native Messages request.", false, nativeMessages, err
	}
	if s.rebuild && b.account != nil {
		var status authStatus
		if err := checkAuthStatus(s.ctx, b.program, b.cliEnv(), &status); err != nil {
			if errors.Is(err, errAccountRestricted) {
				b.account.restrict()
			}
			return "", false, nil, err
		}
		if !b.sameLogin(s.loginDigest) || b.account.usage.loginDigest(status) != s.loginDigest {
			return "", false, nil, accountHeld()
		}
	}
	if s.prepared != nil {
		prompt, structured = s.prepared.prompt, s.prepared.structured
		s.prepared = nil
		return prompt, structured, nil, nil
	}
	input, err := s.bridgeInput(s.ctx)
	if err != nil {
		return "", false, nil, err
	}
	return input.prompt, input.structured, nil, nil
}

// startBridgeServer serves the session's MCP bridge on a loopback port with
// a per-session token. It returns the CLI's server entry and a stop function
// that waits for the server to exit.
// startBridgeServer 在回环端口上以会话专属令牌提供本会话的 MCP 桥接，返回 CLI 的服务配置项
// 以及等待服务退出的停止函数。
func startBridgeServer(s *messagesSession) (map[string]any, func(), error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, errProbeSetup
	}
	token := randomID()
	server := &http.Server{Handler: bridgeMCPHandler(s, token, listener.Addr().String()), ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return s.ctx }}
	served := make(chan struct{})
	go func() { defer close(served); _ = server.Serve(listener) }()
	stop := func() {
		_ = server.Close()
		<-served
		_ = listener.Close()
	}
	entry := map[string]any{"type": "http", "url": "http://" + listener.Addr().String() + "/mcp", "headers": map[string]string{"Authorization": "Bearer " + token}}
	return entry, stop, nil
}

// cliPaths names the per-round files in the CLI's temporary directory.
// cliPaths 指明 CLI 临时目录中本回合使用的文件。
type cliPaths struct{ config, system, settings string }

// processArgs builds the CLI command line. Both paths start from the probed
// isolation options; a compatibility round allows only its bridge tools and
// maps effort and thinking to CLI flags, while a native round denies every
// local tool and reads its API document from the settings file.
// processArgs 构造 CLI 命令行。两条路径都以探测过的隔离选项为基础；兼容回合只放行其桥接工具，
// 并把 effort 与思考映射为 CLI 参数；原生回合拒绝一切本机工具，从设置文件读取 API 文档。
func (b *messagesBridge) processArgs(s *messagesSession, aliases toolAliases, model string, paths cliPaths, budget int, structured bool) []string {
	native := s.request.isNative()
	args := probeArgs(model, paths.config)
	if b.noPermissionPrompts.Load() {
		args = append(args, "--permission-prompts", "none")
	}
	var allowed []string
	if !native {
		for _, tool := range s.request.Tools {
			allowed = append(allowed, aliases.mcpName(tool.Name))
		}
	}
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--allowedTools":
			args[i+1] = strings.Join(allowed, ",")
		case "--system-prompt":
			args[i], args[i+1] = "--system-prompt-file", paths.system
		case "--settings":
			if native {
				args[i+1] = paths.settings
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
	if budget > 0 || (!native && runtime.IsClaude56(model) && len(s.request.Thinking) > 0) {
		args = append(args, "--thinking-display", "summarized")
	}
	if structured {
		args = append(args, "--input-format", "stream-json")
	}
	return args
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
