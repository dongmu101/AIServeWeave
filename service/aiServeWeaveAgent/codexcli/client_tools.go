package codexcli

import (
	"encoding/json"
	"regexp"
	"strings"

	"AIServeWeave/common/runtime"
)

const (
	codeModeExec    = "functions__exec"
	clientExec      = "client_exec_command"
	clientStdin     = "client_write_stdin"
	clientWorkspace = "client_workspace_tools"
)

// Only inspect the caller's catalog. Do not run commands or interpolate model input.
// 只查询客户端目录，不执行命令，不拼接模型输入。
const workspaceLookup = `text(ALL_TOOLS.filter(t => /(^|__)(exec_command|shell_command|read_file|list_dir|rg|codegraph_explore)$/.test(t.name)).map(t => t.name))`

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

// Prefer the namespaced form when multiple executors coexist. Always return
// the original name to the caller, including for tools replayed from history.
// 多个入口共存时优先使用命名空间形式。回调保留调用方原名，便于历史回放。
func codeModeRank(name string) int {
	switch name {
	case codeModeExec:
		return 3
	case "functions.exec":
		return 2
	case "exec":
		return 1
	default:
		return 0
	}
}

// Only expose shortcuts for nested APIs actually declared by the caller.
// The generic documentation mentions exec_command even without a shell.
func (in *chatInput) addClientTerminal(f runtime.FunctionDefinition, aliases map[string]string) {
	// An unrelated shell tool can also be called exec.
	// 普通命令工具也可能叫 exec，不能仅凭名称向它发送 JavaScript。
	if f.Name == "exec" && !strings.Contains(f.Description, "JavaScript") &&
		!terminalDeclarations["exec_command"].MatchString(f.Description) && !terminalDeclarations["write_stdin"].MatchString(f.Description) {
		in.codeModeFormat = "unknown_exec"
		return
	}
	var schema struct {
		Properties map[string]struct{ Type string }
		Required   []string
	}
	if json.Unmarshal(f.Parameters, &schema) != nil || len(schema.Properties) != 1 || schema.Properties["input"].Type != "string" || len(schema.Required) != 1 || schema.Required[0] != "input" {
		in.codeModeFormat = "schema_mismatch"
		return
	}
	in.codeModeFormat = "plain"
	if strings.Contains(f.Description, "exec_command") {
		in.codeModeFormat = "mention"
	}
	add := func(name, description string, parameters json.RawMessage) {
		if aliases[name] != "" {
			return
		}
		in.tools = append(in.tools, dynamicFunction(name, description, parameters))
		in.allowed[name] = true
		in.original[name] = f.Name
	}
	if aliases["exec_command"] == "" && terminalDeclarations["exec_command"].MatchString(f.Description) {
		add(clientExec, "Run a command in the caller's workspace using the caller's terminal and permissions. Prefer this for searching and reading project files.", json.RawMessage(`{
  "type":"object","properties":{
   "cmd":{"type":"string","description":"Shell command to run on the client."},
   "workdir":{"type":"string","description":"Optional client directory. Omit to use the current workspace."},
   "yield_time_ms":{"type":"integer"},"max_output_tokens":{"type":"integer"},"tty":{"type":"boolean"}
  },"required":["cmd"],"additionalProperties":false
 }`))
	} else if aliases[clientExec] == "" && strings.Contains(f.Description, "ALL_TOOLS") {
		add(clientWorkspace, "List the caller's available file, terminal and CodeGraph tool names, including deferred tools. No commands are executed.", json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`))
	}
	if aliases["write_stdin"] == "" && terminalDeclarations["write_stdin"].MatchString(f.Description) {
		add(clientStdin, "Send input to a caller terminal session or poll it with empty chars.", json.RawMessage(`{
  "type":"object","properties":{
   "session_id":{"type":"integer"},"chars":{"type":"string"},
   "yield_time_ms":{"type":"integer"},"max_output_tokens":{"type":"integer"}
  },"required":["session_id"],"additionalProperties":false
 }`))
	}
}

// Keep the caller's original tool and approval path. Neither command nor
// arguments are interpolated as executable JavaScript.
func (in chatInput) clientCall(wire string, args json.RawMessage) runtime.FunctionCallDelta {
	call := runtime.FunctionCallDelta{Name: in.clientName(wire), Arguments: string(args)}
	if codeModeRank(call.Name) == 0 {
		return call
	}
	var source string
	switch wire {
	case clientWorkspace:
		source = workspaceLookup
	case clientExec, clientStdin:
		quoted, _ := json.Marshal(string(args))
		source = "text(await tools." + strings.TrimPrefix(wire, "client_") + "(JSON.parse(" + string(quoted) + ")))"
	default:
		return call
	}
	wrapped, _ := json.Marshal(map[string]string{"input": source})
	call.Arguments = string(wrapped)
	return call
}

// Fixed labels only. Never log names or descriptions supplied by clients.
// 只记录固定分类，不记录客户端传入的工具名和说明。
func (in chatInput) clientExecForm() string {
	switch {
	case in.allowed[codeModeExec]:
		return "namespaced"
	case in.allowed[wireToolName("functions.exec")]:
		return "dotted"
	case in.allowed["exec"]:
		return "bare"
	default:
		return "absent"
	}
}

func (in chatInput) clientCodeMode() string {
	switch {
	case codeModeRank(in.original[clientWorkspace]) > 0:
		return "catalog"
	case codeModeRank(in.original[clientExec]) > 0:
		return "terminal"
	case in.codeModeFormat != "":
		return in.codeModeFormat
	default:
		return "absent"
	}
}

func (in chatInput) clientTerminal() string {
	switch {
	case codeModeRank(in.original[clientExec]) > 0:
		return "code_mode"
	case in.original[clientExec] == "exec_command":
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
	} else if in.clientCodeMode() == "catalog" {
		guidance += " Before concluding that the caller has no file or terminal tools, check client_workspace_tools once. In functions.exec use text(await tools.client_workspace_tools({})). This checks the caller's catalog, not the server's. Use only returned names via " + wireToolName(in.original[clientWorkspace]) + " with JavaScript in its input string. An empty result does not grant shell access."
	}
	return guidance
}
