// Package deepseek owns the dialect of DeepSeek's Anthropic endpoint.
// No other Messages provider inherits these transformations.
package deepseek

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

type Options struct {
	Cache          CacheOptions `yaml:"cache,omitempty"`
	Thinking       string       `yaml:"thinking,omitempty"`
	ToolContinuity bool         `yaml:"tool_continuity,omitempty"`
}

func Matches(base string) bool {
	u, err := url.Parse(base)
	return err == nil && u.Scheme == "https" && u.User == nil && strings.EqualFold(u.Hostname(), "api.deepseek.com") && (u.Port() == "" || u.Port() == "443") && strings.TrimSuffix(u.EscapedPath(), "/") == "/anthropic" && u.RawQuery == "" && u.Fragment == ""
}

func (o Options) Validate(base string) error {
	if o == (Options{}) {
		return nil
	}
	if !Matches(base) {
		return errors.New("deepseek options require https://api.deepseek.com/anthropic")
	}
	switch o.Thinking {
	case "", "passthrough", "auto", "enabled", "disabled":
		return nil
	}
	return errors.New("deepseek.thinking must be passthrough, auto, enabled or disabled")
}

func hasPolicy(doc object) bool {
	raw := doc["safeguards"]
	if raw == nil {
		return false
	}
	var policies []json.RawMessage
	return json.Unmarshal(raw, &policies) != nil || len(policies) > 0
}

func (o Options) Apply(doc map[string]json.RawMessage) {
	o.ApplyThinking(doc)
	o.Cache.Prepare(doc)
}

// Default output room for a request whose caller set no limit, matching the
// defaults of DeepSeek's own Chat API. max_tokens includes the thinking, which
// is on by default, so a small limit can be spent before any answer or tool
// call is written.
//
// 调用方没有设置上限时的默认输出空间，与 DeepSeek 自家 Chat API 的默认值一致。
// max_tokens 包含思考，而思考默认开启，上限过小时可能在写出回答或工具调用之前就用完。
const (
	defaultOutput    = 64 << 10
	defaultMaxOutput = 128 << 10
)

// ApplyOutput adapts a Messages document built from another protocol. The
// endpoint ignores thinking.budget_tokens and reads the level only from
// output_config.effort, so effort (one of Claude Code's levels, or "" when the
// caller named none) goes there unless the document already has one. limited
// says the caller chose max_tokens, which is then kept.
//
// It runs before ApplyThinking, so thinking: disabled still removes the effort.
//
// ApplyOutput 调整由其他协议转换来的 Messages 文档。该端点忽略
// thinking.budget_tokens，只从 output_config.effort 读取思考强度，因此把 effort
// （Claude Code 的档位之一，调用方没指定时为 ""）写到那里，文档已有时不覆盖。limited
// 表示 max_tokens 由调用方设置，此时保持原值。
//
// 它在 ApplyThinking 之前运行，因此 thinking: disabled 仍会移除思考强度。
func ApplyOutput(doc map[string]json.RawMessage, effort string, limited bool) {
	if effort != "" {
		var cfg map[string]json.RawMessage
		_ = json.Unmarshal(doc["output_config"], &cfg)
		if cfg == nil {
			cfg = map[string]json.RawMessage{}
		}
		if cfg["effort"] == nil {
			cfg["effort"], _ = json.Marshal(effort)
			doc["output_config"], _ = json.Marshal(cfg)
		}
	}
	if limited {
		return
	}
	room := defaultOutput
	if effort == "max" {
		room = defaultMaxOutput
	}
	var current int
	if json.Unmarshal(doc["max_tokens"], &current) != nil || current < room {
		doc["max_tokens"], _ = json.Marshal(room)
	}
}

// ClaudeCodeEnv sizes the Claude Code CLI's context for DeepSeek's models, as
// DeepSeek's own Claude Code guide does. The window is 1M; CLI versions before
// 2.1.323 take an unknown model for 200K. The CLI's own compaction point, about
// 967K, can leave too little room for the summary. Once the upstream refuses
// it, the CLI retries without its oldest messages, the task among them.
//
// ClaudeCodeEnv 按 DeepSeek 自家的 Claude Code 指南设置 CLI 的上下文大小。窗口为 1M，
// 2.1.323 之前的 CLI 会把未知模型当作 200K。CLI 自身约在 967K 处压缩，给摘要留的空间
// 可能不足。上游拒绝后，CLI 会丢弃最早的消息重试，其中就包括任务本身。
func ClaudeCodeEnv() map[string]string {
	return map[string]string{
		"CLAUDE_CODE_MAX_CONTEXT_TOKENS":  "1000000",
		"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "786432",
	}
}

// ApplyThinking runs before private replay so a forced policy takes
// precedence over a caller's original setting.
func (o Options) ApplyThinking(doc map[string]json.RawMessage) {
	mode := o.Thinking
	if mode == "" || mode == "passthrough" || hasPolicy(doc) {
		return
	}
	if mode == "auto" {
		if doc["thinking"] != nil || doc["output_config"] != nil || doc["tools"] != nil || doc["tool_choice"] != nil || len(doc["messages"]) > 512 {
			return
		}
		var messages []struct{ Role, Content string }
		if json.Unmarshal(doc["messages"], &messages) != nil || len(messages) != 1 || messages[0].Role != "user" {
			return
		}
		switch strings.ToLower(strings.Trim(strings.TrimSpace(messages[0].Content), "！!.。")) {
		case "你好", "您好", "hello", "hi", "hey", "谢谢", "thanks":
			mode = "disabled"
		default:
			return
		}
	}
	switch mode {
	case "disabled":
		doc["thinking"] = json.RawMessage(`{"type":"disabled"}`)
		var cfg map[string]json.RawMessage
		if json.Unmarshal(doc["output_config"], &cfg) == nil && cfg["effort"] != nil {
			delete(cfg, "effort")
			if len(cfg) == 0 {
				delete(doc, "output_config")
			} else {
				doc["output_config"], _ = json.Marshal(cfg)
			}
		}
	case "enabled":
		doc["thinking"] = json.RawMessage(`{"type":"enabled"}`)
	}
}
