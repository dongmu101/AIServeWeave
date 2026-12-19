//go:build darwin || linux || windows

package codexcli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"AIServeWeave/common/runtime"
)

func codeModeRequest() runtime.ChatRequest {
	req := chatRequest()
	req.Tools[0].Function = runtime.FunctionDefinition{
		Name:        "functions__exec",
		Description: "Run JavaScript code\ndeclare const tools: { exec_command(args: {\n cmd: string;\n}): Promise<{}>; };\ndeclare const tools: { write_stdin(args: {\n session_id: number;\n}): Promise<{}>; };",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"input":{"type":"string"}},"required":["input"],"additionalProperties":false}`),
	}
	return req
}

func TestClientWorkspaceTools(t *testing.T) {
	req := codeModeRequest()
	req.Messages = []runtime.ChatMessage{{Role: "system", Content: "client policy"}, {Role: "developer", Content: "client guidance"}, {Role: "user", Content: "read file"}}
	req.Tools = append(req.Tools, runtime.Tool{Type: "function", Function: runtime.FunctionDefinition{Name: "mcp__cua_repl__js"}})
	in, err := prepareChat(req)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"developer", "developer", "user"} {
		if role := in.items[i].(map[string]any)["role"]; role != want {
			t.Errorf("item %d role=%v want %s", i, role, want)
		}
	}
	for _, name := range []string{"functions__exec", "client_exec_command", "client_write_stdin", "c_mcp__cua_repl__js"} {
		if !in.allowed[name] {
			t.Errorf("missing %s", name)
		}
	}
	for _, tc := range []struct{ name, args string }{
		{"exec_command", `{"cmd":"echo \"hello\"; echo $(pwd)\n` + "`test`" + ` ${x}","workdir":"a b"}`},
		{"write_stdin", `{"session_id":23,"chars":""}`},
	} {
		data := bytes.Replace(protocolFixture("tool"), []byte(`"tool":"echo"`), []byte(`"tool":"client_`+tc.name+`"`), 1)
		data = bytes.Replace(data, []byte(`"arguments":{}`), []byte(`"arguments":`+tc.args), 1)
		var sent bytes.Buffer
		p := &protocol{scanner: bufio.NewScanner(bytes.NewReader(data)), output: &sent}
		var call runtime.ToolCallDelta
		err := runChat(p, "/tmp/isolated", req, in, nil, func(e runtime.ChatEvent) error {
			if len(e.Delta.ToolCalls) > 0 {
				call = e.Delta.ToolCalls[0]
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		var input struct{ Input string }
		if call.ID != "call1" || call.Function.Name != "functions__exec" || json.Unmarshal([]byte(call.Function.Arguments), &input) != nil {
			t.Fatalf("callback %+v", call)
		}
		quoted, _ := json.Marshal(tc.args)
		if input.Input != "text(await tools."+tc.name+"(JSON.parse("+string(quoted)+")))" {
			t.Fatalf("unexpected client call %q", input.Input)
		}
		if !strings.Contains(sent.String(), "prefer the caller's file and terminal tools") || !strings.Contains(sent.String(), "Computer Use") {
			t.Fatal("missing selection guidance")
		}
	}
}

func TestClientTerminalBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*runtime.ChatRequest)
	}{
		{"none", func(r *runtime.ChatRequest) { r.ToolChoice = "none" }},
		{"example only", func(r *runtime.ChatRequest) { r.Tools[0].Function.Description = "await tools.exec_command(...)" }},
		{"different schema", func(r *runtime.ChatRequest) { r.Tools[0].Function.Parameters = json.RawMessage(`{"type":"object"}`) }},
		{"different tool", func(r *runtime.ChatRequest) { r.Tools[0].Function.Name = "other" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := codeModeRequest()
			tc.change(&req)
			in, err := prepareChat(req)
			if err != nil || in.allowed["client_exec_command"] || in.allowed["client_write_stdin"] {
				t.Fatalf("allowed=%v err=%v", in.allowed, err)
			}
		})
	}
	req := codeModeRequest()
	req.Tools = append(req.Tools, runtime.Tool{Type: "function", Function: runtime.FunctionDefinition{Name: "exec_command"}})
	req.Messages = append(req.Messages, runtime.ChatMessage{Role: "assistant", ToolCalls: []runtime.ToolCall{{ID: "cmd", Type: "function", Function: runtime.FunctionCall{Name: "exec_command", Arguments: "{}"}}}}, runtime.ChatMessage{Role: "tool", ToolCallID: "cmd", Content: "ok"})
	in, err := prepareChat(req)
	if err != nil || !in.allowed["client_exec_command"] || in.clientName("client_exec_command") != "exec_command" || in.items[1].(map[string]any)["name"] != "client_exec_command" {
		t.Fatalf("native command mapping: %v %v", in.original, err)
	}
	args := json.RawMessage(`{"cmd":"pwd"}`)
	if call := in.clientCall("client_exec_command", args); call.Name != "exec_command" || call.Arguments != string(args) {
		t.Fatalf("native command was wrapped: %+v", call)
	}
}

func TestClientTerminalPreservesDeclaredTools(t *testing.T) {
	req := codeModeRequest()
	req.Tools = append(req.Tools, runtime.Tool{Type: "function", Function: runtime.FunctionDefinition{Name: "client_exec_command"}})
	in, err := prepareChat(req)
	if err != nil || in.clientName("client_exec_command") != "client_exec_command" || len(in.tools) != 3 {
		t.Fatalf("shortcut replaced client tool: %v %v", in.original, err)
	}
	for _, name := range []string{"functions__exec", "client_exec_command"} {
		if got := in.clientCall(name, json.RawMessage(`{"input":"ok"}`)); got.Name != name || got.Arguments != `{"input":"ok"}` {
			t.Fatalf("client call changed: %+v", got)
		}
	}
}
