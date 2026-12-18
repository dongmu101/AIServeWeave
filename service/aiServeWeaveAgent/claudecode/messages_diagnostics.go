package claudecode

import (
	"context"
	"encoding/json"
	"errors"

	"AIServeWeave/common/reqid"
	"AIServeWeave/common/runtime"
)

// messagesRoundDiagnostics retains only fixed categories from delivered events.
// messagesRoundDiagnostics 只保留已投递事件的固定分类，不保留请求或判定载荷。
type messagesRoundDiagnostics struct {
	path, status string
}

func newMessagesRoundDiagnostics(native, guarded bool) *messagesRoundDiagnostics {
	switch {
	case guarded:
		return &messagesRoundDiagnostics{path: "native_safeguards", status: "missing"}
	case native:
		return &messagesRoundDiagnostics{path: "native", status: "not_requested"}
	}
	return &messagesRoundDiagnostics{path: "mcp_bridge", status: "not_requested"}
}

func (d *messagesRoundDiagnostics) observe(raw json.RawMessage) {
	if d.path != "native_safeguards" {
		return
	}
	var event struct {
		Type  string
		Delta struct {
			Results json.RawMessage `json:"safeguard_results"`
		}
	}
	if json.Unmarshal(raw, &event) != nil || event.Type != "message_delta" || len(event.Delta.Results) == 0 {
		return
	}
	var results []struct {
		Type   string
		Status struct{ Type string }
	}
	if json.Unmarshal(event.Delta.Results, &results) != nil {
		d.status = "invalid"
		return
	}
	for _, result := range results {
		if result.Type != "dangerous_tool_use" {
			continue
		}
		status := result.Status.Type
		switch status {
		case "available", "unsupported", "unavailable":
		default:
			status = "unknown"
		}
		if d.status == "missing" || d.status == status {
			d.status = status
		} else {
			d.status = "mixed"
		}
	}
}

// admissionError retains only fixed local categories, never caller-supplied data.
// admissionError 仅保留本地固定分类，不携带调用方提交的数据。
type admissionError struct {
	cause   error
	reason  string
	changes []string
	// history names what changed for continuation_history_mismatch.
	// history 说明 continuation_history_mismatch 时历史改了哪部分。
	history *historyDiff
}

func (e *admissionError) Error() string { return e.cause.Error() }
func (e *admissionError) Unwrap() error { return e.cause }

func rejectAdmission(cause error, reason string) error {
	return &admissionError{cause: cause, reason: reason}
}

// continuationMismatch inspects a session while its mutex is held.
// continuationMismatch 在持有会话锁时检查不匹配原因，仅返回固定分类及字段名。
func continuationMismatch(s *messagesSession, owner principal, req messagesRequest, results map[string]toolResult, last []messageBlock) error {
	reason := "continuation_tool_ids_mismatch"
	var changes []string
	var history *historyDiff
	delivered, unknown := false, false
	for id := range results {
		call := s.roundTools[id]
		delivered = delivered || (call != nil && call.delivered)
		unknown = unknown || call == nil
	}
	// A changed history alone resumes the round (see acquireContext), so it
	// is reported only after the reasons that actually blocked it, and its
	// diff accompanies whichever reason applies.
	// 仅历史变化时回合会恢复（见 acquireContext），因此排在真正阻止续接的原因之后；
	// 历史差异随实际原因一并记录。
	historyChanged := s.owner == owner && s.historyHash(req.Messages[:len(req.Messages)-1]) != s.history
	if historyChanged {
		history = s.diffHistory(req.Messages[:len(req.Messages)-1])
	}
	switch {
	case s.owner != owner:
		reason = "continuation_owner_mismatch"
	case s.ctx.Err() != nil:
		reason = "continuation_canceled"
	case s.busy:
		reason = "continuation_busy"
	case !s.waiting:
		reason = "continuation_not_waiting"
	case sessionConfig(s.request) != sessionConfig(req):
		reason = "continuation_config_mismatch"
		changes = sessionConfigChanges(s.request, req)
	case len(results) != len(s.roundTools):
		reason = "continuation_tool_count_mismatch"
	case delivered:
		reason = "continuation_already_delivered"
	case unknown:
		reason = "continuation_tool_ids_mismatch"
	case historyChanged:
		reason = "continuation_history_mismatch"
	case len(last) != len(results):
		reason = "continuation_extra_content"
	}
	return &admissionError{cause: errCallRejected, reason: reason, changes: changes, history: history}
}

// sessionConfigChanges names changed settings without logging their values or hashes.
// sessionConfigChanges 只列出变更设置的字段名，不记录值或哈希。
func sessionConfigChanges(a, b messagesRequest) []string {
	var changed []string
	for _, field := range []struct {
		name string
		a, b any
	}{
		{"model", a.Model, b.Model},
		{"max_tokens", a.MaxTokens, b.MaxTokens},
		{"system", a.System, b.System},
		{"tools", a.Tools, b.Tools},
		{"tool_choice", a.ToolChoice, b.ToolChoice},
		{"thinking", a.Thinking, b.Thinking},
		{"output_config", a.OutputConfig, b.OutputConfig},
		{"temperature", a.Temperature, b.Temperature},
		{"safeguards", a.Safeguards, b.Safeguards},
		{"stop_sequences", a.StopSequences, b.StopSequences},
		{"api_version", a.apiVersion, b.apiVersion},
		{"beta_features", a.betaFeatures, b.betaFeatures},
	} {
		if canonical(field.a) != canonical(field.b) {
			changed = append(changed, field.name)
		}
	}
	return changed
}

func (r *Runtime) rejectMessages(ctx context.Context, code runtime.ErrorCode, reason string, cause error) error {
	var rejected *admissionError
	if errors.As(cause, &rejected) {
		reason = rejected.reason
	}
	attrs := []any{"request_id", reqid.FromContext(ctx), "runtime_id", r.cfg.ID, "code", string(code), "reason", reason}
	if detail := runtime.ClaudeFilterReason(cause); detail != "" {
		attrs = append(attrs, "filter_reason", detail)
	}
	if rejected != nil && len(rejected.changes) > 0 {
		attrs = append(attrs, "config_changes", rejected.changes)
	}
	if rejected != nil {
		attrs = append(attrs, rejected.history.attrs("")...)
	}
	r.logger.Warn("Claude Messages request rejected", attrs...)
	failure := claudeError(code).(*runtime.RuntimeError)
	failure.RuntimeID = r.cfg.ID
	return failure
}
