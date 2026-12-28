package runtime

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"
)

// Keep only fixed categories. JSON errors can contain private keys and values.
type claudeFilterReason string

func (r claudeFilterReason) Error() string { return string(r) }

// ClaudeFilterReason returns a log-safe category for a local ForClaudeCLI rejection.
func ClaudeFilterReason(err error) string {
	var reason claudeFilterReason
	if errors.As(err, &reason) {
		return string(reason)
	}
	return ""
}

func rejectClaudeDocument(reason claudeFilterReason) (MessagesRequest, error) {
	return MessagesRequest{}, &RuntimeError{Code: ErrorCapability, Message: "capability_rejected: unsupported Claude Messages request", Cause: reason}
}

var claudeKeySeparators = strings.NewReplacer("_", "", "-", "", ".", "", " ", "")
var claudeBetaName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,127}$`)

// A classifier's session rule root is a directory, not a session ID.
// Match the client's path syntax independently of the gateway's OS.
// 安全策略的 session 规则根目录使用客户端路径语法，与网关操作系统无关。
var claudeRuleRoot = regexp.MustCompile(`^(?:/|[a-zA-Z]:[\\/])[^\x00-\x1f]*$`)

// Artifact tool settings are grouped under "session", for the current turn and
// for earlier ones. The object carries feature flags, not a session ID.
// Artifact 工具的设置归在 "session" 对象下，本轮和历史回合都可能携带。它是功能开关，不是会话标识。
var claudeArtifactSession = regexp.MustCompile(`^/safeguards/0/classifier_context/(?:prior_turn_context/[0-9]+/context/)?artifacts/session$`)

// ForClaudeCLI removes caller context before dispatch and again at the process
// boundary. The original request remains available for other runtime kinds.
// ForClaudeCLI 在隧道发送前和进程启动前分别隔离调用方信息，不修改其他候选使用的原始请求。
func (r MessagesRequest) ForClaudeCLI() (MessagesRequest, error) {
	r.Headers = nil // No arbitrary Anthropic-* extensions, including newly introduced ones.
	if r.ValidateProtocol() != nil {
		return rejectClaudeDocument("invalid_protocol_selectors")
	}
	if r.APIVersion != "" {
		if _, err := time.Parse(time.DateOnly, r.APIVersion); err != nil {
			return rejectClaudeDocument("invalid_api_version")
		}
	}
	for feature := range strings.SplitSeq(r.BetaFeatures, ",") {
		if r.BetaFeatures != "" && !claudeBetaName.MatchString(strings.TrimSpace(feature)) {
			return rejectClaudeDocument("invalid_beta_name")
		}
	}
	// jsontext rejects duplicate (including escaped) names and avoids decoding
	// numbers to float64. Reuse the original bytes if no member was removed.
	d := jsontext.NewDecoder(bytes.NewBuffer(r.JSON))
	var buf bytes.Buffer
	f := claudeDocumentFilter{raw: r.JSON, in: d, out: jsontext.NewEncoder(&buf), native: r.Native}
	if d.PeekKind() != '{' {
		return rejectClaudeDocument("invalid_document")
	}
	if err := f.copyValue(claudeDocument); err != nil {
		if reason, ok := err.(claudeFilterReason); ok {
			return rejectClaudeDocument(reason)
		}
		if errors.Is(err, jsontext.ErrDuplicateName) {
			return rejectClaudeDocument("duplicate_key")
		}
		return rejectClaudeDocument("invalid_document")
	}
	if d.SkipValue() != io.EOF {
		return rejectClaudeDocument("invalid_document")
	}
	if f.changed {
		r.JSON = bytes.TrimSpace(buf.Bytes())
	}
	return r, nil
}

type claudeDocumentFilter struct {
	raw             []byte
	in              *jsontext.Decoder
	out             *jsontext.Encoder
	native, changed bool
}

func (f *claudeDocumentFilter) copyToken() error {
	tok, err := f.in.ReadToken()
	if err != nil {
		return err
	}
	return f.out.WriteToken(tok)
}

// Only descend into protocol-defined locations. A nested field called tools
// or format must not by itself turn off privacy checks for its descendants.
// 仅在协议定义的位置识别工具和结构化输出，避免同名嵌套字段绕过隐私检查。
type claudeScope uint8

const (
	claudeFields claudeScope = iota
	claudeDocument
	claudeMessages
	claudeMessage
	claudeBlocks
	claudeBlock
	claudeToolChange
	claudeTools
	claudeTool
	claudePinnedTools
	claudeToolDefinition
	claudeMCPConfigs
	claudeMCPOptions
	claudeOutputConfig
	claudeOutputFormat
	claudePolicy
	claudePayload
)

func (scope claudeScope) element() claudeScope {
	switch scope {
	case claudeMessages:
		return claudeMessage
	case claudeBlocks:
		return claudeBlock
	case claudeTools:
		return claudeTool
	case claudePinnedTools:
		return claudeToolDefinition
	case claudePolicy:
		return claudePolicy
	}
	return claudeFields
}

func (scope claudeScope) member(key string, object []byte) claudeScope {
	switch scope {
	case claudeDocument:
		switch key {
		case "messages":
			return claudeMessages
		case "tools":
			return claudeTools
		case "output_config":
			return claudeOutputConfig
		case "output_format":
			return claudeOutputFormat
		case "safeguards":
			return claudePolicy
		}
	case claudeMessage:
		if key == "content" {
			return claudeBlocks
		}
	case claudeBlock:
		switch key {
		case "input":
			switch claudeObjectType(object) {
			case "tool_use", "server_tool_use", "mcp_tool_use":
				return claudePayload
			}
		case "tool":
			switch claudeObjectType(object) {
			case "tool_addition", "tool_removal":
				return claudeToolChange
			}
		}
	case claudeToolChange:
		if key == "definition" && claudeObjectType(object) == "tool_definition" {
			return claudeToolDefinition
		}
	case claudeTool:
		if (key == "configs" || key == "tools") && claudeObjectType(object) == "mcp_toolset" {
			if key == "configs" {
				return claudeMCPConfigs
			}
			return claudePinnedTools
		}
		fallthrough
	case claudeToolDefinition:
		if key == "input_schema" || key == "input_examples" {
			return claudePayload
		}
	case claudeOutputConfig:
		if key == "format" {
			return claudeOutputFormat
		}
	case claudeOutputFormat:
		if key == "schema" {
			return claudePayload
		}
	case claudePolicy:
		return claudePolicy
	}
	return claudeFields
}

func (f *claudeDocumentFilter) copyValue(scope claudeScope) error {
	if scope == claudePayload {
		value, err := f.in.ReadValue()
		if err != nil {
			return err
		}
		return f.out.WriteValue(value)
	}
	kind := f.in.PeekKind()
	if kind != '[' && kind != '{' {
		return f.copyToken()
	}
	if err := f.copyToken(); err != nil {
		return err
	}
	if kind == '[' {
		for f.in.PeekKind() != ']' {
			if err := f.copyValue(scope.element()); err != nil {
				return err
			}
		}
	} else {
		objectStart := f.in.InputOffset() - 1
		for f.in.PeekKind() != '}' {
			if err := f.copyMember(scope, objectStart); err != nil {
				return err
			}
		}
	}
	return f.copyToken()
}

func (f *claudeDocumentFilter) copyMember(scope claudeScope, objectStart int64) error {
	name, err := f.in.ReadToken()
	if err != nil {
		return err
	}
	key := name.String()
	// For names matching private fields, allow only documented MCP booleans.
	// 与隐私字段同名的工具只保留协议规定的布尔选项。
	if scope == claudeMCPOptions {
		kind := f.in.PeekKind()
		if (key != "enabled" && key != "defer_loading") || (kind != 't' && kind != 'f') {
			f.changed = true
			return f.in.SkipValue()
		}
	}
	if clientContextField(key) {
		if scope == claudeMCPConfigs && f.in.PeekKind() == '{' {
			if err := f.out.WriteToken(name); err != nil {
				return err
			}
			return f.copyValue(claudeMCPOptions)
		}
		// Never silently rewrite an opaque safety policy.
		if scope == claudePolicy {
			if key == "session" && f.in.StackPointer() == "/safeguards/0/classifier_context/rule_roots/session" {
				path, err := f.in.ReadToken()
				if err != nil || path.Kind() != '"' || !claudeRuleRoot.MatchString(path.String()) {
					return claudeFilterReason("safeguards_rule_roots_session")
				}
				if err := f.out.WriteToken(jsontext.String(key)); err != nil {
					return err
				}
				return f.out.WriteToken(path)
			}
			// Members of the object still pass through the policy checks.
			// 对象内的字段继续执行策略检查。
			if key == "session" && f.in.PeekKind() == '{' && claudeArtifactSession.MatchString(string(f.in.StackPointer())) {
				if err := f.out.WriteToken(jsontext.String(key)); err != nil {
					return err
				}
				return f.copyValue(claudePolicy)
			}
			return claudeFilterReason("safeguards_client_context")
		}
		f.changed = true
		if scope == claudeDocument && !f.native && key == "metadata" {
			return f.copyChatMarker()
		}
		return f.in.SkipValue()
	}
	if scope == claudeDocument && !claudeInferenceField(key) {
		return claudeFilterReason("unknown_top_level_field")
	}
	if err := f.out.WriteToken(name); err != nil {
		return err
	}

	return f.copyValue(scope.member(key, f.raw[objectStart:]))
}

// Type can follow the payload. Match the exact key, unlike struct decoding
// which would also accept "Type". The main decoder checks duplicate keys.
func claudeObjectType(raw []byte) string {
	d := jsontext.NewDecoder(bytes.NewReader(raw))
	if _, err := d.ReadToken(); err != nil {
		return ""
	}
	for d.PeekKind() == '"' {
		name, err := d.ReadToken()
		if err != nil {
			return ""
		}
		if name.String() == "type" {
			if t, err := d.ReadToken(); err == nil && t.Kind() == '"' {
				return t.String()
			}
			return ""
		}
		if d.SkipValue() != nil {
			return ""
		}
	}
	return ""
}

// Only the compatibility bridge uses this boolean for tool continuation.
func (f *claudeDocumentFilter) copyChatMarker() error {
	value, err := f.in.ReadValue()
	if err != nil {
		return err
	}
	var marker struct {
		Chat bool `json:"aisw_chat_completions"`
	}
	if json.Unmarshal(value, &marker) != nil || !marker.Chat {
		return nil
	}
	if err := f.out.WriteToken(jsontext.String("metadata")); err != nil {
		return err
	}
	return f.out.WriteValue([]byte(`{"aisw_chat_completions":true}`))
}

// Only reviewed inference fields may enter CLAUDE_CODE_EXTRA_BODY. inference_geo
// selects the processing region, not the caller's location.
func claudeInferenceField(key string) bool {
	switch key {
	case "model", "messages", "system", "max_tokens", "stream", "stop_sequences",
		"temperature", "top_p", "top_k", "tools", "tool_choice", "thinking",
		"output_config", "output_format", "cache_control", "container", "context_management",
		"inference_geo", "mcp_servers", "service_tier", "speed", "safeguards", "compaction":
		return true
	}
	return false
}

func clientContextField(name string) bool {
	key := strings.ToLower(claudeKeySeparators.Replace(name))
	if key == "xff" {
		return true
	}
	// Proxy attributes can also appear as JSON keys, including in classifier
	// context. Match the entire client metadata family for common edge proxies.
	// 代理附带的客户端属性也可能出现在 JSON 及策略中，统一处理这些字段。
	for _, prefix := range []string{"http", "anthropic", "x", "original"} {
		key = strings.TrimPrefix(key, prefix)
	}
	for _, prefix := range []string{"cfip", "cfconnectingip", "cloudfrontviewer", "vercelip", "envoyexternal"} {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	switch key {
	case "user", "client", "device", "userid", "useragent", "clientid", "deviceid", "usercontext", "clientcontext", "devicecontext",
		"promptcachekey", "session", "clientenv", "userenv", "clientenvironment", "userenvironment", "sessioncontext",
		"clientinfo", "deviceinfo", "userinfo", "requestheaders", "clientheaders", "forwardedfor",
		"trueclientip", "fastlyclientip", "clusterclientip", "cfvisitor":
		return true
	}
	for _, prefix := range []string{"cf", "forwarded", "end", "user", "client", "request", "device", "remote", "source", "real", "origin", "public", "external", "geoip", "geo"} {
		if strings.HasPrefix(key, prefix) && key != prefix {
			key = strings.TrimPrefix(key, prefix)
		}
	}
	switch key {
	case "metadata", "ip", "ipaddress", "ipv4", "ipv6", "addr", "address", "forwarded", "forwardedfor",
		"timezone", "timezoneid", "timezoneoffset", "tz", "tzoffset", "utcoffset", "locale", "locales", "acceptlanguage",
		"lang", "language", "languages", "languagecode", "preferredlanguage", "preferredlanguages",
		"location", "geolocation", "geo", "geoip", "coordinates", "gps", "latitude", "longitude",
		"lat", "lon", "lng", "city", "cityname", "country", "countrycode", "countryname", "countryisocode",
		"region", "regionname", "regioncode", "postalcode", "zipcode",
		"sessionid", "accountid", "fingerprint":
		return true
	}
	return false
}
