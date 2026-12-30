package cliagent

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"AIServeWeave/common/runtime"
)

// Requests with the caller's own tools reach DeepSeek with the effort it reads
// and enough room to answer after thinking. Other upstreams may have smaller
// limits or reject output_config, so they get the converted request as it is.
//
// 带调用方工具的请求发给 DeepSeek 时，使用它能识别的思考强度，并留出思考之后作答的空间。
// 其他上游的上限可能更小，也可能拒绝 output_config，因此原样收到转换后的请求。
func TestAgentCallerToolOutput(t *testing.T) {
	received := make(chan json.RawMessage, 1)
	r := agentRuntime(t, func(w http.ResponseWriter, q *http.Request) {
		raw, _ := io.ReadAll(q.Body)
		received <- raw
		writeAgentSSE(w, 1)
	})
	r.models = map[string]bool{agentAlias: true}
	official := r.cfg
	official.BaseURL = runtime.DefaultBaseURL(runtime.KindClaudeCodeAgent)
	level := func(effort string) *runtime.ReasoningConfig {
		return &runtime.ReasoningConfig{Enabled: true, Effort: effort}
	}
	limit := 512
	for _, tc := range []struct {
		name, thinking string // deepseek.thinking
		other          bool   // not DeepSeek
		reasoning      *runtime.ReasoningConfig
		limit          *int
		toolRound      bool // the turn after a tool call
		wantLimit      string
		wantConfig     string
		wantThinking   string // thinking.type
	}{
		{name: "nothing set", wantLimit: "65536"},
		{name: "minimal", reasoning: level("minimal"), wantLimit: "65536", wantConfig: `{"effort":"low"}`, wantThinking: "enabled"},
		{name: "low", reasoning: level("low"), wantLimit: "65536", wantConfig: `{"effort":"low"}`, wantThinking: "enabled"},
		{name: "high", reasoning: level("high"), wantLimit: "65536", wantConfig: `{"effort":"high"}`, wantThinking: "enabled"},
		{name: "max", reasoning: level("max"), wantLimit: "131072", wantConfig: `{"effort":"max"}`, wantThinking: "enabled"},
		{name: "ultra", reasoning: level("ultra"), wantLimit: "131072", wantConfig: `{"effort":"max"}`, wantThinking: "enabled"},
		{name: "budget only", reasoning: &runtime.ReasoningConfig{Enabled: true, BudgetTokens: 2048}, wantLimit: "65536", wantConfig: `{"effort":"low"}`, wantThinking: "enabled"},
		{name: "none", reasoning: &runtime.ReasoningConfig{}, wantLimit: "65536", wantThinking: "disabled"},
		{name: "caller limit", reasoning: level("max"), limit: &limit, wantLimit: "512", wantConfig: `{"effort":"max"}`},
		// The caller never sees thinking blocks, so it cannot return them.
		// 调用方看不到思考块，因此无法带回。
		{name: "after a tool call", reasoning: level("max"), toolRound: true, wantLimit: "131072", wantConfig: `{"effort":"max"}`},
		{name: "after a tool call, nothing set", toolRound: true, wantLimit: "65536"},
		{name: "thinking disabled by the node", thinking: "disabled", reasoning: level("high"), wantLimit: "65536", wantThinking: "disabled"},
		{name: "thinking auto", thinking: "auto", reasoning: level("high"), wantLimit: "65536", wantConfig: `{"effort":"high"}`, wantThinking: "enabled"},
		{name: "other upstream", other: true, wantLimit: "4096"},
		{name: "other upstream, high", other: true, reasoning: level("high"), wantLimit: "20480", wantThinking: "enabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := official
			if tc.other {
				cfg = r.cfg
			}
			cfg.DeepSeek.Thinking = tc.thinking
			r.provider = providerFor(cfg)
			req := chatRequest(agentAlias, "look up order 42")
			req.Reasoning, req.MaxTokens = tc.reasoning, tc.limit
			req.Tools = []runtime.Tool{{Type: "function", Function: runtime.FunctionDefinition{Name: "lookup", Parameters: json.RawMessage(`{"type":"object"}`)}}}
			if tc.toolRound {
				req.Messages = append(req.Messages,
					runtime.ChatMessage{Role: "assistant", ToolCalls: []runtime.ToolCall{{ID: "call_1", Type: "function", Function: runtime.FunctionCall{Name: "lookup", Arguments: "{}"}}}},
					runtime.ChatMessage{Role: "tool", ToolCallID: "call_1", Content: "shipped"})
			}
			if _, err := r.Chat(t.Context(), req); err != nil {
				t.Fatal(err)
			}
			body := object(<-received)
			if got := string(body["max_tokens"]); got != tc.wantLimit {
				t.Errorf("max_tokens = %s, want %s", got, tc.wantLimit)
			}
			if got := string(body["output_config"]); got != tc.wantConfig {
				t.Errorf("output_config = %s, want %s", got, tc.wantConfig)
			}
			if got := str(object(body["thinking"]), "type"); got != tc.wantThinking {
				t.Errorf("thinking = %q, want %q", got, tc.wantThinking)
			}
		})
	}
}
