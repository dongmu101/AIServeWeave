package anthropic

import (
	"encoding/json"
	"testing"

	"AIServeWeave/common/runtime"
)

func TestClaude55AdaptiveRequest(t *testing.T) {
	for _, model := range []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"} {
		t.Run(model, func(t *testing.T) {
			maxTokens := 4096
			req := runtime.ChatRequest{Model: model, MaxTokens: &maxTokens, Messages: []runtime.ChatMessage{{Role: "user", Content: "hello"}}, Reasoning: &runtime.ReasoningConfig{Enabled: true, Effort: "high"}}
			for _, stream := range []bool{false, true} {
				body, err := buildRequest(req, stream)
				if err != nil {
					t.Fatal(err)
				}
				if string(body["thinking"]) != `{"type":"adaptive"}` || string(body["output_config"]) != `{"effort":"high"}` || string(body["max_tokens"]) != "4096" {
					t.Fatalf("thinking=%s output_config=%s max_tokens=%s", body["thinking"], body["output_config"], body["max_tokens"])
				}
			}
			req.Extra = map[string]json.RawMessage{"output_config": json.RawMessage(`{"effort":"low"}`)}
			body, err := buildRequest(req, true)
			if err != nil || string(body["output_config"]) != `{"effort":"low"}` {
				t.Fatalf("explicit config overwritten: %s %v", body["output_config"], err)
			}
			req.Extra = nil
			req.Reasoning = nil
			body, err = buildRequest(req, true)
			if err != nil || body["thinking"] != nil || body["output_config"] != nil {
				t.Fatal("omitted thinking changed", err)
			}
		})
	}
}

func TestManualThinkingPreserved(t *testing.T) {
	for _, tc := range []struct {
		model  string
		budget int
		want   string
	}{
		{"claude-opus-5-5", 1024, `{"type":"enabled","budget_tokens":1024}`},
		{"claude-sonnet-4-5", 0, `{"type":"enabled","budget_tokens":2048}`},
	} {
		req := runtime.ChatRequest{Model: tc.model, Messages: []runtime.ChatMessage{{Role: "user", Content: "hello"}}, Reasoning: &runtime.ReasoningConfig{Enabled: true, Effort: "low", BudgetTokens: tc.budget}}
		body, err := buildRequest(req, true)
		if err != nil || string(body["thinking"]) != tc.want || body["output_config"] != nil {
			t.Fatalf("%s: thinking=%s config=%s err=%v", tc.model, body["thinking"], body["output_config"], err)
		}
	}
}
