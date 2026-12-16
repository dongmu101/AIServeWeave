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
func isOfficialClaudeClient(headers http.Header) bool {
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

type claudeExecutionPath string

const (
	claudeNative    claudeExecutionPath = "native"
	claudeMCPBridge claudeExecutionPath = "mcp_bridge"
)

// Decide once, before shaping the document. A guarded request uses the
// original Messages capability and must bypass cache rewrites and the bridge.
// 首次派发前选路。非空安全策略使用原 Messages 能力，保留原文并跳过缓存改写。
func (h *handlers) selectClaudeExecutionPath(r *http.Request, req anthropicMessagesRequest, doc map[string]json.RawMessage, passthrough bool) (claudeExecutionPath, string) {
	switch {
	case len(req.Safeguards) > 0:
		return claudeNative, "safeguards"
	case !passthrough:
		// Existing bridge IDs and older nodes already selected Messages.
		// 已有桥接 ID 和旧节点由能力选择阶段固定在 Messages 路径。
		return claudeMCPBridge, "messages_only"
	case len(req.resultIDs) > 0:
		return claudeNative, "native_tool_result"
	case isOfficialClaudeClient(r.Header):
		return claudeNative, "claude_code"
	case h.messagesSessions == nil:
		return claudeNative, "no_session_store"
	}
	if reason := requiresNativeFeatures(req, doc); reason != "" {
		return claudeNative, reason
	}

	// Never reshape a document that may be dispatched to another backend.
	// 可能交给其他运行时的请求保持原有协议。
	candidates := h.sched.MessagesCandidates(r.Context(), req.Model)
	if len(candidates) == 0 {
		return claudeNative, "no_bridge_candidate"
	}
	for _, c := range candidates {
		if c.Kind != runtime.KindClaude {
			return claudeNative, "other_runtime"
		}
	}
	return claudeMCPBridge, "claude_bridge"
}

// Return a fixed reason for native-only semantics. An empty reason means
// that the bridge can represent the request, regardless of the client.
// 返回必须保留原生语义的原因。空字符串表示桥接能够表达该请求。
func requiresNativeFeatures(req anthropicMessagesRequest, doc map[string]json.RawMessage) string {
	if _, ok := doc["context_management"]; ok {
		return "context_management"
	}
	for key := range doc {
		switch key {
		case "model", "messages", "system", "max_tokens", "stream", "metadata",
			"thinking", "output_config", "temperature", "stop_sequences",
			"tools", "tool_choice", "cache_control", "safeguards":
		default:
			return "native_option"
		}
	}
	if len(req.ToolChoice) > 0 {
		var choice map[string]json.RawMessage
		if json.Unmarshal(req.ToolChoice, &choice) != nil || len(choice) != 1 || blockType(choice) != "auto" {
			return "tool_choice"
		}
	}
	if len(req.OutputConfig) > 0 {
		var output map[string]json.RawMessage
		if json.Unmarshal(req.OutputConfig, &output) != nil || len(output) != 1 || output["effort"] == nil {
			return "output_config"
		}
	}
	if raw, ok := doc["tools"]; ok && !claudeBridgeTools(raw) {
		return "native_tool"
	}
	toolNames := make(map[string]bool, len(req.Tools))
	for _, tool := range req.Tools {
		toolNames[tool.Name] = true
	}
	if !claudeBridgeContent(req.System, toolNames) {
		return "native_content"
	}
	for _, message := range req.Messages {
		if !claudeBridgeContent(message.Content, toolNames) {
			return "native_content"
		}
	}
	return ""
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
