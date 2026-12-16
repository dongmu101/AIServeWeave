package claudecode

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"time"
)

// callTool forwards a matched model call; it never executes submitted arguments.
// callTool 转发与模型事件匹配的工具调用，从不执行提交的参数。
func (s *messagesSession) callTool(ctx context.Context, name string, input json.RawMessage) (toolResult, error) {
	return s.callToolID(ctx, name, input, "")
}

func (s *messagesSession) toolInputHash(name string, input json.RawMessage) [32]byte {
	return canonical(normalizedToolInput(name, input, s.request.Tools))
}

// Cache normalized arguments once per pending call (protected by s.mu).
func (s *messagesSession) pendingHash(p *pendingTool) [32]byte {
	if p.inputHash == ([32]byte{}) {
		p.inputHash = s.toolInputHash(p.block.Name, p.block.Input)
	}
	return p.inputHash
}

// Match the CLI's per-call ID before the public ID rewrite. A JSON-RPC id or
// arrival order cannot identify parallel equal calls.
// 仅使用 CLI 提供的调用 ID 关联同名同参工具，绝不按到达顺序猜测。
func (s *messagesSession) callToolID(ctx context.Context, name string, input json.RawMessage, upstreamID string) (toolResult, error) {
	hash := s.toolInputHash(name, input)
	// MCP and CLI stdout are independent streams. A callback can race ahead
	// of its model event, even while we are publishing the previous round.
	// 只限制等待模型事件的时间，已匹配的工具仍按普通工具等待时限处理。
	var deadline <-chan time.Time
	for {
		s.mu.Lock()
		var candidate *pendingTool
		var id string
		wrongInput := false
		for key, p := range s.pending {
			if upstreamID != "" && upstreamID != p.upstreamID {
				continue
			}
			if p.block.Name != name || s.pendingHash(p) != hash {
				if upstreamID != "" {
					wrongInput = true
				}
				continue
			}
			if p.claimed || candidate != nil || (upstreamID == "" && p.ambiguous) {
				s.mu.Unlock()
				return toolResult{}, errCallRejected
			}
			candidate, id = p, key
		}
		if p := candidate; p != nil {
			p.claimed, p.claimedWithoutID = true, upstreamID == ""
			s.mu.Unlock()
			select {
			case result := <-p.result:
				s.mu.Lock()
				delete(s.pending, id)
				s.mu.Unlock()
				return result, nil
			case <-ctx.Done():
				s.mu.Lock()
				p.claimed, p.claimedWithoutID = false, false
				s.signalLocked()
				s.mu.Unlock()
				return toolResult{}, ctx.Err()
			case <-s.ctx.Done():
				return toolResult{}, errClosed
			}
		}
		if wrongInput {
			s.mu.Unlock()
			return toolResult{}, errCallRejected
		}
		changed := s.changed
		s.mu.Unlock()
		if deadline == nil {
			timer := time.NewTimer(10 * time.Second)
			defer timer.Stop()
			deadline = timer.C
		}
		select {
		case <-deadline:
			return toolResult{}, errCallRejected
		case <-changed:
		case <-ctx.Done():
			return toolResult{}, ctx.Err()
		case <-s.ctx.Done():
			return toolResult{}, errClosed
		}
	}
}

func bridgeMCPHandler(s *messagesSession, token, host string) http.Handler {
	aliases := s.request.toolAliases()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host || r.Header.Get("Origin") != "" {
			http.Error(w, "origin or host rejected", 403)
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "authentication required", 401)
			return
		}
		if r.URL.Path != "/mcp" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "POST required", 405)
			return
		}
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" {
			http.Error(w, "JSON required", 415)
			return
		}
		var req rpcRequest
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEventBytes))
		if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF || req.Version != "2.0" {
			http.Error(w, "invalid JSON-RPC request", 400)
			return
		}
		if len(req.ID) == 0 && req.Method == "notifications/initialized" {
			w.WriteHeader(202)
			return
		}
		if !validRPCID(req.ID) {
			http.Error(w, "invalid JSON-RPC request", 400)
			return
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		switch req.Method {
		case "initialize":
			reply["result"] = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "aisw-claude-bridge", "version": "0.2.0"}}
		case "ping":
			reply["result"] = map[string]any{}
		case "tools/list":
			tools := make([]any, len(s.request.Tools))
			for i, t := range s.request.Tools {
				tools[i] = map[string]any{"name": aliases.name(t.Name), "description": t.Description, "inputSchema": t.InputSchema}
			}
			reply["result"] = map[string]any{"tools": tools}
		case "tools/call":
			var params struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
				Meta      json.RawMessage `json:"_meta,omitempty"`
			}
			if decodeStrict(req.Params, &params) != nil {
				reply["error"] = rpcError(-32602, "invalid parameters")
				break
			}
			name := ""
			for _, t := range s.request.Tools {
				if params.Name == aliases.name(t.Name) {
					name = t.Name
				}
			}
			if name == "" {
				reply["error"] = rpcError(-32602, "unknown tool")
				break
			}
			var input map[string]json.RawMessage
			if json.Unmarshal(params.Arguments, &input) != nil || input == nil {
				reply["error"] = rpcError(-32602, "invalid arguments")
				break
			}
			var meta struct {
				ToolUseID *string `json:"claudecode/toolUseId"`
			}
			if len(params.Meta) > 0 && json.Unmarshal(params.Meta, &meta) != nil {
				reply["error"] = rpcError(-32602, "invalid metadata")
				break
			}
			var id string
			if meta.ToolUseID != nil {
				id = *meta.ToolUseID
				if id == "" || len(id) > 256 {
					reply["error"] = rpcError(-32602, "invalid tool ID")
					break
				}
			}
			result, err := s.callToolID(r.Context(), name, params.Arguments, id)
			if err != nil {
				reply["error"] = rpcError(-32602, "tool result unavailable")
				break
			}
			prepared, err := s.prepareBlocks(r.Context(), result.Content, true)
			if err != nil {
				_ = s.send(nil, err)
				s.cancel()
				reply["error"] = rpcError(-32603, "attachment processing failed")
				break
			}
			content := make([]any, 0, len(result.Content))
			for _, block := range prepared {
				if block.Type == "image" {
					content = append(content, map[string]string{"type": "image", "data": block.Source.Data, "mimeType": block.Source.MediaType})
				} else {
					content = append(content, map[string]string{"type": "text", "text": block.Text})
				}
			}
			reply["result"] = map[string]any{"content": content, "isError": result.IsError}
		default:
			reply["error"] = rpcError(-32601, "method not found")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply)
	})
}
