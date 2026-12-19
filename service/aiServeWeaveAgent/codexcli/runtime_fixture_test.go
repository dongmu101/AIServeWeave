//go:build darwin || linux || windows

package codexcli

import (
	"encoding/json"
	"os"
)

func runtimeFixture() {
	failure := os.Getenv("AISW_CODEX_READ_FAILURE")
	if failure != "" {
		_, _ = os.Stderr.WriteString("PRIVATE_MARKER\n")
	}
	if os.Getenv("AISW_CODEX_STDERR_FIXTURE") == "1" {
		_, _ = os.Stderr.WriteString("Error: Not logged in. Run codex login PRIVATE_MARKER\n")
		os.Exit(1)
	}
	dec, enc := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	send := func(v any) {
		if enc.Encode(v) != nil {
			os.Exit(2)
		}
	}
	model := "fixture-model"
	var items []struct {
		Type   string `json:"type"`
		Output string `json:"output"`
	}
	for {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if dec.Decode(&msg) != nil {
			return
		}
		switch msg.Method {
		case "initialize":
			switch failure {
			case "exit":
				os.Exit(7)
			case "malformed":
				_, _ = os.Stdout.WriteString("PRIVATE_MARKER\n")
				return
			}
			send(map[string]any{"id": msg.ID, "result": map[string]any{}})
		case "initialized":
			continue
		case "account/read":
			if failure == "rpc" {
				send(map[string]any{"id": msg.ID, "error": map[string]any{"code": -32603, "message": "PRIVATE_MARKER"}})
				continue
			}
			send(map[string]any{"id": msg.ID, "result": map[string]any{"account": map[string]string{"type": "chatgpt"}}})
		case "model/list":
			if os.Getenv("AISW_CODEX_CATALOG_FAILS") == "1" {
				send(map[string]any{"id": msg.ID, "error": map[string]any{"code": -32603, "message": "catalog unavailable"}})
				continue
			}
			send(map[string]any{"id": msg.ID, "result": map[string]any{"data": []any{map[string]string{"model": "fixture-model"}}, "nextCursor": nil}})
		case "config/read":
			send(map[string]any{"id": msg.ID, "result": map[string]any{"config": map[string]any{}}})
		case "thread/start":
			var params struct {
				Model string `json:"model"`
			}
			_ = json.Unmarshal(msg.Params, &params)
			if params.Model != "" {
				model = params.Model
			}
			send(map[string]any{"id": msg.ID, "result": map[string]any{"thread": map[string]string{"id": "thread1"}, "model": model, "instructionSources": []string{}}})
		case "thread/inject_items":
			var params struct {
				Items json.RawMessage `json:"items"`
			}
			_ = json.Unmarshal(msg.Params, &params)
			_ = json.Unmarshal(params.Items, &items)
			send(map[string]any{"id": msg.ID, "result": map[string]any{}})
		case "turn/start":
			send(map[string]any{"id": msg.ID, "result": map[string]any{"turn": map[string]string{"id": "turn1"}}})
			result := "Hello world"
			for _, item := range items {
				if item.Type == "function_call_output" {
					result = item.Output
				}
			}
			for model == "tool-model" && (result == "Hello world" || result == "request next tool") {
				send(map[string]any{"id": "request1", "method": "item/tool/call", "params": map[string]any{"threadId": "thread1", "turnId": "turn1", "callId": "call1", "tool": "echo", "arguments": map[string]any{}}})
				var reply struct {
					ID     string
					Result struct {
						Success      bool
						ContentItems []struct{ Text string }
					}
				}
				if dec.Decode(&reply) != nil || reply.ID != "request1" || !reply.Result.Success || len(reply.Result.ContentItems) != 1 {
					return
				}
				result = reply.Result.ContentItems[0].Text
			}
			for _, text := range []string{result[:len(result)/2], result[len(result)/2:]} {
				send(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"threadId": "thread1", "turnId": "turn1", "itemId": "message1", "delta": text}})
			}
			send(map[string]any{"method": "thread/tokenUsage/updated", "params": map[string]any{"threadId": "thread1", "turnId": "turn1", "tokenUsage": map[string]any{"last": map[string]int{"inputTokens": 5, "cachedInputTokens": 2, "outputTokens": 3, "totalTokens": 8}}}})
			send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "thread1", "turn": map[string]string{"id": "turn1", "status": "completed"}}})
		default:
			send(map[string]any{"id": msg.ID, "result": map[string]any{}})
		}
	}
}
