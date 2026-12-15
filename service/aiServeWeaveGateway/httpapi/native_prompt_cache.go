package httpapi

import (
	"bytes"
	"encoding/json"

	"AIServeWeave/common/pricing"
)

// applyClaudePromptCache changes the TTL of existing ephemeral breakpoints.
// An hour opt-in also enables automatic caching on an unmarked request.
// Keeping explicit breakpoints avoids adding a fifth slot and makes every
// accepted TTL agree with the tenant selection, including a top-level marker.
func applyClaudePromptCache(document map[string]json.RawMessage, ttl string) bool {
	if ttl != pricing.PromptCacheTTL5m && ttl != pricing.PromptCacheTTL1h {
		return false
	}
	cache := promptCacheRewrite{ttl: ttl}
	changed := cache.breakpoint(document)
	for _, key := range []string{"tools", "system"} {
		if blocks, updated := cache.blocks(document[key]); updated {
			document[key] = blocks
			changed = true
		}
	}
	var messages []map[string]json.RawMessage
	if raw := document["messages"]; mayContainCacheControl(raw) && json.Unmarshal(raw, &messages) == nil {
		updated := false
		for _, message := range messages {
			if blocks, changed := cache.blocks(message["content"]); changed {
				message["content"] = blocks
				updated = true
			}
		}
		if updated {
			document["messages"] = encodePromptCacheJSON(messages)
			changed = true
		}
	}
	if !cache.marked && ttl == pricing.PromptCacheTTL1h {
		document["cache_control"] = json.RawMessage(`{"type":"ephemeral","ttl":"1h"}`)
		return true
	}
	return changed
}

// cache_control can be escaped in a JSON key. If any Unicode escape is
// present, keep the regular decoder as the authority.
// JSON 键可用 Unicode 转义。发现转义时仍由原有解码器判断缓存标记。
func mayContainCacheControl(raw json.RawMessage) bool {
	return bytes.Contains(raw, []byte(`"cache_control"`)) || bytes.Contains(raw, []byte(`\u`))
}

type promptCacheRewrite struct {
	ttl    string
	marked bool
}

func (c *promptCacheRewrite) breakpoint(block map[string]json.RawMessage) bool {
	raw, ok := block["cache_control"]
	if !ok || bytes.Equal(raw, []byte("null")) {
		return false
	}
	c.marked = true
	var control map[string]json.RawMessage
	if json.Unmarshal(raw, &control) != nil {
		return false
	}
	var kind, ttl string
	if json.Unmarshal(control["type"], &kind) != nil || kind != "ephemeral" {
		return false
	}
	if value, exists := control["ttl"]; exists {
		if json.Unmarshal(value, &ttl) != nil || (ttl != pricing.PromptCacheTTL5m && ttl != pricing.PromptCacheTTL1h) {
			return false
		}
	} else {
		ttl = pricing.PromptCacheTTL5m
	}
	if ttl == c.ttl {
		return false
	}
	control["ttl"] = encodePromptCacheJSON(c.ttl)
	block["cache_control"] = encodePromptCacheJSON(control)
	return true
}

func (c *promptCacheRewrite) blocks(raw json.RawMessage) (json.RawMessage, bool) {
	var blocks []map[string]json.RawMessage
	if !mayContainCacheControl(raw) || json.Unmarshal(raw, &blocks) != nil {
		return raw, false
	}
	changed := false
	for _, block := range blocks {
		changed = c.breakpoint(block) || changed
		if string(block["type"]) != `"tool_result"` {
			continue
		}
		var results []map[string]json.RawMessage
		if raw := block["content"]; !mayContainCacheControl(raw) || json.Unmarshal(raw, &results) != nil {
			continue
		}
		updated := false
		for _, result := range results {
			updated = c.breakpoint(result) || updated
		}
		if updated {
			block["content"] = encodePromptCacheJSON(results)
			changed = true
		}
	}
	if !changed {
		return raw, false
	}
	return encodePromptCacheJSON(blocks), true
}

// Encode only values decoded from the valid request and the two supported TTLs.
// Avoid expanding XML and other literal text against the shared request limit.
func encodePromptCacheJSON(value any) json.RawMessage {
	var data bytes.Buffer
	encoder := json.NewEncoder(&data)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return bytes.TrimSuffix(data.Bytes(), []byte("\n"))
}
