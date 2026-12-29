package claudecode

import (
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliphase"
)

// CLISessionLoad must not delay the control heartbeat behind a CLI launch,
// history verification or process cleanup. Omit a contended sample.
// 心跳不等待会话锁，繁忙时本次省略采样。
func (r *Runtime) CLISessionLoad() (runtime.CLISessionLoad, bool) {
	l, ok := r.bridge.sessionLoad()
	if ok && r.metrics != nil {
		for state, value := range map[string]uint32{
			"starting": l.Starting, "generating": l.Generating, "waiting_tool": l.WaitingTool,
			"reclaimable": l.Reclaimable, "closing": l.Closing, "available": l.Available,
		} {
			r.metrics.Gauge(cliphase.MetricClaudeSessions, map[string]string{"runtime_id": r.cfg.ID, "state": state}).Set(float64(value))
		}
	}
	return l, ok
}

func (b *messagesBridge) sessionLoad() (runtime.CLISessionLoad, bool) {
	var l runtime.CLISessionLoad
	if !b.mu.TryLock() {
		return l, false
	}
	defer b.mu.Unlock()
	// A CLI idle for a next prompt gives its slot up at once, so it counts as free.
	// 等待下一个提问的 CLI 会立即让出名额，因此按空闲计算。
	available := b.capacity - len(b.sessions) + countIdle(b.sessions)
	if a := b.account; a != nil {
		if !a.mu.TryLock() {
			return l, false
		}
		slots := maxSessions - len(a.sessions) + countIdle(a.sessions)
		if a.check != nil {
			slots--
		}
		if !a.since.IsZero() {
			slots = 0
		}
		a.mu.Unlock()
		available = min(available, slots)
	}
	if !b.closed {
		l.Available = uint32(max(0, available))
	}
	for s := range b.sessions {
		if !s.mu.TryLock() {
			return runtime.CLISessionLoad{}, false
		}
		switch {
		case s.ctx.Err() != nil:
			l.Closing++
		case s.idlePrompt.Load() != 0:
		case s.waiting:
			l.WaitingTool++
			if !s.busy {
				l.Reclaimable++
			}
		case !s.initialized:
			l.Starting++
		default:
			l.Generating++
		}
		s.mu.Unlock()
	}
	return l, true
}

// Timings belong to one public round, even when the process spans many.
// 一个进程可跨回合，每次公开请求单独计时。
type bridgeRound struct {
	mode   string
	start  time.Time
	phases map[string]time.Duration
	// hidden counts undeclared tool calls the CLI answered itself, with the
	// last one's fixed classification (see messagesRequest.undeclaredTool).
	// hidden 统计由 CLI 自行答复的未声明工具调用，并保留最后一次的固定分类。
	hidden          int
	hiddenKind      string
	hiddenInHistory bool
	// restoreReason says why a round resumed in a new CLI (a fixed category),
	// and history names what changed when the reason is history_mismatch.
	// restoreReason 说明回合为何在新 CLI 中恢复（固定分类）；原因为 history_mismatch 时
	// history 说明历史改了哪部分。
	restoreReason string
	history       *historyDiff
	// reuseMiss says why a new CLI was started although an idle one holds the
	// same conversation.
	// reuseMiss 说明为何在空闲 CLI 持有同一对话时仍启动了新 CLI。
	reuseMiss *reuseMiss
	// usage totals the token counts the upstream reported for every sampling
	// of the round, keyed as usageCounts; a count it left out stays absent.
	// usage 合计上游为本回合每次采样报告的 token 数，键同 usageCounts；上游没有给出的
	// 计数保持缺失。
	usage     map[string]uint64
	samplings int
}

// noteUsage adds one finished sampling's token counts to the round.
// noteUsage 把一次已结束采样的 token 数计入本回合。
func (s *messagesSession) noteUsage(counts map[string]uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.round.samplings++
	if s.round.usage == nil {
		s.round.usage = make(map[string]uint64)
	}
	for key, n := range counts {
		s.round.usage[key] += n
	}
}

// fillUsage supplies counts the stream left out from the CLI's final result.
// fillUsage 用 CLI 的最终结果补齐流式事件缺少的计数。
func (s *messagesSession) fillUsage(counts map[string]uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, n := range counts {
		if _, known := s.round.usage[key]; !known && s.round.usage != nil {
			s.round.usage[key] = n
		}
	}
}

// usageAttrs are the log fields of a round's usage. The cache read share of
// input_tokens + cache_read_tokens + cache_write_tokens is its cache hit rate.
// usageAttrs 是回合用量的日志字段。cache_read_tokens 占 input_tokens、cache_read_tokens、
// cache_write_tokens 之和的比例就是缓存命中率。
func (r bridgeRound) usageAttrs() []any {
	if r.samplings == 0 {
		return nil
	}
	attrs := []any{"bridge_samplings", r.samplings}
	for _, field := range [...]struct{ name, key string }{
		{"bridge_input_tokens", "input_tokens"},
		{"bridge_cache_read_tokens", "cache_read_input_tokens"},
		{"bridge_cache_write_tokens", "cache_creation_input_tokens"},
		{"bridge_cache_write_1h_tokens", "cache_creation.ephemeral_1h_input_tokens"},
		{"bridge_output_tokens", "output_tokens"},
	} {
		if n, ok := r.usage[field.key]; ok {
			attrs = append(attrs, field.name, n)
		}
	}
	return attrs
}

// noteHiddenTool records an undeclared tool call kept from the client.
// noteHiddenTool 记录一次未转发给客户端的未声明工具调用。
func (s *messagesSession) noteHiddenTool(kind string, inHistory bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.round.hidden++
	s.round.hiddenKind, s.round.hiddenInHistory = kind, inHistory
}

func (s *messagesSession) markBridge(phase string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if phase == "cli_ready" {
		s.initialized = true
	}
	if s.round.start.IsZero() {
		return
	}
	if _, ok := s.round.phases[phase]; !ok {
		s.round.phases[phase] = time.Since(s.round.start)
	}
}

func (s *messagesSession) startBridge(mode string) {
	s.round = bridgeRound{mode: mode, start: time.Now(), phases: make(map[string]time.Duration)}
}

func (s *messagesSession) reportBridge(sink runtime.Metrics, runtimeID string, attrs []any) []any {
	s.mu.Lock()
	round := s.round
	s.round = bridgeRound{}
	s.mu.Unlock()
	if round.start.IsZero() {
		return attrs
	}
	round.phases["round"] = time.Since(round.start)
	attrs = append(attrs, "bridge_mode", round.mode)
	if sink != nil {
		sink.Counter(cliphase.MetricClaudeBridgeEvents, map[string]string{"runtime_id": runtimeID, "event": round.mode}).Add(1)
	}
	attrs = append(attrs, round.usageAttrs()...)
	if round.hidden > 0 {
		attrs = append(attrs, "bridge_hidden_tool_calls", round.hidden, "bridge_hidden_tool_kind", round.hiddenKind, "bridge_hidden_tool_in_history", round.hiddenInHistory)
		if sink != nil {
			sink.Counter(cliphase.MetricClaudeBridgeEvents, map[string]string{"runtime_id": runtimeID, "event": "hidden_tool_call"}).Add(float64(round.hidden))
		}
	}
	if round.restoreReason != "" {
		attrs = append(attrs, "bridge_restore_reason", round.restoreReason)
		attrs = append(attrs, round.history.attrs("bridge_")...)
		if sink != nil {
			sink.Counter(cliphase.MetricClaudeBridgeEvents, map[string]string{"runtime_id": runtimeID, "event": "restore_" + round.restoreReason}).Add(1)
		}
	}
	attrs = append(attrs, round.reuseMiss.attrs()...)
	for phase, d := range round.phases {
		attrs = append(attrs, "bridge_"+phase+"_ms", d.Milliseconds())
		if sink != nil {
			sink.Histogram(cliphase.MetricClaudeBridgeSeconds, map[string]string{"runtime_id": runtimeID, "phase": phase}).Observe(d.Seconds())
		}
	}
	return attrs
}

func (b *messagesBridge) countEvent(event string) {
	if b.metrics != nil {
		b.metrics.Counter(cliphase.MetricClaudeBridgeEvents, map[string]string{"runtime_id": b.runtimeID, "event": event}).Add(1)
	}
}
