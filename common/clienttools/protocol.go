// Package clienttools translates caller tools without executing them.
// The original client owns execution, approval and the returned result.
// clienttools 只转换调用方工具。执行、授权和结果均由客户端负责。
package clienttools

import (
	"encoding/json"
	"slices"
	"strings"

	"AIServeWeave/common/runtime"
)

// QualifiedName is shared by declarations, named choices and history. MCP
// namespaces may already end in the separator. Never split a flattened name
// to guess its origin: a client may also declare that exact top-level name.
// 声明、指定工具和历史使用同一种限定名。返回时须按声明还原，不能反向拆分猜测。
func QualifiedName(namespace, name string) string {
	if namespace == "" {
		return name
	}
	return strings.TrimRight(namespace, "_") + "__" + name
}

// Function preserves the caller's schema. Protocol-specific schema conversion
// and validation stay at the edges.
func Function(name, description string, parameters json.RawMessage) runtime.Tool {
	return runtime.Tool{Type: "function", Function: runtime.FunctionDefinition{Name: name, Description: description, Parameters: parameters}}
}

// AllowsObject checks a decoded JSON Schema "type" field. An omitted type
// or a union containing "object" allows a function argument object.
// 未指定类型或候选类型中包含 object 时，函数可接收对象参数。
func AllowsObject(schemaType any) bool {
	switch t := schemaType.(type) {
	case nil:
		return true
	case string:
		return t == "object"
	case []any:
		return slices.Contains(t, "object")
	default:
		return false
	}
}

// CustomParameters describes the single-string envelope used on the Chat wire.
const CustomParameters = `{"type":"object","properties":{"input":{"type":"string","description":"The raw text input for this tool."}},"required":["input"],"additionalProperties":false}`

// WrapInput preserves freeform text in a JSON function argument.
func WrapInput(input string) string {
	data, _ := json.Marshal(struct {
		Input string `json:"input"`
	}{input})
	return string(data)
}

// UnwrapInput leaves malformed arguments intact for the caller's own parser.
// 未按约定包装的参数交回客户端处理，避免凭空补造输入。
func UnwrapInput(arguments string) string {
	var v struct {
		Input *string `json:"input"`
	}
	if json.Unmarshal([]byte(arguments), &v) == nil && v.Input != nil {
		return *v.Input
	}
	return arguments
}

// NamedChoice encodes the named function choice used in runtime.ChatRequest.
func NamedChoice(name string) string {
	data, _ := json.Marshal(map[string]any{"type": "function", "function": map[string]string{"name": name}})
	return string(data)
}

// ParseNamedChoice only decodes explicit function choices, never auto/none/required.
func ParseNamedChoice(choice string) (string, bool) {
	var c struct {
		Type     string `json:"type"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if json.Unmarshal([]byte(choice), &c) != nil || c.Type != "function" || c.Function.Name == "" {
		return "", false
	}
	return c.Function.Name, true
}
