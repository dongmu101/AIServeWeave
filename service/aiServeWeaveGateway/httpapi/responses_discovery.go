package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"AIServeWeave/common/clienttools"
	"AIServeWeave/common/runtime"
)

// Search markers are private to Responses parsing and the tenant's stored
// conversation. Never interpret ordinary function results as declarations.
// 仅显式的客户端搜索结果可加载工具，普通函数结果始终是数据。
const (
	searchCallType       = "tool_search_call"
	searchOutputType     = "tool_search_output"
	searchFailureMessage = "backend returned an incomplete client search call"
	searchParameters     = `{"type":"object","properties":{"query":{"type":"string"}},"required":["query"],"additionalProperties":false}`
)

func validSearchArgs(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && raw[0] == '{' && json.Valid(raw)
}

// A malformed or truncated search must not create a pending tool in storage.
// 未完成的搜索不能作为一次有效调用写入会话历史。
func (obj responseObject) brokenSearch() bool {
	for _, item := range obj.Output {
		if item.Type == searchCallType && item.Status != "completed" {
			return true
		}
	}
	return false
}

func appendSearchItem(out []runtime.ChatMessage, item responsesInputItem) ([]runtime.ChatMessage, error) {
	if item.Execution != "client" || strings.TrimSpace(item.CallID) == "" || item.Status != "" && item.Status != "completed" {
		return nil, fmt.Errorf("%s requires client execution, call_id and a completed item", item.Type)
	}
	if item.Type == searchCallType {
		if !validSearchArgs(item.Arguments) {
			return nil, errors.New("tool_search_call arguments must be an object")
		}
		out = appendAssistantToolCall(out, item.CallID, "", string(item.Arguments))
		calls := out[len(out)-1].ToolCalls
		calls[len(calls)-1].Type = searchCallType
		return out, nil
	}
	if item.Tools == nil {
		return nil, errors.New("tool_search_output requires a tools array")
	}
	data, err := json.Marshal(item.Tools)
	if err != nil {
		return nil, err
	}
	return append(out, runtime.ChatMessage{Role: "tool", ToolCallID: item.CallID, Name: searchOutputType, Content: string(data)}), nil
}

// searchHistory pairs search calls across a stored prefix and current input.
// Retain declarations for persistence, sending only the loaded names as the
// function result. There is no process-wide tool catalog.
// 搜索调用与结果按 ID 跨轮配对。定义随本租户历史保存，模型只收到已加载名称和实际声明。
func (set *responsesToolset) searchHistory(prefix, own []runtime.ChatMessage) ([]responsesTool, error) {
	var loaded []responsesTool
	calls := map[string]bool{}
	pending := map[string]bool{}
	for _, history := range [][]runtime.ChatMessage{prefix, own} {
		for i := range history {
			m := &history[i]
			for _, call := range m.ToolCalls {
				search := call.Type == searchCallType
				if previous, exists := calls[call.ID]; exists && (search || previous) {
					return nil, errors.New("duplicate tool_search call_id")
				}
				calls[call.ID] = search
				if search {
					pending[call.ID] = true
				}
			}
			if m.Role != "tool" {
				continue
			}
			id := m.ToolCallID
			if m.Name != searchOutputType {
				if calls[id] {
					return nil, errors.New("tool_search_call requires a tool_search_output")
				}
				continue
			}
			if !pending[id] {
				return nil, errors.New("tool_search_output requires a matching preceding client search")
			}
			delete(pending, id)
			var tools []responsesTool
			if json.Unmarshal([]byte(m.Content), &tools) != nil || tools == nil {
				return nil, errors.New("invalid stored tool_search_output")
			}
			names := []string{}
			for _, t := range tools {
				if t.Type == "namespace" {
					if strings.TrimSpace(t.Name) == "" || len(t.Tools) == 0 || t.Execution != "" {
						return nil, errors.New("invalid tool_search_output namespace")
					}
					for _, child := range t.Tools {
						if err := validDiscoveredTool(child); err != nil {
							return nil, err
						}
						names = append(names, clienttools.QualifiedName(t.Name, child.Name))
					}
				} else {
					if err := validDiscoveredTool(t); err != nil {
						return nil, err
					}
					names = append(names, t.Name)
				}
			}
			loaded = append(loaded, tools...)
			if set.searchResults == nil {
				set.searchResults = make(map[string]string)
			}
			set.searchResults[id] = m.Content
			result, _ := json.Marshal(names)
			m.Name = ""
			m.Content = string(result)
		}
	}
	if len(pending) > 0 {
		return nil, errors.New("missing tool_search_output for client search")
	}
	return loaded, nil
}

func validDiscoveredTool(t responsesTool) error {
	if (t.Type != "function" && t.Type != "custom") || strings.TrimSpace(t.Name) == "" || len(t.Tools) > 0 || t.Execution != "" {
		return errors.New("tool_search_output supports named client functions and custom tools only")
	}
	if len(t.Parameters) > 0 && !validObjectParameters(t.Parameters) {
		return errors.New("invalid discovered tool parameters")
	}
	return nil
}

func validObjectParameters(raw json.RawMessage) bool {
	var schema struct {
		Type       any
		Properties map[string]json.RawMessage
		Required   []string
	}
	return validSearchArgs(raw) && json.Unmarshal(raw, &schema) == nil && clienttools.AllowsObject(schema.Type)
}

// Store only typed search items. On replay choose the current alias again,
// since the search result itself can introduce a function named tool_search.
func (set responsesToolset) storedMessage(m runtime.ChatMessage) runtime.ChatMessage {
	if m.Role == "tool" {
		if data, ok := set.searchResults[m.ToolCallID]; ok {
			m.Name = searchOutputType
			m.Content = data
		}
	}
	if m.Role == "assistant" && len(m.ToolCalls) > 0 && set.searchName != "" {
		m.ToolCalls = slices.Clone(m.ToolCalls)
		for i, c := range m.ToolCalls {
			if c.Function.Name == set.searchName {
				m.ToolCalls[i].Type = searchCallType
				m.ToolCalls[i].Function.Name = ""
			}
		}
	}
	return m
}

type responseDeclarations struct {
	set         responsesToolset
	search      *responsesTool
	definitions map[string]responsesTool
	active      map[string]bool
}

func responsesTools(in []responsesTool, prefix, own []runtime.ChatMessage) (responsesToolset, error) {
	d := responseDeclarations{definitions: make(map[string]responsesTool), active: make(map[string]bool)}
	loaded, err := d.set.searchHistory(prefix, own)
	if err != nil {
		return responsesToolset{}, err
	}
	for _, t := range in {
		if err = d.add("", t, false); err != nil {
			return responsesToolset{}, err
		}
	}
	for _, t := range loaded {
		if err = d.add("", t, true); err != nil {
			return responsesToolset{}, err
		}
	}
	if d.search != nil || len(d.set.searchResults) > 0 {
		reserved := map[string]bool{}
		for _, history := range [][]runtime.ChatMessage{prefix, own} {
			for _, m := range history {
				for _, call := range m.ToolCalls {
					if call.Type != searchCallType {
						reserved[call.Function.Name] = true
					}
				}
			}
		}
		name := d.set.registry.FreeName("tool_search", 64, reserved)
		for _, history := range [][]runtime.ChatMessage{prefix, own} {
			for _, m := range history {
				for i, c := range m.ToolCalls {
					if c.Type == searchCallType {
						m.ToolCalls[i].Type = "function"
						m.ToolCalls[i].Function.Name = name
					}
				}
			}
		}
		d.set.searchName = name
		if d.search != nil {
			def := clienttools.Function(name, d.search.Description, d.search.Parameters)
			if err = d.set.registry.Register(clienttools.Identity{Kind: "tool_search", Name: "tool_search"}, def); err != nil {
				return responsesToolset{}, err
			}
			d.active[name] = true
		}
	}
	for _, t := range d.set.registry.Tools() {
		if d.search == nil || d.active[t.Function.Name] {
			d.set.tools = append(d.set.tools, t)
		} else {
			if d.set.deferred == nil {
				d.set.deferred = map[string]bool{}
			}
			d.set.deferred[t.Function.Name] = true
		}
	}
	return d.set, nil
}

func (d *responseDeclarations) add(namespace string, t responsesTool, loaded bool) error {
	if t.Strict != nil && *t.Strict {
		d.set.strict = true
	}
	switch t.Type {
	case "namespace":
		if namespace != "" {
			return errors.New("a namespace tool cannot be nested inside another namespace")
		}
		if strings.TrimSpace(t.Name) == "" {
			return errors.New(`a "namespace" tool requires "name"`)
		}
		for _, child := range t.Tools {
			child.DeferLoading = child.DeferLoading || t.DeferLoading
			if err := d.add(t.Name, child, loaded); err != nil {
				return err
			}
		}
		return nil
	case "tool_search":
		if namespace != "" || t.Execution != "client" || t.Name != "" || len(t.Tools) > 0 || t.DeferLoading {
			return errors.New("only top-level client tool_search is supported")
		}
		if t.Description == "" {
			t.Description = "Search the client's deferred tools. Use the returned tools on the next turn."
		}
		if len(t.Parameters) == 0 {
			t.Parameters = json.RawMessage(searchParameters)
		}
		if !validObjectParameters(t.Parameters) {
			return errors.New("tool_search parameters must describe an object")
		}
		if prior := d.search; prior != nil && (prior.Description != t.Description || (prior.Strict != nil && *prior.Strict) != (t.Strict != nil && *t.Strict) || !clienttools.SameJSON(prior.Parameters, t.Parameters)) {
			return errors.New("conflicting tool_search declarations")
		}
		d.search = &t
		return nil
	case "function", "custom", "local_shell":
		if t.Type == "local_shell" {
			if namespace != "" {
				return errors.New("local_shell cannot be namespaced")
			}
			t.Name = localShellToolName
			t.Description = "Run a shell command on the user's machine and return its output."
			t.Parameters = localShellParameters
		}
		if strings.TrimSpace(t.Name) == "" {
			return fmt.Errorf(`a %q tool requires "name"`, t.Type)
		}
		id := clienttools.Identity{Kind: t.Type, Namespace: namespace, Name: t.Name}
		name := clienttools.QualifiedName(namespace, t.Name)
		if prior, ok := d.definitions[name]; ok {
			if (prior.Strict != nil && *prior.Strict) != (t.Strict != nil && *t.Strict) || !clienttools.SameJSON(prior.Format, t.Format) || !clienttools.SameJSON(prior.Parameters, t.Parameters) {
				return errors.New("conflicting tool schemas or formats")
			}
		}
		d.definitions[name] = t
		params := t.Parameters
		if t.Type == "custom" {
			params = json.RawMessage(clienttools.CustomParameters)
		}
		if err := d.set.registry.Register(id, clienttools.Function(name, t.Description, params)); err != nil {
			return err
		}
		if loaded || !t.DeferLoading {
			d.active[name] = true
		}
		return nil
	default:
		if isOptionalHostedTool(t.Type) {
			d.set.ignored = append(d.set.ignored, t.Type)
			return nil
		}
		return fmt.Errorf("tool type %q is not supported by this gateway", t.Type)
	}
}
