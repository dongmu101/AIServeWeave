package runtime

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// Probe, health and discovery / 探测、健康检查与模型发现
	defaultProbeTimeout         = 3 * time.Second
	defaultLocalCLIProbeTimeout = 60 * time.Second
	defaultHostedProbeTimeout   = 10 * time.Second
	defaultHealthInterval       = 10 * time.Second
	defaultDiscoveryInterval    = 5 * time.Minute

	// Request deadlines / 请求期限
	defaultRequestTimeout        = 5 * time.Minute
	defaultAPIMartRequestTimeout = 10 * time.Minute
	defaultStreamIdleTimeout     = 60 * time.Second

	// Runtime and account concurrency / 运行时与单账号并发
	defaultMaxConcurrent = 10
	// MaxCLIAccountConcurrency is the per-login ceiling for Claude Code, Codex and Antigravity.
	// MaxCLIAccountConcurrency 是 Claude Code、Codex 和 Antigravity 每个登录目录的并发上限。
	MaxCLIAccountConcurrency = 8
)

// forbiddenConfigHeaders are Config.Headers keys a caller must not set,
// because they are connection-scoped (RFC 7230 §6.1) or would let a config
// silently corrupt the request the runtime builds.
var forbiddenConfigHeaders = map[string]bool{
	"Host":                true,
	"Content-Length":      true,
	"Connection":          true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Te":                  true,
	"Trailer":             true,
}

// Normalize returns a copy of c with zero-value duration and concurrency
// fields filled in with their documented defaults, an empty BaseURL set
// to DefaultBaseURL, and BaseURL's trailing slash trimmed.
// It does not modify c. An explicit negative value on a duration or
// MaxConcurrent is preserved as-is (the documented opt-out of a default),
// and an invalid BaseURL is left unchanged for Validate to reject with a
// clear error rather than normalized away.
//
// Normalize 返回 c 的副本：零值的期限与并发字段填入文档给出的默认值，
// 为空的 BaseURL 填入 DefaultBaseURL，并去掉 BaseURL 末尾的斜杠。它不修改 c。
// 期限或 MaxConcurrent 上显式的负值原样保留（这是文档约定的关闭默认值方式）；
// 无效的 BaseURL 保持不变，交给 Validate 以清晰的错误拒绝，而不是被规整掉。
func (c Config) Normalize() Config {
	n := c

	if n.BaseURL == "" {
		n.BaseURL = DefaultBaseURL(n.Kind)
	}
	n.BaseURL = normalizeBaseURL(n.BaseURL)

	if n.Kind == KindClaudeCodeAgent {
		if n.AgentMode == "" {
			n.AgentMode = AgentModeDocker
		}
		if n.AgentMode == AgentModeDocker && n.AgentImage == "" {
			n.AgentImage = DefaultAgentImage
		}
		if n.AgentMaxTurns == 0 {
			n.AgentMaxTurns = 12
		}
		if n.MaxConcurrent == 0 {
			n.MaxConcurrent = 8
		}
		if n.AgentCollab && n.AgentMaxWorkspaces == 0 {
			n.AgentMaxWorkspaces = 20
		}
		if n.AgentCollab && n.AgentWorkspaceMB == 0 {
			n.AgentWorkspaceMB = 2048
		}
	}
	if n.ProbeTimeout == 0 {
		n.ProbeTimeout = defaultProbeTimeout
		switch {
		case n.Kind.IsLocalCLI():
			// Cold CLI startup and account discovery need more time than an HTTP
			// probe, and a CLI's start-up grows with its local state (Codex reads
			// its whole sessions directory) and slows further on a busy machine.
			// CLI 冷启动和账户发现比 HTTP 探测需要更长时间；CLI 启动耗时还随本地状态
			// 增长（Codex 会读取整个 sessions 目录），机器繁忙时更慢。
			n.ProbeTimeout = defaultLocalCLIProbeTimeout
		case n.Kind.IsHosted():
			// A hosted API is across the internet, often behind a proxy.
			// 托管 API 位于互联网另一端，往往还经过代理。
			n.ProbeTimeout = defaultHostedProbeTimeout
		}
	}
	if n.HealthInterval == 0 {
		n.HealthInterval = defaultHealthInterval
		if n.Kind == KindClaude {
			n.HealthInterval = time.Hour
		}
	}
	if n.DiscoveryInterval == 0 {
		n.DiscoveryInterval = defaultDiscoveryInterval
		if n.Kind == KindClaude {
			n.DiscoveryInterval = time.Hour
		}
	}

	if n.RequestTimeout == 0 {
		n.RequestTimeout = defaultRequestTimeout
		if n.Kind == KindAPIMart {
			n.RequestTimeout = defaultAPIMartRequestTimeout
		}
	}
	if n.StreamIdleTimeout == 0 {
		n.StreamIdleTimeout = defaultStreamIdleTimeout
	}

	if n.MaxConcurrent == 0 {
		switch n.Kind {
		case KindClaude, KindCodex, KindAntigravity:
			n.MaxConcurrent = MaxCLIAccountConcurrency
		case KindClaudeVSCode:
			n.MaxConcurrent = 2
		default:
			n.MaxConcurrent = defaultMaxConcurrent
		}
	}

	return n
}

// normalizeBaseURL trims a trailing slash from the URL's path, preserving
// any configured path prefix otherwise untouched. Scheme, userinfo, query
// and fragment are left as-is: Validate is responsible for rejecting them,
// not Normalize for silently dropping them.
func normalizeBaseURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	return u.String()
}

// CLIModelIDPattern admits model names safe to pass as a single CLI argument.
const CLIModelIDPattern = `^[A-Za-z0-9][A-Za-z0-9._:/@+\[\]-]{0,255}$`

var cliModelID = regexp.MustCompile(CLIModelIDPattern)

// ClaudeAgentDirect selects the single-round Messages relay for caller tools
// and remote images. Caller tools, including a result-only continuation, must never enter the
// workspace. A caller's "Bash" belongs to that caller, even on a name collision.
func (req ChatRequest) ClaudeAgentDirect() bool {
	if len(req.Tools) > 0 || req.ToolChoice != "" && req.ToolChoice != "auto" {
		return true
	}
	for _, m := range req.Messages {
		for _, part := range m.ContentParts {
			if part.Type == "image_url" && part.ImageURL != nil && !strings.HasPrefix(part.ImageURL.URL, "data:") {
				return true
			}
		}
		if m.Role == "tool" || m.ToolCallID != "" || len(m.ToolCalls) > 0 {
			return true
		}
	}
	return false
}

// MaxCLIModels limits the published catalogue after expanding model aliases.
const MaxCLIModels = 256

// ClaudeAgentModels builds the advertised catalogue and its inverse together.
// 别名按原样发布。未指定别名的模型保留原来的 -agent 后缀。
func (c Config) ClaudeAgentModels() ([]string, map[string]string, error) {
	ids := make([]string, 0, len(c.Models))
	upstreams := make(map[string]string, len(c.Models))
	matched := 0
	for _, model := range c.Models {
		names, ok := c.ModelAliases[model]
		if ok {
			matched++
		} else {
			names = []string{model + "-agent"}
		}
		if !cliModelID.MatchString(model) || len(names) == 0 {
			return nil, nil, fmt.Errorf("invalid claude_code_agent model or empty alias list for %q", model)
		}
		if len(names) > MaxCLIModels-len(ids) {
			return nil, nil, fmt.Errorf("claude_code_agent supports at most %d public model IDs", MaxCLIModels)
		}
		for _, id := range names {
			if !cliModelID.MatchString(id) || strings.EqualFold(id, "default") {
				return nil, nil, fmt.Errorf("invalid model_aliases entry for %q", model)
			}
			if _, exists := upstreams[id]; exists {
				return nil, nil, fmt.Errorf("model_aliases: duplicate public model ID %q", id)
			}
			ids = append(ids, id)
			upstreams[id] = model
		}
	}
	if matched != len(c.ModelAliases) {
		return nil, nil, fmt.Errorf("model_aliases keys must be declared in models")
	}
	return ids, upstreams, nil
}

// Validate checks a Normalize'd Config and reports every problem found
// (not just the first), joined into one *RuntimeError with Code
// ErrorInvalidConfig. Login-based CLI kinds keep authentication
// local and accept no forwarded HTTP address or credentials.
//
// Validate 校验规范化后的配置，以 ErrorInvalidConfig 聚合报告全部问题。
// 使用登录的 CLI 只在本机鉴权，不接受转发的 HTTP 地址或凭据。
func (c Config) Validate() error {
	var problems []string

	if strings.TrimSpace(c.ID) == "" {
		problems = append(problems, "id must not be empty")
	}

	switch {
	case c.Kind.IsLocalServer(), c.Kind.IsLocalCLI(), c.Kind.IsHosted():
	default:
		problems = append(problems, fmt.Sprintf("kind %q is not a registered runtime kind", c.Kind))
	}

	switch {
	case c.Kind.IsLocalCLI() && c.Kind != KindClaudeCodeAgent:
		if c.BaseURL != "" || c.APIKey != "" || len(c.Headers) != 0 || c.TLS != (TLSConfig{}) {
			problems = append(problems, "CLI runtimes use local authentication; base_url, api_key, headers and TLS must be empty")
		}
	case c.BaseURL == "":
		problems = append(problems, "base_url must not be empty")
	default:
		u, err := url.Parse(c.BaseURL)
		if err != nil {
			problems = append(problems, fmt.Sprintf("base_url is not a valid URL: %v", err))
			break
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			problems = append(problems, fmt.Sprintf("base_url scheme must be http or https, got %q", u.Scheme))
		}
		if u.User != nil {
			problems = append(problems, "base_url must not contain userinfo")
		}
		if u.RawQuery != "" {
			problems = append(problems, "base_url must not contain a query string")
		}
		if u.Fragment != "" {
			problems = append(problems, "base_url must not contain a fragment")
		}
	}

	if c.Kind == KindClaudeVSCode {
		// The workspace controller runs on IPv4 loopback. Never resolve a hostname
		// or send its key to a URL carrying a path, userinfo or query.
		port, ok := strings.CutPrefix(c.BaseURL, "http://127.0.0.1:")
		n, err := strconv.ParseUint(port, 10, 16)
		if !ok || err != nil || n == 0 || strconv.FormatUint(n, 10) != port {
			problems = append(problems, "claude_vscode requires http://127.0.0.1:<port>")
		}
		if len(c.APIKey) < 16 || strings.IndexFunc(c.APIKey, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
			problems = append(problems, "claude_vscode requires a local pool key of at least 16 visible ASCII characters")
		}
		if len(c.Models) != 1 || !cliModelID.MatchString(c.Models[0]) || strings.EqualFold(c.Models[0], "default") {
			problems = append(problems, "claude_vscode requires exactly one explicit pool model")
		}
		if len(c.Headers) != 0 || c.TLS != (TLSConfig{}) || len(c.CapabilityOverrides) != 0 || c.EnableCLITelemetry {
			problems = append(problems, "claude_vscode does not accept headers, TLS, capability overrides or CLI telemetry")
		}
		if c.MaxConcurrent < 1 || c.MaxConcurrent > 2 || c.ProbeTimeout <= 0 || c.RequestTimeout <= 0 || c.StreamIdleTimeout <= 0 {
			problems = append(problems, "claude_vscode requires concurrency 1..2 and positive deadlines")
		}
	}
	if err := c.DeepSeek.Validate(c.BaseURL); err != nil {
		problems = append(problems, err.Error())
	}
	if c.Kind == KindClaudeCodeAgent {
		if !strings.HasPrefix(c.BaseURL, "https://") || len(c.Headers) > 0 || c.TLS != (TLSConfig{}) {
			problems = append(problems, "claude_code_agent requires HTTPS without custom headers or TLS overrides")
		}
		if c.APIKey == "" || strings.ContainsAny(c.APIKey, "\r\n") || c.APIKey != strings.TrimSpace(c.APIKey) {
			problems = append(problems, "claude_code_agent requires a local API key")
		}
		if c.AgentMode != AgentModeNative && c.AgentMode != AgentModeDocker {
			problems = append(problems, "agent_mode must be docker or native")
		}
		if (c.AgentMode == AgentModeDocker && c.AgentImage == "") || strings.HasPrefix(c.AgentImage, "-") || strings.ContainsAny(c.AgentImage, " \t\r\n") {
			problems = append(problems, "agent_image must name a locally installed Docker image")
		}
		if _, _, err := c.ClaudeAgentModels(); err != nil {
			problems = append(problems, err.Error())
		}
		if c.AgentMaxTurns < 1 || c.AgentMaxTurns > 64 || len(c.Models) == 0 || len(c.Models) > MaxCLIModels {
			problems = append(problems, "claude_code_agent requires 1-256 models and agent_max_turns in [1,64]")
		}
		if c.AgentCollab {
			if c.AgentMode != AgentModeDocker || c.AgentMaxWorkspaces < 1 || c.AgentMaxWorkspaces > 1000 || c.AgentWorkspaceMB < 64 || c.AgentWorkspaceMB > 1<<20 {
				problems = append(problems, "agent_collab requires agent_mode docker, agent_max_workspaces in [1,1000] and agent_workspace_mb in [64,1048576]")
			}
		} else if c.AgentMaxWorkspaces != 0 || c.AgentWorkspaceMB != 0 {
			problems = append(problems, "agent_max_workspaces and agent_workspace_mb require agent_collab")
		}
		if c.MaxConcurrent < 1 || c.RequestTimeout <= 0 || c.StreamIdleTimeout <= 0 {
			problems = append(problems, "claude_code_agent requires positive concurrency and deadlines")
		}
	} else if c.DeepSeek.Thinking != "" || c.DeepSeek.ToolContinuity || c.SupportsSafeguards || c.AgentMode != "" || c.AgentImage != "" || c.AgentMaxTurns != 0 ||
		c.AgentCollab || c.AgentMaxWorkspaces != 0 || c.AgentWorkspaceMB != 0 || len(c.ModelAliases) != 0 {
		problems = append(problems, "deepseek, supports_safeguards, agent_mode, agent_image, agent_max_turns, agent_collab and model_aliases require claude_code_agent")
	}

	seenModels := make(map[string]bool, len(c.Models))
	for _, model := range c.Models {
		if strings.TrimSpace(model) == "" || len(model) > 256 || seenModels[model] {
			problems = append(problems, "models entries must be non-empty, at most 256 bytes and unique")
			break
		}
		seenModels[model] = true
	}

	// The fallback reasoning parser works on OpenAI-compatible reply text;
	// a CLI, ComfyUI or Anthropic runtime has no such text to split.
	// 兜底思考解析器作用于 OpenAI 兼容的回复文本；CLI、ComfyUI 或 Anthropic 运行时
	// 没有这种文本可切分。
	switch c.ReasoningParser {
	case "":
	case ReasoningParserThinkTags, ReasoningParserThinkTagsPrefilled:
		if c.Kind.IsLocalCLI() || c.Kind == KindComfyUI || c.Kind == KindAnthropic || c.Kind == KindAnthropicCompatible || c.Kind == KindClaudeVSCode {
			problems = append(problems, fmt.Sprintf("reasoning_parser does not apply to kind %q", c.Kind))
		}
	default:
		problems = append(problems, fmt.Sprintf("reasoning_parser %q is not one of %q, %q", c.ReasoningParser, ReasoningParserThinkTags, ReasoningParserThinkTagsPrefilled))
	}

	if c.AccountDir != "" {
		switch {
		case c.Kind != KindCodex && c.Kind != KindClaude:
			problems = append(problems, fmt.Sprintf("account_dir does not apply to kind %q", c.Kind))
		case !filepath.IsAbs(c.AccountDir) || filepath.Clean(c.AccountDir) != c.AccountDir:
			problems = append(problems, "account_dir must be a clean absolute path")
		}
	}

	for name := range c.Headers {
		if forbiddenConfigHeaders[http.CanonicalHeaderKey(name)] {
			problems = append(problems, fmt.Sprintf("header %q must not be set via config", name))
		}
	}

	if len(problems) == 0 {
		return nil
	}
	return &RuntimeError{
		Code:      ErrorInvalidConfig,
		RuntimeID: c.ID,
		Kind:      c.Kind,
		Operation: "validate_config",
		Message:   strings.Join(problems, "; "),
	}
}

// LogValue implements slog.LogValuer. It reports identity, addressing and
// scheduling fields, and deliberately omits APIKey, Headers values and TLS
// credential paths so a Config can be logged directly without leaking
// secrets.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", c.ID),
		slog.String("kind", string(c.Kind)),
		slog.String("base_url", c.BaseURL),
		slog.Duration("probe_timeout", c.ProbeTimeout),
		slog.Duration("request_timeout", c.RequestTimeout),
		slog.Duration("stream_idle_timeout", c.StreamIdleTimeout),
		slog.Duration("health_interval", c.HealthInterval),
		slog.Duration("discovery_interval", c.DiscoveryInterval),
		slog.Int("max_concurrent", c.MaxConcurrent),
		slog.Bool("exclusive", c.Exclusive),
		slog.String("reasoning_parser", c.ReasoningParser),
		slog.String("account_dir", c.AccountDir),
		slog.Bool("tls_insecure_skip_verify", c.TLS.InsecureSkipVerify),
	)
}
