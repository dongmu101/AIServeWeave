package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/attachments"
)

type attachmentFailure struct{ cause error }

func (e *attachmentFailure) Error() string { return e.cause.Error() }
func (e *attachmentFailure) Unwrap() error { return e.cause }

func attachmentPart(b messageBlock) attachments.Part {
	return attachments.Part{Type: b.Type, Text: b.Text, Title: b.Title, Source: b.Source}
}

func (s *messagesSession) prepareBlocks(ctx context.Context, list []messageBlock, tool bool) ([]messageBlock, error) {
	var output []messageBlock
	for _, block := range list {
		if block.Type == "tool_result" {
			inner, _ := inputBlocks(block.Content)
			prepared, err := s.prepareBlocks(ctx, inner, tool)
			if err != nil {
				return nil, err
			}
			block.Content, _ = json.Marshal(prepared)
		} else if block.Type == "document" || block.Type == "video" {
			part := attachmentPart(block)
			cached, err := s.attachments.convert(ctx, attachmentKey(s.owner.tenant, part, tool), func(ctx context.Context) ([]messageBlock, int, error) {
				parts, err := s.processor.Convert(ctx, part, tool)
				if err != nil {
					return nil, 0, err
				}
				converted := make([]messageBlock, 0, len(parts))
				for _, part := range parts {
					converted = append(converted, messageBlock{Type: part.Type, Text: part.Text, Title: part.Title, Source: part.Source})
				}
				encoded, _ := json.Marshal(converted)
				if len(encoded) > maxRequestBytes {
					return nil, 0, attachments.ErrLimit
				}
				return converted, len(encoded), nil
			})
			if err != nil {
				return nil, &attachmentFailure{err}
			}
			// Cached content is shared: append copies the blocks, never the slice.
			// 缓存内容是共享的：append 复制内容块，而不共用切片。
			output = append(output, cached...)
			continue
		}
		output = append(output, block)
	}
	data, _ := json.Marshal(output)
	if len(data) > maxRequestBytes {
		return nil, &attachmentFailure{attachments.ErrLimit}
	}
	return output, nil
}

// prepareResults converts the document and video blocks of bridge tool
// results in place, leaving only the text and image content MCP can carry.
// Results without such blocks are left untouched and cost nothing.
// prepareResults 原地转换桥接工具结果中的文档与视频块，只留下 MCP 能承载的文本和图片。
// 不含此类块的结果保持不变，没有额外开销。
func (b *messagesBridge) prepareResults(ctx context.Context, owner principal, req messagesRequest, results map[string]toolResult) error {
	var tmp *messagesSession
	for id, result := range results {
		if !slices.ContainsFunc(result.Content, func(block messageBlock) bool { return block.Type == "document" || block.Type == "video" }) {
			continue
		}
		if tmp == nil {
			tmp = &messagesSession{request: req, processor: b.processor, attachments: b.attachments, owner: owner}
		}
		prepared, err := tmp.prepareBlocks(ctx, result.Content, true)
		if err != nil {
			return err
		}
		result.Content = prepared
		results[id] = result
	}
	return nil
}

func (s *messagesSession) prepareMessages(ctx context.Context) ([]bridgeMessage, error) {
	result := make([]bridgeMessage, len(s.request.Messages))
	for i, message := range s.request.Messages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(message.Content) > 0 && message.Content[0] == '"' {
			result[i] = message
			continue
		}
		list, _ := blocks(message.Content)
		prepared, err := s.prepareBlocks(ctx, list, false)
		if err != nil {
			return nil, err
		}
		message.Content, _ = json.Marshal(prepared)
		result[i] = message
	}
	return result, nil
}

// attachmentError logs only a fixed category; it never logs file names or process output.
// attachmentError 只记录固定分类，不记录文件名、附件内容或转换器原始输出。
func (r *Runtime) attachmentError(logger *slog.Logger, err error) error {
	var failure *attachmentFailure
	if !errors.As(err, &failure) {
		return nil
	}
	code, reason := runtime.ErrorUpstream, "conversion_failed"
	switch {
	case errors.Is(err, attachments.ErrDependency):
		code, reason = runtime.ErrorCapability, "converter_unavailable"
	case errors.Is(err, attachments.ErrInvalid):
		code, reason = runtime.ErrorInvalidConfig, "invalid_attachment"
	case errors.Is(err, attachments.ErrLimit):
		code, reason = runtime.ErrorResponseTooLarge, "attachment_limit"
	case errors.Is(err, attachments.ErrBusy):
		code, reason = runtime.ErrorBackpressure, "converter_busy"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		code, reason = runtime.ErrorTimeout, "conversion_timeout"
	}
	logger.Warn("Claude attachment processing failed", "runtime_id", r.cfg.ID, "reason", reason)
	return &runtime.RuntimeError{Code: code, RuntimeID: r.cfg.ID, Kind: runtime.KindClaude, Operation: "attachments", Message: reason}
}

// nativeExtension reports whether a native block is one of this platform's
// attachment extensions, which the upstream API would refuse: a video, or a
// base64 document other than a PDF (Office and text files).
//
// nativeExtension 判断原生内容块是否属于本平台的附件扩展（上游 API 会拒绝）：视频，
// 或 PDF 之外的 base64 文档（Office 与文本文件）。
func nativeExtension(block map[string]json.RawMessage) bool {
	var kind string
	_ = json.Unmarshal(block["type"], &kind)
	if kind == "video" {
		return true
	}
	var source struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
	}
	return kind == "document" && json.Unmarshal(block["source"], &source) == nil && source.Type == "base64" && source.MediaType != "application/pdf"
}

// nativeBlocks converts the extension blocks of one content array in place,
// recursing into tool results; it reports whether anything changed. A
// converted block's cache_control moves to the last block it became, so the
// caller's cache breakpoint stays where it was.
//
// nativeBlocks 就地转换一个内容数组中的扩展块，并递归进入工具结果；返回是否有改动。被转换
// 块的 cache_control 移到其转换结果的最后一块上，使调用方的缓存断点位置不变。
func (s *messagesSession) nativeBlocks(ctx context.Context, raw json.RawMessage) (json.RawMessage, bool, error) {
	if len(raw) == 0 || raw[0] != '[' {
		return raw, false, nil
	}
	var list []map[string]json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return raw, false, nil // a string content has no attachments / 字符串内容没有附件
	}
	var output []map[string]json.RawMessage
	changed := false
	for _, block := range list {
		var kind string
		_ = json.Unmarshal(block["type"], &kind)
		if kind == "tool_result" && len(block["content"]) > 0 {
			inner, innerChanged, err := s.nativeBlocks(ctx, block["content"])
			if err != nil {
				return nil, false, err
			}
			if innerChanged {
				block["content"], changed = inner, true
			}
		}
		if !nativeExtension(block) {
			output = append(output, block)
			continue
		}
		var parsed messageBlock
		if json.Unmarshal(mustMarshal(block), &parsed) != nil {
			return nil, false, &attachmentFailure{attachments.ErrInvalid}
		}
		// Upstream accepts documents in tool results, so these convert as top-level content.
		// 上游接受工具结果中的文档，因此这里按顶层内容转换。
		prepared, err := s.prepareBlocks(ctx, []messageBlock{parsed}, false)
		if err != nil {
			return nil, false, err
		}
		for i, part := range prepared {
			var converted map[string]json.RawMessage
			_ = json.Unmarshal(mustMarshal(part), &converted)
			if cache, ok := block["cache_control"]; ok && i == len(prepared)-1 {
				converted["cache_control"] = cache
			}
			output = append(output, converted)
		}
		changed = true
	}
	if !changed {
		return raw, false, nil
	}
	encoded, err := encodeMessagesJSON(output)
	return encoded, true, err
}

// nativeMessages returns the native messages with platform attachments
// converted into content the upstream accepts, or nil when there are none.
// Every other block keeps its original fields.
//
// nativeMessages 返回把本平台附件转换为上游可接受内容后的原生消息；没有附件时返回 nil。
// 其他内容块保留全部原始字段。
func (s *messagesSession) nativeMessages(ctx context.Context) (json.RawMessage, error) {
	var messages []map[string]json.RawMessage
	if json.Unmarshal(s.request.nativeDocument["messages"], &messages) != nil {
		return nil, errMessages
	}
	aliases := s.request.toolAliases()
	changed := false
	for _, message := range messages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if raw := message["content"]; len(raw) == 0 || raw[0] != '[' {
			continue
		}
		content, messageChanged, err := s.nativeBlocks(ctx, message["content"])
		if err != nil {
			return nil, err
		}
		if messageChanged {
			message["content"], changed = content, true
		}
		if renamed, ok := aliases.content(message["content"]); ok {
			message["content"], changed = renamed, true
		}
	}
	if !changed {
		return nil, nil
	}
	encoded, err := encodeMessagesJSON(messages)
	if err != nil || len(encoded) > maxRequestBytes {
		return nil, &attachmentFailure{attachments.ErrLimit}
	}
	return encoded, nil
}

// mustMarshal never escapes <, > and & as \u003c and so on. Re-encoded
// native content goes into the CLI settings file, where each such escape
// costs seven bytes instead of one against maxCLISettingsBytes.
// mustMarshal 不把 <、>、& 转义为 \u003c 等形式。重新编码的原生内容会写入 CLI 设置文件，
// 每个这样的转义在 maxCLISettingsBytes 中占 7 字节而不是 1 字节。
func mustMarshal(v any) json.RawMessage {
	data, _ := encodeMessagesJSON(v)
	return data
}
