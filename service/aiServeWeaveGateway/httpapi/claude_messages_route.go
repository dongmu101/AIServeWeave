package httpapi

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

var claudeSessionUUID = regexp.MustCompile(`(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// These headers are compatibility hints only, never authentication.
// A Harness plugin may use Claude Code's User-Agent with separate attribution.
// 产品名仅用于协议适配，不参与鉴权。Harness 插件可能与 Claude Code 共用 User-Agent。
func isOfficialClaudeClient(headers http.Header) bool {
	product := func(value string) string {
		name, _, _ := strings.Cut(strings.TrimSpace(value), " ")
		name, _, _ = strings.Cut(name, "/")
		return strings.ToLower(name)
	}
	for _, value := range headers.Values("X-DSH-Attribution") {
		for entry := range strings.SplitSeq(value, ",") {
			if product(entry) == "deepseek-harness" {
				return false
			}
		}
	}
	// Read only the dedicated header here. Affinity also accepts generic
	// session IDs and metadata, which cannot identify Claude Code.
	agents, sessions := headers.Values("User-Agent"), headers.Values(claudeSessionHeader)
	if len(agents) != 1 || len(sessions) != 1 {
		return false
	}
	switch product(agents[0]) {
	case "claude-cli", "claude-code", "claude-vscode":
		id := strings.TrimSpace(sessions[0])
		return id != "00000000-0000-0000-0000-000000000000" && claudeSessionUUID.MatchString(id)
	}
	return false
}

type claudeExecutionPath string

const (
	claudeNative    claudeExecutionPath = "native"
	claudeMCPBridge claudeExecutionPath = "mcp_bridge"
	messagesAPI     claudeExecutionPath = "api"
	bridgeRejected  claudeExecutionPath = "rejected"
)

// Decide once, before shaping the document. A guarded request uses the
// original Messages capability and must bypass cache rewrites and the bridge.
// 首次派发前选路。非空安全策略使用原 Messages 能力，保留原文并跳过缓存改写。
func (h *handlers) selectClaudeExecutionPath(r *http.Request, req anthropicMessagesRequest, doc map[string]json.RawMessage, passthrough bool) (claudeExecutionPath, string) {
	guarded := len(req.Safeguards) > 0
	if isOfficialClaudeClient(r.Header) {
		if guarded {
			return claudeNative, "safeguards"
		}
		if !passthrough {
			return claudeMCPBridge, "messages_only"
		}
		return claudeNative, "claude_code"
	}
	if guarded && hasBridgeResult(req.resultIDs) {
		// A bridge lease cannot be continued by a stateless API backend.
		return bridgeRejected, "safeguards"
	}

	// Honor the preferred backend before shaping the document. An API
	// backend can also serve a feature the subscription bridge cannot.
	var candidates []scheduler.Candidate
	if guarded {
		candidates = h.sched.GuardedMessagesCandidates(r.Context(), req.Model, len(anthropicProtocolRequest(r.Header, true).Headers) > 0)
		if len(candidates) == 0 {
			// An API-only route with no eligible node should report the missing
			// capabilities, not a Claude subscription bridge error.
			for _, c := range h.sched.MessagesNativeCandidates(r.Context(), req.Model) {
				if c.Kind == runtime.KindClaudeCodeAgent {
					return messagesAPI, "other_runtime"
				}
			}
		}
	} else if passthrough {
		candidates = h.sched.MessagesNativeCandidates(r.Context(), req.Model)
	}
	if len(candidates) > 0 && candidates[0].Kind != runtime.KindClaude {
		return messagesAPI, "other_runtime"
	}
	reason := thirdPartyBridgeRejection(req, doc)
	if reason == "" {
		return claudeMCPBridge, "claude_bridge"
	}
	for _, c := range candidates {
		if c.Kind != runtime.KindClaude {
			return messagesAPI, "other_runtime"
		}
	}
	return bridgeRejected, reason
}

// Only fixed classifications may reach the caller or the route log.
func thirdPartyBridgeRejection(req anthropicMessagesRequest, doc map[string]json.RawMessage) string {
	if len(req.Safeguards) > 0 {
		return "safeguards"
	}
	if len(req.resultIDs) > 0 && !hasBridgeResult(req.resultIDs) {
		return "native_tool_result"
	}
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
	if raw, ok := doc["tools"]; ok {
		if reason := bridgeToolRejection(raw); reason != "" {
			return reason
		}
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

// nativeBridgeShape applies defer_loading via anthropicActiveTools before
// retaining only the name, description and schema.
func bridgeToolRejection(raw json.RawMessage) string {
	var tools []map[string]json.RawMessage
	if json.Unmarshal(raw, &tools) != nil {
		return "native_tool"
	}
	for _, tool := range tools {
		if _, ok := tool["type"]; ok && blockType(tool) != "custom" {
			return "native_tool_type"
		}
		if strict, ok := tool["strict"]; ok && string(strict) != "false" {
			return "native_tool_strict"
		}
		for key := range tool {
			switch key {
			case "name", "description", "input_schema", "cache_control", "defer_loading", "type", "strict":
			default:
				return "native_tool_extension"
			}
		}
	}
	return ""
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
