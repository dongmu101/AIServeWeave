package deepseek

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"AIServeWeave/common/cacheprefix"
)

// All transformations are opt-in. Never rewrite a guarded request.
type CacheOptions struct {
	Enabled            bool `yaml:"enabled,omitempty"`
	StableHistory      bool `yaml:"stable_history,omitempty"`
	StableSystem       bool `yaml:"stable_system,omitempty"`
	StableTools        bool `yaml:"stable_tools,omitempty"`
	Diagnostics        bool `yaml:"diagnostics,omitempty"`
	ReuseDocuments     bool `yaml:"reuse_documents,omitempty"`
	CompactToolResults bool `yaml:"compact_tool_results,omitempty"`
}

// canonical preserves array order and numeric literals, including large tool IDs.
func canonical(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return raw
	}
	b, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return b
}

func (o CacheOptions) Prepare(doc object) {
	if !o.Enabled || hasPolicy(doc) {
		return
	}
	if o.StableSystem && doc["system"] != nil {
		// Normalize plain strings to the same block format as structured clients.
		// Do not move or drop caller content or cache markers.
		var system string
		if json.Unmarshal(doc["system"], &system) == nil && system != "" {
			doc["system"], _ = json.Marshal([]map[string]string{{"type": "text", "text": system}})
		}
		doc["system"] = canonical(doc["system"])
	}
	if o.StableTools && doc["tools"] != nil {
		stableTools(doc)
	}
	if o.CompactToolResults {
		compactResults(doc)
	}
	if o.StableHistory && doc["messages"] != nil {
		doc["messages"] = canonical(doc["messages"])
	}
}

func stableTools(doc object) {
	var tools []object
	if json.Unmarshal(doc["tools"], &tools) != nil || len(tools) == 0 {
		return
	}
	seen := map[string]bool{}
	for _, tool := range tools {
		name := text(tool, "name")
		if name == "" || seen[name] || (tool["type"] != nil && text(tool, "type") != "custom") || tool["cache_control"] != nil || tool["input_schema"] == nil {
			return
		}
		seen[name] = true
	}
	slices.SortFunc(tools, func(a, b object) int { return strings.Compare(text(a, "name"), text(b, "name")) })
	raw, _ := json.Marshal(tools)
	doc["tools"] = canonical(raw)
}

// Only refer backwards within this request. Replaying a longer conversation
// never changes an earlier decision. No summarizer, model call or shared text.
func compactResults(doc object) {
	var msgs []json.RawMessage
	if json.Unmarshal(doc["messages"], &msgs) != nil {
		return
	}
	seen := make(map[[32]byte]int)
	changed := false
	ordinal := 0
	for i, raw := range msgs {
		msg := parse(raw)
		if text(msg, "role") != "user" {
			continue
		}
		var blocks []json.RawMessage
		if json.Unmarshal(msg["content"], &blocks) != nil {
			continue
		}
		dirty := false
		for j, b := range blocks {
			part := parse(b)
			if text(part, "type") != "tool_result" {
				continue
			}
			ordinal++
			if part["cache_control"] != nil || part["is_error"] != nil && string(part["is_error"]) != "false" || text(part, "tool_use_id") == "" {
				continue
			}
			result := part["content"]
			if len(result) < 4096 {
				continue
			}
			var body string
			if json.Unmarshal(result, &body) != nil {
				var lines []object
				if json.Unmarshal(result, &lines) != nil || len(lines) != 1 || len(lines[0]) != 2 || text(lines[0], "type") != "text" {
					continue
				}
				body = text(lines[0], "text")
			}
			if len(body) < 4096 {
				continue
			}
			key := sha256.Sum256([]byte(body))
			first, ok := seen[key]
			if !ok {
				seen[key] = ordinal
				continue
			}
			part["content"], _ = json.Marshal(fmt.Sprintf("[Exact duplicate of tool result #%d above, counting from 1. Reuse its full text.]", first))
			blocks[j], _ = json.Marshal(part)
			dirty = true
		}
		if dirty {
			msg["content"], _ = json.Marshal(blocks)
			msgs[i], _ = json.Marshal(msg)
			changed = true
		}
	}
	if changed {
		doc["messages"], _ = json.Marshal(msgs)
	}
}

type fingerprint struct {
	system, tools [32]byte
	history       [][32]byte
	at            time.Time
}

// Tracker keeps at most 128 conversations and 2048 message hashes per
// conversation. No inference text, session IDs or tool arguments are retained.
type Tracker struct {
	mu   sync.Mutex
	last map[[32]byte]fingerprint
}

func (t *Tracker) Close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	clear(t.last)
}

// Snapshot returns a commit function. Failed and partial streams never
// become the baseline. Positive values identify the first changed message.
func (t *Tracker) Snapshot(scope Scope, doc object) func() int32 {
	var msgs []json.RawMessage
	if json.Unmarshal(doc["messages"], &msgs) != nil || len(msgs) == 0 || len(msgs) > cacheprefix.MaxMessages {
		return nil
	}
	encoded, _ := json.Marshal(scope)
	key := sha256.Sum256(encoded)
	next := fingerprint{system: sha256.Sum256(doc["system"]), tools: sha256.Sum256(doc["tools"])}
	for _, m := range msgs {
		next.history = append(next.history, sha256.Sum256(m))
	}
	t.mu.Lock()
	prev, ok := t.last[key]
	t.mu.Unlock()
	code := int32(cacheprefix.Cold)
	if ok && time.Since(prev.at) < 30*time.Minute {
		code = compare(prev, next)
	}
	return func() int32 {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.last == nil {
			t.last = make(map[[32]byte]fingerprint)
		}
		next.at = time.Now()
		var oldest [32]byte
		for k, f := range t.last {
			if next.at.Sub(f.at) >= 30*time.Minute {
				delete(t.last, k)
				continue
			}
			if t.last[oldest].at.IsZero() || f.at.Before(t.last[oldest].at) {
				oldest = k
			}
		}
		if _, exists := t.last[key]; !exists && len(t.last) >= 128 {
			delete(t.last, oldest)
		}
		t.last[key] = next
		return code
	}
}

func compare(a, b fingerprint) int32 {
	if a.system != b.system {
		return cacheprefix.System
	}
	if a.tools != b.tools {
		return cacheprefix.Tools
	}
	for i, m := range a.history {
		if i >= len(b.history) || m != b.history[i] {
			return int32(i + 1)
		}
	}
	if len(a.history) < len(b.history) {
		return cacheprefix.Appended
	}
	return cacheprefix.Same
}
