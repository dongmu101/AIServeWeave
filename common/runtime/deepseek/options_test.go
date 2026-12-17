package deepseek

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestProviderScopeAndThinking(t *testing.T) {
	opts := Options{Thinking: "disabled"}
	for _, base := range []string{"https://api.deepseek.com.invalid/anthropic", "https://api.anthropic.com", "https://api.deepseek.com/proxy", "http://api.deepseek.com/anthropic"} {
		if opts.Validate(base) == nil || (Options{}).Validate(base) != nil {
			t.Fatal(base)
		}
	}
	if opts.Validate("https://api.deepseek.com/anthropic/") != nil || (Options{Thinking: "invalid"}).Validate("https://api.deepseek.com/anthropic") == nil {
		t.Fatal("mode validation")
	}
	for _, tc := range []struct{ mode, body, want string }{
		{"passthrough", `{"thinking":{"type":"adaptive"}}`, "adaptive"},
		{"auto", `{"messages":[{"role":"user","content":"你好"}]}`, "disabled"},
		{"auto", `{"messages":[{"role":"user","content":"review this code"}]}`, ""},
		{"auto", `{"messages":[{"role":"user","content":"hello"}],"thinking":{"type":"adaptive"}}`, "adaptive"},
		{"enabled", `{}`, "enabled"},
		{"disabled", `{"thinking":{"type":"enabled"},"safeguards":[{}]}`, "enabled"},
		{"disabled", `{"thinking":{"type":"enabled"},"output_config":{"effort":"high","format":"x"}}`, "disabled"},
	} {
		doc := parse(json.RawMessage(tc.body))
		Options{Thinking: tc.mode}.Apply(doc)
		if text(parse(doc["thinking"]), "type") != tc.want {
			t.Error(tc)
		}
		if doc["output_config"] != nil && string(doc["output_config"]) != `{"format":"x"}` {
			t.Error("unexpected output config")
		}
	}
}

func TestPrivateToolContinuation(t *testing.T) {
	c := new(Continuity)
	defer c.Close()
	scope := Scope{"tenant", "key", "alias", "public", ""}
	history := json.RawMessage(`{"role":"user","content":"first session"}`)
	turn := c.Begin(scope, object{}, []json.RawMessage{history})
	for _, raw := range []string{
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"fixture"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"test-signature"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"id1","name":"read"}}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"id2","name":"write"}}`,
		`{"type":"message_stop"}`,
	} {
		e := parse([]byte(raw))
		turn.Observe(text(e, "type"), e)
	}
	restore := func(s Scope, id string) bool {
		doc := object{}
		c.Begin(s, doc, []json.RawMessage{history, []byte(`{"role":"assistant","content":[{"type":"tool_use","id":"id1","name":"read"},{"type":"tool_use","id":"id2","name":"write"}]}`), []byte(`{"role":"user","content":[{"type":"tool_result","tool_use_id":"` + id + `"}]}`)})
		return strings.Contains(string(doc["messages"]), "test-signature")
	}
	if !restore(scope, "id2") || restore(scope, "other") {
		t.Fatal("incorrect result matching")
	}
	for _, s := range []Scope{{"other", "key", "alias", "public", ""}, {"tenant", "other", "alias", "public", ""}, {"tenant", "key", "other", "public", ""}, {"tenant", "key", "alias", "other", ""}} {
		if restore(s, "id1") {
			t.Fatal("cross-scope restoration")
		}
	}
	original := history
	history = json.RawMessage(`{"role":"user","content":"other session"}`)
	if restore(scope, "id1") {
		t.Fatal("restored private blocks from a different user history")
	}
	history = original
	c.mu.Lock()
	for _, e := range c.entries {
		e.until = time.Now().Add(-time.Minute)
	}
	c.mu.Unlock()
	if restore(scope, "id1") {
		t.Fatal("expired entry restored")
	}
}
