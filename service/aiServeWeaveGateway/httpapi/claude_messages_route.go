package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"AIServeWeave/common/runtime"
)

// These product names are compatibility hints only, never authentication.
// A Harness plugin may use Claude Code's User-Agent with separate attribution.
// 产品名仅用于协议适配，不参与鉴权。Harness 插件可能与 Claude Code 共用 User-Agent。
func claudeCodeClient(headers http.Header) bool {
	product := func(value string) string {
		name, _, _ := strings.Cut(strings.TrimSpace(value), " ")
		name, _, _ = strings.Cut(name, "/")
		return strings.ToLower(name)
	}
	for _, value := range headers.Values("X-DSH-Attribution") {
		if product(value) == "deepseek-harness" {
			return false
		}
	}
	switch product(headers.Get("User-Agent")) {
	case "claude-cli", "claude-code", "claude-vscode":
		return true
	}
	return false
}

// Only unguarded Messages eligible for native passthrough reach this decision.
// Existing bridge IDs already take the authenticated continuation path.
// 这里只处理可原生直通且不带安全策略的请求，桥接工具 ID 已优先进入会话认证流程。
func (h *handlers) preferClaudeBridge(r *http.Request, req anthropicMessagesRequest, doc map[string]json.RawMessage) (bool, string) {
	if claudeCodeClient(r.Header) {
		return false, "claude_code"
	}
	if h.messagesSessions == nil {
		return false, "no_session_store"
	}
	if len(nativeResultIDs(req)) != 0 {
		return false, "native_tool_result"
	}
	// Do not downgrade native-only options or server tools into client tools.
	// 仅转换桥接可以表达的参数，服务端工具不可改成客户端工具。
	for key := range doc {
		switch key {
		case "model", "messages", "system", "max_tokens", "stream", "metadata",
			"thinking", "output_config", "temperature", "stop_sequences",
			"tools", "tool_choice", "cache_control":
		default:
			return false, "native_option"
		}
	}
	if len(req.ToolChoice) > 0 {
		var choice map[string]json.RawMessage
		if json.Unmarshal(req.ToolChoice, &choice) != nil || len(choice) != 1 || blockType(choice) != "auto" {
			return false, "tool_choice"
		}
	}
	if len(req.OutputConfig) > 0 {
		var output map[string]json.RawMessage
		if json.Unmarshal(req.OutputConfig, &output) != nil || len(output) != 1 || output["effort"] == nil {
			return false, "output_config"
		}
	}
	if raw, ok := doc["tools"]; ok && !claudeBridgeTools(raw) {
		return false, "native_tool"
	}
	toolNames := make(map[string]bool, len(req.Tools))
	for _, tool := range req.Tools {
		toolNames[tool.Name] = true
	}
	if !claudeBridgeContent(req.System, toolNames) {
		return false, "native_content"
	}
	for _, message := range req.Messages {
		if !claudeBridgeContent(message.Content, toolNames) {
			return false, "native_content"
		}
	}
	candidates := h.sched.MessagesCandidates(r.Context(), req.Model)
	if len(candidates) == 0 {
		return false, "no_bridge_candidate"
	}
	for _, c := range candidates {
		if c.Kind != runtime.KindClaude {
			return false, "other_runtime"
		}
	}
	return true, "claude_bridge"
}

// nativeBridgeShape retains only the name, description and schema.
// nativeBridgeShape 只保留名称、说明和参数结构，不丢弃影响行为的额外配置。
func claudeBridgeTools(raw json.RawMessage) bool {
	var tools []map[string]json.RawMessage
	if json.Unmarshal(raw, &tools) != nil {
		return false
	}
	for _, tool := range tools {
		for key, value := range tool {
			switch key {
			case "name", "description", "input_schema", "cache_control":
			case "type":
				if blockType(tool) != "custom" {
					return false
				}
			case "defer_loading", "strict":
				if string(value) != "false" {
					return false
				}
			default:
				return false
			}
		}
	}
	return true
}

// Leave server tool history, citations and other native blocks intact.
// Inspect only routing fields, without copying embedded media.
// 历史中的服务端工具、引用及其他原生块保持原样。只读取选路字段，不复制媒体。
func claudeBridgeContent(raw json.RawMessage, toolNames map[string]bool) bool {
	if len(raw) == 0 || raw[0] == '"' {
		return true
	}
	var blocks []struct {
		Type, Name        string
		Source            *struct{ Type string }
		Citations, Caller json.RawMessage
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return false
	}
	for _, b := range blocks {
		if b.Citations != nil || b.Caller != nil {
			return false
		}
		switch b.Type {
		case "text", "thinking", "redacted_thinking", "tool_result":
		case "image", "document", "video":
			if b.Source == nil || b.Source.Type != "base64" {
				return false
			}
		case "tool_use":
			if !toolNames[b.Name] {
				return false
			}
		default:
			return false
		}
	}
	return true
}
