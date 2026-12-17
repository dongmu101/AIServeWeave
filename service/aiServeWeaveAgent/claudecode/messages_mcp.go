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
	// MCP and CLI stdout are independent streams, and stdout is read at the
	// pace the client accepts the published events. A callback can therefore
	// race ahead of its model event by any amount of time. Only time the
	// reader spends caught up, blocked on CLI output with every written line
	// handled, counts towards callbackGrace; time it waits on a slow client
	// does not. A callback still unmatched after that much caught-up time
	// matches nothing the CLI wrote and is rejected.
	// MCP 与 CLI stdout 是两条独立的流，stdout 按客户端接收公开事件的速度读取，回调可能
	// 比模型事件早到任意时长。只有 stdout 读取已追上（阻塞等待 CLI 输出、已写出的行都已处理）的
	// 时间才计入 callbackGrace，等待慢客户端的时间不计。追上后仍等满该时长未匹配，说明 CLI
	// 写出的内容里没有对应调用，此时拒绝。
	arrived := time.Now()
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
		wait := callbackPoll
		if idle := s.readIdleSince; !idle.IsZero() {
			if idle.Before(arrived) {
				idle = arrived
			}
			wait = callbackGrace - time.Since(idle)
			if wait <= 0 {
				s.mu.Unlock()
				return toolResult{}, errCallRejected
			}
		}
		changed := s.changed
		s.mu.Unlock()
		timer := time.NewTimer(min(wait, callbackPoll))
		select {
		case <-changed:
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return toolResult{}, ctx.Err()
		case <-s.ctx.Done():
			timer.Stop()
			return toolResult{}, errClosed
		}
		timer.Stop()
	}
}

// callbackGrace is how long an unmatched MCP callback waits once the stdout
// reader has caught up (see callToolID); callbackPoll is how often it checks
// whether the reader has. Variables so tests can shorten them.
// callbackGrace 是 stdout 读取追上后未匹配的 MCP 回调还要等待的时长（见 callToolID）；
// callbackPoll 是检查读取是否已追上的间隔。定义为变量，便于测试缩短。
var (
	callbackGrace = 10 * time.Second
	callbackPoll  = time.Second
)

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
			var params struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(req.Params, &params)
			reply["result"] = map[string]any{"protocolVersion": negotiateMCPVersion(params.ProtocolVersion), "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "aisw-claude-bridge", "version": "0.2.0"}}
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
			// Admission already converted result attachments (prepareResults),
			// so this is a no-op backstop that never lets an unconverted block
			// pass as empty text.
			// 准入时已转换结果中的附件（prepareResults），此处只是兜底：未转换的块绝不会被当作空文本放行。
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
