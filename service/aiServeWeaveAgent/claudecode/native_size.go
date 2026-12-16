package claudecode

import (
	"bytes"
	"encoding/json/jsontext"
)

// Count complete wire blocks before conversion, including nested tool results.
// Only sizes leave this pass. Avoid decoding base64 or taking a second copy.
// 统计转换前的完整媒体块字节数，不解码图片，不保留原文。
type nativeInputSize struct {
	images, imageBytes, documents, documentBytes, videos, videoBytes int
	uncertain                                                        bool
}

func (n nativeInputSize) needsConversion() bool { return n.uncertain || n.documents+n.videos > 0 }

func measureNativeInput(r *messagesRequest) (n nativeInputSize) {
	for _, m := range r.Messages {
		if !n.blocks(m.Content, 0) {
			n.uncertain = true
		}
	}
	return n
}

func (n *nativeInputSize) blocks(raw []byte, depth int) bool {
	if len(raw) == 0 || raw[0] != '[' {
		return true
	}
	if depth > 8 {
		return false
	}
	d := jsontext.NewDecoder(bytes.NewBuffer(raw))
	if _, err := d.ReadToken(); err != nil {
		return false
	}
	for d.PeekKind() != ']' {
		block, err := d.ReadValue()
		if err != nil {
			return false
		}
		kind, content, ok := nativeBlockSummary(block)
		if !ok {
			return false
		}
		switch kind {
		case "image":
			n.images++
			n.imageBytes += len(block)
		case "document":
			n.documents++
			n.documentBytes += len(block)
		case "video":
			n.videos++
			n.videoBytes += len(block)
		case "tool_result":
			if !n.blocks(content, depth+1) {
				return false
			}
		}
	}
	return true
}

func nativeBlockSummary(block []byte) (string, []byte, bool) {
	d := jsontext.NewDecoder(bytes.NewBuffer(block))
	if t, err := d.ReadToken(); err != nil || t.Kind() != '{' {
		return "", nil, false
	}
	var kind string
	var content []byte
	for d.PeekKind() != '}' {
		k, err := d.ReadToken()
		if err != nil {
			return "", nil, false
		}
		switch k.String() {
		case "type":
			v, err := d.ReadToken()
			if err != nil || v.Kind() != '"' {
				return "", nil, false
			}
			kind = v.String()
		case "content":
			v, err := d.ReadValue()
			if err != nil {
				return "", nil, false
			}
			// Decoder values expire on the next read. Slice the original block.
			end := int(d.InputOffset())
			content = block[end-len(v) : end]
		default:
			if d.SkipValue() != nil {
				return "", nil, false
			}
		}
	}
	return kind, content, true
}

func (n nativeInputSize) attrs(r *messagesRequest, size int64) []any {
	doc := r.nativeDocument
	_, contextPolicy := doc["context_management"]
	return []any{"history_bytes", len(doc["messages"]), "system_bytes", len(doc["system"]), "tools_bytes", len(doc["tools"]),
		"message_count", len(r.Messages), "tool_count", len(r.Tools), "image_count", n.images, "image_bytes", n.imageBytes,
		"document_count", n.documents, "document_bytes", n.documentBytes, "video_count", n.videos, "video_bytes", n.videoBytes,
		"settings_bytes", size, "settings_oversized", size > maxCLISettingsBytes, "media_counts_complete", !n.uncertain,
		"context_management_provided", contextPolicy, "thinking_provided", len(r.Thinking) > 0, "safeguards_provided", len(r.Safeguards) > 0}
}
