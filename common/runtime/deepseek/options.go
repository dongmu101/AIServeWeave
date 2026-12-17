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
