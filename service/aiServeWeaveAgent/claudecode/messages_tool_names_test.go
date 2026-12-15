package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"AIServeWeave/common/runtime"
)

const harnessTools = `[{"name":"read","input_schema":{"type":"object"}},{"name":"bash","input_schema":{"type":"object"}},{"name":"web_fetch","input_schema":{"type":"object"}},{"name":"mcp__fs__list","input_schema":{"type":"object"}},{"type":"web_search_20250305","name":"web_search"}]`

func nativeFixtureRequest(t *testing.T, raw string) messagesRequest {
	t.Helper()
	var req messagesRequest
	if err := decodeMessagesRequest(json.RawMessage(raw), true, &req); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return req
}

func TestNativeToolNamesAndMCPConfig(t *testing.T) {
	raw := `{"model":"m","max_tokens":10,"tool_choice":{"type":"tool","name":"read"},"messages":[` +
		`{"role":"user","content":"hi"},` +
		`{"role":"assistant","content":[{"type":"text","text":"<ok>"},{"type":"tool_use","id":"toolu_1","name":"read","input":{"p":"a"}},{"type":"tool_use","id":"toolu_2","name":"web_fetch","input":{}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":[{"type":"tool_reference","tool_name":"bash"}]},{"type":"tool_result","tool_use_id":"toolu_2","content":"done"}]}],"tools":` + harnessTools + `}`
	req := nativeFixtureRequest(t, raw)

	withoutTools := testMessagesRequest()
	withoutTools.Tools = nil
	for _, tc := range []struct {
		name       string
		request    messagesRequest
		wantBridge bool
	}{
		{"native", req, false},
		{"compatibility without tools", withoutTools, false},
		{"compatibility with tools", testMessagesRequest(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			b := newMessagesBridge(os.Args[0], "sonnet", nil, runtime.NewSystemClock())
			defer b.close()
			b.env = append(probeEnv(os.Environ()), "AISW_CLAUDE_INPUT_FIXTURE="+dir)
			session := &messagesSession{ctx: t.Context(), request: tc.request, events: make(chan bridgeEvent, 16)}
			if err := b.runProcess(session); err != nil {
				t.Fatal(err)
			}
			var config struct {
				Servers map[string]json.RawMessage `json:"mcpServers"`
			}
			data, err := os.ReadFile(filepath.Join(dir, "mcp"))
			if err != nil || json.Unmarshal(data, &config) != nil || config.Servers == nil {
				t.Fatalf("MCP config: %v %s", err, data)
			}
			if tc.wantBridge {
				if len(config.Servers) != 1 || config.Servers["aisw_bridge"] == nil {
					t.Fatal("missing tool bridge")
				}
			} else if len(config.Servers) != 0 {
				t.Fatal("unexpected local MCP server")
			}
			if !tc.request.isNative() {
				return
			}
			data, err = os.ReadFile(filepath.Join(dir, "settings"))
			var settings struct{ Env map[string]string }
			var extra map[string]json.RawMessage
			if err != nil || json.Unmarshal(data, &settings) != nil || json.Unmarshal([]byte(settings.Env["CLAUDE_CODE_EXTRA_BODY"]), &extra) != nil {
				t.Fatal("invalid CLI settings")
			}
			for _, field := range []string{"tools", "tool_choice", "messages"} {
				if canonical(extra[field]) != canonical(req.nativeDocument[field]) {
					t.Fatalf("rewrote %s: %s", field, extra[field])
				}
			}
		})
	}
}

func captureInputFixture(dir string) {
	for flag, name := range map[string]string{"--settings": "settings", "--mcp-config": "mcp"} {
		i := slices.Index(os.Args, flag)
		if i < 0 || i+1 >= len(os.Args) {
			os.Exit(3)
		}
		value := os.Args[i+1]
		data := []byte(value)
		if !json.Valid(data) {
			var err error
			data, err = os.ReadFile(value)
			if err != nil {
				os.Exit(3)
			}
		}
		if os.WriteFile(filepath.Join(dir, name), data, 0600) != nil {
			os.Exit(3)
		}
	}
	fixtureRound(os.Stdout, "", "answer")
	fmt.Println(`{"type":"result","subtype":"success"}`)
}

func TestNativeToolUsePreservesCallerName(t *testing.T) {
	for _, upstream := range []string{"read", "bash", "web_fetch", "mcp__fs__list"} {
		t.Run(upstream, func(t *testing.T) {
			req := nativeFixtureRequest(t, `{"model":"m","max_tokens":10,"system":"harness","messages":[{"role":"user","content":"hi"}],"tools":`+harnessTools+`}`)
			var input bytes.Buffer
			emitFixture(&input, map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_fixture", "type": "message", "role": "assistant", "model": "fixture", "content": []any{}, "usage": map[string]int{"input_tokens": 3, "output_tokens": 0}}})
			emitFixture(&input, map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "tool_use", "id": "toolu_up", "name": upstream, "input": map[string]any{}, "caller": map[string]string{"type": "direct"}}})
			emitFixture(&input, map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]string{"type": "input_json_delta", "partial_json": `{"p":"a"}`}})
			emitFixture(&input, map[string]any{"type": "content_block_stop", "index": 0})
			emitFixture(&input, map[string]any{"type": "message_delta", "delta": map[string]string{"stop_reason": "tool_use"}, "usage": map[string]int{"output_tokens": 7}})
			emitFixture(&input, map[string]string{"type": "message_stop"})
			s := &messagesSession{ctx: context.Background(), request: req, events: make(chan bridgeEvent, 16)}
			if _, err := bridgeEvents(&input, s); err != nil && !errors.Is(err, errTerminalStop) {
				t.Fatalf("bridgeEvents: %v", err)
			}
			close(s.events)
			for event := range s.events {
				var start struct {
					Type  string                     `json:"type"`
					Block map[string]json.RawMessage `json:"content_block"`
				}
				if json.Unmarshal(event.data, &start) != nil || start.Type != "content_block_start" {
					continue
				}
				var name string
				_ = json.Unmarshal(start.Block["name"], &name)
				if name != upstream || string(start.Block["id"]) != `"toolu_up"` || len(start.Block["caller"]) == 0 {
					t.Fatalf("content_block = %v", start.Block)
				}
				return
			}
			t.Fatal("no content_block_start sent")
		})
	}
}
