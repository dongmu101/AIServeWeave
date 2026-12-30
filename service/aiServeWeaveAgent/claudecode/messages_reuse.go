package claudecode

import (
	"context"
	"io"
	"time"

	"AIServeWeave/common/runtime"
)

// idlePromptTimeout bounds how long a CLI that has answered stays for the
// caller's next prompt. The process costs memory while idle, and its slot is
// given up at once to any request that needs one.
// idlePromptTimeout 限定已回答完的 CLI 等待调用方下一个提问的时长。进程空闲时占用内存；一旦
// 有请求需要名额，其名额会立即让出。
const idlePromptTimeout = 15 * time.Minute

// retainsCLI reports whether the round's CLI stays for further prompts. A
// request without tools is typically a one-off (a title, a summary), and a
// matched stop sequence ends the CLI, so neither is worth keeping.
// retainsCLI 报告本回合的 CLI 是否保留以接收后续提问。不带工具的请求通常只有一次（标题、摘要），
// 命中停止序列会结束 CLI，两者都不值得保留。
func (r messagesRequest) retainsCLI() bool {
	return r.needsMCPBridge() && len(r.StopSequences) == 0
}

// feedCLI writes prompt and then each further prompt to the CLI, whose input
// stays open in between. The returned function stops it; the caller has waited
// for the process by then, which closed stdin and failed any write in progress.
// feedCLI 向 CLI 写入 prompt 以及之后的每个提问，其间保持输入打开。返回的函数用于停止写入；
// 调用方届时已等待进程退出，stdin 随之关闭，进行中的写入会失败返回。
func (s *messagesSession) feedCLI(stdin io.WriteCloser, prompt string) (stop func()) {
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		defer stdin.Close()
		for {
			if _, err := io.WriteString(stdin, prompt); err != nil {
				return // the reader reports the exited process / 由读取方报告进程退出
			}
			select {
			case prompt = <-s.prompts:
			case <-quit:
				return
			}
		}
	}()
	return func() { close(quit); <-done }
}

// finishRound releases the session after its public round and reports whether it
// stays: for tool results, or for the next prompt.
// finishRound 在公开回合结束后释放会话，并报告会话是否保留：等待工具结果，或等待下一个提问。
func (s *messagesSession) finishRound(err error, now time.Time) (kept bool) {
	s.mu.Lock()
	s.busy = false
	answered := s.answered
	s.answered = false
	kept = err == nil && (s.waiting || answered) && !s.request.isNative()
	if kept && answered {
		s.idlePrompt.Store(max(1, now.UnixNano()))
	}
	s.mu.Unlock()
	if kept {
		s.touch()
	}
	return kept
}

// claimIdle takes s out of the wait for a prompt. Only one caller wins: the
// request that continues it, or whoever reclaims its slot.
// claimIdle 使 s 不再等待提问。只有一个调用方能成功：继续该会话的请求，或回收其名额的一方。
func (s *messagesSession) claimIdle() bool {
	since := s.idlePrompt.Load()
	return since != 0 && s.idlePrompt.CompareAndSwap(since, 0)
}

// reclaimIdle cancels the one of sessions idle for a prompt the longest and
// returns it, or nil when none is.
// reclaimIdle 取消 sessions 中等待提问最久的会话并返回它；没有这样的会话时返回 nil。
func reclaimIdle[V any](sessions map[*messagesSession]V) *messagesSession {
	for {
		var victim *messagesSession
		var oldest int64
		for s := range sessions {
			if since := s.idlePrompt.Load(); since != 0 && s.ctx.Err() == nil && (victim == nil || since < oldest) {
				victim, oldest = s, since
			}
		}
		if victim == nil {
			return nil
		}
		if victim.idlePrompt.CompareAndSwap(oldest, 0) {
			victim.cancel()
			return victim
		}
	}
}

func countIdle[V any](sessions map[*messagesSession]V) int {
	n := 0
	for s := range sessions {
		if s.idlePrompt.Load() != 0 && s.ctx.Err() == nil {
			n++
		}
	}
	return n
}

// reuseMiss says why a request did not continue an idle CLI that holds the same
// conversation: a fixed category, with the changed settings' names or how the
// caller changed the history.
// reuseMiss 说明请求为何没有继续持有同一对话的空闲 CLI：固定分类，并附带变更设置的名称或历史的
// 变化方式。
type reuseMiss struct {
	reason  string
	changes []string
	history *historyDiff
}

func (m *reuseMiss) attrs() []any {
	if m == nil {
		return nil
	}
	attrs := []any{"bridge_reuse_miss", m.reason}
	if len(m.changes) > 0 {
		attrs = append(attrs, "bridge_config_changes", m.changes)
	}
	return append(attrs, m.history.attrs("bridge_")...)
}

// resumeIdleLocked continues the conversation in the CLI that gave its last
// answer, so the model keeps its own context and the upstream its cache, instead
// of folding the history into a transcript for a new CLI. The caller must have
// extended exactly the history that CLI holds with user prompts and changed no
// setting. It returns nil when no session fits. The caller holds b.mu, which is
// released while attachments in the new prompt are converted.
//
// resumeIdleLocked 在给出上一个回答的 CLI 中继续对话，使模型保留自己的上下文、上游保留缓存，
// 而不必把历史折叠成文本记录交给新 CLI。调用方必须只在该 CLI 持有的历史之后追加用户提问，且
// 没有改变任何设置。没有合适的会话时返回 nil。调用方持有 b.mu；转换新提问中的附件期间会释放它。
func (b *messagesBridge) resumeIdleLocked(ctx context.Context, owner principal, req messagesRequest) (*messagesSession, *reuseMiss, error) {
	if !req.retainsCLI() || b.incompatible != "" || !b.account.allows(req.Model) {
		return nil, nil, nil
	}
	var match *messagesSession
	var since int64
	var miss *reuseMiss
	for s := range b.sessions {
		at := s.idlePrompt.Load()
		if at == 0 || s.owner != owner || s.ctx.Err() != nil || at < since {
			continue
		}
		s.mu.Lock()
		reason := s.reuseMismatch(req)
		if reason == nil && !b.sameLogin(s.loginDigest) {
			reason = &reuseMiss{reason: "login"}
		}
		s.mu.Unlock()
		switch {
		case reason == nil:
			match, since = s, at
		case reason.reason != "":
			miss = reason
		}
	}
	if match == nil {
		return nil, miss, nil
	}
	if !match.idlePrompt.CompareAndSwap(since, 0) {
		return nil, &reuseMiss{reason: "session_gone"}, nil
	}
	match.mu.Lock()
	match.busy = true
	added := req
	added.Messages = req.Messages[match.historyCount:]
	match.mu.Unlock()
	b.mu.Unlock()
	prompt, err := (&messagesSession{request: added, processor: b.processor, attachments: b.attachments, owner: owner}).nextPrompt(ctx)
	b.mu.Lock()
	match.mu.Lock()
	if match.ctx.Err() != nil {
		match.busy = false
		match.mu.Unlock()
		return nil, &reuseMiss{reason: "session_gone"}, nil
	}
	if err != nil {
		match.busy = false
		match.idlePrompt.Store(since)
		match.mu.Unlock()
		match.touch()
		return nil, nil, err
	}
	match.startBridge("reused")
	match.round.phases["idle"] = max(0, b.clock.Now().Sub(time.Unix(0, since)))
	match.toolDelivery = runtime.ToolDeliveryUnknown
	match.messages, match.prompted = req.Messages, true
	match.mu.Unlock()
	match.prompts <- prompt // holds one, and the session has no other outstanding / 容量为一，且会话没有其他未取走的提问
	match.touch()
	return match, nil, nil
}

// nextPrompt renders the user messages in s.request as one CLI input line.
// nextPrompt 把 s.request 中的用户消息渲染为一行 CLI 输入。
func (s *messagesSession) nextPrompt(ctx context.Context) (string, error) {
	messages, err := s.prepareMessages(ctx)
	if err != nil {
		return "", err
	}
	var content []messageBlock
	for _, m := range messages {
		list, _ := blocks(m.Content)
		content = append(content, list...)
	}
	input, err := newBridgeInput(content, true)
	return input.prompt, err
}

// reuseMismatch returns nil when req continues what s's CLI holds. A result with
// an empty reason means req is another conversation. The caller holds s.mu.
// reuseMismatch 在 req 是 s 的 CLI 所持对话的后续时返回 nil。返回的 reason 为空表示 req 属于
// 另一个对话。调用方持有 s.mu。
func (s *messagesSession) reuseMismatch(req messagesRequest) *reuseMiss {
	n := s.historyCount
	if n == 0 || len(req.Messages) == 0 {
		return &reuseMiss{}
	}
	if len(req.Messages) <= n || s.historyHash(req.Messages[:n]) != s.history {
		first := s.historyDigests(req.Messages[:1])
		if len(s.historyTurns) == 0 || !equalTurn(first[0], s.historyTurns[0]) {
			return &reuseMiss{}
		}
		return &reuseMiss{reason: "history", history: s.diffHistory(req.Messages[:min(n, len(req.Messages))])}
	}
	for _, m := range req.Messages[n:] {
		list, _ := blocks(m.Content)
		if m.Role != "user" || len(list) == 0 || holdsToolResult(list) {
			return &reuseMiss{reason: "history"}
		}
	}
	if sessionConfig(s.request) != sessionConfig(req) {
		return &reuseMiss{reason: "config", changes: sessionConfigChanges(s.request, req)}
	}
	return nil
}

// takePrompted reports whether a further prompt was sent since the last answer,
// and clears the mark.
// takePrompted 报告上一个回答之后是否已发送新的提问，并清除该标记。
func (s *messagesSession) takePrompted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	prompted := s.prompted
	s.prompted = false
	return prompted
}

// exitedIdle handles a retained CLI's end of output between rounds. It cancels
// the session, unless a prompt is already on its way to the CLI: that round must
// be told that it failed.
// exitedIdle 处理保留的 CLI 在两个回合之间结束输出的情况。它取消会话；若已有提问正发往该 CLI，
// 则返回 false，那个回合必须得到失败结果。
func (s *messagesSession) exitedIdle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.prompted {
		return false
	}
	s.cancel()
	return true
}

// nextTurn resets the reader for the turn that answers a further prompt.
// nextTurn 为回答后续提问的回合重置读取状态。
func (r *cliEventReader) nextTurn() {
	r.final, r.quota, r.rejection = nil, nil, nil
	r.refreshBusy, r.finished = false, false
	r.usage = cliTurnUsage{}
	r.turns++
}

func (a *accountGuard) allows(model string) bool {
	if a == nil {
		return true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.since.IsZero() && a.denialLocked(model) == nil
}
