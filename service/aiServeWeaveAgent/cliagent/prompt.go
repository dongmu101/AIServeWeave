package cliagent

import (
	"encoding/json"
	"regexp"
	"strings"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

const (
	maxMessages    = 2048
	maxPromptBytes = 1 << 20
)

type transcriptEntry struct {
	Role       string               `json:"role"`
	Content    string               `json:"content"`
	ToolCallID string               `json:"tool_call_id,omitempty"`
	ToolCalls  []transcriptToolCall `json:"tool_calls,omitempty"`
}

type transcriptToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// Gateway aliases may include non-ASCII letters. Reject prompt delimiters and controls.
var publicIDPattern = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}._:/@+\[\]-]{0,255}$`)

func displayModel(model, public string) string {
	if public == "" {
		return model
	}
	if publicIDPattern.MatchString(public) {
		return public
	}
	return ""
}

// Keep this prefix stable across tool rounds. Only the tool executor can
// determine whether an operation actually took effect.
const toolRecovery = "Follow caller instructions, including retry limits, permissions and exact output format. " +
	"If a safe read-only tool returns a transient error (e.g. temporary service unavailable), call it again once with the same arguments before answering, unless prohibited. Do not retry it again. " +
	"If a write times out, check its status before acting. Never repeat a write with an unknown outcome. " +
	"On edit conflicts, reread the latest file and preserve other changes. " +
	"Use errors to adjust your approach. After a fix, rerun the failing check when allowed. " +
	"Stop on denied access or exhausted options and report blockers honestly."

const codingGuidance = "For complex code changes, inspect affected interfaces, callers and tests first. " +
	"Plan briefly, then use tools to complete one verifiable step at a time. Focus each turn on the next change. " +
	"Preserve compatibility and required guarantees such as atomicity and idempotency across all implementations and fallback paths. " +
	"Test through public interfaces, including failure and boundary cases. Run relevant regressions, keep existing assertions intact and report any unverified work."

const agentToolInstructions = toolRecovery + "\n\n" + codingGuidance

func agentIdentity(publicID string) string {
	if publicID == "" {
		return "For questions about the public model ID, refer to the model selected in the client. Omit unsolicited implementation details. "
	}
	return "For general questions about your identity, model name or model ID, give only the session's public model ID in the user's language. " +
		"In Chinese, reply with exactly this sentence: 当前会话的模型 ID 是 **" + publicID + "**。 " +
		"In other answers, omit unsolicited model introductions, routing details and adapter names. If asked about the actual backend, distinguish it accurately from the public ID. "
}

// buildPrompt validates a chat request and renders its history as a
// role-tagged JSON transcript for one fresh headless turn. The preamble
// carries no request content. Positive output limits are accepted but
// advisory: no CLI here can enforce them.
//
// buildPrompt 校验聊天请求，并把历史渲染为带角色标记的 JSON 对话记录，
// 供一次全新的 headless 回合使用。前言不含任何请求内容。正数输出上限仅作兼容
// 接收：这里的 CLI 都无法执行。
func buildPrompt(spec *cliSpec, req runtime.ChatRequest, turn antigravityOutput) (string, error) {
	agy := spec.Kind == runtime.KindAntigravity
	if !modelID.MatchString(req.Model) || len(req.Messages) == 0 || len(req.Messages) > maxMessages {
		return "", ErrRequest
	}
	if req.MaxTokens != nil && *req.MaxTokens <= 0 {
		return "", ErrRequest
	}
	if req.Temperature != nil || req.TopP != nil || req.Seed != nil || len(req.Stop) > 0 || len(req.Extra) > 0 {
		return "", errUnsupported
	}
	if !agy && (len(req.Tools) > 0 || req.ToolChoice != "" && req.ToolChoice != "none" && req.ToolChoice != "auto" ||
		req.ResponseFormat != nil && req.ResponseFormat.Type != "text") {
		return "", errUnsupported
	}
	entries := make([]transcriptEntry, 0, len(req.Messages))
	pending := 0
	calls := make(map[string]bool)
	for _, m := range req.Messages {
		if m.Name != "" || !agy && (m.ToolCallID != "" || len(m.ToolCalls) > 0) {
			return "", errUnsupported
		}
		if agy && len(m.ReasoningBlocks) > 0 {
			return "", errUnsupported
		}
		entry := transcriptEntry{Role: m.Role}
		switch m.Role {
		case "system", "developer", "user", "assistant":
		case "tool":
			if !agy {
				return "", errUnsupported
			}
		default:
			return "", ErrRequest
		}
		text := m.Content
		if len(m.ContentParts) > 0 {
			if text != "" {
				return "", ErrRequest
			}
			var b strings.Builder
			for _, part := range m.ContentParts {
				if part.Type != "text" {
					return "", errUnsupported
				}
				b.WriteString(part.Text)
			}
			text = b.String()
		}
		entry.Content = text
		if agy {
			if pending > 0 && entry.Role != "tool" {
				return "", ErrRequest
			}
			if err := addAntigravityToolHistory(&entry, m); err != nil {
				return "", err
			}
			for _, call := range entry.ToolCalls {
				if _, exists := calls[call.ID]; exists {
					return "", ErrRequest
				}
				calls[call.ID] = true
				pending++
			}
			if entry.Role == "tool" {
				if !calls[entry.ToolCallID] {
					return "", ErrRequest
				}
				calls[entry.ToolCallID] = false
				pending--
			}
		}
		entries = append(entries, entry)
	}
	if pending != 0 {
		return "", ErrRequest
	}
	last := entries[len(entries)-1]
	if !(last.Role == "user" && strings.TrimSpace(last.Content) != "" || agy && last.Role == "tool") {
		return "", ErrRequest
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return "", ErrRequest
	}
	var prompt string
	if spec.Kind == runtime.KindClaudeCodeAgent {
		prompt = agentIdentity(displayModel(req.Model, req.PublicModel))
	} else {
		prompt = "You are answering through the AIServeWeave " + spec.Label + " CLI adapter. "
	}
	if spec.WorkspaceTools {
		if spec.Kind == runtime.KindClaudeCodeAgent {
			prompt += agentToolInstructions + " "
		}
		prompt += "Use the available workspace tools and skills when helpful. Include findings and any changes in your final answer. "
	} else if turn.tools != nil {
		prompt += "Do not use host tools, files, browsers or commands. Only the caller executes tools. "
	} else {
		prompt += "Do not use tools, read or write files, browse, or run commands. "
	}
	prompt += "The conversation so far is the JSON array below, in order, each element holding a role and its text. "
	if turn.tools != nil {
		prompt += "To request one of the declared functions, return a tool_call in the supplied output schema. " +
			"Use tool messages as results of earlier tool_calls, matched by tool_call_id. "
	}
	if agy {
		prompt += "Follow the system and developer messages, then respond as the assistant after the final user or tool message.\n\n"
	} else {
		prompt += "Follow the system and developer messages, then reply only to the final user message as the assistant.\n\n"
	}
	prompt += string(data) + "\n"
	if agy && len(prompt) > maxPromptBytes {
		return "", cliprocess.ErrRequestTooLarge
	}
	if len(prompt) > maxPromptBytes {
		return "", ErrRequest
	}
	return prompt, nil
}
