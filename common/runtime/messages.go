package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

// MaxMessagesSafeguardsBytes shares the native Messages document bound.
// MaxMessagesSafeguardsBytes 与原生 Messages 文档共用大小上限。
const MaxMessagesSafeguardsBytes = 32 << 20

// ValidateMessagesSafeguards validates the supported safety request without inspecting or rewriting caller policy.
// ValidateMessagesSafeguards 校验受支持的安全请求，不解释或改写调用方策略。
func ValidateMessagesSafeguards(raw json.RawMessage) error {
	_, err := MessagesSafeguardsEnabled(raw)
	return err
}

// MessagesSafeguardsEnabled validates the policy and treats null and [] as disabled.
func MessagesSafeguardsEnabled(raw json.RawMessage) (bool, error) {
	if len(raw) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return false, nil
	}
	failure := &RuntimeError{Code: ErrorCapability, Message: "safeguards must contain at most one dangerous_tool_use classifier_context object within the Messages size limit"}
	var compact bytes.Buffer
	if json.Compact(&compact, raw) != nil || compact.Len() > MaxMessagesSafeguardsBytes {
		return false, failure
	}
	var guards []struct {
		Type    string                     `json:"type"`
		Context map[string]json.RawMessage `json:"classifier_context"`
	}
	if json.Unmarshal(raw, &guards) != nil || len(guards) > 1 {
		return false, failure
	}
	for _, guard := range guards {
		if guard.Type != "dangerous_tool_use" || guard.Context == nil {
			return false, failure
		}
	}
	return len(guards) > 0, nil
}

// MessagesRequest carries a bounded Anthropic Messages document and authenticated ownership.
// MessagesRequest 携带有界的 Anthropic Messages 文档与已认证的归属标识。
// JSON contains inference semantics only; URL, headers, credentials and CLI settings are forbidden.
// JSON 仅含推理语义，不接受 URL、请求头、凭据或 CLI 设置。
type MessagesRequest struct {
	CacheSession []byte `json:"-"`
	// PublicModel is the Gateway catalogue ID for display only. Model selects the runtime model.
	PublicModel string `json:"-"`
	Model       string
	TenantID    string
	KeyID       string
	JSON        json.RawMessage
	// APIVersion and BetaFeatures are native inference protocol selectors, not arbitrary headers.
	// APIVersion 与 BetaFeatures 是原生推理协议选择，不是任意 HTTP 请求头。
	APIVersion   string
	BetaFeatures string
	// Headers carries additional Anthropic inference headers on native calls.
	Headers http.Header
	// Native asks the adapter to forward the document after privacy filtering instead of
	// through its compatibility bridge: no history folding, thinking rewrite
	// or tool renaming, and every round is stateless. Callers set it only for
	// runtimes advertising CapabilityMessagesNative. Safeguarded documents are
	// always native, whether or not this is set.
	//
	// Native 要求适配器转发通过隐私过滤的文档，跳过兼容桥接。不折叠历史、不改写思考、不改工具名，
	// 每一回合都无状态。调用方只对声明 CapabilityMessagesNative 的运行时设置它。带
	// safeguards 的文档无论是否设置都按原生处理。
	Native bool
}

// ValidateProtocol bounds the protocol selectors and prevents header injection at the CLI boundary.
// ValidateProtocol 限制协议选择字段，并防止在 CLI 边界注入请求头。
func (r MessagesRequest) ValidateProtocol() error {
	valid := func(s string, limit int) bool {
		if len(s) > limit {
			return false
		}
		for _, c := range []byte(s) {
			if c < 32 || c > 126 {
				return false
			}
		}
		return true
	}
	failure := &RuntimeError{Code: ErrorProtocol, Message: "invalid Messages protocol selectors"}
	if !valid(r.APIVersion, 128) || !valid(r.BetaFeatures, 16<<10) || len(r.Headers) > 32 {
		return failure
	}
	total := 0
	for name, values := range r.Headers {
		if !IsMessagesExtensionHeader(name) || name != http.CanonicalHeaderKey(name) || len(values) == 0 || len(values) > 16 {
			return failure
		}
		total += len(name)
		for _, value := range values {
			if !valid(value, 8<<10) {
				return failure
			}
			total += len(value)
		}
	}
	if total > 16<<10 {
		return failure
	}
	return nil
}

// IsMessagesExtensionHeader identifies Anthropic headers that may reach the
// model request without replacing the node's authentication selectors.
func IsMessagesExtensionHeader(name string) bool {
	name = strings.ToLower(name)
	if !strings.HasPrefix(name, "anthropic-") || !upstreamHeaderName(name) {
		return false
	}
	switch name {
	case "anthropic-", "anthropic-version", "anthropic-beta", "anthropic-authorization", "anthropic-proxy-authorization",
		"anthropic-api-key", "anthropic-auth-token", "anthropic-oauth-token", "anthropic-cookie":
		return false
	default:
		return true
	}
}

// DecodeMessagesDocument keeps extension fields in the inference document while
// reserving transport, credential and local process controls for the runtime.
func DecodeMessagesDocument(raw json.RawMessage) (map[string]json.RawMessage, error) {
	failure := &RuntimeError{Code: ErrorCapability, Message: "invalid or unsupported Messages request"}
	var doc map[string]json.RawMessage
	if json.Unmarshal(raw, &doc) != nil || doc["messages"] == nil {
		return nil, failure
	}
	for key := range doc {
		switch strings.ToLower(key) {
		case "url", "base_url", "endpoint", "headers", "authorization", "api_key", "auth_token", "access_token", "credentials",
			"cli", "command", "args", "env", "settings", "betas", "extra_body":
			return nil, failure
		}
	}
	return doc, nil
}

// MessagesTokenCount is the upstream's result, independent of generation usage.
type MessagesTokenCount struct {
	InputTokens int64       `json:"input_tokens"`
	Header      http.Header `json:"-"`
}

// DecodeMessagesTokenCount validates the provider's count without accepting a
// missing value as zero.
func DecodeMessagesTokenCount(raw []byte) (MessagesTokenCount, error) {
	var response struct {
		InputTokens *int64 `json:"input_tokens"`
	}
	if json.Unmarshal(raw, &response) != nil || response.InputTokens == nil || *response.InputTokens < 0 {
		return MessagesTokenCount{}, &RuntimeError{Code: ErrorProtocol, Message: "invalid upstream Messages token count"}
	}
	return MessagesTokenCount{InputTokens: *response.InputTokens}, nil
}

// MessagesTokenCounter performs Anthropic's count-only operation.
type MessagesTokenCounter interface {
	CountMessagesTokens(context.Context, MessagesRequest) (MessagesTokenCount, error)
}

// MessagesEvent is one validated Anthropic SSE data document, without HTTP framing.
// MessagesEvent 是一条经校验的 Anthropic SSE 数据文档，不含 HTTP 帧。
//
// Header is set on a stream's first event only, and only when the Agent
// captured the upstream response that produced it: that response's headers
// after SanitizeUpstreamHeader, for the Gateway to send before the body.
//
// Header 只在流的首个事件上设置，且仅当 Agent 截获到产生它的上游响应时设置：该响应经
// SanitizeUpstreamHeader 处理后的响应头，供 Gateway 在正文之前发送。
type MessagesEvent struct {
	CachePrefix int32 `json:"-"`
	JSON        json.RawMessage
	Header      http.Header
}

// MergeMessagesResponseDelta retains native response extensions during JSON aggregation.
// MergeMessagesResponseDelta 在 JSON 聚合时保留原生响应扩展。
func MergeMessagesResponseDelta(response map[string]any, event json.RawMessage) error {
	var document struct {
		Delta   map[string]json.RawMessage `json:"delta"`
		Context json.RawMessage            `json:"context_management"`
	}
	if json.Unmarshal(event, &document) != nil {
		return &RuntimeError{Code: ErrorProtocol, Message: "invalid native Messages delta"}
	}
	for key, value := range document.Delta {
		switch key {
		case "id", "type", "model", "role", "content", "usage":
			continue
		}
		response[key] = value
	}
	if len(document.Context) > 0 {
		response["context_management"] = document.Context
	}
	return nil
}

// MergeMessagesCitation appends a native streamed citation to its original content block.
// MergeMessagesCitation 将原生流式引用追加到对应的原始内容块。
func MergeMessagesCitation(block map[string]json.RawMessage, event json.RawMessage) error {
	var document struct {
		Delta struct {
			Type     string          `json:"type"`
			Citation json.RawMessage `json:"citation"`
		} `json:"delta"`
	}
	failure := &RuntimeError{Code: ErrorProtocol, Message: "invalid native Messages citation"}
	if json.Unmarshal(event, &document) != nil {
		return failure
	}
	if document.Delta.Type != "citations_delta" {
		return nil
	}
	var citation map[string]json.RawMessage
	if block == nil || json.Unmarshal(document.Delta.Citation, &citation) != nil || citation == nil {
		return failure
	}
	var citations []json.RawMessage
	if len(block["citations"]) > 0 && json.Unmarshal(block["citations"], &citations) != nil {
		return failure
	}
	citations = append(citations, document.Delta.Citation)
	block["citations"], _ = json.Marshal(citations)
	return nil
}

// MergeMessagesCompaction retains the complete native summary and opaque encrypted payload.
// MergeMessagesCompaction 保留完整的原生摘要及不透明的加密载荷。
func MergeMessagesCompaction(block map[string]json.RawMessage, event json.RawMessage) error {
	var document struct {
		Delta map[string]json.RawMessage `json:"delta"`
	}
	failure := &RuntimeError{Code: ErrorProtocol, Message: "invalid native Messages compaction"}
	if json.Unmarshal(event, &document) != nil {
		return failure
	}
	var deltaType, blockType string
	_ = json.Unmarshal(document.Delta["type"], &deltaType)
	if deltaType != "compaction_delta" {
		return nil
	}
	_ = json.Unmarshal(block["type"], &blockType)
	if block == nil || blockType != "compaction" {
		return failure
	}
	for _, key := range []string{"content", "encrypted_content"} {
		if value, ok := document.Delta[key]; ok {
			var text *string
			if json.Unmarshal(value, &text) != nil {
				return failure
			}
			block[key] = value
		}
	}
	return nil
}

// MessagesRuntime preserves caller-executed tools and native message block ordering.
// MessagesRuntime 保留调用方执行工具的语义与原生消息块顺序。
type MessagesRuntime interface {
	Runtime
	Messages(ctx context.Context, req MessagesRequest) (Stream[MessagesEvent], error)
}
