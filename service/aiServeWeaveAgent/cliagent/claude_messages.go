package cliagent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"AIServeWeave/common/runtime"
	"AIServeWeave/common/runtime/anthropic"
	"AIServeWeave/common/runtime/openai"
)

var _ runtime.MessagesRuntime = (*Runtime)(nil)

func validateCallerTools(req runtime.ChatRequest) error {
	if len(req.Extra) > 0 {
		return errUnsupported
	}
	if len(req.Messages) == 0 || len(req.Messages) > maxMessages {
		return ErrRequest
	}
	names := map[string]bool{}
	for _, t := range req.Tools {
		if t.Type != "function" || t.Function.Name == "" || names[t.Function.Name] {
			return errUnsupported
		}
		if len(t.Function.Parameters) > 0 && !isJSONObject(t.Function.Parameters) {
			return ErrRequest
		}
		names[t.Function.Name] = true
	}
	switch req.ToolChoice {
	case "", "auto", "none":
	case "required":
		if len(names) == 0 {
			return ErrRequest
		}
	default:
		var choice struct {
			Type     string
			Function struct{ Name string }
		}
		if json.Unmarshal([]byte(req.ToolChoice), &choice) != nil || choice.Type != "function" || !names[choice.Function.Name] {
			return ErrRequest
		}
	}
	return nil
}

// Direct calls bypass the CLI transcript. Keep caller blocks and cache markers intact.
func (r *Runtime) addDirectIdentity(doc map[string]json.RawMessage, publicID string) {
	if _, ok := r.cfg.ModelAliases[r.upstreams[publicID]]; !ok {
		return
	}
	hint := agentIdentity(publicID)
	raw := doc["system"]
	var text string
	if len(raw) == 0 || json.Unmarshal(raw, &text) == nil {
		if text != "" {
			text += "\n\n"
		}
		doc["system"], _ = json.Marshal(text + hint)
		return
	}
	var blocks []json.RawMessage
	if json.Unmarshal(raw, &blocks) == nil {
		block, _ := json.Marshal(map[string]string{"type": "text", "text": hint})
		doc["system"], _ = json.Marshal(append(blocks, block))
	}
}

func (r *Runtime) callerChat(ctx context.Context, model string, req runtime.ChatRequest, touch func(), emit func(runtime.ChatEvent) error) error {
	doc, err := anthropic.BuildStreamRequest(req)
	if err != nil {
		return ErrRequest
	}
	r.addDirectIdentity(doc, req.Model)
	resp, err := r.postMessages(ctx, model, doc, runtime.MessagesRequest{})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return ErrProtocol
	}
	started, finished := false, false
	size := 0
	err = anthropic.DecodeChatStream(io.LimitReader(resp.Body, maxOutputBytes), touch, func(event runtime.ChatEvent) error {
		if event.Delta.Role == "assistant" {
			if started {
				return ErrProtocol
			}
			started = true
		}
		if !started || finished {
			return ErrProtocol
		}
		size += len(event.Delta.Content) + len(event.Delta.ReasoningContent)
		for _, call := range event.Delta.ToolCalls {
			size += len(call.Function.Arguments) + len(call.ID) + len(call.Function.Name)
		}
		if size > maxTextBytes {
			return ErrProtocol
		}
		finished = event.FinishReason != ""
		return emit(event)
	})
	if failure, ok := err.(*runtime.RuntimeError); ok {
		// Keep the category apart: an interrupted read is a timeout, not a
		// broken stream. The upstream text stays in Cause for diagnostics only;
		// wrap exposes a fixed category.
		// 区分类别：读取中断属于超时，不是流损坏。上游文本只留在 Cause 供诊断，
		// wrap 对外只给出固定类别。
		switch {
		case failure.Code == runtime.ErrorTimeout && failure.Cause != nil:
			return failure.Cause
		case failure.Code == runtime.ErrorUpstream:
			return fmt.Errorf("%w: %s", ErrTurn, runtime.Redact(failure.Message, r.cfg.APIKey))
		}
		return fmt.Errorf("%w: %s", ErrProtocol, failure.Message)
	}
	if err == nil && !finished {
		return ErrProtocol
	}
	return err
}

// Messages forwards one stateless native inference round. The host selects
// the HTTPS origin, credentials and upstream model. No client tool is run here.
func (r *Runtime) Messages(parent context.Context, req runtime.MessagesRequest) (runtime.Stream[runtime.MessagesEvent], error) {
	if r.spec.Kind != runtime.KindClaudeCodeAgent || !req.Native {
		return nil, r.wrap("messages", errUnsupported)
	}
	if strings.TrimSpace(req.KeyID) == "" || strings.TrimSpace(req.TenantID) == "" || !r.knownModel(req.Model) || len(req.JSON) > 32<<20 || req.ValidateProtocol() != nil {
		return nil, r.wrap("messages", ErrRequest)
	}
	doc, err := runtime.DecodeMessagesDocument(req.JSON)
	if err != nil || doc["safeguards"] != nil {
		return nil, r.wrap("messages", errUnsupported)
	}
	var limit int
	var messages []json.RawMessage
	if json.Unmarshal(doc["max_tokens"], &limit) != nil || limit < 1 || json.Unmarshal(doc["messages"], &messages) != nil || len(messages) == 0 || len(messages) > maxMessages {
		return nil, r.wrap("messages", ErrRequest)
	}
	model := r.upstreams[req.Model]
	doc["stream"] = json.RawMessage("true")
	return startCLIStream(r, parent, "messages", model, func(ctx context.Context, touch func(), s *chatStream[runtime.MessagesEvent]) error {
		if err := r.nativeDocuments(ctx, messages, doc); err != nil {
			return err
		}
		r.addDirectIdentity(doc, req.Model)
		resp, err := r.postMessages(ctx, model, doc, req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
			return ErrProtocol
		}
		header := runtime.SanitizeUpstreamHeader(resp.Header)
		for name, values := range header {
			allowed := name == "Request-Id" || name == "X-Request-Id" || strings.HasPrefix(name, "Anthropic-Ratelimit-") || strings.HasPrefix(name, "X-Ratelimit-")
			if !allowed || strings.Contains(strings.Join(values, " "), r.cfg.APIKey) {
				header.Del(name)
			}
		}
		decoder := openai.NewSSEDecoder(io.LimitReader(resp.Body, maxOutputBytes), 4<<20, 4<<20)
		started, finished := false, false
		for {
			_, data, err := decoder.Next()
			if err != nil {
				return ErrProtocol
			}
			touch()
			if data == "" {
				continue
			}
			raw := json.RawMessage(data)
			event := object(raw)
			switch str(event, "type") {
			case "ping":
				continue
			case "error":
				return ErrTurn
			case "":
				return ErrProtocol
			case "message_start":
				msg := object(event["message"])
				if started || msg == nil || str(msg, "id") == "" {
					return ErrProtocol
				}
				started = true
				msg["model"], _ = json.Marshal(req.Model)
				event["message"], _ = json.Marshal(msg)
				raw, _ = json.Marshal(event)
			case "message_delta":
				if !started || finished {
					return ErrProtocol
				}
				finished = true
			case "message_stop":
				if !finished {
					return ErrProtocol
				}
			default:
				if !started || finished {
					return ErrProtocol
				}
			}
			if !s.SendContext(ctx, runtime.MessagesEvent{JSON: raw, Header: header}) {
				return errConsumerGone
			}
			header = nil
			if str(event, "type") == "message_stop" {
				return nil
			}
		}
	})
}
