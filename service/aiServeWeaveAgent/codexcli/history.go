package codexcli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"AIServeWeave/common/clienttools"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

// toolName is what app-server accepts as a dynamic tool name; wireToolName
// maps every clientToolName onto it.
//
// toolName 是 app-server 接受的动态工具名；wireToolName 把每个 clientToolName 映射到它。
var toolName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,63}$`)

// clientToolName bounds the tool names a caller may send: longer than
// app-server allows (MCP names carry their server's name) and with the
// separators some clients use, but still a bounded identifier.
//
// clientToolName 限定调用方可发送的工具名：比 app-server 允许的更长（MCP 名字带着服务
// 名）、并允许部分客户端使用的分隔符，但仍是有界的标识符。
var clientToolName = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,256}$`)

// maxToolNameLen is the longest tool name toolName admits, and so the longest
// alias wireToolName may produce.
//
// maxToolNameLen 是 toolName 允许的最长工具名，也是 wireToolName 生成别名的长度上限。
const maxToolNameLen = 64

// reservedToolName reports whether app-server refuses name as a dynamic tool:
// "mcp" and the "mcp__" prefix are the namespace of its own MCP tools, and a
// turn carrying one fails as a whole. Claude Code names every MCP tool
// "mcp__<server>__<tool>", so any client with an MCP server configured hits
// this. The check is case-sensitive, matching app-server.
//
// reservedToolName 报告 app-server 是否拒绝把 name 作为动态工具："mcp" 与 "mcp__"
// 前缀是它自己 MCP 工具的命名空间，带上这类名字的回合会整体失败。Claude Code 把每个
// MCP 工具命名为 "mcp__<服务>__<工具>"，因此配置了任何 MCP 服务的客户端都会碰到。
// 与 app-server 一致，检查区分大小写。
func reservedToolName(name string) bool {
	return name == "mcp" || strings.HasPrefix(name, "mcp__")
}

// wireToolName returns the name a client tool is registered under with
// app-server. A name app-server accepts is kept; a reserved one that fits
// becomes "c_" + name. Anything else — too long, or with characters
// app-server refuses — becomes "c_" + a readable stem + "_" + 8 hex digits of
// the full name's hash: for "mcp__<server>__<tool>" the stem keeps the tool's
// own name and cuts the server first, so a long-named server's tools stay
// distinguishable to the model. This is the preferred spelling. BackendNames
// resolves collisions before registering tools and replaying history.
//
// wireToolName 返回客户端工具在 app-server 中的注册名。app-server 接受的名字保持不变；
// 放得下的保留名变成 "c_" + 原名。其他情况——过长，或含 app-server 拒绝的字符——变成
// "c_" + 可读主干 + "_" + 完整名字哈希的 8 位十六进制：对 "mcp__<服务>__<工具>"，主干
// 保留工具自己的名字、优先截短服务名。BackendNames 统一处理候选别名冲突，回放也用同一份映射。
func wireToolName(name string) string {
	// app-server hides a dynamic exec_command even when its own shell is disabled.
	if name == "exec_command" {
		return clienttools.Terminal
	}
	if toolName.MatchString(name) && !reservedToolName(name) {
		return name
	}
	if alias := "c_" + name; reservedToolName(name) && toolName.MatchString(alias) {
		return alias
	}
	sum := sha256.Sum256([]byte(name))
	suffix := "_" + hex.EncodeToString(sum[:4])
	budget := maxToolNameLen - len("c_") - len(suffix)
	stem := sanitizeToolName(name)
	if rest, ok := strings.CutPrefix(stem, "mcp__"); ok {
		stem = rest
		if i := strings.LastIndex(rest, "__"); i > 0 {
			server, tool := rest[:i], rest[i+2:]
			if keep := budget - len(tool) - len("__"); keep > 0 {
				stem = server[:min(len(server), keep)] + "__" + tool // cut the server first / 先截服务名
			} else {
				stem = tool
			}
		}
	}
	return "c_" + stem[:min(len(stem), budget)] + suffix
}

// sanitizeToolName replaces every character app-server refuses in a tool
// name with "_".
//
// sanitizeToolName 把工具名中 app-server 拒绝的每个字符替换为 "_"。
func sanitizeToolName(name string) string {
	return strings.Map(func(r rune) rune {
		if r == '_' || r == '-' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return '_'
	}, name)
}

// objectSchema is the schema of a tool that declares no parameters.
// objectSchema 是未声明参数的工具所用的 schema。
var objectSchema = json.RawMessage(`{"type":"object","properties":{}}`)

// normalizeToolSchema returns a tool's parameter schema in the shape the
// tool turn requires — an object whose "type" is the string "object" — and
// whether it could be. An absent schema means no parameters; a missing or
// null "type" is taken as "object"; a type list that includes "object"
// becomes "object", since tool arguments are always an object. Any other
// type, an explicit null schema, or a schema that is not a JSON object,
// cannot be. A schema already in shape is returned byte for byte; nothing
// else is rewritten.
//
// normalizeToolSchema 把工具的参数 schema 整理成工具回合要求的形状——"type" 为字符串
// "object" 的对象——并报告能否做到。缺失的 schema 表示没有参数；缺少或为 null 的
// "type" 视为 "object"；包含 "object" 的类型列表变成 "object"，因为工具参数总是对象。
// 其他类型、显式的 null schema、或不是 JSON 对象的 schema 都做不到。已经符合形状的
// schema 逐字节原样返回；其他内容一概不改写。
func normalizeToolSchema(raw json.RawMessage) (json.RawMessage, bool) {
	if strings.TrimSpace(string(raw)) == "" {
		return objectSchema, true
	}
	var schema map[string]json.RawMessage
	if json.Unmarshal(raw, &schema) != nil || schema == nil {
		return nil, false
	}
	var typ any
	if t, ok := schema["type"]; ok && json.Unmarshal(t, &typ) != nil {
		return nil, false
	}
	if !clienttools.AllowsObject(typ) {
		return nil, false
	}
	if typ == "object" {
		return raw, true
	}
	schema["type"] = json.RawMessage(`"object"`)
	out, err := json.Marshal(schema)
	if err != nil {
		return nil, false
	}
	return out, true
}

type chatInput struct {
	items   []any
	tools   []any
	allowed map[string]bool // registered (wire) names / 注册名（别名）
	// original maps a wire name back to the client's tool name.
	// original 把注册名映射回客户端的工具名。
	original  map[string]string
	names     clienttools.Registry
	workspace clienttools.Workspace
	schema    json.RawMessage
	// effort and summary are turn/start's reasoning overrides, empty to keep
	// the CLI's defaults; Runtime.reasoningFor derives them.
	// effort 与 summary 是 turn/start 的思考覆盖项，为空表示沿用 CLI 默认值；由
	// Runtime.reasoningFor 推导。
	effort, summary string
	// historyBytes is the size of the injected history, logged with each
	// round's phases so slow injections can be told from large ones.
	// historyBytes 是注入历史的大小，与每个回合的阶段一起记录，以区分注入慢是否因为历史大。
	historyBytes, schemaBytes int
}

// Resolve registered aliases first, including when replaying calls from history.
func (in chatInput) wireName(name string) string {
	if wire := in.names.Name(clienttools.Identity{Kind: "function", Name: name}); wire != "" {
		return wire
	}
	return wireToolName(name)
}

func (in chatInput) clientName(wire string) string {
	if name, ok := in.original[wire]; ok {
		return name
	}
	return wire
}

// Codex sends its approval review with strict=false and only outcome required.
// app-server always sends turn/start.outputSchema in strict mode. Ask for the
// full review without altering its choices or deciding anything for the client.
// Codex 客户端审核仅要求 outcome，但 app-server 强制严格模式，需列全审核字段。
// 保留原有选项，审批仍由调用方处理。
func codexOutputSchema(format *runtime.JSONSchemaFormat) json.RawMessage {
	if format.Strict || format.Name != "codex_output_schema" {
		return format.Schema
	}
	var schema map[string]json.RawMessage
	var required []string
	if json.Unmarshal(format.Schema, &schema) != nil || string(schema["type"]) != `"object"` ||
		string(schema["additionalProperties"]) != "false" ||
		json.Unmarshal(schema["required"], &required) != nil || len(required) != 1 || required[0] != "outcome" {
		return format.Schema
	}
	fields := []string{"risk_level", "user_authorization", "outcome", "rationale"}
	var properties map[string]json.RawMessage
	if json.Unmarshal(schema["properties"], &properties) != nil || len(properties) != len(fields) {
		return format.Schema
	}
	for _, field := range fields {
		if properties[field] == nil {
			return format.Schema
		}
	}
	schema["required"], _ = json.Marshal(fields)
	out, err := json.Marshal(schema)
	if err != nil {
		return format.Schema
	}
	return out
}

// prepareChat preserves ordered message and tool history without prompt flattening.
// Positive output limits are advisory: app-server cannot enforce them. Tools
// are registered under wireToolName with a normalizeToolSchema schema, so a
// reserved or overlong client name, or a schema that only omits "object",
// does not fail the turn. The number of messages and tools is not capped and
// the history may reach maxHistoryBytes: a long agent session is the normal
// case, and the model's context window, not this adapter, decides when it is
// too long.
//
// prepareChat 保留有序消息及工具历史，不把工具结果拼成普通提示词。
// 正数输出上限仅作兼容接收：app-server 无法执行该上限。工具以 wireToolName 注册、
// schema 经 normalizeToolSchema 整理，因此客户端的保留名或超长名、以及只是漏写
// "object" 的 schema 都不会让回合失败。消息与工具的数量不设上限，历史最多可达
// maxHistoryBytes：长时间的智能体会话是常态，何时过长由模型上下文窗口而不是本适配器判断。
func prepareChat(req runtime.ChatRequest) (chatInput, error) {
	out := chatInput{allowed: map[string]bool{}, original: map[string]string{}, tools: []any{}}
	if len(req.Messages) == 0 || len(req.Model) > 256 {
		return out, ErrConfig
	}
	if req.MaxTokens != nil && *req.MaxTokens <= 0 {
		return out, ErrConfig
	}
	if req.Temperature != nil || req.TopP != nil || req.Seed != nil || len(req.Stop) > 0 || len(req.Extra) > 0 {
		return out, errUnsupported
	}
	caps := clienttools.ForBackend(runtime.KindCodex)
	if !caps.SupportsChoice(req.ToolChoice) {
		return out, errUnsupported
	}
	for _, tool := range req.Tools {
		if tool.Type != "function" || !clientToolName.MatchString(tool.Function.Name) {
			return out, ErrConfig
		}
	}
	names, err := clienttools.BackendNames(req.Tools, wireToolName, caps.MaxNameBytes)
	if err != nil {
		return out, ErrConfig
	}
	out.names = names
	for _, tool := range req.Tools {
		f := tool.Function
		wire := out.wireName(f.Name)
		schema, ok := normalizeToolSchema(f.Parameters)
		if out.allowed[wire] || !ok {
			return out, ErrConfig
		}
		out.allowed[wire] = true
		out.original[wire] = f.Name
		if req.ToolChoice != "none" {
			out.tools = append(out.tools, dynamicFunction(wire, f.Description, caps.Parameters(f.Name, schema)))
		}
	}
	if req.ToolChoice == "none" {
		out.allowed = map[string]bool{}
		out.original = map[string]string{}
	}
	if req.ResponseFormat != nil {
		switch req.ResponseFormat.Type {
		case "text":
		case "json_schema":
			if req.ResponseFormat.JSONSchema == nil || !json.Valid(req.ResponseFormat.JSONSchema.Schema) {
				return out, ErrConfig
			}
			out.schema = codexOutputSchema(req.ResponseFormat.JSONSchema)
		default:
			return out, errUnsupported
		}
	}
	aliases := make(map[string]string, len(out.original))
	for wire, name := range out.original {
		aliases[wire] = name
	}
	pending := map[string]string{}
	seen := map[string]bool{}
	for _, m := range req.Messages {
		text := m.Content
		if len(m.ContentParts) > 0 {
			if text != "" {
				return out, ErrConfig
			}
			var b strings.Builder
			for _, part := range m.ContentParts {
				if part.Type != "text" {
					return out, errUnsupported
				}
				b.WriteString(part.Text)
			}
			text = b.String()
		}
		if m.Name != "" {
			return out, errUnsupported
		}
		if m.Role == "tool" {
			if m.ToolCallID == "" || pending[m.ToolCallID] == "" || len(m.ToolCalls) > 0 {
				return out, ErrConfig
			}
			out.items = append(out.items, map[string]any{"type": "function_call_output", "call_id": m.ToolCallID, "output": text})
			delete(pending, m.ToolCallID)
			continue
		}
		if m.ToolCallID != "" || len(pending) > 0 {
			return out, ErrConfig
		}
		role := m.Role
		switch role {
		case "system":
			// Responses instructions and developer messages arrive as system.
			// app-server silently drops system items from injected history.
			role = "developer"
		case "developer", "user", "assistant":
		default:
			return out, ErrConfig
		}
		if len(pending) > 0 {
			return out, ErrConfig
		}
		if m.Role != "assistant" && len(m.ToolCalls) > 0 {
			return out, ErrConfig
		}
		if text != "" {
			contentType := "input_text"
			if m.Role == "assistant" {
				contentType = "output_text"
			}
			out.items = append(out.items, map[string]any{"type": "message", "role": role, "content": []any{map[string]string{"type": contentType, "text": text}}})
		}
		for _, call := range m.ToolCalls {
			if call.ID == "" || len(call.ID) > 256 || seen[call.ID] || call.Type != "function" || !clientToolName.MatchString(call.Function.Name) || !strings.HasPrefix(strings.TrimSpace(call.Function.Arguments), "{") || !json.Valid([]byte(call.Function.Arguments)) {
				return out, ErrConfig
			}
			wire := out.wireName(call.Function.Name)
			if prior, ok := aliases[wire]; ok && prior != call.Function.Name {
				return out, ErrConfig
			}
			aliases[wire] = call.Function.Name
			seen[call.ID] = true
			pending[call.ID] = call.Function.Name
			out.items = append(out.items, map[string]any{"type": "function_call", "call_id": call.ID, "name": wire, "arguments": call.Function.Arguments})
		}
	}
	if len(pending) > 0 || len(out.items) == 0 {
		return out, ErrConfig
	}
	data, err := json.Marshal(out.items)
	if len(data) > maxHistoryBytes {
		return out, fmt.Errorf("%w: %w", ErrConfig, cliprocess.ErrRequestTooLarge)
	}
	if err != nil {
		return out, ErrConfig
	}
	out.historyBytes = len(data)
	out.workspace = caps.Workspace(req)
	for _, shortcut := range out.workspace.Shortcuts {
		f := shortcut.Function
		out.tools = append(out.tools, dynamicFunction(f.Name, f.Description, f.Parameters))
		out.allowed[f.Name] = true
		out.original[f.Name] = out.workspace.Executor
	}
	schemas, err := json.Marshal(out.tools)
	if err != nil {
		return out, ErrConfig
	}
	out.schemaBytes = len(out.schema)
	if len(out.tools) > 0 {
		out.schemaBytes += len(schemas)
	}
	if len(schemas) > maxWriteFrameBytes || len(out.schema) > maxWriteFrameBytes {
		return out, cliprocess.ErrRequestTooLarge
	}
	return out, nil
}
