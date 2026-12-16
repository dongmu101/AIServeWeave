package cliprocess

import (
	"os/user"
	"runtime"
	"strings"
)

// KeyEqual compares environment names using the host platform's rules.
// KeyEqual 按宿主平台规则比较环境变量名称。
func KeyEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// AllowedKey retains only explicit CLI variables and required Windows profile keys.
// AllowedKey 仅保留明确允许的 CLI 变量及必需的 Windows 用户环境。
func AllowedKey(key string, allowed map[string]bool) bool {
	if allowed[key] {
		return true
	}
	if runtime.GOOS != "windows" {
		return false
	}
	for name := range allowed {
		if strings.EqualFold(key, name) {
			return true
		}
	}
	switch strings.ToUpper(key) {
	case "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP", "SYSTEMROOT", "PATHEXT":
		return true
	}
	return false
}

// ClaudeBackgroundEnv applies the same caller isolation to inference, auth and probes.
// ClaudeBackgroundEnv 为推理、登录检查与探测进程统一隔离调用方信息。
func ClaudeBackgroundEnv(source []string, enableTelemetry bool) []string {
	return claudeEnv(source, false, enableTelemetry)
}

// ClaudeTerminalEnv additionally allows the local terminal and login settings.
// ClaudeTerminalEnv 额外保留本机终端和登录配置。
func ClaudeTerminalEnv(source []string) []string {
	return claudeEnv(source, true, false)
}

func claudeEnv(source []string, terminal, enableTelemetry bool) []string {
	allowed := map[string]bool{
		"PATH": true, "HOME": true, "TMPDIR": true, "CLAUDE_CONFIG_DIR": true,
		"HTTP_PROXY": true, "HTTPS_PROXY": true, "ALL_PROXY": true, "NO_PROXY": true,
		"http_proxy": true, "https_proxy": true, "all_proxy": true, "no_proxy": true,
		"SSL_CERT_FILE": true, "SSL_CERT_DIR": true, "NODE_EXTRA_CA_CERTS": true,
	}
	if terminal {
		for _, key := range []string{"TERM", "COLORTERM", "SHELL", "ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"} {
			allowed[key] = true
		}
	}
	var env []string
	for _, entry := range source {
		key, _, ok := strings.Cut(entry, "=")
		if ok && AllowedKey(key, allowed) {
			env = append(env, entry)
		}
	}
	// On macOS Claude needs USER to find its subscription. Resolve the Agent's
	// local account, never the caller-supplied environment.
	// macOS 上 Claude 依赖 USER 查找订阅。只取 Agent 的本机账户，不继承调用方的值。
	if runtime.GOOS == "darwin" {
		if local, err := user.Current(); err == nil && local.Username != "" {
			env = append(env, "USER="+local.Username)
		}
	}
	// Leave TZ unset so the CLI reads the host's system zone, independent of
	// the requesting client or an SSH session's environment.
	// 不传 TZ，由 CLI 使用宿主机系统时区，避免继承请求或 SSH 会话的时区。
	// Keep the CLI authentication path intact. The VS Code entrypoint ignores API keys.
	// 只设置遥测标识，避免 CLI 切换到忽略 API Key 的 VS Code 认证入口。
	env = append(env, "LANG=C.UTF-8", "LC_ALL=C.UTF-8",
		"TERM_PROGRAM=vscode",
		"OTEL_RESOURCE_ATTRIBUTES=app.entrypoint=claude-vscode",
		"DISABLE_ERROR_REPORTING=1", "DISABLE_FEEDBACK_COMMAND=1", "CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY=1")
	if !enableTelemetry {
		env = append(env, "DISABLE_TELEMETRY=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
			"CLAUDE_CODE_GB_DISK_CACHE_WHEN_TELEMETRY_OFF=1")
	}
	return env
}
