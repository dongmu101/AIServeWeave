package claudecode

import (
	"encoding/json"
	"slices"
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliphase"
)

// Applies to text piped into print mode, not structured input or native documents.
// 只限制以纯文本管道送入 CLI 的内容，不限制结构化输入和原生文档。
const maxPipedTextBytes = 10 << 20

func promptTooLong(status int) error {
	return &runtime.RuntimeError{Code: runtime.ErrorCapability, Kind: runtime.KindClaude, Operation: "messages",
		StatusCode: status, Message: "capability_rejected: prompt_too_long"}
}

// Keep only bounded facts. A retained MCP process can serve several public rounds.
// 只保留固定分类和数值。同一个 MCP 进程可以服务多个公开回合。
type headlessStats struct {
	retries       map[string]uint32
	count         uint32
	delay         time.Duration
	pluginErrors  int
	modelMismatch bool
	usageFallback bool
	usageMismatch bool
}

func (s *messagesSession) noteRetry(line []byte) {
	var event struct {
		Status int    `json:"error_status"`
		Error  string `json:"error"`
		Delay  int64  `json:"retry_delay_ms"`
	}
	// Optional diagnostic fields must not invalidate a generation.
	// 可选诊断字段解析失败不影响推理。
	if json.Unmarshal(line, &event) != nil {
		return
	}
	reason := "other"
	switch {
	case event.Status == 429 || event.Error == "rate_limit":
		reason = "rate_limit"
	case event.Status == 529 || event.Error == "overloaded":
		reason = "overloaded"
	case event.Status == 401 || event.Status == 403 || event.Error == "authentication_failed" || event.Error == "oauth_org_not_allowed" || event.Error == "cloud_credential_error":
		reason = "authentication"
	case event.Status >= 500 && event.Status <= 599 || event.Error == "server_error":
		reason = "server_error"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stats.retries == nil {
		s.stats.retries = make(map[string]uint32)
	}
	s.stats.retries[reason]++
	s.stats.count++
	if event.Delay > 0 && event.Delay <= (24*time.Hour).Milliseconds() {
		s.stats.delay = min(24*time.Hour, s.stats.delay+time.Duration(event.Delay)*time.Millisecond)
	}
}

func (s *messagesSession) takeStats() headlessStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	stats := s.stats
	s.stats = headlessStats{}
	return stats
}

func (stats headlessStats) report(sink runtime.Metrics, id string, attrs []any) []any {
	if stats.pluginErrors != 0 {
		attrs = append(attrs, "cli_plugin_errors", stats.pluginErrors)
	}
	if stats.modelMismatch {
		attrs = append(attrs, "cli_model_mismatch", true)
	}
	if stats.usageFallback {
		attrs = append(attrs, "cli_usage_fallback", true)
	}
	if stats.usageMismatch {
		attrs = append(attrs, "cli_usage_mismatch", true)
	}
	if stats.count == 0 {
		return attrs
	}
	if sink != nil {
		for reason, n := range stats.retries {
			sink.Counter(cliphase.MetricClaudeRetries, map[string]string{"runtime_id": id, "reason": reason}).Add(float64(n))
		}
		sink.Counter(cliphase.MetricClaudeRetryDelay, map[string]string{"runtime_id": id}).Add(stats.delay.Seconds())
	}
	return append(attrs, "cli_api_retries", stats.count, "cli_retry_delay_ms", stats.delay.Milliseconds(), "cli_retry_reasons", stats.retries)
}

// A cached MCP server may be pending until the first call. Older CLIs can
// omit server metadata entirely. Never accept an unexpected local server.
// 缓存工具列表的服务可延迟连接，旧版可缺少服务元数据。禁止额外本机服务。
func (s *messagesSession) checkInit(line []byte, tools []string, lineNumber int) error {
	var init struct {
		Servers        []struct{ Name, Status string } `json:"mcp_servers"`
		ServerErrors   []struct{ Name string }         `json:"mcp_server_errors"`
		PluginErrors   []json.RawMessage               `json:"plugin_errors"`
		Model          string                          `json:"model"`
		PermissionMode string                          `json:"permissionMode"`
	}
	fail := func(reason string) error { return &cliEventError{line: lineNumber, reason: reason} }
	if json.Unmarshal(line, &init) != nil {
		return fail("invalid_init")
	}
	s.mu.Lock()
	s.stats.pluginErrors = len(init.PluginErrors)
	s.stats.modelMismatch = init.Model != "" && s.request.cliModel != "" && init.Model != s.request.cliModel
	s.mu.Unlock()
	// Neither mode is ever requested by this adapter. Older CLIs can omit the field.
	// 本适配器不会请求放行权限或自动编辑。旧版 CLI 可以省略该字段。
	if init.PermissionMode == "bypassPermissions" || init.PermissionMode == "acceptEdits" {
		return &cliEventError{line: lineNumber, reason: "unexpected_permission_mode", cause: errUnsafeTools}
	}
	native := s.request.isNative()
	required := !native && len(s.request.Tools) > 0
	for _, problem := range init.ServerErrors {
		if required && problem.Name == "aisw_bridge" {
			return fail("mcp_bridge_invalid")
		}
	}
	found := false
	for _, server := range init.Servers {
		if native || server.Name != "aisw_bridge" || found {
			return &cliEventError{line: lineNumber, reason: "unexpected_mcp_server", cause: errUnsafeTools}
		}
		found = true
		if required && server.Status != "connected" && server.Status != "pending" {
			return fail("mcp_bridge_unavailable")
		}
	}
	if required && !found {
		// Without server metadata the actual bridge registrations are our evidence.
		// 没有服务元数据时，以实际注册的桥接工具为准。
		if init.Servers != nil || !slices.Contains(tools, "mcp__aisw_bridge__"+bridgeToolName(0)) {
			return fail("mcp_bridge_missing")
		}
	}
	return nil
}
