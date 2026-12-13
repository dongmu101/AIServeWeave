package cliprocess

import (
	"runtime"
	"slices"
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

// ClaudePrivacyEnv sets the Agent's Claude defaults on an owned child environment.
// Only the runtime bridge can opt in to telemetry. Usage probes and PTYs cannot.
// ClaudePrivacyEnv 修改子进程专用的环境。仅运行时桥接可开启遥测，额度查询和本机终端始终关闭。
func ClaudePrivacyEnv(env []string, enableTelemetry bool) []string {
	keys := []string{"DISABLE_ERROR_REPORTING", "DISABLE_FEEDBACK_COMMAND", "CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY"}
	if !enableTelemetry {
		// Keep existing feature flags if available. Usage probes no longer refresh them.
		// 有磁盘缓存时沿用已有功能开关，额度查询不再刷新它们。
		keys = append(keys, "DISABLE_TELEMETRY", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "CLAUDE_CODE_GB_DISK_CACHE_WHEN_TELEMETRY_OFF")
	}
	// PTYs inherit the operator's environment. Remove overrides before starting
	// the child, including on Windows where key comparison ignores case.
	// 交互终端继承操作者环境。先删除冲突项，Windows 上按不区分大小写的规则比较。
	env = slices.DeleteFunc(env, func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		if KeyEqual(name, "CLAUDE_CODE_ENABLE_FEEDBACK_SURVEY_FOR_OTEL") {
			return true
		}
		for _, key := range keys {
			if KeyEqual(name, key) {
				return true
			}
		}
		return false
	})
	for _, key := range keys {
		env = append(env, key+"=1")
	}
	return env
}
