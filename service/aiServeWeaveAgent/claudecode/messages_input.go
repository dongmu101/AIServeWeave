package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"slices"
	"strings"

	"AIServeWeave/service/aiServeWeaveAgent/attachments"
)

// Claude Code 2.1.319 refuses settings files larger than 2 MiB before emitting any result.
// Claude Code 2.1.319 在输出结果之前便拒绝大于 2 MiB 的设置文件。
const maxCLISettingsBytes = 2 << 20

// Keep the caller's version. Compaction and future edit types may have
// their own selectors and must not implicitly enable context editing.
// 保留调用方的版本。压缩和未知策略可能使用独立的 beta，不据此开启上下文编辑。
func withContextEditingBeta(betas []string, raw json.RawMessage) []string {
	if len(raw) == 0 {
		return betas
	}
	for _, b := range betas {
		if strings.HasPrefix(b, "context-management-") {
			return betas
		}
	}
	type contextEdit struct {
		Type string `json:"type"`
	}
	var policy struct {
		Edits []contextEdit `json:"edits"`
	}
	if json.Unmarshal(raw, &policy) != nil || policy.Edits == nil {
		return betas
	}
	// An explicit edits:[] still sends the beta field on the wire.
	// 显式空列表仍会向上游发送 context_management 字段。
	if len(policy.Edits) == 0 || slices.ContainsFunc(policy.Edits, func(edit contextEdit) bool {
		return edit.Type == "clear_thinking_20251015" || edit.Type == "clear_tool_uses_20250919"
	}) {
		return append(betas, "context-management-2025-06-27")
	}
	return betas
}

func encodeMessagesJSON(value any) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, errMessages
	}
	return bytes.TrimSuffix(out.Bytes(), []byte{'\n'}), nil
}

// The settings file is the only carrier of the native document. Never launch
// a CLI with just the placeholder prompt if the complete document cannot fit.
// The compact inner JSON has no unescaped control bytes. Quoting it adds
// one byte per quote/backslash, plus the surrounding quotes. Count before
// allocating the outer document, including for oversized requests.
// 内层 JSON 已压紧，精确计算转义后大小，超限时不构造第二份大文件。
func measuredNativeSettings(extra map[string]any) ([]byte, int, error) {
	const prefix = `{"disableAllHooks":true,"autoMemoryEnabled":false,"env":{"CLAUDE_CODE_EXTRA_BODY":`
	const suffix = `}}`
	body, err := encodeMessagesJSON(extra)
	if err != nil {
		return nil, 0, err
	}
	size := len(prefix) + len(suffix) + 2 + len(body) + bytes.Count(body, []byte{'"'}) + bytes.Count(body, []byte{'\\'})
	if size > maxCLISettingsBytes {
		return nil, size, promptTooLong(413)
	}
	out := append(make([]byte, 0, size), prefix...)
	out, err = jsontext.AppendQuote(out, body)
	if err != nil {
		return nil, 0, errMessages
	}
	out = append(out, suffix...)
	if len(out) != size {
		return nil, 0, errMessages
	}
	return out, size, nil
}

type bridgeInput struct {
	prompt     string
	structured bool
}

func (s *messagesSession) bridgeInput(ctx context.Context) (bridgeInput, error) {
	messages, err := s.prepareMessages(ctx)
	if err != nil {
		return bridgeInput{}, err
	}
	aliases := s.request.toolAliases()
	for i, m := range messages {
		if len(m.Content) == 0 || m.Content[0] != '[' {
			continue
		}
		if content, changed := aliases.content(m.Content); changed {
			messages[i].Content = content
		}
	}
	prompt, structured := sessionInput(messages)
	if !structured && len(prompt) > maxPipedTextBytes {
		return bridgeInput{}, promptTooLong(413)
	}
	if len(prompt) > maxRequestBytes {
		return bridgeInput{}, &attachmentFailure{attachments.ErrLimit}
	}
	return bridgeInput{prompt, structured}, nil
}

// No account guard is used in isolated, fixture-only bridges.
func (b *messagesBridge) sameLogin(digest string) bool {
	if b.account == nil {
		return true
	}
	b.account.mu.Lock()
	defer b.account.mu.Unlock()
	return digest != "" && b.account.login.digest == digest && b.account.login.err == nil && b.account.since.IsZero()
}
