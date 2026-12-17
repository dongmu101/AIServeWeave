package claudecode

import (
	"bytes"
	"encoding/json"
	"slices"
)

type rpcRequest struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

// mcpVersions lists the Streamable HTTP protocol revisions the bridge serves,
// newest first. The bridge only uses tools/list and tools/call with text and
// image content, which every listed revision defines identically.
// mcpVersions 列出桥接支持的 Streamable HTTP 协议版本，新版本在前。桥接只使用
// tools/list 与 tools/call 的文本、图片内容，各版本定义一致。
var mcpVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26"}

// negotiateMCPVersion echoes a supported requested version and otherwise
// offers the newest one, as the MCP lifecycle specification requires.
// negotiateMCPVersion 按 MCP 生命周期规范协商版本：支持请求的版本时原样返回，否则返回最新版本。
func negotiateMCPVersion(requested string) string {
	if slices.Contains(mcpVersions, requested) {
		return requested
	}
	return mcpVersions[0]
}

func rpcError(code int, message string) map[string]any {
	return map[string]any{"code": code, "message": message}
}

func validRPCID(raw json.RawMessage) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var id any
	if dec.Decode(&id) != nil {
		return false
	}
	switch v := id.(type) {
	case string:
		return len(v) <= 128
	case json.Number:
		_, err := v.Int64()
		return err == nil
	default:
		return false
	}
}
