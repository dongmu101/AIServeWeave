package clienttools

import (
	"encoding/json"
	"regexp"
	"strings"

	"AIServeWeave/common/runtime"
)

const (
	// Terminal is the shortcut for a caller's command tool. Codex also uses
	// this name to avoid a collision with its built-in exec_command.
	Terminal = "client_exec_command"
	stdin    = "client_write_stdin"
	catalog  = "client_workspace_tools"
)

// Only inspect the caller's catalog. Do not run commands or interpolate model input.
// 只查询客户端目录，不执行命令，不拼接模型输入。
const workspaceLookup = `text(ALL_TOOLS.filter(t => /(^|__)(exec_command|shell_command|read_file|list_dir|rg|codegraph_explore)$/.test(t.name)).map(t => t.name))`

// The introductory text can include an example even with no shell enabled.
// 只匹配客户端的类型声明，忽略说明文字中的调用示例。
var (
	commandDeclaration = regexp.MustCompile(`\bdeclare\s+const\s+tools\s*:\s*\{\s*exec_command\s*\(\s*args\s*:\s*\{`)
	stdinDeclaration   = regexp.MustCompile(`\bdeclare\s+const\s+tools\s*:\s*\{\s*write_stdin\s*\(\s*args\s*:\s*\{`)
)

// Workspace describes one request. Only Shortcuts may be translated into
// JavaScript callbacks. The fixed diagnostic labels never contain client text.
// 每次请求独立分析。只有实际注册的快捷入口可以转换为 JavaScript 回调。
type Workspace struct {
	Shortcuts                        []runtime.Tool
	Executor                         string // Original entry point for callbacks, never a provider alias.
	DirectExec                       string // Direct command tool, if declared.
	ExecForm, CodeMode, TerminalKind string
	ReadFile, Shell, CodeGraph       bool
}

// Analyze inspects the normalized request, without modifying tools or history.
// Explicit choices must not gain another callable function.
// 只读分析规范化后的请求。指定工具、强制调用或禁用工具时不扩充工具集。
func Analyze(req runtime.ChatRequest) Workspace {
	w := Workspace{ExecForm: "absent", CodeMode: "absent", TerminalKind: "none"}
	if len(req.Tools) == 0 || req.ToolChoice != "" && req.ToolChoice != "auto" {
		return w
	}

	declared := make(map[string]*runtime.FunctionDefinition, len(req.Tools))
	for i := range req.Tools {
		t := &req.Tools[i]
		if t.Type == "function" {
			declared[t.Function.Name] = &t.Function
		}
	}
	w.ReadFile = declared["read_file"] != nil || declared["Read"] != nil
	w.Shell = declared["shell_command"] != nil || declared["local_shell"] != nil || declared["Bash"] != nil || declared["PowerShell"] != nil
	w.CodeGraph = declared["mcp__codegraph__codegraph_explore"] != nil
	for _, name := range []string{"exec_command", QualifiedName("functions", "exec_command"), "functions.exec_command"} {
		if declared[name] != nil {
			w.DirectExec = name
			w.TerminalKind = "direct"
			break
		}
	}

	// A generic exec with an unrelated schema must not shadow a usable executor.
	// 优先选取实际声明终端的入口，其次是工具目录；同等能力优先使用命名空间形式。
	var best executor
	for _, entry := range []struct{ name, form string }{
		{QualifiedName("functions", "exec"), "namespaced"}, {"functions.exec", "dotted"}, {"exec", "bare"},
	} {
		f := declared[entry.name]
		if f == nil {
			continue
		}
		candidate := inspect(f)
		if w.Executor == "" || candidate.priority() > best.priority() {
			best = candidate
			w.Executor, w.ExecForm, w.CodeMode = f.Name, entry.form, candidate.format
		}
	}
	if best.priority() == 0 {
		return w
	}

	// History reserves names without granting permission to call them.
	// 历史调用只能占用名字，不能启用当前请求没有声明的工具。
	reserved := make(map[string]bool)
	reserve := func(name string) {
		switch name {
		case Terminal, "exec_command", "functions__exec_command", "functions.exec_command":
			reserved[Terminal] = true
		case stdin, "write_stdin", "functions__write_stdin", "functions.write_stdin":
			reserved[stdin] = true
		case catalog:
			reserved[catalog] = true
		}
	}
	for name := range declared {
		reserve(name)
	}
	for i := range req.Messages {
		for _, call := range req.Messages[i].ToolCalls {
			reserve(call.Function.Name)
		}
	}
	if best.command && !reserved[Terminal] {
		w.TerminalKind, w.CodeMode = "code_mode", "terminal"
		w.Shortcuts = append(w.Shortcuts, Function(Terminal, "Run a command in the caller's workspace using the caller's terminal and permissions. Prefer this for searching and reading project files.", json.RawMessage(terminalSchema)))
	} else if best.catalog && !reserved[Terminal] && !reserved[catalog] {
		w.CodeMode = "catalog"
		w.Shortcuts = append(w.Shortcuts, Function(catalog, "List the caller's available file, terminal and CodeGraph tool names, including deferred tools. No commands are executed.", json.RawMessage(catalogSchema)))
	}
	if best.stdin && !reserved[stdin] {
		w.Shortcuts = append(w.Shortcuts, Function(stdin, "Send input to a caller terminal session or poll it with empty chars.", json.RawMessage(stdinSchema)))
	}
	return w
}

const terminalSchema = `{
  "type":"object","properties":{
   "cmd":{"type":"string","description":"Shell command to run on the client."},
   "workdir":{"type":"string","description":"Optional client directory. Omit to use the current workspace."},
   "yield_time_ms":{"type":"integer"},"max_output_tokens":{"type":"integer"},"tty":{"type":"boolean"}
  },"required":["cmd"],"additionalProperties":false
 }`

const catalogSchema = `{"type":"object","properties":{},"additionalProperties":false}`

const stdinSchema = `{
  "type":"object","properties":{
   "session_id":{"type":"integer"},"chars":{"type":"string"},
   "yield_time_ms":{"type":"integer"},"max_output_tokens":{"type":"integer"}
  },"required":["session_id"],"additionalProperties":false
 }`

type executor struct {
	format                  string
	command, stdin, catalog bool
}

func (e executor) priority() int {
	switch {
	case e.command:
		return 3
	case e.catalog:
		return 2
	case e.stdin:
		return 1
	default:
		return 0
	}
}

func inspect(f *runtime.FunctionDefinition) executor {
	var schema struct {
		Type       any
		Properties map[string]struct{ Type string }
		Required   []string
	}
	if json.Unmarshal(f.Parameters, &schema) != nil || !AllowsObject(schema.Type) ||
		len(schema.Properties) != 1 || schema.Properties["input"].Type != "string" ||
		len(schema.Required) != 1 || schema.Required[0] != "input" {
		return executor{format: "schema_mismatch"}
	}
	d := f.Description
	e := executor{
		format:  "plain",
		command: commandDeclaration.MatchString(d),
		stdin:   stdinDeclaration.MatchString(d),
		catalog: strings.Contains(d, "ALL_TOOLS"),
	}
	if f.Name == "exec" && !strings.Contains(d, "JavaScript") && !e.command && !e.stdin {
		return executor{format: "unknown_exec"}
	}
	if strings.Contains(d, "exec_command") {
		e.format = "mention"
	}
	return e
}

// Restore translates only shortcuts registered for this request. The caller
// validates the tool name and arguments against its backend protocol first.
// 仅还原本次请求实际注册的快捷入口。后端须先校验调用名与参数。
func (w Workspace) Restore(name string, args json.RawMessage) runtime.FunctionCallDelta {
	for _, shortcut := range w.Shortcuts {
		if shortcut.Function.Name != name {
			continue
		}
		var source string
		switch name {
		case catalog:
			source = workspaceLookup
		case Terminal, stdin:
			// Only these two fixed names can select a method. Command arguments stay data.
			quoted, _ := json.Marshal(string(args))
			source = "text(await tools." + strings.TrimPrefix(name, "client_") + "(JSON.parse(" + string(quoted) + ")))"
		default:
			continue
		}
		return runtime.FunctionCallDelta{Name: w.Executor, Arguments: WrapInput(source)}
	}
	return runtime.FunctionCallDelta{Name: name, Arguments: string(args)}
}
