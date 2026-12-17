package deepseek

import (
	"crypto/sha256"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

// Continuity is private to one runtime and one configured endpoint. Only
// successful tool turns are retained. No prompts, API keys or results are stored.
type Continuity struct {
	mu      sync.Mutex
	entries map[[32]byte]*entry
}

const (
	lifetime     = 10 * time.Minute
	maxEntries   = 64
	maxTurnBytes = 128 << 10
)

type Scope struct{ Tenant, Principal, Model, PublicModel, Session string }
type tool struct{ ID, Name string }
type fragment struct {
	index int
	raw   json.RawMessage
}
type entry struct {
	blocks []fragment
	timer  *time.Timer
	until  time.Time
}

func key(scope Scope, history [32]byte, tools []tool) [32]byte {
	data, _ := json.Marshal(struct {
		Scope   Scope
		History [32]byte
		Tools   []tool
	}{scope, history, tools})
	return sha256.Sum256(data)
}

func (c *Continuity) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.entries {
		e.timer.Stop()
	}
	clear(c.entries)
}

func (c *Continuity) save(k [32]byte, blocks []fragment) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[[32]byte]*entry)
	}
	if old := c.entries[k]; old != nil {
		old.timer.Stop()
	} else if len(c.entries) >= maxEntries {
		var oldest [32]byte
		for id, e := range c.entries {
			if c.entries[oldest] == nil || e.until.Before(c.entries[oldest].until) {
				oldest = id
			}
		}
		c.entries[oldest].timer.Stop()
		delete(c.entries, oldest)
	}
	e := &entry{blocks: blocks, until: time.Now().Add(lifetime)}
	c.entries[k] = e
	e.timer = time.AfterFunc(lifetime, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.entries[k] == e {
			delete(c.entries, k)
		}
	})
}

type object = map[string]json.RawMessage

func text(m object, k string) string {
	var s string
	_ = json.Unmarshal(m[k], &s)
	return s
}
func parse(raw json.RawMessage) object {
	var m object
	_ = json.Unmarshal(raw, &m)
	return m
}

// Turn observes provider events before the public projection removes private blocks.
type Turn struct {
	cache              *Continuity
	scope              Scope
	history            [32]byte
	blocks             []fragment
	tools              []tool
	active             object
	index, size        int
	content, signature strings.Builder
}

func (c *Continuity) Begin(scope Scope, doc object, messages []json.RawMessage) *Turn {
	if c == nil || scope.Tenant == "" || scope.Principal == "" || scope.Model == "" || hasPolicy(doc) || text(parse(doc["thinking"]), "type") == "disabled" {
		return nil
	}
	changed := false
	// Bind each turn to the preceding user history as well as opaque tool IDs.
	// Hash only user content, since public assistant messages omit private blocks.
	h := sha256.New()
	var history [32]byte
	for i := range messages {
		msg := parse(messages[i])
		if text(msg, "role") == "user" {
			digest := sha256.Sum256(msg["content"])
			h.Write(digest[:])
			h.Sum(history[:0])
			continue
		}
		if i+1 >= len(messages) || text(msg, "role") != "assistant" {
			continue
		}
		user := parse(messages[i+1])
		if text(user, "role") != "user" {
			continue
		}
		restored := c.restore(scope, history, msg["content"], user["content"])
		if restored != nil {
			msg["content"] = restored
			messages[i], _ = json.Marshal(msg)
			changed = true
		}
	}
	if changed {
		doc["messages"], _ = json.Marshal(messages)
	}
	return &Turn{cache: c, scope: scope, history: history}
}

func (c *Continuity) restore(scope Scope, history [32]byte, content, reply json.RawMessage) json.RawMessage {
	var blocks, results []json.RawMessage
	if json.Unmarshal(content, &blocks) != nil || json.Unmarshal(reply, &results) != nil {
		return nil
	}
	var tools []tool
	for _, raw := range blocks {
		b := parse(raw)
		switch text(b, "type") {
		case "thinking", "redacted_thinking":
			return nil
		case "tool_use":
			tools = append(tools, tool{text(b, "id"), text(b, "name")})
		}
	}
	if len(tools) == 0 {
		return nil
	}
	ids := make(map[string]bool, len(tools))
	for _, t := range tools {
		ids[t.ID] = true
	}
	matched := false
	for _, raw := range results {
		b := parse(raw)
		if text(b, "type") != "tool_result" {
			continue
		}
		id := text(b, "tool_use_id")
		if !ids[id] {
			return nil
		}
		matched = true
	}
	if !matched {
		return nil
	}
	k := key(scope, history, tools)
	c.mu.Lock()
	e := c.entries[k]
	c.mu.Unlock()
	if e == nil || !time.Now().Before(e.until) {
		return nil
	}
	for _, part := range e.blocks {
		if part.index < 0 || part.index > len(blocks) {
			return nil
		}
		blocks = append(blocks, nil)
		copy(blocks[part.index+1:], blocks[part.index:])
		blocks[part.index] = part.raw
	}
	out, _ := json.Marshal(blocks)
	return out
}

func (t *Turn) Observe(kind string, event object) {
	if t == nil || t.size > maxTurnBytes {
		return
	}
	switch kind {
	case "content_block_start":
		b := parse(event["content_block"])
		switch text(b, "type") {
		case "tool_use":
			id, name := text(b, "id"), text(b, "name")
			if id == "" || name == "" {
				t.size = maxTurnBytes + 1
				return
			}
			t.tools = append(t.tools, tool{id, name})
			t.size += len(id) + len(name)
		case "thinking":
			t.active = b
			t.size += len(event["content_block"])
			if json.Unmarshal(event["index"], &t.index) != nil {
				t.size = maxTurnBytes + 1
				return
			}
			t.content.WriteString(text(b, "thinking"))
			t.signature.WriteString(text(b, "signature"))
		}
	case "content_block_delta":
		if t.active == nil {
			return
		}
		d := parse(event["delta"])
		t.size += len(event["delta"])
		switch text(d, "type") {
		case "thinking_delta":
			t.content.WriteString(text(d, "thinking"))
		case "signature_delta":
			t.signature.WriteString(text(d, "signature"))
		}
	case "content_block_stop":
		if t.active == nil {
			return
		}
		t.active["thinking"], _ = json.Marshal(t.content.String())
		if t.signature.Len() > 0 {
			t.active["signature"], _ = json.Marshal(t.signature.String())
		}
		raw, _ := json.Marshal(t.active)
		if len(t.blocks) >= 64 || len(raw) > maxTurnBytes {
			t.size = maxTurnBytes + 1
			return
		}
		t.blocks = append(t.blocks, fragment{t.index, raw})
		t.active = nil
		t.content.Reset()
		t.signature.Reset()
	case "message_stop":
		total := 0
		for _, b := range t.blocks {
			total += len(b.raw)
		}
		if total <= maxTurnBytes && len(t.blocks) > 0 && len(t.tools) > 0 && t.active == nil {
			t.cache.save(key(t.scope, t.history, t.tools), t.blocks)
		}
	}
}
