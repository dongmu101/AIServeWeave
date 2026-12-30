package claudecode

import (
	"encoding/json"
	"strings"
)

// Exact spellings from https://code.claude.com/docs/en/tools-reference.
// These are wire names only. They never grant the Agent local tool access.
var officialTools = func() map[string]string {
	names := map[string]string{
		"read_file": "Read", "write_file": "Write", "edit_file": "Edit",
		"pwsh": "PowerShell", "grep_search": "Grep", "file_search": "Glob",
		"fetch_webpage": "WebFetch", "manage_todo_list": "TodoWrite",
		"subagent": "Agent",
	}
	for _, name := range []string{
		"Agent", "Artifact", "AskUserQuestion", "Bash", "CronCreate", "CronDelete",
		"CronList", "Edit", "EndConversation", "EnterPlanMode", "EnterWorktree", "ExitPlanMode",
		"ExitWorktree", "Glob", "Grep", "ListAgents", "ListMcpResourcesTool", "ListPlugins",
		"ListSkills", "LSP", "Monitor", "NotebookEdit", "PowerShell", "propose_skills",
		"PushNotification", "Read", "ReadMcpResourceTool", "RemoteTrigger", "REPL", "ReportFindings",
		"ScheduleWakeup", "SearchPlugins", "SearchSkills", "SendFeedback", "SendMessage", "SendUserFile",
		"ShareOnboardingGuide", "Skill", "SubagentHandback", "SuggestPluginInstall", "SuggestSkills", "TaskCreate",
		"TaskGet", "TaskList", "TaskOutput", "TaskStop", "TaskUpdate", "TodoWrite",
		"ToolSearch", "WaitForMcpServers", "WebFetch", "WebSearch", "Workflow", "Write",
	} {
		names[strings.ToLower(name)] = name
		var snake strings.Builder
		for i, r := range name {
			if i > 0 && r >= 'A' && r <= 'Z' && name[i-1] >= 'a' && name[i-1] <= 'z' {
				snake.WriteByte('_')
			}
			snake.WriteRune(r)
		}
		names[strings.ToLower(snake.String())] = name
	}
	return names
}()

type toolAliases map[string]string

type toolNameLookup func(string) string

func (a toolAliases) name(original string) string {
	if name, ok := a[original]; ok {
		return name
	}
	return original
}

func (a toolAliases) reverse() toolAliases {
	if len(a) == 0 {
		return nil
	}
	out := make(toolAliases, len(a))
	for caller, upstream := range a {
		out[upstream] = caller
	}
	return out
}

// Only a unique official wire name can tolerate a casing change in a native
// reply. MCP permissions, typed tools and guarded documents stay exact.
// 仅对原生回复中唯一对应的官方名称容忍大小写变化。MCP 权限、带类型工具和策略文档仍精确匹配。
func (r messagesRequest) nativeCallerNames(aliases toolAliases) toolNameLookup {
	if !r.isNative() || len(r.Safeguards) != 0 || len(r.Tools) == 0 {
		return nil
	}
	exact := aliases.reverse()
	folded := make(toolAliases)
	for _, t := range r.Tools {
		official := officialTools[strings.ToLower(t.Name)]
		if official == "" || localCLITool(official) {
			continue
		}
		key := strings.ToLower(official)
		if _, seen := folded[key]; seen || aliases.name(t.Name) != official || (t.Type != "" && t.Type != "custom") {
			folded[key] = "" // Block the entire group regardless of order.
			continue
		}
		folded[key] = t.Name
	}
	if len(exact) == 0 && len(folded) == 0 {
		return nil
	}
	return func(name string) string {
		if caller, ok := exact[name]; ok {
			return caller
		}
		if caller := folded[strings.ToLower(name)]; caller != "" {
			return caller
		}
		return name
	}
}

// Preserve opaque safeguard provenance and typed API tools. When two names
// would collide, leave just that group unchanged regardless of input order.
// 策略上下文与带版本的 API 工具保留原名。重名只影响冲突组，不依赖工具顺序。
func (r messagesRequest) toolAliases() toolAliases {
	if len(r.Tools) == 0 || len(r.Safeguards) > 0 {
		return nil
	}
	targets := make(map[string]int, len(r.Tools))
	var aliases toolAliases
	for _, t := range r.Tools {
		name := t.Name
		if t.Type == "" || t.Type == "custom" {
			if official := officialTools[strings.ToLower(name)]; official != "" && official != name {
				if aliases == nil {
					aliases = make(toolAliases)
				}
				aliases[name] = official
				name = official
			}
		}
		targets[name]++
	}
	for name, official := range aliases {
		if targets[official] > 1 || targets[name] > 0 {
			delete(aliases, name)
		}
	}
	return aliases
}

const bridgeToolPrefix = "mcp__aisw_bridge__"

func (a toolAliases) mcpName(name string) string { return bridgeToolPrefix + a.name(name) }

// transcriptNames maps each declared tool to the name the CLI registers it
// under. A transcript showing any other name teaches the model to call a tool
// that does not exist; a tool no longer declared keeps the name it had.
// transcriptNames 把每个已声明工具映射为 CLI 注册它时使用的名称。文本记录若写成别的名称，
// 会让模型照着调用不存在的工具；不再声明的工具保留原名。
func (r messagesRequest) transcriptNames() toolAliases {
	aliases := r.toolAliases()
	names := make(toolAliases, len(r.Tools)+len(aliases))
	for _, official := range aliases {
		names[official] = bridgeToolPrefix + official
	}
	for _, t := range r.Tools {
		names[t.Name] = aliases.mcpName(t.Name)
	}
	return names
}

// undeclaredTool classifies a refused upstream tool call for the round
// failure log: a fixed kind, and whether the request's history called the
// same tool. The name itself is model output and is never logged.
// undeclaredTool 为回合失败日志归类被拒绝的上游工具调用：固定类别，以及请求历史是否调用过
// 同一工具。工具名本身是模型输出，从不记录。
func (r messagesRequest) undeclaredTool(name string, aliases toolAliases) (kind string, inHistory bool) {
	base := strings.TrimPrefix(name, bridgeToolPrefix)
	switch {
	case name == "EndConversation":
		kind = "end_conversation"
	case base != name:
		kind = "bridge"
	case strings.HasPrefix(name, "mcp__"):
		kind = "other_mcp"
	case r.declares(name):
		kind = "declared_bare"
	case officialTools[strings.ToLower(name)] != "":
		kind = "official"
	default:
		kind = "unknown"
	}
	for _, m := range r.Messages {
		var list []struct {
			Type string `json:"type"`
			Name string `json:"name"`
		}
		if m.Role != "assistant" || json.Unmarshal(m.Content, &list) != nil {
			continue
		}
		for _, b := range list {
			if b.Type == "tool_use" && b.Name != "" && (b.Name == base || aliases.name(b.Name) == base) {
				return kind, true
			}
		}
	}
	return kind, false
}

func (r messagesRequest) declares(name string) bool {
	for _, t := range r.Tools {
		if t.Name == name {
			return true
		}
	}
	return false
}

// Names become part of the CLI's comma-separated permission rules. Never
// treat a client-supplied rule, wildcard or separator as a tool identifier.
func validBridgeToolName(name string) bool {
	if name == "" {
		return false
	}
	for _, c := range name {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

type toolObject = map[string]json.RawMessage

func (a toolNameLookup) field(obj toolObject, key string) bool {
	var name string
	if json.Unmarshal(obj[key], &name) != nil {
		return false
	}
	if alias := a(name); alias != name {
		obj[key] = mustMarshal(alias)
		return true
	}
	return false
}

// Only visit protocol-defined references. Never search/replace arbitrary
// text, tool inputs, descriptions, schemas or user-provided JSON results.
func (a toolNameLookup) block(b toolObject) bool {
	var kind string
	_ = json.Unmarshal(b["type"], &kind)
	switch kind {
	case "tool_use":
		return a.field(b, "name")
	case "tool_reference":
		return a.field(b, "tool_name")
	case "tool_result":
		var children []toolObject
		if json.Unmarshal(b["content"], &children) == nil && a.references(children) {
			b["content"] = mustMarshal(children)
			return true
		}
	case "tool_search_tool_result":
		var result toolObject
		var refs []toolObject
		if json.Unmarshal(b["content"], &result) == nil && json.Unmarshal(result["tool_references"], &refs) == nil && a.references(refs) {
			result["tool_references"] = mustMarshal(refs)
			b["content"] = mustMarshal(result)
			return true
		}
	case "tool_addition", "tool_removal":
		var tool, definition toolObject
		if json.Unmarshal(b["tool"], &tool) != nil {
			return false
		}
		var typ string
		_ = json.Unmarshal(tool["type"], &typ)
		switch typ {
		case "tool_reference":
			if !a.field(tool, "name") {
				return false
			}
		case "tool_definition":
			if json.Unmarshal(tool["definition"], &definition) != nil || !a.field(definition, "name") {
				return false
			}
			tool["definition"] = mustMarshal(definition)
		default:
			return false
		}
		b["tool"] = mustMarshal(tool)
		return true
	}
	return false
}

func (a toolNameLookup) references(refs []toolObject) bool {
	changed := false
	for _, ref := range refs {
		if string(ref["type"]) == `"tool_reference"` && a.field(ref, "tool_name") {
			changed = true
		}
	}
	return changed
}

func (a toolAliases) content(raw json.RawMessage) (json.RawMessage, bool) {
	var list []toolObject
	if len(a) == 0 || json.Unmarshal(raw, &list) != nil {
		return raw, false
	}
	changed := false
	for _, b := range list {
		if toolNameLookup(a.name).block(b) {
			changed = true
		}
	}
	if !changed {
		return raw, false
	}
	return mustMarshal(list), true
}

func (a toolAliases) native(extra map[string]any) {
	if len(a) == 0 {
		return
	}
	var tools []toolObject
	if raw, ok := extra["tools"].(json.RawMessage); ok && json.Unmarshal(raw, &tools) == nil {
		for _, t := range tools {
			toolNameLookup(a.name).field(t, "name")
		}
		extra["tools"] = tools
	}
	var choice toolObject
	if raw, ok := extra["tool_choice"].(json.RawMessage); ok && json.Unmarshal(raw, &choice) == nil && toolNameLookup(a.name).field(choice, "name") {
		extra["tool_choice"] = choice
	}
	if raw, ok := extra["context_management"].(json.RawMessage); ok {
		extra["context_management"] = a.contextManagement(raw)
	}
}

// Only the tool clearing policy refers to names in the request's tool list.
// 仅改写工具清理策略中的排除名单，其他策略和扩展字段保持原样。
func (a toolAliases) contextManagement(raw json.RawMessage) json.RawMessage {
	var policy toolObject
	var edits []toolObject
	if json.Unmarshal(raw, &policy) != nil || json.Unmarshal(policy["edits"], &edits) != nil {
		return raw
	}
	changed := false
	for _, edit := range edits {
		var kind string
		var names []json.RawMessage
		if json.Unmarshal(edit["type"], &kind) != nil || kind != "clear_tool_uses_20250919" ||
			json.Unmarshal(edit["exclude_tools"], &names) != nil {
			continue
		}
		renamed := false
		for i, value := range names {
			var name string
			if json.Unmarshal(value, &name) != nil {
				continue
			}
			if alias, ok := a[name]; ok {
				names[i] = mustMarshal(alias)
				renamed = true
			}
		}
		if renamed {
			edit["exclude_tools"] = mustMarshal(names)
			changed = true
		}
	}
	if !changed {
		return raw
	}
	policy["edits"] = mustMarshal(edits)
	return mustMarshal(policy)
}

func (a toolNameLookup) event(raw json.RawMessage) json.RawMessage {
	if a == nil {
		return raw
	}
	var event, block toolObject
	if json.Unmarshal(raw, &event) != nil || json.Unmarshal(event["content_block"], &block) != nil || !a.block(block) {
		return raw
	}
	event["content_block"] = mustMarshal(block)
	return mustMarshal(event)
}
