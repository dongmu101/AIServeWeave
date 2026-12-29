package claudecode

import (
	"AIServeWeave/service/aiServeWeaveAgent/attachments"
	"encoding/base64"
	"encoding/json"
	"io"
	"strings"
)

// imageSource carries inline image bytes, never a URL for the Agent to fetch.
// imageSource 只承载内联图片字节，不接受需要 Agent 抓取的 URL。
type imageSource = attachments.Source

func validateImage(block messageBlock) error {
	source := block.Source
	if source == nil || source.Type != "base64" || source.Data == "" {
		return errMessages
	}
	switch source.MediaType {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
	default:
		return errMessages
	}
	// Decode without another image-sized allocation. The enclosing Messages
	// body already bounds the encoded bytes to maxRequestBytes.
	// 流式校验编码，避免再分配整张图片；编码字节已受 Messages 请求大小约束。
	n, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding.Strict(), strings.NewReader(source.Data)))
	if err != nil || n == 0 {
		return errMessages
	}
	return nil
}

// inputBlocks validates text and inline media before CLI/MCP preparation.
// inputBlocks 在 CLI/MCP 内容转换前校验文本、图片、文档和视频。
func inputBlocks(raw json.RawMessage) ([]messageBlock, error) {
	if len(raw) == 0 {
		return []messageBlock{{Type: "text"}}, nil
	}
	list, err := blocks(raw)
	if err != nil {
		return nil, err
	}
	for _, block := range list {
		switch block.Type {
		case "text":
			if block.Source != nil {
				return nil, errMessages
			}
		case "image":
			if err := validateImage(block); err != nil {
				return nil, err
			}
		case "document", "video":
			if err := attachments.ValidateShape(attachmentPart(block)); err != nil {
				return nil, errMessages
			}
		default:
			return nil, errMessages
		}
	}
	return list, nil
}
