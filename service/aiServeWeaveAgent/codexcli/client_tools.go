package codexcli

import (
	"encoding/json"

	"AIServeWeave/common/clienttools"
	"AIServeWeave/common/runtime"
)

// Register functions eagerly so a caller tool never requires host tool search.
// 客户端函数在创建线程时直接加载，无需通过宿主工具搜索发现。
func dynamicFunction(name, description string, schema json.RawMessage) map[string]any {
	return map[string]any{
		"type": "function", "name": name, "description": description,
		"inputSchema": schema, "deferLoading": false,
	}
}

func (in chatInput) clientCall(wire string, args json.RawMessage) runtime.FunctionCallDelta {
	call := in.workspace.Restore(wire, args)
	if call.Name == wire {
		call.Name = in.clientName(wire)
	}
	return call
}

func (in chatInput) workspaceGuidance() string {
	if len(in.allowed) == 0 {
		return ""
	}
	guidance := " For code or workspace tasks, prefer the caller's file and terminal tools to inspect the project. Use Computer Use only when the task needs GUI interaction or the user explicitly requests it. Do not use it to bypass permission restrictions."
	if in.workspace.TerminalKind != "none" {
		command := clienttools.Terminal
		if in.workspace.DirectExec != "" {
			command = wireToolName(in.workspace.DirectExec)
		}
		guidance += " To read or search the caller's source files, use " + command + " with cmd. If exposed inside functions.exec, use text(await tools." + command + "({cmd: \"pwd\"})) with the desired command. Otherwise call " + command + " as a function. Omit workdir to use the caller's current project. Do not inspect editor windows to discover its path."
	} else if in.workspace.CodeMode == "catalog" {
		guidance += " Before concluding that the caller has no file or terminal tools, check client_workspace_tools once. In functions.exec use text(await tools.client_workspace_tools({})). This checks the caller's catalog, not the server's. Use only returned names via " + wireToolName(in.workspace.Executor) + " with JavaScript in its input string. An empty result does not grant shell access."
	}
	return guidance
}
