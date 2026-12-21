package clienttools

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"AIServeWeave/common/runtime"
)

// Identity is the caller-visible identity before any flattening or aliasing.
// 工具身份由协议类型、命名空间和原名共同决定。
type Identity struct {
	Kind, Namespace, Name string
}

// Registry is built once per request. The ordered slice is the model's tool
// list, and both directions refer to the same entries. Never share across turns.
// 每次请求独立建立双向索引，保留首次声明顺序，不跨会话缓存。
type Registry struct {
	entries []runtime.Tool
	names   map[Identity]string
	byName  map[string]registration
}

type registration struct {
	id  Identity
	pos int
}

func (r *Registry) Tools() []runtime.Tool { return r.entries }
func (r *Registry) Lookup(name string) (Identity, bool) {
	entry, ok := r.byName[name]
	return entry.id, ok
}
func (r *Registry) Name(id Identity) string { return r.names[id] }

// Register coalesces equal definitions, but never silently replaces a schema
// or resolves a collision between two different callers by declaration order.
func (r *Registry) Register(id Identity, tool runtime.Tool) error {
	name := tool.Function.Name
	if r.names == nil {
		r.names = make(map[Identity]string)
		r.byName = make(map[string]registration)
	}
	if prior, found := r.byName[name]; found {
		t := r.entries[prior.pos]
		if prior.id != id || t.Type != tool.Type || t.Function.Description != tool.Function.Description || !SameJSON(t.Function.Parameters, tool.Function.Parameters) {
			return errors.New("conflicting tool names, types or definitions")
		}
		return nil
	}
	if _, ok := r.names[id]; ok {
		return errors.New("tool identity has more than one backend name")
	}
	r.names[id] = name
	r.byName[name] = registration{id: id, pos: len(r.entries)}
	r.entries = append(r.entries, tool)
	return nil
}

// SameJSON compares object keys irrespective of order without rounding large integers.
func SameJSON(a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	if !json.Valid(a) || !json.Valid(b) {
		return false
	}
	decode := func(raw json.RawMessage) any {
		var v any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		_ = dec.Decode(&v)
		return v
	}
	return reflect.DeepEqual(decode(a), decode(b))
}

// UniqueFunctions is for normalized front doors. Backends still validate
// untrusted tunnel requests and reject duplicate registrations.
func UniqueFunctions(tools []runtime.Tool) ([]runtime.Tool, error) {
	if len(tools) < 2 {
		return tools, nil
	}
	var r Registry
	for _, t := range tools {
		if err := r.Register(Identity{Kind: t.Type, Name: t.Function.Name}, t); err != nil {
			return nil, err
		}
	}
	return r.Tools(), nil
}

// FreeName keeps real client names ahead of generated aliases. The calling
// adapter provides an ASCII candidate that already meets its backend's rules.
func (r *Registry) FreeName(candidate string, limit int, reserved map[string]bool) string {
	if _, ok := r.Lookup(candidate); !ok && !reserved[candidate] {
		return candidate
	}
	for i := 1; ; i++ {
		suffix := "_" + strconv.Itoa(i)
		stem := candidate
		if limit > 0 && len(stem)+len(suffix) > limit {
			if len(suffix) >= limit {
				return ""
			}
			stem = stem[:limit-len(suffix)]
		}
		name := stem + suffix
		if _, ok := r.Lookup(name); !ok && !reserved[name] {
			return name
		}
	}
}

// BackendNames preclaims native names before allocating aliases in a stable
// order. Adapters use Name and iterate the original slice for wire order.
func BackendNames(tools []runtime.Tool, preferred func(string) string, limit int) (Registry, error) {
	var r Registry
	var aliased []runtime.Tool
	for _, tool := range tools {
		n := tool.Function.Name
		if preferred(n) != n {
			aliased = append(aliased, tool)
			continue
		}
		if err := r.Register(Identity{Kind: tool.Type, Name: n}, tool); err != nil {
			return Registry{}, err
		}
	}
	slices.SortFunc(aliased, func(a, b runtime.Tool) int { return strings.Compare(a.Function.Name, b.Function.Name) })
	for _, tool := range aliased {
		n := tool.Function.Name
		tool.Function.Name = r.FreeName(preferred(n), limit, nil)
		if tool.Function.Name == "" {
			return Registry{}, errors.New("cannot allocate tool alias")
		}
		if err := r.Register(Identity{Kind: tool.Type, Name: n}, tool); err != nil {
			return Registry{}, err
		}
	}
	return r, nil
}
