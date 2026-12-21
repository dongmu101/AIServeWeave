package clienttools

import (
	"encoding/json"
	"strings"

	"AIServeWeave/common/runtime"
)

// Capabilities describes the adapter's function protocol, not a grant of
// access. The scheduler still requires runtime.CapabilityTools on the model.
// 规则只约束适配器，不能为模型或客户端增加权限。
type Capabilities struct {
	WorkspaceShortcuts          bool
	NamedChoice, RequiredChoice bool
	MaxFunctions, MaxNameBytes  int // zero means no extra limit here
	IntegerTerminalFields       bool
	FixedSessionTools           bool
}

func ForBackend(kind runtime.Kind) Capabilities {
	switch kind {
	case runtime.KindCodex:
		return Capabilities{WorkspaceShortcuts: true, MaxNameBytes: 64, IntegerTerminalFields: true}
	case runtime.KindAntigravity:
		return Capabilities{WorkspaceShortcuts: true, NamedChoice: true, RequiredChoice: true, MaxFunctions: 64}
	case runtime.KindClaude:
		// A pending native Messages session compares the full tool configuration.
		return Capabilities{FixedSessionTools: true}
	case runtime.KindClaudeCodeAgent:
		// Caller-defined functions on the direct Messages path.
		return Capabilities{NamedChoice: true, RequiredChoice: true}
	default:
		return Capabilities{}
	}
}

func (c Capabilities) SupportsChoice(choice string) bool {
	switch choice {
	case "", "auto", "none":
		return true
	case "required":
		return c.RequiredChoice
	default:
		_, ok := ParseNamedChoice(choice)
		return c.NamedChoice && ok
	}
}

func (c Capabilities) Workspace(req runtime.ChatRequest) Workspace {
	if !c.WorkspaceShortcuts {
		return Workspace{ExecForm: "absent", CodeMode: "absent", TerminalKind: "none"}
	}
	w := Analyze(req)
	if c.MaxFunctions > 0 && len(req.Tools)+len(w.Shortcuts) > c.MaxFunctions {
		return Workspace{ExecForm: "absent", CodeMode: "absent", TerminalKind: "none"}
	}
	return w
}

// Parameters only narrows known integer fields in terminal declarations.
// Leave user functions, nested schemas, actual arguments and history untouched.
// 仅修正已知终端工具的一层参数类型，不改调用值和历史。
func (c Capabilities) Parameters(name string, raw json.RawMessage) json.RawMessage {
	if !c.IntegerTerminalFields {
		return raw
	}
	if local, ok := strings.CutPrefix(name, "functions__"); ok {
		name = local
	} else {
		name = strings.TrimPrefix(name, "functions.")
	}
	var fields []string
	switch name {
	case "exec_command":
		fields = []string{"yield_time_ms", "max_output_tokens", "timeout_ms"}
	case "write_stdin":
		fields = []string{"session_id", "yield_time_ms", "max_output_tokens"}
	case "local_shell", "shell_command":
		fields = []string{"timeout_ms"}
	default:
		return raw
	}
	var schema, props map[string]json.RawMessage
	if json.Unmarshal(raw, &schema) != nil || json.Unmarshal(schema["properties"], &props) != nil {
		return raw
	}
	changed := false
	for _, field := range fields {
		var p map[string]json.RawMessage
		if json.Unmarshal(props[field], &p) == nil && string(p["type"]) == `"number"` {
			p["type"] = json.RawMessage(`"integer"`)
			props[field], _ = json.Marshal(p)
			changed = true
		}
	}
	if !changed {
		return raw
	}
	schema["properties"], _ = json.Marshal(props)
	out, _ := json.Marshal(schema)
	return out
}
