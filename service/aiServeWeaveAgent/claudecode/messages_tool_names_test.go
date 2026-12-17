package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"AIServeWeave/common/runtime"
)

const harnessTools = `[{"name":"read","input_schema":{"type":"object"}},{"name":"bash","input_schema":{"type":"object"}},{"name":"web_fetch","input_schema":{"type":"object"}},{"name":"get_weather","input_schema":{"type":"object"}},{"name":"mcp__fs__list","input_schema":{"type":"object"}},{"type":"web_search_20250305","name":"web_search"}]`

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
			session := &messagesSession{ctx: t.Context(), request: tc.request, events: make(chan bridgeEvent, 16), changed: make(chan struct{})}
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
				want := strings.NewReplacer(`"read"`, `"Read"`, `"bash"`, `"Bash"`, `"web_fetch"`, `"WebFetch"`).Replace(string(req.nativeDocument[field]))
				if canonical(extra[field]) != canonical(json.RawMessage(want)) {
					t.Fatalf("%s: %s want %s", field, extra[field], want)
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
	for upstream, caller := range map[string]string{
		"Read": "read", "Bash": "bash", "WebFetch": "web_fetch",
		"webfetch": "web_fetch", "ReAD": "read", "mcp__fs__list": "mcp__fs__list",
		"get_weather": "get_weather", "GET_WEATHER": "GET_WEATHER", "WEB_SEARCH": "WEB_SEARCH",
	} {
		t.Run(upstream, func(t *testing.T) {
			req := nativeFixtureRequest(t, `{"model":"m","max_tokens":10,"system":"harness","messages":[{"role":"user","content":"hi"}],"tools":`+harnessTools+`}`)
			var input bytes.Buffer
			emitFixture(&input, map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_fixture", "type": "message", "role": "assistant", "model": "fixture", "content": []any{}, "usage": map[string]int{"input_tokens": 3, "output_tokens": 0}}})
			emitFixture(&input, map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "tool_use", "id": "toolu_up", "name": upstream, "input": map[string]any{}, "caller": map[string]string{"type": "direct"}}})
			emitFixture(&input, map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]string{"type": "input_json_delta", "partial_json": `{"p":"a"}`}})
			emitFixture(&input, map[string]any{"type": "content_block_stop", "index": 0})
			emitFixture(&input, map[string]any{"type": "message_delta", "delta": map[string]string{"stop_reason": "tool_use"}, "usage": map[string]int{"output_tokens": 7}})
			emitFixture(&input, map[string]string{"type": "message_stop"})
			s := &messagesSession{ctx: context.Background(), request: req, events: make(chan bridgeEvent, 16), changed: make(chan struct{})}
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
				if name != caller || string(start.Block["id"]) != `"toolu_up"` || len(start.Block["caller"]) == 0 {
					t.Fatalf("content_block = %v", start.Block)
				}
				return
			}
			t.Fatal("no content_block_start sent")
		})
	}
}

func TestMCPNamesIndependentOfOrder(t *testing.T) {
	req := testMessagesRequest()
	req.Tools = append(req.Tools, bridgeTool{Name: "get_weather", InputSchema: json.RawMessage(`{"type":"object"}`)})
	for range 2 {
		s := &messagesSession{request: req}
		request := httptest.NewRequest("POST", "http://localhost/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		request.Header.Set("Authorization", "Bearer token")
		request.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		bridgeMCPHandler(s, "token", "localhost").ServeHTTP(rec, request)
		var reply struct {
			Result struct{ Tools []struct{ Name string } }
		}
		if json.Unmarshal(rec.Body.Bytes(), &reply) != nil || len(reply.Result.Tools) != 2 {
			t.Fatal(rec.Body.String())
		}
		for i, tool := range req.Tools {
			want := map[string]string{"read_file": "Read", "get_weather": "get_weather"}[tool.Name]
			if reply.Result.Tools[i].Name != want {
				t.Fatalf("unstable registration: %s", rec.Body.String())
			}
		}
		slices.Reverse(req.Tools)
	}
}

func TestClientToolAliases(t *testing.T) {
	req := messagesRequest{Tools: []bridgeTool{
		{Name: "subagent"}, {Name: "subagent_fork"}, {Name: "pwsh"}, {Name: "grep_search"}, {Name: "file_search"},
		{Name: "fetch_webpage"}, {Name: "manage_todo_list"},
		{Name: "run_in_terminal"}, {Name: "apply_patch"}, {Name: "create_file"}, {Name: "list_dir"}, {Name: "find"},
	}}
	want := toolAliases{
		"subagent": "Agent",
		"pwsh":     "PowerShell", "grep_search": "Grep", "file_search": "Glob",
		"fetch_webpage": "WebFetch", "manage_todo_list": "TodoWrite",
	}
	got := req.toolAliases()
	if !maps.Equal(got, want) {
		t.Fatalf("aliases=%v want %v", got, want)
	}
	reverse := got.reverse()
	for client, official := range want {
		if restored := reverse.name(official); restored != client {
			t.Errorf("restored %s as %s, want %s", official, restored, client)
		}
	}
}

func TestToolNameConflictsAndProtocolTools(t *testing.T) {
	req := messagesRequest{Tools: []bridgeTool{
		{Name: "read_file"}, {Name: "Read"}, {Name: "edit"}, {Name: "edit_file"},
		{Name: "wRiTe_FiLe"}, {Name: "get_weather"}, {Name: "ask_user_question"},
		{Name: "web_search", Type: "web_search_20250305"}, {Name: "mcp__fs__list"}, {Name: "bash", Type: "bash_20250124"},
		{Name: "run_shell"}, {Name: "web_fetch", Type: "custom"},
		{Name: "grep_search"}, {Name: "grep"}, {Name: "file_search"}, {Name: "Glob"},
		{Name: "subagent"}, {Name: "Agent"},
	}}
	for range 2 {
		got := req.toolAliases()
		want := toolAliases{"wRiTe_FiLe": "Write", "ask_user_question": "AskUserQuestion", "web_fetch": "WebFetch"}
		if !maps.Equal(got, want) {
			t.Fatalf("aliases=%v want %v", got, want)
		}
		for _, tool := range req.Tools {
			if restored := got.reverse().name(got.name(tool.Name)); restored != tool.Name {
				t.Fatalf("restored=%s want %s", restored, tool.Name)
			}
		}
		slices.Reverse(req.Tools)
	}
	req.Safeguards = guardedRequest().Safeguards
	if len(req.toolAliases()) != 0 {
		t.Fatal("changed guarded document")
	}
}

func TestNativeContextToolExclusions(t *testing.T) {
	req := messagesRequest{native: true, Tools: []bridgeTool{
		{Name: "read_file"}, {Name: "fetch_webpage", Type: "custom"},
		{Name: "edit"}, {Name: "edit_file"}, {Name: "web_search", Type: "web_search_20250305"},
	}}
	const edits = `{"other":"read_file","edits":[
		{"type":"clear_thinking_20251015","keep":"all"},
		{"type":"clear_tool_uses_20250919","keep":{"type":"tool_uses","value":2},
		 "exclude_tools":%s},
		{"type":"future_edit","exclude_tools":["read_file"]}
	]}`
	raw := json.RawMessage(fmt.Sprintf(edits, `["read_file","fetch_webpage","edit","edit_file","web_search","bash","read_file"]`))
	want := json.RawMessage(fmt.Sprintf(edits, `["Read","WebFetch","edit","edit_file","web_search","bash","Read"]`))
	extra := map[string]any{"context_management": raw}
	req.toolAliases().native(extra)
	if got := extra["context_management"]; canonical(got) != canonical(want) {
		t.Fatalf("unexpected context edits: %s", mustMarshal(got))
	}

	req.Safeguards = guardedRequest().Safeguards
	extra["context_management"] = raw
	req.toolAliases().native(extra)
	if canonical(extra["context_management"]) != canonical(raw) {
		t.Fatal("changed guarded context edits")
	}
}

func TestNativeCallerNamesScope(t *testing.T) {
	req := messagesRequest{native: true, Tools: []bridgeTool{
		{Name: "fetch_webpage"}, {Name: "Read"}, {Name: "grep_search"}, {Name: "Grep"},
		{Name: "file_search"}, {Name: "glob"}, {Name: "web_search", Type: "web_search_20250305"},
		{Name: "EndConversation"}, {Name: "mcp__fs__list"}, {Name: "ping"},
	}}
	for range 2 {
		lookup := req.nativeCallerNames(req.toolAliases())
		for upstream, want := range map[string]string{
			"WebFetch": "fetch_webpage", "WEBFETCH": "fetch_webpage", "read": "Read",
			"GREP": "GREP", "glob": "glob", "GLOB": "GLOB", "WEBSEARCH": "WEBSEARCH",
			"endconversation": "endconversation", "mcp__fs__LIST": "mcp__fs__LIST", "PING": "PING",
		} {
			if got := lookup(upstream); got != want {
				t.Errorf("%s restored as %s, want %s", upstream, got, want)
			}
		}
		slices.Reverse(req.Tools)
	}
	req.native = false
	if req.nativeCallerNames(req.toolAliases()) != nil {
		t.Fatal("loosened MCP matching")
	}
	req.Safeguards = guardedRequest().Safeguards
	if req.nativeCallerNames(req.toolAliases()) != nil {
		t.Fatal("changed guarded response names")
	}
}

func TestToolReferencesRoundTrip(t *testing.T) {
	a := toolAliases{"read_file": "Read"}
	raw := json.RawMessage(`[
 {"type":"tool_use","name":"read_file","id":"read_file","input":{"name":"read_file"}},
 {"type":"text","text":"read_file"},
 {"type":"tool_addition","tool":{"type":"tool_definition","definition":{"name":"read_file","description":"read_file"}}},
 {"type":"tool_removal","tool":{"type":"tool_reference","name":"read_file"}},
 {"type":"tool_search_tool_result","content":{"tool_references":[{"type":"tool_reference","tool_name":"read_file"}]}}
 ]`)
	mapped, ok := a.content(raw)
	if !ok || bytes.Count(mapped, []byte(`"Read"`)) != 4 || bytes.Count(mapped, []byte(`"read_file"`)) != 4 {
		t.Fatalf("bad mapping: %s", mapped)
	}
	if back, ok := a.reverse().content(mapped); !ok || canonical(back) != canonical(raw) {
		t.Fatalf("lost field: %s", back)
	}
	event := json.RawMessage(`{"type":"content_block_start","future":1,"content_block":{"type":"tool_search_tool_result","content":{"tool_references":[{"type":"tool_reference","tool_name":"rEAd"}]}}}`)
	req := messagesRequest{native: true, Tools: []bridgeTool{{Name: "read_file"}}}
	if got := req.nativeCallerNames(a).event(event); !bytes.Contains(got, []byte(`"tool_name":"read_file"`)) || !bytes.Contains(got, []byte(`"future":1`)) {
		t.Fatalf("search result: %s", got)
	}
}

func TestBridgeToolNameCannotExpandPermissions(t *testing.T) {
	for _, name := range []string{"foo,Bash", "foo bar", "*", "foo(*)", "foo\nRead", "foo:bar"} {
		req := testMessagesRequest()
		req.Tools[0].Name = name
		if req.validate(req.Model) == nil {
			t.Fatalf("accepted rule syntax: %q", name)
		}
	}
}
