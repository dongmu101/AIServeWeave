package agentconfig

// InlineKey redacts local YAML credentials in formatted diagnostics.
// InlineKey 在格式化诊断信息时隐藏 YAML 中的明文凭据。
type InlineKey string

func (InlineKey) String() string   { return "[redacted]" }
func (InlineKey) GoString() string { return "[redacted]" }
