package qwen

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/packages/respjson"
	"github.com/openai/openai-go/v3/packages/ssestream"
	"github.com/openai/openai-go/v3/shared"

	"AIServeWeave/common/pricing"
	"AIServeWeave/common/runtime"
	"AIServeWeave/common/runtime/internal/oaibase"
	oaicompat "AIServeWeave/common/runtime/openai"
)

// chatParams converts req to the SDK's parameters. Thinking switches and
// caller extras are fields OpenAI does not define, so they travel as extra
// fields; an extra that names a field this adapter fills is refused rather
// than silently overriding it.
//
// chatParams 把 req 转换为 SDK 参数。思考开关与调用方的附加字段不是 OpenAI 定义的字段，
// 因此作为附加字段传输；附加字段若与本适配器填写的字段同名则拒绝，而不是悄悄覆盖。
func chatParams(req runtime.ChatRequest) (openai.ChatCompletionNewParams, error) {
	params := openai.ChatCompletionNewParams{Model: req.Model}
	for _, m := range req.Messages {
		message, err := messageParam(m)
		if err != nil {
			return params, err
		}
		params.Messages = append(params.Messages, message)
	}
	if req.Temperature != nil {
		params.Temperature = openai.Float(*req.Temperature)
	}
	if req.TopP != nil {
		params.TopP = openai.Float(*req.TopP)
	}
	if req.MaxTokens != nil {
		params.MaxTokens = openai.Int(int64(*req.MaxTokens))
	}
	if req.Seed != nil {
		params.Seed = openai.Int(*req.Seed)
	}
	if len(req.Stop) > 0 {
		params.Stop.OfStringArray = req.Stop
	}
	for _, tool := range req.Tools {
		params.Tools = append(params.Tools, toolParam(tool))
	}
	if choice := strings.TrimSpace(req.ToolChoice); strings.HasPrefix(choice, "{") && json.Valid([]byte(choice)) {
		params.ToolChoice = param.Override[openai.ChatCompletionToolChoiceOptionUnionParam](json.RawMessage(choice))
	} else if req.ToolChoice != "" {
		params.ToolChoice.OfAuto = openai.String(req.ToolChoice)
	}
	if rf := req.ResponseFormat; rf != nil {
		format, err := responseFormatParam(*rf)
		if err != nil {
			return params, err
		}
		params.ResponseFormat = format
	}

	extra := make(map[string]any, len(req.Extra)+2)
	for name, value := range req.Extra {
		if oaicompat.ModeledChatField(name) {
			return params, fmt.Errorf("extra key %q collides with a modeled request field", name)
		}
		extra[name] = value
	}
	if r := req.Reasoning; r != nil {
		extra["enable_thinking"] = r.Enabled
		if r.Enabled && (r.BudgetTokens > 0 || r.Effort != "") {
			extra["thinking_budget"] = r.Budget()
		}
	}
	if len(extra) > 0 {
		params.SetExtraFields(extra)
	}
	return params, nil
}

func messageParam(m runtime.ChatMessage) (openai.ChatCompletionMessageParamUnion, error) {
	var out openai.ChatCompletionMessageParamUnion
	parts, err := contentParts(m.ContentParts)
	if err != nil {
		return out, err
	}
	// Only a user message's parts have a typed slot for images, audio and
	// files. Other roles carry theirs as an extra field, which keeps what a
	// tool returned (a screenshot, say) instead of dropping it.
	// 只有用户消息的片段有图片、音频与文件的类型化位置。其他角色以附加字段携带，使工具
	// 返回的内容（例如截图）得以保留，而不是被丢掉。
	content := map[string]any{"content": parts}
	name := param.Opt[string]{}
	if m.Name != "" {
		name = openai.String(m.Name)
	}
	switch m.Role {
	case "system":
		msg := &openai.ChatCompletionSystemMessageParam{Name: name}
		msg.Content.OfString = openai.String(m.Content)
		if len(parts) > 0 {
			msg.SetExtraFields(content)
		}
		out.OfSystem = msg
	case "developer":
		msg := &openai.ChatCompletionDeveloperMessageParam{Name: name}
		msg.Content.OfString = openai.String(m.Content)
		if len(parts) > 0 {
			msg.SetExtraFields(content)
		}
		out.OfDeveloper = msg
	case "user":
		msg := &openai.ChatCompletionUserMessageParam{Name: name}
		if len(parts) > 0 {
			msg.Content.OfArrayOfContentParts = parts
		} else {
			msg.Content.OfString = openai.String(m.Content)
		}
		out.OfUser = msg
	case "assistant":
		msg := &openai.ChatCompletionAssistantMessageParam{Name: name}
		msg.Content.OfString = openai.String(m.Content)
		if len(parts) > 0 {
			msg.SetExtraFields(content)
		}
		for _, call := range m.ToolCalls {
			msg.ToolCalls = append(msg.ToolCalls, openai.ChatCompletionMessageToolCallUnionParam{OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
				ID:       call.ID,
				Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{Name: call.Function.Name, Arguments: call.Function.Arguments},
			}})
		}
		out.OfAssistant = msg
	case "tool":
		msg := &openai.ChatCompletionToolMessageParam{ToolCallID: m.ToolCallID}
		msg.Content.OfString = openai.String(m.Content)
		if len(parts) > 0 {
			msg.SetExtraFields(content)
		}
		out.OfTool = msg
	default:
		return out, fmt.Errorf("message role %q is not supported", m.Role)
	}
	return out, nil
}

func contentParts(parts []runtime.ContentPart) ([]openai.ChatCompletionContentPartUnionParam, error) {
	if len(parts) == 0 {
		return nil, nil
	}
	out := make([]openai.ChatCompletionContentPartUnionParam, 0, len(parts))
	for _, p := range parts {
		switch {
		case p.Type == "text":
			out = append(out, openai.TextContentPart(p.Text))
		case p.Type == "image_url" && p.ImageURL != nil:
			out = append(out, openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{URL: p.ImageURL.URL, Detail: p.ImageURL.Detail}))
		case p.Type == "input_audio" && p.Audio != nil:
			out = append(out, openai.InputAudioContentPart(openai.ChatCompletionContentPartInputAudioInputAudioParam{Data: p.Audio.Data, Format: p.Audio.Format}))
		case p.Type == "file" && p.File != nil:
			file := openai.ChatCompletionContentPartFileFileParam{FileData: openai.String(p.File.URL)}
			if p.File.Filename != "" {
				file.Filename = openai.String(p.File.Filename)
			}
			out = append(out, openai.FileContentPart(file))
		default:
			return nil, fmt.Errorf("content part type %q is not supported", p.Type)
		}
	}
	return out, nil
}

// toolParam keeps the parameters' JSON Schema byte for byte: decoding it
// into the SDK's map would reorder keys and round large integers.
//
// toolParam 逐字节保留参数的 JSON Schema：解码进 SDK 的 map 会打乱键序并使大整数失真。
func toolParam(t runtime.Tool) openai.ChatCompletionToolUnionParam {
	fn := shared.FunctionDefinitionParam{Name: t.Function.Name}
	if t.Function.Description != "" {
		fn.Description = openai.String(t.Function.Description)
	}
	if len(t.Function.Parameters) > 0 {
		fn.SetExtraFields(map[string]any{"parameters": t.Function.Parameters})
	}
	return openai.ChatCompletionFunctionTool(fn)
}

func responseFormatParam(rf runtime.ResponseFormat) (openai.ChatCompletionNewParamsResponseFormatUnion, error) {
	var out openai.ChatCompletionNewParamsResponseFormatUnion
	switch rf.Type {
	case "text":
		out.OfText = &shared.ResponseFormatTextParam{}
	case "json_object":
		out.OfJSONObject = &shared.ResponseFormatJSONObjectParam{}
	case "json_schema":
		if rf.JSONSchema == nil {
			return out, fmt.Errorf("response_format json_schema carries no schema")
		}
		schema := shared.ResponseFormatJSONSchemaJSONSchemaParam{Name: rf.JSONSchema.Name}
		if rf.JSONSchema.Strict {
			schema.Strict = openai.Bool(true)
		}
		if len(rf.JSONSchema.Schema) > 0 {
			schema.Schema = rf.JSONSchema.Schema
		}
		out.OfJSONSchema = &shared.ResponseFormatJSONSchemaParam{JSONSchema: schema}
	default:
		return out, fmt.Errorf("response_format type %q is not supported", rf.Type)
	}
	return out, nil
}

// reasoning reads the provider's reasoning_content, which the SDK keeps
// among the fields it does not model.
//
// reasoning 读取供应商的 reasoning_content，SDK 把它放在未建模的字段里。
func reasoning(extra map[string]respjson.Field) string {
	var text string
	if field, ok := extra["reasoning_content"]; ok && field.Raw() != "" {
		_ = json.Unmarshal([]byte(field.Raw()), &text) // null stays empty / null 保持为空
	}
	return text
}

// usageOf converts reported usage. prompt_tokens already counts the cached
// tokens, so they are a detail, not an addition.
//
// usageOf 转换上报的用量。prompt_tokens 已计入缓存 token，因此缓存部分是明细，不另外相加。
func usageOf(u openai.CompletionUsage) runtime.Usage {
	out := runtime.Usage{
		PromptTokens:     int(u.PromptTokens),
		CompletionTokens: int(u.CompletionTokens),
		TotalTokens:      int(u.TotalTokens),
		ReasoningTokens:  int(u.CompletionTokensDetails.ReasoningTokens),
	}
	out.AddDetail(pricing.MeterCacheRead, u.PromptTokensDetails.CachedTokens)
	return out
}

// Chat sends a non-streaming chat completion through the capability gate.
// Chat 经能力门禁发送非流式聊天补全。
func (r *Runtime) Chat(ctx context.Context, req runtime.ChatRequest) (runtime.ChatResponse, error) {
	const op = "chat"
	req = r.base.ReasoningHint(req)
	params, err := chatParams(req)
	if err != nil {
		return runtime.ChatResponse{}, r.base.Errorf(runtime.ErrorInvalidConfig, op, "%v", err)
	}
	release, err := r.base.BeginRequest(op, req.Model, oaibase.ChatCapabilities(req)...)
	if err != nil {
		return runtime.ChatResponse{}, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, r.cfg.RequestTimeout)
	defer cancel()

	resp, err := r.chat.New(ctx, params)
	if err != nil {
		return runtime.ChatResponse{}, r.failure(ctx, op, err)
	}
	if resp == nil || len(resp.Choices) == 0 {
		return runtime.ChatResponse{}, r.base.Errorf(runtime.ErrorProtocol, op, "the provider returned no choices")
	}
	choice := resp.Choices[0]
	message := runtime.ChatMessage{
		Role:             string(choice.Message.Role),
		Content:          choice.Message.Content,
		ReasoningContent: reasoning(choice.Message.JSON.ExtraFields),
	}
	for _, call := range choice.Message.ToolCalls {
		message.ToolCalls = append(message.ToolCalls, runtime.ToolCall{ID: call.ID, Type: call.Type,
			Function: runtime.FunctionCall{Name: call.Function.Name, Arguments: call.Function.Arguments}})
	}
	return runtime.ChatResponse{
		ID:           resp.ID,
		Model:        resp.Model,
		Message:      message,
		FinishReason: choice.FinishReason,
		Usage:        usageOf(resp.Usage),
		CreatedAt:    time.Unix(resp.Created, 0).UTC(),
	}, nil
}

// ChatStream sends a streaming chat completion. The stream holds the
// instance's concurrency slot until it is closed, which callers must do even
// after io.EOF.
//
// ChatStream 发送流式聊天补全。流在关闭之前一直占用本实例的并发槽位，调用方即使收到
// io.EOF 也必须关闭它。
func (r *Runtime) ChatStream(ctx context.Context, req runtime.ChatRequest) (runtime.Stream[runtime.ChatEvent], error) {
	const op = "chat_stream"
	req = r.base.ReasoningHint(req)
	params, err := chatParams(req)
	if err != nil {
		return nil, r.base.Errorf(runtime.ErrorInvalidConfig, op, "%v", err)
	}
	params.StreamOptions.IncludeUsage = openai.Bool(true)
	release, err := r.base.BeginRequest(op, req.Model, append(oaibase.ChatCapabilities(req), runtime.CapabilityChatStream)...)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.RequestTimeout)
	upstream := r.chat.NewStreaming(ctx, params)
	if err := upstream.Err(); err != nil {
		err = r.failure(ctx, op, err)
		cancel()
		release()
		return nil, err
	}
	out := runtime.NewChanStream[runtime.ChatEvent](0)
	go r.forward(ctx, cancel, upstream, out)
	return &stream[runtime.ChatEvent]{ChanStream: out, stop: func() { cancel(); release() }}, nil
}

// stream releases what its producer holds when the consumer closes it.
// stream 在消费方关闭时释放生产方持有的资源。
type stream[T any] struct {
	*runtime.ChanStream[T]
	stop func()
	once sync.Once
}

func (s *stream[T]) Close() error {
	s.once.Do(s.stop)
	return s.ChanStream.Close()
}

// forward copies SDK chunks to out. The idle timer is what notices a stream
// that stalls without ending, which the SDK does not watch for.
//
// forward 把 SDK 的数据块复制到 out。空闲计时器用来发现停滞却不结束的流，SDK 不关注
// 这种情况。
func (r *Runtime) forward(ctx context.Context, cancel context.CancelFunc, upstream *ssestream.Stream[openai.ChatCompletionChunk], out *runtime.ChanStream[runtime.ChatEvent]) {
	defer upstream.Close()
	idle := r.cfg.StreamIdleTimeout
	var timer *time.Timer
	if idle > 0 {
		timer = time.AfterFunc(idle, cancel)
		defer timer.Stop()
	}
	for upstream.Next() {
		// A slow consumer is not a stalled provider.
		// 消费方读得慢不等于供应商停滞。
		if timer != nil {
			timer.Stop()
		}
		if !out.Send(chatEvent(upstream.Current())) {
			return // the consumer closed the stream / 消费方关闭了流
		}
		if timer != nil {
			timer.Reset(idle)
		}
	}
	err := upstream.Err()
	if err != nil {
		err = r.failure(ctx, "chat_stream", err)
	}
	out.CloseWithError(err)
}

func chatEvent(chunk openai.ChatCompletionChunk) runtime.ChatEvent {
	event := runtime.ChatEvent{ID: chunk.ID, Model: chunk.Model}
	if chunk.JSON.Usage.Valid() {
		usage := usageOf(chunk.Usage)
		event.Usage = &usage
	}
	if len(chunk.Choices) == 0 {
		return event
	}
	choice := chunk.Choices[0]
	event.FinishReason = choice.FinishReason
	event.Delta = runtime.ChatMessageDelta{
		Role:             choice.Delta.Role,
		Content:          choice.Delta.Content,
		ReasoningContent: reasoning(choice.Delta.JSON.ExtraFields),
	}
	for _, call := range choice.Delta.ToolCalls {
		event.Delta.ToolCalls = append(event.Delta.ToolCalls, runtime.ToolCallDelta{Index: int(call.Index), ID: call.ID, Type: call.Type,
			Function: runtime.FunctionCallDelta{Name: call.Function.Name, Arguments: call.Function.Arguments}})
	}
	return event
}
