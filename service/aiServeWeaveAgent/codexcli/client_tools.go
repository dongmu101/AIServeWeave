package codexcli

import (
	"encoding/json"
	"regexp"
	"strings"

	"AIServeWeave/common/runtime"
)

const (
	codeModeExec = "functions__exec"
	clientExec   = "client_exec_command"
	clientStdin  = "client_write_stdin"
)

// Match the TypeScript declarations, not usage examples in the introductory text.
// 只匹配客户端的类型声明，忽略说明文字中的调用示例。
var terminalDeclarations = map[string]*regexp.Regexp{
	"exec_command": regexp.MustCompile(`\bdeclare\s+const\s+tools\s*:\s*\{\s*exec_command\s*\(\s*args\s*:\s*\{`),
	"write_stdin":  regexp.MustCompile(`\bdeclare\s+const\s+tools\s*:\s*\{\s*write_stdin\s*\(\s*args\s*:\s*\{`),
}

// Register functions eagerly so a caller tool never requires host tool search.
// 客户端函数在创建线程时直接加载，无需通过宿主工具搜索发现。
func dynamicFunction(name, description string, schema json.RawMessage) map[string]any {
	return map[string]any{
		"type": "function", "name": name, "description": description,
		"inputSchema": schema, "deferLoading": false,
	}
}

// Only expose shortcuts for nested APIs actually declared by the caller.
// The generic documentation mentions exec_command even without a shell.
func (in *chatInput) addClientTerminal(f runtime.FunctionDefinition, aliases map[string]string) {
	var schema struct {
		Properties map[string]struct{ Type string }
		Required   []string
	}
	if json.Unmarshal(f.Parameters, &schema) != nil || len(schema.Properties) != 1 || schema.Properties["input"].Type != "string" || len(schema.Required) != 1 || schema.Required[0] != "input" {
		return
	}
	add := func(name, method, description string, parameters json.RawMessage) {
		if aliases[name] != "" || aliases[method] != "" || !terminalDeclarations[method].MatchString(f.Description) {
			return
		}
		in.tools = append(in.tools, dynamicFunction(name, description, parameters))
		in.allowed[name] = true
		in.original[name] = codeModeExec
	}
	add(clientExec, "exec_command", "Run a command in the caller's workspace using the caller's terminal and permissions. Prefer this for searching and reading project files.", json.RawMessage(`{
  "type":"object","properties":{
   "cmd":{"type":"string","description":"Shell command to run on the client."},
   "workdir":{"type":"string","description":"Optional client directory. Omit to use the current workspace."},
   "yield_time_ms":{"type":"integer"},"max_output_tokens":{"type":"integer"},"tty":{"type":"boolean"}
  },"required":["cmd"],"additionalProperties":false
 }`))
	add(clientStdin, "write_stdin", "Send input to a caller terminal session or poll it with empty chars.", json.RawMessage(`{
  "type":"object","properties":{
   "session_id":{"type":"integer"},"chars":{"type":"string"},
   "yield_time_ms":{"type":"integer"},"max_output_tokens":{"type":"integer"}
  },"required":["session_id"],"additionalProperties":false
 }`))
}

// Keep the caller's original tool and approval path. Neither command nor
// arguments are interpolated as executable JavaScript.
func (in chatInput) clientCall(wire string, args json.RawMessage) runtime.FunctionCallDelta {
	call := runtime.FunctionCallDelta{Name: in.clientName(wire), Arguments: string(args)}
	if call.Name != codeModeExec || (wire != clientExec && wire != clientStdin) {
		return call
	}
	quoted, _ := json.Marshal(string(args))
	source := "text(await tools." + strings.TrimPrefix(wire, "client_") + "(JSON.parse(" + string(quoted) + ")))"
	wrapped, _ := json.Marshal(map[string]string{"input": source})
	call.Arguments = string(wrapped)
	return call
}

func (in chatInput) clientTerminal() string {
	switch in.original[clientExec] {
	case codeModeExec:
		return "code_mode"
	case "exec_command":
		return "direct"
	default:
		return "none"
	}
}

func (in chatInput) workspaceGuidance() string {
	if len(in.allowed) == 0 {
		return ""
	}
	guidance := " For code or workspace tasks, prefer the caller's file and terminal tools to inspect the project. Use Computer Use only when the task needs GUI interaction or the user explicitly requests it. Do not use it to bypass permission restrictions."
	if in.clientTerminal() != "none" {
		guidance += " To read or search the caller's source files, use client_exec_command with cmd. If exposed inside functions.exec, use text(await tools.client_exec_command({cmd: \"pwd\"})) with the desired command. Otherwise call client_exec_command as a function. Omit workdir to use the caller's current project. Do not inspect editor windows to discover its path."
	}
	return guidance
}
