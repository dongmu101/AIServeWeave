package cliagent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"AIServeWeave/common/clienttools"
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
	var names clienttools.Registry
	for _, t := range req.Tools {
		if _, exists := names.Lookup(t.Function.Name); t.Type != "function" || t.Function.Name == "" || exists {
			return errUnsupported
		}
		if len(t.Function.Parameters) > 0 && !isJSONObject(t.Function.Parameters) {
			return ErrRequest
		}
		if err := names.Register(clienttools.Identity{Kind: t.Type, Name: t.Function.Name}, t); err != nil {
			return errUnsupported
		}
	}
	if !clienttools.ForBackend(runtime.KindClaudeCodeAgent).SupportsChoice(req.ToolChoice) {
		return ErrRequest
	}
	switch req.ToolChoice {
	case "", "auto", "none":
	case "required":
		if len(names.Tools()) == 0 {
			return ErrRequest
		}
	default:
		name, _ := clienttools.ParseNamedChoice(req.ToolChoice)
		if _, ok := names.Lookup(name); !ok {
			return ErrRequest
		}
	}
	return nil
}

// Direct calls bypass the CLI transcript. Keep caller blocks and cache markers intact.
func (r *Runtime) addDirectInstructions(doc map[string]json.RawMessage, model, public string) {
	publicID := displayModel(model, public)
	var hint string
	if _, ok := r.cfg.ModelAliases[r.upstreams[model]]; ok || publicID != model {
		hint = agentIdentity(publicID)
	}
	// Inspect only the array opening, without decoding large tool schemas.
	tools, array := bytes.CutPrefix(bytes.TrimSpace(doc["tools"]), []byte("["))
	if array && bytes.HasPrefix(bytes.TrimSpace(tools), []byte("{")) &&
		str(object(doc["tool_choice"]), "type") != "none" {
		hint += agentToolInstructions
	}
	if hint == "" {
		return
	}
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
	// A 5.6 alias can point to DeepSeek, and a local alias can point to 5.6.
	// Apply the upstream restrictions without changing the public identity.
	localModel := req.Model
	if runtime.IsClaude56(model) || runtime.IsClaude56(localModel) {
		req.Model = model
	}
	doc, err := anthropic.BuildStreamRequest(req)
	if err != nil {
		return ErrRequest
	}
	if r.provider.output != nil {
		r.provider.output(doc, claudeEffort(req.Reasoning), req.MaxTokens != nil)
	}
	r.addDirectInstructions(doc, localModel, req.PublicModel)
	resp, err := r.postAgentMessages(ctx, model, doc)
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
		// Reasoning is private to the upstream. Preserve tool calls, usage and public text.
		if event.Delta.ReasoningContent != "" || event.Delta.ReasoningBlock != nil {
			// DecodeChatStream emits thinking and signature deltas separately.
			return nil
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
	if r.spec.Kind != runtime.KindClaudeCodeAgent {
		return nil, r.wrap("messages", errUnsupported)
	}
	if strings.TrimSpace(req.KeyID) == "" || strings.TrimSpace(req.TenantID) == "" || !r.knownModel(req.Model) || len(req.JSON) > 32<<20 || req.ValidateProtocol() != nil {
		return nil, r.wrap("messages", ErrRequest)
	}
	doc, err := runtime.DecodeMessagesDocument(req.JSON)
	if err != nil {
		return nil, r.wrap("messages", errUnsupported)
	}
	// A non-empty policy selects native execution even without the passthrough flag.
	guarded, err := runtime.MessagesSafeguardsEnabled(doc["safeguards"])
	if err != nil || (guarded && !r.cfg.SupportsSafeguards) || (!guarded && !req.Native) {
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
		// The classifier context refers to the caller's original history and instructions.
		var observe observeEvent
		var commit func() int32
		if !guarded {
			if err := r.nativeDocuments(ctx, req, messages, doc); err != nil {
				return err
			}
			if r.provider.prepare != nil {
				r.provider.prepare(doc)
			}
			if r.provider.begin != nil {
				observe = r.provider.begin(req, doc, messages)
			}
			if r.provider.afterReplay != nil {
				r.provider.afterReplay(doc)
			}
			r.addDirectInstructions(doc, req.Model, req.PublicModel)
			if r.provider.snapshot != nil {
				commit = r.provider.snapshot(req, doc)
			}
		}
		resp, err := r.postMessages(ctx, model, doc, req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
			return ErrProtocol
		}
		// Gateway assigns the public request ID. Provider IDs and provider-specific
		// rate-limit headers belong to the shared upstream account.
		decoder := openai.NewSSEDecoder(io.LimitReader(resp.Body, maxOutputBytes), 4<<20, 4<<20)
		started, finished := false, false
		var blocks publicBlocks
		id := req.PublicModel
		if id == "" {
			id = req.Model
		}
		publicModel, _ := json.Marshal(id)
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
			kind := str(event, "type")
			if observe != nil && (kind != "message_stop" || finished) {
				observe(kind, event)
			}
			switch kind {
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
				msg["model"] = publicModel
				publicMetadata(msg, publicModel)
				// Native SSE carries content in the following block events.
				msg["content"] = json.RawMessage("[]")
				event["message"], _ = json.Marshal(msg)
			case "message_delta":
				if !started || finished {
					return ErrProtocol
				}
				finished = true
			case "message_stop":
				if !finished {
					return ErrProtocol
				}
			case "content_block_start", "content_block_delta", "content_block_stop":
				if !started || finished {
					return ErrProtocol
				}
				visible, err := blocks.project(kind, event, publicModel)
				if err != nil {
					return err
				}
				if !visible {
					continue
				}
			default:
				// Unknown provider events have no public response contract.
				continue
			}
			publicMetadata(event, publicModel)
			if delta := object(event["delta"]); delta != nil {
				switch str(delta, "type") {
				case "thinking_delta", "signature_delta", "reasoning_delta", "reasoning_content_delta":
					continue
				}
				publicMetadata(delta, publicModel)
				event["delta"], _ = json.Marshal(delta)
			}
			raw, err = json.Marshal(event)
			if err != nil {
				return ErrProtocol
			}
			item := runtime.MessagesEvent{JSON: raw}
			if kind == "message_stop" && finished && commit != nil {
				item.CachePrefix = commit()
			}
			if !s.SendContext(ctx, item) {
				return errConsumerGone
			}
			if kind == "message_stop" {
				return nil
			}
		}
	})
}

// Only filter protocol metadata. Never recurse into caller text or tool inputs.
func publicMetadata(fields map[string]json.RawMessage, model json.RawMessage) {
	for _, key := range []string{"reasoning_content", "reasoning", "thinking", "provider", "upstream_model", "system_fingerprint"} {
		delete(fields, key)
	}
	if _, ok := fields["model"]; ok {
		fields["model"] = model
	}
}

// publicBlocks translates upstream indexes to contiguous public indexes.
// Negative entries hide the whole thinking block, including its signature.
// Tool names, arguments, IDs and text stay untouched.
type publicBlocks struct {
	indexes []int
	visible int
}

func (b *publicBlocks) project(kind string, event map[string]json.RawMessage, model json.RawMessage) (bool, error) {
	var index int
	if json.Unmarshal(event["index"], &index) != nil || index < 0 {
		return false, ErrProtocol
	}
	if kind == "content_block_start" {
		if index != len(b.indexes) {
			return false, ErrProtocol
		}
		block := object(event["content_block"])
		switch str(block, "type") {
		case "":
			return false, ErrProtocol
		case "thinking", "redacted_thinking", "reasoning", "reasoning_content":
			b.indexes = append(b.indexes, -1)
		default:
			publicMetadata(block, model)
			event["content_block"], _ = json.Marshal(block)
			b.indexes = append(b.indexes, b.visible)
			b.visible++
		}
	}
	if index >= len(b.indexes) {
		return false, ErrProtocol
	}
	if b.indexes[index] < 0 {
		return false, nil
	}
	event["index"], _ = json.Marshal(b.indexes[index])
	return true, nil
}
