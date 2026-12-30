package claudecode

import (
	"AIServeWeave/service/aiServeWeaveAgent/attachments"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliphase"
)

// maxRequestBytes bounds a loopback experiment request at the Messages API's
// own 32 MB request limit.
//
// maxRequestBytes 以 Messages API 自身 32 MB 的请求上限限制回环实验请求。
const maxRequestBytes = 32 << 20

var errMessages = errors.New("invalid or unsupported Messages request")

type messageBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	// Thinking, Signature and Data belong to "thinking" and
	// "redacted_thinking" blocks only. The retained CLI keeps its own
	// thinking history, so such blocks a client echoes back are accepted and
	// then discarded, never replayed.
	// Thinking、Signature 与 Data 只属于 "thinking" 与 "redacted_thinking" 块。保留的
	// CLI 自己持有思考历史，因此客户端回传的这类块被接受后即丢弃，从不回放。
	Thinking  string          `json:"thinking,omitempty"`
	Signature string          `json:"signature,omitempty"`
	Data      string          `json:"data,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
	Source    *imageSource    `json:"source,omitempty"`
	Title     string          `json:"title,omitempty"`
}

type bridgeMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type bridgeTool struct {
	Type        string          `json:"type,omitempty"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type messagesRequest struct {
	cliModel       string
	apiVersion     string
	betaFeatures   string
	nativeDocument map[string]json.RawMessage
	inputSize      nativeInputSize
	// native is set for a structured CLI document (see
	// decodeMessagesRequest): safeguarded, or marked native by the Gateway.
	// native 表示通过 CLI 设置提交的结构化文档（见 decodeMessagesRequest）：带 safeguards，或由 Gateway 标记为原生。
	native       bool
	Model        string              `json:"model"`
	MaxTokens    int                 `json:"max_tokens"`
	Stream       bool                `json:"stream,omitempty"`
	System       json.RawMessage     `json:"system,omitempty"`
	Messages     []bridgeMessage     `json:"messages"`
	Tools        []bridgeTool        `json:"tools,omitempty"`
	ToolChoice   json.RawMessage     `json:"tool_choice,omitempty"`
	Metadata     json.RawMessage     `json:"metadata,omitempty"`
	Thinking     json.RawMessage     `json:"thinking,omitempty"`
	OutputConfig *bridgeOutputConfig `json:"output_config,omitempty"`
	Temperature  *float64            `json:"temperature,omitempty"`
	Safeguards   []json.RawMessage   `json:"safeguards,omitempty"`
	// StopSequences end a round at the first match, emulated over the CLI's
	// text output (see stopMatcher).
	// StopSequences 在第一处命中时结束回合，基于 CLI 的文本输出模拟（见 stopMatcher）。
	StopSequences []string `json:"stop_sequences,omitempty"`
}

type bridgeOutputConfig struct {
	Effort string `json:"effort"`
}

// decodeStrict rejects unknown fields without including submitted values in errors.
// decodeStrict 拒绝未知字段，错误中不包含提交的字段值。
func decodeStrict(data []byte, out any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(out) != nil || d.Decode(new(any)) != io.EOF {
		return errMessages
	}
	return nil
}

func blocks(raw json.RawMessage) ([]messageBlock, error) {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return []messageBlock{{Type: "text", Text: text}}, nil
	}
	var result []messageBlock
	if decodeStrict(raw, &result) != nil || len(result) == 0 {
		return nil, errMessages
	}
	return result, nil
}

func textBlocks(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	list, err := blocks(raw)
	if err != nil {
		return "", err
	}
	var out string
	for _, b := range list {
		if b.Type != "text" || b.Source != nil {
			return "", errMessages
		}
		out += b.Text
	}
	return out, nil
}

// isThinking reports whether b is a thinking or redacted_thinking block.
// isThinking 报告 b 是否为 thinking 或 redacted_thinking 块。
func (b messageBlock) isThinking() bool { return b.Type == "thinking" || b.Type == "redacted_thinking" }

// withoutThinking returns list minus its thinking blocks: the CLI owns that
// history, so it never enters a transcript or a history comparison.
// withoutThinking 返回去掉思考块之后的 list：这段历史归 CLI 所有，因此从不进入文本
// 记录或历史比对。
func withoutThinking(list []messageBlock) []messageBlock {
	out := make([]messageBlock, 0, len(list))
	for _, b := range list {
		if !b.isThinking() {
			out = append(out, b)
		}
	}
	return out
}

// thinkingBudget returns the requested thinking budget, or 0 when thinking
// is off; validate has already checked the request.
// thinkingBudget 返回请求的思考预算；思考关闭时返回 0。请求已经过 validate 校验。
func (r messagesRequest) thinkingBudget() int {
	var thinking struct {
		Type         string `json:"type"`
		BudgetTokens int    `json:"budget_tokens"`
	}
	if json.Unmarshal(r.Thinking, &thinking) != nil || thinking.Type != "enabled" {
		return 0
	}
	return thinking.BudgetTokens
}

// isNative reports whether the request uses CLI settings rather than
// through the compatibility bridge: safeguarded, or marked native.
// isNative 判断请求是否经 CLI 设置提交而不经过兼容桥接：带 safeguards，或被标记为原生。
func (r messagesRequest) isNative() bool       { return r.native || len(r.Safeguards) > 0 }
func (r messagesRequest) needsMCPBridge() bool { return !r.isNative() && len(r.Tools) > 0 }

func (r messagesRequest) validate(model string) error {
	if r.Model != model || r.MaxTokens < 1 || len(r.Messages) == 0 {
		return errMessages
	}
	if validateSafeguards(r.Safeguards) != nil {
		return errMessages
	}
	adaptive := runtime.IsClaude56(model)
	if adaptive {
		sampling := r.Temperature != nil || r.nativeDocument["top_p"] != nil || r.nativeDocument["top_k"] != nil
		if err := runtime.ValidateClaude56(r.Thinking, r.ToolChoice, r.nativeDocument["output_config"], sampling, r.Messages[len(r.Messages)-1].Role == "assistant"); err != nil {
			return err
		}
		if !r.isNative() && r.OutputConfig != nil && runtime.ValidateClaude56Effort(r.OutputConfig.Effort) != nil {
			return runtime.Claude56Effort
		}
	}
	if r.isNative() {
		return nil // the provider validates the structured document / 上游校验结构化文档
	}
	if _, err := textBlocks(r.System); err != nil {
		return err
	}
	if len(r.Thinking) > 0 {
		var thinking struct {
			Type         string `json:"type"`
			BudgetTokens *int   `json:"budget_tokens"`
		}
		if decodeStrict(r.Thinking, &thinking) != nil {
			return errMessages
		}
		switch thinking.Type {
		case "adaptive":
			if !adaptive {
				return errMessages
			}
		case "disabled":
			if thinking.BudgetTokens != nil {
				return errMessages
			}
		case "enabled":
			if thinking.BudgetTokens == nil || *thinking.BudgetTokens < 1024 || *thinking.BudgetTokens >= r.MaxTokens || r.Temperature != nil {
				return errMessages
			}
		default:
			return errMessages
		}
	}
	if r.OutputConfig != nil {
		switch r.OutputConfig.Effort {
		case "low", "medium", "high", "xhigh", "max":
		default:
			return errMessages
		}
	}
	if r.Temperature != nil && (*r.Temperature < 0 || *r.Temperature > 1) {
		return errMessages
	}
	for _, sequence := range r.StopSequences {
		if sequence == "" {
			return errMessages
		}
	}
	if len(r.ToolChoice) > 0 {
		var choice struct {
			Type string `json:"type"`
		}
		if decodeStrict(r.ToolChoice, &choice) != nil || choice.Type != "auto" {
			return errMessages
		}
	}
	names := make(map[string]bool)
	for _, tool := range r.Tools {
		var schema map[string]json.RawMessage
		if tool.Type != "" || !validBridgeToolName(tool.Name) || names[tool.Name] || json.Unmarshal(tool.InputSchema, &schema) != nil || schema == nil {
			return errMessages
		}
		names[tool.Name] = true
	}
	for _, m := range r.Messages {
		if m.Role != "user" && m.Role != "assistant" {
			return errMessages
		}
		list, err := blocks(m.Content)
		if err != nil {
			return err
		}
		for _, b := range list {
			if b.Source != nil && b.Type != "image" && b.Type != "document" && b.Type != "video" {
				return errMessages
			}
			if !b.isThinking() && (b.Thinking != "" || b.Signature != "" || b.Data != "") {
				return errMessages
			}
			switch b.Type {
			case "thinking", "redacted_thinking":
				if m.Role != "assistant" {
					return errMessages
				}
			case "text":
			case "image":
				if m.Role != "user" || validateImage(b) != nil {
					return errMessages
				}
			case "document", "video":
				if m.Role != "user" || attachments.ValidateShape(attachmentPart(b)) != nil {
					return errMessages
				}
			case "tool_use":
				// History is only transcript text: a client may have since
				// dropped the tool, or sent no tools at all to summarize.
				// Calls the model makes now are still checked against Tools.
				// 历史只作为文本记录：客户端之后可能移除了该工具，或为生成摘要而不带任何
				// 工具。模型本轮发起的调用仍按 Tools 检查。
				var args map[string]json.RawMessage
				if m.Role != "assistant" || b.ID == "" || b.Name == "" || json.Unmarshal(b.Input, &args) != nil || args == nil {
					return errMessages
				}
			case "tool_result":
				if m.Role != "user" || b.ToolUseID == "" {
					return errMessages
				}
				if _, err := inputBlocks(b.Content); err != nil {
					return err
				}
			default:
				return errMessages
			}
		}
	}
	return nil
}

type bridgeEvent struct {
	data json.RawMessage
	err  error
}

type pendingTool struct {
	upstreamID       string
	ambiguous        bool
	claimedWithoutID bool
	inputHash        [32]byte
	block            messageBlock
	result           chan toolResult
	claimed          bool
	delivered        bool
}

type messagesSession struct {
	nativeSettingsBytes atomic.Int64
	initialized         bool                 // under mu
	toolDelivery        runtime.ToolDelivery // set on admission, before the response stream starts
	round               bridgeRound
	loginDigest         string // local only, never logged or sent over the tunnel
	prepared            *bridgeInput
	// idlePrompt is when, in Unix nanoseconds, the CLI began waiting for the
	// caller's next prompt, or 0. Whoever swaps it to 0 owns the session next
	// (see claimIdle), so a reclaim needs no session lock.
	// idlePrompt 是 CLI 开始等待调用方下一个提问的时刻（Unix 纳秒），否则为 0。把它换成 0 的
	// 一方接管会话（见 claimIdle），因此回收无需会话锁。
	idlePrompt atomic.Int64
	// prompts carries further prompts to feedCLI; nil when the CLI ends with
	// its answer (see retainsCLI).
	// prompts 把后续提问交给 feedCLI；CLI 随回答结束时为 nil（见 retainsCLI）。
	prompts chan string
	// answered is set once a retained CLI finished its answer, until the public
	// round ends; prompted from when a further prompt is sent until the CLI
	// starts on it. Both guarded by mu.
	// answered 在保留的 CLI 完成回答后设置，直到公开回合结束；prompted 从发送后续提问起，直到
	// CLI 开始处理。两者受 mu 保护。
	answered, prompted bool
	rebuild            bool

	authStatus  int           // CLI synthetic error only, read after bridgeEvents returns
	stats       headlessStats // guarded by mu, reset after each public round
	processor   *attachments.Processor
	attachments *attachmentCache // shared by the runtime; nil converts every time / 运行时共享；nil 时每次都转换
	owner       principal
	request     messagesRequest
	messages    []bridgeMessage
	history     [32]byte
	// historyTurns holds per-field digests of the same history, only to
	// name which part a mismatched continuation changed (see diffHistory).
	// historyTurns 保存同一段历史的逐字段摘要，仅用于说明不匹配的续接改了哪部分。
	historyTurns []historyTurn
	historyCount int // messages in history / history 包含的消息数
	ctx          context.Context
	cancel       context.CancelFunc
	cancelCause  context.CancelCauseFunc
	done         chan struct{}
	events       chan bridgeEvent
	mu           sync.Mutex
	busy         bool
	waiting      bool
	pending      map[string]*pendingTool
	// roundTools is the complete tool set exposed by the last tool_use response.
	// pending may also retain older delivered results for late MCP callbacks.
	// roundTools 是最近一轮 tool_use 响应公开的完整工具集合；pending 还可能保留
	// 已投递但尚待迟到 MCP 回调取走的旧结果，不能用于本轮数量校验。
	roundTools map[string]*pendingTool
	// readIdleSince is when the stdout reader last blocked waiting for CLI
	// output; zero while it handles lines or waits for the client to accept
	// them. While it is set, every line the CLI has written has been handled.
	// readIdleSince 是 stdout 读取最近一次阻塞等待 CLI 输出的时刻；处理输出行或等待客户端
	// 接收时为零。非零期间，CLI 已写出的每一行都已处理完毕。
	readIdleSince time.Time
	changed       chan struct{}
	activity      chan bool
	// idleSince is when the session last began waiting for tool results;
	// eviction picks the session idle the longest. Guarded by mu.
	// idleSince 是会话最近一次开始等待工具结果的时间；淘汰时选择空闲最久的会话。受 mu 保护。
	idleSince time.Time
	// ignoredEvents counts top-level CLI events a native round skipped
	// because this Agent does not know their type (see bridgeEvents).
	// ignoredEvents 统计原生回合因本 Agent 不认识其类型而跳过的顶层 CLI 事件（见 bridgeEvents）。
	ignoredEvents atomic.Int64
	// phases times a native round, which owns its CLI process from start to
	// exit; nil for compatibility sessions, whose process spans rounds.
	// phases 为原生回合计时，原生回合从启动到退出独占其 CLI 进程；兼容会话的进程跨越多个
	// 回合，为 nil。
	phases *cliphase.Timeline
	// quotaNotice and quotaRefused are the bridge's; see messagesBridge.
	// quotaNotice 与 quotaRefused 取自 bridge，见 messagesBridge。
	quotaNotice  func()
	quotaRefused func(model string, resetsAt time.Time)
}

type messagesBridge struct {
	runtimeID           string
	metrics             runtime.Metrics
	noPermissionPrompts atomic.Bool // negotiated by initialize, without a model turn
	incompatible        string      // guarded by mu, cleared by successful discovery

	account        *accountGuard
	processor      *attachments.Processor
	attachments    *attachmentCache
	program, model string
	keys           map[string]principal
	clock          runtime.Clock
	mu             sync.Mutex
	sessions       map[*messagesSession]bool
	closed         bool
	capacity       int
	wg             sync.WaitGroup
	// env is the CLI environment, carrying CLAUDE_CONFIG_DIR when the
	// runtime declares an AccountDir; nil uses the Agent's own environment.
	// env 是 CLI 的环境变量，运行时声明了 AccountDir 时带有 CLAUDE_CONFIG_DIR；
	// 为 nil 时使用 Agent 自己的环境。
	env []string
	// start is replaced by offline fixtures, never by HTTP input.
	// start 仅由离线测试替换，从不取自 HTTP 输入。
	start func(*messagesSession)
	// workPath is the shared CLI working directory and workInfo identifies it;
	// see workingDir. Guarded by workMu.
	// workPath 是共用的 CLI 工作目录，workInfo 用于识别它，见 workingDir。受 workMu 保护。
	workMu   sync.Mutex
	workPath string
	workInfo os.FileInfo
	// consumed maps tool IDs whose results were delivered to their expiry,
	// so a replay is rejected even after its session ended. Guarded by mu.
	// consumed 记录已投递结果的工具 ID 及其到期时间，会话结束后重放仍被拒绝。受 mu 保护。
	consumed map[string]time.Time
	// quotaNotice reports that the CLI warned of, or hit, its account's
	// limit (runtime.QuotaGuard.Notice); nil does nothing.
	// quotaNotice 报告 CLI 警告接近或已到账户上限（runtime.QuotaGuard.Notice）；
	// 为 nil 时什么也不做。
	quotaNotice func()
	// quotaRefused records a refusal the CLI reported with its reset, for
	// the model it covers ("" for the whole account; see quotaScope)
	// (runtime.QuotaGuard.Refused); nil does nothing.
	// quotaRefused 记录 CLI 报告的、带重置时刻的一次拒绝，以及它覆盖的模型（整个账户时
	// 为 ""，见 quotaScope）（runtime.QuotaGuard.Refused）；为 nil 时什么也不做。
	quotaRefused func(model string, resetsAt time.Time)
}

// Replay memory. It outlives the Gateway's own used marker so either side
// alone refuses a replay; maxConsumed keeps it bounded under any load.
//
// 重放记忆。它比 Gateway 的已使用标记存活更久，任何一侧单独都能拒绝重放；
// maxConsumed 保证任何负载下都有界。
const (
	// consumedTTL is how long a delivered tool ID stays refused.
	// consumedTTL 是已投递工具 ID 保持被拒绝的时长。
	consumedTTL = 24 * time.Hour
	// maxConsumed caps the remembered IDs; past it the oldest are dropped.
	// maxConsumed 限制记住的 ID 数量，超出后丢弃最早的。
	maxConsumed = 8192
)

func newMessagesBridge(program, model string, keys map[string]principal, clock runtime.Clock) *messagesBridge {
	b := &messagesBridge{program: program, model: model, keys: keys, clock: clock, sessions: make(map[*messagesSession]bool), capacity: 2, consumed: make(map[string]time.Time)}
	b.processor, _ = attachments.New(attachments.Config{})
	b.attachments = newAttachmentCache(attachmentCacheBudget)
	b.start = b.runSession
	return b
}

// consumedLocked reports whether any of results was already delivered and is
// still remembered. The caller holds b.mu.
//
// consumedLocked 报告 results 中是否有已投递且仍在记忆中的工具 ID。调用方持有 b.mu。
func (b *messagesBridge) consumedLocked(results map[string]toolResult) bool {
	now := b.clock.Now()
	for id := range results {
		if expiry, ok := b.consumed[id]; ok && now.Before(expiry) {
			return true
		}
	}
	return false
}

// consumeLocked remembers delivered tool IDs, first dropping expired entries
// and then, if still full, the entries closest to expiry. The caller holds b.mu.
//
// consumeLocked 记住已投递的工具 ID：先清除过期项，仍然满时再丢弃最接近到期的项。
// 调用方持有 b.mu。
func (b *messagesBridge) consumeLocked(results map[string]toolResult) {
	now := b.clock.Now()
	if len(b.consumed)+len(results) > maxConsumed {
		for id, expiry := range b.consumed {
			if !now.Before(expiry) {
				delete(b.consumed, id)
			}
		}
		for len(b.consumed)+len(results) > maxConsumed {
			oldest, first := "", time.Time{}
			for id, expiry := range b.consumed {
				if oldest == "" || expiry.Before(first) {
					oldest, first = id, expiry
				}
			}
			delete(b.consumed, oldest)
		}
	}
	for id := range results {
		b.consumed[id] = now.Add(consumedTTL)
	}
}

// cliEnv returns the environment every CLI process of this bridge starts with.
// cliEnv 返回本桥接启动每个 CLI 进程时使用的环境变量。
func (b *messagesBridge) cliEnv() []string {
	if b.env != nil {
		return b.env
	}
	return probeEnv(os.Environ())
}

func (b *messagesBridge) close() {
	b.mu.Lock()
	b.closed = true
	for s := range b.sessions {
		s.cancel()
	}
	b.mu.Unlock()
	b.wg.Wait()
	b.removeWorkingDir()
}

func (b *messagesBridge) authenticate(r *http.Request) (principal, bool) {
	token := r.Header.Get("X-Api-Key")
	if token == "" {
		const prefix = "Bearer "
		h := r.Header.Get("Authorization")
		if len(h) >= len(prefix) && h[:len(prefix)] == prefix {
			token = h[len(prefix):]
		}
	}
	for key, owner := range b.keys {
		if key != "" && subtle.ConstantTimeCompare([]byte(key), []byte(token)) == 1 {
			return owner, true
		}
	}
	return principal{}, false
}

func messagesError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": map[string]string{"type": "invalid_request_error", "message": message}})
}

// ServeHTTP implements a loopback-only experimental Messages front door.
// ServeHTTP 实现仅用于回环实验的 Messages 前门。
func (b *messagesBridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != "" {
		messagesError(w, 403, "browser origin rejected")
		return
	}
	owner, ok := b.authenticate(r)
	if !ok {
		messagesError(w, 401, "authentication required")
		return
	}
	if r.URL.Path != "/v1/messages" {
		messagesError(w, 404, "endpoint not supported")
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		messagesError(w, 405, "POST required")
		return
	}
	media, _, mediaErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaErr != nil || media != "application/json" {
		messagesError(w, 415, "JSON required")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBytes))
	if err != nil {
		messagesError(w, 413, "request size limit exceeded")
		return
	}
	filtered, err := (runtime.MessagesRequest{
		JSON: data, APIVersion: r.Header.Get("Anthropic-Version"), BetaFeatures: r.Header.Get("Anthropic-Beta"),
	}).ForClaudeCLI()
	if err != nil {
		messagesError(w, 400, "invalid or unsupported Claude Messages request")
		return
	}
	var req messagesRequest
	if decodeMessagesRequest(filtered.JSON, false, &req) != nil || req.validate(b.model) != nil {
		messagesError(w, 400, "unsupported Messages shape or extension: thinking must be disabled or enabled with budget_tokens (the Gateway rewrites adaptive thinking), and prompt caching and output formats are not supported")
		return
	}
	req.apiVersion, req.betaFeatures = filtered.APIVersion, filtered.BetaFeatures
	s, err := b.acquireContext(r.Context(), owner, req)
	if err != nil {
		var failure *runtime.RuntimeError
		if errors.As(err, &failure) && failure.StatusCode == http.StatusRequestEntityTooLarge {
			messagesError(w, 413, "prompt too long")
			return
		}
		messagesError(w, 409, "session unavailable, history changed, or capacity exceeded")
		return
	}
	kept := false
	defer func() {
		if !kept {
			s.cancel()
		}
	}()
	kept = s.finishRound(b.respond(r.Context(), w, s, req.Stream), b.clock.Now())
}

func canonical(v any) [32]byte {
	data, _ := json.Marshal(v)
	var normalized any
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	_ = d.Decode(&normalized)
	data, _ = json.Marshal(normalized)
	return sha256.Sum256(data)
}

func sessionConfig(req messagesRequest) [32]byte {
	req.Messages, req.Stream, req.Metadata = nil, false, nil
	return canonical(struct {
		Request                  messagesRequest
		APIVersion, BetaFeatures string
	}{req, req.apiVersion, canonicalBetaFeatures(req.betaFeatures)})
}

// canonicalBetaFeatures compares the feature set, preserving malformed lists for upstream validation.
// canonicalBetaFeatures 按功能集合比较 beta；格式异常的列表不折叠，留给上游校验。
func canonicalBetaFeatures(raw string) string {
	if raw == "" {
		return ""
	}
	names := strings.Split(raw, ",")
	for i := range names {
		names[i] = strings.TrimSpace(names[i])
		if names[i] == "" {
			return raw
		}
	}
	slices.Sort(names)
	return strings.Join(slices.Compact(names), ",")
}

func historyHash(messages []bridgeMessage, toolSets ...[]bridgeTool) [32]byte {
	var tools []bridgeTool
	if len(toolSets) > 0 {
		tools = toolSets[0]
	}
	// Hash fixed-size canonical turn digests in order. No second decoded
	// copy of the entire chat (including attachments) is retained.
	// 按顺序累积定长回合摘要，避免同时保留整段历史及其解码副本。
	h := sha256.New()
	for _, m := range messages {
		digest := canonical(struct {
			Role    string
			Content []messageBlock
		}{m.Role, historyBlocks(m, tools)})
		h.Write(digest[:])
	}
	var result [32]byte
	h.Sum(result[:0])
	return result
}

// historyBlocks returns a turn's content as history matching compares it.
// Thinking is the CLI's own history: a client may echo it back or not, and
// either must match the retained session.
// historyBlocks 返回历史匹配所比较的回合内容。思考是 CLI 自己的历史：客户端回传与否都必须
// 能匹配保留的会话。
func historyBlocks(m bridgeMessage, tools []bridgeTool) []messageBlock {
	list, _ := blocks(m.Content)
	list = withoutThinking(list)
	for j := range list {
		if list[j].Type == "tool_use" {
			list[j].Input = normalizedToolInput(list[j].Name, list[j].Input, tools)
		}
	}
	return list
}

// historyHash matches Chat's separate text/tool fields without weakening native block ordering.
// historyHash 按 Chat 分离的文本和工具字段匹配历史，原生协议仍保留块顺序校验。
func (s *messagesSession) historyHash(messages []bridgeMessage) [32]byte {
	return historyHash(s.historyView(messages), s.request.Tools)
}

// historyView applies the protocol's history equivalence before matching.
// historyView 在匹配前应用协议的历史等价规则。
func (s *messagesSession) historyView(messages []bridgeMessage) []bridgeMessage {
	var metadata struct {
		Chat bool `json:"aisw_chat_completions"`
	}
	_ = json.Unmarshal(s.request.Metadata, &metadata)
	if metadata.Chat {
		messages = append([]bridgeMessage(nil), messages...)
		for i, message := range messages {
			if message.Role != "assistant" {
				continue
			}
			list, _ := blocks(message.Content)
			var text string
			var calls []messageBlock
			for _, block := range list {
				if block.Type == "text" {
					text += block.Text
				} else {
					calls = append(calls, block)
				}
			}
			if text != "" {
				calls = append([]messageBlock{{Type: "text", Text: text}}, calls...)
			}
			messages[i].Content, _ = json.Marshal(calls)
		}
	}
	return messages
}

// acquire atomically validates all tool results before advancing a session.
// acquire 原子校验全部工具结果后才推进会话。
func (b *messagesBridge) acquire(owner principal, req messagesRequest) (*messagesSession, error) {
	return b.acquireContext(context.Background(), owner, req)
}

func (b *messagesBridge) acquireContext(ctx context.Context, owner principal, req messagesRequest) (*messagesSession, error) {
	last, _ := blocks(req.Messages[len(req.Messages)-1].Content)
	results := make(map[string]toolResult)
	var prepared *bridgeInput
	var rebuiltLogin string
	var wait time.Duration
	restoreReason := ""
	var historyChanges *historyDiff
	for _, block := range last {
		if block.Type == "tool_result" {
			if req.isNative() {
				continue
			}
			if _, exists := results[block.ToolUseID]; exists {
				return nil, rejectAdmission(errMessages, "duplicate_tool_result")
			}
			content, _ := inputBlocks(block.Content)
			results[block.ToolUseID] = toolResult{Content: content, IsError: block.IsError}
		}
	}
	// Convert result attachments before any session sees the results. Once
	// delivered they are consumed, so a conversion failure there would end the
	// session with no way to retry; here it rejects the request unapplied.
	// 在任何会话看到结果之前转换其中的附件。结果一经投递即被消费，届时转换失败只能结束会话且
	// 无法重试；在此失败则以「未应用」拒绝本次请求。
	if err := b.prepareResults(ctx, owner, req, results); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, errClosed
	}
	mixed := len(results) > 0 && len(last) != len(results)
	if mixed {
		// Only a contiguous suffix of user text can follow the complete result set.
		// 仅允许完整工具结果之后的用户文本，绝不将其伪装成工具输出。
		for i, block := range last {
			if (i < len(results) && block.Type != "tool_result") || (i >= len(results) && block.Type != "text") {
				return nil, rejectAdmission(errCallRejected, "continuation_extra_content")
			}
		}
	}
	if len(results) > 0 {
		held := false
		replace := false
		oversized := hasOversizedResult(results)
		var mismatch error
		for s := range b.sessions {
			s.mu.Lock()
			sessionHeld := false
			for id := range results {
				// A cancelled (evicted or expired) session no longer holds its
				// calls; their results resume in a new session below.
				// 已取消（被淘汰或过期）的会话不再持有其调用，结果在下面的新会话中恢复。
				sessionHeld = sessionHeld || (s.ctx.Err() == nil && s.pending[id] != nil)
			}
			held = held || sessionHeld
			ready := s.owner == owner && !s.busy && s.waiting && s.ctx.Err() == nil && len(results) == len(s.roundTools)
			if ready {
				for id := range results {
					if s.roundTools[id] == nil || s.roundTools[id].delivered {
						ready = false
					}
				}
			}
			sameHistory := ready && s.historyHash(req.Messages[:len(req.Messages)-1]) == s.history
			if sameHistory && !mixed && !oversized && sessionConfig(s.request) == sessionConfig(req) {
				s.toolDelivery = runtime.ToolApplied
				s.startBridge("continued")
				s.round.phases["tool_wait"] = max(0, b.clock.Now().Sub(s.idleSince))
				s.busy, s.waiting, s.messages = true, false, req.Messages
				for id, result := range results {
					s.roundTools[id].result <- result
					s.roundTools[id].delivered = true
				}
				s.round.phases["delivery"] = time.Since(s.round.start)
				b.consumeLocked(results)
				s.signalLocked()
				s.mu.Unlock()
				s.touch()
				return s, nil
			}
			// The calls are still undelivered and the settings match, so the
			// caller's own transcript can resume them: a client may rewrite
			// earlier turns (compaction, trimmed text), and rejecting that would
			// only make it start over. It may also add or drop tools between a
			// call and its result; a running CLI keeps the list it started with,
			// so only a new one can offer the current tools. A result too long for
			// the CLI's MCP limit is read from the transcript for the same reason:
			// the running CLI would put it in a file. The old CLI never sees these
			// results.
			// 调用尚未投递且设置一致时，以调用方自己的文本记录恢复：客户端可能改写了此前的回合
			// （压缩、裁剪文本），拒绝只会让它从头重来。它也可能在调用与结果之间增减工具；
			// 运行中的 CLI 沿用启动时的列表，只有新 CLI 能提供当前工具。超过 CLI 的 MCP 上限的
			// 结果同样改从文本记录读取，运行中的 CLI 会把它存成文件。旧 CLI 不会收到这些结果。
			if ready {
				previous := s.request
				sameTools := canonical(previous.Tools) == canonical(req.Tools)
				previous.betaFeatures, previous.Tools = req.betaFeatures, req.Tools
				if sessionConfig(previous) == sessionConfig(req) {
					switch {
					case !sameHistory:
						restoreReason, historyChanges = "history_mismatch", s.diffHistory(req.Messages[:len(req.Messages)-1])
					case mixed:
						restoreReason = "user_text"
					case !sameTools:
						restoreReason = "tools_changed"
					case oversized:
						restoreReason = "large_result"
					default:
						restoreReason = "beta_features"
					}
					if mixed {
						if b.incompatible != "" || !b.sameLogin(s.loginDigest) {
							s.mu.Unlock()
							return nil, rejectAdmission(errCallRejected, "continuation_identity_unavailable")
						}
						// Reserve the round while checking the full rendered input. Do
						// not block unrelated sessions on attachment conversion.
						// 在锁外预检完整输入，预检失败时保留旧会话。
						s.busy = true
						s.mu.Unlock()
						b.mu.Unlock()
						tmp := &messagesSession{request: req, processor: b.processor, attachments: b.attachments, owner: owner}
						input, err := tmp.bridgeInput(ctx)
						b.mu.Lock()
						s.mu.Lock()
						s.busy = false
						if err != nil {
							s.mu.Unlock()
							return nil, err
						}
						if b.closed || ctx.Err() != nil || s.ctx.Err() != nil || !b.sameLogin(s.loginDigest) {
							s.mu.Unlock()
							return nil, rejectAdmission(errCallRejected, "continuation_canceled")
						}
						prepared = &input
						rebuiltLogin = s.loginDigest
						wait = max(0, b.clock.Now().Sub(s.idleSince))
					}
					// Changed betas, tools or new user text require a fresh CLI. Never
					// send these results into the old process as well.
					s.cancel()
					replace = true
					s.mu.Unlock()
					break
				}
			}
			if sessionHeld && mismatch == nil {
				mismatch = continuationMismatch(s, owner, req, results, last)
			}
			s.mu.Unlock()
		}
		// A session that still holds an ID and was not replaced above saw a
		// mismatched request (another owner, changed settings, a busy round),
		// and an ID already delivered to a live CLI is a replay. Otherwise the CLI that
		// asked is gone (expired, Agent restarted, or the Gateway lease
		// lapsed), so the round resumes in a new session that reads the
		// results from the transcript; the tools already ran on the caller's
		// side and nothing runs twice. Resuming touches no live CLI, so it
		// records nothing: like the stateless Messages API, the same history
		// may be sent again — a retry after a failed round, or a client's
		// concurrent side request — and each starts its own session.
		//
		// 仍有会话持有某个 ID 且上面未替换它，说明请求与会话不匹配（调用方不同、设置变化、
		// 回合忙）；ID 已投递给存活的 CLI 则是重放。
		// 否则说明发起调用的 CLI 已不存在（过期、Agent 重启或 Gateway 租约失效），此时
		// 在新会话中从文本记录读取这些结果继续该回合；工具已在调用方执行，不会重复执行。
		// 恢复不触及任何存活的 CLI，因此不记录任何状态：与无状态的 Messages API 一样，
		// 同一段历史可以再次发送——回合失败后的重试，或客户端并发的旁路请求——各自开启
		// 自己的会话。
		if held && !replace {
			return nil, mismatch
		}
		if !replace && mixed {
			return nil, rejectAdmission(errCallRejected, "continuation_unavailable")
		}
		if !replace && b.consumedLocked(results) {
			return nil, rejectAdmission(errCallRejected, "continuation_consumed")
		}
	}
	var missed *reuseMiss
	if len(results) == 0 {
		s, miss, err := b.resumeIdleLocked(ctx, owner, req)
		if s != nil || err != nil {
			return s, err
		}
		if b.closed {
			return nil, errClosed
		}
		missed = miss
	}
	// Public CLI input cannot faithfully inject assistant history, so a new
	// session must end with a user message: a prompt, or the results that
	// resume an orphaned round. Earlier turns reach the CLI only as the
	// role-labelled transcript sessionContent renders.
	// 公开 CLI 输入无法保真注入 assistant 历史，因此新会话必须以一条用户消息结尾：
	// 提问，或恢复孤立回合的工具结果。此前的回合只以 sessionContent 渲染的带角色
	// 文本记录交给 CLI。
	if !req.isNative() && req.Messages[len(req.Messages)-1].Role != "user" {
		return nil, rejectAdmission(errMessages, "last_message_not_user")
	}
	for _, block := range last {
		if req.isNative() {
			break
		}
		if block.Type != "text" && block.Type != "image" && block.Type != "document" && block.Type != "video" && block.Type != "tool_result" {
			return nil, rejectAdmission(errMessages, "unsupported_last_content")
		}
	}
	// An upgrade can break CLI startup while a previously started MCP process
	// still has tool replies pending. Only block new starts.
	// 升级后可能无法启动新进程，允许已驻留的 MCP 会话收完工具结果。
	if b.incompatible != "" {
		return nil, cliUnavailable(b.incompatible)
	}
	runtimeFull := b.liveLocked() >= b.capacity
	if runtimeFull && !b.evictIdleLocked() {
		return nil, errCapacity
	}
	sessionCtx, cancelCause := context.WithCancelCause(context.Background())
	cancel := func() { cancelCause(context.Canceled) }
	s := &messagesSession{processor: b.processor, attachments: b.attachments, quotaNotice: b.quotaNotice, quotaRefused: b.quotaRefused, owner: owner, request: req, messages: req.Messages, ctx: sessionCtx, cancel: cancel, cancelCause: cancelCause, done: make(chan struct{}), events: make(chan bridgeEvent), busy: true, pending: make(map[string]*pendingTool), changed: make(chan struct{}), activity: make(chan bool, 1)}
	if req.retainsCLI() {
		s.prompts = make(chan string, 1)
	}
	if req.isNative() {
		s.phases = cliphase.New(b.clock)
	}
	err := b.account.acquire(s)
	// A sibling runtime can fill the login before this runtime fills its
	// own capacity. Reclaim at most one local idle session, never a sibling.
	// 同一登录目录可能先满，每次准入最多回收本运行时的一个空闲会话。
	if errors.Is(err, errCapacity) && !runtimeFull && b.evictIdleLocked() {
		err = b.account.acquire(s)
	}
	if err != nil {
		cancel()
		return nil, err
	}
	if b.account != nil {
		b.account.mu.Lock()
		s.loginDigest = b.account.login.digest
		b.account.mu.Unlock()
	}
	if prepared != nil {
		s.prepared, s.rebuild, s.loginDigest = prepared, true, rebuiltLogin
		b.consumeLocked(results)
	}
	if !req.isNative() {
		mode := "new"
		if len(results) > 0 {
			mode = "restored"
			s.toolDelivery = runtime.ToolApplied
			if restoreReason == "" {
				restoreReason = "session_gone"
			}
		}
		if s.rebuild {
			mode = "rebuilt"
		}
		s.startBridge(mode)
		s.round.restoreReason, s.round.history = restoreReason, historyChanges
		s.round.reuseMiss = missed
		if s.rebuild {
			s.round.phases["tool_wait"] = wait
		}
	}
	b.sessions[s] = true
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		defer close(s.done)
		defer func() { b.mu.Lock(); delete(b.sessions, s); b.mu.Unlock() }()
		timerDone := make(chan struct{})
		go func() { defer close(timerDone); b.expire(s) }()
		b.start(s)
		b.account.release(s)
		s.cancel()
		<-timerDone
	}()
	return s, nil
}

// liveLocked counts sessions not yet cancelled; a cancelled one only awaits
// the reaping of its process. The caller holds b.mu.
//
// liveLocked 统计尚未取消的会话；已取消的会话只是在等待其进程被回收。调用方持有 b.mu。
func (b *messagesBridge) liveLocked() int {
	n := 0
	for s := range b.sessions {
		if s.ctx.Err() == nil {
			n++
		}
	}
	return n
}

// evictIdleLocked cancels a session waiting for its caller, so a new session can
// start when capacity is full: the one idle longest for a next prompt if any,
// otherwise the one that has waited longest for tool results. As with the
// stateless Messages API, an idle conversation must not lock others out; its
// continuation later resumes from the transcript. A session that is
// generating is never evicted. It reports whether one was. The caller holds
// b.mu.
//
// evictIdleLocked 取消一个等待调用方的会话，使名额已满时仍能开启新会话：优先选等待下一个提问
// 最久的，没有时选等待工具结果最久的。与无状态的
// Messages API 一样，空闲的对话不能把其他对话挡在外面；它之后的续接从文本记录恢复。
// 正在生成的会话从不被淘汰。返回是否淘汰了会话。调用方持有 b.mu。
func (b *messagesBridge) evictIdleLocked() bool {
	if reclaimIdle(b.sessions) != nil {
		b.countEvent("evicted")
		return true
	}
	var victim *messagesSession
	var since time.Time
	for s := range b.sessions {
		s.mu.Lock()
		idle, at := !s.busy && s.waiting && s.ctx.Err() == nil, s.idleSince
		s.mu.Unlock()
		if idle && (victim == nil || at.Before(since)) {
			victim, since = s, at
		}
	}
	if victim == nil {
		return false
	}
	victim.cancel()
	b.countEvent("evicted")
	return true
}

func (s *messagesSession) signalLocked() { close(s.changed); s.changed = make(chan struct{}) }

// touch asks expire to restart the phase timer without ever blocking: a signal
// already buffered covers this one, and once expire has returned nobody reads.
//
// touch 请求 expire 重启阶段计时器，且永不阻塞：缓冲中已有未读信号时本次可以丢弃，
// expire 返回后不再有读方，阻塞发送会让调用方永久挂起。
func (s *messagesSession) touch() {
	select {
	case s.activity <- true:
	default:
	}
}

// Session timers. A caller may take as long as its tools need, up to the
// Gateway's continuation TTL, while a CLI that stops producing output is
// reclaimed quickly so it does not hold a capacity slot.
//
// 会话计时器。调用方执行工具可以花费所需时间，上限与 Gateway 续接 TTL 一致；
// CLI 停止输出时则尽快回收，避免占住会话名额。
const (
	// sessionLife bounds a whole session, including every tool wait. It is
	// longer than toolWaitTimeout so an active tool chain is not cut short;
	// abandoned rounds are reclaimed by toolWaitTimeout instead.
	//
	// sessionLife 限定整个会话的寿命，包含所有工具等待。它长于 toolWaitTimeout，
	// 避免中途截断仍在进行的工具链；被放弃的回合由 toolWaitTimeout 回收。
	sessionLife = 24 * time.Hour
	// toolWaitTimeout bounds one wait for the caller's tool results.
	// toolWaitTimeout 限定一次等待调用方工具结果的时长。
	toolWaitTimeout = time.Hour
	// generationTimeout bounds how long a CLI generation phase may go without
	// output; every line the CLI writes restarts it (see bridgeEvents), so a
	// long but active generation is never cut short. It matches the CLI's own
	// API request timeout (10 minutes), after which the CLI gives up itself.
	//
	// generationTimeout 限定 CLI 生成阶段无输出的时长；CLI 每写出一行都会重新计时（见
	// bridgeEvents），因此耗时长但持续输出的生成不会被截断。它与 CLI 自身的 API 请求超时
	// （10 分钟）一致，超过后 CLI 自己也会放弃。
	generationTimeout = 10 * time.Minute
)

// expire cancels s when its life or current phase runs out. Each activity
// signal restarts the phase timer with the limit for s.waiting at that moment,
// so a dropped duplicate signal still yields the latest phase.
//
// expire 在会话寿命或当前阶段时限耗尽时取消 s。每次活动信号按当时的 s.waiting
// 重启阶段计时器，因此被丢弃的重复信号不影响取到最新阶段。
func (b *messagesBridge) expire(s *messagesSession) {
	life, stopLife := b.clock.NewTimer(sessionLife)
	defer stopLife()
	phase, stopPhase := b.clock.NewTimer(generationTimeout)
	defer func() { stopPhase() }()
	idle := false
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-life:
			s.cancelCause(context.DeadlineExceeded)
			return
		case <-phase:
			if idle && !s.claimIdle() {
				// A request took the session as its idle time ran out.
				// 空闲时限到期的同时，有请求接手了会话。
				phase, stopPhase = b.clock.NewTimer(generationTimeout)
				idle = false
				continue
			}
			s.cancelCause(context.DeadlineExceeded)
			return
		case <-s.activity:
			stopPhase()
			s.mu.Lock()
			limit := generationTimeout
			idle = s.idlePrompt.Load() != 0
			switch {
			case s.waiting:
				limit = toolWaitTimeout
			case idle:
				limit = idlePromptTimeout
			}
			s.mu.Unlock()
			phase, stopPhase = b.clock.NewTimer(limit)
		}
	}
}

func (s *messagesSession) send(data json.RawMessage, err error) error {
	select {
	case s.events <- bridgeEvent{data: data, err: err}:
		return nil
	case <-s.ctx.Done():
		return context.Cause(s.ctx)
	}
}

func (b *messagesBridge) respond(ctx context.Context, w http.ResponseWriter, s *messagesSession, stream bool) (resultErr error) {
	response := map[string]any{}
	var content []messageBlock
	var originalContent []map[string]json.RawMessage
	started := false
	defer func() {
		if resultErr == nil || ctx.Err() != nil {
			return
		}
		if !started {
			var failure *runtime.RuntimeError
			if message := runtime.MessagesRejectionMessage(resultErr); message != "" && errors.As(resultErr, &failure) {
				messagesError(w, failure.StatusCode, message)
				return
			}
			messagesError(w, 502, "CLI bridge failed; output withheld")
			return
		}
		_, _ = io.WriteString(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"message\":\"CLI bridge failed; output withheld\"}}\n\n")
		_ = http.NewResponseController(w).Flush()
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.ctx.Done():
			return context.Cause(s.ctx)
		case item := <-s.events:
			if item.err != nil {
				return item.err
			}
			var ev struct {
				Type    string         `json:"type"`
				Message map[string]any `json:"message"`
				Index   int            `json:"index"`
				Block   messageBlock   `json:"content_block"`
				Delta   struct {
					Type         string          `json:"type"`
					Text         string          `json:"text"`
					Thinking     string          `json:"thinking"`
					Signature    string          `json:"signature"`
					PartialJSON  string          `json:"partial_json"`
					StopReason   string          `json:"stop_reason"`
					StopSequence string          `json:"stop_sequence"`
					Safeguards   json.RawMessage `json:"safeguard_results"`
				} `json:"delta"`
				Usage json.RawMessage `json:"usage"`
			}
			if json.Unmarshal(item.data, &ev) != nil {
				return errCLIProtocol
			}
			switch ev.Type {
			case "message_start":
				response = ev.Message
				if response == nil {
					return errCLIProtocol
				}
				// A CLI result can supply counters missing from message_start.
				if response["usage"] == nil {
					response["usage"] = map[string]any{}
				}
				response["model"] = s.request.Model
			case "content_block_start":
				if ev.Index != len(content) {
					return errCLIProtocol
				}
				content = append(content, ev.Block)
				if s.request.isNative() {
					var raw struct {
						Block map[string]json.RawMessage `json:"content_block"`
					}
					_ = json.Unmarshal(item.data, &raw)
					originalContent = append(originalContent, raw.Block)
				}
			case "content_block_delta":
				if ev.Index < 0 || ev.Index >= len(content) {
					return errCLIProtocol
				}
				if s.request.isNative() && runtime.MergeMessagesCitation(originalContent[ev.Index], item.data) != nil {
					return errCLIProtocol
				}
				if s.request.isNative() && runtime.MergeMessagesCompaction(originalContent[ev.Index], item.data) != nil {
					return errCLIProtocol
				}
				switch ev.Delta.Type {
				case "text_delta":
					content[ev.Index].Text += ev.Delta.Text
				case "thinking_delta":
					content[ev.Index].Thinking += ev.Delta.Thinking
				case "signature_delta":
					content[ev.Index].Signature += ev.Delta.Signature
				}
				if ev.Delta.Type == "input_json_delta" {
					if string(content[ev.Index].Input) == "{}" {
						content[ev.Index].Input = nil
					}
					content[ev.Index].Input = append(content[ev.Index].Input, ev.Delta.PartialJSON...)
				}
			case "message_delta":
				response["stop_reason"] = ev.Delta.StopReason
				if s.request.isNative() && runtime.MergeMessagesResponseDelta(response, item.data) != nil {
					return errCLIProtocol
				}
				if len(ev.Delta.Safeguards) > 0 {
					response["safeguard_results"] = ev.Delta.Safeguards
				}
				if ev.Delta.StopSequence != "" {
					response["stop_sequence"] = ev.Delta.StopSequence
				}
				if len(ev.Usage) > 0 {
					var usage map[string]any
					_ = json.Unmarshal(ev.Usage, &usage)
					prior, _ := response["usage"].(map[string]any)
					if prior == nil {
						return errCLIProtocol
					}
					for k, v := range usage {
						prior[k] = v
					}
					response["usage"] = prior
				}
			case "message_stop":
				waiting := response["stop_reason"] == "tool_use" && !s.request.isNative()
				s.mu.Lock()
				s.waiting = waiting
				if waiting {
					s.idleSince = b.clock.Now()
					roundTools := make(map[string]*pendingTool)
					for _, block := range content {
						if block.Type != "tool_use" {
							continue
						}
						call := s.pending[block.ID]
						if call == nil || call.delivered {
							s.mu.Unlock()
							return errCLIProtocol
						}
						roundTools[block.ID] = call
					}
					if len(roundTools) == 0 {
						s.mu.Unlock()
						return errCLIProtocol
					}
					s.roundTools = roundTools
				}
				if waiting || s.answered {
					body, _ := json.Marshal(content)
					history := append(append([]bridgeMessage(nil), s.messages...), bridgeMessage{Role: "assistant", Content: body})
					s.history = s.historyHash(history)
					s.historyTurns = s.historyDigests(history)
					s.historyCount = len(history)
				}
				s.mu.Unlock()
				if waiting {
					s.touch()
				}
				response["content"] = content
				if s.request.isNative() {
					response["content"] = preserveMessagesContent(originalContent, content)
				}
				if !stream {
					for _, block := range content {
						if len(block.Input) > 0 && !json.Valid(block.Input) {
							return errCLIProtocol
						}
					}
				}
			}
			if stream {
				if !started {
					w.Header().Set("Content-Type", "text/event-stream")
					w.Header().Set("Cache-Control", "no-cache")
					started = true
				}
				data := item.data
				if ev.Type == "message_start" {
					var obj map[string]any
					_ = json.Unmarshal(data, &obj)
					obj["message"] = response
					data, _ = json.Marshal(obj)
				}
				if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, data); err != nil {
					return err
				}
				if err := http.NewResponseController(w).Flush(); err != nil {
					return err
				}
			}
			if ev.Type == "message_stop" {
				if !stream {
					w.Header().Set("Content-Type", "application/json")
					return json.NewEncoder(w).Encode(response)
				}
				return nil
			}
		}
	}
}
