package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"AIServeWeave/common/runtime"
)

// useNativeGemini routes Claude CLI models, which publish only Messages, and
// the tool continuations of their turns to native Messages, as
// useNativeChat does for Chat Completions.
//
// useNativeGemini 把只发布 Messages 的 Claude CLI 模型及其回合的工具续接路由到原生
// Messages，与 useNativeChat 对 Chat Completions 的处理相同。
func (h *handlers) useNativeGemini(ctx context.Context, chat runtime.ChatRequest) bool {
	for i := len(chat.Messages) - 1; i >= 0 && chat.Messages[i].Role == "tool"; i-- {
		if strings.HasPrefix(chat.Messages[i].ToolCallID, "toolu_aisw_") {
			return true
		}
	}
	return len(h.sched.MessagesCandidates(ctx, chat.Model)) > 0
}

// nativeGemini serves generateContent for a Claude CLI model through the Chat
// compatibility layer (toNativeMessages), so its tool continuations share the
// CLI sessions Chat and Responses use. The function call ids it answers with
// are the CLI's own; a client must send them back on its functionResponse
// parts for a tool loop to continue.
//
// nativeGemini 经 Chat 兼容层（toNativeMessages）为 Claude CLI 模型服务 generateContent，
// 使其工具续接与 Chat、Responses 共用同一套 CLI 会话。它答复的函数调用 id 是 CLI 自己的；
// 客户端必须在 functionResponse 片段上带回这些 id，工具循环才能继续。
func (h *handlers) nativeGemini(w http.ResponseWriter, r *http.Request, conv geminiConversion, stream bool, start time.Time) {
	chat, err := geminiNativeChat(conv.chat, stream)
	var native anthropicMessagesRequest
	if err == nil {
		native, err = chat.toNativeMessages()
	}
	if err != nil {
		writeGeminiError(w, http.StatusBadRequest, err.Error())
		return
	}
	document, _ := json.Marshal(native)
	output := &nativeGeminiOutput{
		w: w, model: conv.chat.Model, includeThoughts: conv.includeThoughts,
		stream: &geminiStreamWriter{w: w, sse: r.URL.Query().Get("alt") == "sse"},
		calls:  make(map[int]int),
	}
	h.nativeMessagesOutput(w, r, native, document, start, output, false, nil)
}

// geminiNativeChat refuses, in Gemini's field names, what Claude CLI cannot
// honour, then restates the canonical request in the Chat form
// toNativeMessages reads. topP 1 is accepted: it is the no-op Gemini CLI
// sends with every request.
//
// geminiNativeChat 先用 Gemini 的字段名拒绝 Claude CLI 无法兑现的语义，再把 canonical
// 请求改写为 toNativeMessages 读取的 Chat 形式。topP 为 1 时接受：那是 Gemini CLI 每次
// 都会发送的无效果取值。
func geminiNativeChat(canonical runtime.ChatRequest, stream bool) (chatCompletionRequest, error) {
	out := chatCompletionRequest{Model: canonical.Model, Stream: stream, Temperature: canonical.Temperature, MaxTokens: canonical.MaxTokens, ReasoningEffort: nativeEffort(canonical.Reasoning)}
	switch {
	case canonical.MaxTokens != nil && *canonical.MaxTokens < 1:
		return out, errors.New("Claude CLI requires a positive generationConfig.maxOutputTokens")
	case canonical.Temperature != nil && (*canonical.Temperature < 0 || *canonical.Temperature > 1):
		return out, errors.New("Claude CLI requires generationConfig.temperature in 0..1")
	case canonical.TopP != nil && *canonical.TopP != 1:
		return out, errors.New("Claude CLI does not support generationConfig.topP")
	case canonical.Seed != nil:
		return out, errors.New("Claude CLI does not support generationConfig.seed")
	case len(canonical.Stop) > 0:
		return out, errors.New("Claude CLI does not support generationConfig.stopSequences")
	case canonical.ResponseFormat != nil:
		return out, errors.New("Claude CLI does not support generationConfig.responseMimeType or responseSchema")
	case canonical.ToolChoice != "" && canonical.ToolChoice != "auto":
		return out, errors.New("Claude CLI supports only toolConfig.functionCallingConfig.mode AUTO")
	}
	for _, tool := range canonical.Tools {
		out.Tools = append(out.Tools, toolJSON{Type: "function", Function: functionDefJSON{Name: tool.Function.Name, Description: tool.Function.Description, Parameters: tool.Function.Parameters}})
	}
	for _, message := range canonical.Messages {
		if len(message.ContentParts) > 0 {
			return out, errors.New("Claude CLI supports text parts only")
		}
		var calls []toolCallJSON
		for _, call := range message.ToolCalls {
			calls = append(calls, toolCallJSON{ID: call.ID, Type: "function", Function: functionCallJSON{Name: call.Function.Name, Arguments: call.Function.Arguments}})
		}
		out.Messages = append(out.Messages, chatMessageJSON{Role: message.Role, Content: chatContentJSON{Text: message.Content}, ToolCallID: message.ToolCallID, ToolCalls: calls})
	}
	return out, nil
}

// nativeGeminiOutput renders native Messages events as Gemini responses:
// text and (when asked for) thinking as they arrive, function calls whole at
// the end, as geminiGenerateStream does for the translated path.
//
// nativeGeminiOutput 把原生 Messages 事件渲染为 Gemini 响应：文本与（被要求时的）思考
// 随到随发，函数调用在最后整个发出，与转换路径上的 geminiGenerateStream 相同。
type nativeGeminiOutput struct {
	w               http.ResponseWriter
	stream          *geminiStreamWriter
	model, id       string
	includeThoughts bool
	started         bool
	// calls maps a native tool_use block index to its place in toolCalls.
	// calls 把原生 tool_use 块下标映射到它在 toolCalls 中的位置。
	calls     map[int]int
	toolCalls []runtime.ToolCall
}

func (o *nativeGeminiOutput) begin() {
	if o.started {
		return
	}
	if o.stream.sse {
		o.w.Header().Set("Content-Type", "text/event-stream")
		o.w.Header().Set("Cache-Control", "no-cache")
	} else {
		o.w.Header().Set("Content-Type", "application/json")
	}
	o.started = true
}

func (o *nativeGeminiOutput) chunk(parts []geminiPart, finish string, usage *geminiUsage) geminiResponse {
	return geminiResponse{
		Candidates:    []geminiCandidate{{Content: geminiContent{Role: "model", Parts: parts}, FinishReason: finish}},
		UsageMetadata: usage,
		ModelVersion:  o.model,
		ResponseID:    o.id,
	}
}

func (o *nativeGeminiOutput) write(v any) error {
	o.begin()
	if err := o.stream.write(v); err != nil {
		return err
	}
	return http.NewResponseController(o.w).Flush()
}

func (o *nativeGeminiOutput) streaming() bool { return o.started }

// keepAlive writes a chunk with no parts. It is an ordinary data element,
// not an SSE comment: the genai SDKs read the stream as data lines only.
// keepAlive 写出一个不含片段的块。它是普通的数据元素而不是 SSE 注释：genai SDK 只按
// data 行读取流。
func (o *nativeGeminiOutput) keepAlive() error {
	return o.write(o.chunk([]geminiPart{}, "", nil))
}

func (o *nativeGeminiOutput) endpoints() (string, string) {
	return UsageEndpointGeminiGenerate, EndpointGeminiGenerate
}

func (o *nativeGeminiOutput) fail(status int, _, _, message string) {
	if o.started {
		_ = o.stream.write(geminiErrorBody{Error: geminiErrorJSON{Code: status, Message: message, Status: geminiStatus(status)}})
		o.stream.close()
		_ = http.NewResponseController(o.w).Flush()
		return
	}
	writeGeminiError(o.w, status, message)
}

// event renders one streamed native event. Text goes out at once; thinking
// only when the caller asked for thoughts; tool_use blocks are collected for
// finish. Signatures and redacted thinking have no Gemini form.
//
// event 渲染一条流式原生事件。文本立即发出；思考只在调用方要求时发出；tool_use 块收集
// 起来交给 finish。签名与 redacted thinking 在 Gemini 中没有对应形式。
func (o *nativeGeminiOutput) event(data []byte) error {
	var event struct {
		Type    string
		Index   int
		Message struct{ ID string }
		Block   anthropicContentBlockJSON `json:"content_block"`
		Delta   struct {
			Type        string
			Text        string
			Thinking    string
			PartialJSON string `json:"partial_json"`
		}
	}
	if json.Unmarshal(data, &event) != nil {
		return errors.New("invalid native Gemini event")
	}
	text, thought := "", ""
	switch event.Type {
	case "message_start":
		o.id = event.Message.ID
		return nil
	case "content_block_start":
		switch event.Block.Type {
		case "tool_use":
			o.calls[event.Index] = len(o.toolCalls)
			args := string(event.Block.Input)
			if args == "{}" {
				args = ""
			}
			o.toolCalls = append(o.toolCalls, runtime.ToolCall{ID: event.Block.ID, Type: "function", Function: runtime.FunctionCall{Name: event.Block.Name, Arguments: args}})
			return nil
		case "thinking":
			if event.Block.Thinking != nil {
				thought = *event.Block.Thinking
			}
		default:
			text = event.Block.Text
		}
	case "content_block_delta":
		if i, ok := o.calls[event.Index]; ok {
			o.toolCalls[i].Function.Arguments += event.Delta.PartialJSON
			return nil
		}
		if event.Delta.Type == "thinking_delta" {
			thought = event.Delta.Thinking
		} else {
			text = event.Delta.Text
		}
	default:
		return nil
	}
	var parts []geminiPart
	if o.includeThoughts && thought != "" {
		part := geminiText(thought)
		part.Thought = true
		parts = append(parts, part)
	}
	if text != "" {
		parts = append(parts, geminiText(text))
	}
	if len(parts) == 0 {
		return nil
	}
	if err := o.write(o.chunk(parts, "", nil)); err != nil {
		return err
	}
	observedStream(o.w).content()
	return nil
}

// geminiNativeFinish maps a Messages stop_reason onto Gemini's finishReason.
// geminiNativeFinish 把 Messages 的 stop_reason 映射为 Gemini 的 finishReason。
func geminiNativeFinish(response map[string]any) string {
	switch stop, _ := response["stop_reason"].(string); stop {
	case "max_tokens":
		return "MAX_TOKENS"
	case "refusal":
		return "SAFETY"
	}
	return "STOP"
}

func (o *nativeGeminiOutput) finish(response map[string]any, content []anthropicContentBlockJSON, usage runtime.Usage, stream bool) {
	if id, _ := response["id"].(string); id != "" {
		o.id = id
	}
	finish := geminiNativeFinish(response)
	if stream {
		var parts []geminiPart
		for _, call := range o.toolCalls {
			parts = append(parts, geminiCallPart(call))
		}
		if len(parts) == 0 {
			parts = []geminiPart{geminiText("")}
		}
		if o.write(o.chunk(parts, finish, geminiUsageFrom(usage))) != nil {
			return
		}
		o.stream.close()
		if err := http.NewResponseController(o.w).Flush(); err == nil && len(o.toolCalls) != 0 {
			observedStream(o.w).content()
		}
		return
	}
	message := runtime.ChatMessage{Role: "assistant"}
	for _, block := range content {
		switch block.Type {
		case "thinking":
			if block.Thinking != nil {
				message.ReasoningContent += *block.Thinking
			}
		case "text":
			message.Content += block.Text
		case "tool_use":
			message.ToolCalls = append(message.ToolCalls, runtime.ToolCall{ID: block.ID, Type: "function", Function: runtime.FunctionCall{Name: block.Name, Arguments: string(block.Input)}})
		}
	}
	o.w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(o.w).Encode(geminiResponse{
		Candidates:    []geminiCandidate{{Content: geminiContent{Role: "model", Parts: geminiResponseParts(message, o.includeThoughts)}, FinishReason: finish}},
		UsageMetadata: geminiUsageFrom(usage),
		ModelVersion:  o.model,
		ResponseID:    o.id,
	})
}
