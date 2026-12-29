package claudecode

import (
	"bytes"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
)

// toolSchema is the part of a tool's JSON schema that decides whether two
// spellings of an argument mean the same thing.
// toolSchema 是工具 JSON schema 中用于判断两种参数写法是否同义的部分。
type toolSchema struct {
	Type       json.RawMessage        `json:"type"`
	Properties map[string]*toolSchema `json:"properties"`
	Required   []string               `json:"required"`
	Items      json.RawMessage        `json:"items"`
	Default    json.RawMessage        `json:"default"`
}

// normalizedToolInput renders input so that arguments meaning the same call
// compare equal. A client parses the model's arguments and serializes them
// again, and may first fit them to the schema, so what it sends back can differ
// from what the model wrote without any edit: a number spelled differently
// (1.0 and 1), a scalar in the declared type ("42" and 42), an optional null
// left out, or a declared default filled in. Any other difference remains one.
//
// normalizedToolInput 渲染 input，使含义相同的调用参数比较相等。客户端会解析模型给出的参数再
// 重新序列化，还可能先按 schema 调整，因此即使没有修改，送回的内容也可能与模型所写不同：数字
// 写法不同（1.0 与 1）、标量改为声明的类型（"42" 与 42）、省略可选的 null，或补上声明的默认值。
// 其他差异一律保留。
func normalizedToolInput(name string, input json.RawMessage, tools []bridgeTool) json.RawMessage {
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.UseNumber()
	var args map[string]any
	if decoder.Decode(&args) != nil || args == nil {
		return input
	}
	var schema *toolSchema
	for _, tool := range tools {
		if tool.Name == name {
			_ = json.Unmarshal(tool.InputSchema, &schema)
			break
		}
	}
	result, err := json.Marshal(normalizeArgument(args, schema))
	if err != nil {
		return input
	}
	return result
}

func normalizeArgument(value any, schema *toolSchema) any {
	declared := ""
	if schema != nil {
		_ = json.Unmarshal(schema.Type, &declared) // a type list declares no single type / 类型列表不算单一声明
	}
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			var property *toolSchema
			if schema != nil {
				property = schema.Properties[key]
			}
			if item == nil && property.rejectsNull() && !slices.Contains(schema.Required, key) {
				continue
			}
			out[key] = normalizeArgument(item, property)
		}
		if schema != nil {
			for key, property := range schema.Properties {
				if _, exists := out[key]; exists || property == nil || len(property.Default) == 0 {
					continue
				}
				var value any
				decoder := json.NewDecoder(bytes.NewReader(property.Default))
				decoder.UseNumber()
				if decoder.Decode(&value) == nil {
					out[key] = normalizeArgument(value, property)
				}
			}
		}
		return out
	case []any:
		var items *toolSchema
		if schema != nil {
			_ = json.Unmarshal(schema.Items, &items)
		}
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = normalizeArgument(item, items)
		}
		return out
	case json.Number:
		if declared == "string" {
			return string(normalizeNumber(v))
		}
		return normalizeNumber(v)
	case bool:
		if declared == "string" {
			return strconv.FormatBool(v)
		}
	case string:
		text := strings.TrimSpace(v)
		switch declared {
		case "number", "integer":
			if json.Valid([]byte(text)) && strings.ContainsAny(text[:1], "-0123456789") {
				return normalizeNumber(json.Number(text))
			}
		case "boolean":
			switch strings.ToLower(text) {
			case "true":
				return true
			case "false":
				return false
			}
		}
	}
	return value
}

// normalizeNumber spells n as the double it denotes, which is all a JavaScript
// client can send back.
// normalizeNumber 把 n 写成它所表示的双精度数，JavaScript 客户端只能送回这个精度。
func normalizeNumber(n json.Number) json.Number {
	f, err := n.Float64()
	if err != nil || math.IsInf(f, 0) {
		return n
	}
	if f == 0 {
		return "0" // also -0 / 包括 -0
	}
	text, err := json.Marshal(f)
	if err != nil {
		return n
	}
	return json.Number(text)
}

// rejectsNull reports whether s names a type and that type is not null.
// rejectsNull 报告 s 是否声明了类型且其中不含 null。
func (s *toolSchema) rejectsNull() bool {
	return s != nil && len(s.Type) > 0 && !bytes.Contains(s.Type, []byte(`"null"`))
}

// inputField digests one top-level argument, to say how a changed input
// differs without keeping any of it.
// inputField 是一个顶层参数的摘要，用于说明参数如何变化而不保留其内容。
type inputField struct {
	kind         byte
	whole, words [8]byte // words ignores whitespace in a string / words 忽略字符串中的空白
}

func inputFields(input json.RawMessage) map[[8]byte]inputField {
	var args map[string]json.RawMessage
	if json.Unmarshal(input, &args) != nil || len(args) == 0 {
		return nil
	}
	out := make(map[[8]byte]inputField, len(args))
	for name, value := range args {
		field := inputField{kind: value[0], whole: shortDigest(value)}
		if field.kind == 'f' {
			field.kind = 't'
		}
		if field.kind == '-' || (field.kind >= '0' && field.kind <= '9') {
			field.kind = '0'
		}
		var text string
		if json.Unmarshal(value, &text) == nil {
			field.words = shortDigest(strings.Fields(text))
		}
		out[shortDigest(name)] = field
	}
	return out
}

// compareInput classifies how two inputs differ: fields added or removed, or a
// shared field whose type, whitespace only, or value changed.
// compareInput 归类两份参数的差异：字段增加或减少，或共有字段的类型、仅空白、取值发生变化。
func compareInput(want, got map[[8]byte]inputField) []string {
	var out []string
	add := func(change string) {
		if !slices.Contains(out, change) {
			out = append(out, change)
		}
	}
	for name, a := range want {
		b, ok := got[name]
		switch {
		case !ok:
			add("tool_input_removed")
		case a.whole == b.whole:
		case a.kind != b.kind:
			add("tool_input_type")
		case a.kind == '"' && a.words == b.words:
			add("tool_input_whitespace")
		default:
			add("tool_input_value")
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			add("tool_input_added")
		}
	}
	return out
}
