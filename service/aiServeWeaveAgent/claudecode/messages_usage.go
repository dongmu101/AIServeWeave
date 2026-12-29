package claudecode

import (
	"encoding/json"
	"strconv"
	"strings"
)

// A result describes the whole CLI invocation. It is safe to use it for a
// single Messages turn only. Never apportion a retained MCP session's totals.
type cliTurnUsage struct {
	turns   int
	model   string
	stream  map[string]json.RawMessage
	pending json.RawMessage
}

var cliTokenKeys = [...]struct{ api, cli string }{
	{"input_tokens", "inputTokens"},
	{"output_tokens", "outputTokens"},
	{"cache_read_input_tokens", "cacheReadInputTokens"},
	{"cache_creation_input_tokens", "cacheCreationInputTokens"},
}

func (u *cliTurnUsage) start(event json.RawMessage, model string) {
	u.turns++
	u.stream = nil
	if u.turns != 1 {
		return
	}
	var start struct {
		Message struct {
			Model string
			Usage map[string]json.RawMessage
		}
	}
	if json.Unmarshal(event, &start) != nil {
		return
	}
	u.model = start.Message.Model
	if u.model == "" {
		u.model = model
	}
	u.stream = start.Message.Usage
	if u.stream == nil {
		u.stream = make(map[string]json.RawMessage)
	}
	// message_start only carries a provisional output count.
	delete(u.stream, "output_tokens")
}

// Only hold the final end_turn delta when there is a gap. Text, tool
// calls, explicit terminal stops and complete deltas stream immediately.
func (u *cliTurnUsage) hold(delta, usage json.RawMessage) bool {
	if u.stream == nil {
		return false
	}
	if len(usage) > 0 {
		var fields map[string]json.RawMessage
		if json.Unmarshal(usage, &fields) != nil {
			return false
		}
		for k, v := range fields {
			u.stream[k] = v
		}
	}
	if raw := u.stream["iterations"]; len(raw) > 0 && string(raw) != "null" && string(raw) != "[]" {
		u.stream = nil // Gateway accounts for each sampling iteration separately.
		return false
	}
	for _, key := range cliTokenKeys {
		if missingCount(u.stream[key.api]) {
			u.pending = delta
			return true
		}
	}
	if count, ok := tokenCount(u.stream["cache_creation_input_tokens"]); ok && count > 0 && missingCount(u.stream["cache_creation"]) {
		u.pending = delta
		return true
	}
	return false
}

func missingCount(raw json.RawMessage) bool { return len(raw) == 0 || string(raw) == "null" }

// The Gateway decodes JSON numbers as float64. Only copy exact, unsigned
// integers, never costs, arbitrary CLI fields or user-facing result text.
func tokenCount(raw json.RawMessage) (uint64, bool) {
	n, err := strconv.ParseUint(string(raw), 10, 53)
	return n, err == nil
}

func (u *cliTurnUsage) flush(s *messagesSession) error {
	if u.pending == nil {
		return nil
	}
	delta := u.pending
	u.pending = nil
	return s.send(delta, nil)
}

func (u *cliTurnUsage) reconcile(usage, modelUsage json.RawMessage, s *messagesSession) error {
	if u.stream == nil {
		return u.flush(s)
	}
	var totals, models, model map[string]json.RawMessage
	_ = json.Unmarshal(usage, &totals)
	if u.model != "" && json.Unmarshal(modelUsage, &models) == nil && len(models) == 1 {
		_ = json.Unmarshal(models[u.model], &model)
	}
	patch := make(map[string]json.RawMessage)
	mismatch := false
	for _, key := range cliTokenKeys {
		raw := totals[key.api]
		n, valid := tokenCount(raw)
		if other, ok := tokenCount(model[key.cli]); ok {
			if !valid {
				raw, n, valid = model[key.cli], other, true
			} else if other != n {
				mismatch = true
			}
		}
		if !valid {
			continue
		}
		if current := u.stream[key.api]; missingCount(current) {
			patch[key.api] = raw
			u.stream[key.api] = raw
		} else if actual, ok := tokenCount(current); ok && actual != n {
			mismatch = true
		}
	}
	if missingCount(u.stream["cache_creation"]) {
		if split := cacheCreationBreakdown(u.stream["cache_creation_input_tokens"], totals, model); split != nil {
			patch["cache_creation"] = split
		}
	}
	fallback := len(patch) > 0 && u.pending != nil
	if fallback {
		var event, delta map[string]json.RawMessage
		if json.Unmarshal(u.pending, &event) != nil {
			return u.flush(s)
		}
		if raw := event["usage"]; !missingCount(raw) && json.Unmarshal(raw, &delta) != nil {
			return u.flush(s)
		}
		for k, v := range delta {
			if _, replaced := patch[k]; !replaced {
				patch[k] = v
			}
		}
		event["usage"], _ = json.Marshal(patch)
		u.pending, _ = json.Marshal(event)
	}
	s.fillUsage(usageCounts(u.stream))
	s.mu.Lock()
	s.stats.usageFallback = fallback
	s.stats.usageMismatch = mismatch
	s.mu.Unlock()
	return u.flush(s)
}

// Cache durations are a breakdown of the write count, never extra input.
func cacheCreationBreakdown(total json.RawMessage, totals, model map[string]json.RawMessage) json.RawMessage {
	writes, ok := tokenCount(total)
	if !ok || writes == 0 {
		return nil
	}
	var split map[string]json.RawMessage
	_ = json.Unmarshal(totals["cache_creation"], &split)
	out := make(map[string]uint64)
	var sum uint64
	for _, key := range []struct{ api, cli string }{
		{"ephemeral_1h_input_tokens", "cacheCreationEphemeral1hInputTokens"},
		{"ephemeral_5m_input_tokens", "cacheCreationEphemeral5mInputTokens"},
	} {
		n, valid := tokenCount(split[key.api])
		if !valid {
			n, valid = tokenCount(model[key.cli])
		}
		if valid {
			out[key.api] = n
			sum += n
		}
	}
	if sum != writes {
		return nil
	}
	raw, _ := json.Marshal(out)
	return raw
}

// samplingUsage collects the usage of the model calls a bridged round merges
// into one public message. The CLI answers a tool call it cannot run (one the
// round did not declare) itself and samples again; those samplings stay
// hidden, so their counts are added to the message the client sees.
// samplingUsage 汇总桥接回合合并进同一条公开消息的各次模型调用的用量。CLI 自己答复它无法
// 执行的工具调用（本回合未声明的工具）并再次采样；这些采样不对外展示，因此其计数加到客户端
// 看到的那条消息上。
type samplingUsage struct {
	carry   map[string]uint64          // hidden samplings' totals / 已隐藏采样的合计
	current map[string]json.RawMessage // this sampling: message_start then message_delta / 本次采样
}

// begin records a message_start's usage as the current sampling.
func (u *samplingUsage) begin(event json.RawMessage) {
	var start struct {
		Message struct {
			Usage map[string]json.RawMessage `json:"usage"`
		} `json:"message"`
	}
	_ = json.Unmarshal(event, &start)
	u.current = start.Message.Usage
	if u.current == nil {
		u.current = make(map[string]json.RawMessage)
	}
}

// update overlays a message_delta's usage on the current sampling.
func (u *samplingUsage) update(usage json.RawMessage) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(usage, &fields) != nil {
		return
	}
	if u.current == nil {
		u.current = make(map[string]json.RawMessage)
	}
	for k, v := range fields {
		u.current[k] = v
	}
}

// hide adds the current sampling to the carried totals.
func (u *samplingUsage) hide() {
	if u.carry == nil {
		u.carry = make(map[string]uint64)
	}
	for key, n := range usageCounts(u.current) {
		u.carry[key] += n
	}
	u.current = nil
}

// merged returns the current sampling's usage with the carried totals added,
// or nil when nothing was carried.
func (u *samplingUsage) merged() json.RawMessage {
	if len(u.carry) == 0 {
		return nil
	}
	out := make(map[string]json.RawMessage, len(u.current)+len(cliTokenKeys))
	for k, v := range u.current {
		out[k] = v
	}
	counts := usageCounts(u.current)
	split := make(map[string]json.RawMessage)
	_ = json.Unmarshal(u.current["cache_creation"], &split)
	for key, n := range u.carry {
		total, _ := json.Marshal(counts[key] + n)
		if name, nested := strings.CutPrefix(key, "cache_creation."); nested {
			split[name] = total
		} else {
			out[key] = total
		}
	}
	if len(split) > 0 {
		out["cache_creation"], _ = json.Marshal(split)
	}
	raw, _ := json.Marshal(out)
	return raw
}

// usageCounts reads the token counts of a usage object, the cache write
// breakdown under "cache_creation.<key>".
func usageCounts(usage map[string]json.RawMessage) map[string]uint64 {
	out := make(map[string]uint64)
	for _, key := range cliTokenKeys {
		if n, ok := tokenCount(usage[key.api]); ok {
			out[key.api] = n
		}
	}
	var split map[string]json.RawMessage
	if json.Unmarshal(usage["cache_creation"], &split) == nil {
		for k, v := range split {
			if n, ok := tokenCount(v); ok {
				out["cache_creation."+k] = n
			}
		}
	}
	return out
}
