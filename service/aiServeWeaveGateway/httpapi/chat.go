package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"AIServeWeave/common/clienttools"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/internal/textparts"
)

// -----------------------------------------------------------------------
// Wire types
// -----------------------------------------------------------------------

type chatMessageJSON struct {
	Role       string          `json:"role"`
	Content    chatContentJSON `json:"content"`
	Name       string          `json:"name,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	ToolCalls  []toolCallJSON  `json:"tool_calls,omitempty"`
	// ReasoningContent is rendered on a response, the field name DeepSeek
	// introduced and vLLM and SGLang follow. On a request it is accepted and
	// ignored: toRuntime does not copy it, so a client that echoes a prior
	// turn's reasoning back does not have it replayed to the backend.
	//
	// ReasoningContent 在响应上输出，字段名沿用 DeepSeek 首创、vLLM 与 SGLang 跟随的
	// 写法。在请求上它被接受但忽略：toRuntime 不拷贝它，因此客户端回传上一轮的思考时，
	// 它不会被回放给后端。
	ReasoningContent string `json:"reasoning_content,omitempty"`
}

// chatContentJSON accepts OpenAI's "content" as either a plain string or an
// array of content parts (text, image_url, file, and input_audio) — the same
// string-or-array pattern stopField below uses for "stop". A pure-text
// array collapses to Text with Parts left nil, so the overwhelmingly common
// text-only case produces the exact runtime.ChatMessage.Content behavior
// this type had before ContentParts existed (STATUS.md's P2
// ChatMessage.Content structured rework). MarshalJSON is the mirror: it
// renders Text as a plain string, which is all a response ever carries —
// no backend adapter emits image content back.
//
// chatContentJSON 把 OpenAI 的 "content" 接受为裸字符串或内容片段数组（文本、
// image_url、file 与 input_audio）——与下方 stopField 处理 "stop" 的字符串-或-数组
// 模式相同。纯文本数组会收敛为 Text，Parts 留空，因此绝大多数的纯文本情形与
// 本类型加入 ContentParts 之前的 runtime.ChatMessage.Content 行为完全一致
// （STATUS.md 的 P2 ChatMessage.Content 结构化改造）。MarshalJSON 是镜像操作：
// 把 Text 渲染成纯字符串，因为响应永远只携带文本——没有任何适配器会把图片
// 内容传回来。
type chatContentJSON struct {
	Text  string
	Parts []chatContentPartJSON
}

type chatContentPartJSON struct {
	Type     string            `json:"type"`
	Text     string            `json:"text,omitempty"`
	ImageURL *chatImageURLJSON `json:"image_url,omitempty"`
	File     *struct {
		FileData string `json:"file_data"`
		Filename string `json:"filename"`
		FileID   string `json:"file_id"`
	} `json:"file,omitempty"`
	InputAudio *chatInputAudioJSON `json:"input_audio,omitempty"`
}

type chatImageURLJSON struct {
	URL    string `json:"url"`
	Detail string `json:"detail,omitempty"`
}

// chatInputAudioJSON mirrors OpenAI Chat Completions' input_audio content
// part (STATUS.md's P2 multimodal input): inline base64 audio bytes plus a
// format string, for an audio-capable model.
type chatInputAudioJSON struct {
	Data   string `json:"data"`
	Format string `json:"format,omitempty"`
}

func (c *chatContentJSON) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] != '[' {
		var s string
		if err := json.Unmarshal(b, &s); err == nil {
			c.Text, c.Parts = s, nil
			return nil
		}
	}
	var parts []chatContentPartJSON
	if err := json.Unmarshal(b, &parts); err != nil {
		return errors.New("content must be a string or an array of content parts")
	}
	allText := true
	for _, p := range parts {
		if p.Type != "text" {
			allText = false
			break
		}
	}
	if allText {
		c.Text, c.Parts = chatPartsText(parts), nil
		return nil
	}
	c.Text, c.Parts = "", parts
	return nil
}

func chatPartsText(parts []chatContentPartJSON) string {
	return textparts.Join(parts, func(p *chatContentPartJSON) string {
		if p.Type == "text" {
			return p.Text
		}
		return ""
	})
}

func (c chatContentJSON) MarshalJSON() ([]byte, error) {
	if len(c.Parts) == 0 {
		return json.Marshal(c.Text)
	}
	return json.Marshal(c.Parts)
}

// Chat accepts inline file.file_data. Responses uses input_file instead.
// Chat 使用内联 file.file_data，Responses 使用 input_file。
func toRuntimeContentParts(parts []chatContentPartJSON) ([]runtime.ContentPart, error) {
	if len(parts) == 0 {
		return nil, nil
	}
	out := make([]runtime.ContentPart, len(parts))
	for i, p := range parts {
		switch p.Type {
		case "text":
			out[i] = runtime.ContentPart{Type: "text", Text: p.Text}
		case "image_url":
			if p.ImageURL == nil || p.ImageURL.URL == "" {
				return nil, fmt.Errorf(`messages content part %d of type "image_url" requires "image_url.url"`, i)
			}
			out[i] = runtime.ContentPart{
				Type:     "image_url",
				ImageURL: &runtime.ContentImageURL{URL: p.ImageURL.URL, Detail: p.ImageURL.Detail},
			}
		case "file":
			if p.File == nil || p.File.FileID != "" || !strings.HasPrefix(p.File.FileData, "data:") {
				return nil, fmt.Errorf("messages content part %d requires inline file.file_data", i)
			}
			out[i] = runtime.ContentPart{Type: "file", File: &runtime.ContentFile{URL: p.File.FileData, Filename: p.File.Filename}}
		case "input_audio":
			if p.InputAudio == nil || p.InputAudio.Data == "" {
				return nil, fmt.Errorf(`messages content part %d of type "input_audio" requires "input_audio.data"`, i)
			}
			out[i] = runtime.ContentPart{
				Type:  "input_audio",
				Audio: &runtime.ContentAudio{Data: p.InputAudio.Data, Format: p.InputAudio.Format},
			}
		default:
			return nil, fmt.Errorf("content part type %q is not supported", p.Type)
		}
	}
	return out, nil
}

type toolCallJSON struct {
	Index    *int             `json:"index,omitempty"`
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function functionCallJSON `json:"function"`
}

type functionCallJSON struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type toolJSON struct {
	Type     string          `json:"type"`
	Function functionDefJSON `json:"function"`
}

type functionDefJSON struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type responseFormatJSON struct {
	Type       string                `json:"type"`
	JSONSchema *jsonSchemaFormatJSON `json:"json_schema,omitempty"`
}

type jsonSchemaFormatJSON struct {
	Name   string          `json:"name"`
	Strict bool            `json:"strict,omitempty"`
	Schema json.RawMessage `json:"schema"`
}

// stopField accepts OpenAI's "stop" as either a single string or an array
// of strings.
type stopField []string

func (f *stopField) UnmarshalJSON(b []byte) error {
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		if one != "" {
			*f = []string{one}
		}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*f = many
	return nil
}

type chatCompletionRequest struct {
	Model               string            `json:"model"`
	Messages            []chatMessageJSON `json:"messages"`
	Stream              bool              `json:"stream,omitempty"`
	Temperature         *float64          `json:"temperature,omitempty"`
	TopP                *float64          `json:"top_p,omitempty"`
	MaxTokens           *int              `json:"max_tokens,omitempty"`
	MaxCompletionTokens *int              `json:"max_completion_tokens,omitempty"`
	StreamOptions       *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options,omitempty"`
	Stop            stopField           `json:"stop,omitempty"`
	Seed            *int64              `json:"seed,omitempty"`
	Tools           []toolJSON          `json:"tools,omitempty"`
	ToolChoice      json.RawMessage     `json:"tool_choice,omitempty"`
	ResponseFormat  *responseFormatJSON `json:"response_format,omitempty"`
	ReasoningEffort string              `json:"reasoning_effort,omitempty"`
}

func (req chatCompletionRequest) toRuntime() (runtime.ChatRequest, error) {
	reasoning, err := reasoningFromEffort(req.ReasoningEffort, "reasoning_effort")
	if err != nil {
		return runtime.ChatRequest{}, err
	}
	out := runtime.ChatRequest{
		Model:       req.Model,
		Temperature: req.Temperature,
		TopP:        req.TopP,
		MaxTokens:   req.MaxTokens,
		Stop:        req.Stop,
		Seed:        req.Seed,
		Reasoning:   reasoning,
	}
	out.Messages = make([]runtime.ChatMessage, len(req.Messages))
	for i, m := range req.Messages {
		parts, err := toRuntimeContentParts(m.Content.Parts)
		if err != nil {
			return runtime.ChatRequest{}, fmt.Errorf("messages[%d]: %w", i, err)
		}
		out.Messages[i] = runtime.ChatMessage{
			Role:         m.Role,
			Content:      m.Content.Text,
			ContentParts: parts,
			Name:         m.Name,
			ToolCallID:   m.ToolCallID,
			ToolCalls:    toRuntimeToolCalls(m.ToolCalls),
		}
	}
	if len(req.Tools) > 0 {
		out.Tools = make([]runtime.Tool, len(req.Tools))
		for i, t := range req.Tools {
			out.Tools[i] = runtime.Tool{
				Type: t.Type,
				Function: runtime.FunctionDefinition{
					Name:        t.Function.Name,
					Description: t.Function.Description,
					Parameters:  t.Function.Parameters,
				},
			}
		}
	}
	out.Tools, err = clienttools.UniqueFunctions(out.Tools)
	if err != nil {
		return runtime.ChatRequest{}, err
	}
	if choice, ok := decodeToolChoice(req.ToolChoice); ok {
		out.ToolChoice = choice
	}
	if req.ResponseFormat != nil {
		rf := &runtime.ResponseFormat{Type: req.ResponseFormat.Type}
		if req.ResponseFormat.JSONSchema != nil {
			rf.JSONSchema = &runtime.JSONSchemaFormat{
				Name:   req.ResponseFormat.JSONSchema.Name,
				Strict: req.ResponseFormat.JSONSchema.Strict,
				Schema: req.ResponseFormat.JSONSchema.Schema,
			}
		}
		out.ResponseFormat = rf
	}
	return out, nil
}

// decodeToolChoice reduces OpenAI's tool_choice — a bare string ("auto",
// "none", "required") or an object naming one tool — to the plain string
// runtime.ChatRequest.ToolChoice carries: a quoted JSON string is unquoted,
// anything else passes through as compact JSON text for the backend adapter
// to interpret.
func decodeToolChoice(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s, true
	}
	return string(raw), true
}

func toRuntimeToolCalls(calls []toolCallJSON) []runtime.ToolCall {
	if len(calls) == 0 {
		return nil
	}
	out := make([]runtime.ToolCall, len(calls))
	for i, c := range calls {
		out[i] = runtime.ToolCall{
			ID:       c.ID,
			Type:     c.Type,
			Function: runtime.FunctionCall{Name: c.Function.Name, Arguments: c.Function.Arguments},
		}
	}
	return out
}

func fromRuntimeToolCalls(calls []runtime.ToolCall) []toolCallJSON {
	if len(calls) == 0 {
		return nil
	}
	out := make([]toolCallJSON, len(calls))
	for i, c := range calls {
		out[i] = toolCallJSON{
			ID:       c.ID,
			Type:     c.Type,
			Function: functionCallJSON{Name: c.Function.Name, Arguments: c.Function.Arguments},
		}
	}
	return out
}

type usageJSON struct {
	PromptTokens            int                          `json:"prompt_tokens"`
	CompletionTokens        int                          `json:"completion_tokens,omitempty"`
	TotalTokens             int                          `json:"total_tokens"`
	CompletionTokensDetails *completionTokensDetailsJSON `json:"completion_tokens_details,omitempty"`
}

type completionTokensDetailsJSON struct {
	ReasoningTokens int `json:"reasoning_tokens"`
}

// chatUsageJSON renders usage for a chat completion. completion_tokens_details
// appears only when the backend reported reasoning tokens: a zero there would
// claim the model did not reason, not that nobody counted.
//
// chatUsageJSON 渲染一次 chat completion 的用量。completion_tokens_details 只在后端
// 报告了思考 token 时出现：在那里写 0 等于断言模型没有思考，而不是没人统计。
func chatUsageJSON(u runtime.Usage) usageJSON {
	out := usageJSON{
		PromptTokens:     u.PromptTokens,
		CompletionTokens: u.CompletionTokens,
		TotalTokens:      u.TotalTokens,
	}
	if u.ReasoningTokens > 0 {
		out.CompletionTokensDetails = &completionTokensDetailsJSON{ReasoningTokens: u.ReasoningTokens}
	}
	return out
}

type chatCompletionResponse struct {
	ID      string           `json:"id"`
	Object  string           `json:"object"`
	Created int64            `json:"created"`
	Model   string           `json:"model"`
	Choices []chatChoiceJSON `json:"choices"`
	Usage   usageJSON        `json:"usage"`
}

type chatChoiceJSON struct {
	Index        int             `json:"index"`
	Message      chatMessageJSON `json:"message"`
	FinishReason string          `json:"finish_reason"`
}

type chatCompletionChunk struct {
	ID      string                `json:"id"`
	Object  string                `json:"object"`
	Created int64                 `json:"created"`
	Model   string                `json:"model"`
	Choices []chatChunkChoiceJSON `json:"choices"`
	Usage   *usageJSON            `json:"usage,omitempty"`
}

type chatChunkChoiceJSON struct {
	Index        int                  `json:"index"`
	Delta        chatMessageDeltaJSON `json:"delta"`
	FinishReason *string              `json:"finish_reason"`
}

type chatMessageDeltaJSON struct {
	Role             string         `json:"role,omitempty"`
	Content          string         `json:"content,omitempty"`
	ReasoningContent string         `json:"reasoning_content,omitempty"`
	ToolCalls        []toolCallJSON `json:"tool_calls,omitempty"`
}

// -----------------------------------------------------------------------
// Handler
// -----------------------------------------------------------------------

// chatCompletions implements POST /v1/chat/completions, dispatching to
// chatNonStream or chatStream depending on the "stream" field.
// chatCompletions 实现 Chat Completions；原生 Messages 模型走兼容转换，其他模型按 stream 分派。
func (h *handlers) chatCompletions(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var raw json.RawMessage
	var req chatCompletionRequest
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "the request body is not valid JSON")
		return
	}
	r, raw, err := prepareRequest(r, raw, dialectChat)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
		return
	}
	if json.Unmarshal(raw, &req) != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", "the request body is not valid JSON")
		return
	}
	if req.Model == "" || len(req.Messages) == 0 {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", "model and a non-empty messages array are required")
		return
	}
	if h.moderation.Enabled() && h.denied(r, req.moderationMessages()) {
		writeOpenAIError(w, http.StatusForbidden, "permission_error", "content_policy_violation", moderationMessage)
		return
	}
	if req.Stream {
		stream := h.observeInferenceStream(w, r, EndpointChatCompletions, req.Model, start)
		defer stream.finish()
		w = stream
	}
	if err := h.awaitConversationModel(r.Context(), req.Model, req.Stream); err != nil {
		handleDispatchError(w, h.logger, err)
		return
	}
	if h.useNativeChat(r.Context(), req) {
		h.nativeChat(w, r, req, raw, start)
		return
	}
	var limitParameters []string
	if req.MaxTokens != nil {
		limitParameters = append(limitParameters, "max_tokens")
	}
	if req.MaxCompletionTokens != nil {
		limitParameters = append(limitParameters, "max_completion_tokens")
	}
	if req.MaxTokens == nil {
		req.MaxTokens = req.MaxCompletionTokens
	}
	canonical, err := req.toRuntime()
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
		return
	}

	if req.Stream {
		h.chatStream(w, r, canonical, start, limitParameters)
		return
	}
	h.chatNonStream(w, r, canonical, start, limitParameters)
}

func (h *handlers) chatNonStream(w http.ResponseWriter, r *http.Request, canonical runtime.ChatRequest, start time.Time, limitParameters []string) {
	resp, candidate, err := h.sched.Chat(r.Context(), canonical)
	if err != nil {
		handleDispatchError(w, h.logger, err)
		return
	}
	writeChatLimitWarning(w, candidate, canonical, limitParameters...)

	body := chatCompletionResponse{
		ID:      resp.ID,
		Object:  "chat.completion",
		Created: resp.CreatedAt.Unix(),
		Model:   resp.Model,
		Choices: []chatChoiceJSON{{
			Index: 0,
			Message: chatMessageJSON{
				Role:             resp.Message.Role,
				Content:          chatContentJSON{Text: resp.Message.Content},
				ToolCalls:        fromRuntimeToolCalls(resp.Message.ToolCalls),
				ReasoningContent: resp.Message.ReasoningContent,
			},
			FinishReason: resp.FinishReason,
		}},
		Usage: chatUsageJSON(resp.Usage),
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
	h.logTTFT(r, canonical.Model, candidate.NodeID, start, false)
	// A non-streamed response's first byte is its last: TTFT and total
	// response time are the same number, and only the latter is recorded, so
	// the TTFT distribution stays a statement about streaming.
	//
	// 非流式响应的首字节就是它的末字节：TTFT 与总响应时间是同一个数字，因此只记录
	// 后者，好让 TTFT 分布始终是关于流式的陈述。
	h.recordUsageOn(r.Context(), candidate, resp.Usage, time.Since(start), UsageEndpointChat, canonical.Model)
}

func (h *handlers) chatStream(w http.ResponseWriter, r *http.Request, canonical runtime.ChatRequest, start time.Time, limitParameters []string) {
	stream, candidate, err := h.sched.ChatStream(r.Context(), canonical)
	if err != nil {
		handleDispatchError(w, h.logger, err)
		return
	}
	defer stream.Close()
	writeChatLimitWarning(w, candidate, canonical, limitParameters...)

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeOpenAIError(w, http.StatusInternalServerError, "api_error", "streaming_unsupported", "this connection does not support streaming")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	// A client disconnect unblocks the Recv below on its own:
	// tunnelserver.Response.Recv selects on the request's context (call.go),
	// so cancellation returns from it immediately and the deferred Close then
	// carries the cancel across the tunnel to the Agent, per the rule
	// "任何一跳都不得无界缓冲".
	//
	// There used to be a goroutine here that called Close on cancellation.
	// It bought nothing — Recv already returns on its own — and it broke
	// Response's stated single-consumer contract (see call.go's note on the
	// recording state), which the race detector caught as a real data race
	// between that Close and this Recv.
	//
	// 客户端断连会让下面的 Recv 自行解除阻塞：tunnelserver.Response.Recv 自己 select
	// 请求的 context（call.go），因此取消会让它立即返回，随后被 defer 的 Close 把这次
	// 取消经隧道送给 Agent，对应「任何一跳都不得无界缓冲」。
	//
	// 这里原本有一个在取消时调用 Close 的协程。它什么也没换来——Recv 本就会自行返回
	// ——却破坏了 Response 声明的单消费者契约（见 call.go 对记录状态的说明），竞态
	// 检测器把它抓成了那次 Close 与这里的 Recv 之间的一次真实数据竞争。

	loggedTTFT := false
	// The last usage the backend reported wins: OpenAI's streaming protocol
	// puts usage on a trailing chunk, and a backend that sends it more than
	// once is restating a running total rather than adding to it.
	//
	// 以后端最后一次上报的用量为准：OpenAI 的流式协议把用量放在末尾的 chunk 上，而
	// 多次发送用量的后端是在重述一个累计值，不是在做累加。
	var usage runtime.Usage
	for {
		ev, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			flusher.Flush()
			observedStream(w).end(streamCompleted)
			h.recordUsageOn(r.Context(), candidate, usage, time.Since(start), UsageEndpointChat, canonical.Model)
			return
		}
		if err != nil {
			observedStream(w).fail(err)
			// The stream already wrote at least the SSE header; an
			// OpenAI-shaped JSON error body would not parse as an SSE
			// event, so the failure is reported as an event instead of a
			// changed status code.
			if runtime.IsManagedCLI(candidate.Kind) {
				_, typ, code, msg := h.cliStreamFailure(w, r, candidate, err)
				_ = writeSSE(w, openAIErrorBody{Error: openAIError{Message: msg, Type: typ, Code: code}})
				flusher.Flush()
				return
			}
			h.logger.Error("chat stream failed", slog.Any("error", err), slog.String("node_id", candidate.NodeID))
			_ = writeSSE(w, chatCompletionChunk{
				Object:  "chat.completion.chunk",
				Choices: []chatChunkChoiceJSON{{Delta: chatMessageDeltaJSON{}, FinishReason: strPtr("error")}},
			})
			flusher.Flush()
			return
		}

		chunk := chatCompletionChunk{
			ID:     ev.ID,
			Object: "chat.completion.chunk",
			Model:  ev.Model,
			Choices: []chatChunkChoiceJSON{{
				Index: 0,
				Delta: chatMessageDeltaJSON{
					Role:             ev.Delta.Role,
					Content:          ev.Delta.Content,
					ReasoningContent: ev.Delta.ReasoningContent,
					ToolCalls:        toolCallDeltasToJSON(ev.Delta.ToolCalls),
				},
				FinishReason: finishReasonPtr(ev.FinishReason),
			}},
		}
		if ev.Usage != nil {
			usage = *ev.Usage
			counts := chatUsageJSON(*ev.Usage)
			chunk.Usage = &counts
		}
		if err := writeSSE(w, chunk); err != nil {
			return
		}
		flusher.Flush()
		if ev.Delta.Content != "" || ev.Delta.ReasoningContent != "" || hasToolCallContent(ev.Delta.ToolCalls) {
			observedStream(w).content()
		}
		if !loggedTTFT {
			loggedTTFT = true
			h.logTTFT(r, canonical.Model, candidate.NodeID, start, true)
			// Measured after Flush, not before: a chunk still sitting in a
			// buffer has not reached anyone, and the whole point of this
			// figure is what the client actually experienced.
			//
			// 在 Flush 之后而不是之前计量：还留在缓冲里的 chunk 并没有到达任何人，
			// 而这个数字的全部意义就在于客户端实际体验到了什么。
			h.metrics.TTFT(EndpointChatCompletions, time.Since(start))
		}
	}
}

func writeSSE(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte("data: ")); err != nil {
		return err
	}
	if _, err := w.Write(b); err != nil {
		return err
	}
	_, err = w.Write([]byte("\n\n"))
	return err
}

func toolCallDeltasToJSON(deltas []runtime.ToolCallDelta) []toolCallJSON {
	if len(deltas) == 0 {
		return nil
	}
	out := make([]toolCallJSON, len(deltas))
	for i, d := range deltas {
		out[i] = toolCallJSON{
			ID:       d.ID,
			Type:     d.Type,
			Function: functionCallJSON{Name: d.Function.Name, Arguments: d.Function.Arguments},
		}
	}
	return out
}

func finishReasonPtr(reason string) *string {
	if reason == "" {
		return nil
	}
	return &reason
}

func strPtr(s string) *string { return &s }

// logTTFT records the time from this handler receiving the request to its
// first byte of response content — the front-door TTFT figure tunnel/README.md's
// phase 7 asks be measured against the tunnel-only baseline. It never logs
// message content.
func (h *handlers) logTTFT(r *http.Request, model, nodeID string, start time.Time, streamed bool) {
	h.logger.Info("chat ttft",
		slog.String("request_id", requestIDFrom(r.Context())),
		slog.String("model", model),
		slog.String("node_id", nodeID),
		slog.Bool("streamed", streamed),
		slog.Duration("ttft", time.Since(start)))
}
