package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"AIServeWeave/common/pricing"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

const antigravityToolIDPrefix = "toolu_agy_"

// antigravityMessagesChat prepares only requests whose model-facing content
// can be translated to Antigravity. Native-only requests still use Messages
// and retain their original protocol and error response.
func antigravityMessagesChat(req anthropicMessagesRequest, raw json.RawMessage) *scheduler.AntigravityChat {
	if len(req.Safeguards) != 0 || req.Temperature != nil || req.TopP != nil || len(req.StopSequences) != 0 {
		return nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	for name, value := range fields {
		switch name {
		case "model", "messages", "system", "metadata", "max_tokens", "stream", "tools", "tool_choice",
			"thinking", "output_config", "cache_control", "safeguards", "temperature", "top_p", "stop_sequences":
		default:
			if !bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				return nil
			}
		}
	}
	var output map[string]json.RawMessage
	if len(req.OutputConfig) > 0 && json.Unmarshal(req.OutputConfig, &output) != nil {
		return nil
	}
	for key := range output {
		if key != "effort" {
			return nil
		}
	}
	var tools []struct {
		Type         string `json:"type"`
		Strict       bool   `json:"strict"`
		DeferLoading bool   `json:"defer_loading"`
	}
	if value, exists := fields["tools"]; exists && json.Unmarshal(value, &tools) != nil {
		return nil
	}
	for _, tool := range tools {
		if (tool.Type != "" && tool.Type != "custom") || tool.Strict || tool.DeferLoading {
			return nil
		}
	}
	canonical, err := req.toRuntime(nil)
	if err != nil || len(canonical.Messages) == 0 {
		return nil
	}
	for _, message := range canonical.Messages {
		if len(message.ContentParts) != 0 || len(message.ReasoningBlocks) != 0 {
			return nil
		}
	}
	return &scheduler.AntigravityChat{Request: canonical, Wrap: newAntigravityMessagesStream}
}

// antigravityMessagesStream uses the same Anthropic block encoder as the
// standard Chat adapter. It does not emit message_start before the first
// actual Chat event. A quota refusal ends this request even before it.
type antigravityMessagesStream struct {
	runtime.Stream[runtime.ChatEvent]
	blocks   *anthropicBlocks
	pending  []runtime.MessagesEvent
	usage    runtime.Usage
	finish   string
	started  bool
	finished bool
}

func newAntigravityMessagesStream(stream runtime.Stream[runtime.ChatEvent]) runtime.Stream[runtime.MessagesEvent] {
	s := &antigravityMessagesStream{Stream: stream}
	s.blocks = &anthropicBlocks{write: func(_ string, value any) error { return s.append(value) }, open: -1, tools: map[int]int{}}
	return s
}

func (s *antigravityMessagesStream) append(value any) error {
	raw, err := json.Marshal(value)
	if err == nil {
		s.pending = append(s.pending, runtime.MessagesEvent{JSON: raw})
	}
	return err
}

func (s *antigravityMessagesStream) Recv() (runtime.MessagesEvent, error) {
	for len(s.pending) == 0 {
		if s.finished {
			return runtime.MessagesEvent{}, io.EOF
		}
		event, err := s.Stream.Recv()
		switch {
		case errors.Is(err, io.EOF) && s.finish != "":
			s.blocks.finish()
			cacheRead := int(s.usage.Details[pricing.MeterCacheRead])
			cacheWrite := int(s.usage.Details[pricing.MeterCacheWrite])
			if err := s.append(anthropicMessageDeltaEvent{
				Type:  "message_delta",
				Delta: anthropicMessageDeltaBody{StopReason: s.finish},
				Usage: anthropicUsageJSON{InputTokens: s.usage.PromptTokens - cacheRead - cacheWrite,
					OutputTokens: s.usage.CompletionTokens, CacheReadInputTokens: cacheRead, CacheCreationInputTokens: cacheWrite},
			}); err != nil {
				return runtime.MessagesEvent{}, err
			}
			if err := s.append(anthropicMessageStopEvent{Type: "message_stop"}); err != nil {
				return runtime.MessagesEvent{}, err
			}
			s.finished = true
		case errors.Is(err, io.EOF):
			return runtime.MessagesEvent{}, &runtime.RuntimeError{Code: runtime.ErrorProtocol, Message: "incomplete Antigravity Chat stream"}
		case err != nil:
			return runtime.MessagesEvent{}, err
		default:
			if err := s.addChatEvent(event); err != nil {
				return runtime.MessagesEvent{}, err
			}
		}
	}
	next := s.pending[0]
	s.pending[0] = runtime.MessagesEvent{}
	s.pending = s.pending[1:]
	return next, nil
}

func (s *antigravityMessagesStream) addChatEvent(event runtime.ChatEvent) error {
	if !s.started {
		s.started = true
		if err := s.append(anthropicMessageStartEvent{
			Type: "message_start",
			Message: anthropicMessageResponse{ID: "msg_" + newRequestID(), Model: event.Model, Role: "assistant", Type: "message",
				Content: []anthropicContentBlockJSON{}, Usage: anthropicUsageJSON{}},
		}); err != nil {
			return err
		}
	}
	if event.Usage != nil {
		s.usage = *event.Usage
	}
	if event.FinishReason != "" {
		s.finish = anthropicStopReason(event.FinishReason)
	}
	if event.Delta.Content != "" {
		if err := s.blocks.text(event.Delta.Content); err != nil {
			return err
		}
	}
	for _, call := range event.Delta.ToolCalls {
		if call.ID != "" {
			call.ID = antigravityToolIDPrefix + strings.TrimPrefix(call.ID, "call_")
		}
		if _, err := s.blocks.toolCall(call); err != nil {
			return err
		}
	}
	return nil
}

func hasAntigravityResult(ids []string) bool {
	for _, id := range ids {
		if strings.HasPrefix(id, antigravityToolIDPrefix) {
			return true
		}
	}
	return false
}

// Antigravity produces one caller-executed tool per turn. Its public ID
// selects a runtime kind only, never a tenant, session or node.
func validAntigravityResult(req anthropicMessagesRequest, ids []string) bool {
	n := len(req.Messages)
	if len(ids) != 1 || len(ids[0]) <= len(antigravityToolIDPrefix) || n < 2 || req.Messages[n-1].Role != "user" || req.Messages[n-2].Role != "assistant" {
		return false
	}
	var blocks []struct{ Type, ID string }
	if json.Unmarshal(req.Messages[n-2].Content, &blocks) != nil {
		return false
	}
	matched := false
	for _, b := range blocks {
		if b.Type == "tool_use" {
			if matched || b.ID != ids[0] {
				return false
			}
			matched = true
		}
	}
	return matched
}
