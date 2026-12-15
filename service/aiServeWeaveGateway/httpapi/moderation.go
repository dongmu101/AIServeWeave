package httpapi

import (
	"encoding/json"
	"net/http"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/internal/textparts"
)

const moderationMessage = "Request blocked by the gateway content policy."

type moderationKey struct{}

func (h *handlers) denied(r *http.Request, messages []runtime.ChatMessage) bool {
	if !h.moderation.Enabled() {
		return false
	}
	identity, _ := IdentityFrom(r.Context())
	principal := nativePrincipal(identity)
	if digest, ok := r.Context().Value(moderationKey{}).([32]byte); ok {
		principal = "static:" + string(digest[:])
	}
	d := h.moderation.Check(r.Context(), identity.TenantID, principal, messages)
	if d.LocalFallback {
		h.logger.Warn("moderation using local counters after Redis error")
	}
	if d.Matched {
		h.logger.Warn("conversation matched moderation policy", "denied", d.Denied)
	}
	return d.Denied
}

// Decode only the fields used by moderation and continuation routing. Native
// extensions and media stay in the original wire document.
// 审核和续接路由共用一次字段提取，原生扩展与媒体仍保留在原始文档中。
type inputBlock struct {
	Type      string `json:"type"`
	Text      string `json:"text"`
	ToolUseID string `json:"tool_use_id"`
}

func inspectContent(raw json.RawMessage) (string, []string) {
	if len(raw) == 0 {
		return "", nil
	}
	if raw[0] == '"' {
		var s string
		_ = json.Unmarshal(raw, &s)
		return s, nil
	}
	var blocks []inputBlock
	// As with nativeResultIDs, keep usable fields even on a type error.
	// Leave protocol validation to the selected backend's converter.
	// 与原续接逻辑一致，类型不符时保留可用字段，完整校验留给对应的协议转换器。
	_ = json.Unmarshal(raw, &blocks)
	ids := []string{}
	for i := range blocks {
		if blocks[i].Type == "tool_result" {
			ids = append(ids, blocks[i].ToolUseID)
		}
	}
	return textparts.Join(blocks, func(b *inputBlock) string {
		if b.Type == "text" {
			return b.Text
		}
		return ""
	}), ids
}

// Preserve one slot per message, including assistant turns. A supplied
// system field precedes those slots, matching the canonical converter.
// 每条消息保留一个位置，包括助手消息。顶层 system 若存在，放在最前面。
func (req *anthropicMessagesRequest) moderationMessages() []runtime.ChatMessage {
	out := make([]runtime.ChatMessage, 0, len(req.Messages)+1)
	if len(req.System) > 0 {
		text, _ := inspectContent(req.System)
		out = append(out, runtime.ChatMessage{Role: "system", Content: text})
	}
	for i := range req.Messages {
		m := &req.Messages[i]
		msg := runtime.ChatMessage{Role: m.Role}
		switch m.Role {
		case "user", "developer", "system":
			text, ids := inspectContent(m.Content)
			msg.Content = text
			if i == len(req.Messages)-1 {
				req.resultIDs = ids
			}

		}
		out = append(out, msg)
	}
	return out
}

func (req chatCompletionRequest) moderationMessages() []runtime.ChatMessage {
	out := make([]runtime.ChatMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		text := m.Content.Text
		if len(m.Content.Parts) > 0 && (m.Role == "user" || m.Role == "developer" || m.Role == "system") {
			text = chatPartsText(m.Content.Parts)
		}
		out = append(out, runtime.ChatMessage{Role: m.Role, Content: text})
	}
	return out
}
