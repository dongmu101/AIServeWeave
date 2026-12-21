package cliagent

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"AIServeWeave/common/clienttools"
	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveAgent/internal/cliprocess"
)

// antigravityOutput describes the schema passed to agy and the set of
// caller-executed functions it may ask for in its reply. The CLI's own tool
// permissions are the same as for a text turn.
type antigravityOutput struct {
	schema    json.RawMessage
	tools     *clienttools.Registry
	allowText bool
	workspace clienttools.Workspace
}

func prepareAntigravityOutput(req runtime.ChatRequest) (antigravityOutput, error) {
	caps := clienttools.ForBackend(runtime.KindAntigravity)
	choice := req.ToolChoice
	if choice == "auto" && len(req.Tools) == 0 {
		choice = "none"
	}
	if choice == "" && len(req.Tools) > 0 {
		choice = "auto"
	}
	if !caps.SupportsChoice(choice) {
		return antigravityOutput{}, ErrRequest
	}
	if choice != "" && choice != "none" {
		if req.ResponseFormat != nil && req.ResponseFormat.Type != "text" {
			return antigravityOutput{}, errUnsupported
		}
		// Shortcuts are optional. Never displace a client tool or make a
		// previously valid request exceed the CLI's tool or byte limits.
		// 快捷入口不得挤占调用方工具名额或导致原本合法的请求超过大小限制。
		if choice == "auto" && len(req.Tools) < caps.MaxFunctions {
			workspace := caps.Workspace(req)
			if len(workspace.Shortcuts) > 0 {
				out, err := antigravityToolOutput(choice, slices.Concat(req.Tools, workspace.Shortcuts))
				if err != cliprocess.ErrRequestTooLarge {
					out.workspace = workspace
					return out, err
				}
			}
		}
		return antigravityToolOutput(choice, req.Tools)
	}
	if req.ResponseFormat == nil || req.ResponseFormat.Type == "text" {
		return antigravityOutput{}, nil
	}
	switch req.ResponseFormat.Type {
	case "json_object":
		return antigravityOutput{schema: json.RawMessage(`{"type":"object"}`)}, nil
	case "json_schema":
		if req.ResponseFormat.JSONSchema == nil {
			return antigravityOutput{}, ErrRequest
		}
		schema := req.ResponseFormat.JSONSchema.Schema
		if err := validateAntigravitySchema(schema, true); err != nil {
			return antigravityOutput{}, err
		}
		return antigravityOutput{schema: schema}, nil
	default:
		return antigravityOutput{}, errUnsupported
	}
}

func antigravityToolOutput(choice string, tools []runtime.Tool) (antigravityOutput, error) {
	if len(tools) == 0 || len(tools) > clienttools.ForBackend(runtime.KindAntigravity).MaxFunctions {
		return antigravityOutput{}, ErrRequest
	}
	var forced string
	if choice != "auto" && choice != "required" {
		var ok bool
		forced, ok = clienttools.ParseNamedChoice(choice)
		if !ok {
			return antigravityOutput{}, ErrRequest
		}
	}
	out := antigravityOutput{tools: &clienttools.Registry{}, allowText: choice == "auto"}
	branches := make([]map[string]any, 0, len(tools)+1)
	if out.allowText {
		branches = append(branches, antigravityObjectSchema(map[string]any{
			"content": map[string]string{"type": "string", "description": "The assistant's reply when no function is needed."},
		}, "content"))
	}
	seen := make(map[string]bool, len(tools))
	inputBytes := 0
	for _, tool := range tools {
		f := tool.Function
		if tool.Type != "function" || strings.TrimSpace(f.Name) == "" || seen[f.Name] {
			return antigravityOutput{}, ErrRequest
		}
		inputBytes += len(f.Name) + len(f.Description) + len(f.Parameters)
		if inputBytes > maxPromptBytes {
			return antigravityOutput{}, cliprocess.ErrRequestTooLarge
		}
		seen[f.Name] = true
		if forced != "" && f.Name != forced {
			continue
		}
		schema := f.Parameters
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object","additionalProperties":false}`)
		}
		// The tool's subschema now lives inside the output envelope, where a
		// root-relative reference would resolve against a different document.
		if err := validateAntigravitySchema(schema, false); err != nil {
			return antigravityOutput{}, err
		}
		if err := out.tools.Register(clienttools.Identity{Kind: tool.Type, Name: f.Name}, tool); err != nil {
			return antigravityOutput{}, ErrRequest
		}
		call := antigravityObjectSchema(map[string]any{
			"name":      map[string]any{"type": "string", "enum": []string{f.Name}},
			"arguments": schema,
		}, "name", "arguments")
		call["description"] = f.Description
		branches = append(branches, antigravityObjectSchema(map[string]any{"tool_call": call}, "tool_call"))
	}
	if len(out.tools.Tools()) == 0 {
		return antigravityOutput{}, ErrRequest
	}
	var schema map[string]any
	if len(branches) == 1 {
		schema = branches[0]
	} else {
		schema = map[string]any{"type": "object", "anyOf": branches}
	}
	encoded, err := json.Marshal(schema)
	if len(encoded) > maxPromptBytes {
		return antigravityOutput{}, cliprocess.ErrRequestTooLarge
	}
	if err != nil {
		return antigravityOutput{}, ErrRequest
	}
	out.schema = encoded
	return out, nil
}

func antigravityObjectSchema(properties map[string]any, required ...string) map[string]any {
	return map[string]any{
		"type": "object", "properties": properties, "required": required, "additionalProperties": false,
	}
}

func isJSONObject(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '{' && json.Valid(trimmed)
}

func validateAntigravitySchema(schema json.RawMessage, allowLocalRefs bool) error {
	if len(schema) > maxPromptBytes {
		return cliprocess.ErrRequestTooLarge
	}
	if !isJSONObject(schema) {
		return ErrRequest
	}
	var parsed map[string]any
	decoder := json.NewDecoder(bytes.NewReader(schema))
	decoder.UseNumber()
	if decoder.Decode(&parsed) != nil {
		return ErrRequest
	}
	if hasUnsupportedSchemaRef(parsed, allowLocalRefs) {
		return errUnsupported
	}
	return nil
}

func hasUnsupportedSchemaRef(value any, allowLocalRefs bool) bool {
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			if ref, ok := child.(string); ok && (key == "$ref" || key == "$dynamicRef") {
				if !allowLocalRefs || !strings.HasPrefix(ref, "#") {
					return true
				}
			}
			if hasUnsupportedSchemaRef(child, allowLocalRefs) {
				return true
			}
		}
	case []any:
		for _, child := range value {
			if hasUnsupportedSchemaRef(child, allowLocalRefs) {
				return true
			}
		}
	}
	return false
}

func addAntigravityToolHistory(entry *transcriptEntry, message runtime.ChatMessage) error {
	if (entry.Role == "tool") != (strings.TrimSpace(message.ToolCallID) != "") ||
		entry.Role != "assistant" && len(message.ToolCalls) > 0 {
		return ErrRequest
	}
	entry.ToolCallID = message.ToolCallID
	for _, call := range message.ToolCalls {
		args := json.RawMessage(call.Function.Arguments)
		if call.Type != "function" || call.ID == "" || call.Function.Name == "" || !isJSONObject(args) {
			return ErrRequest
		}
		entry.ToolCalls = append(entry.ToolCalls, transcriptToolCall{ID: call.ID, Name: call.Function.Name, Arguments: args})
	}
	return nil
}

func (out antigravityOutput) reply(raw json.RawMessage) (runtime.ChatEvent, error) {
	if out.tools == nil {
		if !isJSONObject(raw) {
			return runtime.ChatEvent{}, ErrProtocol
		}
		return runtime.ChatEvent{Delta: runtime.ChatMessageDelta{Content: string(raw)}}, nil
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(raw, &envelope) != nil || len(envelope) != 1 {
		return runtime.ChatEvent{}, ErrProtocol
	}
	if text, ok := envelope["content"]; out.allowText && ok {
		var content *string
		if json.Unmarshal(text, &content) != nil || content == nil {
			return runtime.ChatEvent{}, ErrProtocol
		}
		return runtime.ChatEvent{Delta: runtime.ChatMessageDelta{Content: *content}}, nil
	}
	var call struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(envelope["tool_call"], &call) != nil || !isJSONObject(call.Arguments) {
		return runtime.ChatEvent{}, ErrProtocol
	}
	if _, ok := out.tools.Lookup(call.Name); !ok {
		return runtime.ChatEvent{}, ErrProtocol
	}
	return runtime.ChatEvent{
		Delta: runtime.ChatMessageDelta{ToolCalls: []runtime.ToolCallDelta{{
			ID:       "call_" + randomHex(),
			Type:     "function",
			Function: out.workspace.Restore(call.Name, call.Arguments),
		}}},
		FinishReason: "tool_calls",
	}, nil
}
