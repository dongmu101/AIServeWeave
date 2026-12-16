package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"

	"AIServeWeave/common/runtime"
)

// Use only a matching endpoint/key pair from a single trusted source. In
// particular, never send a standalone Anthropic or subscription token to DeepSeek.
// 只复用同一来源的 DeepSeek 地址与凭据，不混用其他供应商或订阅凭据。
func nativeClaudeKey(baseURL string) string {
	endpoint := runtime.DefaultBaseURL(runtime.KindClaudeCodeAgent)
	if baseURL != "" && strings.TrimRight(baseURL, "/") != endpoint {
		return ""
	}
	keyFor := func(url, token, key string) string {
		if strings.TrimRight(url, "/") != endpoint {
			return ""
		}
		if token != "" {
			return token
		}
		return key
	}
	if key := keyFor(os.Getenv("ANTHROPIC_BASE_URL"), os.Getenv("ANTHROPIC_AUTH_TOKEN"), os.Getenv("ANTHROPIC_API_KEY")); key != "" {
		return key
	}
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, ".claude")
	}
	if !filepath.IsAbs(dir) {
		return ""
	}
	file, err := os.Open(filepath.Join(dir, "settings.json"))
	if err != nil {
		return ""
	}
	defer file.Close()
	const limit = 2 << 20
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	var settings struct {
		Env struct {
			URL   string `json:"ANTHROPIC_BASE_URL"`
			Token string `json:"ANTHROPIC_AUTH_TOKEN"`
			Key   string `json:"ANTHROPIC_API_KEY"`
		} `json:"env"`
	}
	if err != nil || len(data) > limit || json.Unmarshal(data, &settings) != nil {
		return ""
	}
	return keyFor(settings.Env.URL, settings.Env.Token, settings.Env.Key)
}
