package claudecode

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"AIServeWeave/common/runtime"
)

// hiddenToolSSE writes one upstream message: optional text, then tool calls, ending
// with tool_use when there are calls and end_turn otherwise.
func hiddenToolSSE(w http.ResponseWriter, input, output int, text string, tools ...[2]string) {
	w.Header().Set("Content-Type", "text/event-stream")
	emit := func(v map[string]any) {
		data, _ := json.Marshal(v)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", v["type"], data)
	}
	emit(map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_c", "type": "message", "role": "assistant", "model": "claude-sonnet-4-6", "content": []any{}, "usage": map[string]int{"input_tokens": input, "output_tokens": 0}}})
	i := 0
	if text != "" {
		emit(map[string]any{"type": "content_block_start", "index": i, "content_block": map[string]any{"type": "text", "text": ""}})
		emit(map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{"type": "text_delta", "text": text}})
		emit(map[string]any{"type": "content_block_stop", "index": i})
		i++
	}
	for _, tool := range tools {
		emit(map[string]any{"type": "content_block_start", "index": i, "content_block": map[string]any{"type": "tool_use", "id": tool[0], "name": tool[1], "input": map[string]any{}}})
		emit(map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{"type": "input_json_delta", "partial_json": `{"path":"x.txt"}`}})
		emit(map[string]any{"type": "content_block_stop", "index": i})
		i++
	}
	stop := "end_turn"
	if len(tools) > 0 {
		stop = "tool_use"
	}
	emit(map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stop}, "usage": map[string]int{"output_tokens": output}})
	emit(map[string]any{"type": "message_stop"})
}

// lastToolResults returns the tool_result blocks of the request's last message.
func lastToolResults(t *testing.T, r *http.Request) []messageBlock {
	var doc struct{ Messages []bridgeMessage }
	if json.NewDecoder(r.Body).Decode(&doc) != nil || len(doc.Messages) == 0 {
		t.Error("invalid upstream request")
		return nil
	}
	var blocks, out []messageBlock
	_ = json.Unmarshal(doc.Messages[len(doc.Messages)-1].Content, &blocks)
	for _, b := range blocks {
		if b.Type == "tool_result" {
			out = append(out, b)
		}
	}
	return out
}

// TestBridgeHiddenToolCLIContract checks, with the installed CLI and a loopback
// upstream, that a bridge call to an undeclared tool is answered by the CLI and
// never reaches the client, while declared calls in the same message still do.
// TestBridgeHiddenToolCLIContract 用已安装 CLI 与回环上游验证：桥接回合调用未声明工具时由
// CLI 以错误结果答复且不转发给客户端，同一消息中已声明的调用仍正常交给客户端。
func TestBridgeHiddenToolCLIContract(t *testing.T) {
	program := installedContractCLI(t)
	const model = "claude-sonnet-4-6"
	for _, ghost := range []string{"mcp__aisw_bridge__Ghost", "Bash"} {
		t.Run("only_hidden_"+ghost, func(t *testing.T) {
			var mu sync.Mutex
			calls := 0
			var seen []messageBlock
			b := newMessagesBridge(program, model, map[string]principal{"first": {"tenant", "key"}}, runtime.NewSystemClock())
			defer b.close()
			b.env = nativeFixtureEnvironment(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasSuffix(r.URL.Path, "/messages") {
					io.WriteString(w, "{}")
					return
				}
				mu.Lock()
				calls++
				n := calls
				mu.Unlock()
				switch n {
				case 1:
					hiddenToolSSE(w, 11, 4, "thinking aloud", [2]string{"toolu_G", ghost})
				case 2:
					seen = lastToolResults(t, r)
					hiddenToolSSE(w, 13, 6, "recovered")
				default:
					t.Error("unexpected upstream request")
					w.WriteHeader(400)
				}
			}))
			req := testMessagesRequest()
			req.Model = model
			resp := sendMessages(b, req, "first")
			t.Logf("HTTP %d body=%s", resp.Code, resp.Body)
			t.Logf("CLI's answer to the hidden call: %+v", seen)
			var msg struct {
				Content    []messageBlock
				StopReason string `json:"stop_reason"`
				Usage      map[string]any
			}
			if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &msg) != nil {
				t.Fatalf("HTTP %d", resp.Code)
			}
			if strings.Contains(resp.Body.String(), ghost) || strings.Contains(resp.Body.String(), "toolu_G") {
				t.Fatal("hidden call reached the client")
			}
			if calls != 2 || len(seen) != 1 || seen[0].ToolUseID != "toolu_G" || !seen[0].IsError {
				t.Fatalf("CLI did not answer the hidden call with an error and sample again: calls=%d results=%+v", calls, seen)
			}
			if len(msg.Content) != 2 || msg.Content[0].Text != "thinking aloud" || msg.Content[1].Text != "recovered" || msg.StopReason != "end_turn" {
				t.Fatalf("client message=%s", resp.Body)
			}
			if msg.Usage["input_tokens"] != float64(24) || msg.Usage["output_tokens"] != float64(10) {
				t.Fatalf("usage=%v", msg.Usage)
			}
		})
	}

	t.Run("hidden_and_declared", func(t *testing.T) {
		var mu sync.Mutex
		calls := 0
		var seen []messageBlock
		b := newMessagesBridge(program, model, map[string]principal{"first": {"tenant", "key"}}, runtime.NewSystemClock())
		defer b.close()
		b.env = nativeFixtureEnvironment(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasSuffix(r.URL.Path, "/messages") {
				io.WriteString(w, "{}")
				return
			}
			mu.Lock()
			calls++
			n := calls
			mu.Unlock()
			switch n {
			case 1:
				hiddenToolSSE(w, 11, 4, "", [2]string{"toolu_G", "mcp__aisw_bridge__Ghost"}, [2]string{"toolu_R", "mcp__aisw_bridge__Read"})
			case 2:
				seen = lastToolResults(t, r)
				hiddenToolSSE(w, 13, 6, "both answered")
			default:
				t.Error("unexpected upstream request")
				w.WriteHeader(400)
			}
		}))
		req := testMessagesRequest()
		req.Model = model
		first := sendMessages(b, req, "first")
		t.Logf("first HTTP %d body=%s", first.Code, first.Body)
		var msg struct {
			Content    []messageBlock
			StopReason string `json:"stop_reason"`
		}
		if first.Code != 200 || json.Unmarshal(first.Body.Bytes(), &msg) != nil || len(msg.Content) != 1 || msg.Content[0].Name != "read_file" || msg.StopReason != "tool_use" {
			t.Fatalf("expected only the declared call, got HTTP %d %s", first.Code, first.Body)
		}
		req.Messages = append(req.Messages,
			bridgeMessage{Role: "assistant", Content: mustMarshal(msg.Content)},
			bridgeMessage{Role: "user", Content: mustMarshal([]messageBlock{{Type: "tool_result", ToolUseID: msg.Content[0].ID, Content: mustMarshal("file body")}})})
		second := sendMessages(b, req, "first")
		t.Logf("second HTTP %d body=%s", second.Code, second.Body)
		t.Logf("upstream saw results: %+v", seen)
		if second.Code != 200 || !strings.Contains(second.Body.String(), "both answered") || calls != 2 {
			t.Fatalf("continuation failed: HTTP %d calls=%d", second.Code, calls)
		}
		ghostErr, readOK := false, false
		for _, r := range seen {
			ghostErr = ghostErr || (r.ToolUseID == "toolu_G" && r.IsError)
			readOK = readOK || (r.ToolUseID == "toolu_R" && !r.IsError && strings.Contains(string(r.Content), "file body"))
		}
		if !ghostErr || !readOK {
			t.Fatalf("results=%+v", seen)
		}
	})
}
